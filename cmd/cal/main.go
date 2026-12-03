// Command cal runs the CAL world without a user interface.
//
//	cal [-config file.json] [-ticks N] [-seed S] [-runs dir] [-every N]
//	    [-serve 127.0.0.1:PORT [-tick-delay D]]
//	cal -resume <run dir> [-ticks N] [-every N] [-serve ...]
//	cal -branch <run dir>/snapshots/tick-T.json.gz [-config changes.json] [-reason text]
//	    [-ticks N] [-runs dir] [-every N] [-serve ...]
//	cal -archive-run <run dir>
//	cal -print-config
//
// A run freezes by itself on the triggers of its configuration (section
// "freeze"): it writes a snapshot and freeze-<tick>.json and stops. A person
// then decides: -resume continues a stopped or frozen run from its last
// snapshot in the same directory for -ticks more ticks (default: the ticks of
// its config.json); -branch starts a new run directory from any snapshot of a
// run, with the parent's configuration changed by the values of -config, and
// records the parent, the snapshot, the changes and -reason in branch.json;
// -archive-run marks a run as finished in run.json.
//
// With -serve the web observer shows the running world at
// http://127.0.0.1:PORT/; after the run it keeps serving the final state
// until Ctrl+C.
//
// Results go to <runs>/<seed>-<UTC time>/ (see package runner), with a
// suffix -2, -3, ... when that directory already exists. Ctrl+C stops
// the run after the current tick, writes the summary and exits with 130; a
// second Ctrl+C terminates at once.
//
// Exit codes: 0 done, 1 run failed, 2 bad flags or configuration,
// 130 interrupted.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/andysu/collatz-game/runner"
	"github.com/andysu/collatz-game/visualizer"
)

func flagSet(fs *flag.FlagSet, name string) bool {
	set := false
	fs.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop() // a second Ctrl+C terminates the process at once
	}()
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

// Exit codes.
const (
	exitOK          = 0
	exitFailure     = 1   // the run failed
	exitUsage       = 2   // bad flags or configuration
	exitInterrupted = 130 // stopped by a signal; results are written
)

// run is main without the process: it returns the exit code.
func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("cal", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "JSON configuration file (default: built-in defaults)")
	ticks := fs.Uint64("ticks", 0, "number of ticks (default: from the configuration)")
	seed := fs.Uint64("seed", 0, "world seed (default: from the configuration)")
	runs := fs.String("runs", "runs", "directory for run results")
	every := fs.Uint64("every", 100, "print progress every N ticks (0: never)")
	printConfig := fs.Bool("print-config", false, "print the effective configuration as JSON and exit")
	serve := fs.String("serve", "", "serve the web observer on this address (host must be 127.0.0.1), e.g. 127.0.0.1:8080")
	tickDelay := fs.Duration("tick-delay", 0, "pause after every tick (default 100ms with -serve, otherwise 0)")
	resume := fs.String("resume", "", "continue the stopped run in this directory from its last snapshot")
	archive := fs.String("archive-run", "", "mark the run in this directory as archived")
	branch := fs.String("branch", "", "start a branch from this snapshot file of a run; -config holds the changed values")
	reason := fs.String("reason", "", "why the branch is made (with -branch)")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "cal: unexpected arguments: %v\n", fs.Args())
		return exitUsage
	}
	if flagSet(fs, "archive-run") {
		if fs.NFlag() != 1 || *archive == "" {
			fmt.Fprintf(stderr, "cal: -archive-run takes a run directory and no other flags\n")
			return exitUsage
		}
		st, err := runner.Archive(*archive)
		if err != nil {
			fmt.Fprintf(stderr, "cal: %v\n", err)
			if errors.Is(err, runner.ErrNoStatus) {
				return exitUsage
			}
			return exitFailure
		}
		fmt.Fprintf(stdout, "archived: %s at tick %d\n", *archive, st.Tick)
		return exitOK
	}
	if flagSet(fs, "reason") && !flagSet(fs, "branch") {
		fmt.Fprintf(stderr, "cal: -reason is used only with -branch\n")
		return exitUsage
	}
	if flagSet(fs, "branch") {
		if *branch == "" {
			fmt.Fprintf(stderr, "cal: -branch needs a snapshot file\n")
			return exitUsage
		}
		for _, name := range []string{"seed", "resume", "print-config"} {
			if flagSet(fs, name) {
				fmt.Fprintf(stderr, "cal: -%s cannot be used with -branch: put changed values into the -config file\n", name)
				return exitUsage
			}
		}
	}
	if flagSet(fs, "resume") {
		if *resume == "" {
			fmt.Fprintf(stderr, "cal: -resume needs a run directory\n")
			return exitUsage
		}
		for _, name := range []string{"config", "seed", "runs", "print-config"} {
			if flagSet(fs, name) {
				fmt.Fprintf(stderr, "cal: -%s cannot be used with -resume: the run keeps its configuration and directory\n", name)
				return exitUsage
			}
		}
	}

	cfg := runner.DefaultConfig
	var parent string
	if *branch != "" {
		var err error
		if parent, _, cfg, err = runner.ParentSnapshot(*branch); err != nil {
			fmt.Fprintf(stderr, "cal: %v\n", err)
			return exitUsage
		}
	}
	if *configPath != "" {
		f, err := os.Open(*configPath)
		if err != nil {
			fmt.Fprintf(stderr, "cal: %v\n", err)
			return exitUsage
		}
		cfg, err = runner.LoadConfigOver(cfg, f)
		f.Close()
		if err != nil {
			fmt.Fprintf(stderr, "cal: %s: %v\n", *configPath, err)
			return exitUsage
		}
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "ticks":
			cfg.Ticks = *ticks
		case "seed":
			cfg.World.Seed = *seed
		}
	})
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(stderr, "cal: %v\n", err)
		return exitUsage
	}
	if *printConfig {
		b, _ := json.MarshalIndent(cfg, "", "  ")
		fmt.Fprintf(stdout, "%s\n", b)
		return exitOK
	}

	opt := runner.Options{Progress: stdout, Every: *every, TickDelay: *tickDelay}
	var obs *visualizer.Server
	var served chan error
	stopServing := func() {}
	if *serve != "" {
		ln, err := visualizer.Listen(*serve)
		if err != nil {
			fmt.Fprintf(stderr, "cal: %v\n", err)
			if errors.Is(err, visualizer.ErrNotLoopback) {
				return exitUsage
			}
			return exitFailure
		}
		obs = visualizer.New()
		opt.Observer = obs
		if !flagSet(fs, "tick-delay") {
			opt.TickDelay = 100 * time.Millisecond
		}
		sctx, cancel := context.WithCancel(context.Background())
		served = make(chan error, 1)
		go func() { served <- obs.Serve(sctx, ln) }()
		stopServing = func() { cancel(); <-served }
		defer stopServing()
		fmt.Fprintf(stdout, "observer: http://%s/\n", ln.Addr())
	}

	var sum runner.Summary
	var err error
	dir := *resume
	if dir != "" {
		resumeTicks := uint64(0)
		if flagSet(fs, "ticks") {
			resumeTicks = *ticks
		}
		sum, err = runner.Resume(ctx, dir, resumeTicks, opt)
		if err != nil && sum.Stopped == "" {
			fmt.Fprintf(stderr, "cal: %v\n", err)
			if errors.Is(err, runner.ErrInvalidConfig) || errors.Is(err, runner.ErrSnapshot) {
				return exitUsage
			}
			return exitFailure
		}
	} else {
		if err := os.MkdirAll(*runs, 0o755); err != nil {
			fmt.Fprintf(stderr, "cal: %v\n", err)
			return exitFailure
		}
		start := func(dir string) (runner.Summary, error) { return runner.Run(ctx, cfg, dir, opt) }
		name := runner.DirName(cfg.World.Seed, time.Now())
		if *branch != "" {
			start = func(dir string) (runner.Summary, error) { return runner.Branch(ctx, *branch, cfg, dir, *reason, opt) }
			name = runner.BranchDirName(parent, *branch, time.Now())
		}
		// Runs started in the same second get the suffixes -2, -3, ...
		dir = filepath.Join(*runs, name)
		sum, err = start(dir)
		for i := 2; i <= 1000 && errors.Is(err, os.ErrExist) && sum.Stopped == ""; i++ {
			dir = filepath.Join(*runs, fmt.Sprintf("%s-%d", name, i))
			sum, err = start(dir)
		}
		if err != nil && sum.Stopped == "" && *branch != "" {
			fmt.Fprintf(stderr, "cal: %v\n", err) // the branch directory is removed
			if errors.Is(err, runner.ErrInvalidConfig) || errors.Is(err, runner.ErrSnapshot) {
				return exitUsage
			}
			return exitFailure
		}
	}
	if err != nil && sum.Stopped == "" {
		if _, serr := os.Stat(dir); serr == nil && !errors.Is(err, os.ErrExist) {
			fmt.Fprintf(stderr, "cal: incomplete run directory: %s\n", dir)
		}
		fmt.Fprintf(stderr, "cal: %v\n", err)
		if errors.Is(err, runner.ErrInvalidConfig) {
			return exitUsage
		}
		return exitFailure
	}
	s := sum.Stats
	fmt.Fprintf(stdout, "stopped: %s after %d ticks\n", sum.Stopped, s.Tick)
	fmt.Fprintf(stdout, "population %d, families %d, max generation %d\n", s.Population, sum.Families, sum.MaxGeneration)
	fmt.Fprintf(stdout, "births %d, deaths %d, immigrants %d\n", s.Births, s.Deaths, s.Immigrants)
	fmt.Fprintf(stdout, "records %d in %d niches\n", s.Records, sum.Niches)
	fmt.Fprintf(stdout, "results: %s\n", dir)
	if sum.Stopped == runner.StopFrozen && err == nil {
		for _, t := range sum.Freeze {
			fmt.Fprintf(stdout, "freeze: %s: %s\n", t.Name, t.Detail)
		}
		fmt.Fprintf(stdout, "report: %s\n", filepath.Join(dir, runner.FreezeFile(s.Tick)))
		fmt.Fprintf(stdout, "decide: cal -resume %s, cal -branch %s, or cal -archive-run %s\n", dir,
			filepath.Join(dir, runner.SnapshotDir, runner.SnapshotFile(s.Tick)), dir)
	}
	if obs != nil && err == nil && sum.Stopped != runner.StopInterrupted {
		fmt.Fprintf(stdout, "observer keeps showing the final state; Ctrl+C to exit\n")
		select {
		case <-ctx.Done():
		case serr := <-served:
			served <- serr // let stopServing return
			if serr != nil {
				fmt.Fprintf(stderr, "cal: observer stopped: %v\n", serr)
				return exitFailure
			}
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "cal: %v\n", err)
		return exitFailure
	}
	if sum.Stopped == runner.StopInterrupted {
		return exitInterrupted
	}
	return exitOK
}
