package vm

import (
	"encoding/binary"
	"fmt"
	"go/parser"
	"go/token"
	"math/big"
	"math/rand/v2"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func rng(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, 7)) }

func run(t *testing.T, prog []Instr) Result {
	t.Helper()
	return Run(prog, DefaultLimits, DefaultCosts, NewState(DefaultLimits), rng(1))
}

func set(r uint8, v int64) Instr    { return Instr{Op: SET, A: r, Imm: v} }
func op3(o Op, a, b, c uint8) Instr { return Instr{Op: o, A: a, B: b, C: c} }

func TestArithmetic(t *testing.T) {
	cases := []struct {
		op   Op
		x, y int64
		want string
	}{
		{ADD, 7, -10, "-3"},
		{SUB, 7, 10, "-3"},
		{MUL, -6, 7, "-42"},
		{DIV, 7, 2, "3"},
		{DIV, -7, 2, "-3"},
		{DIV, 7, 0, "0"},
		{MOD, -7, 3, "2"},
		{MOD, 7, -3, "1"},
		{MOD, 7, 0, "0"},
		{SHL, 3, 4, "48"},
		{SHR, 48, 4, "3"},
		{SHR, -5, 1, "-3"},
		{SHR, 5, 1 << 40, "0"},
		{SHR, -5, 1 << 40, "-1"},
		{AND, 12, 10, "8"},
		{OR, 12, 10, "14"},
		{XOR, 12, 10, "6"},
		{AND, -1, 10, "10"},
		{POPCNT, 255, 0, "8"},
		{POPCNT, -7, 0, "3"},
		{BITLEN, 1024, 0, "11"},
		{BITLEN, 0, 0, "0"},
		{V2, 96, 0, "5"},
		{V2, -96, 0, "5"},
		{V2, 0, 0, "0"},
		{GCD, 84, -36, "12"},
		{GCD, 0, 0, "0"},
		{COL, 27, 0, "82"},
		{COL, 82, 0, "41"},
		{COL, 0, 0, "0"},
		{COL, -3, 0, "0"},
		{ACC, 27, 0, "41"},
		{ACC, 41, 0, "31"},
		{ACC, 4, 0, "0"},
		{ACC, -1, 0, "0"},
	}
	for _, tc := range cases {
		res := run(t, []Instr{set(1, tc.x), set(2, tc.y), op3(tc.op, 3, 1, 2), {Op: HALT}})
		if res.Halt != Halted || res.Regs[3].String() != tc.want {
			t.Errorf("%v(%d, %d) = %v (%v); want %s", tc.op, tc.x, tc.y, res.Regs[3], res.Halt, tc.want)
		}
	}
}

func TestMovAndAliasing(t *testing.T) {
	res := run(t, []Instr{set(1, 5), op3(MOV, 2, 1, 0), op3(MUL, 1, 1, 1), op3(ADD, 1, 1, 2)})
	if res.Regs[1].Int64() != 30 || res.Regs[2].Int64() != 5 {
		t.Fatalf("r1=%v r2=%v; want 30 5", res.Regs[1], res.Regs[2])
	}
}

func TestRegisterIndexWraps(t *testing.T) {
	res := run(t, []Instr{{Op: SET, A: 17, Imm: 9}}) // 17 mod 16 = r1
	if res.Regs[1].Int64() != 9 {
		t.Fatalf("r1 = %v; want 9", res.Regs[1])
	}
}

func TestUnknownOpcodeIsNop(t *testing.T) {
	res := run(t, []Instr{set(1, 4), {Op: Op(200), A: 1, B: 1, C: 1}, {Op: numOps, A: 1}})
	if res.Halt != Halted || res.Regs[1].Int64() != 4 || res.Steps != 3 || res.FuelUsed != 3 {
		t.Fatalf("%+v", res)
	}
	if Op(200).String() != "NOP" || SUBMIT.String() != "SUBMIT" || len(opNames) != NumOps {
		t.Fatal("opcode names out of sync")
	}
}

func TestLoopAndJumps(t *testing.T) {
	// r1 = sum of 1..10 using JLT; r2 counter, r3 limit, r4 one.
	prog := []Instr{
		set(2, 0), set(3, 10), set(4, 1), set(1, 0),
		op3(ADD, 2, 2, 4), // 4: r2++
		op3(ADD, 1, 1, 2), // r1 += r2
		{Op: JLT, A: 2, B: 3, Imm: 4},
		{Op: HALT},
	}
	res := run(t, prog)
	if res.Regs[1].Int64() != 55 || res.Halt != Halted {
		t.Fatalf("sum = %v (%v); want 55", res.Regs[1], res.Halt)
	}

	// JZ and JEQ taken, JMP with a negative immediate wrapping to the end.
	prog = []Instr{
		{Op: JZ, A: 5, Imm: 3}, // r5 = 0: jump to 3
		set(6, 111),            // skipped
		{Op: HALT},
		set(7, 2), set(8, 2),
		{Op: JEQ, A: 7, B: 8, Imm: 7},
		set(6, 222),        // skipped
		{Op: JMP, Imm: -1}, // -1 mod 9 = 8
		set(9, 1),
	}
	res = run(t, prog)
	if res.Regs[6].Sign() != 0 || res.Regs[9].Int64() != 1 || res.Halt != Halted {
		t.Fatalf("r6=%v r9=%v halt=%v", res.Regs[6], res.Regs[9], res.Halt)
	}
}

func TestConditionalJumpsNotTaken(t *testing.T) {
	prog := []Instr{
		set(1, 5), set(2, 6),
		{Op: JZ, A: 1, Imm: 6},        // r1 != 0: fall through
		{Op: JEQ, A: 1, B: 2, Imm: 6}, // 5 != 6: fall through
		{Op: JLT, A: 2, B: 1, Imm: 6}, // 6 < 5 is false: fall through
		set(3, 1),                     // reached only if no jump was taken
		{Op: HALT},
	}
	res := run(t, prog)
	if res.Regs[3].Int64() != 1 {
		t.Fatalf("a conditional jump was taken: r3=%v", res.Regs[3])
	}
}

func TestAgeTruncatedToMaxBits(t *testing.T) {
	l := Limits{Fuel: 100, MaxSteps: 100, MaxBits: 8, MaxSubmits: 2, MemSize: 1}
	st := NewState(l)
	st.Age = 1<<20 + 0xAB
	res := Run([]Instr{{Op: SUBMIT, A: 0}, {Op: STORE, A: 0}}, l, DefaultCosts, st, rng(1))
	if res.Regs[0].Int64() != 0xAB || st.Mem[0].Int64() != 0xAB || res.Submissions[0].Int64() != 0xAB || st.Age != 1<<20+0xAC {
		t.Fatalf("r0=%v mem=%v subs=%v age=%d", res.Regs[0], st.Mem[0], res.Submissions, st.Age)
	}
}

func TestFaultClearsDestination(t *testing.T) {
	l := Limits{Fuel: 1000, MaxSteps: 100, MaxBits: 64, MaxSubmits: 1}
	cases := map[string]Instr{
		"SHL too far":  op3(SHL, 3, 1, 2),
		"MUL too big":  op3(MUL, 3, 4, 4),
		"negative SHR": op3(SHR, 3, 1, 5),
	}
	for name, in := range cases {
		prog := []Instr{set(3, 7), set(1, 1), set(2, 100), set(4, 1<<40), set(5, -1), in}
		res := Run(prog, l, DefaultCosts, NewState(l), rng(1))
		if res.Halt != MemoryFault || res.Regs[3].Sign() != 0 {
			t.Errorf("%s: halt %v, r3=%v; want memory_fault and r3=0", name, res.Halt, res.Regs[3])
		}
	}
	// Shifting zero by any amount is 0, not a fault.
	res := Run([]Instr{set(2, 1000), op3(SHL, 3, 1, 2)}, l, DefaultCosts, NewState(l), rng(1))
	if res.Halt != Halted || res.Regs[3].Sign() != 0 {
		t.Fatalf("0 << 1000: %v r3=%v", res.Halt, res.Regs[3])
	}
}

func TestLoadCostUsesCellSize(t *testing.T) {
	st := NewState(DefaultLimits)
	st.Mem[0].Lsh(big.NewInt(1), 10_000) // 157 words
	res := Run([]Instr{{Op: LOAD, A: 1, Imm: 0}}, DefaultLimits, DefaultCosts, st, rng(1))
	if res.FuelUsed != 1+157 || res.Regs[1].BitLen() != 10_001 {
		t.Fatalf("fuel %d; want 158", res.FuelUsed)
	}
}

func TestEmptyProgram(t *testing.T) {
	res := run(t, nil)
	if res.Halt != Halted || res.Steps != 0 || res.FuelUsed != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestStatePersistsAcrossRuns(t *testing.T) {
	st := NewState(DefaultLimits)
	// mem[1] += r0 (age) + 5, then submit mem[1].
	prog := []Instr{
		{Op: LOAD, A: 1, Imm: 9}, // 9 mod 8 = cell 1
		set(2, 5),
		op3(ADD, 1, 1, 2), op3(ADD, 1, 1, 0),
		{Op: STORE, A: 1, Imm: -7}, // -7 mod 8 = cell 1
		{Op: SUBMIT, A: 1},
	}
	var subs []string
	for i := 0; i < 3; i++ {
		res := Run(prog, DefaultLimits, DefaultCosts, st, rng(1))
		subs = append(subs, res.Submissions[0].String())
	}
	// ages 0, 1, 2: 5, 5+1+5, 11+2+5
	if strings.Join(subs, ",") != "5,11,18" || st.Age != 3 || st.Mem[1].Int64() != 18 {
		t.Fatalf("submissions %v, age %d, mem[1] %v", subs, st.Age, st.Mem[1])
	}
	// MemSize 0: LOAD and STORE are no-ops.
	l := DefaultLimits
	l.MemSize = 0
	res := Run([]Instr{set(1, 3), {Op: STORE, A: 1}, {Op: LOAD, A: 2}}, l, DefaultCosts, NewState(l), rng(1))
	if res.Halt != Halted || res.Regs[2].Sign() != 0 {
		t.Fatalf("MemSize 0: %+v", res)
	}
}

func TestSubmit(t *testing.T) {
	prog := []Instr{
		set(1, 0), {Op: SUBMIT, A: 1}, // ignored: not positive
		set(1, -4), {Op: SUBMIT, A: 1}, // ignored
		set(1, 27),
	}
	for i := 0; i < 10; i++ {
		prog = append(prog, Instr{Op: SUBMIT, A: 1}, set(2, 1), op3(ADD, 1, 1, 2))
	}
	res := run(t, prog)
	if len(res.Submissions) != DefaultLimits.MaxSubmits {
		t.Fatalf("%d submissions; want %d", len(res.Submissions), DefaultLimits.MaxSubmits)
	}
	for i, s := range res.Submissions {
		if s.Int64() != int64(27+i) {
			t.Fatalf("submission %d = %v; want %d (copies, not aliases of r1)", i, s, 27+i)
		}
	}
}

func TestFuelAndStepLimits(t *testing.T) {
	loop := []Instr{{Op: JMP, Imm: 0}}
	l := Limits{Fuel: 1000, MaxSteps: 1 << 40, MaxBits: 64, MaxSubmits: 1}
	res := Run(loop, l, DefaultCosts, NewState(l), rng(1))
	if res.Halt != OutOfFuel || res.FuelUsed != 1000 || res.Steps != 1000 {
		t.Fatalf("out of fuel: %+v", res)
	}
	l = Limits{Fuel: 1 << 40, MaxSteps: 500, MaxBits: 64, MaxSubmits: 1}
	res = Run(loop, l, DefaultCosts, NewState(l), rng(1))
	if res.Halt != StepLimit || res.Steps != 500 {
		t.Fatalf("step limit: %+v", res)
	}
	// An instruction that costs more than the remaining fuel is not executed.
	l = Limits{Fuel: 2, MaxSteps: 10, MaxBits: 64, MaxSubmits: 1}
	res = Run([]Instr{set(1, 1), set(1, 2), set(1, 3)}, l, Costs{Base: 1}, NewState(l), rng(1))
	if res.Halt != OutOfFuel || res.Regs[1].Int64() != 2 || res.FuelUsed != 2 {
		t.Fatalf("partial: %+v r1=%v", res, res.Regs[1])
	}
}

func TestCostGrowsWithOperandSize(t *testing.T) {
	// r1 = 2^1000 (SHL work = 1 + 1000/64 = 16), r3 = r1*r1 (work = 16*16).
	prog := []Instr{set(1, 1), set(2, 1000), op3(SHL, 1, 1, 2), op3(MUL, 3, 1, 1), {Op: HALT}}
	res := run(t, prog)
	want := uint64(1 + 1 + (1 + 16) + (1 + 256) + 1)
	if res.FuelUsed != want {
		t.Fatalf("fuel %d; want %d", res.FuelUsed, want)
	}
	if res.Regs[3].BitLen() != 2001 {
		t.Fatalf("r3 bit length %d; want 2001", res.Regs[3].BitLen())
	}
	// PerWord scales the size-dependent part only.
	res = Run(prog, DefaultLimits, Costs{Base: 2, PerWord: 3}, NewState(DefaultLimits), rng(1))
	if res.FuelUsed != 5*2+3*(16+256) {
		t.Fatalf("scaled fuel %d", res.FuelUsed)
	}
}

func TestMemoryFaults(t *testing.T) {
	l := Limits{Fuel: 1 << 20, MaxSteps: 1 << 20, MaxBits: 256, MaxSubmits: 1, MemSize: 1}
	cases := map[string][]Instr{
		"shift past limit":   {set(1, 1), set(2, 256), op3(SHL, 1, 1, 2)},
		"negative shift":     {set(1, 1), set(2, -1), op3(SHL, 1, 1, 2)},
		"negative shr":       {set(1, 1), set(2, -1), op3(SHR, 1, 1, 2)},
		"huge shift":         {set(1, 1), set(2, 1<<62), op3(SHL, 3, 1, 2)},
		"squaring loop":      {set(1, 3), op3(MUL, 1, 1, 1), {Op: JMP, Imm: 1}},
		"doubling loop":      {set(1, 1), op3(ADD, 1, 1, 1), {Op: JMP, Imm: 1}},
		"3n+1 on big values": {set(1, 1), set(2, 255), op3(SHL, 1, 1, 2), set(3, 1), op3(SUB, 1, 1, 3), op3(SHL, 1, 1, 3), op3(ADD, 1, 1, 3), op3(COL, 1, 1, 0)},
	}
	for name, prog := range cases {
		res := Run(prog, l, DefaultCosts, NewState(l), rng(1))
		if res.Halt != MemoryFault {
			t.Errorf("%s: halt %v; want memory_fault", name, res.Halt)
		}
		for i, r := range res.Regs {
			if uint(r.BitLen()) > l.MaxBits {
				t.Errorf("%s: r%d has %d bits", name, i, r.BitLen())
			}
		}
	}
	// 2^256 - 1 = 2^255 + (2^255 - 1) is the largest allowed magnitude.
	res := Run([]Instr{set(1, 1), set(3, 255), op3(SHL, 1, 1, 3), set(4, 1), op3(SUB, 5, 1, 4), op3(ADD, 1, 1, 5)}, l, DefaultCosts, NewState(l), rng(1))
	if res.Halt != Halted || res.Regs[1].BitLen() != 256 {
		t.Fatalf("2^256-1: %v, %d bits", res.Halt, res.Regs[1].BitLen())
	}
}

func TestRand(t *testing.T) {
	prog := []Instr{set(1, 10), {Op: RAND, A: 2, B: 1}, set(3, 0), {Op: RAND, A: 4, B: 3}, set(5, 200), {Op: RAND, A: 6, B: 5}, set(7, -3), {Op: RAND, A: 8, B: 7}}
	a := Run(prog, DefaultLimits, DefaultCosts, NewState(DefaultLimits), rng(42))
	b := Run(prog, DefaultLimits, DefaultCosts, NewState(DefaultLimits), rng(42))
	if a.Regs[2].Cmp(big.NewInt(1024)) >= 0 || a.Regs[4].Sign() != 0 || a.Regs[6].BitLen() > 200 || a.Regs[8].Sign() != 0 {
		t.Fatalf("ranges: r2=%v r4=%v r6 bits=%d r8=%v", a.Regs[2], a.Regs[4], a.Regs[6].BitLen(), a.Regs[8])
	}
	if a.Regs[2].Cmp(b.Regs[2]) != 0 || a.Regs[6].Cmp(b.Regs[6]) != 0 {
		t.Fatal("same seed gave different random values")
	}
	// RAND with a huge bit request is clamped to MaxBits.
	l := Limits{Fuel: 1 << 20, MaxSteps: 100, MaxBits: 300, MaxSubmits: 1}
	res := Run([]Instr{set(1, 1<<62), {Op: RAND, A: 2, B: 1}}, l, DefaultCosts, NewState(l), rng(1))
	if res.Halt != Halted || res.Regs[2].BitLen() > 300 {
		t.Fatalf("clamped RAND: %v, %d bits", res.Halt, res.Regs[2].BitLen())
	}
}

func TestDeterminism(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 3))
	for i := 0; i < 200; i++ {
		prog := randomProgram(r, 1+r.IntN(60))
		seed := r.Uint64()
		x := Run(prog, DefaultLimits, DefaultCosts, NewState(DefaultLimits), rng(seed))
		y := Run(prog, DefaultLimits, DefaultCosts, NewState(DefaultLimits), rng(seed))
		if fmt.Sprint(x) != fmt.Sprint(y) {
			t.Fatalf("program %d: runs differ", i)
		}
	}
}

// TestNoSideChannels checks that the interpreter imports nothing that could
// reach files, network, processes or the ledger.
func TestNoSideChannels(t *testing.T) {
	allowed := map[string]bool{
		"encoding/binary":                        true,
		"math/big":                               true,
		"math/bits":                              true,
		"math/rand/v2":                           true,
		"github.com/andysu/collatz-game/collatz": true,
	}
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range af.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if !allowed[p] {
				t.Errorf("%s imports %q", f, p)
			}
		}
	}
}

func randomProgram(r *rand.Rand, n int) []Instr {
	prog := make([]Instr, n)
	for i := range prog {
		prog[i] = Instr{
			Op: Op(r.IntN(NumOps + 2)),
			A:  uint8(r.IntN(NumRegs)), B: uint8(r.IntN(NumRegs)), C: uint8(r.IntN(NumRegs)),
			Imm: r.Int64N(64) - 16,
		}
	}
	return prog
}

// decode turns fuzz bytes into a program: 12 bytes per instruction.
func decode(data []byte) []Instr {
	var prog []Instr
	for len(data) >= 12 {
		prog = append(prog, Instr{
			Op: Op(data[0]), A: data[1], B: data[2], C: data[3],
			Imm: int64(binary.LittleEndian.Uint64(data[4:12])),
		})
		data = data[12:]
	}
	return prog
}

func FuzzRun(f *testing.F) {
	r := rand.New(rand.NewPCG(9, 9))
	for i := 0; i < 20; i++ {
		var data []byte
		for _, in := range randomProgram(r, 1+r.IntN(30)) {
			data = append(data, byte(in.Op), in.A, in.B, in.C)
			data = binary.LittleEndian.AppendUint64(data, uint64(in.Imm))
		}
		f.Add(data, r.Uint64(), uint16(r.IntN(600)), r.Uint64())
	}
	f.Fuzz(func(t *testing.T, data []byte, seed uint64, bitsParam uint16, age uint64) {
		// MaxBits from 1 to 600 bits, start age arbitrary: covers r0 truncation.
		l := Limits{Fuel: 20_000, MaxSteps: 5_000, MaxBits: 1 + uint(bitsParam)%600, MaxSubmits: 4, MemSize: 4}
		st := NewState(l)
		st.Age = age
		for run := 0; run < 2; run++ {
			res := Run(decode(data), l, DefaultCosts, st, rng(seed))
			if res.FuelUsed > l.Fuel || res.Steps > l.MaxSteps || len(res.Submissions) > l.MaxSubmits {
				t.Fatalf("limits exceeded: %+v", res)
			}
			if res.Halt < Halted || res.Halt > MemoryFault {
				t.Fatalf("invalid halt %v", res.Halt)
			}
			for _, s := range res.Submissions {
				if s.Sign() <= 0 || uint(s.BitLen()) > l.MaxBits {
					t.Fatalf("bad submission %v", s)
				}
			}
			for i, x := range res.Regs {
				if uint(x.BitLen()) > l.MaxBits {
					t.Fatalf("r%d has %d bits", i, x.BitLen())
				}
			}
			for i, x := range st.Mem {
				if uint(x.BitLen()) > l.MaxBits {
					t.Fatalf("mem[%d] has %d bits", i, x.BitLen())
				}
			}
		}
	})
}

// fakeEnv issues instances whose answer is the sum of the two parameters.
type fakeEnv struct {
	open     bool
	want     *big.Int
	tasks    int
	answers  [][]*big.Int
	families []string
}

func (e *fakeEnv) RequestPrice() uint64 { return 100 }
func (e *fakeEnv) AnswerPrice() uint64  { return 50 }
func (e *fakeEnv) Drop()                { e.open = false }
func (e *fakeEnv) AnswerLen() int {
	if e.open {
		return 1
	}
	return 0
}
func (e *fakeEnv) Task(family, level *big.Int) ([2]*big.Int, bool) {
	e.families = append(e.families, family.String()+"/"+level.String())
	if family.Int64() != 7 || e.tasks >= 2 {
		return [2]*big.Int{}, false
	}
	e.tasks++
	e.open = true
	x, y := big.NewInt(int64(10*e.tasks)), big.NewInt(3)
	e.want = new(big.Int).Add(x, y)
	return [2]*big.Int{x, y}, true
}
func (e *fakeEnv) Answer(vals []*big.Int) int64 {
	e.answers = append(e.answers, vals)
	e.open = false
	if vals[0].Cmp(e.want) == 0 {
		return AnswerReward
	}
	return AnswerWrong
}
func (e *fakeEnv) Energy() *big.Int            { return big.NewInt(12345) }
func (e *fakeEnv) Level(family *big.Int) int64 { return family.Int64() * 2 }

func TestTaskAPI(t *testing.T) {
	prog := []Instr{
		set(1, 7), set(2, 3),
		{Op: TASK, A: 4, B: 1, C: 2},                // r4 = 1, r5 = 10, r6 = 3
		op3(ADD, 7, 5, 6),                           // r7 = 13
		{Op: ANSWER, A: 7},                          // r7 = 1
		{Op: ANSWER, A: 8},                          // no open task: r8 = 3
		{Op: TASK, A: 9, B: 1, C: 2},                // r9 = 1, r10 = 20, r11 = 3
		{Op: ANSWER, A: 12},                         // r12 = 0 (wrong answer 0)
		{Op: TASK, A: 13, B: 1, C: 2},               // limit reached: r13 = 0, r14 = r15 = 0
		{Op: TASK, A: 0, B: 12, C: 2},               // family 0 refused: r0 = 0, r1 = r2 = 0
		{Op: ENERGY, A: 3}, {Op: LEVEL, A: 2, B: 5}, // r3 = 12345, r2 = 20
	}
	env := &fakeEnv{}
	st := NewState(DefaultLimits)
	res := RunEnv(prog, DefaultLimits, DefaultCosts, st, rng(1), env)
	want := map[int]int64{4: 1, 5: 10, 6: 3, 7: 1, 8: 3, 9: 1, 10: 20, 11: 3, 12: 0, 13: 0, 14: 0, 15: 0, 0: 0, 1: 0, 3: 12345, 2: 20}
	for r, v := range want {
		if res.Regs[r].Int64() != v {
			t.Errorf("r%d = %s; want %d", r, res.Regs[r], v)
		}
	}
	if res.Halt != Halted || len(env.answers) != 2 || strings.Join(env.families, ",") != "7/3,7/3,7/3,0/3" {
		t.Fatalf("halt %v, answers %d, requests %v", res.Halt, len(env.answers), env.families)
	}
	// Fuel: 4 requests at 100, 2 verified answers at 50 plus one word each,
	// on top of the instruction costs without the world.
	plain := Run(prog, DefaultLimits, DefaultCosts, NewState(DefaultLimits), rng(1))
	if extra := res.FuelUsed - plain.FuelUsed; extra != 4*100+2*(50+1) {
		t.Fatalf("world prices %d; want %d", extra, 4*100+2*51)
	}
	// Without a world TASK is refused and ANSWER finds no task.
	if plain.Regs[4].Sign() != 0 || plain.Regs[7].Int64() != AnswerNoTask || plain.Regs[3].Sign() != 0 {
		t.Fatalf("nil env: r4 %s r7 %s r3 %s", plain.Regs[4], plain.Regs[7], plain.Regs[3])
	}
}

// A TASK whose request price the remaining fuel cannot pay is refused without
// reaching the world (ARCH 12.6, item 6); an ANSWER whose verification price
// it cannot pay stops the run before the call.
func TestTaskPriceNeedsFuel(t *testing.T) {
	env := &fakeEnv{}
	l := DefaultLimits
	l.Fuel = 100 // SET costs 1, TASK costs 1 + 2 + 100
	res := RunEnv([]Instr{set(1, 7), {Op: TASK, A: 4, B: 1, C: 2}, set(5, 9), {Op: TASK, A: 4, B: 1, C: 2}}, l, DefaultCosts, NewState(l), rng(1), env)
	if res.Halt != Halted || len(env.families) != 0 || res.FuelUsed != 8 || res.Regs[4].Int64() != TaskRefused || res.Regs[5].Sign() != 0 {
		t.Fatalf("%+v, requests %v", res, env.families)
	}
	env = &fakeEnv{}
	l.Fuel = 110 // 104 for SET and TASK, ANSWER needs more than 50
	res = RunEnv([]Instr{set(1, 7), {Op: TASK, A: 4, B: 1, C: 2}, {Op: ANSWER, A: 6}}, l, DefaultCosts, NewState(l), rng(1), env)
	if res.Halt != OutOfFuel || len(env.families) != 1 || len(env.answers) != 0 || res.FuelUsed != 104 {
		t.Fatalf("%+v, requests %v, answers %d", res, env.families, len(env.answers))
	}
	// A TASK refused for fuel still replaces the open task.
	env = &fakeEnv{}
	l.Fuel = 120
	res = RunEnv([]Instr{set(1, 7), {Op: TASK, A: 4, B: 1, C: 2}, {Op: TASK, A: 4, B: 1, C: 2}, {Op: ANSWER, A: 6}}, l, DefaultCosts, NewState(l), rng(1), env)
	if res.Halt != Halted || len(env.families) != 1 || len(env.answers) != 0 || res.Regs[6].Int64() != AnswerNoTask {
		t.Fatalf("%+v, requests %v, answers %d", res, env.families, len(env.answers))
	}
}
