package measure

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/tasks"
	"github.com/andysu/collatz-game/vm"
)

// c1Solver answers C1 tasks at the highest offered level until TASK refuses.
var c1Solver = []vm.Instr{
	{Op: vm.SET, A: 1, Imm: int64(tasks.C1)},
	{Op: vm.LEVEL, A: 2, B: 1},
	{Op: vm.SET, A: 9, Imm: 1},
	{Op: vm.TASK, A: 4, B: 1, C: 2}, // 3: r4 = status, r5 = n
	{Op: vm.JZ, A: 4, Imm: 13},
	{Op: vm.MOV, A: 7, B: 5},
	{Op: vm.SET, A: 8, Imm: 0},
	{Op: vm.COL, A: 7, B: 7}, // 7
	{Op: vm.ADD, A: 8, B: 8, C: 9},
	{Op: vm.JLT, A: 7, B: 5, Imm: 11},
	{Op: vm.JMP, Imm: 7},
	{Op: vm.ANSWER, A: 8}, // 11
	{Op: vm.JMP, Imm: 3},
	{Op: vm.HALT}, // 13
}

// guesser answers every C1 task with 1: wrong except by chance.
var guesser = []vm.Instr{
	{Op: vm.SET, A: 1, Imm: int64(tasks.C1)},
	{Op: vm.SET, A: 2, Imm: 1},
	{Op: vm.TASK, A: 4, B: 1, C: 2},
	{Op: vm.SET, A: 8, Imm: 1},
	{Op: vm.ANSWER, A: 8},
	{Op: vm.HALT},
}

var halt = []vm.Instr{{Op: vm.HALT}}

func genomes() []Genome {
	return []Genome{{Hash: "solver", Genome: genome.Genome{Code: c1Solver}, Organisms: 3}, {Hash: "guesser", Genome: genome.Genome{Code: guesser}, Organisms: 1},
		{Hash: "idle", Genome: genome.Genome{Code: halt}, Organisms: 4}}
}

func cell(t *testing.T, r Report, family string, level int) Cell {
	t.Helper()
	for _, c := range r.Cells {
		if c.Family == family && c.Level == level {
			return c
		}
	}
	t.Fatalf("no cell %s/%d in %+v", family, level, r.Cells)
	return Cell{}
}

func TestMeasure(t *testing.T) {
	cfg := ecosystem.DefaultConfig
	opt := Options{Set: tasks.SetValidation, Seed: 5, PerLevel: 8, Levels: 2, Runs: 16}
	r, err := Measure(context.Background(), cfg, genomes(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Cells) != 7*2 || r.Genomes != 3 {
		t.Fatalf("cells %d, genomes %d", len(r.Cells), r.Genomes)
	}
	// The solver asks for the highest offered level only.
	c2 := cell(t, r, "C1", 2)
	if c2.Correct != 8 || c2.Solvers != 1 || c2.Best != 8 || c2.Percent != 100.0/3 || c2.PopPercent != 300.0/8 {
		t.Fatalf("C1/2 %+v", c2)
	}
	// The guesser asks for level 1 once per run: the set of 8 is used up.
	if c1 := cell(t, r, "C1", 1); c1.Issued != 8 || c1.Wrong+c1.Correct != 8 {
		t.Fatalf("C1/1 %+v", c1)
	}
	if s := cell(t, r, "S3", 1); s.Issued != 0 || s.Correct != 0 {
		t.Fatalf("S3/1 %+v", s)
	}
	if len(r.Top) == 0 || r.Top[0].Hash != "solver" || r.Top[0].Solved["C1/2"] != 8 {
		t.Fatalf("top %+v", r.Top)
	}
	again, _ := Measure(context.Background(), cfg, genomes(), opt)
	if !reflect.DeepEqual(r, again) {
		t.Fatal("a measurement is not repeatable")
	}
}

func TestMeasureSets(t *testing.T) {
	cfg := ecosystem.DefaultConfig
	if n := len(Families(cfg, tasks.SetAnchor)); n != 5 {
		t.Fatalf("anchor families %d, want the 5 exact ones", n)
	}
	cfg.Tasks.Weights.S2 = 0
	if n := len(Families(cfg, tasks.SetHidden)); n != 6 {
		t.Fatalf("hidden families %d", n)
	}
	f, _ := tasks.Lookup(tasks.C1)
	a := tasks.SetInstance(tasks.SetAnchor, 1, f, 1, 0)
	b := tasks.SetInstance(tasks.SetAnchor, 2, f, 1, 0)
	v1 := tasks.SetInstance(tasks.SetValidation, 1, f, 1, 0)
	v2 := tasks.SetInstance(tasks.SetValidation, 2, f, 1, 0)
	h1 := tasks.SetInstance(tasks.SetHidden, 1, f, 1, 0)
	if a.Params[0].Cmp(b.Params[0]) != 0 {
		t.Error("the anchor set depends on the seed")
	}
	if v1.Params[0].Cmp(v2.Params[0]) == 0 || v1.Params[0].Cmp(h1.Params[0]) == 0 {
		t.Error("sets or seeds give the same instance")
	}
	if !reflect.DeepEqual(v1, tasks.SetInstance(tasks.SetValidation, 1, f, 1, 0)) {
		t.Error("instances are not repeatable")
	}
}

func TestMeasureOptions(t *testing.T) {
	cfg := ecosystem.DefaultConfig
	for name, opt := range map[string]Options{
		"set":       {Set: "active", PerLevel: 1, Levels: 1, Runs: 1},
		"per level": {Set: tasks.SetAnchor, PerLevel: 0, Levels: 1, Runs: 1},
		"levels":    {Set: tasks.SetAnchor, PerLevel: 1, Levels: cfg.Tasks.MaxLevel + 1, Runs: 1},
		"runs":      {Set: tasks.SetAnchor, PerLevel: 1, Levels: 1, Runs: MaxRuns + 1},
	} {
		if _, err := Measure(context.Background(), cfg, nil, opt); !errors.Is(err, ErrInvalidOptions) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A genome that submits the same P1 certificate (the class 0 mod 2) for every
// task is counted correct once; the repeats are known answers. A cancelled
// measurement returns ctx.Err().
func TestMeasureCountsOnce(t *testing.T) {
	cfg := ecosystem.DefaultConfig
	// The class 0 mod 2: j = 1, parity vector 0, o = 0, 3^0 < 2^1, b = 0, N = 1.
	repeater := []vm.Instr{
		{Op: vm.SET, A: 1, Imm: int64(tasks.P1)},
		{Op: vm.SET, A: 2, Imm: 1},
		{Op: vm.TASK, A: 4, B: 1, C: 2}, // 2
		{Op: vm.JZ, A: 4, Imm: 11},
		{Op: vm.SET, A: 8, Imm: 0},  // c
		{Op: vm.SET, A: 9, Imm: 1},  // m
		{Op: vm.SET, A: 10, Imm: 1}, // j
		{Op: vm.SET, A: 11, Imm: 0}, // v
		{Op: vm.SET, A: 12, Imm: 1}, // N
		{Op: vm.ANSWER, A: 8},
		{Op: vm.JMP, Imm: 2},
		{Op: vm.HALT}, // 11
	}
	r, err := Measure(context.Background(), cfg, []Genome{{Hash: "p1", Genome: genome.Genome{Code: repeater}, Organisms: 1}},
		Options{Set: tasks.SetHidden, Seed: 1, PerLevel: 16, Levels: 1, Runs: 8})
	if err != nil {
		t.Fatal(err)
	}
	if c := cell(t, r, "P1", 1); c.Issued != 16 || c.Correct != 1 || c.Known != 15 || c.Wrong != 0 || c.Best != 1 {
		t.Fatalf("P1/1 %+v", c)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Measure(ctx, cfg, genomes(), Options{Set: tasks.SetAnchor, PerLevel: 1, Levels: 1, Runs: 1}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}
