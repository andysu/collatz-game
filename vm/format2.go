package vm

import (
	"math/big"
	"math/bits"
	"math/rand/v2"

	"github.com/andysu/collatz-game/collatz"
)

// Format 2 opcodes (docs/ARCH.md 11.6, 12.6 item 2). They follow the format 1
// opcodes, so a format 1 program executes them as NOP. Format 2 bytecode is
// made by the DSL compiler, but any Program is still safe to run.
const (
	CALL   Op = iota + numOps // call function Imm mod len(Funcs): parameters from rB…, results to rA…
	RET                       // return rB… as the results of the function; at the entry function: stop
	LT                        // rA = 1 if rB < rC, else 0
	EQ                        // rA = 1 if rB = rC, else 0
	NOT                       // rA = 1 if rB = 0, else 0
	POW                       // rA = rB^rC; 0 if rC < 0; fault if the result exceeds MaxBits
	POWMOD                    // rA = rB^rC mod |m|, m = r(Imm), in [0, |m|); 0 if m = 0 or rC < 0
	MLOAD                     // rA = mem[rB mod MemSize]
	MSTORE                    // mem[rB mod MemSize] = rA
	VNEW                      // vA = empty
	VLEN                      // rA = len(vB)
	VGET                      // rA = vB[rC]; 0 if rC is out of range
	VSET                      // vA[rB] = rC; nothing if rB is out of range
	VPUSH                     // append rB to vA; heap fault beyond MaxVecLen or HeapWords
	VMOV                      // vA = a copy of vB
	numOps2
)

// NumOps2 is the number of opcodes defined in format 2; higher opcodes execute as NOP.
const NumOps2 = int(numOps2)

var opNames2 = [...]string{"CALL", "RET", "LT", "EQ", "NOT", "POW", "POWMOD", "MLOAD", "MSTORE",
	"VNEW", "VLEN", "VGET", "VSET", "VPUSH", "VMOV"}

// Name returns the mnemonic of o in a format (1 or 2), "NOP" for an opcode
// the format does not define.
func (o Op) Name(format int) string {
	if format == 2 && o >= numOps && o < numOps2 {
		return opNames2[o-numOps]
	}
	return o.String()
}

// Limits of format 2 used when the corresponding Limits field is 0.
const (
	MaxArgs          = 4       // parameters and results of a function
	MaxFrameRegs     = 256     // registers of a frame (operands are bytes)
	DefaultMaxDepth  = 64      // frames on the call stack, the entry function included
	DefaultMaxVecLen = 1024    // elements of one Vec
	DefaultHeapWords = 1 << 16 // 64-bit words of all Vec elements of a run
)

// Func is a function of a format 2 program. VM clamps its fields: Params
// and Results to [0, MaxArgs], Regs to [MaxArgs, MaxFrameRegs], Entry
// modulo the code length.
type Func struct {
	Entry   int `json:"entry"`   // index of its first instruction
	Params  int `json:"params"`  // copied from the caller into registers 0…
	Results int `json:"results"` // returned by RET
	Regs    int `json:"regs"`    // registers of a frame; each holds an Int and a Vec
}

// Program is a format 2 program: code and its functions. The run starts
// at function Entry (modulo len(Funcs)) with r0 = Age; without functions
// the code runs as one function of NumRegs registers.
type Program struct {
	Code  []Instr
	Funcs []Func
	Entry int
}

// RunProgram executes a format 2 program once; otherwise as RunEnv. Every
// register of a frame holds an Int and a Vec: Int instructions use the
// first, Vec instructions the second, and CALL and RET copy both. A run
// stops with DepthFault when a call would exceed MaxDepth frames and with
// HeapFault when a Vec would exceed MaxVecLen elements or all Vec elements
// HeapWords words. RunProgram never panics on any program.
func RunProgram(p Program, l Limits, c Costs, st *State, rng *rand.Rand, env Env) Result {
	return runFormat2(p, l, c, st, rng, env)
}

// afterRun, if set (by tests), sees the frames and the heap count at the end
// of every format 2 run.
var afterRun func(frames []frame, heap uint64)

// vec is a Vec value; nil is the empty Vec. Each register owns its Vec:
// VMOV and CALL copy, so a change is never seen through another register.
type vec struct {
	e []*big.Int
	w uint64 // Σ words(e)
}

func (v *vec) words() uint64 {
	if v == nil {
		return 0
	}
	return v.w
}

func (v *vec) len() int {
	if v == nil {
		return 0
	}
	return len(v.e)
}

func (v *vec) clone() *vec {
	if v == nil || len(v.e) == 0 {
		return nil
	}
	c := &vec{e: make([]*big.Int, len(v.e)), w: v.w}
	for i, x := range v.e {
		c.e[i] = new(big.Int).Set(x)
	}
	return c
}

// frame is the state of one active function.
type frame struct {
	r       []*big.Int
	v       []*vec
	ret     int // pc to return to
	dst     int // first result register of the caller
	results int
}

// newFrame returns a frame of n zero registers.
func newFrame(n int) frame {
	f := frame{r: make([]*big.Int, n), v: make([]*vec, n)}
	for i := range f.r {
		f.r[i] = new(big.Int)
	}
	return f
}

// normalize returns the functions with clamped fields.
func normalize(fs []Func, codeLen int) []Func {
	out := make([]Func, len(fs))
	for i, f := range fs {
		f.Params = min(max(f.Params, 0), MaxArgs)
		f.Results = min(max(f.Results, 0), MaxArgs)
		f.Regs = min(max(f.Regs, MaxArgs), MaxFrameRegs)
		if codeLen > 0 {
			f.Entry = wrap(int64(f.Entry), codeLen)
		}
		out[i] = f
	}
	return out
}

// bigWrap returns x mod n (Euclidean), n > 0.
func bigWrap(x *big.Int, n int) int {
	if x.IsInt64() {
		return wrap(x.Int64(), n)
	}
	return int(new(big.Int).Mod(x, big.NewInt(int64(n))).Int64())
}

// addSat and mulSat saturate at the largest uint64, which no fuel budget reaches.
func addSat(x, y uint64) uint64 {
	if s, carry := bits.Add64(x, y, 0); carry == 0 {
		return s
	}
	return ^uint64(0)
}

func mulSat(x, y uint64) uint64 {
	if hi, lo := bits.Mul64(x, y); hi == 0 {
		return lo
	}
	return ^uint64(0)
}

// powBits returns a lower bound of the bit length of b^e for |b| ≥ 2.
func powBits(b *big.Int, e uint) uint64 { return uint64(b.BitLen()-1)*uint64(e) + 1 }

// cost2 returns the work of a format 2 instruction; f is the current frame,
// cell the memory cell of MLOAD or MSTORE (or nil).
func cost2(op Op, in Instr, f *frame, funcs []Func, a, b, c, cell *big.Int, maxBits uint) uint64 {
	n := len(f.r)
	switch op {
	case CALL:
		g := funcs[wrap(in.Imm, len(funcs))]
		w := uint64(g.Regs)/16 + 1 // a new frame
		for i := range g.Params {
			k := (int(in.B) + i) % n
			w += words(f.r[k]) + f.v[k].words()
		}
		return w
	case RET:
		w := uint64(n)/16 + 1
		for i := range f.results {
			w += words(f.r[(int(in.B)+i)%n])
		}
		return w
	case LT, EQ:
		return max(words(b), words(c))
	case NOT:
		return words(b)
	case POW:
		e, ok := clampBits(c, maxBits)
		if !ok || b.CmpAbs(big.NewInt(1)) <= 0 {
			return 1
		}
		// The squarings of the ladder cost Σ (w/2^k)² < w², w the words of
		// the result, bounded from above by bitlen(b)·e (or MaxBits + 1).
		w := min(uint64(b.BitLen())*uint64(e), uint64(maxBits)+1)/64 + 1
		return w * w
	case POWMOD:
		m := f.r[wrap(in.Imm, n)]
		if m.Sign() == 0 || c.Sign() < 0 {
			return 1
		}
		return uint64(max(c.BitLen(), 1))*words(m)*words(m) + words(b)*words(m)
	case MLOAD:
		if cell == nil {
			return words(b)
		}
		return max(words(a), words(cell)) + words(b)
	case MSTORE:
		return words(a) + words(b)
	case VNEW, VLEN:
		return 1
	case VGET:
		v := f.v[int(in.B)%n]
		if c.IsInt64() && c.Int64() >= 0 && c.Int64() < int64(v.len()) {
			return words(v.e[c.Int64()])
		}
		return 1
	case VSET:
		return words(c)
	case VPUSH:
		return words(b) + 1
	case VMOV:
		return f.v[int(in.B)%n].words() + 1
	}
	return 0
}

// runFormat2 is the interpreter of format 2. The format 1 instructions
// behave exactly as in RunEnv (TestFormat2RunsFormat1).
func runFormat2(p Program, l Limits, c Costs, st *State, rng *rand.Rand, env Env) Result {
	var res Result
	code, funcs := p.Code, p.Funcs
	if len(funcs) == 0 {
		funcs = []Func{{Regs: NumRegs}}
	}
	funcs = normalize(funcs, len(code))
	maxDepth, maxVecLen, heapWords := l.MaxDepth, l.MaxVecLen, l.HeapWords
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}
	if maxVecLen <= 0 {
		maxVecLen = DefaultMaxVecLen
	}
	if heapWords == 0 {
		heapWords = DefaultHeapWords
	}
	entry := funcs[wrap(int64(p.Entry), len(funcs))]
	frames := []frame{newFrame(entry.Regs)}
	heap := uint64(0) // words of all Vec elements

	// r0 = Age, truncated to the low MaxBits bits so no register starts above the limit.
	r0 := frames[0].r[0]
	r0.SetUint64(st.Age)
	if uint(r0.BitLen()) > l.MaxBits {
		mask := new(big.Int).Lsh(big.NewInt(1), l.MaxBits)
		r0.And(r0, mask.Sub(mask, big.NewInt(1)))
	}
	st.Age++

	fuel := l.Fuel
	pc := entry.Entry
	halt := Halted
run:
	for {
		if pc < 0 || pc >= len(code) {
			break // Halted
		}
		if res.Steps >= l.MaxSteps {
			halt = StepLimit
			break
		}
		in := code[pc]
		op := in.Op
		f := &frames[len(frames)-1]
		n := len(f.r)
		a, b, cc := f.r[int(in.A)%n], f.r[int(in.B)%n], f.r[int(in.C)%n]
		var cell *big.Int // memory cell addressed by LOAD/STORE/MLOAD/MSTORE, nil if none
		if len(st.Mem) > 0 {
			switch op {
			case LOAD, STORE:
				cell = st.Mem[wrap(in.Imm, len(st.Mem))]
			case MLOAD, MSTORE:
				cell = st.Mem[bigWrap(b, len(st.Mem))]
			}
		}

		var work uint64
		if op < numOps {
			work = cost(op, a, b, cc, cell, l.MaxBits)
		} else {
			work = cost2(op, in, f, funcs, a, b, cc, cell, l.MaxBits)
		}
		// Saturating: the work of POWMOD reaches 2^48.
		price := addSat(c.Base, mulSat(c.PerWord, work))
		var vals []*big.Int // ANSWER operands
		unpaid := false     // TASK whose request price the fuel does not cover
		if env != nil {
			switch op {
			case TASK:
				if p := env.RequestPrice(); price <= fuel && p <= fuel-price {
					price = addSat(price, p)
				} else {
					unpaid = true // refused without a request (ARCH 12.6, item 6)
				}
			case ANSWER:
				if k := env.AnswerLen(); k > 0 {
					vals = make([]*big.Int, min(k, MaxAnswerLen))
					for i := range vals {
						vals[i] = f.r[(int(in.A)+i)%n]
						price = addSat(price, mulSat(c.PerWord, words(vals[i])))
					}
					price = addSat(price, env.AnswerPrice())
				}
			}
		}
		if price > fuel {
			halt = OutOfFuel
			break
		}
		fuel -= price
		res.FuelUsed += price
		res.Steps++
		pc++

		switch op {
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
				halt = faultAt(a)
				break run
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
			k, ok := clampBits(cc, l.MaxBits)
			switch {
			case !ok:
				halt = faultAt(a)
				break run
			case b.Sign() == 0:
				a.SetInt64(0) // 0 << n = 0 for any n
			case uint(b.BitLen())+k > l.MaxBits:
				halt = faultAt(a)
				break run
			default:
				a.Lsh(b, k)
			}
		case SHR:
			k, ok := clampBits(cc, l.MaxBits)
			if !ok {
				halt = faultAt(a)
				break run
			}
			a.Rsh(b, k)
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
			pc = wrap(in.Imm, len(code))
		case JZ:
			if a.Sign() == 0 {
				pc = wrap(in.Imm, len(code))
			}
		case JLT:
			if a.Cmp(b) < 0 {
				pc = wrap(in.Imm, len(code))
			}
		case JEQ:
			if a.Cmp(b) == 0 {
				pc = wrap(in.Imm, len(code))
			}
		case LOAD, MLOAD:
			if cell != nil {
				a.Set(cell)
			}
		case STORE, MSTORE:
			if cell != nil {
				cell.Set(a)
			}
		case SUBMIT:
			if a.Sign() > 0 && len(res.Submissions) < l.MaxSubmits {
				res.Submissions = append(res.Submissions, new(big.Int).Set(a))
			}
		case HALT:
			break run
		case TASK:
			p1, p2 := f.r[(int(in.A)+1)%n], f.r[(int(in.A)+2)%n]
			var params [maxTaskParams]*big.Int
			ok := false
			if env != nil && unpaid {
				env.Drop() // a new TASK replaces the open task even when refused
			} else if env != nil {
				params, ok = env.Task(new(big.Int).Set(b), new(big.Int).Set(cc))
			}
			p1.SetInt64(0)
			p2.SetInt64(0)
			if ok {
				if params[0] != nil {
					p1.Set(params[0])
				}
				if params[1] != nil {
					p2.Set(params[1])
				}
				if uint(p1.BitLen()) > l.MaxBits || uint(p2.BitLen()) > l.MaxBits {
					p1.SetInt64(0)
					p2.SetInt64(0)
					halt = faultAt(a)
					break run
				}
				a.SetInt64(TaskIssued)
			} else {
				a.SetInt64(TaskRefused)
			}
		case ANSWER:
			code := int64(AnswerNoTask)
			if len(vals) > 0 {
				cp := make([]*big.Int, len(vals))
				for i, v := range vals {
					cp[i] = new(big.Int).Set(v)
				}
				code = env.Answer(cp)
			}
			a.SetInt64(code)
		case ENERGY:
			a.SetInt64(0)
			if env != nil {
				a.Set(env.Energy())
			}
		case LEVEL:
			lv := int64(0)
			if env != nil {
				lv = env.Level(new(big.Int).Set(b))
			}
			a.SetInt64(lv)

		// Format 2.
		case CALL:
			g := funcs[wrap(in.Imm, len(funcs))]
			if len(frames) >= maxDepth {
				halt = DepthFault
				break run
			}
			nf := newFrame(g.Regs)
			var added uint64
			for i := range g.Params {
				k := (int(in.B) + i) % n
				nf.r[i].Set(f.r[k])
				nf.v[i] = f.v[k].clone()
				added += nf.v[i].words()
			}
			if heap+added > heapWords {
				halt = HeapFault
				break run
			}
			heap += added
			nf.ret, nf.dst, nf.results = pc, int(in.A)%n, g.Results
			frames = append(frames, nf)
			pc = g.Entry
		case RET:
			if len(frames) == 1 {
				break run
			}
			caller := &frames[len(frames)-2]
			cn := len(caller.r)
			for i := range f.results { // results ≤ MaxArgs ≤ both frame sizes: no register twice
				src, dst := (int(in.B)+i)%n, (f.dst+i)%cn
				caller.r[dst].Set(f.r[src])
				heap -= caller.v[dst].words()
				caller.v[dst], f.v[src] = f.v[src], nil
			}
			for _, v := range f.v {
				heap -= v.words()
			}
			pc = f.ret
			frames = frames[:len(frames)-1]
		case LT:
			a.SetInt64(bool01(b.Cmp(cc) < 0))
		case EQ:
			a.SetInt64(bool01(b.Cmp(cc) == 0))
		case NOT:
			a.SetInt64(bool01(b.Sign() == 0))
		case POW:
			e, ok := clampBits(cc, l.MaxBits)
			switch {
			case !ok:
				a.SetInt64(0) // a negative exponent
			case b.Sign() == 0: // 0^0 = 1
				a.SetInt64(bool01(cc.Sign() == 0))
			case b.CmpAbs(big.NewInt(1)) == 0: // ±1: the sign follows the parity of any exponent
				if b.Sign() < 0 && cc.Bit(0) == 1 {
					a.SetInt64(-1)
				} else {
					a.SetInt64(1)
				}
			case e > l.MaxBits || powBits(b, e) > uint64(l.MaxBits):
				halt = faultAt(a)
				break run
			default:
				a.Exp(new(big.Int).Set(b), big.NewInt(int64(e)), nil)
			}
		case POWMOD:
			m := new(big.Int).Abs(f.r[wrap(in.Imm, n)])
			if m.Sign() == 0 || cc.Sign() < 0 {
				a.SetInt64(0)
			} else {
				x := new(big.Int).Mod(b, m)
				a.Exp(x, new(big.Int).Set(cc), m)
			}
		case VNEW:
			k := int(in.A) % n
			heap -= f.v[k].words()
			f.v[k] = nil
		case VLEN:
			a.SetInt64(int64(f.v[int(in.B)%n].len()))
		case VGET:
			v := f.v[int(in.B)%n]
			if cc.IsInt64() && cc.Int64() >= 0 && cc.Int64() < int64(v.len()) {
				a.Set(v.e[cc.Int64()])
			} else {
				a.SetInt64(0)
			}
		case VSET:
			v := f.v[int(in.A)%n]
			if b.IsInt64() && b.Int64() >= 0 && b.Int64() < int64(v.len()) {
				old := v.e[b.Int64()]
				if heap-words(old)+words(cc) > heapWords {
					halt = HeapFault
					break run
				}
				heap = heap - words(old) + words(cc)
				v.w = v.w - words(old) + words(cc)
				v.e[b.Int64()] = new(big.Int).Set(cc)
			}
		case VPUSH:
			k := int(in.A) % n
			if f.v[k].len() >= maxVecLen || heap+words(b) > heapWords {
				halt = HeapFault
				break run
			}
			if f.v[k] == nil {
				f.v[k] = &vec{}
			}
			f.v[k].e = append(f.v[k].e, new(big.Int).Set(b))
			f.v[k].w += words(b)
			heap += words(b)
		case VMOV:
			dst, src := int(in.A)%n, int(in.B)%n
			if dst != src {
				if heap-f.v[dst].words()+f.v[src].words() > heapWords {
					halt = HeapFault
					break run
				}
				heap = heap - f.v[dst].words() + f.v[src].words()
				f.v[dst] = f.v[src].clone()
			}
		}
		if uint(a.BitLen()) > l.MaxBits {
			halt = faultAt(a)
			break
		}
	}
	if afterRun != nil {
		afterRun(frames, heap)
	}
	f := &frames[len(frames)-1]
	for i := range res.Regs {
		if i < len(f.r) {
			res.Regs[i] = f.r[i]
		} else {
			res.Regs[i] = new(big.Int)
		}
	}
	res.Halt = halt
	return res
}

// faultAt clears the destination of a faulting instruction, so no value above
// MaxBits is ever exposed, and returns MemoryFault.
func faultAt(a *big.Int) Halt {
	a.SetInt64(0)
	return MemoryFault
}

func bool01(x bool) int64 {
	if x {
		return 1
	}
	return 0
}
