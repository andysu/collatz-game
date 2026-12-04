package runner

import (
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/genome"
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
	Archived   bool             // measure the genomes of archive.jsonl archived at or before the snapshot tick, one organism each, instead of the living ones
	Now        func() time.Time // names the report; time.Now if nil
}

// MeasureReport is a report file in the measures directory of a run.
type MeasureReport struct {
	Snapshot  string           `json:"snapshot"`
	Tick      uint64           `json:"tick"`
	StateHash string           `json:"state_hash"`
	Organisms int              `json:"organisms"`
	Source    string           `json:"source"` // living or archive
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
	source := "living"
	if opt.Archived {
		source = "archive"
		if genomes, err = archivedGenomes(dir, e.Tick); err != nil {
			return MeasureReport{}, "", err
		}
	} else {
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
	rep := MeasureReport{Snapshot: e.File, Tick: e.Tick, StateHash: e.StateHash, Organisms: w.Stats().Population, Source: source, Created: now().UTC()}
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
	// Reports made in the same second get the suffixes -2, -3, ...
	name := fmt.Sprintf("tick-%012d-%s", e.Tick, rep.Created.Format("20060102T150405Z"))
	path, err := writeNewJSON(filepath.Join(dir, MeasureDir), name, rep)
	if err != nil {
		return MeasureReport{}, "", err
	}
	return rep, path, nil
}

// archivedGenomes returns the genomes archived in the run in dir at or
// before tick, one organism each.
func archivedGenomes(dir string, tick uint64) ([]measure.Genome, error) {
	entries, err := ReadArchiveFile(dir)
	if err != nil {
		return nil, err
	}
	var out []measure.Genome
	for _, a := range entries {
		if a.Tick > tick {
			continue
		}
		raw, err := hex.DecodeString(a.Code)
		if err != nil {
			return nil, fmt.Errorf("runner: archive entry %d: %w", a.Seq, err)
		}
		g, err := genome.Decode(raw)
		if err != nil {
			return nil, fmt.Errorf("runner: archive entry %d: %w", a.Seq, err)
		}
		out = append(out, measure.Genome{Hash: a.Hash, Code: g.Code, Organisms: 1})
	}
	return out, nil
}
