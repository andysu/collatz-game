package genome

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/andysu/collatz-game/dsl"
	"github.com/andysu/collatz-game/vm"
)

func v2Cfg() Config {
	c := DefaultConfig
	c.Format = 2
	return c
}

// A format 2 genome: length in nodes, encoding with the format byte 2,
// S-form text, validation against the format of the world.
func TestFormat2Genome(t *testing.T) {
	cfg := v2Cfg()
	if err := cfg.Validate(); err != nil || cfg.Version() != 2 || cfg.MaxSize() != dsl.MaxNodes {
		t.Fatalf("%v, version %d, max %d", err, cfg.Version(), cfg.MaxSize())
	}
	rng := rand.New(rand.NewPCG(1, 2))
	next := uint64(10)
	for range 50 {
		var g Genome
		first := next
		g, next = RandomV2(cfg, rng, next)
		if g.Format() != 2 || g.Len() != g.V2.Size() || g.Validate(cfg) != nil || next <= first {
			t.Fatalf("random genome: format %d, len %d, %v", g.Format(), g.Len(), g.Validate(cfg))
		}
		for _, m := range g.V2.Modules {
			if m.ID < first || m.ID >= next {
				t.Fatalf("module id %d outside [%d, %d)", m.ID, first, next)
			}
		}
		b := g.Encode()
		d, err := Decode(b)
		if err != nil || b[0] != dsl.Format || d.Hash() != g.Hash() || d.String() != g.String() || d.Len() != g.Len() {
			t.Fatalf("round trip: %v", err)
		}
		if !strings.HasPrefix(g.String(), "(genome ") {
			t.Fatalf("text %q", g.String())
		}
		c := g.Clone()
		c.V2.Modules[0].Body = &dsl.Node{Op: dsl.Skip}
		if g.Hash() != d.Hash() {
			t.Fatal("a clone shares the modules of its original")
		}
		if err := g.Validate(DefaultConfig); !errors.Is(err, ErrInvalidGenome) {
			t.Fatalf("format 2 genome in a format 1 world: %v", err)
		}
	}
	if err := (Genome{Code: []vm.Instr{{Op: vm.HALT}}}).Validate(cfg); !errors.Is(err, ErrInvalidGenome) {
		t.Fatalf("format 1 genome in a format 2 world: %v", err)
	}
	// A damaged format 2 encoding is rejected.
	g, _ := RandomV2(cfg, rng, 1)
	b := g.Encode()
	if _, err := Decode(b[:len(b)-1]); !errors.Is(err, ErrInvalidEncoding) {
		t.Fatalf("truncated: %v", err)
	}
}

// Both formats run through Genome.Run.
func TestFormat2Run(t *testing.T) {
	d, err := dsl.Parse(`(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (submit (add 27 s0))))`)
	if err != nil {
		t.Fatal(err)
	}
	g, err := FromV2(d)
	if err != nil {
		t.Fatal(err)
	}
	run := func(g Genome) vm.Result {
		st := vm.NewState(vm.DefaultLimits)
		st.Age = 3
		return g.Run(vm.DefaultLimits, vm.DefaultCosts, st, rand.New(rand.NewPCG(1, 1)), nil)
	}
	r := run(g)
	if r.Halt != vm.Halted || fmt.Sprint(r.Submissions) != "[30]" {
		t.Fatalf("%+v", r)
	}
	// A genome without a compiled program compiles it on the run.
	if r2 := run(Genome{V2: g.V2}); r2.Halt != r.Halt || r2.Steps != r.Steps || r2.FuelUsed != r.FuelUsed || fmt.Sprint(r2.Submissions) != "[30]" {
		t.Fatalf("%+v != %+v", r2, r)
	}
}

func TestFormat2Config(t *testing.T) {
	for name, change := range map[string]func(c *Config){
		"format 3":     func(c *Config) { c.Format = 3 },
		"format -1":    func(c *Config) { c.Format = -1 },
		"v2 in 1":      func(c *Config) { c.Format = 1; c.V2 = &DefaultV2 },
		"init modules": func(c *Config) { v := DefaultV2; v.InitModules = dsl.MaxModules + 1; c.V2 = &v },
		"init depth":   func(c *Config) { v := DefaultV2; v.InitDepth = 1; c.V2 = &v },
		"rate":         func(c *Config) { v := DefaultV2; v.Mutation.Rate = -1; c.V2 = &v },
	} {
		c := v2Cfg()
		change(&c)
		if err := c.Validate(); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A partial "v2" object keeps the defaults, or the current values, of the
// fields it leaves out; unknown fields are rejected.
func TestV2ConfigJSON(t *testing.T) {
	var c Config
	if err := json.Unmarshal([]byte(`{"format": 2, "v2": {"init_modules": 2, "mutation": {"retries": 1}}}`), &c); err != nil {
		t.Fatal(err)
	}
	want := DefaultV2
	want.InitModules, want.Mutation.Retries = 2, 1
	if c.V2 == nil || *c.V2 != want {
		t.Fatalf("%+v", c.V2)
	}
	if err := json.Unmarshal([]byte(`{"v2": {"init_depth": 7}}`), &c); err != nil || c.V2.InitModules != 2 || c.V2.InitDepth != 7 {
		t.Fatalf("over the current values: %+v, %v", c.V2, err)
	}
	if err := json.Unmarshal([]byte(`{"v2": {"init_modulez": 2}}`), &c); err == nil {
		t.Fatal("an unknown field was accepted")
	}
}
