package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/andysu/collatz-game/knowledge"
	sci "github.com/andysu/collatz-game/progress"
)

// A progress report of a snapshot uses the ledger and the results up to its
// tick and changes nothing but the report it writes.
func TestProgressSnapshot(t *testing.T) {
	cfg, parent := branchParent(t)
	// Two certificates as the world would write them, at ticks 30 and 70, and
	// an unfinished line of a writer still at work.
	kpath := filepath.Join(parent, KnowledgeFile)
	prior, _, err := knowledge.ReadFile(kpath)
	if err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(kpath, os.O_WRONLY|os.O_APPEND, 0)
	kw := knowledge.NewWriter(f, prior)
	for _, c := range []struct {
		class string
		depth int
		tick  uint64
	}{{"1", 2, 30}, {"3", 4, 70}} {
		if _, err := kw.Append(knowledge.Entry{Kind: knowledge.KindCertificate, Status: knowledge.Tested, Verifier: "test",
			Claim: knowledge.Claim{Class: c.class, Depth: c.depth}, Source: knowledge.Source{Tick: c.tick}}); err != nil {
			t.Fatal(err)
		}
	}
	f.WriteString(`{"schema":1`)
	f.Close()

	before := dirDigest(t, parent)
	snap := filepath.Join(parent, SnapshotDir, "tick-000000000040.json.gz")
	rep, path, err := Progress(context.Background(), snap, ProgressOptions{RandomCap: 8})
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(parent, "progress-000000000040.json") {
		t.Fatalf("report path %s", path)
	}
	after := dirDigest(t, parent)
	delete(after, path)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("the report changed the run")
	}
	var stored sci.Report
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &stored); err != nil || !reflect.DeepEqual(stored, rep) {
		t.Fatalf("stored report differs: %v", err)
	}
	if rep.Tick != 40 || len(rep.Niches) == 0 || rep.Random.Seed != cfg.World.Seed || rep.Random.Submissions == 0 ||
		rep.Random.PerBucket > 8 || rep.Coverage.Certificates != 1 || len(rep.Coverage.Depths) != 7 {
		t.Fatalf("report %+v", rep)
	}
	for _, n := range rep.Niches {
		if (n.Max == "") == (n.Random == nil) || n.Random != nil && n.Random.Evaluations != rep.Random.PerBucket {
			t.Fatalf("niche %+v", n)
		}
	}
	again, second, err := Progress(context.Background(), snap, ProgressOptions{RandomCap: 8})
	if err != nil || second != filepath.Join(parent, "progress-000000000040-2.json") || !reflect.DeepEqual(again, rep) {
		t.Fatalf("second report %s: %v", second, err)
	}
	seed := uint64(5)
	if other, _, err := Progress(context.Background(), snap, ProgressOptions{RandomCap: 8, RandomSeed: &seed}); err != nil || other.Random.Seed != 5 {
		t.Fatalf("seed: %v", err)
	}

	// At the last snapshot: every niche of the run and both certificates.
	end, _, err := Progress(context.Background(), filepath.Join(parent, SnapshotDir, "tick-000000000080.json.gz"), ProgressOptions{RandomCap: 1})
	if err != nil || len(end.Niches) != readSummary(t, parent).Niches || len(end.Niches) < len(rep.Niches) || end.Coverage.Certificates != 2 {
		t.Fatalf("tick 80: %v, %d niches, %+v", err, len(end.Niches), end.Coverage)
	}

	reports, _ := os.ReadDir(parent)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Progress(ctx, snap, ProgressOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if now, _ := os.ReadDir(parent); len(now) != len(reports) {
		t.Fatal("a cancelled report was written")
	}
	if _, _, err := Progress(context.Background(), filepath.Join(parent, "x.json.gz"), ProgressOptions{}); !errors.Is(err, ErrSnapshot) {
		t.Fatalf("not a snapshot: %v", err)
	}
}
