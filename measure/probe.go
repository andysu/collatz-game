package measure

import (
	"crypto/sha256"
	"encoding/binary"
	"math/big"
	"math/rand/v2"

	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/tasks"
	"github.com/andysu/collatz-game/vm"
)

// ProbeRuns is the number of VM runs of a probe.
const ProbeRuns = 8

// Behavior is what a genome does in a probe: an isolated run on the
// validation set, as in Measure, without rewards and without the world.
type Behavior struct {
	Family     tasks.ID // the most requested family (the smallest on a tie); 0 without requests
	Level      int      // its most requested level (the smallest on a tie)
	Requests   uint64   // TASK requests, refused ones included
	SubmitBits int      // the largest bit length of a submitted number; 0 without submissions
	FuelShare  float64  // fuel used / fuel available over all runs
	Length     int      // instructions (format 1) or AST nodes (format 2)
}

// Probe runs a genome ProbeRuns times from a fresh VM state, as Measure does
// on the validation set of seed with level 1 open, and describes its
// behavior. It depends only on the genome, its hash and cfg. TASK requests
// are counted by the family and level the genome asks for, also when they
// are refused (a level above 1, a disabled family).
func Probe(cfg ecosystem.Config, g genome.Genome, hash string, seed uint64) Behavior {
	opt := Options{Set: tasks.SetValidation, Seed: seed, PerLevel: MaxPerLevel, Levels: 1, Runs: ProbeRuns}
	e := &env{cfg: cfg, opt: opt, energy: big.NewInt(cfg.InitialEnergy), res: counts{cells: map[cellKey]cellCounts{}},
		seen: map[string]bool{}, requests: map[[2]int]uint64{}}
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		if f, err := tasks.Lookup(id); err == nil && cfg.Tasks.Weights.Of(id) > 0 && tasks.InSet(opt.Set, f) {
			e.enabled[id] = true
		}
	}
	limits := cfg.VM
	limits.Fuel = min(limits.Fuel, uint64(cfg.InitialEnergy))
	st := vm.NewState(cfg.VM)
	h := sha256.Sum256([]byte(hash))
	rseed := binary.LittleEndian.Uint64(h[:8])
	b := Behavior{Length: g.Len()}
	var fuel uint64
	for range ProbeRuns {
		e.calls, e.open = 0, nil
		r := g.Run(limits, cfg.Costs, st, rand.New(rand.NewPCG(rseed, st.Age)), e)
		fuel += r.FuelUsed
		for _, n := range r.Submissions {
			b.SubmitBits = max(b.SubmitBits, n.BitLen())
		}
	}
	if limits.Fuel > 0 {
		b.FuelShare = min(float64(fuel)/(float64(limits.Fuel)*ProbeRuns), 1)
	}
	var byFamily [tasks.NumIDs]uint64
	for k, n := range e.requests {
		byFamily[k[0]] += n
		b.Requests += n
	}
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		if byFamily[id] > byFamily[b.Family] {
			b.Family = id
		}
	}
	if b.Family != 0 {
		var best uint64
		for k, n := range e.requests {
			if k[0] == int(b.Family) && (n > best || n == best && k[1] < b.Level) {
				b.Level, best = k[1], n
			}
		}
	}
	return b
}
