package dsl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"math/rand/v2"

	"github.com/andysu/collatz-game/collatz"
	"github.com/andysu/collatz-game/vm"
)

// The reference interpreter walks the tree with the semantics of the DSL. It
// stops with errAbort where the vm would stop on a resource (a number above
// MaxBits, a Vec above MaxVecLen, the call depth, a step budget), so a run
// is compared only when both finish.

var errAbort = errors.New("abort")

type value struct {
	i *big.Int
	v []*big.Int
}

func copyVec(v []*big.Int) []*big.Int {
	out := make([]*big.Int, len(v))
	for i, x := range v {
		out[i] = new(big.Int).Set(x)
	}
	return out
}

func (x value) copy() value {
	c := value{i: new(big.Int), v: copyVec(x.v)}
	if x.i != nil {
		c.i.Set(x.i)
	}
	return c
}

type interp struct {
	g     *Genome
	l     vm.Limits
	env   vm.Env
	rng   *rand.Rand
	mem   []*big.Int
	subs  []*big.Int
	steps int
	depth int
}

const interpSteps = 200_000

func (in *interp) check(x *big.Int) error {
	if uint(x.BitLen()) > in.l.MaxBits {
		return errAbort
	}
	return nil
}

// run runs the entry module with the age.
func (in *interp) run(age uint64) error {
	a := new(big.Int).SetUint64(age)
	if uint(a.BitLen()) > in.l.MaxBits {
		mask := new(big.Int).Lsh(big.NewInt(1), in.l.MaxBits)
		a.And(a, mask.Sub(mask, big.NewInt(1)))
	}
	m, _ := in.g.Module(in.g.Entry)
	in.depth = 1
	_, err := in.call(m, []value{{i: a}})
	return err
}

func (in *interp) call(m *Module, args []value) ([]value, error) {
	slots := make([]value, len(args))
	for i, a := range args {
		slots[i] = a.copy()
	}
	return in.eval(m.Body, &slots)
}

func clamp(x *big.Int, maxBits uint) (uint, bool) {
	if x.Sign() < 0 {
		return 0, false
	}
	if !x.IsUint64() || x.Uint64() > uint64(maxBits) {
		return maxBits + 1, true
	}
	return uint(x.Uint64()), true
}

// randBits is the vm's draw of a number below 2^k.
func randBits(k uint, rng *rand.Rand) *big.Int {
	buf := make([]byte, (k+7)/8)
	for i := 0; i < len(buf); i += 8 {
		var w [8]byte
		binary.LittleEndian.PutUint64(w[:], rng.Uint64())
		copy(buf[i:], w[:])
	}
	if r := k % 8; r != 0 {
		buf[0] &= byte(1)<<r - 1
	}
	return new(big.Int).SetBytes(buf)
}

func b2i(b bool) *big.Int {
	if b {
		return big.NewInt(1)
	}
	return big.NewInt(0)
}

func one(x *big.Int) []value { return []value{{i: x}} }

func (in *interp) eval(n *Node, slots *[]value) ([]value, error) {
	if in.steps++; in.steps > interpSteps {
		return nil, errAbort
	}
	ev := func(k *Node) (value, error) {
		vs, err := in.eval(k, slots)
		if err != nil || len(vs) == 0 {
			return value{}, err
		}
		return vs[0], nil
	}
	ints := func() ([]*big.Int, error) {
		out := make([]*big.Int, len(n.Kids))
		for i, k := range n.Kids {
			v, err := ev(k)
			if err != nil {
				return nil, err
			}
			out[i] = v.i
		}
		return out, nil
	}
	intRes := func(x *big.Int) ([]value, error) {
		if err := in.check(x); err != nil {
			return nil, err
		}
		return one(x), nil
	}
	switch n.Op {
	case IntConst:
		return intRes(big.NewInt(n.Val))
	case BoolConst:
		return one(big.NewInt(n.Val)), nil
	case Skip:
		return nil, nil
	case Var:
		return []value{(*slots)[n.Val].copy()}, nil
	case Set:
		v, err := ev(n.Kids[0])
		if err != nil {
			return nil, err
		}
		(*slots)[n.Val] = v
		return nil, nil
	case Seq:
		if _, err := in.eval(n.Kids[0], slots); err != nil {
			return nil, err
		}
		return in.eval(n.Kids[1], slots)
	case If:
		c, err := ev(n.Kids[0])
		if err != nil {
			return nil, err
		}
		if c.i.Sign() != 0 {
			return in.eval(n.Kids[1], slots)
		}
		return in.eval(n.Kids[2], slots)
	case Let:
		vs, err := in.eval(n.Kids[0], slots)
		if err != nil {
			return nil, err
		}
		k := len(*slots)
		*slots = append(*slots, vs...)
		r, err := in.eval(n.Kids[1], slots)
		*slots = (*slots)[:k]
		return r, err
	case Repeat:
		c, err := ev(n.Kids[0])
		if err != nil {
			return nil, err
		}
		for k := new(big.Int).Set(c.i); k.Sign() > 0; k.Sub(k, big.NewInt(1)) {
			if _, err := in.eval(n.Kids[1], slots); err != nil {
				return nil, err
			}
		}
		return nil, nil
	case While:
		for {
			c, err := ev(n.Kids[0])
			if err != nil {
				return nil, err
			}
			if c.i.Sign() == 0 {
				return nil, nil
			}
			if _, err := in.eval(n.Kids[1], slots); err != nil {
				return nil, err
			}
		}
	case Call:
		args := make([]value, len(n.Kids))
		for i, k := range n.Kids {
			v, err := ev(k)
			if err != nil {
				return nil, err
			}
			args[i] = v
		}
		if in.depth >= max(in.l.MaxDepth, 1) {
			return nil, errAbort
		}
		in.depth++
		m, _ := in.g.Module(uint64(n.Val))
		r, err := in.call(m, args)
		in.depth--
		return r, err
	case Values:
		out := make([]value, len(n.Kids))
		for i, k := range n.Kids {
			v, err := ev(k)
			if err != nil {
				return nil, err
			}
			out[i] = v
		}
		return out, nil
	case VSet:
		x, err := ints()
		if err != nil {
			return nil, err
		}
		v := (*slots)[n.Val].v
		if x[0].IsInt64() && x[0].Int64() >= 0 && x[0].Int64() < int64(len(v)) {
			v[x[0].Int64()] = new(big.Int).Set(x[1])
		}
		return nil, nil
	case Push:
		x, err := ints()
		if err != nil {
			return nil, err
		}
		s := &(*slots)[n.Val]
		if len(s.v) >= in.l.MaxVecLen {
			return nil, errAbort
		}
		s.v = append(s.v, new(big.Int).Set(x[0]))
		return nil, nil
	case NewVec:
		return []value{{i: new(big.Int)}}, nil
	case Len, Get, Answer:
		v, err := ev(n.Kids[0])
		if err != nil {
			return nil, err
		}
		switch n.Op {
		case Len:
			return one(big.NewInt(int64(len(v.v)))), nil
		case Get:
			i, err := ev(n.Kids[1])
			if err != nil {
				return nil, err
			}
			if i.i.IsInt64() && i.i.Int64() >= 0 && i.i.Int64() < int64(len(v.v)) {
				return one(new(big.Int).Set(v.v[i.i.Int64()])), nil
			}
			return one(new(big.Int)), nil
		}
		k := in.env.AnswerLen()
		if k == 0 {
			return one(big.NewInt(vm.AnswerNoTask)), nil
		}
		vals := make([]*big.Int, min(k, vm.MaxAnswerLen))
		for i := range vals {
			vals[i] = new(big.Int)
			if i < len(v.v) {
				vals[i].Set(v.v[i])
			}
		}
		return one(big.NewInt(in.env.Answer(vals))), nil
	case Energy:
		return intRes(new(big.Int).Set(in.env.Energy()))
	}
	x, err := ints()
	if err != nil {
		return nil, err
	}
	switch n.Op {
	case Add:
		return intRes(new(big.Int).Add(x[0], x[1]))
	case Sub:
		return intRes(new(big.Int).Sub(x[0], x[1]))
	case Mul:
		if uint(x[0].BitLen()+x[1].BitLen()) > in.l.MaxBits+1 {
			return nil, errAbort
		}
		return intRes(new(big.Int).Mul(x[0], x[1]))
	case Div, Mod:
		if x[1].Sign() == 0 {
			return one(new(big.Int)), nil
		}
		if n.Op == Div {
			return intRes(new(big.Int).Quo(x[0], x[1]))
		}
		return intRes(new(big.Int).Mod(x[0], x[1]))
	case Shl:
		k, ok := clamp(x[1], in.l.MaxBits)
		switch {
		case !ok:
			return one(new(big.Int)), nil
		case x[0].Sign() == 0:
			return one(new(big.Int)), nil
		case uint(x[0].BitLen())+k > in.l.MaxBits:
			return nil, errAbort
		}
		return intRes(new(big.Int).Lsh(x[0], k))
	case Shr:
		k, ok := clamp(x[1], in.l.MaxBits)
		if !ok {
			return one(new(big.Int)), nil
		}
		return intRes(new(big.Int).Rsh(x[0], k))
	case BAnd:
		return intRes(new(big.Int).And(x[0], x[1]))
	case BOr:
		return intRes(new(big.Int).Or(x[0], x[1]))
	case BXor:
		return intRes(new(big.Int).Xor(x[0], x[1]))
	case Popcount:
		c := 0
		for _, w := range new(big.Int).Abs(x[0]).Bits() {
			for ; w != 0; w &= w - 1 {
				c++
			}
		}
		return intRes(big.NewInt(int64(c)))
	case Bitlen:
		return intRes(big.NewInt(int64(x[0].BitLen())))
	case V2:
		if x[0].Sign() == 0 {
			return one(new(big.Int)), nil
		}
		return intRes(big.NewInt(int64(x[0].TrailingZeroBits())))
	case Gcd:
		return intRes(new(big.Int).GCD(nil, nil, new(big.Int).Abs(x[0]), new(big.Int).Abs(x[1])))
	case Col, Acc:
		f := collatz.C
		if n.Op == Acc {
			f = collatz.T
		}
		v, err := f(x[0])
		if err != nil {
			return one(new(big.Int)), nil
		}
		return intRes(new(big.Int).Set(v))
	case Rand:
		k, _ := clamp(x[0], in.l.MaxBits)
		return intRes(randBits(min(k, in.l.MaxBits), in.rng))
	case Pow:
		b := x[0]
		e, ok := clamp(x[1], in.l.MaxBits)
		switch {
		case !ok:
			return one(new(big.Int)), nil
		case b.Sign() == 0:
			return one(b2i(x[1].Sign() == 0)), nil
		case b.CmpAbs(big.NewInt(1)) == 0:
			if b.Sign() < 0 && x[1].Bit(0) == 1 {
				return one(big.NewInt(-1)), nil
			}
			return one(big.NewInt(1)), nil
		case e > in.l.MaxBits || uint64(b.BitLen()-1)*uint64(e)+1 > uint64(in.l.MaxBits):
			return nil, errAbort
		}
		return intRes(new(big.Int).Exp(b, big.NewInt(int64(e)), nil))
	case PowMod:
		m := new(big.Int).Abs(x[2])
		if m.Sign() == 0 || x[1].Sign() < 0 {
			return one(new(big.Int)), nil
		}
		return intRes(new(big.Int).Exp(new(big.Int).Mod(x[0], m), x[1], m))
	case Lt:
		return one(b2i(x[0].Cmp(x[1]) < 0)), nil
	case Eq:
		return one(b2i(x[0].Cmp(x[1]) == 0)), nil
	case And:
		return one(new(big.Int).And(x[0], x[1])), nil
	case Or:
		return one(new(big.Int).Or(x[0], x[1])), nil
	case Not:
		return one(b2i(x[0].Sign() == 0)), nil
	case Task:
		params, ok := in.env.Task(new(big.Int).Set(x[0]), new(big.Int).Set(x[1]))
		v := []*big.Int{big.NewInt(vm.TaskRefused), new(big.Int), new(big.Int)}
		if ok {
			v[0].SetInt64(vm.TaskIssued)
			for i, p := range params {
				if p != nil {
					v[i+1].Set(p)
				}
			}
			for _, p := range v {
				if err := in.check(p); err != nil {
					return nil, err
				}
			}
		}
		return []value{{i: new(big.Int), v: v}}, nil
	case MemGet:
		if len(in.mem) == 0 {
			return one(new(big.Int)), nil
		}
		return one(new(big.Int).Set(in.mem[bigMod(x[0], len(in.mem))])), nil
	case MemSet:
		if len(in.mem) > 0 {
			in.mem[bigMod(x[0], len(in.mem))].Set(x[1])
		}
		return nil, nil
	case Submit:
		if x[0].Sign() > 0 && len(in.subs) < in.l.MaxSubmits {
			in.subs = append(in.subs, new(big.Int).Set(x[0]))
		}
		return nil, nil
	case Level:
		return intRes(big.NewInt(in.env.Level(new(big.Int).Set(x[0]))))
	}
	panic(fmt.Sprintf("interp: %s", opString(n.Op)))
}

func bigMod(x *big.Int, n int) int {
	return int(new(big.Int).Mod(x, big.NewInt(int64(n))).Int64())
}

// logEnv is a world for tests: families 1–3 at levels 1–2 are issued (at
// most four per run), with parameters from the request number; the answer
// of length 1 + family mod 3 is right when its first value is p1 + p2.
type logEnv struct {
	open  bool
	fam   int64
	want  *big.Int
	tasks int64
	log   []string
}

func (e *logEnv) RequestPrice() uint64 { return 10 }
func (e *logEnv) AnswerPrice() uint64  { return 5 }
func (e *logEnv) Drop()                { e.open = false; e.log = append(e.log, "drop") }
func (e *logEnv) AnswerLen() int {
	if e.open {
		return 1 + int(e.fam%3)
	}
	return 0
}
func (e *logEnv) Task(family, level *big.Int) ([2]*big.Int, bool) {
	e.log = append(e.log, fmt.Sprintf("task %s %s", family, level))
	e.open = false
	if !family.IsInt64() || family.Int64() < 1 || family.Int64() > 3 || !level.IsInt64() || level.Int64() < 1 ||
		level.Int64() > 2 || e.tasks >= 4 {
		return [2]*big.Int{}, false
	}
	e.tasks++
	e.open, e.fam = true, family.Int64()
	p1, p2 := big.NewInt(7*e.tasks), big.NewInt(family.Int64())
	e.want = new(big.Int).Add(p1, p2)
	return [2]*big.Int{p1, p2}, true
}
func (e *logEnv) Answer(vals []*big.Int) int64 {
	e.log = append(e.log, fmt.Sprintf("answer %v", vals))
	e.open = false
	if vals[0].Cmp(e.want) == 0 {
		return vm.AnswerReward
	}
	return vm.AnswerWrong
}
func (e *logEnv) Energy() *big.Int            { return big.NewInt(777) }
func (e *logEnv) Level(family *big.Int) int64 { return family.Int64() % 5 }
