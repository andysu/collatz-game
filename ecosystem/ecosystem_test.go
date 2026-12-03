package ecosystem

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/ledger"
	"github.com/andysu/collatz-game/vm"
)

var fixed = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }

type memSink struct{ events []Event }

func (m *memSink) Emit(e Event) error { m.events = append(m.events, e); return nil }

func newWorld(t *testing.T, cfg Config) (*World, *memSink, *bytes.Buffer) {
	t.Helper()
	return newWorldWith(t, cfg, evaluator.DefaultConfig)
}

func newWorldWith(t *testing.T, cfg Config, evc evaluator.Config) (*World, *memSink, *bytes.Buffer) {
	t.Helper()
	var led bytes.Buffer
	ev, err := evaluator.New(evc, ledger.NewWriter(&led, nil), fixed, nil)
	if err != nil {
		t.Fatal(err)
	}
	sink := &memSink{}
	w, err := New(cfg, ev, sink)
	if err != nil {
		t.Fatal(err)
	}
	return w, sink, &led
}

func smallConfig() Config {
	c := DefaultConfig
	c.Width, c.Height, c.InitialPopulation = 12, 10, 40
	c.MaxAge = 300
	c.MinPopulation = 0 // tests of immigration enable it explicitly
	return c
}

// checkInvariants verifies energy accounting and grid consistency.
func checkInvariants(t *testing.T, w *World) {
	t.Helper()
	s := w.Stats()
	if s.Dissipated < 0 || s.Costs < 0 {
		t.Fatalf("tick %d: negative counters %+v", s.Tick, s)
	}
	if s.AliveEnergy != s.InitialEnergy+s.Immigration+s.Rewards-s.Costs-s.Dissipated {
		t.Fatalf("tick %d: energy %d != %d + %d + %d - %d - %d", s.Tick, s.AliveEnergy, s.InitialEnergy, s.Immigration, s.Rewards, s.Costs, s.Dissipated)
	}
	occupied := 0
	for i, o := range w.grid {
		if o == nil {
			continue
		}
		occupied++
		if o.Y*w.cfg.Width+o.X != i {
			t.Fatalf("organism %d stored at cell %d but has position (%d,%d)", o.ID, i, o.X, o.Y)
		}
	}
	if occupied != s.Population {
		t.Fatalf("%d occupied cells for %d organisms", occupied, s.Population)
	}
	for i := 1; i < len(w.alive); i++ {
		if w.alive[i-1].ID >= w.alive[i].ID {
			t.Fatal("alive list not sorted by ID")
		}
	}
	for _, o := range w.alive {
		if w.grid[o.Y*w.cfg.Width+o.X] != o || o.Energy <= 0 {
			t.Fatalf("organism %d: grid mismatch or energy %d", o.ID, o.Energy)
		}
	}
}

func TestConfigValidate(t *testing.T) {
	if err := DefaultConfig.Validate(); err != nil {
		t.Fatal(err)
	}
	mod := func(f func(*Config)) Config { c := DefaultConfig; f(&c); return c }
	for name, c := range map[string]Config{
		"zero width":       mod(func(c *Config) { c.Width = 0 }),
		"huge height":      mod(func(c *Config) { c.Height = 5000 }),
		"neighbourhood":    mod(func(c *Config) { c.Neighbourhood = "hex" }),
		"overpopulated":    mod(func(c *Config) { c.InitialPopulation = 32*32 + 1 }),
		"no population":    mod(func(c *Config) { c.InitialPopulation = 0 }),
		"no energy":        mod(func(c *Config) { c.InitialEnergy = 0 }),
		"negative upkp":    mod(func(c *Config) { c.Upkeep = -1 }),
		"threshold 1":      mod(func(c *Config) { c.ReproduceThreshold = 1 }),
		"max age 0":        mod(func(c *Config) { c.MaxAge = 0 }),
		"no fuel":          mod(func(c *Config) { c.VM.Fuel = 0 }),
		"bad genome cfg":   mod(func(c *Config) { c.Genome.MinLen = 0 }),
		"energy overflow":  mod(func(c *Config) { c.InitialEnergy = 1 << 60 }),
		"negative min":     mod(func(c *Config) { c.MinPopulation = -1 }),
		"min over initial": mod(func(c *Config) { c.MinPopulation = c.InitialPopulation + 1 }),
		"threshold big":    mod(func(c *Config) { c.ReproduceThreshold = 1<<40 + 1 }),
		"vm max bits":      mod(func(c *Config) { c.VM.MaxBits = 1<<20 + 1 }),
		"vm mem size":      mod(func(c *Config) { c.VM.MemSize = 1025 }),
		"vm submits":       mod(func(c *Config) { c.VM.MaxSubmits = 65 }),
		"vm fuel":          mod(func(c *Config) { c.VM.Fuel = 1<<32 + 1 }),
		"field memory": mod(func(c *Config) {
			c.Width, c.Height, c.InitialPopulation, c.MinPopulation, c.VM.MemSize = 4096, 4096, 100, 0, 1024
		}),
		"genome memory": mod(func(c *Config) { c.Width, c.Height, c.Genome.MaxLen = 4096, 4096, 256 }),
		"bits memory":   mod(func(c *Config) { c.VM.MaxBits, c.VM.MemSize = 1<<20, 1024 }),
		"vm costs":      mod(func(c *Config) { c.Costs.PerWord = 1<<20 + 1 }),
		"seen zero":     mod(func(c *Config) { c.SeenCapacity = 0 }),
		"seen huge":     mod(func(c *Config) { c.SeenCapacity = 1<<22 + 1 }),
	} {
		if err := c.Validate(); !errors.Is(err, ErrInvalidConfig) && !errors.Is(err, genome.ErrInvalidConfig) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
	if _, err := New(DefaultConfig, nil, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("nil evaluator: %v", err)
	}
}

func TestFounders(t *testing.T) {
	w, sink, _ := newWorld(t, smallConfig())
	if len(w.alive) != 40 || len(sink.events) != 40 {
		t.Fatalf("%d founders, %d events", len(w.alive), len(sink.events))
	}
	for _, e := range sink.events {
		if e.Kind != EventFound || e.Founder != e.Organism || e.Energy != DefaultConfig.InitialEnergy {
			t.Fatalf("founder event %+v", e)
		}
	}
	checkInvariants(t, w)
}

// activeWorld has two rich founders: one only reproduces, one also sets
// records. Their mutated descendants run arbitrary code, so a run exercises
// births, mutations, deaths, records and the ledger.
func activeWorld(t *testing.T) (*World, *memSink, *bytes.Buffer) {
	t.Helper()
	cfg := smallConfig()
	cfg.MaxAge = 40 // turnover: age deaths and many generations
	cfg.VM.Fuel, cfg.VM.MaxSteps = 500, 500
	w, sink, led := emptyWorld(t, cfg)
	place(w, []vm.Instr{{Op: vm.HALT}}, 1<<40, 0, 0)
	place(w, []vm.Instr{{Op: vm.SET, A: 1, Imm: 27}, {Op: vm.SUBMIT, A: 1}, {Op: vm.HALT}}, 1<<40, 6, 5)
	return w, sink, led
}

func TestDeterminism(t *testing.T) {
	a, _, la := activeWorld(t)
	b, _, lb := activeWorld(t)
	for i := 0; i < 150; i++ {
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
	if a.StateHash() != b.StateHash() {
		t.Fatal("final states differ")
	}
	if s := a.Stats(); s.Births == 0 || s.Records == 0 || la.Len() == 0 {
		t.Fatalf("run did not exercise births and records: %+v", s)
	}
	if !bytes.Equal(la.Bytes(), lb.Bytes()) {
		t.Fatal("ledgers differ")
	}

	// Random founders: same seed, same world; another seed, another world.
	x, _, _ := newWorld(t, smallConfig())
	y, _, _ := newWorld(t, smallConfig())
	cfg := smallConfig()
	cfg.Seed = 2
	z, _, _ := newWorld(t, cfg)
	if x.StateHash() != y.StateHash() || x.StateHash() == z.StateHash() {
		t.Fatal("founder placement does not follow the seed")
	}
}

func TestInvariantsAndLineageOverLongRun(t *testing.T) {
	w, sink, led := activeWorld(t)
	maxGen := uint64(0)
	for i := 0; i < 200 && w.Stats().Population > 0; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
		checkInvariants(t, w)
		for _, o := range w.alive {
			maxGen = max(maxGen, o.Generation)
		}
	}
	s := w.Stats()
	if s.Births < 100 || s.Records < 4 || s.Deaths < 50 || maxGen < 5 {
		t.Fatalf("run too quiet to test lineage: %+v, max generation %d", s, maxGen)
	}

	replayLog(t, w, sink.events)
	recs, err := ledger.ReadAll(bytes.NewReader(led.Bytes()))
	if err != nil || uint64(len(recs)) != s.Records {
		t.Fatalf("ledger %d records, stats %d, %v", len(recs), s.Records, err)
	}
}

// place puts a hand-written organism into the world for tests.
func place(w *World, code []vm.Instr, energy int64, x, y int) *Organism {
	// Pad with NOPs to a canonical genome; code ends with HALT where it matters.
	for len(code) < w.cfg.Genome.MinLen {
		code = append(code, vm.Instr{Op: vm.NOP})
	}
	o := w.newOrganism(genome.Genome{Code: code}, energy, x, y, nil)
	w.stats.InitialEnergy += energy
	w.sortAlive()
	w.events.Emit(Event{Kind: EventFound, Organism: o.ID, Founder: o.ID, GenomeHash: o.GenomeHash, X: o.X, Y: o.Y, Energy: energy})
	return o
}

func emptyWorld(t *testing.T, cfg Config) (*World, *memSink, *bytes.Buffer) {
	t.Helper()
	return emptyWorldWith(t, cfg, evaluator.DefaultConfig)
}

// emptyWorldWith returns a world with all founders removed.
func emptyWorldWith(t *testing.T, cfg Config, evc evaluator.Config) (*World, *memSink, *bytes.Buffer) {
	t.Helper()
	w, sink, led := newWorldWith(t, cfg, evc)
	for _, o := range w.alive {
		w.grid[o.Y*cfg.Width+o.X] = nil
	}
	w.stats.InitialEnergy = 0
	w.alive = nil
	sink.events = nil
	return w, sink, led
}

func TestRecordsAndRewards(t *testing.T) {
	cfg := smallConfig()
	cfg.InitialPopulation = 1
	w, sink, led := emptyWorld(t, cfg)
	prog := []vm.Instr{{Op: vm.SET, A: 1, Imm: 27}, {Op: vm.SUBMIT, A: 1}, {Op: vm.HALT}}
	o := place(w, prog, 10_000, 3, 4)
	if err := w.Step(); err != nil {
		t.Fatal(err)
	}
	// Expected: upkeep + VM fuel + evaluation cost, plus 4 record rewards (27
	// fills all four niches of its bucket). Only the cost of the reference
	// evaluation is used.
	refEval, _ := evaluator.New(evaluator.DefaultConfig, ledger.NewWriter(&bytes.Buffer{}, nil), fixed, nil)
	ref, _ := refEval.Evaluate(evaluator.Submission{N: big.NewInt(27)})
	fuel := int64(vm.Run(prog, cfg.VM, cfg.Costs, vm.NewState(cfg.VM), nil).FuelUsed)
	tickCost := cfg.Upkeep + fuel + int64(ref.Cost)
	want := 10_000 - tickCost + 4*int64(evaluator.DefaultConfig.RecordReward)
	if o.Energy != want || o.Records != 4 {
		t.Fatalf("energy %d (want %d), records %d", o.Energy, want, o.Records)
	}
	n := 0
	for _, e := range sink.events {
		if e.Kind == EventRecord {
			n++
		}
	}
	recs, _ := ledger.ReadAll(bytes.NewReader(led.Bytes()))
	if n != 4 || len(recs) != 4 || recs[0].Organism.OrganismID != "o"+itoa(o.ID) {
		t.Fatalf("%d record events, %d ledger records", n, len(recs))
	}
	checkInvariants(t, w)
	// The same submission next tick earns nothing.
	before := o.Energy
	w.Step()
	if o.Energy != before-tickCost {
		t.Fatalf("second tick energy %d; want %d", o.Energy, before-tickCost)
	}
}

func itoa(v uint64) string { b, _ := json.Marshal(v); return string(b) }

func TestFuelLimitedByEnergy(t *testing.T) {
	cfg := smallConfig()
	w, _, _ := emptyWorld(t, cfg)
	o := place(w, []vm.Instr{{Op: vm.JMP, Imm: 0}}, 1_000, 0, 0) // infinite loop
	w.Step()
	if w.Stats().Population != 0 || w.stats.Deaths != 1 {
		t.Fatalf("organism with 1000 energy survived an infinite loop: energy %d", o.Energy)
	}
	if w.stats.Costs != 1_000 || w.stats.Dissipated != 0 {
		t.Fatalf("costs %d dissipated %d; want 1000 and 0", w.stats.Costs, w.stats.Dissipated)
	}
	checkInvariants(t, w)
}

func TestDeathCauses(t *testing.T) {
	cfg := smallConfig()
	cfg.MaxAge = 3
	cfg.Upkeep = 0
	w, sink, _ := emptyWorld(t, cfg)
	place(w, []vm.Instr{{Op: vm.HALT}}, 1_000, 1, 1)
	place(w, []vm.Instr{{Op: vm.HALT}}, 1, 2, 2) // 1 energy: HALT costs 1 -> 0
	for i := 0; i < 3; i++ {
		w.Step()
	}
	causes := map[uint64]string{}
	for _, e := range sink.events {
		if e.Kind == EventDeath {
			causes[e.Organism] = e.Cause + "@" + itoa(e.Tick)
		}
	}
	if causes[1+uint64(cfg.InitialPopulation)] != "age@3" || causes[2+uint64(cfg.InitialPopulation)] != "energy@1" {
		t.Fatalf("causes %v", causes)
	}
	checkInvariants(t, w)
}

func TestReproduction(t *testing.T) {
	for _, nb := range []string{Moore, VonNeumann} {
		cfg := smallConfig()
		cfg.Neighbourhood = nb
		cfg.Upkeep = 0
		w, sink, _ := emptyWorld(t, cfg)
		// Parent at the corner: neighbours wrap around the torus.
		p := place(w, []vm.Instr{{Op: vm.HALT}}, 2*cfg.ReproduceThreshold, 0, 0)
		w.Step()
		if w.Stats().Births != 1 {
			t.Fatalf("%s: %d births", nb, w.Stats().Births)
		}
		var c Organism
		for _, o := range w.Organisms() {
			if o.ID != p.ID {
				c = o
			}
		}
		dx, dy := torusDist(c.X, p.X, cfg.Width), torusDist(c.Y, p.Y, cfg.Height)
		if dx > 1 || dy > 1 || (nb == VonNeumann && dx+dy != 1) || dx+dy == 0 {
			t.Fatalf("%s: child at (%d,%d), parent at (0,0)", nb, c.X, c.Y)
		}
		if c.Parent != p.ID || c.Founder != p.Founder || c.Generation != 1 || c.Energy+p.Energy != 2*cfg.ReproduceThreshold-1 {
			t.Fatalf("%s: child %+v parent energy %d", nb, c, p.Energy)
		}
		if err := c.Genome.Validate(cfg.Genome); err != nil || c.GenomeHash != c.Genome.Hash() {
			t.Fatalf("%s: child genome: %v", nb, err)
		}
		last := sink.events[len(sink.events)-1]
		if last.Kind != EventBirth || last.Organism != c.ID || len(last.Mutations) == 0 {
			t.Fatalf("%s: birth event %+v", nb, last)
		}
		checkInvariants(t, w)
	}
}

func torusDist(a, b, n int) int {
	d := a - b
	if d < 0 {
		d = -d
	}
	return min(d, n-d)
}

func TestNoReproductionWithoutSpace(t *testing.T) {
	cfg := smallConfig()
	cfg.Width, cfg.Height, cfg.InitialPopulation, cfg.Upkeep = 1, 1, 1, 0
	w, _, _ := emptyWorld(t, cfg)
	place(w, []vm.Instr{{Op: vm.HALT}}, 10*cfg.ReproduceThreshold, 0, 0)
	for i := 0; i < 5; i++ {
		w.Step()
	}
	if w.Stats().Births != 0 || w.Stats().Population != 1 {
		t.Fatalf("%+v", w.Stats())
	}
	// A 3x3 field fills up completely and then stops growing.
	cfg.Width, cfg.Height = 3, 3
	w, _, _ = emptyWorld(t, cfg)
	place(w, []vm.Instr{{Op: vm.HALT}}, 1<<40, 1, 1)
	for i := 0; i < 20; i++ {
		w.Step()
		checkInvariants(t, w)
	}
	if w.Stats().Population != 9 {
		t.Fatalf("population %d; want 9", w.Stats().Population)
	}
}

func TestJSONLSink(t *testing.T) {
	var buf bytes.Buffer
	cfg := smallConfig()
	var led bytes.Buffer
	ev, _ := evaluator.New(evaluator.DefaultConfig, ledger.NewWriter(&led, nil), fixed, nil)
	w, err := New(cfg, ev, NewJSONLSink(&buf))
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 20; i++ {
		w.Step()
	}
	sc := bufio.NewScanner(&buf)
	lines := 0
	for sc.Scan() {
		var e Event
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&e); err != nil || e.Kind == "" {
			t.Fatalf("line %d: %v", lines+1, err)
		}
		lines++
	}
	if lines < cfg.InitialPopulation {
		t.Fatalf("%d lines", lines)
	}
}

type failingSink struct{ after int }

func (f *failingSink) Emit(Event) error {
	if f.after--; f.after < 0 {
		return errors.New("disk full")
	}
	return nil
}

func TestEventSinkErrorStopsStep(t *testing.T) {
	var led bytes.Buffer
	ev, _ := evaluator.New(evaluator.DefaultConfig, ledger.NewWriter(&led, nil), fixed, nil)
	if _, err := New(smallConfig(), ev, &failingSink{after: 3}); err == nil {
		t.Fatal("founder event error not returned")
	}
	cfg := smallConfig()
	cfg.MaxAge = 1 // everyone dies on tick 1: death events fail
	w, err := New(cfg, ev, &failingSink{after: cfg.InitialPopulation})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Step(); err == nil {
		t.Fatal("death event error not returned")
	}
}

func TestAtAndOrganisms(t *testing.T) {
	w, _, _ := newWorld(t, smallConfig())
	for _, o := range w.Organisms() {
		got, ok := w.At(o.X, o.Y)
		if !ok || got.ID != o.ID {
			t.Fatalf("At(%d,%d)", o.X, o.Y)
		}
	}
	if _, ok := w.At(-1, 0); ok {
		t.Fatal("At outside the field")
	}
	if w.Config().Width != 12 {
		t.Fatal("Config")
	}
}

// A sink error in the middle of a tick leaves the world consistent: the
// organisms killed so far are gone from the alive list and the grid.
func TestStepErrorKeepsWorldConsistent(t *testing.T) {
	var led bytes.Buffer
	ev, _ := evaluator.New(evaluator.DefaultConfig, ledger.NewWriter(&led, nil), fixed, nil)
	cfg := smallConfig()
	cfg.MaxAge = 1
	w, err := New(cfg, ev, &failingSink{after: cfg.InitialPopulation + 2}) // third death fails
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Step(); err == nil {
		t.Fatal("sink error not returned")
	}
	checkInvariants(t, w)
	if w.Stats().Deaths != 3 || w.Stats().Population != cfg.InitialPopulation-3 {
		t.Fatalf("%+v", w.Stats())
	}
}

// Submissions are evaluated only while the organism has energy, and a charge
// never takes more than the organism has.
func TestEvaluationLimitedByEnergy(t *testing.T) {
	cfg := smallConfig()
	cfg.Upkeep = 0
	evc := evaluator.DefaultConfig
	evc.RecordReward = 0
	w, _, led := emptyWorldWith(t, cfg, evc)
	// Fuel 5 leaves 95 energy; evaluating 27 costs more, so 63 is never judged.
	place(w, []vm.Instr{{Op: vm.SET, A: 1, Imm: 27}, {Op: vm.SUBMIT, A: 1}, {Op: vm.SET, A: 1, Imm: 63},
		{Op: vm.SUBMIT, A: 1}, {Op: vm.HALT}}, 100, 0, 0)
	w.Step()
	s := w.Stats()
	if s.Population != 0 || s.Costs != 100 || s.Dissipated != 0 {
		t.Fatalf("%+v", s)
	}
	recs, _ := ledger.ReadAll(bytes.NewReader(led.Bytes()))
	for _, r := range recs {
		if r.Start != "27" {
			t.Fatalf("submission after running out of energy was evaluated: %+v", r)
		}
	}
	if len(recs) == 0 {
		t.Fatal("first submission not evaluated")
	}
	checkInvariants(t, w)

	// Energy exactly used up by the VM: no evaluation, death by energy.
	w2, sink, led2 := emptyWorld(t, cfg)
	place(w2, []vm.Instr{{Op: vm.SET, A: 1, Imm: 27}, {Op: vm.SUBMIT, A: 1}, {Op: vm.HALT}}, 3, 0, 0)
	w2.Step()
	last := sink.events[len(sink.events)-1]
	if led2.Len() != 0 || last.Kind != EventDeath || last.Cause != CauseEnergy {
		t.Fatalf("ledger %d bytes, last event %+v", led2.Len(), last)
	}
}

func TestNeighboursUnique(t *testing.T) {
	for _, tc := range []struct{ w, h, want int }{{1, 1, 0}, {2, 1, 1}, {2, 2, 3}, {3, 2, 5}, {3, 3, 8}} {
		cfg := smallConfig()
		cfg.Width, cfg.Height, cfg.InitialPopulation = tc.w, tc.h, 1
		w, _, _ := newWorld(t, cfg)
		got := w.neighbours(0, 0)
		if len(got) != tc.want {
			t.Errorf("%dx%d: %v", tc.w, tc.h, got)
		}
	}
}

func TestImmigration(t *testing.T) {
	cfg := smallConfig()
	cfg.MinPopulation = 30
	cfg.MaxAge = 5 // the whole population is replaced every few ticks
	run := func() (*World, *memSink) {
		w, sink, led := newWorld(t, cfg)
		for i := 0; i < 60; i++ {
			if err := w.Step(); err != nil {
				t.Fatal(err)
			}
			checkInvariants(t, w)
			if w.Stats().Population < cfg.MinPopulation {
				t.Fatalf("tick %d: population %d below %d", i+1, w.Stats().Population, cfg.MinPopulation)
			}
		}
		replayLog(t, w, sink.events)
		if recs, _ := ledger.ReadAll(bytes.NewReader(led.Bytes())); uint64(len(recs)) != w.Stats().Records {
			t.Fatalf("ledger %d records, stats %d", len(recs), w.Stats().Records)
		}
		return w, sink
	}
	a, sink := run()
	b, _ := run()
	if a.StateHash() != b.StateHash() {
		t.Fatal("immigration is not deterministic")
	}
	s := a.Stats()
	n := uint64(0)
	for _, e := range sink.events {
		if e.Kind == EventImmigrate {
			n++
			if e.Tick == 0 || e.Energy != cfg.InitialEnergy {
				t.Fatalf("immigrant event %+v", e)
			}
		}
	}
	if s.Immigrants == 0 || n != s.Immigrants || s.Immigration != int64(n)*cfg.InitialEnergy {
		t.Fatalf("%d immigrant events, stats %+v", n, s)
	}
	for _, o := range a.Organisms() {
		// Founders at tick 0 get IDs 1..InitialPopulation.
		if want := o.Generation == 0 && o.ID > uint64(cfg.InitialPopulation); o.Immigrant != want {
			t.Fatalf("organism %d (generation %d): immigrant %v", o.ID, o.Generation, o.Immigrant)
		}
	}

	// MinPopulation 0 disables immigration: the population dies out.
	cfg.MinPopulation = 0
	w, _, _ := newWorld(t, cfg)
	for i := 0; i < 6; i++ {
		w.Step()
	}
	if s := w.Stats(); s.Population != 0 || s.Immigrants != 0 {
		t.Fatalf("%+v", s)
	}
}

// Immigrants fill at most the free cells.
func TestImmigrationFullField(t *testing.T) {
	cfg := smallConfig()
	cfg.Width, cfg.Height, cfg.InitialPopulation, cfg.MinPopulation = 3, 3, 9, 9
	cfg.MaxAge = 1 // all 9 die on every tick and are replaced
	w, _, _ := newWorld(t, cfg)
	for i := 0; i < 3; i++ {
		w.Step()
		checkInvariants(t, w)
	}
	if s := w.Stats(); s.Population != 9 || s.Immigrants != 27 {
		t.Fatalf("%+v", s)
	}
}

// A sink error during immigration stops the tick with a consistent world.
func TestImmigrationSinkError(t *testing.T) {
	cfg := smallConfig()
	cfg.MinPopulation, cfg.MaxAge = 30, 1
	var led bytes.Buffer
	ev, _ := evaluator.New(evaluator.DefaultConfig, ledger.NewWriter(&led, nil), fixed, nil)
	// 40 founders, 40 deaths, then the 6th immigrant event fails.
	w, err := New(cfg, ev, &failingSink{after: 2*cfg.InitialPopulation + 5})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Step(); err == nil {
		t.Fatal("immigrant event error not returned")
	}
	checkInvariants(t, w)
	if s := w.Stats(); s.Immigrants != 6 || s.Population != 6 {
		t.Fatalf("%+v", s)
	}
}

func TestCounterLimit(t *testing.T) {
	w, _, _ := newWorld(t, smallConfig())
	w.stats.Costs = counterLimit + 1
	if err := w.Step(); !errors.Is(err, ErrCounterLimit) || w.Stats().Tick != 0 {
		t.Fatalf("error %v, tick %d", err, w.Stats().Tick)
	}
}

// replayLog replays the event log: founders and immigrants start their own
// line at generation 0, every birth names a living parent from the same line,
// every death and record a living organism, and the survivors match the world.
func replayLog(t *testing.T, w *World, events []Event) {
	t.Helper()
	s := w.Stats()
	type info struct{ founder, generation uint64 }
	living := map[uint64]info{}
	records, candidates := 0, 0
	for _, e := range events {
		switch e.Kind {
		case EventFound, EventImmigrate:
			if e.Founder != e.Organism || e.Generation != 0 {
				t.Fatalf("founder event %+v", e)
			}
			living[e.Organism] = info{e.Organism, 0}
		case EventBirth:
			p, ok := living[e.Parent]
			if !ok || e.Founder != p.founder || e.Generation != p.generation+1 || len(e.Mutations) == 0 {
				t.Fatalf("birth %+v: parent %+v (alive %v)", e, p, ok)
			}
			living[e.Organism] = info{p.founder, e.Generation}
		case EventDeath:
			if _, ok := living[e.Organism]; !ok || (e.Cause != CauseEnergy && e.Cause != CauseAge) {
				t.Fatalf("death of unknown organism or bad cause: %+v", e)
			}
			delete(living, e.Organism)
		case EventRecord:
			if _, ok := living[e.Organism]; !ok || e.Record == nil {
				t.Fatalf("record by unknown organism: %+v", e)
			}
			records++
		case EventCandidate:
			if _, ok := living[e.Organism]; !ok || e.Number == "" {
				t.Fatalf("candidate by unknown organism or without number: %+v", e)
			}
			candidates++
		}
	}
	if len(living) != s.Population || uint64(records) != s.Records || uint64(candidates) != s.Candidates {
		t.Fatalf("replay: %d living vs %d, %d records vs %d, %d candidates vs %d",
			len(living), s.Population, records, s.Records, candidates, s.Candidates)
	}
	for _, o := range w.Organisms() {
		if inf, ok := living[o.ID]; !ok || inf.founder != o.Founder || inf.generation != o.Generation {
			t.Fatalf("organism %d not matched by the event log", o.ID)
		}
	}
}

func TestSeenSet(t *testing.T) {
	s := newSeenSet(3)
	add := func(n int64) bool { return s.add(big.NewInt(n)) }
	for _, n := range []int64{1, 3, 5} {
		if !add(n) {
			t.Fatalf("%d not new", n)
		}
	}
	if add(3) || len(s.keys) != 3 {
		t.Fatal("3 counted twice")
	}
	// Full: 7 replaces the oldest (1), then 1 replaces 3.
	if !add(7) || !add(1) || add(5) || add(7) || !add(3) {
		t.Fatal("eviction order is not oldest first")
	}
	if len(s.keys) != 3 || len(s.ring) != 3 {
		t.Fatalf("size %d/%d", len(s.keys), len(s.ring))
	}
	a, b := newSeenSet(2), newSeenSet(2)
	for _, n := range []int64{9, 11, 13} {
		a.add(big.NewInt(n))
		b.add(big.NewInt(n))
	}
	c := newSeenSet(2)
	for _, n := range []int64{11, 9, 13} {
		c.add(big.NewInt(n))
	}
	if a.digest != b.digest || a.digest == c.digest {
		t.Fatal("digest must follow the insertion order")
	}
}

func TestSubmissionCounters(t *testing.T) {
	cfg := smallConfig()
	cfg.InitialPopulation = 2
	w, _, _ := emptyWorld(t, cfg)
	// a submits 27 and 31 every tick, b submits 27 and an even number.
	a := place(w, []vm.Instr{{Op: vm.SET, A: 1, Imm: 27}, {Op: vm.SUBMIT, A: 1},
		{Op: vm.SET, A: 1, Imm: 31}, {Op: vm.SUBMIT, A: 1}, {Op: vm.HALT}}, 50_000, 1, 1)
	b := place(w, []vm.Instr{{Op: vm.SET, A: 1, Imm: 27}, {Op: vm.SUBMIT, A: 1},
		{Op: vm.SET, A: 1, Imm: 1000}, {Op: vm.SUBMIT, A: 1}, {Op: vm.HALT}}, 50_000, 5, 5)
	for i := 0; i < 3; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
		checkInvariants(t, w)
	}
	s := w.Stats()
	if s.Submissions != 12 || s.NewNumbers != 2 || s.Candidates != 0 || s.MaxSubmitBits != 5 {
		t.Fatalf("%+v", s)
	}
	if s.LastRecordTick != 1 { // 27 and 31 fill their niches at tick 1
		t.Fatalf("last record tick %d", s.LastRecordTick)
	}
	if a.Submitted != 6 || b.Submitted != 6 || a.Immigrant || b.Immigrant {
		t.Fatalf("submitted %d %d", a.Submitted, b.Submitted)
	}
}

func TestCandidates(t *testing.T) {
	cfg := smallConfig()
	cfg.InitialPopulation = 1
	evc := evaluator.DefaultConfig
	evc.Budget = 50 // first_descent_time(27) = 96, (7) = 11
	w, sink, _ := emptyWorldWith(t, cfg, evc)
	place(w, []vm.Instr{{Op: vm.SET, A: 1, Imm: 27}, {Op: vm.SUBMIT, A: 1},
		{Op: vm.SET, A: 1, Imm: 7}, {Op: vm.SUBMIT, A: 1}, {Op: vm.HALT}}, 50_000, 2, 2)
	for i := 0; i < 3; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
	}
	var got []Event
	for _, e := range sink.events {
		if e.Kind == EventCandidate {
			got = append(got, e)
		}
	}
	// Only the first submission of 27 is reported; 7 descends.
	if len(got) != 1 || got[0].Number != "27" || got[0].Tick != 1 || w.Stats().Candidates != 1 {
		t.Fatalf("candidates %+v, stats %+v", got, w.Stats())
	}
	replayLog(t, w, sink.events)
}
