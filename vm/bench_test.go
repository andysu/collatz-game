package vm

import "testing"

// A loop of cheap instructions: the interpreter overhead per instruction.
func BenchmarkLoopFormat1(b *testing.B) {
	prog := []Instr{
		set(1, 0), set(2, 1), set(3, 40_000),
		op3(ADD, 1, 1, 2), {Op: JLT, A: 1, B: 3, Imm: 3}, {Op: HALT},
	}
	l := Limits{Fuel: 1 << 40, MaxSteps: 1 << 40, MaxBits: 1 << 14, MaxSubmits: 8, MemSize: 8}
	for b.Loop() {
		st := NewState(l)
		Run(prog, l, DefaultCosts, st, rng(1))
	}
}

// A run that stops at once: the fixed price of a run.
func BenchmarkShortRunFormat1(b *testing.B) {
	prog := []Instr{set(1, 5), op3(ADD, 2, 1, 1), {Op: HALT}}
	l := DefaultLimits
	st := NewState(l)
	r := rng(1)
	for b.Loop() {
		Run(prog, l, DefaultCosts, st, r)
	}
}
