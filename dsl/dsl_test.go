package dsl

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/andysu/collatz-game/vm"
)

const example = `(genome (vm 1) (entry m1)
  ; the entry: submits σ-like counts, a power of two and a task answer
  (def m1 (s0:Int) -> Unit
    (seq (submit (call m2 7))
    (seq (submit (call m3 7))
    (let s1 (task 2 1)
      (seq (submit (get s1 1))
           (submit (answer (let s2 (vec) (seq (push s2 (add (get s1 1) (get s1 2))) s2)))))))))
  (def m2 (s0:Int) -> Int (if (lt s0 2) 0 (add 1 (call m2 (C s0)))))
  (def m3 (s0:Int) -> Int (let s1 1 (seq (repeat s0 (set s1 (mul s1 2))) s1)))
  (def m4 (s0:Int s1:Vec) -> (Int Bool) (values (len s1) (eq s0 0))))`

func testLimits() vm.Limits {
	return vm.Limits{Fuel: 1 << 30, MaxSteps: 1_000_000, MaxBits: 4096, MaxSubmits: 8, MemSize: 4,
		MaxDepth: 32, MaxVecLen: 64, HeapWords: 1 << 40}
}

func runVM(t *testing.T, g Genome, env vm.Env) vm.Result {
	t.Helper()
	p, err := Compile(g)
	if err != nil {
		t.Fatal(err)
	}
	l := testLimits()
	return vm.RunProgram(p, l, vm.DefaultCosts, vm.NewState(l), rand.New(rand.NewPCG(1, 1)), env)
}

func TestExample(t *testing.T) {
	g, err := Parse(example)
	if err != nil {
		t.Fatal(err)
	}
	res := runVM(t, g, &logEnv{})
	// 7 reaches 1 in 16 steps; 2^7; the task parameter 7; the answer code.
	if res.Halt != vm.Halted || fmt.Sprint(res.Submissions) != "[16 128 7 1]" {
		t.Fatalf("%v %v", res.Halt, res.Submissions)
	}
	back, err := Parse(g.String())
	if err != nil {
		t.Fatalf("%v\n%s", err, g)
	}
	if back.String() != g.String() || back.Hash() != g.Hash() {
		t.Fatalf("S-form round trip:\n%s\n%s", g, back)
	}
	if !strings.Contains(g.String(), "(def m4 (s0:Int s1:Vec) -> (Int Bool) (values (len s1) (eq s0 0)))") {
		t.Fatalf("S-form:\n%s", g)
	}
	if g.Size() != 57 {
		t.Errorf("size %d", g.Size())
	}
}

func mustParse(t *testing.T, s string) Genome {
	t.Helper()
	g, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestCheckErrors(t *testing.T) {
	for name, text := range map[string]string{
		"unknown slot":    `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (submit s1)))`,
		"type":            `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (submit true)))`,
		"if branches":     `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (if true (skip) 1)))`,
		"entry signature": `(genome (vm 1) (entry m1) (def m1 (s0:Bool) -> Unit (skip)))`,
		"no entry":        `(genome (vm 1) (entry m2) (def m1 (s0:Int) -> Unit (skip)))`,
		"repeated id":     `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (skip)) (def m1 (s0:Int) -> Unit (skip)))`,
		"results":         `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit 5))`,
		"no module":       `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (call m9)))`,
		"arguments":       `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (call m1)))`,
		"one value":       `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (let (s1) (values 1) (skip))))`,
		"let name":        `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (let s2 1 (skip))))`,
		"let names":       `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (let s1 (call m2) (skip))) (def m2 () -> (Int Int) (values 1 2)))`,
		"push to Int":     `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (push s0 1)))`,
		"vm version":      `(genome (vm 2) (entry m1) (def m1 (s0:Int) -> Unit (skip)))`,
		"unit binding":    `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (let s1 (skip) (skip))))`,
		"depth":           `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (submit ` + strings.Repeat("(add 1 ", 16) + "1" + strings.Repeat(")", 16) + `)))`,
		"slots": `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit ` + func() string {
			s := ""
			for i := 1; i <= 16; i++ {
				s += fmt.Sprintf("(let s%d 1 ", i)
			}
			return s + "(skip)" + strings.Repeat(")", 16)
		}() + `))`,
		"text after": `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (skip))) x`,
		"atom":       `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (submit 01)))`,
	} {
		if _, err := Parse(text); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Errors the S-form cannot express.
	g := mustParse(t, `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (submit (add s0 1))))`)
	for name, change := range map[string]func(g *Genome){
		"Bool 2": func(g *Genome) {
			g.Modules[0].Body = &Node{Op: If, Kids: []*Node{{Op: BoolConst, Val: 2}, {Op: Skip}, {Op: Skip}}}
		},
		"value in add": func(g *Genome) { g.Modules[0].Body.Kids[0].Val = 3 },
		"kids":         func(g *Genome) { g.Modules[0].Body.Kids = nil },
		"unknown op":   func(g *Genome) { g.Modules[0].Body.Op = 200 },
		"no body":      func(g *Genome) { g.Modules[0].Body = nil },
		"no modules":   func(g *Genome) { g.Modules = nil },
		"kind":         func(g *Genome) { g.Modules[0].Sig.Params[0] = 9 },
	} {
		c := g.Clone()
		change(&c)
		if err := Check(c); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// genomes returns n random genomes within the limits.
func genomes(seed uint64, n int) []Genome {
	r := rand.New(rand.NewPCG(seed, seed))
	var out []Genome
	for len(out) < n {
		g := randomGenome(r, 1+r.IntN(4), 2+r.IntN(8))
		if g.Size() <= MaxNodes {
			out = append(out, g)
		}
	}
	return out
}

func TestRandomGenomesAreValid(t *testing.T) {
	for i, g := range genomes(1, 500) {
		if err := Check(g); err != nil {
			t.Fatalf("genome %d: %v\n%s", i, err, g)
		}
	}
	a, b := genomes(7, 20), genomes(7, 20)
	for i := range a {
		if a[i].Hash() != b[i].Hash() {
			t.Fatal("grow depends on more than its seed")
		}
	}
}

func TestEncodeRoundTrip(t *testing.T) {
	for i, g := range genomes(2, 500) {
		g.Modules[0].Version = uint64(i)
		g.Modules[0].Provenance = Provenance{Parent: "abc", Mutations: []string{"point 0.1", "wrap"}}
		data := g.Encode()
		back, err := Decode(data)
		if err != nil {
			t.Fatalf("genome %d: %v\n%s", i, err, g)
		}
		if !bytes.Equal(back.Encode(), data) || back.Hash() != g.Hash() || back.Modules[0].Version != uint64(i) ||
			back.Modules[0].Provenance.Parent != "abc" || len(back.Modules[0].Provenance.Mutations) != 2 {
			t.Fatalf("genome %d: binary round trip", i)
		}
		text, err := Parse(g.String())
		if err != nil {
			t.Fatalf("genome %d: %v\n%s", i, err, g)
		}
		if text.Hash() != g.Hash() || text.String() != g.String() {
			t.Fatalf("genome %d: S-form round trip\n%s\n%s", i, g, text)
		}
	}
	// History is not part of the hash; the code is.
	g := mustParse(t, example)
	h := g.Hash()
	g.Modules[1].Version, g.Modules[1].Provenance.Parent = 9, "x"
	if g.Hash() != h || g.Modules[1].Hash() != mustParse(t, example).Modules[1].Hash() {
		t.Fatal("history changes the hash")
	}
	g.Modules[1].Body.Kids[1].Val = 1 // (if (lt s0 2) 1 …)
	if g.Hash() == h {
		t.Fatal("the code does not change the hash")
	}
}

func TestDecodeRejects(t *testing.T) {
	data := mustParse(t, example).Encode()
	for name, b := range map[string][]byte{
		"format":   append([]byte{1}, data[1:]...),
		"trailing": append(append([]byte(nil), data...), 0),
		"cut":      data[:len(data)-1],
		"varint":   append([]byte{data[0], 0x81, 0x00}, data[2:]...), // vm version 1 in two bytes
		"empty":    nil,
	} {
		if _, err := Decode(b); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The compiled program does what the reference interpreter does: the same
// submissions, memory and calls to the world; and both stop on the same
// resources.
func TestCompileMatchesInterpreter(t *testing.T) {
	compared, stopped := 0, 0
	r := rand.New(rand.NewPCG(3, 3))
	for i, g := range genomes(3, 3000) {
		l := testLimits()
		l.MaxBits = 64 + r.UintN(400)
		l.MaxDepth = 2 + r.IntN(20)
		seed, age := r.Uint64(), r.Uint64N(100)
		if r.IntN(4) == 0 {
			age = r.Uint64()
		}
		p, err := Compile(g)
		if err != nil {
			t.Fatalf("genome %d: %v", i, err)
		}
		st := vm.NewState(l)
		st.Age = age
		st.Mem[1].SetInt64(5)
		venv, ienv := &logEnv{}, &logEnv{}
		res := vm.RunProgram(p, l, vm.DefaultCosts, st, rand.New(rand.NewPCG(seed, 1)), venv)
		in := &interp{g: &g, l: l, env: ienv, rng: rand.New(rand.NewPCG(seed, 1)), mem: make([]*big.Int, l.MemSize)}
		for k := range in.mem {
			in.mem[k] = new(big.Int)
		}
		in.mem[1].SetInt64(5)
		ierr := in.run(age)
		budget := in.steps > interpSteps
		switch {
		case res.Halt == vm.StepLimit || res.Halt == vm.OutOfFuel || budget:
			continue // a budget of one side, not a semantic stop
		case res.Halt == vm.Halted && ierr == nil:
			compared++
			if fmt.Sprint(res.Submissions) != fmt.Sprint(in.subs) || fmt.Sprint(st.Mem) != fmt.Sprint(in.mem) ||
				fmt.Sprint(venv.log) != fmt.Sprint(ienv.log) {
				t.Fatalf("genome %d differs:\nvm   %v %v %v\ntree %v %v %v\n%s", i, res.Submissions, st.Mem, venv.log,
					in.subs, in.mem, ienv.log, g)
			}
		case res.Halt != vm.Halted && errors.Is(ierr, errAbort):
			stopped++
		default:
			t.Fatalf("genome %d: vm %v, interpreter %v\n%s", i, res.Halt, ierr, g)
		}
	}
	t.Logf("compared %d runs, %d stopped on both sides", compared, stopped)
	if compared < 1000 {
		t.Fatalf("only %d runs compared", compared)
	}
}

func FuzzDecode(f *testing.F) {
	for _, g := range genomes(4, 20) {
		f.Add(g.Encode())
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		g, err := Decode(data)
		if err != nil {
			return
		}
		if !bytes.Equal(g.Encode(), data) {
			t.Fatal("not canonical")
		}
		if _, err := Compile(g); err != nil {
			t.Fatal(err)
		}
		if back, err := Parse(g.String()); err != nil || back.Hash() != g.Hash() {
			t.Fatalf("S-form: %v", err)
		}
	})
}

func FuzzParse(f *testing.F) {
	f.Add(example)
	for _, g := range genomes(5, 10) {
		f.Add(g.String())
	}
	f.Fuzz(func(t *testing.T, text string) {
		g, err := Parse(text)
		if err != nil {
			return
		}
		if back, err := Parse(g.String()); err != nil || back.Hash() != g.Hash() {
			t.Fatalf("S-form round trip: %v", err)
		}
	})
}

// The heap holds the live values: a let copy of a Vec and a call with an Int
// do not leave copies behind, and a call does not pay for an old Vec.
func TestHeapHoldsLiveValues(t *testing.T) {
	g := mustParse(t, `(genome (vm 1) (entry m1)
  (def m1 (s0:Int) -> Unit
    (let s1 (vec) (seq (repeat 100 (push s1 1)) (let s2 s1 (submit (call m3 (len s2)))))))
  (def m3 (s0:Int) -> Int s0))`)
	p, err := Compile(g)
	if err != nil {
		t.Fatal(err)
	}
	for heap, want := range map[uint64]vm.Halt{200: vm.Halted, 199: vm.HeapFault} {
		l := testLimits()
		l.HeapWords, l.MaxVecLen = heap, 1024
		res := vm.RunProgram(p, l, vm.DefaultCosts, vm.NewState(l), rand.New(rand.NewPCG(1, 1)), &logEnv{})
		if res.Halt != want {
			t.Errorf("heap %d: %v, want %v", heap, res.Halt, want)
		}
	}
	fuel := func(n int, last string) uint64 {
		g := mustParse(t, fmt.Sprintf(`(genome (vm 1) (entry m1)
  (def m1 (s0:Int) -> Unit (seq (submit (len (call m2))) (submit %s)))
  (def m2 () -> Vec (let s0 (vec) (seq (repeat %d (push s0 1)) s0)))
  (def m3 (s0:Int) -> Int s0))`, last, n))
		p, err := Compile(g)
		if err != nil {
			t.Fatal(err)
		}
		l := testLimits()
		l.MaxVecLen = 1024
		res := vm.RunProgram(p, l, vm.DefaultCosts, vm.NewState(l), rand.New(rand.NewPCG(1, 1)), &logEnv{})
		if res.Halt != vm.Halted {
			t.Fatal(res.Halt)
		}
		return res.FuelUsed
	}
	// The price of (call m3 5) does not depend on the Vec built before it.
	call := func(n int) uint64 { return fuel(n, "(call m3 5)") - fuel(n, "5") }
	if a, b := call(100), call(300); a != b {
		t.Errorf("a call costs %d after 100 elements, %d after 300", a, b)
	}
}

func TestBrokenTrees(t *testing.T) {
	g := mustParse(t, `(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (submit (add s0 1))))`)
	g.Modules[0].Body.Kids[0].Kids[0] = nil
	if err := Check(g); !errors.Is(err, ErrInvalid) {
		t.Errorf("a missing kid: %v", err)
	}
	g.Modules[0].Body = nil
	if c := g.Clone(); c.Modules[0].Body != nil || Check(c) == nil {
		t.Error("a missing body")
	}
}

func TestGrowTuples(t *testing.T) {
	r := rand.New(rand.NewPCG(6, 6))
	g := Genome{VMVersion: VMVersion, Entry: 1, Modules: []Module{{ID: 1, Sig: EntrySignature}}}
	gr := grower{g: &g, rng: r}
	for range 20000 {
		tt := T(Int, Vec, Bool)
		if n := gr.grow(tt, []Kind{Int}, 2); n == nil {
			t.Fatal("no tree of a tuple at depth 2")
		}
	}
	lets := 0
	for _, g := range genomes(8, 300) {
		for _, m := range g.Modules {
			lets += countTupleLets(m.Body)
		}
	}
	if lets < 100 {
		t.Fatalf("%d lets of tuples", lets)
	}
}

func countTupleLets(n *Node) int {
	c := 0
	if n.Op == Let && (n.Kids[0].Op == Values || n.Kids[0].Op == Call || n.Kids[0].Op == If || n.Kids[0].Op == Seq) {
		c++
	}
	for _, k := range n.Kids {
		c += countTupleLets(k)
	}
	return c
}

// The binary form is fixed: the codes of nodes are part of every hash, so
// a new node goes after the last one (docs/dsl.md).
func TestEncodingIsStable(t *testing.T) {
	g := mustParse(t, example)
	if h := g.Hash(); h != "e77673c1aa438633c6973e73ffae10525522c213c9095c978b812609af3ca34e" || len(g.Encode()) != 127 {
		t.Fatalf("the binary form changed: %s, %d bytes", h, len(g.Encode()))
	}
	if Push != 14 || Add != 15 || Level != 48 {
		t.Fatal("node codes changed")
	}
}
