package runner

import (
	"context"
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

// ProgressOptions set a progress report of a snapshot.
type ProgressOptions struct {
	RandomSeed *uint64 // seed of the random search; nil: the world seed
	RandomCap  int     // if positive, the most evaluations of the search in a bucket; 0: as many as the world
}

// Progress measures the run at a snapshot against the scientific goal
// (docs/ARCH.md 32.1, item 8.11.2) and writes progress-<tick>.json to the run
// directory: the niche records against the exact maxima or a random search
// with the world's number of evaluations, the coverage by P1 certificates
// and the state of the goal. The records are those of the discovery ledger
// at the snapshot, the results those of knowledge.jsonl written at or before
// its tick, with their latest status. The world is restored only to read its
// counters; the run files stay as they are. Cancelling ctx stops the random
// search with ctx.Err() and writes nothing.
func Progress(ctx context.Context, snapshot string, opt ProgressOptions) (sci.Report, string, error) {
	dir, e, cfg, err := ParentSnapshot(snapshot)
	if err != nil {
		return sci.Report{}, "", err
	}
	prior, err := ledgerPrefix(filepath.Join(dir, "ledger.jsonl"), e)
	if err != nil {
		return sci.Report{}, "", err
	}
	ev, err := evaluator.New(cfg.Evaluator, ledger.NewWriter(io.Discard, nil), time.Now, prior)
	if err != nil {
		return sci.Report{}, "", err
	}
	w, err := readSnapshot(dir, e, ev, nil)
	if err != nil {
		return sci.Report{}, "", err
	}
	entries, err := readArchive(filepath.Join(dir, KnowledgeFile))
	if err != nil {
		return sci.Report{}, "", err
	}
	seed := w.Config().Seed
	if opt.RandomSeed != nil {
		seed = *opt.RandomSeed
	}
	rep, err := sci.Full(ctx, progressInput(w, ev, entries), sci.RandomOptions{
		Seed: seed, Submissions: w.Stats().Submissions, Cap: opt.RandomCap, Evaluator: cfg.Evaluator})
	if ctx.Err() != nil {
		return sci.Report{}, "", ctx.Err()
	}
	if err != nil {
		return sci.Report{}, "", err
	}
	path, err := writeNewJSON(dir, fmt.Sprintf("progress-%012d", e.Tick), rep)
	return rep, path, err
}

// progressInput collects what a progress report is made from.
func progressInput(w *ecosystem.World, ev *evaluator.Evaluator, entries []knowledge.Entry) sci.Input {
	s := w.Stats()
	return sci.Input{Tick: s.Tick, Records: ev.Records(), BucketBits: ev.BucketBits(), Knowledge: entries,
		Population: s.Population, P1Level: s.Tasks.P1.Level}
}

// ledgerPrefix reads the records of the discovery ledger at the snapshot e.
func ledgerPrefix(path string, e SnapshotEntry) ([]ledger.Record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSnapshot, err)
	}
	defer f.Close()
	recs, err := ledger.ReadAll(f)
	if uint64(len(recs)) < e.LedgerRecords {
		if err == nil {
			err = errors.New("too few records")
		}
		return nil, fmt.Errorf("%w: ledger.jsonl: %w", ErrSnapshot, err)
	}
	recs = recs[:e.LedgerRecords]
	last := ""
	if len(recs) > 0 {
		last = recs[len(recs)-1].Hash
	}
	if last != e.LedgerLastHash {
		return nil, fmt.Errorf("%w: ledger.jsonl differs from the snapshot of tick %d", ErrSnapshot, e.Tick)
	}
	return recs, nil
}

// readArchive reads the archive of a run that may still be writing it: an
// unfinished last line is left out.
func readArchive(path string) ([]knowledge.Entry, error) {
	entries, _, err := knowledge.ReadFile(path)
	if err != nil && !errors.Is(err, knowledge.ErrTruncated) {
		return nil, fmt.Errorf("runner: %s: %w", KnowledgeFile, err)
	}
	return entries, nil
}

// writeNewJSON writes v to <name>.json in dir, or to <name>-2.json, -3, ...
// if that exists. The name is taken by creating the file, so parallel
// writers do not collide.
func writeNewJSON(dir, name string, v any) (string, error) {
	for i := 1; i <= 1000; i++ {
		path := filepath.Join(dir, name+".json")
		if i > 1 {
			path = filepath.Join(dir, fmt.Sprintf("%s-%d.json", name, i))
		}
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("runner: %w", err)
		}
		f.Close()
		if err := writeJSON(path, v); err != nil {
			os.Remove(path)
			return "", err
		}
		return path, nil
	}
	return "", fmt.Errorf("runner: too many reports named %s", name)
}
