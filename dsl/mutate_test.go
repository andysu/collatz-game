package dsl

import (
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/andysu/collatz-game/vm"
)

func streams(seed uint64) func(int) *rand.Rand {
	return func(a int) *rand.Rand { return rand.New(rand.NewPCG(seed, uint64(a))) }
}

// limitError reports whether err is a limit of the genome, not a type error.
func limitError(err error) bool {
	return strings.Contains(err.Error(), "more than") || strings.Contains(err.Error(), "modules, want")
}

func maxID(g Genome) uint64 {
	var x uint64
	for _, m := range g.Modules {
		x = max(x, m.ID)
	}
	return x
}

// applyKind applies the operator of the given name at a random fitting
// place of a copy of g; ok is false if it does not fit anywhere.
func applyKind(g Genome, name string, rng *rand.Rand) (Genome, bool) {
	m := &mutator{g: g.Clone(), cfg: DefaultMutation, rng: rng, next: maxID(g) + 1, origin: map[uint64]uint64{}, also: map[int][]uint64{}}
	for _, k := range operators {
		if k.name != name {
			continue
		}
		if k.fits == nil {
			mods := k.mods(m)
			if len(mods) == 0 {
				return g, false
			}
			k.act(m, mods[rng.IntN(len(mods))])
			return m.g, true
		}
		var fit []site
		for _, s := range m.allSites() {
			if k.fits(m, s) {
				fit = append(fit, s)
			}
		}
		if len(fit) == 0 {
			return g, false
		}
		k.apply(m, fit[rng.IntN(len(fit))])
		return m.g, true
	}
	panic(name)
}

// Every operator gives a typed genome; only a limit can fail it.
func TestOperatorsKeepTypes(t *testing.T) {
	r := rand.New(rand.NewPCG(11, 11))
	parents := genomes(11, 200)
	for i, p := range parents { // copies of the entry and of one module, so that calls and the entry may move
		next := maxID(p) + 1
		for _, src := range []int{0, r.IntN(len(p.Modules))} {
			if m := p.Modules[src]; len(p.Modules) < MaxModules && p.Size()+m.Body.Size() <= MaxNodes {
				p.Modules = append(p.Modules, Module{ID: next, Version: 1, Sig: m.Sig, Body: m.Body.Clone()})
				next++
			}
		}
		parents[i] = p
	}
	for _, k := range operators {
		applied, limits := 0, 0
		for i := range 600 {
			g, ok := applyKind(parents[i%len(parents)], k.name, r)
			if !ok {
				continue
			}
			applied++
			if err := Check(g); err != nil {
				if !limitError(err) {
					t.Fatalf("%s: %v\n%s", k.name, err, g)
				}
				limits++
			}
		}
		t.Logf("%-9s applied %d, over a limit %d", k.name, applied, limits)
		if applied < 50 {
			t.Errorf("%s applied only %d times", k.name, applied)
		}
	}
}

// Extracting a subtree into a module, inlining a call and duplicating a
// module do not change what a program does.
func TestNeutralOperators(t *testing.T) {
	for _, name := range []string{"extract", "inline", "duplicate"} {
		r := rand.New(rand.NewPCG(12, 12))
		compared := 0
		for i, p := range genomes(12, 1500) {
			c, ok := applyKind(p, name, r)
			if !ok || Check(c) != nil {
				continue
			}
			a, b := runFor(t, p, uint64(i)), runFor(t, c, uint64(i))
			if a.Halt != vm.Halted || b.Halt != vm.Halted {
				// A call more or less may meet a resource limit on one side only.
				for _, h := range []vm.Halt{a.Halt, b.Halt} {
					if h != vm.Halted && h != vm.DepthFault && h != vm.MemoryFault && h != vm.OutOfFuel && h != vm.StepLimit && h != vm.HeapFault {
						t.Fatalf("%s: %v / %v", name, a.Halt, b.Halt)
					}
				}
				continue
			}
			compared++
			if fmt.Sprint(a.Submissions) != fmt.Sprint(b.Submissions) {
				t.Fatalf("%s changed the submissions %v → %v\n%s\n%s", name, a.Submissions, b.Submissions, p, c)
			}
		}
		t.Logf("%s: %d programs compared", name, compared)
		if compared < 300 {
			t.Errorf("%s: only %d programs compared", name, compared)
		}
	}
}

func runFor(t *testing.T, g Genome, seed uint64) vm.Result {
	t.Helper()
	p, err := Compile(g)
	if err != nil {
		t.Fatal(err)
	}
	l := testLimits()
	l.MaxDepth = 64
	st := vm.NewState(l)
	st.Mem[1].SetInt64(5)
	return vm.RunProgram(p, l, vm.DefaultCosts, st, rand.New(rand.NewPCG(seed, 1)), &logEnv{})
}

func TestMutateBirths(t *testing.T) {
	kinds := map[string]int{}
	attempts, failed, copies := 0, 0, 0
	parents := genomes(13, 300)
	for i := range 6000 {
		p := parents[i%len(parents)]
		next := maxID(p) + 1 + uint64(i%3)
		b, err := Mutate(p, DefaultMutation, next, streams(uint64(i)))
		attempts += b.Attempts
		if err != nil {
			if !errors.Is(err, ErrFailedBirth) || b.Attempts != DefaultMutation.Retries+1 || b.NextID != next || !limitError(err) {
				t.Fatalf("birth %d: %v, %d attempts, next %d", i, err, b.Attempts, b.NextID)
			}
			failed++
			continue
		}
		g := b.Genome
		if err := Check(g); err != nil {
			t.Fatalf("birth %d: %v", i, err)
		}
		if len(b.Mutations) == 0 {
			copies++
		}
		// One mutation always changes the code; two may undo each other.
		if same := g.Hash() == p.Hash(); (len(b.Mutations) == 0 && !same) || (len(b.Mutations) == 1 && same) {
			t.Fatalf("birth %d: %d mutations, the same code: %v", i, len(b.Mutations), g.Hash() == p.Hash())
		}
		for _, m := range b.Mutations {
			kinds[m.Kind]++
		}
		checkProvenance(t, p, b, next)
		back, err := Decode(g.Encode())
		if err != nil || back.Hash() != g.Hash() {
			t.Fatalf("birth %d: binary form: %v", i, err)
		}
	}
	t.Logf("kinds %v; %d attempts, %d failed births, %d copies of 6000", kinds, attempts, failed, copies)
	for _, k := range []string{"op", "const", "var", "replace", "wrap_if", "wrap_let", "wrap_repeat", "hoist", "swap",
		"extract", "duplicate", "inline", "delete", "redirect", "entry"} {
		if kinds[k] == 0 {
			t.Errorf("no %s mutation", k)
		}
	}
	// About e^-1 of the children are copies (ARCH 11.7, item 1).
	if f := float64(copies) / 6000; math.Abs(f-math.Exp(-1)) > 0.03 {
		t.Errorf("%.3f copies", f)
	}
}

// checkProvenance: a module with the parent's code keeps its record, a
// changed one has version +1 and the parent module's hash, a new one
// version 1, an id from the counter and the hash of a parent module.
func checkProvenance(t *testing.T, p Genome, b Birth, next uint64) {
	t.Helper()
	hashes := map[string]bool{}
	for _, m := range p.Modules {
		hashes[m.Hash()] = true
	}
	for _, m := range b.Genome.Modules {
		pm, ok := p.Module(m.ID)
		switch {
		case ok && pm.Hash() == m.Hash():
			if m.Version != pm.Version || m.Provenance.Parent != pm.Provenance.Parent ||
				!slices.Equal(m.Provenance.Mutations, pm.Provenance.Mutations) {
				t.Fatalf("module %d: the record of an unchanged module changed", m.ID)
			}
		case ok:
			if m.Version != pm.Version+1 || m.Provenance.Parent != pm.Hash() || len(m.Provenance.Mutations) == 0 {
				t.Fatalf("module %d: %d %+v", m.ID, m.Version, m.Provenance)
			}
		default:
			if m.ID < next || m.ID >= b.NextID || m.Version != 1 || !hashes[m.Provenance.Parent] || len(m.Provenance.Mutations) == 0 {
				t.Fatalf("new module %d (next %d…%d): %d %+v", m.ID, next, b.NextID, m.Version, m.Provenance)
			}
		}
	}
}

func TestMutateIsDeterministic(t *testing.T) {
	for i, p := range genomes(14, 200) {
		a, errA := Mutate(p, DefaultMutation, 100, streams(uint64(i)))
		b, errB := Mutate(p, DefaultMutation, 100, streams(uint64(i)))
		if fmt.Sprint(errA) != fmt.Sprint(errB) || a.Attempts != b.Attempts || a.NextID != b.NextID ||
			fmt.Sprint(a.Mutations) != fmt.Sprint(b.Mutations) || !slices.Equal(a.Genome.Encode(), b.Genome.Encode()) {
			t.Fatalf("parent %d: two births differ", i)
		}
	}
}

// The classes are drawn by their weights when every class fits.
func TestClassFrequencies(t *testing.T) {
	p := mustParse(t, `(genome (vm 1) (entry m1)
  (def m1 (s0:Int) -> Unit (seq (submit (call m2 s0)) (submit (add s0 1))))
  (def m2 (s0:Int) -> Int (mul s0 2))
  (def m3 (s0:Int) -> Int (sub s0 3))
  (def m4 (s0:Int) -> Unit (skip)))`)
	counts := [5]int{}
	const n = 40000
	for i := range n {
		m := &mutator{g: p.Clone(), cfg: DefaultMutation, rng: rand.New(rand.NewPCG(uint64(i), 15)), next: 5, origin: map[uint64]uint64{}, also: map[int][]uint64{}}
		m.change()
		counts[m.log[0].Class]++
	}
	w := DefaultMutation.Weights
	for c, want := range []float64{0, w.Instruction, w.Structure, w.Module, w.Architecture} {
		if got := float64(counts[c]) / n; math.Abs(got-want) > 0.01 {
			t.Errorf("class %d: %.4f, want %.2f", c, got, want)
		}
	}
}

// A birth that breaks a limit is tried again with a new stream; after the
// retries it fails with the reason and takes no module ids.
func TestFailedBirth(t *testing.T) {
	// A full tree of Seq and Skip of 1023 nodes, one Skip made (submit 1).
	var full func(d int) *Node
	full = func(d int) *Node {
		if d == 1 {
			return &Node{Op: Skip}
		}
		return &Node{Op: Seq, Kids: []*Node{full(d - 1), full(d - 1)}}
	}
	body := full(10)
	body.Kids[0].Kids[0].Kids[0].Kids[0].Kids[0].Kids[0].Kids[0].Kids[0].Kids[0] = &Node{Op: Submit, Kids: []*Node{{Op: IntConst, Val: 1}}}
	p := Genome{VMVersion: VMVersion, Entry: 1, Modules: []Module{{ID: 1, Version: 3, Sig: EntrySignature, Body: body}}}
	if err := Check(p); err != nil || p.Size() != MaxNodes {
		t.Fatalf("%v %d", err, p.Size())
	}
	cfg := DefaultMutation
	cfg.Rate, cfg.Weights = 16, ClassWeights{Structure: 1e-12, Module: 1} // extract and duplicate only: both grow it
	var asked []int
	b, err := Mutate(p, cfg, 7, func(a int) *rand.Rand { asked = append(asked, a); return rand.New(rand.NewPCG(1, uint64(a))) })
	if !errors.Is(err, ErrFailedBirth) || !strings.Contains(err.Error(), "nodes, more than") ||
		b.Attempts != 4 || b.NextID != 7 || fmt.Sprint(asked) != "[0 1 2 3]" || b.Err != err {
		t.Fatalf("%v; %d attempts, next %d, streams %v", err, b.Attempts, b.NextID, asked)
	}
	// With deletions allowed a later attempt may succeed.
	cfg.Weights = DefaultMutation.Weights
	cfg.Rate = 1
	retried := 0
	for i := range 300 {
		b, err := Mutate(p, cfg, 2, streams(uint64(i)))
		if err == nil && b.Attempts > 1 {
			retried++
		}
	}
	if retried == 0 {
		t.Error("no birth succeeded on a retry")
	}
}

func TestMutationConfig(t *testing.T) {
	if err := DefaultMutation.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(c *MutationConfig){
		"rate":         func(c *MutationConfig) { c.Rate = math.NaN() },
		"max":          func(c *MutationConfig) { c.MaxMutations = -1 },
		"grow depth":   func(c *MutationConfig) { c.GrowDepth = 0 },
		"retries":      func(c *MutationConfig) { c.Retries = -1 },
		"weight":       func(c *MutationConfig) { c.Weights.Module = -1 },
		"no structure": func(c *MutationConfig) { c.Weights.Structure = 0 },
	} {
		c := DefaultMutation
		change(&c)
		if c.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
		if _, err := Mutate(mustParse(t, example), c, 1, streams(1)); err == nil || errors.Is(err, ErrFailedBirth) {
			t.Errorf("%s: Mutate gives %v", name, err)
		}
	}
}

func TestRandom(t *testing.T) {
	r := rand.New(rand.NewPCG(16, 16))
	sizes := 0
	for range 300 {
		g := Random(r, 4, 5)
		if err := Check(g); err != nil || len(g.Modules) > 4 {
			t.Fatal(err)
		}
		sizes += g.Size()
	}
	if sizes < 300*5 {
		t.Errorf("mean size %d", sizes/300)
	}
}

// Mutation of a large genome stays cheap enough for the world.
func BenchmarkMutate(b *testing.B) {
	var p Genome
	for _, g := range genomes(17, 400) {
		if g.Size() > p.Size() {
			p = g
		}
	}
	b.Logf("parent of %d nodes", p.Size())
	for i := 0; b.Loop(); i++ {
		Mutate(p, DefaultMutation, 100, streams(uint64(i)))
	}
}

// The types of the sites are the types the checker gives.
func TestSiteTypes(t *testing.T) {
	nodes := 0
	for _, g := range genomes(18, 300) {
		m := &mutator{g: g}
		c := checker{g: &g}
		for _, s := range m.allSites() {
			want, err := c.typeOf(s.n, s.scope, nil)
			if err != nil || want != s.t {
				t.Fatalf("%s at %v: %v, want %v (%v)", opString(s.n.Op), s.path, s.t, want, err)
			}
			nodes++
		}
	}
	t.Logf("%d nodes", nodes)
}
