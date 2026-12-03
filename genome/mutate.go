package genome

import (
	"math"
	"math/rand/v2"

	"github.com/andysu/collatz-game/vm"
)

// Kind names a mutation operator.
type Kind string

const (
	Point     Kind = "point"
	Operand   Kind = "operand"
	Constant  Kind = "constant"
	Insert    Kind = "insert"
	Delete    Kind = "delete"
	Duplicate Kind = "duplicate"
)

var kinds = []Kind{Point, Operand, Constant, Insert, Delete, Duplicate}

// Mutation records one applied operator for the genealogy log.
// Pos is the affected position in the genome after the previous mutations;
// Len is the inserted or duplicated length (0 for in-place changes, 1 for delete).
type Mutation struct {
	Kind Kind `json:"kind"`
	Pos  int  `json:"pos"`
	Len  int  `json:"len"`
}

func (w Weights) of(k Kind) float64 {
	switch k {
	case Point:
		return w.Point
	case Operand:
		return w.Operand
	case Constant:
		return w.Constant
	case Insert:
		return w.Insert
	case Delete:
		return w.Delete
	default:
		return w.Duplicate
	}
}

// pickKind draws a kind with probability proportional to its weight among the
// kinds applicable to a genome of length n.
func pickKind(cfg Config, n int, rng *rand.Rand) Kind {
	applicable := func(k Kind) bool {
		switch k {
		case Insert, Duplicate:
			return n < cfg.MaxLen
		case Delete:
			return n > cfg.MinLen
		default:
			return true
		}
	}
	total := 0.0
	for _, k := range kinds {
		if applicable(k) {
			total += cfg.Weights.of(k)
		}
	}
	if total <= 0 {
		return Point // only length-changing kinds have weight and none applies
	}
	x := rng.Float64() * total
	last := Point
	for _, k := range kinds {
		if !applicable(k) || cfg.Weights.of(k) == 0 {
			continue
		}
		last = k
		x -= cfg.Weights.of(k)
		if x < 0 {
			return k
		}
	}
	return last // floating-point remainder: the last kind with positive weight
}

// Mutate returns a mutated copy of parent and the list of applied mutations.
// The parent is not modified. The number of mutations is Poisson with mean
// cfg.MutationRate, capped at cfg.MaxMutations (ARCH 11.7); with no mutation
// the child is an exact copy and the list is empty. parent must be canonical
// for cfg.
func Mutate(parent Genome, cfg Config, rng *rand.Rand) (Genome, []Mutation) {
	return mutateN(parent, cfg, rng, mutationCount(cfg, rng))
}

// mutationCount draws a Poisson number with mean cfg.MutationRate (Knuth's
// product of uniforms), capped at cfg.MaxMutations.
func mutationCount(cfg Config, rng *rand.Rand) int {
	limit := math.Exp(-cfg.MutationRate)
	n, p := 0, 1.0
	for n < cfg.MaxMutations {
		p *= rng.Float64()
		if p <= limit {
			break
		}
		n++
	}
	return n
}

// mutateN applies exactly n mutations to a copy of parent.
func mutateN(parent Genome, cfg Config, rng *rand.Rand, n int) (Genome, []Mutation) {
	g := parent.Clone()
	var log []Mutation
	for range n {
		log = append(log, mutateOnce(&g, cfg, rng))
	}
	return g, log
}

func mutateOnce(g *Genome, cfg Config, rng *rand.Rand) Mutation {
	n := len(g.Code)
	k := pickKind(cfg, n, rng)
	switch k {
	case Point:
		i := rng.IntN(n)
		g.Code[i].Op = vm.Op(rng.IntN(vm.NumOps))
		return Mutation{Kind: k, Pos: i}
	case Operand:
		i := rng.IntN(n)
		r := uint8(rng.IntN(vm.NumRegs))
		switch rng.IntN(3) {
		case 0:
			g.Code[i].A = r
		case 1:
			g.Code[i].B = r
		default:
			g.Code[i].C = r
		}
		return Mutation{Kind: k, Pos: i}
	case Constant:
		i := rng.IntN(n)
		if rng.IntN(2) == 0 {
			step := int64(1 + rng.IntN(8))
			if rng.IntN(2) == 0 {
				step = -step
			}
			// Reflect the step at the int64 bounds so it never wraps around:
			// a decoded genome may hold any int64.
			if (step > 0 && g.Code[i].Imm > math.MaxInt64-step) || (step < 0 && g.Code[i].Imm < math.MinInt64-step) {
				step = -step
			}
			g.Code[i].Imm += step
		} else {
			g.Code[i].Imm = randomImm(cfg, rng)
		}
		return Mutation{Kind: k, Pos: i}
	case Insert:
		i := rng.IntN(n + 1)
		g.Code = append(g.Code[:i], append([]vm.Instr{randomInstr(cfg, rng)}, g.Code[i:]...)...)
		return Mutation{Kind: k, Pos: i, Len: 1}
	case Delete:
		i := rng.IntN(n)
		g.Code = append(g.Code[:i], g.Code[i+1:]...)
		return Mutation{Kind: k, Pos: i, Len: 1}
	default: // Duplicate
		size := 1 + rng.IntN(min(cfg.MaxDupLen, n, cfg.MaxLen-n))
		from := rng.IntN(n - size + 1)
		seg := append([]vm.Instr(nil), g.Code[from:from+size]...)
		at := rng.IntN(n + 1)
		g.Code = append(g.Code[:at], append(seg, g.Code[at:]...)...)
		return Mutation{Kind: k, Pos: at, Len: size}
	}
}
