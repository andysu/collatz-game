// Package runner runs a CAL world without a user interface (HANDOFF.md,
// sections 17, 18): it reads the JSON configuration, steps the world for a
// number of ticks and writes the run results into one directory.
//
// A run directory holds:
//
//	config.json      effective configuration (defaults plus the file)
//	ledger.jsonl     discovery ledger, with its head anchor ledger.jsonl.head
//	events.jsonl     population event log
//	metrics.jsonl    state of the process at tick 0, every metrics_every ticks, at snapshots and at the stop
//	candidates.jsonl new numbers that did not descend within the evaluator budget
//	genomes.jsonl    every distinct genome of the run, written when first seen
//	rewards.jsonl    every paid task answer: pool shares and P1 certificates
//	knowledge.jsonl  archive of results (records, certificates, candidates) with their status and versions
//	archive.jsonl    archive of algorithms: genomes of the MAP-Elites grid, each once (package archive)
//	summary.json     final counters
//	branch.json      of a branch: parent, snapshot, changed configuration, reason
//	run.json         status: running, frozen, stopped or archived
//	freeze-<tick>.json  report of a freeze (FreezeConfig), for analysis
//	snapshots/       world snapshots (tick-<tick>.json.gz) every snapshot_every
//	                 ticks and at the stop, listed in manifest.jsonl with the
//	                 sizes of the files above; Resume continues from the last,
//	                 Branch starts a new run directory from any of them
package runner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/knowledge"
	"github.com/andysu/collatz-game/ledger"
	sci "github.com/andysu/collatz-game/progress"
)

// ErrInvalidConfig is returned for a configuration that cannot be used.
var ErrInvalidConfig = errors.New("runner: invalid config")

// MaxTicks bounds the number of ticks of one run.
const MaxTicks = 1 << 40

// Config is the full run configuration. Every parameter has a default in
// DefaultConfig; a configuration file only needs the values it changes.
type Config struct {
	Ticks         uint64           `json:"ticks"`
	MetricsEvery  uint64           `json:"metrics_every"`  // ticks between metrics lines; 0 writes only tick 0 and the stop
	SnapshotEvery uint64           `json:"snapshot_every"` // ticks between snapshots; 0 writes one only at the stop
	Freeze        FreezeConfig     `json:"freeze"`
	Archive       ArchiveConfig    `json:"archive"` // in the configuration hash only when it differs from DefaultArchive
	World         ecosystem.Config `json:"world"`
	Evaluator     evaluator.Config `json:"evaluator"`
}

// DefaultConfig is the configuration used when a file does not set a value.
var DefaultConfig = Config{Ticks: 1_000, MetricsEvery: 100, SnapshotEvery: 10_000, Freeze: DefaultFreeze, Archive: DefaultArchive, World: ecosystem.DefaultConfig, Evaluator: evaluator.DefaultConfig}

// Validate checks the configuration.
func (c Config) Validate() error {
	if c.Ticks < 1 || c.Ticks > MaxTicks {
		return fmt.Errorf("%w: ticks must be in [1, 2^40]", ErrInvalidConfig)
	}
	if c.Archive.FamilySize < 0 || c.Archive.FamilySize > 1<<20 {
		return fmt.Errorf("%w: archive.family_size must be in [0, 2^20]", ErrInvalidConfig)
	}
	if c.MetricsEvery > MaxTicks || c.SnapshotEvery > MaxTicks {
		return fmt.Errorf("%w: metrics_every and snapshot_every must be at most 2^40", ErrInvalidConfig)
	}
	if err := c.Freeze.Validate(); err != nil {
		return err
	}
	if err := c.World.Validate(); err != nil {
		return fmt.Errorf("%w: world: %w", ErrInvalidConfig, err)
	}
	if err := c.Evaluator.Validate(); err != nil {
		return fmt.Errorf("%w: evaluator: %w", ErrInvalidConfig, err)
	}
	return nil
}

// LoadConfig reads a JSON configuration over DefaultConfig. Unknown fields,
// trailing data and invalid values are rejected.
func LoadConfig(r io.Reader) (Config, error) {
	return LoadConfigOver(DefaultConfig, r)
}

// LoadConfigOver reads a JSON configuration over base, e.g. the changes of a
// branch over the configuration of its parent.
func LoadConfigOver(base Config, r io.Reader) (Config, error) {
	c := base
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Config{}, fmt.Errorf("%w: data after the configuration object", ErrInvalidConfig)
	}
	if c.World.Genome.Format == 1 {
		c.World.Genome.Format = 0 // the same world, the same configuration hash
	}
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// Stop reasons.
const (
	StopTicks       = "ticks"       // all configured ticks ran
	StopExtinct     = "extinct"     // the population died out
	StopInterrupted = "interrupted" // the context was cancelled
	StopError       = "error"       // a tick failed; see the returned error
	StopFrozen      = "frozen"      // a freeze trigger fired; see Summary.Freeze
)

// Summary is the result of a run, also written to summary.json.
type Summary struct {
	Dir           string          `json:"dir"`
	Stopped       string          `json:"stopped"`
	Error         string          `json:"error,omitempty"`
	Freeze        []Trigger       `json:"freeze,omitempty"` // the fired triggers of a freeze
	Stats         ecosystem.Stats `json:"stats"`
	Families      int             `json:"families"` // distinct founders of the living organisms
	MaxGeneration uint64          `json:"max_generation"`
	Niches        int             `json:"niches"` // niches with a record
}

// DirName is the run directory name for a seed and start time:
// <seed>-<UTC time>, e.g. 1-20261203T120000Z.
func DirName(seed uint64, start time.Time) string {
	return fmt.Sprintf("%d-%s", seed, start.UTC().Format("20060102T150405Z"))
}

// Observer watches a run, e.g. the web observer. Emit receives every world
// event; Observe is called after the world is created, after every tick and
// once more when the run stops (stopped is then the stop reason, otherwise
// "", and triggers names the fired triggers of a freeze). Both are called
// from the goroutine running the world, so Observe may read the world; it
// must not keep references to its mutable state.
type Observer interface {
	ecosystem.EventSink
	Observe(w *ecosystem.World, niches int, stopped string, triggers []string)
}

// Options are the optional settings of Run.
type Options struct {
	Now       func() time.Time // stamps ledger records; time.Now if nil
	Progress  io.Writer        // progress lines; none if nil
	Every     uint64           // ticks between progress lines; 0 disables them
	Observer  Observer         // optional
	TickDelay time.Duration    // pause after every tick, to watch the world
}

// Run creates dir (its parent must exist, dir itself must not) and runs the
// world. Cancelling ctx stops the run between ticks. The summary is written
// also when a tick fails.
func Run(ctx context.Context, cfg Config, dir string, opt Options) (Summary, error) {
	sum := Summary{Dir: dir}
	if err := cfg.Validate(); err != nil {
		return sum, err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return sum, fmt.Errorf("runner: %w", err)
	}
	if err := writeJSON(filepath.Join(dir, "config.json"), cfg); err != nil {
		return sum, err
	}
	r, err := open(cfg, dir, opt, false)
	if err != nil {
		return sum, err
	}
	defer r.close()
	w, err := ecosystem.New(cfg.World, r.ev, r.sink)
	if err != nil {
		return sum, err
	}
	r.freeze = newFreezeState(cfg.Freeze, observe(w))
	return r.run(ctx, w, opt)
}

// Resume continues the run in dir from its last snapshot for ticks more
// ticks (0: the ticks of its config.json). The run must have stopped cleanly
// after that snapshot: its files and ledger must be exactly as the snapshot
// manifest records them; otherwise (e.g. after a crash) continue from an
// earlier snapshot in a new branch instead. New lines are appended to the run files; summary.json is
// rewritten.
func Resume(ctx context.Context, dir string, ticks uint64, opt Options) (Summary, error) {
	sum := Summary{Dir: dir}
	if st, err := ReadStatus(dir); err == nil && st.Status == StatusArchived {
		return sum, fmt.Errorf("%w: %w", ErrSnapshot, ErrArchived)
	}
	snap, err := lastSnapshot(dir)
	if err != nil {
		return sum, err
	}
	f, err := os.Open(filepath.Join(dir, "config.json"))
	if err != nil {
		return sum, fmt.Errorf("runner: %w", err)
	}
	cfg, err := LoadConfig(f)
	f.Close()
	if err != nil {
		return sum, err
	}
	if runConfigHash(cfg) != snap.ConfigHash {
		return sum, fmt.Errorf("%w: config.json differs from the configuration of the snapshot; change the configuration in a new branch", ErrSnapshot)
	}
	if ticks > 0 {
		cfg.Ticks = ticks
	}
	if err := cfg.Validate(); err != nil {
		return sum, err
	}
	// A branch that stopped before its first snapshot still has only the
	// parent's snapshot, taken with the parent's world configuration.
	return continueRun(ctx, dir, cfg, snap, snap.Reason == ReasonBranch, opt)
}

// continueRun continues the run in dir from its snapshot snap, whose entry is
// the last of the manifest. With reconfigure the world takes the world
// configuration of cfg (a branch); otherwise it must be the snapshot's.
func continueRun(ctx context.Context, dir string, cfg Config, snap SnapshotEntry, reconfigure bool, opt Options) (Summary, error) {
	sum := Summary{Dir: dir}
	if snap.MetricsTick != snap.Tick {
		// A snapshot taken without a metrics line at its tick (by a version
		// before branches): the metrics lines between them are unknown.
		return sum, fmt.Errorf("%w: metrics.jsonl ends at tick %d, the snapshot is of tick %d",
			ErrSnapshot, snap.MetricsTick, snap.Tick)
	}
	r, err := open(cfg, dir, opt, true)
	if err != nil {
		return sum, err
	}
	defer r.close()
	if err := r.matches(snap); err != nil {
		return sum, err
	}
	w, err := readSnapshot(dir, snap, r.ev, r.sink)
	if err != nil {
		return sum, err
	}
	if ecosystem.ConfigHash(w.Config()) != ecosystem.ConfigHash(cfg.World) {
		if !reconfigure {
			return sum, fmt.Errorf("%w: the snapshot was taken with another world configuration than config.json", ErrSnapshot)
		}
		if err := w.Reconfigure(cfg.World); err != nil {
			return sum, fmt.Errorf("%w: world: %w", ErrInvalidConfig, err)
		}
	}
	if w.Stats().Population == 0 {
		return sum, fmt.Errorf("%w: the population is extinct", ErrSnapshot)
	}
	if err := r.genomes.load(filepath.Join(dir, "genomes.jsonl")); err != nil {
		return sum, err
	}
	r.archive.world = w.Config() // a branch probes with its own rules
	if err := r.archive.load(dir, w); err != nil {
		return sum, err
	}
	r.metrics.prev, r.metrics.written = w.Stats(), true // the stop line of the snapshot tick is written
	r.last, r.freeze = &snap, snap.Freeze
	// Levels opened or closed by a change of rules are not progress.
	r.freeze.Progress = progressOf(w.Stats())
	return r.run(ctx, w, opt)
}

// runFiles are the open files and logs of a run.
type runFiles struct {
	cfg     Config
	dir     string
	lf      *ledger.File
	outs    outputs
	ev      *evaluator.Evaluator
	sink    tee
	metrics *metricsLog
	genomes *genomeLog
	archive *archiver
	last    *SnapshotEntry // the last snapshot of this run, if any
	freeze  FreezeState
	// The knowledge archive as it was when the run was opened.
	knowledge     []knowledge.Entry
	knowledgeEnds []int64
}

// open opens the ledger and the run files of dir: new files, or for a resumed
// run the existing ones for appending.
func open(cfg Config, dir string, opt Options, appending bool) (*runFiles, error) {
	now := opt.Now
	if now == nil {
		now = time.Now
	}
	r := &runFiles{cfg: cfg, dir: dir}
	lf, prior, err := ledger.OpenFile(filepath.Join(dir, "ledger.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("runner: %w", err)
	}
	r.lf = lf
	kpath := filepath.Join(dir, KnowledgeFile)
	if appending {
		// A run of 8.10 (8.11.2) and before has no knowledge (algorithm) archive: it starts empty.
		for _, p := range []string{kpath, filepath.Join(dir, ArchiveFile)} {
			if err := createIfMissing(p); err != nil {
				r.close()
				return nil, fmt.Errorf("runner: %w", err)
			}
		}
	}
	var enc [len(runFileNames)]*json.Encoder
	for i, name := range runFileNames {
		b, err := r.outs.open(dir, name, appending)
		if err != nil {
			r.close()
			return nil, err
		}
		enc[i] = json.NewEncoder(b)
	}
	// The archive is locked for the whole run (cal -verify appends to it too)
	// and read only then, so that the writer continues after its last entry.
	if err := lockFile(r.outs.files[5]); err != nil {
		r.close()
		return nil, err
	}
	if appending {
		if r.knowledge, r.knowledgeEnds, err = knowledge.ReadFile(kpath); err != nil {
			r.close()
			return nil, fmt.Errorf("%w: %s: %w", ErrSnapshot, KnowledgeFile, err)
		}
	}
	r.metrics = &metricsLog{enc: enc[1]}
	r.genomes = &genomeLog{enc[3], map[string]bool{}}
	r.ev, err = evaluator.New(cfg.Evaluator, lf, now, prior)
	if err != nil {
		r.close()
		return nil, err
	}
	r.sink = tee{[]ecosystem.EventSink{ecosystem.NewJSONLSink(r.outs.bufs[0]), candidateLog{enc[2], cfg.Evaluator.Budget}, r.genomes},
		rewardLog{enc[4]}, opt.Observer, nil}
	r.sink.files = append(r.sink.files, knowledgeLog{knowledge.NewWriter(r.outs.bufs[5], r.knowledge), cfg.Evaluator.Budget})
	r.archive = newArchiver(r.outs.bufs[6], cfg.World, cfg.Archive)
	r.sink.archive = r.archive
	return r, nil
}

// runFileNames are the JSON Lines files of a run, in the order of outputs.
var runFileNames = [...]string{"events.jsonl", "metrics.jsonl", "candidates.jsonl", "genomes.jsonl", "rewards.jsonl", KnowledgeFile, ArchiveFile}

// createIfMissing creates an empty file at path unless it exists.
func createIfMissing(path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return f.Close()
}

func (r *runFiles) close() {
	r.outs.close()
	r.lf.Close()
}

// run steps w for cfg.Ticks ticks and writes the results.
func (r *runFiles) run(ctx context.Context, w *ecosystem.World, opt Options) (Summary, error) {
	cfg := r.cfg
	sum := Summary{Dir: r.dir}
	if opt.Observer != nil {
		opt.Observer.Observe(w, r.ev.Niches(), "", nil)
	}
	if err := r.metrics.write(w, r.ev.Niches()); err != nil {
		return sum, fmt.Errorf("runner: metrics: %w", err)
	}
	if err := writeStatus(r.dir, RunStatus{Status: StatusRunning, Tick: w.Stats().Tick}); err != nil {
		return sum, err
	}

	sum.Stopped = StopTicks
	var runErr error
	fail := func(err error) {
		runErr = err
		sum.Stopped = StopError
		sum.Error = err.Error()
	}
	for t := uint64(0); t < cfg.Ticks; t++ {
		if ctx.Err() != nil {
			sum.Stopped = StopInterrupted
			break
		}
		if err := w.Step(); err != nil {
			fail(err)
			break
		}
		if opt.Observer != nil {
			opt.Observer.Observe(w, r.ev.Niches(), "", nil)
		}
		s := w.Stats()
		if cfg.MetricsEvery > 0 && s.Tick%cfg.MetricsEvery == 0 {
			if err := r.metrics.write(w, r.ev.Niches()); err != nil {
				fail(fmt.Errorf("runner: metrics: %w", err))
				break
			}
		}
		// The triggers see every tick before its snapshot, so that a run
		// resumed from it continues them exactly.
		fired := r.freeze.check(cfg.Freeze, observe(w))
		if cfg.SnapshotEvery > 0 && s.Tick%cfg.SnapshotEvery == 0 && len(fired) == 0 {
			// A metrics line at the snapshot tick: a run continued from the
			// snapshot (resumed or branched) starts its window there.
			if err := r.metrics.write(w, r.ev.Niches()); err != nil {
				fail(fmt.Errorf("runner: metrics: %w", err))
				break
			}
			if err := r.snapshot(w, ReasonSchedule); err != nil {
				fail(err)
				break
			}
		}
		if opt.Progress != nil && opt.Every > 0 && s.Tick%opt.Every == 0 {
			fmt.Fprintf(opt.Progress, "tick %d population %d births %d failed births %d deaths %d immigrants %d records %d pool paid %d\n",
				s.Tick, s.Population, s.Births, s.FailedBirths, s.Deaths, s.Immigrants, s.Records, s.PoolPaid)
		}
		if s.Population == 0 {
			sum.Stopped = StopExtinct
			break
		}
		if len(fired) > 0 {
			sum.Stopped, sum.Freeze = StopFrozen, fired
			break
		}
		if opt.TickDelay > 0 && t+1 < cfg.Ticks {
			select {
			case <-ctx.Done():
			case <-time.After(opt.TickDelay):
			}
		}
	}
	if opt.Observer != nil {
		var names []string
		for _, t := range sum.Freeze {
			names = append(names, t.Name)
		}
		opt.Observer.Observe(w, r.ev.Niches(), sum.Stopped, names)
	}

	if err := r.metrics.write(w, r.ev.Niches()); err != nil && runErr == nil {
		runErr = fmt.Errorf("runner: metrics: %w", err)
	}
	// A failed tick may leave the world half-way through: no snapshot then.
	if sum.Stopped != StopError && runErr == nil {
		reason := ReasonStop
		if sum.Stopped == StopFrozen {
			reason = ReasonFreeze
		}
		runErr = r.snapshot(w, reason)
	}
	status := RunStatus{Status: StatusStopped, Tick: w.Stats().Tick, Stopped: sum.Stopped}
	if r.last != nil && r.last.Tick == status.Tick {
		status.Snapshot = r.last.File
	}
	if sum.Stopped == StopFrozen {
		status.Triggers = sum.Freeze
		if runErr == nil {
			report := FreezeFile(status.Tick)
			var prog sci.Report
			entries, err := readArchive(filepath.Join(r.dir, KnowledgeFile)) // flushed by the snapshot
			if err == nil {
				prog, err = sci.Short(progressInput(w, r.ev, entries))
			}
			// A failed progress measurement goes into the report; it does not undo the freeze.
			if runErr = writeJSON(filepath.Join(r.dir, report), freezeReport(w, r.ev.Niches(), sum.Freeze, r.last, prog, err)); runErr == nil {
				status.Status, status.Report = StatusFrozen, report
			}
		}
	}
	sum.Stats = w.Stats()
	sum.Niches = r.ev.Niches()
	c := countAlive(w)
	sum.Families, sum.MaxGeneration = c.families, c.maxGeneration

	if err := r.outs.close(); err != nil && runErr == nil {
		runErr = err
	}
	if runErr != nil && sum.Error == "" {
		sum.Error = runErr.Error() // a final file was not written
	}
	status.Error = sum.Error
	if err := writeJSON(filepath.Join(r.dir, "summary.json"), sum); err != nil && runErr == nil {
		runErr = err
	}
	if err := writeStatus(r.dir, status); err != nil && runErr == nil {
		runErr = err
	}
	return sum, runErr
}

// tee sends events to the run files (event log, candidates, genomes) and
// then the observer (if any). Reward events, many per tick, go only to the
// reward log. An observer error is ignored: watching must not stop the run.
type tee struct {
	files   []ecosystem.EventSink
	rewards ecosystem.EventSink
	obs     Observer
	archive *archiver // sees every event, rewards included
}

func (t tee) Emit(e ecosystem.Event) error {
	if e.Kind == ecosystem.EventReward {
		if err := t.rewards.Emit(e); err != nil {
			return err
		}
	} else {
		for _, f := range t.files {
			if err := f.Emit(e); err != nil {
				return err
			}
		}
		if t.obs != nil {
			t.obs.Emit(e)
		}
	}
	if t.archive != nil {
		return t.archive.Emit(e)
	}
	return nil
}

// outputs are the buffered JSON Lines files of a run.
type outputs struct {
	files []*os.File
	bufs  []*bufio.Writer
}

// open creates the file name in dir, or opens it for appending.
func (o *outputs) open(dir, name string, appending bool) (*bufio.Writer, error) {
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if appending {
		flags = os.O_WRONLY | os.O_APPEND
	}
	f, err := os.OpenFile(filepath.Join(dir, name), flags, 0o644)
	if err != nil {
		return nil, fmt.Errorf("runner: %w", err)
	}
	b := bufio.NewWriter(f)
	o.files, o.bufs = append(o.files, f), append(o.bufs, b)
	return b, nil
}

// close flushes and closes all files once and returns the first error.
func (o *outputs) close() error {
	var first error
	for i, f := range o.files {
		if err := o.bufs[i].Flush(); err != nil && first == nil {
			first = fmt.Errorf("runner: %s: %w", filepath.Base(f.Name()), err)
		}
		if err := f.Close(); err != nil && first == nil {
			first = fmt.Errorf("runner: %s: %w", filepath.Base(f.Name()), err)
		}
	}
	o.files, o.bufs = nil, nil
	return first
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	return writeAtomic(path, append(b, '\n'))
}
