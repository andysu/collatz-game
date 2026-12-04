package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/ledger"
	sci "github.com/andysu/collatz-game/progress"
)

func names(ts []Trigger) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.Name)
	}
	return out
}

func fires(t *testing.T, st *FreezeState, c FreezeConfig, o observation, want ...string) {
	t.Helper()
	got := names(st.check(c, o))
	if len(got) != len(want) {
		t.Fatalf("tick %d: fired %v, want %v", o.tick, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("tick %d: fired %v, want %v", o.tick, got, want)
		}
	}
}

func TestFreezeTriggers(t *testing.T) {
	obs := func(tick uint64, pop int) observation {
		return observation{tick: tick, population: pop, slots: 100, leader: 1, leaderCount: pop / 2, pool: 10}
	}

	t.Run("schedule", func(t *testing.T) {
		c := FreezeConfig{Every: 5}
		st := newFreezeState(c, obs(0, 50))
		fires(t, &st, c, obs(4, 50))
		fires(t, &st, c, obs(5, 50), TriggerSchedule)
		fires(t, &st, c, obs(10, 50), TriggerSchedule)
	})

	t.Run("population", func(t *testing.T) {
		c := FreezeConfig{PopulationPercent: 5}
		st := newFreezeState(c, obs(0, 3)) // below from the start: not armed
		fires(t, &st, c, obs(1, 4))
		fires(t, &st, c, obs(2, 5)) // 5 of 100 is not below 5 %
		fires(t, &st, c, obs(3, 4), TriggerPopulation)
		fires(t, &st, c, obs(4, 2)) // fired once until it recovers
		fires(t, &st, c, obs(5, 9))
		fires(t, &st, c, obs(6, 1), TriggerPopulation)
	})

	t.Run("stagnation", func(t *testing.T) {
		c := FreezeConfig{StagnationTicks: 10}
		st := newFreezeState(c, obs(0, 50))
		fires(t, &st, c, obs(9, 50))
		o := obs(10, 50)
		o.progress.Records = 1 // progress at tick 10
		fires(t, &st, c, o)
		for _, step := range []struct {
			tick uint64
			p    progress
		}{{tick: 12, p: progress{Records: 1, Levels: 1}}, {tick: 13, p: progress{Records: 1, Levels: 1, Certificates: 1}},
			{tick: 14, p: progress{Records: 1, Levels: 1, Certificates: 1, PoolPaid: 5}}} {
			o = obs(step.tick, 50)
			o.progress = step.p
			fires(t, &st, c, o)
			if st.ProgressTick != step.tick {
				t.Fatalf("progress %+v not seen", step.p)
			}
		}
		o.tick = 23
		fires(t, &st, c, o)
		o.tick = 24
		fires(t, &st, c, o, TriggerStagnation)
		o.tick = 33
		fires(t, &st, c, o)
		o.tick = 34
		fires(t, &st, c, o, TriggerStagnation)
	})

	t.Run("dominance", func(t *testing.T) {
		c := FreezeConfig{DominancePercent: 90, DominanceTicks: 5}
		st := newFreezeState(c, obs(0, 50))
		dom := func(tick uint64, leader uint64, count int) observation {
			o := obs(tick, 50)
			o.leader, o.leaderCount = leader, count
			return o
		}
		fires(t, &st, c, dom(1, 7, 45)) // 90 %: dominates since tick 1
		fires(t, &st, c, dom(5, 7, 50))
		fires(t, &st, c, dom(6, 8, 49)) // another family: since tick 6
		fires(t, &st, c, dom(10, 8, 49))
		fires(t, &st, c, dom(11, 8, 49), TriggerDominance)
		fires(t, &st, c, dom(12, 8, 44)) // 88 %: the window ends
		fires(t, &st, c, dom(13, 8, 49))
		fires(t, &st, c, dom(17, 8, 49))
		fires(t, &st, c, dom(18, 8, 49), TriggerDominance)
	})

	t.Run("economy", func(t *testing.T) {
		c := FreezeConfig{PoolUsePercent: 10, PoolTicks: 10}
		st := newFreezeState(c, obs(0, 50))
		o := obs(10, 50)
		o.poolPaid = 10 // 10 of 100: not below 10 %
		fires(t, &st, c, o)
		o = obs(19, 50)
		o.poolPaid = 10
		fires(t, &st, c, o)
		o.tick, o.poolPaid = 20, 19
		fires(t, &st, c, o, TriggerEconomy)
		o.pool = 0 // no pool: off
		o.tick = 30
		fires(t, &st, c, o)
	})

	t.Run("off keeps state current", func(t *testing.T) {
		off := FreezeConfig{}
		st := newFreezeState(off, obs(0, 2))
		for tick := uint64(1); tick <= 30; tick++ {
			o := obs(tick, 2)
			o.leaderCount = 2
			fires(t, &st, off, o)
		}
		on := FreezeConfig{PopulationPercent: 5, DominancePercent: 90, DominanceTicks: 5, PoolUsePercent: 10, PoolTicks: 10}
		o := obs(31, 2)
		o.leaderCount = 2
		// The population is still below 5 % and it was below when the
		// trigger was turned on: armed, so it fires once; dominance and the
		// pool start their windows now.
		fires(t, &st, on, o, TriggerPopulation)
		if st.DominantSince != 31 || st.PoolWindowStart != 30 {
			t.Fatalf("state %+v", st)
		}
	})

	t.Run("several", func(t *testing.T) {
		c := FreezeConfig{Every: 10, StagnationTicks: 10}
		st := newFreezeState(c, obs(0, 50))
		fires(t, &st, c, obs(10, 50), TriggerSchedule, TriggerStagnation)
	})
}

func TestFreezeConfigValidate(t *testing.T) {
	for name, c := range map[string]FreezeConfig{
		"population":     {PopulationPercent: 101},
		"dominance":      {DominancePercent: -1},
		"dominance zero": {DominancePercent: 90},
		"pool zero":      {PoolUsePercent: 10},
		"every":          {Every: MaxTicks + 1},
	} {
		if err := c.Validate(); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := (FreezeConfig{}).Validate(); err != nil {
		t.Error(err)
	}
}

func readStatus(t *testing.T, dir string) RunStatus {
	t.Helper()
	st, err := ReadStatus(dir)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// A run freezes on its schedule with a snapshot, a report and the status
// frozen; resumed after every freeze it ends exactly like a run without
// freezes. An archived run is not resumed.
func TestFreezeResumeArchive(t *testing.T) {
	cfg := shortConfig()
	cfg.World.Seed = 4
	cfg.Ticks, cfg.MetricsEvery = 30, 10
	cfg.Freeze = FreezeConfig{Every: 10}
	base := t.TempDir()
	dir, whole := filepath.Join(base, "frozen"), filepath.Join(base, "whole")

	sum, err := Run(context.Background(), cfg, dir, Options{Now: fixed})
	if err != nil || sum.Stopped != StopFrozen || sum.Stats.Tick != 10 || len(sum.Freeze) != 1 || sum.Freeze[0].Name != TriggerSchedule {
		t.Fatalf("%v, %+v", err, sum)
	}
	if fi, err := os.Stat(filepath.Join(dir, "run.json")); err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("run.json mode: %v, %v", fi.Mode(), err)
	}
	st := readStatus(t, dir)
	if st.Status != StatusFrozen || st.Tick != 10 || st.Report != "freeze-000000000010.json" || st.Snapshot != "tick-000000000010.json.gz" ||
		len(st.Triggers) != 1 {
		t.Fatalf("run.json %+v", st)
	}
	b, err := os.ReadFile(filepath.Join(dir, st.Report))
	if err != nil {
		t.Fatal(err)
	}
	var rep FreezeReport
	if err := json.Unmarshal(b, &rep); err != nil {
		t.Fatal(err)
	}
	m, _ := ReadManifest(dir)
	last := m[len(m)-1]
	if rep.Tick != 10 || rep.Snapshot != last.File || rep.StateHash != last.StateHash || last.Reason != ReasonFreeze ||
		rep.Metrics.Window.Ticks != 10 || rep.Stats != sum.Stats || len(rep.Families) == 0 ||
		rep.Economy.PoolOffered != 10*cfg.World.Tasks.Pool || rep.Families[0].Organisms < rep.Families[len(rep.Families)-1].Organisms {
		t.Fatalf("report %+v", rep)
	}
	if p := rep.Progress; p.Tick != 10 || len(p.Niches) != sum.Niches || p.Random != nil || p.Goal.Evolution != "continues" || rep.ProgressError != "" {
		t.Fatalf("progress %+v %q", p, rep.ProgressError)
	}
	// A failed progress measurement is reported, the rest of the report stays.
	ev, _ := evaluator.New(cfg.Evaluator, ledger.NewWriter(io.Discard, nil), fixed, nil)
	w, err := readSnapshot(dir, last, ev, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bad := freezeReport(w, 0, nil, &last, sci.Report{}, errors.New("broken archive")); bad.ProgressError != "broken archive" || bad.Tick != 10 || len(bad.Families) == 0 {
		t.Fatalf("report with a progress error: %+v", bad)
	}
	total := 0
	for _, f := range rep.Families {
		total += f.Organisms
	}
	if len(rep.Families) < leadingFamilies && total != sum.Stats.Population {
		t.Fatalf("families count %d organisms of %d", total, sum.Stats.Population)
	}

	for _, tick := range []uint64{20, 30} {
		s, err := Resume(context.Background(), dir, 20, Options{Now: fixed})
		if err != nil || s.Stopped != StopFrozen || s.Stats.Tick != tick {
			t.Fatalf("resume to %d: %v, %+v", tick, err, s)
		}
		if st := readStatus(t, dir); st.Status != StatusFrozen || st.Tick != tick {
			t.Fatalf("run.json %+v", st)
		}
	}

	plain := cfg
	plain.Freeze = FreezeConfig{}
	ws, err := Run(context.Background(), plain, whole, Options{Now: fixed})
	if err != nil || ws.Stats != readSummary(t, dir).Stats {
		t.Fatalf("a run without freezes differs: %v\n%+v\n%+v", err, ws.Stats, readSummary(t, dir).Stats)
	}
	for _, name := range []string{"events.jsonl", "metrics.jsonl", "ledger.jsonl", "genomes.jsonl", "rewards.jsonl", "candidates.jsonl", "archive.jsonl"} {
		a, _ := os.ReadFile(filepath.Join(whole, name))
		b, _ := os.ReadFile(filepath.Join(dir, name))
		if !bytes.Equal(a, b) {
			t.Errorf("%s differs", name)
		}
	}
	if st := readStatus(t, whole); st.Status != StatusStopped || st.Stopped != StopTicks || st.Tick != 30 {
		t.Fatalf("run.json %+v", st)
	}

	if st, err := Archive(dir); err != nil || st.Status != StatusArchived || st.Tick != 30 {
		t.Fatalf("archive: %+v, %v", st, err)
	}
	if _, err := Resume(context.Background(), dir, 5, Options{Now: fixed}); !errors.Is(err, ErrArchived) || !errors.Is(err, ErrSnapshot) {
		t.Fatalf("resumed an archived run: %v", err)
	}
	if _, err := Archive(base); err == nil {
		t.Fatal("archived a directory without run.json")
	}
}

// The trigger state goes with the snapshot: a run stopped and resumed before
// a trigger fires freezes at the same tick as one that did not stop.
func TestFreezeStateResumes(t *testing.T) {
	cfg := shortConfig()
	cfg.World.Seed = 4
	cfg.Freeze = FreezeConfig{PoolUsePercent: 100, PoolTicks: 7}
	base := t.TempDir()
	cfg.Ticks = 20
	a, err := Run(context.Background(), cfg, filepath.Join(base, "a"), Options{Now: fixed})
	if err != nil || a.Stopped != StopFrozen || a.Stats.Tick != 7 || a.Freeze[0].Name != TriggerEconomy {
		t.Fatalf("%v, %+v", err, a)
	}
	cfg.Ticks = 5
	if _, err := Run(context.Background(), cfg, filepath.Join(base, "b"), Options{Now: fixed}); err != nil {
		t.Fatal(err)
	}
	b, err := Resume(context.Background(), filepath.Join(base, "b"), 20, Options{Now: fixed})
	if err != nil || b.Stopped != StopFrozen || b.Stats.Tick != 7 {
		t.Fatalf("resumed run: %v, %+v", err, b)
	}
}
