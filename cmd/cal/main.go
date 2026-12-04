// Command cal runs the CAL world without a user interface.
//
//	cal [-config file.json] [-ticks N] [-seed S] [-runs dir] [-every N]
//	    [-serve 127.0.0.1:PORT [-tick-delay D]]
//	cal -resume <run dir> [-ticks N] [-every N] [-serve ...]
//	cal -branch <run dir>/snapshots/tick-T.json.gz [-config changes.json] [-reason text]
//	    [-ticks N] [-runs dir] [-every N] [-serve ...]
//	cal -archive-run <run dir>
//	cal -measure <run dir>/snapshots/tick-T.json.gz [-set anchor,validation,hidden]
//	    [-hidden-seed S] [-per-level N] [-levels N] [-vm-runs N]
//	cal -measure <run dir>/snapshots/tick-T.json.gz -archived [-set validation,hidden] ...
//	cal -archive <run dir> [-show HASH]
//	cal -verify <run dir> [-recheck N]
//	cal -progress <run dir>/snapshots/tick-T.json.gz [-random-seed S] [-random-cap N]
//	cal -print-config
//
// A run freezes by itself on the triggers of its configuration (section
// "freeze"): it writes a snapshot and freeze-<tick>.json and stops. A person
// then decides: -resume continues a stopped or frozen run from its last
// snapshot in the same directory for -ticks more ticks (default: the ticks of
// its config.json); -branch starts a new run directory from any snapshot of a
// run, with the parent's configuration changed by the values of -config, and
// records the parent, the snapshot, the changes and -reason in branch.json;
// -archive-run marks a run as finished in run.json; -measure runs the
// genomes of a snapshot on the measurement sets of the task families,
// isolated, and writes the report to measures/ of the run; -verify checks
// again the results in knowledge.jsonl of a run; -progress measures a
// snapshot against the scientific goal and writes progress-<tick>.json;
// -archive lists the archive of algorithms of a run and -show disassembles
// one of its genomes; -measure -archived measures the archived genomes.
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
	cryptorand "crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/andysu/collatz-game/archive"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/runner"
	"github.com/andysu/collatz-game/tasks"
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
	verify := fs.String("verify", "", "check again the results in knowledge.jsonl of the run in this directory")
	recheck := fs.Uint64("recheck", 100, "with -verify: a candidate is rechecked with this many times its budget")
	measureSnap := fs.String("measure", "", "measure the genomes of this snapshot file of a run on the measurement sets")
	sets := fs.String("set", "anchor,validation,hidden", "measurement sets, comma-separated (with -measure)")
	hiddenSeed := fs.Uint64("hidden-seed", 0, "seed of the hidden set (with -measure; default: random, printed)")
	perLevel := fs.Int("per-level", 16, "instances of each family and level (with -measure)")
	levels := fs.Int("levels", 0, "levels 1..N offered (with -measure; default: one above the highest open level)")
	vmRuns := fs.Int("vm-runs", 64, "VM runs of every genome (with -measure)")
	archived := fs.Bool("archived", false, "measure the genomes of the archive of algorithms (with -measure; default sets validation,hidden)")
	archiveDir := fs.String("archive", "", "list the archive of algorithms (archive.jsonl) of the run in this directory")
	show := fs.String("show", "", "disassemble the archived genome with this hash or hash prefix (with -archive)")
	progressSnap := fs.String("progress", "", "measure this snapshot file of a run against the scientific goal")
	randomSeed := fs.Uint64("random-seed", 0, "seed of the random search (with -progress; default: the world seed)")
	randomCap := fs.Int("random-cap", 0, "most evaluations of the random search in a bucket (with -progress; default: the world's share, no limit)")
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
	if flagSet(fs, "verify") {
		return runVerify(ctx, fs, *verify, *recheck, stdout, stderr)
	}
	if flagSet(fs, "recheck") {
		fmt.Fprintf(stderr, "cal: -recheck is used only with -verify\n")
		return exitUsage
	}
	if flagSet(fs, "progress") {
		return runProgress(ctx, fs, *progressSnap, *randomSeed, *randomCap, stdout, stderr)
	}
	for _, name := range []string{"random-seed", "random-cap"} {
		if flagSet(fs, name) {
			fmt.Fprintf(stderr, "cal: -%s is used only with -progress\n", name)
			return exitUsage
		}
	}
	if flagSet(fs, "archive") {
		return runArchive(fs, *archiveDir, *show, stdout, stderr)
	}
	if flagSet(fs, "show") {
		fmt.Fprintf(stderr, "cal: -show is used only with -archive\n")
		return exitUsage
	}
	if flagSet(fs, "measure") {
		if *archived && !flagSet(fs, "set") {
			*sets = tasks.SetValidation + "," + tasks.SetHidden
		}
		return runMeasure(ctx, fs, *measureSnap, *sets, *hiddenSeed, *perLevel, *levels, *vmRuns, *archived, stdout, stderr)
	}
	for _, name := range []string{"set", "hidden-seed", "per-level", "levels", "vm-runs", "archived"} {
		if flagSet(fs, name) {
			fmt.Fprintf(stderr, "cal: -%s is used only with -measure\n", name)
			return exitUsage
		}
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

// runVerify is cal -verify.
func runVerify(ctx context.Context, fs *flag.FlagSet, dir string, recheck uint64, stdout, stderr io.Writer) int {
	bad := false
	fs.Visit(func(f *flag.Flag) { bad = bad || f.Name != "verify" && f.Name != "recheck" })
	if bad || dir == "" || recheck < 1 {
		fmt.Fprintf(stderr, "cal: -verify takes a run directory and only -recheck (≥ 1)\n")
		return exitUsage
	}
	sum, err := runner.Verify(ctx, dir, runner.VerifyOptions{Recheck: recheck})
	if err == nil || errors.Is(err, context.Canceled) {
		fmt.Fprintf(stdout, "results %d, checked now %d: reproduced %d, rejected %d; beyond the limits of the check %d\n",
			sum.Results, sum.Checked, sum.Reproduced, sum.Rejected, sum.Skipped)
	}
	switch {
	case errors.Is(err, context.Canceled):
		fmt.Fprintf(stderr, "cal: verification interrupted; the checks done are written\n")
		return exitInterrupted
	case err != nil:
		fmt.Fprintf(stderr, "cal: %v\n", err)
		if errors.Is(err, runner.ErrRunning) || errors.Is(err, runner.ErrBusy) || errors.Is(err, runner.ErrKnowledge) || errors.Is(err, runner.ErrNoStatus) {
			return exitUsage
		}
		return exitFailure
	}
	fmt.Fprintf(stdout, "archive: %s\n", filepath.Join(dir, runner.KnowledgeFile))
	return exitOK
}

// runMeasure is cal -measure.
func runMeasure(ctx context.Context, fs *flag.FlagSet, snapshot, sets string, hiddenSeed uint64, perLevel, levels, vmRuns int, archived bool, stdout, stderr io.Writer) int {
	allowed := map[string]bool{"measure": true, "set": true, "hidden-seed": true, "per-level": true, "levels": true, "vm-runs": true, "archived": true}
	bad := ""
	fs.Visit(func(f *flag.Flag) {
		if !allowed[f.Name] && bad == "" {
			bad = f.Name
		}
	})
	if bad != "" || snapshot == "" || perLevel < 1 || levels < 0 || vmRuns < 1 {
		fmt.Fprintf(stderr, "cal: -measure takes a snapshot file and only -set, -hidden-seed, -per-level (≥ 1), -levels, -vm-runs (≥ 1), -archived\n")
		return exitUsage
	}
	opt := runner.MeasureOptions{HiddenSeed: hiddenSeed, PerLevel: perLevel, Levels: levels, Runs: vmRuns, Archived: archived}
	for _, s := range strings.Split(sets, ",") {
		if !slices.Contains(tasks.Sets, s) || slices.Contains(opt.Sets, s) {
			fmt.Fprintf(stderr, "cal: -set: %q is not one of %s, or repeated\n", s, strings.Join(tasks.Sets, ", "))
			return exitUsage
		}
		opt.Sets = append(opt.Sets, s)
	}
	if !slices.Contains(opt.Sets, tasks.SetHidden) && flagSet(fs, "hidden-seed") {
		fmt.Fprintf(stderr, "cal: -hidden-seed is used only with the hidden set in -set\n")
		return exitUsage
	}
	if slices.Contains(opt.Sets, tasks.SetHidden) && !flagSet(fs, "hidden-seed") {
		var b [8]byte
		if _, err := cryptorand.Read(b[:]); err != nil {
			fmt.Fprintf(stderr, "cal: %v\n", err)
			return exitFailure
		}
		opt.HiddenSeed = binary.LittleEndian.Uint64(b[:])
	}
	rep, path, err := runner.Measure(ctx, snapshot, opt)
	if errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "cal: measurement interrupted, no report written\n")
		return exitInterrupted
	}
	if err != nil {
		fmt.Fprintf(stderr, "cal: %v\n", err)
		if errors.Is(err, runner.ErrSnapshot) || errors.Is(err, runner.ErrInvalidConfig) {
			return exitUsage
		}
		return exitFailure
	}
	if archived {
		fmt.Fprintf(stdout, "tick %d, archived genomes\n", rep.Tick)
	} else {
		fmt.Fprintf(stdout, "tick %d, %d organisms\n", rep.Tick, rep.Organisms)
	}
	for _, r := range rep.Sets {
		fmt.Fprintf(stdout, "set %s (seed %d): %d genomes, %d instances per family and level, %d VM runs each\n",
			r.Set, r.Seed, r.Genomes, r.PerLevel, r.Runs)
		for _, c := range r.Cells {
			fmt.Fprintf(stdout, "  %s/%d: %d correct (%d repeated) of %d issued (%.1f%% of the set per genome, %.1f%% by organisms), %d solvers, best %d\n",
				c.Family, c.Level, c.Correct, c.Known, c.Issued, c.Percent, c.PopPercent, c.Solvers, c.Best)
		}
	}
	fmt.Fprintf(stdout, "report: %s\n", path)
	return exitOK
}

// runProgress is cal -progress.
func runProgress(ctx context.Context, fs *flag.FlagSet, snapshot string, seed uint64, cap int, stdout, stderr io.Writer) int {
	bad := false
	fs.Visit(func(f *flag.Flag) {
		bad = bad || f.Name != "progress" && f.Name != "random-seed" && f.Name != "random-cap"
	})
	if bad || snapshot == "" || cap < 0 {
		fmt.Fprintf(stderr, "cal: -progress takes a snapshot file and only -random-seed and -random-cap (≥ 0)\n")
		return exitUsage
	}
	opt := runner.ProgressOptions{RandomCap: cap}
	if flagSet(fs, "random-seed") {
		opt.RandomSeed = &seed
	}
	rep, path, err := runner.Progress(ctx, snapshot, opt)
	if errors.Is(err, context.Canceled) {
		fmt.Fprintf(stderr, "cal: progress measurement interrupted, no report written\n")
		return exitInterrupted
	}
	if err != nil {
		fmt.Fprintf(stderr, "cal: %v\n", err)
		if errors.Is(err, runner.ErrSnapshot) || errors.Is(err, runner.ErrInvalidConfig) {
			return exitUsage
		}
		return exitFailure
	}
	exact, atMax, compared, ahead, tied := 0, 0, 0, 0, 0
	for _, n := range rep.Niches {
		switch {
		case n.Max != "":
			exact++
			if n.Record == n.Max {
				atMax++
			}
		case n.Random != nil:
			compared++
			if n.Random.Beats {
				ahead++
			} else if n.Random.Best == n.Record {
				tied++
			}
		}
	}
	r := rep.Random
	fmt.Fprintf(stdout, "tick %d: %d niches; with a known maximum %d (at the maximum %d); compared with a random search %d (records ahead %d, equal %d)\n",
		rep.Tick, len(rep.Niches), exact, atMax, compared, ahead, tied)
	fmt.Fprintf(stdout, "random search: seed %d, %d evaluations per bucket (world %d in %d buckets", r.Seed, r.PerBucket, r.Submissions, r.Buckets)
	if r.Capped {
		fmt.Fprintf(stdout, ", cut to %d", r.Cap)
	}
	fmt.Fprintf(stdout, ")\n")
	c := rep.Coverage
	fmt.Fprintf(stdout, "P1: %d certificates (%d rejected)", c.Certificates, c.Rejected)
	if k := len(c.Depths); k > 0 {
		d := c.Depths[k-1]
		fmt.Fprintf(stdout, "; up to depth %d they cover %.4g%% of the odd numbers, at most %.4g%%", d.Depth, 100*d.Covered, 100*d.Max)
	}
	fmt.Fprintf(stdout, "\ncounterexample: %s\nproof: %s\nevolution: %s\nreport: %s\n", rep.Goal.Counterexample, rep.Goal.Proof, rep.Goal.Evolution, path)
	return exitOK
}

// runArchive is cal -archive.
func runArchive(fs *flag.FlagSet, dir, show string, stdout, stderr io.Writer) int {
	bad := false
	fs.Visit(func(f *flag.Flag) { bad = bad || f.Name != "archive" && f.Name != "show" })
	if bad || dir == "" || flagSet(fs, "show") && show == "" {
		fmt.Fprintf(stderr, "cal: -archive takes a run directory and only -show HASH\n")
		return exitUsage
	}
	if _, err := runner.ReadStatus(dir); err != nil {
		fmt.Fprintf(stderr, "cal: %v\n", err)
		return exitUsage
	}
	entries, err := runner.ReadArchiveFile(dir)
	if err != nil {
		fmt.Fprintf(stderr, "cal: %v\n", err)
		return exitFailure
	}
	if show != "" {
		var found []archive.Entry
		for _, e := range entries {
			if strings.HasPrefix(e.Hash, show) {
				found = append(found, e)
			}
		}
		if len(found) != 1 {
			fmt.Fprintf(stderr, "cal: %d archived genomes match %q\n", len(found), show)
			return exitUsage
		}
		e := found[0]
		raw, err := hex.DecodeString(e.Code)
		var g genome.Genome
		if err == nil {
			g, err = genome.Decode(raw)
		}
		if err != nil {
			fmt.Fprintf(stderr, "cal: archive entry %d: %v\n", e.Seq, err)
			return exitFailure
		}
		d := e.Descriptor
		parent := "none (a founder)"
		if e.Parent != 0 {
			parent = fmt.Sprintf("%d (genome %s)", e.Parent, e.ParentHash)
		}
		fmt.Fprintf(stdout, "genome %s\narchived at tick %d: %s; organism %d (born %d, generation %d), parent %s, founder %d\n",
			e.Hash, e.Tick, e.Reason, e.Organism, e.Born, e.Generation, parent, e.Founder)
		unit := "instructions"
		if g.Format() == 2 {
			unit = "nodes"
		}
		fmt.Fprintf(stdout, "behavior: family %q level %d, submissions up to %d bits, fuel %.1f%%, %d %s; cell %v\n",
			d.Family, d.Level, d.SubmitBits, 100*d.FuelShare, d.Length, unit, e.Cell)
		fmt.Fprintf(stdout, "quality: %d correct answers, income %d, %d records\n\n%s", e.Quality.Correct, e.Quality.Income, e.Quality.Records, g)
		return exitOK
	}
	cells := map[archive.Cell]bool{}
	for _, e := range entries {
		cells[e.Cell] = true
	}
	fmt.Fprintf(stdout, "%d genomes in %d of %d cells\n", len(entries), len(cells), archive.GridSize)
	if len(entries) > 0 {
		fmt.Fprintf(stdout, "%5s %8s %-11s %-12s %-6s %5s %6s %5s %8s %10s %7s %5s\n",
			"seq", "tick", "reason", "hash", "family", "bits", "fuel%", "len", "correct", "income", "records", "gen")
	}
	for _, e := range entries {
		d := e.Descriptor
		fam := "-"
		if d.Family != "" {
			fam = fmt.Sprintf("%s/%d", d.Family, d.Level)
		}
		fmt.Fprintf(stdout, "%5d %8d %-11s %-12s %-6s %5d %6.1f %5d %8d %10d %7d %5d\n",
			e.Seq, e.Tick, e.Reason, e.Hash[:min(12, len(e.Hash))], fam, d.SubmitBits, 100*d.FuelShare, d.Length,
			e.Quality.Correct, e.Quality.Income, e.Quality.Records, e.Generation)
	}
	return exitOK
}
