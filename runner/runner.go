// Package runner runs a CAL world without a user interface (HANDOFF.md,
// sections 17, 18): it reads the JSON configuration, steps the world for a
// number of ticks and writes the run results into one directory.
//
// A run directory holds:
//
//	config.json      effective configuration (defaults plus the file)
//	ledger.jsonl     discovery ledger, with its head anchor ledger.jsonl.head
//	events.jsonl     population event log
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

	"github.com/andysu/colatz-game/ecosystem"
	"github.com/andysu/colatz-game/evaluator"
	"github.com/andysu/colatz-game/ledger"
)

// ErrInvalidConfig is returned for a configuration that cannot be used.
var ErrInvalidConfig = errors.New("runner: invalid config")

// MaxTicks bounds the number of ticks of one run.
const MaxTicks = 1 << 40

// Config is the full run configuration. Every parameter has a default in
// DefaultConfig; a configuration file only needs the values it changes.
type Config struct {
	Ticks     uint64           `json:"ticks"`
	World     ecosystem.Config `json:"world"`
	Evaluator evaluator.Config `json:"evaluator"`
}

// DefaultConfig is the configuration used when a file does not set a value.
var DefaultConfig = Config{Ticks: 1_000, World: ecosystem.DefaultConfig, Evaluator: evaluator.DefaultConfig}

// Validate checks the configuration.
func (c Config) Validate() error {
	if c.Ticks < 1 || c.Ticks > MaxTicks {
		return fmt.Errorf("%w: ticks must be in [1, 2^40]", ErrInvalidConfig)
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

// Run creates dir (its parent must exist, dir itself must not) and runs the
// world. now stamps ledger records. Every `every` ticks a progress line goes
// to progress (every 0 or a nil writer disables this). Cancelling ctx stops
// the run between ticks. The summary is written also when a tick fails.
func Run(ctx context.Context, cfg Config, dir string, now func() time.Time, progress io.Writer, every uint64) (Summary, error) {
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
	lf, prior, err := ledger.OpenFile(filepath.Join(dir, "ledger.jsonl"))
	if err != nil {
		return sum, fmt.Errorf("runner: %w", err)
	}
	defer lf.Close()
	ef, err := os.Create(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		return sum, fmt.Errorf("runner: %w", err)
	}
	defer ef.Close()
	events := bufio.NewWriter(ef)

	ev, err := evaluator.New(cfg.Evaluator, lf, now, prior)
	if err != nil {
		return sum, err
	}
	w, err := ecosystem.New(cfg.World, ev, ecosystem.NewJSONLSink(events))
	if err != nil {
		return sum, err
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
		s := w.Stats()
		if progress != nil && every > 0 && s.Tick%every == 0 {
			fmt.Fprintf(progress, "tick %d population %d births %d deaths %d immigrants %d records %d\n",
				s.Tick, s.Population, s.Births, s.Deaths, s.Immigrants, s.Records)
		}
		if s.Population == 0 {
			sum.Stopped = StopExtinct
			break
		}
	}

	sum.Stats = w.Stats()
	sum.Niches = ev.Niches()
	families := map[uint64]bool{}
	for _, o := range w.Organisms() {
		families[o.Founder] = true
		sum.MaxGeneration = max(sum.MaxGeneration, o.Generation)
	}
	sum.Families = len(families)

	if err := events.Flush(); err != nil && runErr == nil {
		runErr = fmt.Errorf("runner: events: %w", err)
	}
	if err := ef.Close(); err != nil && runErr == nil {
		runErr = fmt.Errorf("runner: events: %w", err)
	}
	if err := writeJSON(filepath.Join(dir, "summary.json"), sum); err != nil && runErr == nil {
		runErr = err
	}
	return sum, runErr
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
