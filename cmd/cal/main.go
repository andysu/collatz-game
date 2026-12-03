// Command cal runs the CAL world without a user interface.
//
//	cal [-config file.json] [-ticks N] [-seed S] [-runs dir] [-every N]
//	cal -print-config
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

	"github.com/andysu/colatz-game/runner"
)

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
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "cal: unexpected arguments: %v\n", fs.Args())
		return exitUsage
	}

	cfg := runner.DefaultConfig
	if *configPath != "" {
		f, err := os.Open(*configPath)
		if err != nil {
			fmt.Fprintf(stderr, "cal: %v\n", err)
			return exitUsage
		}
		cfg, err = runner.LoadConfig(f)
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

	if err := os.MkdirAll(*runs, 0o755); err != nil {
		fmt.Fprintf(stderr, "cal: %v\n", err)
		return exitFailure
	}
	// Runs started in the same second get the suffixes -2, -3, ...
	name := runner.DirName(cfg.World.Seed, time.Now())
	dir := filepath.Join(*runs, name)
	sum, err := runner.Run(ctx, cfg, dir, time.Now, stdout, *every)
	for i := 2; i <= 1000 && errors.Is(err, os.ErrExist) && sum.Stopped == ""; i++ {
		dir = filepath.Join(*runs, fmt.Sprintf("%s-%d", name, i))
		sum, err = runner.Run(ctx, cfg, dir, time.Now, stdout, *every)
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
	if err != nil {
		fmt.Fprintf(stderr, "cal: %v\n", err)
		return exitFailure
	}
	if sum.Stopped == runner.StopInterrupted {
		return exitInterrupted
	}
	return exitOK
}
