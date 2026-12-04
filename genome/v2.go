package genome

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"

	"github.com/andysu/collatz-game/dsl"
	"github.com/andysu/collatz-game/vm"
)

// Genome v2 (docs/ARCH.md 11.6, item 8.12.4): a Genome holds either the
// instructions of format 1 (Code) or a module genome of package dsl (V2).
// A world uses one format, set by Config.Format.

// V2Config holds the parameters of format 2.
type V2Config struct {
	InitModules int                `json:"init_modules"` // modules of a random genome: 1…InitModules
	InitDepth   int                `json:"init_depth"`   // depth of its bodies
	Mutation    dsl.MutationConfig `json:"mutation"`
}

// DefaultV2 is the format 2 configuration used when Config.V2 is nil.
var DefaultV2 = V2Config{InitModules: 3, InitDepth: 5, Mutation: dsl.DefaultMutation}

// UnmarshalJSON reads the given fields over the current values, or over
// DefaultV2 when the configuration is still empty: a partial "v2" object
// keeps the defaults of the fields it leaves out.
func (v *V2Config) UnmarshalJSON(b []byte) error {
	type plain V2Config
	p := plain(*v)
	if *v == (V2Config{}) {
		p = plain(DefaultV2)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields() // as the configuration around it
	if err := dec.Decode(&p); err != nil {
		return err
	}
	*v = V2Config(p)
	return nil
}

// Version returns the genome format of the configuration: 1 or 2.
func (c Config) Version() int { return max(c.Format, 1) }

// V2Params returns the format 2 parameters (DefaultV2 when unset).
func (c Config) V2Params() V2Config {
	if c.V2 == nil {
		return DefaultV2
	}
	return *c.V2
}

// MaxSize is the largest genome length of the format: instructions of
// format 1, AST nodes of format 2.
func (c Config) MaxSize() int {
	if c.Version() == 2 {
		return dsl.MaxNodes
	}
	return c.MaxLen
}

func (c Config) validateV2() error {
	switch {
	case c.Format < 0 || c.Format > 2:
		return fmt.Errorf("%w: format must be 1 or 2", ErrInvalidConfig)
	case c.V2 != nil && c.Version() != 2:
		return fmt.Errorf("%w: v2 is set for format 1", ErrInvalidConfig)
	case c.Version() != 2:
		return nil
	}
	p := c.V2Params()
	switch {
	case p.InitModules < 1 || p.InitModules > dsl.MaxModules:
		return fmt.Errorf("%w: v2.init_modules must be in [1, %d]", ErrInvalidConfig, dsl.MaxModules)
	case p.InitDepth < 2 || p.InitDepth > dsl.MaxDepth:
		return fmt.Errorf("%w: v2.init_depth must be in [2, %d]", ErrInvalidConfig, dsl.MaxDepth)
	}
	if err := p.Mutation.Validate(); err != nil {
		return fmt.Errorf("%w: v2.mutation: %v", ErrInvalidConfig, err)
	}
	return nil
}

// FromV2 wraps a module genome; it must satisfy dsl.Check.
func FromV2(g dsl.Genome) (Genome, error) {
	p, err := dsl.Compile(g)
	if err != nil {
		return Genome{}, fmt.Errorf("%w: %v", ErrInvalidGenome, err)
	}
	return Genome{V2: &g, prog: &p}, nil
}

// Format returns 1 or 2.
func (g Genome) Format() int {
	if g.V2 != nil {
		return 2
	}
	return FormatVersion
}

// Len is the genome length for upkeep and copy prices: instructions of
// format 1, AST nodes of all modules of format 2.
func (g Genome) Len() int {
	if g.V2 != nil {
		return g.V2.Size()
	}
	return len(g.Code)
}

// Run runs the genome once (vm.RunEnv for format 1, vm.RunProgram for
// format 2).
func (g Genome) Run(l vm.Limits, c vm.Costs, st *vm.State, rng *rand.Rand, env vm.Env) vm.Result {
	if g.V2 == nil {
		return vm.RunEnv(g.Code, l, c, st, rng, env)
	}
	p := g.prog
	if p == nil {
		q, err := dsl.Compile(*g.V2)
		if err != nil {
			panic(fmt.Sprintf("genome: a format 2 genome that does not compile: %v", err)) // FromV2 and Decode check
		}
		p = &q
	}
	return vm.RunProgram(*p, l, c, st, rng, env)
}

// RandomV2 returns a random format 2 genome with module ids from first on,
// and the next free id.
func RandomV2(cfg Config, rng *rand.Rand, first uint64) (Genome, uint64) {
	p := cfg.V2Params()
	d, next := dsl.Random(rng, p.InitModules, p.InitDepth).Renumber(first)
	g, err := FromV2(d)
	if err != nil {
		panic(err) // dsl.Random returns checked genomes
	}
	return g, next
}

// MutateV2 returns a child of a format 2 parent (dsl.Mutate): attempt a
// takes its randomness from stream(a). On a failed birth the error wraps
// dsl.ErrFailedBirth.
func MutateV2(parent Genome, cfg Config, nextModule uint64, stream func(int) *rand.Rand) (Genome, dsl.Birth, error) {
	b, err := dsl.Mutate(*parent.V2, cfg.V2Params().Mutation, nextModule, stream)
	if err != nil {
		return Genome{}, b, err
	}
	g, err := FromV2(b.Genome)
	return g, b, err
}
