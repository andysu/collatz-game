package ecosystem

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/andysu/collatz-game/dsl"
	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/ledger"
)

func v2Config() Config {
	c := smallConfig()
	c.Genome.Format = 2
	c.MaxAge = 40
	c.VM.Fuel, c.VM.MaxSteps = 500, 500
	c.ReproduceThreshold, c.BirthCost, c.CopyCost, c.EnergyCap = 5_000, 100, 1, 64
	return c
}

// placeV2 puts a format 2 organism with the given S-form into a free slot.
func placeV2(t *testing.T, w *World, text string, energy int64, slot int) *Organism {
	t.Helper()
	d, err := dsl.Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	d, w.nextModule = d.Renumber(w.nextModule)
	g, err := genome.FromV2(d)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.Index(w.free, slot)
	w.free = slices.Delete(w.free, i, i+1)
	o := w.newOrganism(g, energy, slot, uint64(slot)+1, nil)
	w.stats.InitialEnergy += energy
	w.sortAlive()
	return o
}

const submitter = `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (submit (add 27 (mul 2 s0)))))`

// v2World: random format 2 founders and a rich submitter that feeds births.
func v2World(t *testing.T) (*World, *memSink, *bytes.Buffer) {
	t.Helper()
	w, sink, led := newWorld(t, v2Config())
	placeV2(t, w, submitter, 1<<40, w.free[0])
	return w, sink, led
}

func TestFormat2World(t *testing.T) {
	w, sink, led := v2World(t)
	for i := 0; i < 200 && w.Stats().Population > 0; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
		checkInvariants(t, w)
	}
	s := w.Stats()
	m := s.Mutations
	if s.Births < 100 || s.Records == 0 || m == nil || led.Len() == 0 {
		t.Fatalf("too quiet: %+v", s)
	}
	births, kinds, failed := 0, map[string]uint64{}, 0
	for _, e := range sink.events {
		switch e.Kind {
		case EventBirth:
			births++
			if e.Attempts < 1 || len(e.Mutations) != 0 || e.Genome.Format() != 2 {
				t.Fatalf("birth event %+v", e)
			}
			for _, x := range e.ModuleMutations {
				kinds[x.Kind]++
			}
		case EventBirthFailed:
			failed++
		}
	}
	var classes uint64
	for _, c := range m.Classes {
		classes += c
	}
	var sum uint64
	for _, v := range m.Kinds {
		sum += v
	}
	if uint64(births) != s.Births || uint64(failed) != m.Invalid || !reflect.DeepEqual(kinds, m.Kinds) ||
		classes != sum || m.Attempts != s.Births+m.Invalid+m.Retries || len(m.Kinds) < 8 {
		t.Fatalf("mutation counters %+v; %d births, %d failed, kinds %v", m, births, failed, kinds)
	}
	for _, o := range w.alive {
		if err := o.Genome.Validate(w.cfg.Genome); err != nil {
			t.Fatal(err)
		}
		for _, mod := range o.Genome.V2.Modules {
			if mod.ID >= w.nextModule {
				t.Fatalf("module id %d not below the counter %d", mod.ID, w.nextModule)
			}
		}
	}
	t.Logf("births %d, records %d, mutations %+v", s.Births, s.Records, *m)
}

func TestFormat2Determinism(t *testing.T) {
	a, _, la := v2World(t)
	b, _, lb := v2World(t)
	for i := 0; i < 120; i++ {
		if a.StateHash() != b.StateHash() {
			t.Fatalf("tick %d: states differ", i)
		}
		if err := a.Step(); err != nil {
			t.Fatal(err)
		}
		if err := b.Step(); err != nil {
			t.Fatal(err)
		}
	}
	if a.StateHash() != b.StateHash() || !bytes.Equal(la.Bytes(), lb.Bytes()) {
		t.Fatal("final states or ledgers differ")
	}
	// The format 2 counters are part of the state hash.
	h := a.StateHash()
	a.stats.Mutations.Retries++
	if a.StateHash() == h {
		t.Fatal("the mutation counters are not in the state hash")
	}
}

func TestFormat2SnapshotContinues(t *testing.T) {
	w, sink, led := v2World(t)
	for i := 0; i < 100; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
	}
	var snap bytes.Buffer
	if err := w.WriteSnapshot(&snap); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(snap.String(), `"next_module":`) || !strings.Contains(snap.String(), `"mutations":`) {
		t.Fatal("the snapshot lacks the format 2 state")
	}
	r, rsink := restoreFrom(t, snap.Bytes(), led.Bytes())
	if r.StateHash() != w.StateHash() || !reflect.DeepEqual(r.Stats(), w.Stats()) {
		t.Fatal("restored state differs")
	}
	n := len(sink.events)
	for i := 0; i < 100; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
		if err := r.Step(); err != nil {
			t.Fatal(err)
		}
		if w.StateHash() != r.StateHash() {
			t.Fatalf("tick %d: the restored world diverged", w.Stats().Tick)
		}
	}
	if !reflect.DeepEqual(eventLines(t, sink.events[n:]), eventLines(t, rsink.events)) {
		t.Fatal("the restored world emitted different events")
	}
	if w.Stats().Births < 50 {
		t.Fatalf("%d births", w.Stats().Births)
	}

	// A snapshot whose counter is not above a module id is rejected.
	var s map[string]any
	json.Unmarshal(snap.Bytes(), &s)
	s["next_module"] = 1
	bad, _ := json.Marshal(s)
	ev := restoreEvaluator(t, led.Bytes())
	if _, err := Restore(bytes.NewReader(bad), ev, nil); !errors.Is(err, ErrInvalidSnapshot) {
		t.Fatalf("next_module 1: %v", err)
	}
}

// A birth whose every attempt breaks a limit fails with the reason; the
// price is paid once and the next birth draws anew.
func TestFormat2FailedBirths(t *testing.T) {
	cfg := v2Config()
	cfg.InitialPopulation = 1
	cfg.Genome.V2 = &genome.V2Config{InitModules: 1, InitDepth: 2, Mutation: dsl.DefaultMutation}
	cfg.Genome.V2.Mutation.Rate = 16
	cfg.Genome.V2.Mutation.Weights = dsl.ClassWeights{Structure: 1e-12, Module: 1}
	w, sink, _ := emptyWorld(t, cfg)
	// 1024 nodes: a full tree of seq and skip (1023 nodes) with one (submit 1).
	text := "(skip)"
	for range 9 {
		text = "(seq " + text + " " + text + ")"
	}
	text = strings.Replace(text, "(skip)", "(submit 1)", 1)
	o := placeV2(t, w, `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit `+text+`))`, 20_000, w.free[0])
	if o.Genome.Len() != dsl.MaxNodes {
		t.Fatalf("%d nodes", o.Genome.Len())
	}
	before := o.Energy
	if err := w.Step(); err != nil {
		t.Fatal(err)
	}
	s := w.Stats()
	upkeep := cfg.Upkeep + cfg.GenomeUpkeep*int64(dsl.MaxNodes)
	price := cfg.BirthCost + cfg.CopyCost*int64(dsl.MaxNodes)
	if s.UpkeepCosts != upkeep || s.ReproductionCosts != price || s.Births != 0 || s.Mutations.Invalid != 1 ||
		s.Mutations.Attempts != 4 || s.Mutations.Retries != 3 || o.Failed != 1 || o.Children != 0 {
		t.Fatalf("%+v %+v; failed %d", s, *s.Mutations, o.Failed)
	}
	if before-o.Energy != upkeep+price+s.ComputeCosts+s.VerifyCosts+s.RequestCosts-s.Rewards-s.PoolPaid {
		t.Fatalf("energy %d → %d", before, o.Energy)
	}
	var e *Event
	for i := range sink.events {
		if sink.events[i].Kind == EventBirthFailed {
			e = &sink.events[i]
		}
	}
	if e == nil || e.Organism != o.ID || e.Attempts != 4 || !strings.Contains(e.Cause, "failed birth") ||
		!strings.Contains(e.Cause, "nodes") {
		t.Fatalf("event %+v", e)
	}
	// The next birth uses the birth number 1, the first attempt of which
	// differs from that of birth 0.
	if attemptSource(1, 1, 0, 0).Uint64() == attemptSource(1, 1, 1, 0).Uint64() ||
		attemptSource(1, 1, 0, 1).Uint64() == attemptSource(1, 1, 0, 2).Uint64() {
		t.Fatal("streams repeat")
	}
}

func TestFormat2Config(t *testing.T) {
	for name, change := range map[string]func(c *Config){
		"format 3":        func(c *Config) { c.Genome.Format = 3 },
		"v2 in format 1":  func(c *Config) { c.Genome.Format = 0; c.Genome.V2 = &genome.DefaultV2 },
		"vec len":         func(c *Config) { c.VM.MaxVecLen = 2 },
		"depth":           func(c *Config) { c.VM.MaxDepth = -1 },
		"heap":            func(c *Config) { c.VM.HeapWords = 1 << 30 },
		"heap 2 words":    func(c *Config) { c.VM.HeapWords = 2 },
		"format 1 limits": func(c *Config) { c.Genome.Format = 1; c.VM.MaxVecLen = 8 },
		"copy price":      func(c *Config) { c.CopyCost = 5 }, // 100 + 5×1024 > 4998
		"init modules": func(c *Config) {
			c.Genome.V2 = &genome.V2Config{InitModules: 0, InitDepth: 4, Mutation: dsl.DefaultMutation}
		},
		"mutation weights": func(c *Config) { v := genome.DefaultV2; v.Mutation.Weights.Structure = 0; c.Genome.V2 = &v },
	} {
		c := v2Config()
		change(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := v2Config().Validate(); err != nil {
		t.Fatal(err)
	}
	// A format 1 configuration has no format 2 fields in its JSON: the
	// configuration hashes of earlier runs do not change.
	b, _ := json.Marshal(DefaultConfig)
	for _, f := range []string{`"format"`, `"v2"`, `"max_depth"`, `"max_vec_len"`, `"heap_words"`} {
		if bytes.Contains(b, []byte(f)) {
			t.Errorf("%s in the JSON of a format 1 configuration", f)
		}
	}
}

// restoreEvaluator is the evaluator of restoreFrom.
func restoreEvaluator(t *testing.T, led []byte) *evaluator.Evaluator {
	t.Helper()
	recs, err := ledger.ReadAll(bytes.NewReader(led))
	if err != nil {
		t.Fatal(err)
	}
	var last *ledger.Record
	if len(recs) > 0 {
		last = &recs[len(recs)-1]
	}
	ev, err := evaluator.New(evaluator.DefaultConfig, ledger.NewWriter(&bytes.Buffer{}, last), fixed, recs)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}
