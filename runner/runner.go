// Package runner runs a CAL world without a user interface (HANDOFF.md,
// sections 17, 18): it reads the JSON configuration, steps the world for a
// number of ticks and writes the run results into one directory.
//
// A run directory holds:
//
//	config.json      effective configuration (defaults plus the file)
//	ledger.jsonl     discovery ledger, with its head anchor ledger.jsonl.head
//	events.jsonl     population event log
//	metrics.jsonl    state of the process at tick 0, every metrics_every ticks and at the stop
//	candidates.jsonl new numbers that did not descend within the evaluator budget
//	genomes.jsonl    every distinct genome of the run, written when first seen
//	rewards.jsonl    every correct task answer paid from the pool
//	summary.json     final counters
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
	"github.com/andysu/collatz-game/ledger"
)

// ErrInvalidConfig is returned for a configuration that cannot be used.
var ErrInvalidConfig = errors.New("runner: invalid config")

// MaxTicks bounds the number of ticks of one run.
const MaxTicks = 1 << 40

// Config is the full run configuration. Every parameter has a default in
// DefaultConfig; a configuration file only needs the values it changes.
type Config struct {
	Ticks        uint64           `json:"ticks"`
	MetricsEvery uint64           `json:"metrics_every"` // ticks between metrics lines; 0 writes only tick 0 and the stop
	World        ecosystem.Config `json:"world"`
	Evaluator    evaluator.Config `json:"evaluator"`
}

// DefaultConfig is the configuration used when a file does not set a value.
var DefaultConfig = Config{Ticks: 1_000, MetricsEvery: 100, World: ecosystem.DefaultConfig, Evaluator: evaluator.DefaultConfig}

// Validate checks the configuration.
func (c Config) Validate() error {
	if c.Ticks < 1 || c.Ticks > MaxTicks {
		return fmt.Errorf("%w: ticks must be in [1, 2^40]", ErrInvalidConfig)
	}
	if c.MetricsEvery > MaxTicks {
		return fmt.Errorf("%w: metrics_every must be at most 2^40", ErrInvalidConfig)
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
	c := DefaultConfig
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Config{}, fmt.Errorf("%w: data after the configuration object", ErrInvalidConfig)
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
)

// Summary is the result of a run, also written to summary.json.
type Summary struct {
	Dir           string          `json:"dir"`
	Stopped       string          `json:"stopped"`
	Error         string          `json:"error,omitempty"`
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
// ""). Both are called from the goroutine running the world, so Observe may
// read the world; it must not keep references to its mutable state.
type Observer interface {
	ecosystem.EventSink
	Observe(w *ecosystem.World, niches int, stopped string)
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
	now := opt.Now
	if now == nil {
		now = time.Now
	}
	if err := cfg.Validate(); err != nil {
		return sum, err
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return sum, fmt.Errorf("runner: %w", err)
	}
	if err := writeJSON(filepath.Join(dir, "config.json"), cfg); err != nil {
		return sum, err
	}
	lf, prior, err := ledger.OpenFile(filepath.Join(dir, "ledger.jsonl"))
	if err != nil {
		return sum, fmt.Errorf("runner: %w", err)
	}
	defer lf.Close()
	var outs outputs
	defer outs.close()
	events, err := outs.create(dir, "events.jsonl")
	if err != nil {
		return sum, err
	}
	metricsOut, err := outs.create(dir, "metrics.jsonl")
	if err != nil {
		return sum, err
	}
	candidatesOut, err := outs.create(dir, "candidates.jsonl")
	if err != nil {
		return sum, err
	}
	genomesOut, err := outs.create(dir, "genomes.jsonl")
	if err != nil {
		return sum, err
	}
	rewardsOut, err := outs.create(dir, "rewards.jsonl")
	if err != nil {
		return sum, err
	}
	metrics := &metricsLog{enc: json.NewEncoder(metricsOut)}

	ev, err := evaluator.New(cfg.Evaluator, lf, now, prior)
	if err != nil {
		return sum, err
	}
	sink := tee{[]ecosystem.EventSink{ecosystem.NewJSONLSink(events), candidateLog{json.NewEncoder(candidatesOut), cfg.Evaluator.Budget},
		&genomeLog{json.NewEncoder(genomesOut), map[string]bool{}}}, rewardLog{json.NewEncoder(rewardsOut)}, opt.Observer}
	w, err := ecosystem.New(cfg.World, ev, sink)
	if err != nil {
		return sum, err
	}
	if opt.Observer != nil {
		opt.Observer.Observe(w, ev.Niches(), "")
	}
	if err := metrics.write(w, ev.Niches()); err != nil {
		return sum, fmt.Errorf("runner: metrics: %w", err)
	}

	sum.Stopped = StopTicks
	var runErr error
	for t := uint64(0); t < cfg.Ticks; t++ {
		if ctx.Err() != nil {
			sum.Stopped = StopInterrupted
			break
		}
		if runErr = w.Step(); runErr != nil {
			sum.Stopped = StopError
			sum.Error = runErr.Error()
			break
		}
		if opt.Observer != nil {
			opt.Observer.Observe(w, ev.Niches(), "")
		}
		s := w.Stats()
		if cfg.MetricsEvery > 0 && s.Tick%cfg.MetricsEvery == 0 {
			if runErr = metrics.write(w, ev.Niches()); runErr != nil {
				runErr = fmt.Errorf("runner: metrics: %w", runErr)
				sum.Stopped = StopError
				sum.Error = runErr.Error()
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
		if opt.TickDelay > 0 && t+1 < cfg.Ticks {
			select {
			case <-ctx.Done():
			case <-time.After(opt.TickDelay):
			}
		}
	}
	if opt.Observer != nil {
		opt.Observer.Observe(w, ev.Niches(), sum.Stopped)
	}

	if err := metrics.write(w, ev.Niches()); err != nil && runErr == nil {
		runErr = fmt.Errorf("runner: metrics: %w", err)
	}
	sum.Stats = w.Stats()
	sum.Niches = ev.Niches()
	c := countAlive(w)
	sum.Families, sum.MaxGeneration = c.families, c.maxGeneration

	if err := outs.close(); err != nil && runErr == nil {
		runErr = err
	}
	if err := writeJSON(filepath.Join(dir, "summary.json"), sum); err != nil && runErr == nil {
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
}

func (t tee) Emit(e ecosystem.Event) error {
	if e.Kind == ecosystem.EventReward {
		return t.rewards.Emit(e)
	}
	for _, f := range t.files {
		if err := f.Emit(e); err != nil {
			return err
		}
	}
	if t.obs != nil {
		t.obs.Emit(e)
	}
	return nil
}

// outputs are the buffered JSON Lines files of a run.
type outputs struct {
	files []*os.File
	bufs  []*bufio.Writer
}

func (o *outputs) create(dir, name string) (*bufio.Writer, error) {
	f, err := os.Create(filepath.Join(dir, name))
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
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	return nil
}
