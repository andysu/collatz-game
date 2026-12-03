package runner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/andysu/collatz-game/tasks"
)

// Measuring a snapshot writes only its report; the run is unchanged and can
// be resumed.
func TestMeasureSnapshot(t *testing.T) {
	_, parent := branchParent(t)
	before := dirDigest(t, parent)
	snap := filepath.Join(parent, SnapshotDir, "tick-000000000040.json.gz")
	opt := MeasureOptions{HiddenSeed: 7, PerLevel: 4, Runs: 8, Now: fixed}
	rep, path, err := Measure(context.Background(), snap, opt)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != filepath.Join(parent, MeasureDir) || !strings.HasPrefix(filepath.Base(path), "tick-000000000040-") {
		t.Fatalf("report path %s", path)
	}
	after := dirDigest(t, parent)
	delete(after, path)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("measuring changed the run")
	}
	var stored MeasureReport
	b, _ := os.ReadFile(path)
	if err := json.Unmarshal(b, &stored); err != nil || !reflect.DeepEqual(stored, rep) {
		t.Fatalf("stored report differs: %v", err)
	}
	m, _ := ReadManifest(parent)
	if rep.Tick != 40 || rep.StateHash != m[1].StateHash || len(rep.Sets) != 3 || rep.Organisms == 0 {
		t.Fatalf("report %+v", rep)
	}
	for i, set := range tasks.Sets {
		r := rep.Sets[i]
		if r.Set != set || r.Levels != 2 || r.PerLevel != 4 || r.Genomes == 0 || r.Genomes > rep.Organisms {
			t.Fatalf("set %d: %+v", i, r)
		}
	}
	if rep.Sets[0].Seed != 0 || rep.Sets[1].Seed != 4 || rep.Sets[2].Seed != 7 {
		t.Fatalf("seeds %d %d %d", rep.Sets[0].Seed, rep.Sets[1].Seed, rep.Sets[2].Seed)
	}
	if _, second, err := Measure(context.Background(), snap, opt); err != nil || second == path {
		t.Fatalf("a second report of the same second: %s, %v", second, err)
	}
	if _, err := Resume(context.Background(), parent, 2, Options{Now: fixed}); err != nil {
		t.Fatalf("resume after a measurement: %v", err)
	}
	for _, sets := range [][]string{{"active"}, {"anchor", "anchor"}} {
		if _, _, err := Measure(context.Background(), snap, MeasureOptions{Sets: sets}); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("sets %v: %v", sets, err)
		}
	}
	reports, _ := os.ReadDir(filepath.Join(parent, MeasureDir))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Measure(ctx, snap, opt); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if again, _ := os.ReadDir(filepath.Join(parent, MeasureDir)); len(again) != len(reports) {
		t.Fatal("a cancelled measurement wrote a report")
	}
	if _, _, err := Measure(context.Background(), filepath.Join(parent, "x.json.gz"), opt); !errors.Is(err, ErrSnapshot) {
		t.Fatalf("not a snapshot: %v", err)
	}
}
