package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/ledger"
	"github.com/andysu/collatz-game/measure"
	"github.com/andysu/collatz-game/tasks"
)

// MeasureDir is the directory of measurement reports inside a run directory.
const MeasureDir = "measures"

// MeasureOptions set a measurement of a snapshot. Zero values take defaults:
// all sets, 16 instances per family and level, levels up to one above the
// highest open level, 64 VM runs per genome.
type MeasureOptions struct {
	Sets       []string
	HiddenSeed uint64 // seed of the hidden set
	PerLevel   int
	Levels     int
	Runs       int
	Now        func() time.Time // names the report; time.Now if nil
}

// MeasureReport is a report file in the measures directory of a run.
type MeasureReport struct {
	Snapshot  string           `json:"snapshot"`
	Tick      uint64           `json:"tick"`
	StateHash string           `json:"state_hash"`
	Organisms int              `json:"organisms"`
	Created   time.Time        `json:"created"`
	Sets      []measure.Report `json:"sets"`
}

// Measure runs the genomes of the living organisms of a snapshot on the
// measurement sets (docs/ARCH.md 22.7, item 7) and writes the report to
// measures/ of the run. The world is restored only to read the genomes: it
// does not run, and the run files stay as they are. Cancelling ctx stops the
// measurement with ctx.Err() and writes nothing.
func Measure(ctx context.Context, snapshot string, opt MeasureOptions) (MeasureReport, string, error) {
	for i, s := range opt.Sets {
		if !slices.Contains(tasks.Sets, s) || slices.Contains(opt.Sets[:i], s) {
			return MeasureReport{}, "", fmt.Errorf("%w: unknown or repeated set %q", ErrInvalidConfig, s)
		}
	}
	dir, e, cfg, err := ParentSnapshot(snapshot)
	if err != nil {
		return MeasureReport{}, "", err
	}
	// The world does not step: an evaluator without records is enough.
	ev, err := evaluator.New(cfg.Evaluator, ledger.NewWriter(io.Discard, nil), time.Now, nil)
	if err != nil {
		return MeasureReport{}, "", err
	}
	w, err := readSnapshot(dir, e, ev, nil)
	if err != nil {
		return MeasureReport{}, "", err
	}
	wc := w.Config()
	var genomes []measure.Genome
	index := map[string]int{}
	for _, o := range w.Organisms() {
		i, ok := index[o.GenomeHash]
		if !ok {
			i = len(genomes)
			index[o.GenomeHash] = i
			genomes = append(genomes, measure.Genome{Hash: o.GenomeHash, Code: o.Genome.Code})
		}
		genomes[i].Organisms++
	}
	if len(opt.Sets) == 0 {
		opt.Sets = tasks.Sets
	}
	if opt.PerLevel == 0 {
		opt.PerLevel = 16
	}
	if opt.Runs == 0 {
		opt.Runs = 64
	}
	if opt.Levels == 0 {
		top, st := 0, w.Stats()
		for id := tasks.ID(1); id < tasks.NumIDs; id++ {
			top = max(top, st.Tasks.Of(id).Level)
		}
		opt.Levels = min(top+1, wc.Tasks.MaxLevel)
	}
	now := time.Now
	if opt.Now != nil {
		now = opt.Now
	}
	rep := MeasureReport{Snapshot: e.File, Tick: e.Tick, StateHash: e.StateHash, Organisms: w.Stats().Population, Created: now().UTC()}
	for _, set := range opt.Sets {
		seed := opt.HiddenSeed
		if set == tasks.SetValidation {
			seed = wc.Seed
		}
		r, err := measure.Measure(ctx, wc, genomes, measure.Options{Set: set, Seed: seed, PerLevel: opt.PerLevel, Levels: opt.Levels, Runs: opt.Runs})
		if ctx.Err() != nil {
			return MeasureReport{}, "", ctx.Err()
		}
		if err != nil {
			return MeasureReport{}, "", fmt.Errorf("%w: %w", ErrInvalidConfig, err)
		}
		rep.Sets = append(rep.Sets, r)
	}
	if err := os.MkdirAll(filepath.Join(dir, MeasureDir), 0o755); err != nil {
		return MeasureReport{}, "", fmt.Errorf("runner: %w", err)
	}
	// Reports made in the same second get the suffixes -2, -3, ...; the name
	// is taken by creating the file, so parallel measurements do not collide.
	name := fmt.Sprintf("tick-%012d-%s", e.Tick, rep.Created.Format("20060102T150405Z"))
	for i := 1; i <= 1000; i++ {
		path := filepath.Join(dir, MeasureDir, name+".json")
		if i > 1 {
			path = filepath.Join(dir, MeasureDir, fmt.Sprintf("%s-%d.json", name, i))
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return MeasureReport{}, "", fmt.Errorf("runner: %w", err)
		}
		f.Close()
		if err := writeJSON(path, rep); err != nil {
			os.Remove(path)
			return MeasureReport{}, "", err
		}
		return rep, path, nil
	}
	return MeasureReport{}, "", fmt.Errorf("runner: too many reports named %s", name)
}
