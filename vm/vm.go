// Package vm executes organism programs: linear register bytecode over
// arbitrary-precision integers (HANDOFF.md sections 3.1, 14.1).
//
// The interpreter has no access to files, network, the ledger or the
// evaluator. Every instruction costs fuel that grows with operand size, every
// register and memory cell is bounded in bits, and the number of steps and
// submissions per run is limited. Any byte sequence of opcodes and operands is
// a valid program: register indices wrap modulo NumRegs, jump targets and
// memory addresses wrap modulo program and memory length, and an unknown
// opcode is a no-op. Mutation can therefore never produce an invalid program.
//
// The full instruction set and cost model are documented in docs/vm.md.
package vm

import (
	"encoding/binary"
	"math/big"
	"math/bits"
	"math/rand/v2"

	"github.com/andysu/collatz-game/collatz"
)

// NumRegs is the number of registers r0..r15.
const NumRegs = 16

// Op is an instruction opcode.
type Op uint8

const (
	NOP    Op = iota // no operation
	SET              // rA = Imm
	MOV              // rA = rB
	ADD              // rA = rB + rC
	SUB              // rA = rB - rC
	MUL              // rA = rB * rC
	DIV              // rA = rB / rC truncated; 0 if rC = 0
	MOD              // rA = rB mod rC, Euclidean (0 <= rA < |rC|); 0 if rC = 0
	SHL              // rA = rB << rC (0 << n = 0); fault if rC < 0 or the result exceeds MaxBits
	SHR              // rA = rB >> rC (arithmetic); rA = 0 or -1 if rC exceeds MaxBits; fault if rC < 0
	AND              // rA = rB & rC (two's complement)
	OR               // rA = rB | rC
	XOR              // rA = rB ^ rC
	POPCNT           // rA = number of 1 bits of |rB|
	BITLEN           // rA = bit length of |rB|
	V2               // rA = v2(|rB|); 0 if rB = 0
	GCD              // rA = gcd(|rB|, |rC|)
	COL              // rA = C(rB); 0 if rB <= 0
	ACC              // rA = T(rB); 0 if rB is not a positive odd number
	RAND             // rA = uniform random integer in [0, 2^k), k = clamp(rB, 0, MaxBits)
	JMP              // pc = Imm mod len(program)
	JZ               // if rA = 0: pc = Imm mod len(program)
	JLT              // if rA < rB: pc = Imm mod len(program)
	JEQ              // if rA = rB: pc = Imm mod len(program)
	LOAD             // rA = mem[Imm mod MemSize]
	STORE            // mem[Imm mod MemSize] = rA
	SUBMIT           // submit rA to the evaluator if rA > 0 and the submit limit is not reached
	HALT             // stop
	numOps
)

// NumOps is the number of defined opcodes; opcodes >= NumOps execute as NOP.
const NumOps = int(numOps)

var opNames = [...]string{
	"NOP", "SET", "MOV", "ADD", "SUB", "MUL", "DIV", "MOD", "SHL", "SHR",
	"AND", "OR", "XOR", "POPCNT", "BITLEN", "V2", "GCD", "COL", "ACC", "RAND",
	"JMP", "JZ", "JLT", "JEQ", "LOAD", "STORE", "SUBMIT", "HALT",
}

// String returns the mnemonic, or "NOP" for an undefined opcode.
func (o Op) String() string {
	if int(o) < len(opNames) {
		return opNames[o]
	}
	return "NOP"
}

// Instr is one instruction. A, B and C are register operands (taken modulo
// NumRegs); Imm is the immediate used by SET, jumps, LOAD and STORE.
type Instr struct {
	Op      Op
	A, B, C uint8
	Imm     int64
}

// Limits bounds one run. All fields must be positive except MemSize, which may be 0.
type Limits struct {
	Fuel       uint64 `json:"fuel"`        // fuel available for one run
	MaxSteps   uint64 `json:"max_steps"`   // maximum executed instructions
	MaxBits    uint   `json:"max_bits"`    // maximum bit length of any register or memory value
	MaxSubmits int    `json:"max_submits"` // maximum accepted submissions per run
	MemSize    int    `json:"mem_size"`    // number of persistent memory cells
}

// Costs is the fuel model: an instruction costs Base + PerWord * work, where
// work is the operation's size in 64-bit words (see docs/vm.md).
type Costs struct {
	Base    uint64 `json:"base"`
	PerWord uint64 `json:"per_word"`
}

// DefaultLimits and DefaultCosts are the initial parameters; the ecosystem
// configuration may override them.
var (
	DefaultLimits = Limits{Fuel: 100_000, MaxSteps: 50_000, MaxBits: 1 << 14, MaxSubmits: 8, MemSize: 8}
	DefaultCosts  = Costs{Base: 1, PerWord: 1}
)

// State is the organism's persistent state between runs.
type State struct {
	Mem []*big.Int // persistent memory, length MemSize
	Age uint64     // number of completed runs; placed in r0 at the start of a run
}

// NewState returns a zeroed state for the given limits.
func NewState(l Limits) *State {
	s := &State{Mem: make([]*big.Int, l.MemSize)}
	for i := range s.Mem {
		s.Mem[i] = new(big.Int)
	}
	return s
}

// Halt is the reason a run stopped.
type Halt int

const (
	Halted      Halt = iota + 1 // HALT executed or pc left the program
	OutOfFuel                   // the next instruction cost more than the remaining fuel
	StepLimit                   // MaxSteps instructions executed
	MemoryFault                 // a result would exceed MaxBits, or a negative shift
)

func (h Halt) String() string {
	switch h {
	case Halted:
		return "halted"
	case OutOfFuel:
		return "out_of_fuel"
	case StepLimit:
		return "step_limit"
	case MemoryFault:
		return "memory_fault"
	default:
		return "unknown"
	}
}

// Result describes one finished run.
type Result struct {
	Halt        Halt
	Steps       uint64
	FuelUsed    uint64
	Submissions []*big.Int
	Regs        [NumRegs]*big.Int
}

func words(x *big.Int) uint64 { return uint64(x.BitLen())/64 + 1 }

func clampBits(x *big.Int, max uint) (uint, bool) {
	if x.Sign() < 0 {
		return 0, false
	}
	if !x.IsUint64() || x.Uint64() > uint64(max) {
		return max + 1, true
	}
	return uint(x.Uint64()), true
}

func wrap(imm int64, n int) int {
	m := imm % int64(n)
	if m < 0 {
		m += int64(n)
	}
	return int(m)
}

// Run executes prog once with the given limits, costs, state and random
// source. It updates st.Mem and increments st.Age. The random source must be
// deterministic for reproducible runs. Run never panics on any program.
func Run(prog []Instr, l Limits, c Costs, st *State, rng *rand.Rand) Result {
	var res Result
	r := &res.Regs
	for i := range r {
		r[i] = new(big.Int)
	}
	// r0 = Age, truncated to the low MaxBits bits so no register starts above the limit.
	r[0].SetUint64(st.Age)
	if uint(r[0].BitLen()) > l.MaxBits {
		mask := new(big.Int).Lsh(big.NewInt(1), l.MaxBits)
		r[0].And(r[0], mask.Sub(mask, big.NewInt(1)))
	}
	st.Age++

	fuel := l.Fuel
	pc := 0
	for {
		if pc < 0 || pc >= len(prog) {
			res.Halt = Halted
			return res
		}
		if res.Steps >= l.MaxSteps {
			res.Halt = StepLimit
			return res
		}
		in := prog[pc]
		a, b, cc := r[in.A%NumRegs], r[in.B%NumRegs], r[in.C%NumRegs]
		var cell *big.Int // memory cell addressed by LOAD/STORE, nil if none
		if (in.Op == LOAD || in.Op == STORE) && len(st.Mem) > 0 {
			cell = st.Mem[wrap(in.Imm, len(st.Mem))]
		}
		fault := func() Result {
			a.SetInt64(0) // never expose a value above MaxBits; the destination is always cleared
			res.Halt = MemoryFault
			return res
		}

		work := cost(in.Op, a, b, cc, cell, l)
		price := c.Base + c.PerWord*work
		if price > fuel {
			res.Halt = OutOfFuel
			return res
		}
		fuel -= price
		res.FuelUsed += price
		res.Steps++
		pc++

		switch in.Op {
		case SET:
			a.SetInt64(in.Imm)
		case MOV:
			a.Set(b)
		case ADD:
			a.Add(b, cc)
		case SUB:
			a.Sub(b, cc)
		case MUL:
			if uint(b.BitLen()+cc.BitLen()) > l.MaxBits+1 {
				return fault()
			}
			a.Mul(b, cc)
		case DIV:
			if cc.Sign() == 0 {
				a.SetInt64(0)
			} else {
				a.Quo(b, cc)
			}
		case MOD:
			if cc.Sign() == 0 {
				a.SetInt64(0)
			} else {
				a.Mod(b, cc)
			}
		case SHL:
			n, ok := clampBits(cc, l.MaxBits)
			switch {
			case !ok:
				return fault()
			case b.Sign() == 0:
				a.SetInt64(0) // 0 << n = 0 for any n
			case uint(b.BitLen())+n > l.MaxBits:
				return fault()
			default:
				a.Lsh(b, n)
			}
		case SHR:
			n, ok := clampBits(cc, l.MaxBits)
			if !ok {
				return fault()
			}
			a.Rsh(b, n)
		case AND:
			a.And(b, cc)
		case OR:
			a.Or(b, cc)
		case XOR:
			a.Xor(b, cc)
		case POPCNT:
			a.SetInt64(int64(popcount(b)))
		case BITLEN:
			a.SetInt64(int64(b.BitLen()))
		case V2:
			if b.Sign() == 0 {
				a.SetInt64(0)
			} else {
				a.SetUint64(uint64(b.TrailingZeroBits()))
			}
		case GCD:
			x, y := new(big.Int).Abs(b), new(big.Int).Abs(cc)
			a.GCD(nil, nil, x, y)
		case COL:
			if v, err := collatz.C(b); err == nil {
				a.Set(v)
			} else {
				a.SetInt64(0)
			}
		case ACC:
			if v, err := collatz.T(b); err == nil {
				a.Set(v)
			} else {
				a.SetInt64(0)
			}
		case RAND:
			k, _ := clampBits(b, l.MaxBits)
			if k > l.MaxBits {
				k = l.MaxBits
			}
			randBits(a, k, rng)
		case JMP:
			pc = wrap(in.Imm, len(prog))
		case JZ:
			if a.Sign() == 0 {
				pc = wrap(in.Imm, len(prog))
			}
		case JLT:
			if a.Cmp(b) < 0 {
				pc = wrap(in.Imm, len(prog))
			}
		case JEQ:
			if a.Cmp(b) == 0 {
				pc = wrap(in.Imm, len(prog))
			}
		case LOAD:
			if cell != nil {
				a.Set(cell)
			}
		case STORE:
			if cell != nil {
				cell.Set(a)
			}
		case SUBMIT:
			if a.Sign() > 0 && len(res.Submissions) < l.MaxSubmits {
				res.Submissions = append(res.Submissions, new(big.Int).Set(a))
			}
		case HALT:
			res.Halt = Halted
			return res
		}
		if uint(a.BitLen()) > l.MaxBits {
			return fault()
		}
	}
}

// cost returns the work of an instruction in 64-bit words, computed before
// executing it from operand sizes only. cell is the memory cell addressed by
// LOAD or STORE, or nil.
func cost(op Op, a, b, c, cell *big.Int, l Limits) uint64 {
	switch op {
	case SET, JMP, JZ, HALT:
		return 0
	case MOV, POPCNT, BITLEN, V2, COL, ACC, SHR:
		return words(b)
	case ADD, SUB, AND, OR, XOR:
		return max(words(b), words(c))
	case MUL, DIV, MOD:
		return words(b) * words(c)
	case GCD:
		w := max(words(b), words(c))
		return w * w
	case SHL:
		n, ok := clampBits(c, l.MaxBits)
		if !ok {
			return words(b)
		}
		return words(b) + uint64(n)/64
	case RAND:
		k, _ := clampBits(b, l.MaxBits)
		return uint64(min(k, l.MaxBits))/64 + 1
	case JLT, JEQ:
		return max(words(a), words(b))
	case LOAD:
		if cell == nil {
			return 1
		}
		return max(words(a), words(cell))
	case STORE, SUBMIT:
		return words(a)
	default:
		return 0
	}
}

func popcount(x *big.Int) int {
	n := 0
	for _, w := range x.Bits() { // Bits is the magnitude
		n += bits.OnesCount(uint(w))
	}
	return n
}

// randBits sets z to a uniform random integer in [0, 2^k) in time linear in k.
func randBits(z *big.Int, k uint, rng *rand.Rand) {
	buf := make([]byte, (k+7)/8)
	for i := 0; i < len(buf); i += 8 {
		var w [8]byte
		binary.LittleEndian.PutUint64(w[:], rng.Uint64())
		copy(buf[i:], w[:])
	}
	if r := k % 8; r != 0 {
		buf[0] &= byte(1)<<r - 1 // buf is big-endian for SetBytes: buf[0] holds the top bits
	}
	z.SetBytes(buf)
}
