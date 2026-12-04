package dsl

import (
	"fmt"

	"github.com/andysu/collatz-game/vm"
)

// Compile translates a genome into a format 2 program (docs/ARCH.md 12.1).
// Every module becomes a function; slot i lives in register i, the values
// of expressions in the registers from MaxSlots on. Vec values use the Vec
// half of a register, Bool values are 0 and 1. The program starts at the
// entry module with the age in slot 0.
//
// A Vec in a register is counted on the vm heap until the register gets
// another Vec, and CALL copies the Vec half of every argument register; so
// the compiler empties (VNEW) a temporary register with a Vec when it is
// freed and the slots of a let when its body ends. The heap then holds the
// live values and the copies being made, not leftovers.
//
// Two DSL rules differ from the bare instructions: a shift by a negative
// count gives 0 (the vm stops on it), and answer takes the first five
// elements of its Vec (missing ones are 0) as the answer registers.
func Compile(g Genome) (vm.Program, error) {
	if err := Check(g); err != nil {
		return vm.Program{}, err
	}
	c := &compiler{g: &g, index: map[uint64]int{}}
	for i, m := range g.Modules {
		c.index[m.ID] = i
	}
	p := vm.Program{Entry: c.index[g.Entry]}
	for _, m := range g.Modules {
		f, err := c.module(m)
		if err != nil {
			return vm.Program{}, err
		}
		p.Funcs = append(p.Funcs, f)
	}
	p.Code = c.code
	return p, nil
}

type compiler struct {
	g     *Genome
	index map[uint64]int // module id → function
	code  []vm.Instr
	sp    int          // the next free register
	top   int          // the highest register used + 1
	vecs  map[int]bool // temporary registers that may hold a Vec
}

// temp allocates k consecutive registers.
func (c *compiler) temp(k int) int {
	r := c.sp
	c.sp += k
	c.top = max(c.top, c.sp)
	return r
}

// tempOf allocates the registers for a value of type t (one for Unit) and
// notes those of a Vec.
func (c *compiler) tempOf(t Type) int {
	r := c.temp(max(t.Len(), 1))
	for i := range t.Len() {
		if t.At(i) == Vec {
			c.vecs[r+i] = true
		}
	}
	return r
}

// free empties the Vec registers from r on and frees them.
func (c *compiler) free(r int) {
	for ; c.sp > r; c.sp-- {
		if c.vecs[c.sp-1] {
			c.emit(vm.VNEW, c.sp-1, 0, 0, 0)
			delete(c.vecs, c.sp-1)
		}
	}
}

func (c *compiler) emit(op vm.Op, a, b, cc int, imm int64) int {
	c.code = append(c.code, vm.Instr{Op: op, A: uint8(a), B: uint8(b), C: uint8(cc), Imm: imm})
	return len(c.code) - 1
}

// patch sets the target of the jump at i to the next instruction.
func (c *compiler) patch(i int) { c.code[i].Imm = int64(len(c.code)) }

func (c *compiler) module(m Module) (vm.Func, error) {
	c.sp, c.top, c.vecs = MaxSlots, MaxSlots, map[int]bool{}
	f := vm.Func{Entry: len(c.code), Params: len(m.Sig.Params), Results: m.Sig.Results.Len()}
	res := 0
	if f.Results > 0 {
		res = c.temp(f.Results)
	}
	c.expr(m.Body, res, m.Sig.Params)
	c.emit(vm.RET, 0, res, 0, 0)
	if c.top > vm.MaxFrameRegs {
		return vm.Func{}, fmt.Errorf("%w: module %d needs %d registers, more than %d", ErrInvalid, m.ID, c.top, vm.MaxFrameRegs)
	}
	f.Regs = c.top
	return f, nil
}

func (c *compiler) typeOf(n *Node, scope []Kind) Type {
	t, _ := checker{g: c.g}.typeOf(n, scope, nil) // the genome is checked
	return t
}

// move copies a value of kind k from register src to dst.
func (c *compiler) move(k Kind, dst, src int) {
	if dst == src {
		return
	}
	if k == Vec {
		c.emit(vm.VMOV, dst, src, 0, 0)
	} else {
		c.emit(vm.MOV, dst, src, 0, 0)
	}
}

// has reports whether the tree n has a node of op.
func has(n *Node, op Op) bool {
	if n.Op == op {
		return true
	}
	for _, k := range n.Kids {
		if has(k, op) {
			return true
		}
	}
	return false
}

// mutates reports whether n changes slot s.
func mutates(n *Node, s int64) bool {
	if (n.Op == Set || n.Op == VSet || n.Op == Push) && n.Val == s {
		return true
	}
	for _, k := range n.Kids {
		if mutates(k, s) {
			return true
		}
	}
	return false
}

// operands evaluates the kids in order and returns their registers. A
// variable is read in place unless a later kid changes its slot; other
// kids get new registers.
func (c *compiler) operands(kids []*Node, scope []Kind) []int {
	regs := make([]int, len(kids))
	for i, k := range kids {
		inPlace := k.Op == Var
		for _, later := range kids[i+1:] {
			if inPlace && mutates(later, k.Val) {
				inPlace = false
			}
		}
		if inPlace {
			regs[i] = int(k.Val)
			continue
		}
		regs[i] = c.tempOf(c.typeOf(k, scope))
		c.expr(k, regs[i], scope)
	}
	return regs
}

var simple = map[Op]vm.Op{
	Add: vm.ADD, Sub: vm.SUB, Mul: vm.MUL, Div: vm.DIV, Mod: vm.MOD, BAnd: vm.AND, BOr: vm.OR, BXor: vm.XOR,
	Popcount: vm.POPCNT, Bitlen: vm.BITLEN, V2: vm.V2, Gcd: vm.GCD, Col: vm.COL, Acc: vm.ACC, Rand: vm.RAND,
	Pow: vm.POW, Lt: vm.LT, Eq: vm.EQ, And: vm.AND, Or: vm.OR, Not: vm.NOT, Len: vm.VLEN, Get: vm.VGET,
	Level: vm.LEVEL,
}

// expr emits the code of n with its values in registers dst… (dst is unused
// for Unit). The temporary registers are free again afterwards.
func (c *compiler) expr(n *Node, dst int, scope []Kind) {
	defer c.free(c.sp)
	switch n.Op {
	case IntConst, BoolConst:
		c.emit(vm.SET, dst, 0, 0, n.Val)
	case Skip:
	case Var:
		c.move(scope[n.Val], dst, int(n.Val))
	case Set:
		t := c.tempOf(T(scope[n.Val]))
		c.expr(n.Kids[0], t, scope)
		c.move(scope[n.Val], int(n.Val), t)
	case Seq:
		c.expr(n.Kids[0], 0, scope)
		c.expr(n.Kids[1], dst, scope)
	case If:
		cond := c.operands(n.Kids[:1], scope)[0]
		jz := c.emit(vm.JZ, cond, 0, 0, 0)
		c.expr(n.Kids[1], dst, scope)
		jmp := c.emit(vm.JMP, 0, 0, 0, 0)
		c.patch(jz)
		c.expr(n.Kids[2], dst, scope)
		c.patch(jmp)
	case Let:
		t, slot := c.typeOf(n.Kids[0], scope), len(scope)
		if has(n.Kids[0], Let) {
			// A let inside the value uses the same slots: compute aside.
			vals := c.tempOf(t)
			c.expr(n.Kids[0], vals, scope)
			for i := range t.Len() {
				c.move(t.At(i), slot+i, vals+i)
			}
			c.free(vals)
		} else {
			// The value reads only slots below slot; they are empty.
			c.expr(n.Kids[0], slot, scope)
		}
		c.expr(n.Kids[1], dst, append(append([]Kind(nil), scope...), t.Kinds()...))
		for i := range t.Len() {
			if t.At(i) == Vec {
				c.emit(vm.VNEW, slot+i, 0, 0, 0)
			}
		}
	case Repeat:
		k, one, zero, more := c.temp(1), c.temp(1), c.temp(1), c.temp(1)
		c.expr(n.Kids[0], k, scope)
		c.emit(vm.SET, one, 0, 0, 1)
		c.emit(vm.SET, zero, 0, 0, 0)
		loop := len(c.code)
		c.emit(vm.LT, more, zero, k, 0)
		jz := c.emit(vm.JZ, more, 0, 0, 0)
		c.expr(n.Kids[1], 0, scope)
		c.emit(vm.SUB, k, k, one, 0)
		c.emit(vm.JMP, 0, 0, 0, int64(loop))
		c.patch(jz)
	case While:
		loop := len(c.code)
		cond := c.operands(n.Kids[:1], scope)[0]
		jz := c.emit(vm.JZ, cond, 0, 0, 0)
		c.expr(n.Kids[1], 0, scope)
		c.emit(vm.JMP, 0, 0, 0, int64(loop))
		c.patch(jz)
	case Call:
		params := c.g.Modules[c.index[uint64(n.Val)]].Sig.Params
		args := c.tempOf(T(params...))
		for i, k := range n.Kids {
			c.expr(k, args+i, scope)
		}
		c.emit(vm.CALL, dst, args, 0, int64(c.index[uint64(n.Val)]))
	case Values:
		for i, k := range n.Kids {
			c.expr(k, dst+i, scope)
		}
	case VSet:
		r := c.operands(n.Kids, scope)
		c.emit(vm.VSET, int(n.Val), r[0], r[1], 0)
	case Push:
		r := c.operands(n.Kids, scope)
		c.emit(vm.VPUSH, int(n.Val), r[0], 0, 0)
	case Shl, Shr:
		r := c.operands(n.Kids, scope)
		zero, neg := c.temp(1), c.temp(1)
		c.emit(vm.SET, zero, 0, 0, 0)
		c.emit(vm.LT, neg, r[1], zero, 0)
		jz := c.emit(vm.JZ, neg, 0, 0, 0)
		c.emit(vm.SET, dst, 0, 0, 0) // a negative count: 0
		jmp := c.emit(vm.JMP, 0, 0, 0, 0)
		c.patch(jz)
		op := vm.SHL
		if n.Op == Shr {
			op = vm.SHR
		}
		c.emit(op, dst, r[0], r[1], 0)
		c.patch(jmp)
	case PowMod:
		r := c.operands(n.Kids, scope)
		c.emit(vm.POWMOD, dst, r[0], r[1], int64(r[2]))
	case NewVec:
		c.emit(vm.VNEW, dst, 0, 0, 0)
	case Task:
		r := c.operands(n.Kids, scope)
		t := c.temp(3) // status, p1, p2
		c.emit(vm.TASK, t, r[0], r[1], 0)
		c.emit(vm.VNEW, dst, 0, 0, 0)
		for i := range 3 {
			c.emit(vm.VPUSH, dst, t+i, 0, 0)
		}
	case Answer:
		v := c.operands(n.Kids, scope)[0]
		t, idx := c.temp(vm.MaxAnswerLen), c.temp(1)
		for i := range vm.MaxAnswerLen {
			c.emit(vm.SET, idx, 0, 0, int64(i))
			c.emit(vm.VGET, t+i, v, idx, 0)
		}
		c.emit(vm.ANSWER, t, 0, 0, 0)
		c.emit(vm.MOV, dst, t, 0, 0)
	case MemSet:
		r := c.operands(n.Kids, scope)
		c.emit(vm.MSTORE, r[1], r[0], 0, 0)
	case Submit:
		r := c.operands(n.Kids, scope)
		c.emit(vm.SUBMIT, r[0], 0, 0, 0)
	case Energy:
		c.emit(vm.ENERGY, dst, 0, 0, 0)
	case MemGet:
		r := c.operands(n.Kids, scope)
		c.emit(vm.SET, dst, 0, 0, 0) // MLOAD without memory leaves its register as it was
		c.emit(vm.MLOAD, dst, r[0], 0, 0)
	default:
		op, ok := simple[n.Op]
		if !ok {
			panic(fmt.Sprintf("dsl: no code for %s", opString(n.Op))) // Check accepts only known operations
		}
		r := c.operands(n.Kids, scope)
		args := [2]int{}
		copy(args[:], r)
		c.emit(op, dst, args[0], args[1], 0)
	}
}
