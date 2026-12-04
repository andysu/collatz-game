package measure

import (
	"testing"

	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/tasks"
	"github.com/andysu/collatz-game/vm"
)

func TestProbe(t *testing.T) {
	cfg := ecosystem.DefaultConfig
	// Submits 2^40+1 and asks S1 at level 3 twice and C1 at level 1 once per run.
	asker := []vm.Instr{
		{Op: vm.SET, A: 1, Imm: 1},
		{Op: vm.SET, A: 6, Imm: 40},
		{Op: vm.SHL, A: 1, B: 1, C: 6},
		{Op: vm.SET, A: 2, Imm: 1},
		{Op: vm.ADD, A: 1, B: 1, C: 2},
		{Op: vm.SUBMIT, A: 1},
		{Op: vm.SET, A: 3, Imm: int64(tasks.S1)},
		{Op: vm.SET, A: 4, Imm: 3},
		{Op: vm.TASK, A: 5, B: 3, C: 4},
		{Op: vm.TASK, A: 5, B: 3, C: 4},
		{Op: vm.SET, A: 3, Imm: int64(tasks.C1)},
		{Op: vm.TASK, A: 5, B: 3, C: 2},
		{Op: vm.HALT},
	}
	b := Probe(cfg, genome.Genome{Code: asker}, "asker", 1)
	if b.Family != tasks.S1 || b.Level != 3 || b.Requests != 3*ProbeRuns || b.SubmitBits != 41 || b.Length != len(asker) ||
		b.FuelShare <= 0 || b.FuelShare >= 1 {
		t.Errorf("asker: %+v", b)
	}
	if again := Probe(cfg, genome.Genome{Code: asker}, "asker", 1); again != b {
		t.Errorf("the probe is not deterministic: %+v", again)
	}
	if b := Probe(cfg, genome.Genome{Code: c1Solver}, "solver", 1); b.Family != tasks.C1 || b.Level != 1 || b.SubmitBits != 0 {
		t.Errorf("solver: %+v", b)
	}
	if b := Probe(cfg, genome.Genome{Code: halt}, "idle", 1); b.Family != 0 || b.Level != 0 || b.Requests != 0 || b.Length != 1 {
		t.Errorf("idle: %+v", b)
	}
	// An endless loop uses all the fuel.
	if b := Probe(cfg, genome.Genome{Code: []vm.Instr{{Op: vm.JMP, Imm: 0}}}, "loop", 1); b.FuelShare != 1 {
		t.Errorf("loop: %+v", b)
	}
}
