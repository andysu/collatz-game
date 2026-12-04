package vm

import (
	"encoding/binary"
	"fmt"
	"math/big"
	"math/rand/v2"
	"testing"
)

func run2(t *testing.T, p Program, l Limits) Result {
	t.Helper()
	return RunProgram(p, l, DefaultCosts, NewState(l), rng(1), nil)
}

func call(dst, args uint8, fn int64) Instr { return Instr{Op: CALL, A: dst, B: args, Imm: fn} }
func ret(results uint8) Instr              { return Instr{Op: RET, B: results} }

// The format 1 instructions behave in format 2 exactly as in format 1: the
// two interpreters agree on random format 1 programs, with and without a world.
func TestFormat2RunsFormat1(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 5))
	for i := range 2000 {
		prog := randomProgram(r, 1+r.IntN(60))
		for k := range prog {
			prog[k].Op %= numOps // CALL and RET mean something in format 2
		}
		seed, age := r.Uint64(), r.Uint64N(1000)
		l := DefaultLimits
		l.MaxBits = 1 + r.UintN(300)
		s1, s2 := NewState(l), NewState(l)
		s1.Age, s2.Age = age, age
		var e1, e2 Env
		f1, f2 := &fakeEnv{}, &fakeEnv{}
		if i%2 == 0 {
			e1, e2 = f1, f2
		}
		x := RunEnv(prog, l, DefaultCosts, s1, rng(seed), e1)
		y := RunProgram(Program{Code: prog}, l, DefaultCosts, s2, rng(seed), e2)
		if fmt.Sprint(x) != fmt.Sprint(y) || fmt.Sprint(s1) != fmt.Sprint(s2) || fmt.Sprint(f1) != fmt.Sprint(f2) {
			t.Fatalf("program %d differs:\n%v\n%v", i, x, y)
		}
	}
}

func TestOpNames(t *testing.T) {
	if CALL.Name(2) != "CALL" || VMOV.Name(2) != "VMOV" || CALL.Name(1) != "NOP" || CALL.String() != "NOP" ||
		ADD.Name(2) != "ADD" || Op(NumOps2).Name(2) != "NOP" || len(opNames2) != NumOps2-NumOps {
		t.Fatal("format 2 opcode names out of sync")
	}
}

// CALL copies the parameters into a new frame, RET copies the results back;
// the frames of caller and callee do not share registers.
func TestCallReturn(t *testing.T) {
	p := Program{
		Code: []Instr{
			set(1, 5), set(2, 7), set(4, 100),
			call(3, 1, 1),      // r3, r4 = add(r1, r2), sub(r1, r2)
			{Op: SUBMIT, A: 3}, // 12
			{Op: SUBMIT, A: 1}, // 5: untouched by the callee
			ret(0),             // the entry function: stop
			op3(ADD, 2, 0, 1),  // 7: r2 = r0 + r1
			op3(SUB, 3, 0, 1),  // r3 = r0 - r1
			set(0, 99),         // the callee's r0, not the caller's r1
			{Op: NOP},
			ret(2), // return r2, r3
		},
		Funcs: []Func{{Entry: 0, Regs: 8}, {Entry: 7, Params: 2, Results: 2, Regs: 6}},
	}
	res := run2(t, p, DefaultLimits)
	if res.Halt != Halted || fmt.Sprint(res.Submissions) != "[12 5]" || res.Regs[4].Int64() != -2 || res.Regs[1].Int64() != 5 {
		t.Fatalf("%+v", res)
	}
}

// Recursion: f(n) = n + f(n-1), f(0) = 0; without a base case the stack
// overflows with DepthFault.
func TestRecursionAndDepth(t *testing.T) {
	sum := Program{
		Code: []Instr{
			set(1, 10), call(2, 1, 1), {Op: SUBMIT, A: 2}, {Op: HALT},
			{Op: JZ, A: 0, Imm: 9}, // 4: if n = 0 return 0
			set(1, 1), op3(SUB, 1, 0, 1), call(2, 1, 1), op3(ADD, 3, 0, 2),
			ret(3), // 9: returns r3 (0 for n = 0)
		},
		Funcs: []Func{{Entry: 0}, {Entry: 4, Params: 1, Results: 1, Regs: 4}},
	}
	res := run2(t, sum, DefaultLimits)
	if res.Halt != Halted || fmt.Sprint(res.Submissions) != "[55]" {
		t.Fatalf("%+v", res)
	}
	l := DefaultLimits
	l.MaxDepth = 5
	sum.Code[0] = set(1, 4) // depth 1 + 5 calls
	if res := run2(t, sum, l); res.Halt != DepthFault {
		t.Fatalf("4 nested calls under MaxDepth 5: %v", res.Halt)
	}
	sum.Code[0] = set(1, 3)
	if res := run2(t, sum, l); res.Halt != Halted || fmt.Sprint(res.Submissions) != "[6]" {
		t.Fatalf("%+v", res)
	}
	forever := Program{Code: []Instr{call(0, 0, 0)}, Funcs: []Func{{}}}
	if res := run2(t, forever, DefaultLimits); res.Halt != DepthFault || res.Steps != DefaultMaxDepth {
		t.Fatalf("%+v", res)
	}
}

func TestComparisons(t *testing.T) {
	p := Program{Code: []Instr{
		set(1, -3), set(2, 4),
		op3(LT, 3, 1, 2), op3(LT, 4, 2, 1), op3(EQ, 5, 1, 1), op3(EQ, 6, 1, 2),
		op3(NOT, 7, 0, 0), op3(NOT, 8, 1, 0), op3(NOT, 9, 7, 0),
	}}
	res := run2(t, p, DefaultLimits)
	for r, v := range map[int]int64{3: 1, 4: 0, 5: 1, 6: 0, 7: 1, 8: 0, 9: 0} {
		if res.Regs[r].Int64() != v {
			t.Errorf("r%d = %s; want %d", r, res.Regs[r], v)
		}
	}
}

func TestPow(t *testing.T) {
	l := DefaultLimits
	l.MaxBits = 64
	cases := []struct {
		b, e int64
		want string
		halt Halt
	}{
		{3, 4, "81", Halted}, {-2, 3, "-8", Halted}, {2, 0, "1", Halted}, {0, 0, "1", Halted}, {0, 5, "0", Halted},
		{-1, 1<<40 + 1, "-1", Halted}, {-1, 1 << 40, "1", Halted}, {1, 1 << 62, "1", Halted},
		{5, -1, "0", Halted}, {2, 63, "9223372036854775808", Halted}, {2, 64, "0", MemoryFault}, {3, 1 << 50, "0", MemoryFault},
	}
	for _, c := range cases {
		res := run2(t, Program{Code: []Instr{set(1, c.b), set(2, c.e), set(3, 77), op3(POW, 3, 1, 2)}}, l)
		if res.Halt != c.halt || res.Regs[3].String() != c.want {
			t.Errorf("%d^%d: %s, %v; want %s, %v", c.b, c.e, res.Regs[3], res.Halt, c.want, c.halt)
		}
	}
	// The price grows with the size of the result.
	small := run2(t, Program{Code: []Instr{set(1, 3), set(2, 10), op3(POW, 3, 1, 2)}}, DefaultLimits)
	large := run2(t, Program{Code: []Instr{set(1, 3), set(2, 5000), op3(POW, 3, 1, 2)}}, DefaultLimits)
	if large.FuelUsed <= small.FuelUsed+100 {
		t.Errorf("fuel %d and %d", small.FuelUsed, large.FuelUsed)
	}
}

func TestPowMod(t *testing.T) {
	cases := []struct {
		b, e, m int64
		want    string
	}{
		{3, 200, 1000, new(big.Int).Exp(big.NewInt(3), big.NewInt(200), big.NewInt(1000)).String()},
		{-3, 3, 7, "1"}, {-3, 3, -7, "1"}, {5, 3, 0, "0"}, {5, -1, 7, "0"}, {5, 0, 7, "1"}, {5, 0, 1, "0"},
	}
	for _, c := range cases {
		res := run2(t, Program{Code: []Instr{set(1, c.b), set(2, c.e), set(9, c.m), {Op: POWMOD, A: 3, B: 1, C: 2, Imm: 9}}}, DefaultLimits)
		if res.Halt != Halted || res.Regs[3].String() != c.want {
			t.Errorf("%d^%d mod %d: %s; want %s", c.b, c.e, c.m, res.Regs[3], c.want)
		}
	}
	// The price grows with the exponent bits and the modulus size.
	price := func(e int64, mBits int64) uint64 {
		return run2(t, Program{Code: []Instr{set(1, 3), set(2, e), set(9, 1), set(8, mBits), op3(SHL, 9, 9, 8),
			{Op: POWMOD, A: 3, B: 1, C: 2, Imm: 9}}}, DefaultLimits).FuelUsed
	}
	if !(price(1<<40, 60) > price(1<<10, 60) && price(1<<10, 600) > price(1<<10, 60)) {
		t.Errorf("prices %d %d %d", price(1<<10, 60), price(1<<40, 60), price(1<<10, 600))
	}
}

// MLOAD and MSTORE address the persistent memory by a register.
func TestRegisterAddressedMemory(t *testing.T) {
	l := DefaultLimits
	st := NewState(l)
	p := Program{Code: []Instr{set(1, -1), set(2, 42), {Op: MSTORE, A: 2, B: 1}, {Op: MLOAD, A: 3, B: 1}}}
	res := RunProgram(p, l, DefaultCosts, st, rng(1), nil)
	if res.Regs[3].Int64() != 42 || st.Mem[l.MemSize-1].Int64() != 42 {
		t.Fatalf("%+v %v", res, st.Mem)
	}
	wide := Program{Code: []Instr{set(1, 1), set(4, 100), op3(SHL, 1, 1, 4), op3(ADD, 1, 1, 0), {Op: MLOAD, A: 3, B: 1}}}
	// 2^100 + age (1) ≡ 1 mod 8 with MemSize 8: 2^100 is divisible by 8.
	st.Mem[1].SetInt64(9)
	if res := RunProgram(wide, l, DefaultCosts, st, rng(1), nil); res.Regs[3].Int64() != 9 {
		t.Fatalf("%+v", res)
	}
	l.MemSize = 0
	if res := run2(t, p, l); res.Halt != Halted || res.Regs[3].Sign() != 0 {
		t.Fatalf("no memory: %+v", res)
	}
}

func TestVec(t *testing.T) {
	p := Program{Code: []Instr{
		set(1, 10), set(2, 20), set(3, 30),
		{Op: VPUSH, A: 5, B: 1}, {Op: VPUSH, A: 5, B: 2}, {Op: VPUSH, A: 5, B: 3}, // v5 = [10 20 30]
		{Op: VMOV, A: 6, B: 5},                  // v6 = a copy
		set(4, 1), {Op: VSET, A: 6, B: 4, C: 3}, // v6[1] = 30
		set(4, 7), {Op: VSET, A: 6, B: 4, C: 3}, // out of range: nothing
		set(4, 1), op3(VGET, 7, 5, 4), // r7 = v5[1] = 20
		op3(VGET, 8, 6, 4),             // r8 = v6[1] = 30
		set(4, -1), op3(VGET, 9, 5, 4), // out of range: 0
		op3(VLEN, 10, 6, 0),                   // 3
		{Op: VNEW, A: 6}, op3(VLEN, 11, 6, 0), // 0
		{Op: VMOV, A: 5, B: 5}, op3(VLEN, 12, 5, 0), // a copy onto itself: 3
		op3(VLEN, 13, 1, 0), // the Vec half of r1 is empty
	}}
	res := run2(t, p, DefaultLimits)
	for r, v := range map[int]int64{7: 20, 8: 30, 9: 0, 10: 3, 11: 0, 12: 3, 13: 0, 1: 10} {
		if res.Regs[r].Int64() != v {
			t.Errorf("r%d = %s; want %d", r, res.Regs[r], v)
		}
	}
	if res.Halt != Halted {
		t.Fatal(res.Halt)
	}
}

// A Vec parameter is a copy; a Vec result moves to the caller.
func TestVecCall(t *testing.T) {
	p := Program{
		Code: []Instr{
			set(1, 7), {Op: VPUSH, A: 2, B: 1}, // v2 = [7]
			call(3, 2, 1), // v3 = f(v2)
			op3(VLEN, 4, 2, 0), op3(VLEN, 5, 3, 0), {Op: HALT},
			{Op: VPUSH, A: 0, B: 0}, {Op: VPUSH, A: 0, B: 0}, ret(0), // 6: f(v) = v ++ [v.int, v.int]
		},
		Funcs: []Func{{Entry: 0, Regs: 8}, {Entry: 6, Params: 1, Results: 1}},
	}
	res := run2(t, p, DefaultLimits)
	if res.Halt != Halted || res.Regs[4].Int64() != 1 || res.Regs[5].Int64() != 3 {
		t.Fatalf("%+v", res)
	}
}

func TestHeapLimits(t *testing.T) {
	push := Program{Code: []Instr{set(1, 5), {Op: VPUSH, A: 2, B: 1}, {Op: JMP, Imm: 1}}}
	l := DefaultLimits
	l.MaxVecLen = 3
	if res := run2(t, push, l); res.Halt != HeapFault || res.Steps != 1+2*3+1 {
		t.Fatalf("MaxVecLen: %+v", res)
	}
	l.MaxVecLen, l.HeapWords = 0, 5
	if res := run2(t, push, l); res.Halt != HeapFault || res.Steps != 1+2*5+1 {
		t.Fatalf("HeapWords: %+v", res)
	}
	// VMOV and CALL copies count; VNEW and RET give the words back.
	mov := Program{Code: []Instr{set(1, 5), {Op: VPUSH, A: 2, B: 1}, {Op: VPUSH, A: 2, B: 1}, {Op: VPUSH, A: 2, B: 1}, {Op: VMOV, A: 3, B: 2}}}
	l.HeapWords = 5
	if res := run2(t, mov, l); res.Halt != HeapFault {
		t.Fatalf("VMOV: %+v", res)
	}
	l.HeapWords = 6
	if res := run2(t, mov, l); res.Halt != Halted {
		t.Fatalf("VMOV within the limit: %+v", res)
	}
	// A function that builds a Vec of 4 and returns nothing, called 100 times
	// under a heap of 8 words: the frames give their words back.
	loop := Program{
		Code: []Instr{
			set(1, 100), set(2, 1), call(5, 0, 1), op3(SUB, 1, 1, 2), {Op: JZ, A: 1, Imm: 6}, {Op: JMP, Imm: 2}, {Op: HALT},
			{Op: VPUSH, A: 0, B: 0}, {Op: VPUSH, A: 0, B: 0}, {Op: VPUSH, A: 0, B: 0}, {Op: VPUSH, A: 0, B: 0}, ret(0),
		},
		Funcs: []Func{{Entry: 0}, {Entry: 7}},
	}
	l.HeapWords = 8
	if res := run2(t, loop, l); res.Halt != Halted || res.Regs[1].Sign() != 0 {
		t.Fatalf("RET frees: %+v", res)
	}
	// VSET replaces the words of the element.
	set2 := Program{Code: []Instr{
		set(1, 5), {Op: VPUSH, A: 2, B: 1}, set(3, 1), set(4, 200), op3(SHL, 3, 3, 4), // r3 = 2^200: 4 words
		set(5, 0), {Op: VSET, A: 2, B: 5, C: 3},
	}}
	l.HeapWords = 3
	if res := run2(t, set2, l); res.Halt != HeapFault {
		t.Fatalf("VSET: %+v", res)
	}
	l.HeapWords = 4
	if res := run2(t, set2, l); res.Halt != Halted {
		t.Fatalf("VSET within the limit: %+v", res)
	}
}

// The task API works on frame registers beyond 16.
func TestTaskAPIFormat2(t *testing.T) {
	p := Program{Code: []Instr{
		set(20, 7), set(21, 3),
		{Op: TASK, A: 24, B: 20, C: 21}, // r24 = 1, r25 = 10, r26 = 3
		op3(ADD, 27, 25, 26),            // 13
		{Op: ANSWER, A: 27},             // 1
		{Op: ENERGY, A: 28}, {Op: LEVEL, A: 29, B: 20},
		{Op: MOV, A: 1, B: 24}, {Op: MOV, A: 2, B: 27}, {Op: MOV, A: 3, B: 28}, {Op: MOV, A: 4, B: 29},
	}, Funcs: []Func{{Regs: 32}}}
	env := &fakeEnv{}
	res := RunProgram(p, DefaultLimits, DefaultCosts, NewState(DefaultLimits), rng(1), env)
	if res.Regs[1].Int64() != 1 || res.Regs[2].Int64() != AnswerReward || res.Regs[3].Int64() != 12345 || res.Regs[4].Int64() != 14 {
		t.Fatalf("%+v", res)
	}
}

// The price of CALL grows with the size of the parameters.
func TestCallPrice(t *testing.T) {
	prog := func(bits int64) Program {
		return Program{
			Code:  []Instr{set(1, 1), set(2, bits), op3(SHL, 1, 1, 2), call(3, 1, 1), {Op: HALT}, ret(0)},
			Funcs: []Func{{Entry: 0}, {Entry: 5, Params: 1}},
		}
	}
	small, large := run2(t, prog(10), DefaultLimits), run2(t, prog(6400), DefaultLimits)
	// SHL also grows by 100 words; CALL adds another 100.
	if d := large.FuelUsed - small.FuelUsed; d != 200 {
		t.Fatalf("fuel difference %d; want 200", d)
	}
}

// Empty programs and degenerate functions stop at once without a panic.
func TestDegeneratePrograms(t *testing.T) {
	for _, p := range []Program{
		{}, {Funcs: []Func{{Entry: 5}}}, {Code: []Instr{ret(3)}, Funcs: []Func{{Entry: -7, Params: 9, Results: -2, Regs: 1000}}, Entry: -3},
		{Code: []Instr{call(0, 255, -1)}, Funcs: []Func{{Regs: -1}, {Params: 100, Results: 100, Regs: 2}}},
	} {
		res := run2(t, p, DefaultLimits)
		if res.Halt == 0 || res.Regs[0] == nil {
			t.Fatalf("%+v", res)
		}
	}
}

func randomProgram2(r *rand.Rand) Program {
	p := Program{Code: make([]Instr, 1+r.IntN(60)), Entry: r.IntN(4)}
	for i := range p.Code {
		p.Code[i] = Instr{Op: Op(r.IntN(NumOps2 + 2)), A: uint8(r.IntN(40)), B: uint8(r.IntN(40)), C: uint8(r.IntN(40)),
			Imm: r.Int64N(64) - 16}
	}
	for range 1 + r.IntN(4) {
		p.Funcs = append(p.Funcs, Func{Entry: r.IntN(len(p.Code)), Params: r.IntN(5), Results: r.IntN(5), Regs: r.IntN(40)})
	}
	return p
}

func TestDeterminismFormat2(t *testing.T) {
	r := rand.New(rand.NewPCG(4, 4))
	for i := range 500 {
		p := randomProgram2(r)
		seed := r.Uint64()
		x := RunProgram(p, DefaultLimits, DefaultCosts, NewState(DefaultLimits), rng(seed), &fakeEnv{})
		y := RunProgram(p, DefaultLimits, DefaultCosts, NewState(DefaultLimits), rng(seed), &fakeEnv{})
		if fmt.Sprint(x) != fmt.Sprint(y) {
			t.Fatalf("program %d: runs differ", i)
		}
	}
}

// decode2 turns fuzz bytes into a format 2 program: a byte with the number
// of functions, 4 bytes per function, then 12 bytes per instruction.
func decode2(data []byte) Program {
	var p Program
	if len(data) == 0 {
		return p
	}
	nf := int(data[0] % 8)
	data = data[1:]
	for range nf {
		if len(data) < 4 {
			break
		}
		p.Funcs = append(p.Funcs, Func{Entry: int(data[0]), Params: int(data[1] % 6), Results: int(data[2] % 6), Regs: int(data[3])})
		data = data[4:]
	}
	p.Code = decode(data)
	return p
}

func FuzzRunProgram(f *testing.F) {
	r := rand.New(rand.NewPCG(8, 8))
	for range 30 {
		p := randomProgram2(r)
		data := []byte{byte(len(p.Funcs))}
		for _, fn := range p.Funcs {
			data = append(data, byte(fn.Entry), byte(fn.Params), byte(fn.Results), byte(fn.Regs))
		}
		for _, in := range p.Code {
			data = append(data, byte(in.Op), in.A, in.B, in.C)
			data = binary.LittleEndian.AppendUint64(data, uint64(in.Imm))
		}
		f.Add(data, r.Uint64(), uint16(r.IntN(600)), r.Uint64(), uint8(r.IntN(10)))
	}
	f.Fuzz(func(t *testing.T, data []byte, seed uint64, bitsParam uint16, age uint64, depth uint8) {
		l := Limits{Fuel: 20_000, MaxSteps: 5_000, MaxBits: 1 + uint(bitsParam)%600, MaxSubmits: 4, MemSize: 4,
			MaxDepth: int(depth), MaxVecLen: 16, HeapWords: 64}
		afterRun = func(frames []frame, heap uint64) { checkFrames(t, l, frames, heap) }
		defer func() { afterRun = nil }()
		st := NewState(l)
		st.Age = age
		p := decode2(data)
		for range 2 {
			res := RunProgram(p, l, DefaultCosts, st, rng(seed), &fakeEnv{})
			if res.FuelUsed > l.Fuel || res.Steps > l.MaxSteps || len(res.Submissions) > l.MaxSubmits {
				t.Fatalf("limits exceeded: %+v", res)
			}
			if res.Halt < Halted || res.Halt > HeapFault {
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

// A POW costs at least the last squaring done by MUL.
func TestPowPriceCoversSquaring(t *testing.T) {
	for _, e := range []int64{100, 2000, 5000} {
		pow := run2(t, Program{Code: []Instr{set(1, 3), set(2, 2*e), op3(POW, 3, 1, 2)}}, DefaultLimits)
		half := run2(t, Program{Code: []Instr{set(1, 3), set(2, e), op3(POW, 3, 1, 2)}}, DefaultLimits)
		mul := run2(t, Program{Code: []Instr{set(1, 3), set(2, e), op3(POW, 3, 1, 2), op3(MUL, 4, 3, 3)}}, DefaultLimits)
		if square := mul.FuelUsed - half.FuelUsed; pow.FuelUsed < square {
			t.Errorf("3^%d costs %d, the squaring of 3^%d %d", 2*e, pow.FuelUsed, e, square)
		}
	}
}

// The price saturates instead of wrapping: a POWMOD of a million-bit
// exponent and modulus at a high word price runs out of fuel at once.
func TestPriceSaturates(t *testing.T) {
	if addSat(^uint64(0)-1, 5) != ^uint64(0) || mulSat(1<<40, 1<<30) != ^uint64(0) || mulSat(3, 4) != 12 || addSat(3, 4) != 7 {
		t.Fatal("saturating arithmetic")
	}
	l := Limits{Fuel: 1 << 32, MaxSteps: 100, MaxBits: 1 << 20, MaxSubmits: 1}
	p := Program{Code: []Instr{
		set(1, 1), set(2, 1<<20-1), op3(SHL, 9, 1, 2), op3(ADD, 9, 9, 1), // m = 2^(2^20-1) + 1
		set(2, 1<<20-200), op3(SHL, 3, 1, 2), // c: about a million bits
		set(4, 3), {Op: POWMOD, A: 5, B: 4, C: 3, Imm: 9},
	}}
	res := RunProgram(p, l, Costs{Base: 1, PerWord: 1 << 16}, NewState(l), rng(1), nil)
	if res.Halt != OutOfFuel || res.Steps != 7 {
		t.Fatalf("%+v", res.Halt)
	}
}

// checkFrames checks the state at the end of a format 2 run: every register
// and Vec element of every frame within MaxBits, Vec lengths within
// MaxVecLen, the frames within MaxDepth and the heap count equal to the Vec
// words and within HeapWords.
func checkFrames(t *testing.T, l Limits, frames []frame, heap uint64) {
	maxDepth := l.MaxDepth
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}
	if len(frames) > maxDepth {
		t.Fatalf("%d frames", len(frames))
	}
	var sum uint64
	for _, f := range frames {
		for i, x := range f.r {
			if uint(x.BitLen()) > l.MaxBits {
				t.Fatalf("r%d has %d bits", i, x.BitLen())
			}
		}
		for _, v := range f.v {
			if v == nil {
				continue
			}
			if len(v.e) > l.MaxVecLen {
				t.Fatalf("a Vec of %d elements", len(v.e))
			}
			var w uint64
			for _, x := range v.e {
				if uint(x.BitLen()) > l.MaxBits {
					t.Fatalf("a Vec element of %d bits", x.BitLen())
				}
				w += words(x)
			}
			if w != v.w {
				t.Fatalf("Vec words %d, counted %d", w, v.w)
			}
			sum += w
		}
	}
	if sum != heap || heap > l.HeapWords {
		t.Fatalf("heap %d, Vec words %d, limit %d", heap, sum, l.HeapWords)
	}
}
