package genome

import (
	"bytes"
	"errors"
	"math"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"

	"github.com/andysu/collatz-game/vm"
)

func rng(seed uint64) *rand.Rand { return rand.New(rand.NewPCG(seed, 11)) }

func only(k Kind) Weights {
	var w Weights
	switch k {
	case Point:
		w.Point = 1
	case Operand:
		w.Operand = 1
	case Constant:
		w.Constant = 1
	case Insert:
		w.Insert = 1
	case Delete:
		w.Delete = 1
	case Duplicate:
		w.Duplicate = 1
	}
	return w
}

func TestDefaultConfigValid(t *testing.T) {
	if err := DefaultConfig.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestConfigValidate(t *testing.T) {
	mod := func(f func(*Config)) Config { c := DefaultConfig; f(&c); return c }
	bad := map[string]Config{
		"negative weight":   mod(func(c *Config) { c.Weights.Insert = -1 }),
		"NaN weight":        mod(func(c *Config) { c.Weights.Point = math.NaN() }),
		"zero weights":      mod(func(c *Config) { c.Weights = Weights{} }),
		"min_len 0":         mod(func(c *Config) { c.MinLen = 0 }),
		"init below min":    mod(func(c *Config) { c.InitMaxLen = c.MinLen - 1 }),
		"max below init":    mod(func(c *Config) { c.MaxLen = c.InitMaxLen - 1 }),
		"negative imm":      mod(func(c *Config) { c.ImmRange = -1 }),
		"dup len 0":         mod(func(c *Config) { c.MaxDupLen = 0 }),
		"rate too big":      mod(func(c *Config) { c.MutationRate = MaxMutationRate + 1 }),
		"rate negative":     mod(func(c *Config) { c.MutationRate = -0.1 }),
		"rate NaN":          mod(func(c *Config) { c.MutationRate = math.NaN() }),
		"max mutations 0":   mod(func(c *Config) { c.MaxMutations = 0 }),
		"imm range too big": mod(func(c *Config) { c.ImmRange = MaxImmRange + 1 }),
		"imm range max int": mod(func(c *Config) { c.ImmRange = math.MaxInt64 }),
		"infinite weight":   mod(func(c *Config) { c.Weights.Insert = math.Inf(1) }),
		"weight sum inf":    mod(func(c *Config) { c.Weights.Operand, c.Weights.Constant = math.MaxFloat64, math.MaxFloat64 }),
		"max len too big":   mod(func(c *Config) { c.InitMaxLen, c.MaxLen = MaxGenomeLen+1, MaxGenomeLen+1 }),
	}
	for name, c := range bad {
		if err := c.Validate(); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: error = %v; want ErrInvalidConfig", name, err)
		}
	}
}

func TestRandom(t *testing.T) {
	r := rng(1)
	seen := map[int]bool{}
	for i := 0; i < 2000; i++ {
		g := Random(DefaultConfig, r)
		if err := g.Validate(DefaultConfig); err != nil {
			t.Fatal(err)
		}
		if len(g.Code) > DefaultConfig.InitMaxLen {
			t.Fatalf("random length %d > init_max_len", len(g.Code))
		}
		for _, in := range g.Code {
			if in.Imm < -DefaultConfig.ImmRange || in.Imm > DefaultConfig.ImmRange {
				t.Fatalf("immediate %d out of range", in.Imm)
			}
		}
		seen[len(g.Code)] = true
	}
	if len(seen) != DefaultConfig.InitMaxLen-DefaultConfig.MinLen+1 {
		t.Errorf("saw %d distinct lengths; want every length in range", len(seen))
	}
	a, b := Random(DefaultConfig, rng(5)), Random(DefaultConfig, rng(5))
	if a.Hash() != b.Hash() {
		t.Error("same seed gave different genomes")
	}
}

func TestEncodeDecodeHash(t *testing.T) {
	g := Random(DefaultConfig, rng(2))
	g.Code[0].Imm = math.MinInt64
	g.Code[1].Imm = math.MaxInt64
	data := g.Encode()
	if len(data) != 1+12*len(g.Code) || data[0] != FormatVersion {
		t.Fatalf("encoded length %d", len(data))
	}
	back, err := Decode(data)
	if err != nil || !reflect.DeepEqual(back, g) {
		t.Fatalf("round trip: %v", err)
	}
	if back.Hash() != g.Hash() || len(g.Hash()) != 64 {
		t.Fatal("hash not stable across round trip")
	}
	h := g.Clone()
	h.Code[3].C ^= 1
	if h.Hash() == g.Hash() {
		t.Fatal("hash did not change with the genome")
	}
	for name, bad := range map[string][]byte{
		"empty":          nil,
		"wrong version":  append([]byte{9}, data[1:]...),
		"partial instr":  data[:len(data)-1],
		"only one extra": append(append([]byte{}, data...), 0),
	} {
		if _, err := Decode(bad); !errors.Is(err, ErrInvalidEncoding) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
	if empty, err := Decode([]byte{FormatVersion}); err != nil || len(empty.Code) != 0 {
		t.Errorf("version byte only: %v %v", empty, err)
	}
}

func TestValidateGenome(t *testing.T) {
	g := Random(DefaultConfig, rng(3))
	for name, f := range map[string]func(*Genome){
		"opcode":    func(g *Genome) { g.Code[0].Op = vm.Op(vm.NumOps) },
		"register":  func(g *Genome) { g.Code[0].B = vm.NumRegs },
		"too short": func(g *Genome) { g.Code = g.Code[:DefaultConfig.MinLen-1] },
		"too long": func(g *Genome) {
			for len(g.Code) <= DefaultConfig.MaxLen {
				g.Code = append(g.Code, vm.Instr{})
			}
		},
	} {
		h := g.Clone()
		f(&h)
		if err := h.Validate(DefaultConfig); !errors.Is(err, ErrInvalidGenome) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}

func TestString(t *testing.T) {
	g := Genome{Code: []vm.Instr{{Op: vm.SET, A: 1, Imm: -5}, {Op: vm.SUBMIT, A: 1}}}
	want := "  0  SET    r1, r0, r0, -5\n  1  SUBMIT r1, r0, r0, 0\n"
	if g.String() != want {
		t.Fatalf("got %q", g.String())
	}
}

func TestMutateKeepsParentAndStaysCanonical(t *testing.T) {
	configs := map[string]Config{
		"default": DefaultConfig,
		// Tight bounds force the length limits and fallbacks constantly.
		"tight": {MinLen: 2, InitMaxLen: 3, MaxLen: 4, ImmRange: 3, MaxDupLen: 8, MutationRate: 2, MaxMutations: 5,
			Weights: Weights{Point: 1, Operand: 1, Constant: 1, Insert: 3, Delete: 3, Duplicate: 3}},
	}
	for name, cfg := range configs {
		r := rng(4)
		g := Random(cfg, r)
		for i := 0; i < 20000; i++ {
			before := g.Encode()
			child, log := Mutate(g, cfg, r)
			if !bytes.Equal(before, g.Encode()) {
				t.Fatalf("%s: parent modified", name)
			}
			if err := child.Validate(cfg); err != nil {
				t.Fatalf("%s step %d: %v", name, i, err)
			}
			if len(log) > cfg.MaxMutations {
				t.Fatalf("%s: %d mutations", name, len(log))
			}
			g = child
		}
	}
}

func TestMutateDeterministic(t *testing.T) {
	g := Random(DefaultConfig, rng(6))
	a, la := Mutate(g, DefaultConfig, rng(7))
	b, lb := Mutate(g, DefaultConfig, rng(7))
	if a.Hash() != b.Hash() || !reflect.DeepEqual(la, lb) {
		t.Fatal("same seed gave different mutations")
	}
}

func singleMutation(t *testing.T, k Kind, g Genome) (Genome, Mutation) {
	t.Helper()
	cfg := DefaultConfig
	cfg.Weights = only(k)
	cfg.MinLen = 1 // random genomes may be at DefaultConfig.MinLen; keep delete applicable
	child, log := mutateN(g, cfg, rng(uint64(len(k))*31+uint64(len(g.Code))), 1)
	if len(log) != 1 || log[0].Kind != k {
		t.Fatalf("log %+v; want one %s", log, k)
	}
	return child, log[0]
}

func TestEachOperator(t *testing.T) {
	r := rng(8)
	for i := 0; i < 300; i++ {
		g := Random(DefaultConfig, r)
		n := len(g.Code)

		c, m := singleMutation(t, Point, g)
		diffOnlyAt(t, g, c, m.Pos, func(a, b vm.Instr) bool { a.Op = b.Op; return a == b })

		c, m = singleMutation(t, Operand, g)
		diffOnlyAt(t, g, c, m.Pos, func(a, b vm.Instr) bool {
			same := 0
			for _, eq := range []bool{a.A == b.A, a.B == b.B, a.C == b.C} {
				if eq {
					same++
				}
			}
			return a.Op == b.Op && a.Imm == b.Imm && same >= 2
		})

		c, m = singleMutation(t, Constant, g)
		diffOnlyAt(t, g, c, m.Pos, func(a, b vm.Instr) bool { a.Imm = b.Imm; return a == b })

		c, m = singleMutation(t, Insert, g)
		if len(c.Code) != n+1 || !reflect.DeepEqual(append(append([]vm.Instr{}, c.Code[:m.Pos]...), c.Code[m.Pos+1:]...), g.Code) {
			t.Fatalf("insert at %d did not keep the rest", m.Pos)
		}

		c, m = singleMutation(t, Delete, g)
		want := append(append([]vm.Instr{}, g.Code[:m.Pos]...), g.Code[m.Pos+1:]...)
		if !reflect.DeepEqual(c.Code, want) {
			t.Fatalf("delete at %d", m.Pos)
		}

		c, m = singleMutation(t, Duplicate, g)
		seg := c.Code[m.Pos : m.Pos+m.Len]
		rest := append(append([]vm.Instr{}, c.Code[:m.Pos]...), c.Code[m.Pos+m.Len:]...)
		if len(c.Code) != n+m.Len || m.Len < 1 || m.Len > DefaultConfig.MaxDupLen ||
			!reflect.DeepEqual(rest, g.Code) || !containsSeq(g.Code, seg) {
			t.Fatalf("duplicate at %d len %d", m.Pos, m.Len)
		}
	}
}

func diffOnlyAt(t *testing.T, g, c Genome, pos int, allowed func(a, b vm.Instr) bool) {
	t.Helper()
	if len(g.Code) != len(c.Code) {
		t.Fatal("in-place mutation changed length")
	}
	for i := range g.Code {
		if i == pos {
			if !allowed(g.Code[i], c.Code[i]) {
				t.Fatalf("instruction %d changed more than allowed: %+v -> %+v", i, g.Code[i], c.Code[i])
			}
		} else if g.Code[i] != c.Code[i] {
			t.Fatalf("instruction %d changed, mutation was at %d", i, pos)
		}
	}
}

func containsSeq(code, seg []vm.Instr) bool {
	for i := 0; i+len(seg) <= len(code); i++ {
		if reflect.DeepEqual(code[i:i+len(seg)], seg) {
			return true
		}
	}
	return false
}

func TestKindDistribution(t *testing.T) {
	cfg := DefaultConfig
	cfg.MinLen, cfg.InitMaxLen, cfg.MaxLen = 100, 100, 1000
	g := Random(cfg, rng(9))
	cfg.MinLen = 10 // length 100 is now far from both limits, so every kind applies
	r := rng(10)
	const samples = 120_000
	counts := map[Kind]int{}
	for i := 0; i < samples; i++ {
		_, log := mutateN(g, cfg, r, 1)
		counts[log[0].Kind]++
	}
	total := 0.0
	for _, k := range kinds {
		total += cfg.Weights.of(k)
	}
	for _, k := range kinds {
		want := cfg.Weights.of(k) / total
		got := float64(counts[k]) / samples
		if math.Abs(got-want) > 0.01 {
			t.Errorf("%s: frequency %.4f; want %.4f", k, got, want)
		}
	}
}

func TestLargestValidConfigDoesNotPanic(t *testing.T) {
	cfg := DefaultConfig
	cfg.ImmRange = MaxImmRange
	cfg.InitMaxLen, cfg.MaxLen = 1000, MaxGenomeLen
	cfg.Weights = Weights{Point: math.MaxFloat64 / 7, Operand: math.MaxFloat64 / 7, Constant: math.MaxFloat64 / 7,
		Insert: math.MaxFloat64 / 7, Delete: math.MaxFloat64 / 7, Duplicate: math.MaxFloat64 / 7}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	r := rng(15)
	g := Random(cfg, r)
	counts := map[Kind]int{}
	for i := 0; i < 3000; i++ {
		var log []Mutation
		g, log = Mutate(g, cfg, r)
		for _, m := range log {
			counts[m.Kind]++
		}
	}
	if len(counts) != len(kinds) {
		t.Fatalf("huge equal weights should still pick every kind: %v", counts)
	}
}

func TestConstantStepSaturates(t *testing.T) {
	cfg := DefaultConfig
	cfg.Weights = only(Constant)
	cfg.ImmRange = 0 // a "new value" draw gives 0, a step stays near the bound
	g := Genome{Code: make([]vm.Instr, cfg.MinLen)}
	r := rng(16)
	for i := 0; i < 2000; i++ {
		for j := range g.Code {
			g.Code[j].Imm = math.MaxInt64
			if j%2 == 1 {
				g.Code[j].Imm = math.MinInt64
			}
		}
		c, log := mutateN(g, cfg, r, 1)
		got, was := c.Code[log[0].Pos].Imm, g.Code[log[0].Pos].Imm
		if got != 0 && (got > was && was == math.MaxInt64 || got < was && was == math.MinInt64 || absDiff(got, was) > 8) {
			t.Fatalf("Imm %d -> %d wrapped around", was, got)
		}
	}
}

func absDiff(a, b int64) uint64 {
	if a > b {
		return uint64(a) - uint64(b)
	}
	return uint64(b) - uint64(a)
}

func TestDistributionAmongApplicableKinds(t *testing.T) {
	// At max length insert and duplicate are excluded; the remaining weights
	// are renormalized: point .2, operand .2, constant .2, delete .2 of .8.
	cfg := DefaultConfig
	cfg.MinLen, cfg.InitMaxLen, cfg.MaxLen = 10, 50, 50
	g := Random(cfg, rng(17))
	for len(g.Code) < cfg.MaxLen {
		g.Code = append(g.Code, vm.Instr{})
	}
	r := rng(18)
	const samples = 100_000
	counts := map[Kind]int{}
	for i := 0; i < samples; i++ {
		_, log := mutateN(g, cfg, r, 1)
		counts[log[0].Kind]++
	}
	want := map[Kind]float64{Point: .25, Operand: .25, Constant: .25, Delete: .25}
	for _, k := range kinds {
		if got := float64(counts[k]) / samples; math.Abs(got-want[k]) > 0.01 {
			t.Errorf("%s: frequency %.4f; want %.4f", k, got, want[k])
		}
	}
}

func TestLengthLimitsAndFallback(t *testing.T) {
	cfg := DefaultConfig
	cfg.MinLen, cfg.InitMaxLen, cfg.MaxLen = 5, 5, 5
	g := Random(cfg, rng(11))
	r := rng(12)
	for i := 0; i < 5000; i++ {
		_, log := mutateN(g, cfg, r, 1)
		if k := log[0].Kind; k == Insert || k == Duplicate || k == Delete {
			t.Fatalf("%s applied at fixed length", k)
		}
	}
	cfg.Weights = Weights{Insert: 1, Delete: 1, Duplicate: 1} // nothing applicable
	for i := 0; i < 100; i++ {
		c, log := mutateN(g, cfg, r, 1)
		if log[0].Kind != Point || len(c.Code) != 5 {
			t.Fatalf("fallback: %+v", log)
		}
	}
}

func TestMutationCount(t *testing.T) {
	g := Random(DefaultConfig, rng(13))
	r := rng(14)
	const samples = 50_000
	sum, clones := 0, 0
	for i := 0; i < samples; i++ {
		c, log := Mutate(g, DefaultConfig, r)
		sum += len(log)
		if len(log) == 0 {
			clones++
			if c.Hash() != g.Hash() {
				t.Fatal("child without mutations differs from the parent")
			}
		}
	}
	// Poisson with mean 1 (the cap 16 is practically never reached):
	// mean 1, share of exact copies e^-1 = 0.368.
	if mean := float64(sum) / samples; math.Abs(mean-1) > 0.02 {
		t.Errorf("mean mutations %.3f; want about 1", mean)
	}
	if share := float64(clones) / samples; math.Abs(share-math.Exp(-1)) > 0.01 {
		t.Errorf("share of exact copies %.3f; want about 0.368", share)
	}
	cfg := DefaultConfig
	cfg.MutationRate, cfg.MaxMutations = MaxMutationRate, 3
	for i := 0; i < 1000; i++ {
		if _, log := Mutate(g, cfg, r); len(log) > 3 {
			t.Fatalf("%d mutations; cap is 3", len(log))
		}
	}
	cfg.MutationRate = 0
	if _, log := Mutate(g, cfg, r); len(log) != 0 {
		t.Fatal("rate 0 must give exact copies")
	}
	if !strings.Contains(g.String(), "\n") {
		t.Fatal("empty disassembly")
	}
}
