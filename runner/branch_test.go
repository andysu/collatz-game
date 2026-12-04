package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// dirDigest maps every file of dir to the SHA-256 of its content.
func dirDigest(t *testing.T, dir string) map[string][32]byte {
	t.Helper()
	out := map[string][32]byte{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		out[p] = sha256.Sum256(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func branchParent(t *testing.T) (Config, string) {
	t.Helper()
	cfg := shortConfig()
	cfg.World.Seed = 4
	cfg.Ticks, cfg.MetricsEvery, cfg.SnapshotEvery = 80, 10, 20
	dir := filepath.Join(t.TempDir(), "parent")
	if _, err := Run(context.Background(), cfg, dir, Options{Now: fixed}); err != nil {
		t.Fatal(err)
	}
	return cfg, dir
}

// A control branch (no changes) from a snapshot in the middle of a run
// repeats the rest of the parent exactly; the parent is not changed.
func TestControlBranch(t *testing.T) {
	cfg, parent := branchParent(t)
	before := dirDigest(t, parent)
	cfg.Ticks = 40
	dir := filepath.Join(t.TempDir(), "control")
	snap := filepath.Join(parent, SnapshotDir, "tick-000000000040.json.gz")
	sum, err := Branch(context.Background(), snap, cfg, dir, "control", Options{Now: fixed})
	if err != nil || sum.Stopped != StopTicks || sum.Stats != readSummary(t, parent).Stats {
		t.Fatalf("%v\n%+v\n%+v", err, sum.Stats, readSummary(t, parent).Stats)
	}
	if !reflect.DeepEqual(before, dirDigest(t, parent)) {
		t.Fatal("the branch changed its parent")
	}
	for _, name := range []string{"events.jsonl", "metrics.jsonl", "candidates.jsonl", "genomes.jsonl", "rewards.jsonl", "knowledge.jsonl", "archive.jsonl",
		"ledger.jsonl", "ledger.jsonl.head", "snapshots/tick-000000000060.json.gz", "snapshots/tick-000000000080.json.gz"} {
		a, _ := os.ReadFile(filepath.Join(parent, name))
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !bytes.Equal(a, b) {
			t.Errorf("%s differs: %v", name, err)
		}
	}
	pm, _ := ReadManifest(parent)
	bm, _ := ReadManifest(dir)
	if len(bm) != 3 || bm[0].Reason != ReasonBranch || bm[0].Tick != 40 || !reflect.DeepEqual(pm[2:], bm[1:]) {
		t.Fatalf("manifests\n%+v\n%+v", pm, bm)
	}
	var info BranchInfo
	b, _ := os.ReadFile(filepath.Join(dir, "branch.json"))
	if err := json.Unmarshal(b, &info); err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(parent)
	if info.Parent != abs || info.Tick != 40 || info.Snapshot != pm[1].File || info.SHA256 != pm[1].SHA256 ||
		info.StateHash != pm[1].StateHash || info.Reason != "control" || len(info.Changes) != 0 || !info.Created.Equal(fixed()) {
		t.Fatalf("branch.json %+v", info)
	}
	if st := readStatus(t, dir); st.Status != StatusStopped || st.Tick != 80 {
		t.Fatalf("run.json %+v", st)
	}
	// A branch is a run: it can be resumed and branched again.
	if s, err := Resume(context.Background(), dir, 5, Options{Now: fixed}); err != nil || s.Stats.Tick != 85 {
		t.Fatalf("resume of the branch: %v, %+v", err, s)
	}
}

// A branch with changed rules records the changes and runs with them.
func TestBranchChanges(t *testing.T) {
	cfg, parent := branchParent(t)
	before := dirDigest(t, parent)
	cfg.Ticks = 1
	cfg.World.MaxAge = 3
	cfg.MetricsEvery = 5
	dir := filepath.Join(t.TempDir(), "short-lives")
	sum, err := Branch(context.Background(), filepath.Join(parent, SnapshotDir, "tick-000000000040.json.gz"), cfg, dir, "shorter lives", Options{Now: fixed})
	if err != nil || sum.Stats.Tick != 41 {
		t.Fatalf("%v, %+v", err, sum)
	}
	var info BranchInfo
	b, _ := os.ReadFile(filepath.Join(dir, "branch.json"))
	json.Unmarshal(b, &info)
	if len(info.Changes) != 2 || info.Changes[0].Path != "metrics_every" || string(info.Changes[0].New) != "5" ||
		info.Changes[1].Path != "world.max_age" || string(info.Changes[1].Old) != "15" || string(info.Changes[1].New) != "3" {
		t.Fatalf("changes %+v", info.Changes)
	}
	control := cfg
	control.World.MaxAge, control.MetricsEvery = 15, 10
	cs, err := Branch(context.Background(), filepath.Join(parent, SnapshotDir, "tick-000000000040.json.gz"), control,
		filepath.Join(t.TempDir(), "control"), "", Options{Now: fixed})
	if err != nil || sum.Stats.AgeDeaths <= cs.Stats.AgeDeaths {
		t.Fatalf("max_age 3 did not take effect: %d age deaths, control %d (%v)", sum.Stats.AgeDeaths, cs.Stats.AgeDeaths, err)
	}
	if !reflect.DeepEqual(before, dirDigest(t, parent)) {
		t.Fatal("the branch changed its parent")
	}
}

// A branch that cannot start leaves nothing behind.
func TestBranchRejects(t *testing.T) {
	cfg, parent := branchParent(t)
	base := t.TempDir()
	snap := filepath.Join(parent, SnapshotDir, "tick-000000000040.json.gz")

	bad := cfg
	bad.World.Slots++
	dir := filepath.Join(base, "slots")
	if _, err := Branch(context.Background(), snap, bad, dir, "", Options{Now: fixed}); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("changed slots: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed branch left %s", dir)
	}
	for name, path := range map[string]string{
		"not in a run":     filepath.Join(base, "tick-000000000040.json.gz"),
		"not in manifest":  filepath.Join(parent, SnapshotDir, "tick-000000000041.json.gz"),
		"missing manifest": filepath.Join(base, SnapshotDir, "tick-000000000040.json.gz"),
	} {
		if _, err := Branch(context.Background(), path, cfg, filepath.Join(base, "x"), "", Options{Now: fixed}); !errors.Is(err, ErrSnapshot) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Branch(context.Background(), snap, cfg, base, "", Options{Now: fixed}); !errors.Is(err, os.ErrExist) {
		t.Errorf("existing directory: %v", err)
	}

	// A parent whose history was cut short after the snapshot was taken.
	os.Truncate(filepath.Join(parent, "events.jsonl"), 10)
	dir = filepath.Join(base, "cut")
	if _, err := Branch(context.Background(), snap, cfg, dir, "", Options{Now: fixed}); !errors.Is(err, ErrSnapshot) {
		t.Errorf("short parent file: %v", err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a failed branch left %s", dir)
	}
}

// A branch with changed rules that stopped before its first tick is resumed
// with its rules.
func TestResumeBranchBeforeFirstTick(t *testing.T) {
	cfg, parent := branchParent(t)
	cfg.World.MaxAge = 3
	dir := filepath.Join(t.TempDir(), "b")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sum, err := Branch(ctx, filepath.Join(parent, SnapshotDir, "tick-000000000040.json.gz"), cfg, dir, "", Options{Now: fixed})
	if err != nil || sum.Stopped != StopInterrupted || sum.Stats.Tick != 40 {
		t.Fatalf("%v, %+v", err, sum)
	}
	if s, err := Resume(context.Background(), dir, 2, Options{Now: fixed}); err != nil || s.Stats.Tick != 42 {
		t.Fatalf("resume: %v, %+v", err, s)
	}
}

// A branch cannot be made inside its parent; its name comes from the
// parent's absolute path.
func TestBranchInsideParent(t *testing.T) {
	cfg, parent := branchParent(t)
	before := dirDigest(t, parent)
	snap := filepath.Join(parent, SnapshotDir, "tick-000000000040.json.gz")
	if _, err := Branch(context.Background(), snap, cfg, filepath.Join(parent, "runs"), "", Options{Now: fixed}); !errors.Is(err, ErrSnapshot) {
		t.Fatalf("branch inside the parent: %v", err)
	}
	if !reflect.DeepEqual(before, dirDigest(t, parent)) {
		t.Fatal("the parent changed")
	}
	if _, err := os.Stat(filepath.Join(parent, "runs")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a directory was left in the parent")
	}
	t.Chdir(parent)
	if name := BranchDirName(".", filepath.Join(SnapshotDir, "tick-000000000040.json.gz"), fixed()); name != "parent-b40-20261203T120000Z" {
		t.Fatalf("name %q", name)
	}
}
