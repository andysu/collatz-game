package dsl

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
)

// Genetic operators of genome v2 (docs/ARCH.md 11.7, items 1, 3–6). Every
// operator keeps the tree typed; a result that breaks a limit (nodes,
// depth, modules, slots) fails the attempt, and the birth is tried again
// with a separate random stream.

// ClassWeights are the weights of the mutation classes (ARCH 11.3).
type ClassWeights struct {
	Instruction  float64 `json:"instruction"`  // class 1: operation, constant, variable
	Structure    float64 `json:"structure"`    // class 2: subtree, wrap, hoist, swap
	Module       float64 `json:"module"`       // class 3: extract, duplicate, inline, delete
	Architecture float64 `json:"architecture"` // class 4: redirect a call, change the entry
}

// MutationConfig holds the parameters of the format 2 operators.
type MutationConfig struct {
	Rate         float64      `json:"mutation_rate"` // mean of the Poisson number of mutations per child
	MaxMutations int          `json:"max_mutations"` // cap on mutations per child
	Weights      ClassWeights `json:"class_weights"`
	GrowDepth    int          `json:"grow_depth"` // depth of a new subtree
	Retries      int          `json:"retries"`    // attempts after the first one (ARCH 17.1, item 7)
}

// DefaultMutation is the agreed configuration (ARCH 11.7).
var DefaultMutation = MutationConfig{
	Rate: 1, MaxMutations: 16, GrowDepth: 4, Retries: 3,
	Weights: ClassWeights{Instruction: 0.5, Structure: 0.35, Module: 0.1, Architecture: 0.05},
}

// Validate checks the configuration.
func (c MutationConfig) Validate() error {
	w := c.Weights
	switch {
	case !(c.Rate >= 0 && c.Rate <= 16):
		return fmt.Errorf("dsl: mutation_rate %v out of [0, 16]", c.Rate)
	case c.MaxMutations < 0 || c.MaxMutations > 64:
		return fmt.Errorf("dsl: max_mutations %d out of [0, 64]", c.MaxMutations)
	case c.GrowDepth < 1 || c.GrowDepth > MaxDepth:
		return fmt.Errorf("dsl: grow_depth %d out of [1, %d]", c.GrowDepth, MaxDepth)
	case c.Retries < 0 || c.Retries > 16:
		return fmt.Errorf("dsl: retries %d out of [0, 16]", c.Retries)
	}
	for _, x := range []float64{w.Instruction, w.Structure, w.Module, w.Architecture} {
		if !(x >= 0 && x <= 1e6) {
			return fmt.Errorf("dsl: class weight %v out of [0, 1e6]", x)
		}
	}
	if w.Structure <= 0 {
		return errors.New("dsl: the structure class needs a positive weight: it applies to every genome")
	}
	return nil
}

// Mutation records one applied operator: its class and kind, the module,
// the path of the node in the module body (kid numbers from the root, ""
// for the root or a whole module) and the new module it made, if any.
type Mutation struct {
	Class  int    `json:"class"`
	Kind   string `json:"kind"`
	Module uint64 `json:"module"`
	Path   string `json:"path,omitempty"`
	New    uint64 `json:"new,omitempty"`
}

func (m Mutation) String() string {
	s := fmt.Sprintf("%s m%d", m.Kind, m.Module)
	if m.Path != "" {
		s += " " + m.Path
	}
	if m.New != 0 {
		s += fmt.Sprintf(" m%d", m.New)
	}
	return s
}

// Birth is the result of Mutate.
type Birth struct {
	Genome    Genome
	Mutations []Mutation
	Attempts  int    // 1 + the retries used
	NextID    uint64 // the world's module counter after the birth
	Err       error  // the last failure; nil on success
}

// ErrFailedBirth is the error of a birth whose every attempt broke a limit.
var ErrFailedBirth = errors.New("dsl: failed birth")

// Mutate returns a child of parent (which must satisfy Check). An attempt
// draws a Poisson number of mutations (mean cfg.Rate, at most
// cfg.MaxMutations) from stream(attempt) and applies them; it fails if a
// result breaks a limit. After 1 + cfg.Retries failed attempts Mutate
// returns ErrFailedBirth with the last reason and takes no ids. An invalid
// cfg is an error. New modules take ids from
// nextID on (at least one above every id of parent); a module whose code changed gets version +1 and the provenance
// {hash of its parent module, its mutations}, a new one version 1.
func Mutate(parent Genome, cfg MutationConfig, nextID uint64, stream func(attempt int) *rand.Rand) (Birth, error) {
	if err := cfg.Validate(); err != nil {
		return Birth{NextID: nextID, Err: err}, err
	}
	for _, mod := range parent.Modules {
		nextID = max(nextID, mod.ID+1) // the counter is ahead of every id
	}
	var err error
	for a := range cfg.Retries + 1 {
		m := &mutator{g: parent.Clone(), cfg: cfg, rng: stream(a), next: nextID, origin: map[uint64]uint64{}, also: map[int][]uint64{}}
		if err = m.run(); err == nil {
			m.provenance(parent)
			return Birth{Genome: m.g, Mutations: m.log, Attempts: a + 1, NextID: m.next}, nil
		}
	}
	err = fmt.Errorf("%w: %w", ErrFailedBirth, err)
	return Birth{Attempts: cfg.Retries + 1, NextID: nextID, Err: err}, err
}

// Random returns a valid random genome of 1…modules modules (ids 1…, the
// entry first) with bodies of depth at most depth (2…MaxDepth).
func Random(rng *rand.Rand, modules, depth int) Genome {
	modules, depth = min(max(modules, 1), MaxModules), min(max(depth, 2), MaxDepth)
	for range 100 {
		g := randomGenome(rng, 1+rng.IntN(modules), depth)
		if Check(g) == nil {
			return g
		}
	}
	return Genome{VMVersion: VMVersion, Entry: 1, Modules: []Module{{ID: 1, Version: 1, Sig: EntrySignature, Body: &Node{Op: Skip}}}}
}

// count draws a Poisson number with mean cfg.Rate, capped at cfg.MaxMutations.
func count(cfg MutationConfig, rng *rand.Rand) int {
	limit := math.Exp(-cfg.Rate)
	n, p := 0, 1.0
	for n < cfg.MaxMutations {
		if p *= rng.Float64(); p <= limit {
			break
		}
		n++
	}
	return n
}

type mutator struct {
	g      Genome
	cfg    MutationConfig
	rng    *rand.Rand
	next   uint64
	log    []Mutation
	origin map[uint64]uint64 // new module → the module it came from
	also   map[int][]uint64  // log entry → other modules it changed
	cur    []site            // the nodes of the genome in prefix order (allSites)
}

func (m *mutator) run() error {
	for range count(m.cfg, m.rng) {
		m.change()
		if err := Check(m.g); err != nil {
			return err
		}
	}
	return nil
}

// change applies one mutation that changes the genome: a draw that leaves
// it as it was (a swap of equal kids, a leaf replaced by the same leaf) is
// not counted and is drawn again, up to 8 times.
func (m *mutator) change() {
	for range 8 {
		before, n := m.g.Hash(), len(m.log)
		m.once()
		if m.g.Hash() != before {
			return
		}
		m.log = m.log[:n]
		delete(m.also, n)
	}
}

// A site is a node of the genome with its place, scope and type.
type site struct {
	idx   int // index in mutator.cur
	mod   int // index in g.Modules
	path  []int
	n     *Node
	scope []Kind
	t     Type
}

func (s site) pathString() string {
	parts := make([]string, len(s.path))
	for i, k := range s.path {
		parts[i] = strconv.Itoa(k)
	}
	return strings.Join(parts, ".")
}

// sites lists the nodes of module i in prefix order. The genome must
// satisfy Check: the types come from one walk, without checking.
func (m *mutator) sites(i int) []site {
	var out []site
	var walk func(n *Node, scope []Kind, path []int) Type
	walk = func(n *Node, scope []Kind, path []int) Type {
		at := len(out)
		out = append(out, site{mod: i, path: path, n: n, scope: scope})
		kids := make([]Type, len(n.Kids))
		for j, k := range n.Kids {
			sc := scope
			if n.Op == Let && j == 1 {
				sc = append(append([]Kind(nil), scope...), kids[0].Kinds()...)
			}
			kids[j] = walk(k, sc, append(append([]int(nil), path...), j))
		}
		t := m.typeOfChecked(n, scope, kids)
		out[at].t = t
		return t
	}
	walk(m.g.Modules[i].Body, m.g.Modules[i].Sig.Params, nil)
	return out
}

// typeOfChecked is the type of a node of a checked genome from the types
// of its kids.
func (m *mutator) typeOfChecked(n *Node, scope []Kind, kids []Type) Type {
	switch n.Op {
	case IntConst:
		return T(Int)
	case BoolConst:
		return T(Bool)
	case Var:
		return T(scope[n.Val])
	case Seq, Let:
		return kids[1]
	case If:
		return kids[1]
	case Call:
		mod, _ := m.g.Module(uint64(n.Val))
		return mod.Sig.Results
	case Values:
		ks := make([]Kind, len(kids))
		for i, t := range kids {
			ks[i] = t.At(0)
		}
		return T(ks...)
	}
	if p, ok := prims[n.Op]; ok {
		return p.res
	}
	return Unit // skip, set, repeat, while, vset, push
}

// allSites lists the nodes of every module and keeps them in m.cur.
func (m *mutator) allSites() []site {
	var out []site
	for i := range m.g.Modules {
		out = append(out, m.sites(i)...)
	}
	for i := range out {
		out[i].idx = i
	}
	m.cur = out
	return out
}

// kids returns the sites of the kids of s (from m.cur).
func (m *mutator) kids(s site) []site {
	out := make([]site, len(s.n.Kids))
	j := s.idx + 1
	for i, k := range s.n.Kids {
		out[i] = m.cur[j]
		j += k.Size()
	}
	return out
}

// put replaces the node at s by n.
func (m *mutator) put(s site, n *Node) {
	if len(s.path) == 0 {
		m.g.Modules[s.mod].Body = n
		return
	}
	p := m.g.Modules[s.mod].Body
	for _, k := range s.path[:len(s.path)-1] {
		p = p.Kids[k]
	}
	p.Kids[s.path[len(s.path)-1]] = n
}

func (m *mutator) record(class int, kind string, s site, newID uint64) {
	m.log = append(m.log, Mutation{Class: class, Kind: kind, Module: m.g.Modules[s.mod].ID, Path: s.pathString(), New: newID})
}

func (m *mutator) grow(t Type, scope []Kind) *Node { return m.growIn(&m.g, t, scope) }

// growIn grows a subtree whose calls go to the modules of g.
func (m *mutator) growIn(g *Genome, t Type, scope []Kind) *Node {
	d := 1 + m.rng.IntN(m.cfg.GrowDepth)
	if t.Len() >= 2 {
		d = max(d, 2)
	}
	return grower{g: g, rng: m.rng}.grow(t, scope, d)
}

// usesSlot reports whether Val of a node of op is a slot.
func usesSlot(o Op) bool { return o == Var || o == Set || o == VSet || o == Push }

// renumber applies f to every slot of the tree.
func renumber(n *Node, f func(int64) int64) {
	if usesSlot(n.Op) {
		n.Val = f(n.Val)
	}
	for _, k := range n.Kids {
		renumber(k, f)
	}
}

// shift adds k to the slots from on: those bound inside a subtree that
// moves to a scope of another size.
func shift(n *Node, from, k int64) {
	renumber(n, func(s int64) int64 {
		if s >= from {
			return s + k
		}
		return s
	})
}

// slotsIn returns the slots below below that the tree uses (its free
// slots), sorted, and whether it changes any of them.
func slotsIn(n *Node, below int64) ([]int64, bool) {
	var free []int64
	writes := false
	var walk func(n *Node)
	walk = func(n *Node) {
		if usesSlot(n.Op) && n.Val < below {
			if !slices.Contains(free, n.Val) {
				free = append(free, n.Val)
			}
			writes = writes || n.Op != Var
		}
		for _, k := range n.Kids {
			walk(k)
		}
	}
	walk(n)
	slices.Sort(free)
	return free, writes
}

// The operators. Each kind has a test of a site (nil for the module
// operators) and an action; kinds whose sites are all unfit are not drawn.
type kind struct {
	class int
	name  string
	fits  func(m *mutator, s site) bool // nil: a module operator
	apply func(m *mutator, s site)
	mods  func(m *mutator) []int    // module operators: the modules it may act on
	act   func(m *mutator, mod int) // module operators: the action
}

var operators = []kind{
	{class: 1, name: "op", fits: fitsOp, apply: applyOp},
	{class: 1, name: "const", fits: func(_ *mutator, s site) bool { return s.n.Op == IntConst || s.n.Op == BoolConst }, apply: applyConst},
	{class: 1, name: "var", fits: func(_ *mutator, s site) bool { return len(otherSlots(s)) > 0 }, apply: applyVar},
	{class: 2, name: "replace", fits: func(*mutator, site) bool { return true }, apply: applyReplace},
	{class: 2, name: "wrap", fits: func(*mutator, site) bool { return true }, apply: applyWrap},
	{class: 2, name: "hoist", fits: func(m *mutator, s site) bool { return len(m.hoists(s, 1)) > 0 }, apply: applyHoist},
	{class: 2, name: "swap", fits: func(m *mutator, s site) bool { return len(swaps(m, s)) > 0 }, apply: applySwap},
	{class: 3, name: "extract", fits: fitsExtract, apply: applyExtract},
	{class: 3, name: "duplicate", mods: modsDuplicate, act: actDuplicate},
	{class: 3, name: "inline", fits: func(_ *mutator, s site) bool { return s.n.Op == Call }, apply: applyInline},
	{class: 3, name: "delete", mods: modsDelete, act: actDelete},
	{class: 4, name: "redirect", fits: func(m *mutator, s site) bool { return len(m.redirects(s)) > 0 }, apply: applyRedirect},
	{class: 4, name: "entry", mods: modsEntry, act: actEntry},
}

// once applies one mutation: a class by its weight among the classes with
// a fitting kind, a kind uniformly within the class, then a place. Classes
// 1–2 draw the node uniformly among the fitting nodes of the genome;
// classes 3–4 draw the module first, then the node in it (ARCH 11.7, item 3).
func (m *mutator) once() {
	all := m.allSites()
	modsOf := make([][]int, len(operators))
	readyOf := make([]bool, len(operators))
	for i, k := range operators {
		if k.fits == nil {
			modsOf[i] = k.mods(m)
			readyOf[i] = len(modsOf[i]) > 0
			continue
		}
		readyOf[i] = slices.ContainsFunc(all, func(s site) bool { return k.fits(m, s) })
	}
	ready := func(i int) bool { return readyOf[i] }
	w := m.cfg.Weights
	weights := [5]float64{0, w.Instruction, w.Structure, w.Module, w.Architecture}
	total := 0.0
	var classes []int
	for c := 1; c <= 4; c++ {
		if weights[c] <= 0 {
			continue
		}
		if slices.ContainsFunc(indices(operators), func(i int) bool { return operators[i].class == c && ready(i) }) {
			classes = append(classes, c)
			total += weights[c]
		}
	}
	x, class := m.rng.Float64()*total, classes[len(classes)-1]
	for _, c := range classes {
		if x -= weights[c]; x < 0 {
			class = c
			break
		}
	}
	var ks []int
	for i, k := range operators {
		if k.class == class && ready(i) {
			ks = append(ks, i)
		}
	}
	i := ks[m.rng.IntN(len(ks))]
	k := operators[i]
	var fit []site
	if k.fits != nil {
		for _, s := range all {
			if k.fits(m, s) {
				fit = append(fit, s)
			}
		}
	}
	switch {
	case k.fits == nil:
		mods := modsOf[i]
		k.act(m, mods[m.rng.IntN(len(mods))])
	case class <= 2:
		k.apply(m, fit[m.rng.IntN(len(fit))])
	default:
		var mods []int
		for _, s := range fit {
			if !slices.Contains(mods, s.mod) {
				mods = append(mods, s.mod)
			}
		}
		mod := mods[m.rng.IntN(len(mods))]
		var in []site
		for _, s := range fit {
			if s.mod == mod {
				in = append(in, s)
			}
		}
		k.apply(m, in[m.rng.IntN(len(in))])
	}
}

func indices[T any](xs []T) []int {
	out := make([]int, len(xs))
	for i := range out {
		out[i] = i
	}
	return out
}

// Class 1: instruction.

// sameSig returns the other primitives with the signature of op.
func sameSig(op Op) []Op { return peers[op] }

// peers holds sameSig for every primitive, in the order of the codes.
var peers = func() map[Op][]Op {
	out := map[Op][]Op{}
	for op := firstPrim; op < numOps; op++ {
		p := prims[op]
		for o := firstPrim; o < numOps; o++ {
			if q := prims[o]; o != op && q.res == p.res && slices.Equal(q.args, p.args) {
				out[op] = append(out[op], o)
			}
		}
	}
	return out
}()

func fitsOp(_ *mutator, s site) bool { return len(sameSig(s.n.Op)) > 0 }

func applyOp(m *mutator, s site) {
	ops := sameSig(s.n.Op)
	s.n.Op = ops[m.rng.IntN(len(ops))]
	m.record(1, "op", s, 0)
}

func applyConst(m *mutator, s site) {
	switch {
	case s.n.Op == BoolConst:
		s.n.Val = 1 - s.n.Val
	case m.rng.IntN(2) == 0: // a step of ±1…8 that does not overflow
		step := 1 + m.rng.Int64N(8)
		if m.rng.IntN(2) == 0 {
			step = -step
		}
		if (step > 0 && s.n.Val > math.MaxInt64-step) || (step < 0 && s.n.Val < math.MinInt64-step) {
			step = -step
		}
		s.n.Val += step
	default:
		s.n.Val = grower{rng: m.rng}.constant()
	}
	m.record(1, "const", s, 0)
}

// otherSlots returns the other slots of the kind of the slot of a Var,
// Set, VSet or Push node.
func otherSlots(s site) []int64 {
	if !usesSlot(s.n.Op) {
		return nil
	}
	k := s.scope[s.n.Val]
	var out []int64
	for i, x := range s.scope {
		if x == k && int64(i) != s.n.Val {
			out = append(out, int64(i))
		}
	}
	return out
}

func applyVar(m *mutator, s site) {
	o := otherSlots(s)
	s.n.Val = o[m.rng.IntN(len(o))]
	m.record(1, "var", s, 0)
}

// Class 2: structure.

func applyReplace(m *mutator, s site) {
	m.put(s, m.grow(s.t, s.scope))
	m.record(2, "replace", s, 0)
}

// applyWrap puts the node into an if (with a new condition and a new
// else branch), a let (with a new value in a new slot) or, for Unit, a
// repeat.
func applyWrap(m *mutator, s site) {
	variants := []string{"wrap_if", "wrap_let"}
	if s.t == Unit {
		variants = append(variants, "wrap_repeat")
	}
	v := variants[m.rng.IntN(len(variants))]
	var n *Node
	switch v {
	case "wrap_if":
		n = &Node{Op: If, Kids: []*Node{m.grow(T(Bool), s.scope), s.n, m.grow(s.t, s.scope)}}
	case "wrap_let":
		k := []Kind{Int, Bool, Vec}[m.rng.IntN(3)]
		val := m.grow(T(k), s.scope)
		shift(s.n, int64(len(s.scope)), 1) // its own lets now bind one slot later
		n = &Node{Op: Let, Kids: []*Node{val, s.n}}
	default:
		n = &Node{Op: Repeat, Kids: []*Node{m.grow(T(Int), s.scope), s.n}}
	}
	m.put(s, n)
	m.record(2, v, s, 0)
}

// hoists returns the proper descendants of s of its type that use no slot
// bound between them and s: those may take its place. In prefix order the
// descendants follow s in m.cur.
func (m *mutator) hoists(s site, limit int) []site {
	var out []site
	for _, d := range m.cur[s.idx+1 : s.idx+s.n.Size()] {
		if len(out) == limit {
			break
		}
		if d.t != s.t {
			continue
		}
		free, _ := slotsIn(d.n, int64(len(d.scope)))
		if len(free) == 0 || free[len(free)-1] < int64(len(s.scope)) {
			out = append(out, d)
		}
	}
	return out
}

func applyHoist(m *mutator, s site) {
	hs := m.hoists(s, -1)
	d := hs[m.rng.IntN(len(hs))]
	shift(d.n, int64(len(d.scope)), int64(len(s.scope)-len(d.scope)))
	m.put(s, d.n)
	m.record(2, "hoist", s, 0)
}

// swaps returns the pairs of kids of s of the same type; the value and the
// body of a let are in different scopes and never swap.
func swaps(m *mutator, s site) [][2]int {
	if s.n.Op == Let || len(s.n.Kids) < 2 {
		return nil
	}
	ks := m.kids(s)
	var out [][2]int
	for i := range ks {
		for j := i + 1; j < len(ks); j++ {
			if ks[i].t == ks[j].t {
				out = append(out, [2]int{i, j})
			}
		}
	}
	return out
}

func applySwap(m *mutator, s site) {
	ps := swaps(m, s)
	p := ps[m.rng.IntN(len(ps))]
	s.n.Kids[p[0]], s.n.Kids[p[1]] = s.n.Kids[p[1]], s.n.Kids[p[0]]
	m.record(2, "swap", s, 0)
}

// Class 3: modules.

// fitsExtract: a node with kids whose free slots fit the parameters and
// are only read (the new module gets copies).
func fitsExtract(m *mutator, s site) bool {
	if len(m.g.Modules) >= MaxModules || len(s.n.Kids) == 0 {
		return false
	}
	free, writes := slotsIn(s.n, int64(len(s.scope)))
	return len(free) <= MaxParams && !writes
}

// applyExtract moves the subtree into a new module with its free slots as
// parameters and leaves a call in its place.
func applyExtract(m *mutator, s site) {
	free, _ := slotsIn(s.n, int64(len(s.scope)))
	id := m.next
	m.next++
	sig := Signature{Results: s.t}
	call := &Node{Op: Call, Val: int64(id)}
	for _, f := range free {
		sig.Params = append(sig.Params, s.scope[f])
		call.Kids = append(call.Kids, &Node{Op: Var, Val: f})
	}
	body := s.n
	base := int64(len(s.scope))
	renumber(body, func(x int64) int64 {
		if x < base {
			return int64(slices.Index(free, x))
		}
		return x - base + int64(len(free))
	})
	src := m.g.Modules[s.mod].ID
	m.g.Modules = append(m.g.Modules, Module{ID: id, Version: 1, Sig: sig, Body: body})
	m.origin[id] = src
	m.put(s, call)
	m.record(3, "extract", s, id)
}

func modsDuplicate(m *mutator) []int {
	if len(m.g.Modules) >= MaxModules {
		return nil
	}
	return indices(m.g.Modules)
}

func actDuplicate(m *mutator, i int) {
	src := m.g.Modules[i]
	id := m.next
	m.next++
	m.g.Modules = append(m.g.Modules, Module{ID: id, Version: 1, Sig: Signature{Params: slices.Clone(src.Sig.Params), Results: src.Sig.Results}, Body: src.Body.Clone()})
	m.origin[id] = src.ID
	m.log = append(m.log, Mutation{Class: 3, Kind: "duplicate", Module: src.ID, New: id})
}

// applyInline replaces a call by the body of the module: the arguments are
// bound by lets to the slots after the scope, and the body's slots move
// there.
func applyInline(m *mutator, s site) {
	callee, _ := m.g.Module(uint64(s.n.Val))
	base := int64(len(s.scope))
	n := callee.Body.Clone()
	shift(n, 0, base)
	for i := len(s.n.Kids) - 1; i >= 0; i-- {
		arg := s.n.Kids[i]
		shift(arg, base, int64(i)) // its own lets bind after the earlier arguments
		n = &Node{Op: Let, Kids: []*Node{arg, n}}
	}
	m.put(s, n)
	m.record(3, "inline", s, 0)
}

// reachable returns the ids of the modules reachable from the entry.
func (g *Genome) reachable() map[uint64]bool {
	seen := map[uint64]bool{g.Entry: true}
	queue := []uint64{g.Entry}
	var calls func(n *Node)
	calls = func(n *Node) {
		if n.Op == Call && !seen[uint64(n.Val)] {
			seen[uint64(n.Val)] = true
			queue = append(queue, uint64(n.Val))
		}
		for _, k := range n.Kids {
			calls(k)
		}
	}
	for len(queue) > 0 {
		mod, _ := g.Module(queue[0])
		queue = queue[1:]
		calls(mod.Body)
	}
	return seen
}

func modsDelete(m *mutator) []int {
	r := m.g.reachable()
	var out []int
	for i, mod := range m.g.Modules {
		if !r[mod.ID] {
			out = append(out, i)
		}
	}
	return out
}

// actDelete removes an unreachable module. Calls to it from other
// unreachable modules first become new subtrees of their type that do not
// call it.
func actDelete(m *mutator, i int) {
	id := m.g.Modules[i].ID
	rest := Genome{Modules: slices.Delete(slices.Clone(m.g.Modules), i, i+1)}
	var changed []uint64
	for j := range m.g.Modules {
		if j == i {
			continue
		}
		for {
			var at *site
			for _, s := range m.sites(j) {
				if s.n.Op == Call && uint64(s.n.Val) == id {
					at = &s
					break
				}
			}
			if at == nil {
				break
			}
			m.put(*at, m.growIn(&rest, at.t, at.scope))
			if mod := m.g.Modules[j].ID; !slices.Contains(changed, mod) {
				changed = append(changed, mod)
			}
		}
	}
	m.g.Modules = slices.Delete(m.g.Modules, i, i+1)
	if len(changed) > 0 {
		m.also[len(m.log)] = changed
	}
	m.log = append(m.log, Mutation{Class: 3, Kind: "delete", Module: id})
}

// Class 4: architecture.

// redirects returns the other modules with the signature of the callee.
func (m *mutator) redirects(s site) []uint64 {
	if s.n.Op != Call {
		return nil
	}
	callee, _ := m.g.Module(uint64(s.n.Val))
	var out []uint64
	for _, mod := range m.g.Modules {
		if mod.ID != callee.ID && mod.Sig.Equal(callee.Sig) {
			out = append(out, mod.ID)
		}
	}
	return out
}

func applyRedirect(m *mutator, s site) {
	r := m.redirects(s)
	s.n.Val = int64(r[m.rng.IntN(len(r))])
	m.record(4, "redirect", s, 0)
}

func modsEntry(m *mutator) []int {
	var out []int
	for i, mod := range m.g.Modules {
		if mod.ID != m.g.Entry && mod.Sig.Equal(EntrySignature) {
			out = append(out, i)
		}
	}
	return out
}

func actEntry(m *mutator, i int) {
	m.g.Entry = m.g.Modules[i].ID
	m.log = append(m.log, Mutation{Class: 4, Kind: "entry", Module: m.g.Entry})
}

// provenance sets the versions and provenance of the child's modules: a
// module with the code it had in the parent keeps its record; a changed one
// gets version +1, the hash of the parent module and its mutations; a new
// one version 1 and the hash of the module it came from.
func (m *mutator) provenance(parent Genome) {
	for i := range m.g.Modules {
		mod := &m.g.Modules[i]
		var muts []string
		for j, x := range m.log {
			if x.Module == mod.ID || x.New == mod.ID || slices.Contains(m.also[j], mod.ID) {
				muts = append(muts, x.String())
			}
		}
		if pm, ok := parent.Module(mod.ID); ok {
			if h := pm.Hash(); h != mod.Hash() {
				mod.Version, mod.Provenance = pm.Version+1, Provenance{Parent: h, Mutations: muts}
			}
			continue
		}
		src := m.origin[mod.ID]
		for {
			o, ok := m.origin[src]
			if !ok {
				break
			}
			src = o
		}
		mod.Version, mod.Provenance = 1, Provenance{Mutations: muts}
		if pm, ok := parent.Module(src); ok {
			mod.Provenance.Parent = pm.Hash()
		}
	}
}

// Renumber returns g with module ids first, first+1, … in module order (the
// calls and the entry follow) and the next free id. A world gives its
// founders ids from its counter this way.
func (g Genome) Renumber(first uint64) (Genome, uint64) {
	c := g.Clone()
	ids := map[uint64]uint64{}
	for i := range c.Modules {
		ids[c.Modules[i].ID] = first + uint64(i)
	}
	var walk func(n *Node)
	walk = func(n *Node) {
		if n.Op == Call {
			n.Val = int64(ids[uint64(n.Val)])
		}
		for _, k := range n.Kids {
			walk(k)
		}
	}
	for i := range c.Modules {
		c.Modules[i].ID = ids[c.Modules[i].ID]
		walk(c.Modules[i].Body)
	}
	c.Entry = ids[c.Entry]
	return c, first + uint64(len(c.Modules))
}
