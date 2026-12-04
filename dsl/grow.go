package dsl

import "math/rand/v2"

// grower builds random typed trees by the grow method (docs/ARCH.md 11.7,
// item 3): every node is drawn among the productions of the wanted type, a
// leaf once the depth budget is spent.
type grower struct {
	g   *Genome // modules that calls may reach
	rng *rand.Rand
}

// leafOnly returns a leaf of a base type or Unit.
func (gr grower) leaf(t Type, scope []Kind) *Node {
	var vars []int64
	if t.Len() == 1 {
		for i, k := range scope {
			if k == t.At(0) {
				vars = append(vars, int64(i))
			}
		}
	}
	if len(vars) > 0 && gr.rng.IntN(2) == 0 {
		return &Node{Op: Var, Val: vars[gr.rng.IntN(len(vars))]}
	}
	switch {
	case t == Unit:
		return &Node{Op: Skip}
	case t.Is(Int):
		if gr.rng.IntN(8) == 0 {
			return &Node{Op: Energy}
		}
		return &Node{Op: IntConst, Val: gr.constant()}
	case t.Is(Bool):
		return &Node{Op: BoolConst, Val: gr.rng.Int64N(2)}
	case t.Is(Vec):
		return &Node{Op: NewVec}
	}
	return nil // a tuple has no leaf
}

// constant draws a small number most of the time, sometimes a large one.
func (gr grower) constant() int64 {
	switch gr.rng.IntN(8) {
	case 0:
		return gr.rng.Int64() >> gr.rng.IntN(63)
	case 1:
		return -gr.rng.Int64N(16)
	default:
		return gr.rng.Int64N(64)
	}
}

// grow returns a random tree of type t in scope with depth at most depth
// (≥ 1; ≥ 2 for a tuple).
func (gr grower) grow(t Type, scope []Kind, depth int) *Node {
	if depth <= 1 || (t.Len() <= 1 && gr.rng.IntN(4) == 0) {
		if n := gr.leaf(t, scope); n != nil {
			return n
		}
	}
	if depth <= 1 {
		return nil
	}
	for range 16 {
		if n := gr.production(t, scope, depth); n != nil {
			return n
		}
	}
	if t.Len() >= 2 { // a tuple has no leaf: the values of leaves
		kids := make([]*Node, t.Len())
		for i := range kids {
			kids[i] = gr.leaf(T(t.At(i)), scope)
		}
		return &Node{Op: Values, Kids: kids}
	}
	return gr.leaf(t, scope)
}

// production draws one non-leaf production of type t, nil if it does not fit.
func (gr grower) production(t Type, scope []Kind, depth int) *Node {
	sub := func(t Type) *Node { return gr.grow(t, scope, depth-1) }
	node := func(op Op, val int64, kids ...*Node) *Node {
		for _, k := range kids {
			if k == nil {
				return nil
			}
		}
		return &Node{Op: op, Val: val, Kids: kids}
	}
	switch gr.rng.IntN(6) {
	case 0: // if
		return node(If, 0, sub(T(Bool)), sub(t), sub(t))
	case 1: // seq
		return node(Seq, 0, sub(Unit), sub(t))
	case 2: // let
		if len(scope) >= MaxSlots {
			return nil
		}
		ks := []Kind{[]Kind{Int, Int, Bool, Vec}[gr.rng.IntN(4)]}
		if free := MaxSlots - len(scope); free >= 2 && gr.rng.IntN(4) == 0 { // a tuple
			for range 1 + gr.rng.IntN(min(free, MaxResults)-1) {
				ks = append(ks, []Kind{Int, Bool, Vec}[gr.rng.IntN(3)])
			}
		}
		val := sub(T(ks...))
		body := gr.grow(t, append(append([]Kind(nil), scope...), ks...), depth-1)
		return node(Let, 0, val, body)
	case 3: // call
		var ms []Module
		for _, m := range gr.g.Modules {
			if m.Sig.Results == t {
				ms = append(ms, m)
			}
		}
		if len(ms) == 0 {
			return nil
		}
		m := ms[gr.rng.IntN(len(ms))]
		kids := make([]*Node, len(m.Sig.Params))
		for i, k := range m.Sig.Params {
			kids[i] = sub(T(k))
		}
		return node(Call, int64(m.ID), kids...)
	}
	// Productions of the type itself.
	switch {
	case t.Len() >= 2:
		kids := make([]*Node, t.Len())
		for i := range kids {
			kids[i] = sub(T(t.At(i)))
		}
		return node(Values, 0, kids...)
	case t == Unit:
		var vecs, all []int64
		for i, k := range scope {
			all = append(all, int64(i))
			if k == Vec {
				vecs = append(vecs, int64(i))
			}
		}
		switch gr.rng.IntN(7) {
		case 0:
			if len(all) == 0 {
				return nil
			}
			s := all[gr.rng.IntN(len(all))]
			return node(Set, s, sub(T(scope[s])))
		case 1:
			return node(Repeat, 0, sub(T(Int)), sub(Unit))
		case 2:
			return node(While, 0, sub(T(Bool)), sub(Unit))
		case 3:
			if len(vecs) == 0 {
				return nil
			}
			s := vecs[gr.rng.IntN(len(vecs))]
			if gr.rng.IntN(2) == 0 {
				return node(Push, s, sub(T(Int)))
			}
			return node(VSet, s, sub(T(Int)), sub(T(Int)))
		case 4:
			return node(MemSet, 0, sub(T(Int)), sub(T(Int)))
		default:
			return node(Submit, 0, sub(T(Int)))
		}
	}
	ops := primsOf(t)
	if len(ops) == 0 {
		return nil
	}
	op := ops[gr.rng.IntN(len(ops))]
	kids := make([]*Node, len(prims[op].args))
	for i, k := range prims[op].args {
		kids[i] = sub(T(k))
	}
	return node(op, 0, kids...)
}

// primsOf returns the primitives with arguments that give type t, in the
// order of their codes (a map has no stable order).
func primsOf(t Type) []Op {
	var ops []Op
	for op := firstPrim; op < numOps; op++ {
		if p := prims[op]; p.res == t && len(p.args) > 0 {
			ops = append(ops, op)
		}
	}
	return ops
}

// randomGenome returns a genome of n modules (ids 1…n, the entry first)
// with random signatures and bodies of depth at most depth (≥ 2).
func randomGenome(rng *rand.Rand, n, depth int) Genome {
	g := Genome{VMVersion: VMVersion, Entry: 1}
	kinds := []Kind{Int, Bool, Vec}
	for i := range n {
		sig := Signature{Params: append([]Kind(nil), EntrySignature.Params...)}
		if i > 0 {
			sig.Params = nil
			for range rng.IntN(MaxParams + 1) {
				sig.Params = append(sig.Params, kinds[rng.IntN(3)])
			}
			var rs []Kind
			for range rng.IntN(MaxResults + 1) {
				rs = append(rs, kinds[rng.IntN(3)])
			}
			sig.Results = T(rs...)
		}
		g.Modules = append(g.Modules, Module{ID: uint64(i + 1), Version: 1, Sig: sig})
	}
	gr := grower{g: &g, rng: rng}
	for i := range g.Modules {
		m := &g.Modules[i]
		m.Body = gr.grow(m.Sig.Results, m.Sig.Params, depth)
	}
	return g
}
