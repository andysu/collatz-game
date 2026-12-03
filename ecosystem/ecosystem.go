// Package ecosystem runs the CAL world (HANDOFF.md sections 4, 5, 7): a
// toroidal field where every cell holds at most one organism. Each tick every
// organism pays upkeep, runs its genome in the VM, has its submissions judged
// by the evaluator, and then dies, survives or reproduces into a neighbouring
// cell with a mutated genome. When the population falls below MinPopulation,
// random immigrants are placed on free cells at the end of the tick.
//
// The world is deterministic: the same configuration, seed and evaluator
// state give the same sequence of states. Energy is conserved by accounting:
//
//	alive energy = initial energy + immigration + rewards − costs − energy of the dead
//
// Energy never goes below zero: a charge larger than the remaining energy
// takes what is left, and costs count only energy actually paid.
package ecosystem

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"math/rand/v2"
	"slices"
	"sort"

	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/ledger"
	"github.com/andysu/collatz-game/vm"
)

// ErrInvalidConfig is returned for inconsistent configuration.
var ErrInvalidConfig = errors.New("ecosystem: invalid config")

// ErrCounterLimit is returned by Step when an energy counter has grown so
// large that further ticks could overflow it.
var ErrCounterLimit = errors.New("ecosystem: energy counter limit reached")

// Neighbourhood names.
const (
	Moore      = "moore"       // 8 neighbours
	VonNeumann = "von_neumann" // 4 neighbours
)

// Config holds the world parameters (HANDOFF.md section 18). Energy is in VM
// fuel units.
type Config struct {
	Width              int    `json:"width"`
	Height             int    `json:"height"`
	Neighbourhood      string `json:"neighbourhood"`
	InitialPopulation  int    `json:"initial_population"`
	MinPopulation      int    `json:"min_population"`      // immigrants keep at least this many alive; 0 disables
	InitialEnergy      int64  `json:"initial_energy"`      // energy of each founder
	Upkeep             int64  `json:"upkeep"`              // charged every tick
	ReproduceThreshold int64  `json:"reproduce_threshold"` // energy needed to split
	MaxAge             uint64 `json:"max_age"`             // ticks lived before death
	Seed               uint64 `json:"seed"`
	SeenCapacity       int    `json:"seen_capacity"` // distinct recent numbers remembered to tell new submissions

	VM     vm.Limits     `json:"vm"`
	Costs  vm.Costs      `json:"vm_costs"`
	Genome genome.Config `json:"genome"`
}

// DefaultConfig is the initial configuration.
var DefaultConfig = Config{
	Width:              32,
	Height:             32,
	Neighbourhood:      Moore,
	InitialPopulation:  256,
	MinPopulation:      64,
	InitialEnergy:      50_000,
	Upkeep:             50,
	ReproduceThreshold: 100_000,
	MaxAge:             1_000,
	Seed:               1,
	SeenCapacity:       1 << 20,
	VM:                 vm.Limits{Fuel: 10_000, MaxSteps: 10_000, MaxBits: 4_096, MaxSubmits: 4, MemSize: 8},
	Costs:              vm.DefaultCosts,
	Genome:             genome.DefaultConfig,
}

// maxTickEnergy bounds the energy configured to enter the world at once (all
// founders, or all immigrants of one tick) and the reproduction threshold.
// With immigration energy keeps entering every tick, so Step also stops with
// ErrCounterLimit once a counter exceeds counterLimit; at 2^40 per tick that
// takes over 4 million ticks.
const (
	maxTickEnergy = 1 << 40
	counterLimit  = 1 << 62
)

// fitsMemory bounds the memory of a full field: genomes, memory cells and the
// bits they may hold (about 1 GiB at most).
func (c Config) fitsMemory() bool {
	cells := uint64(c.Width) * uint64(c.Height)
	mem := cells * uint64(max(c.VM.MemSize, 0))
	return cells*uint64(max(c.Genome.MaxLen, 0)) <= 1<<25 && mem <= 1<<22 && mem*uint64(c.VM.MaxBits) <= 1<<33
}

// Validate checks the configuration.
func (c Config) Validate() error {
	bad := func(msg string) error { return fmt.Errorf("%w: %s", ErrInvalidConfig, msg) }
	switch {
	case c.Width < 1 || c.Height < 1 || c.Width > 4096 || c.Height > 4096:
		return bad("width and height must be in [1, 4096]")
	case c.Neighbourhood != Moore && c.Neighbourhood != VonNeumann:
		return bad("neighbourhood must be moore or von_neumann")
	case c.InitialPopulation < 1 || c.InitialPopulation > c.Width*c.Height:
		return bad("initial_population must be in [1, width*height]")
	case c.MinPopulation < 0 || c.MinPopulation > c.InitialPopulation:
		return bad("min_population must be in [0, initial_population]")
	case c.InitialEnergy < 1 || c.Upkeep < 0 || c.ReproduceThreshold < 2:
		return bad("initial_energy >= 1, upkeep >= 0, reproduce_threshold >= 2")
	case c.InitialEnergy > maxTickEnergy/int64(c.InitialPopulation) || c.ReproduceThreshold > maxTickEnergy:
		return bad("initial_energy * initial_population and reproduce_threshold must be at most 2^40")
	case c.MaxAge < 1:
		return bad("max_age must be positive")
	case c.SeenCapacity < 1 || c.SeenCapacity > 1<<22:
		return bad("seen_capacity must be in [1, 2^22]")
	case c.VM.Fuel < 1 || c.VM.MaxSteps < 1 || c.VM.MaxBits < 1 || c.VM.MaxSubmits < 0 || c.VM.MemSize < 0:
		return bad("vm limits must be positive")
	case c.VM.Fuel > 1<<32 || c.VM.MaxSteps > 1<<32 || c.VM.MaxBits > 1<<20 || c.VM.MaxSubmits > 64 || c.VM.MemSize > 1024:
		return bad("vm limits: fuel and max_steps at most 2^32, max_bits 2^20, max_submits 64, mem_size 1024")
	case c.Costs.Base > 1<<20 || c.Costs.PerWord > 1<<20:
		return bad("vm_costs must be at most 2^20")
	case !c.fitsMemory():
		return bad("field too large for the genome and memory limits: width*height*max_len <= 2^25, width*height*mem_size <= 2^22, width*height*mem_size*max_bits <= 2^33")
	}
	return c.Genome.Validate()
}

// Organism is one living program. Fields are owned by the World; callers get
// copies through Organisms and Organism.
type Organism struct {
	ID         uint64
	Parent     uint64 // 0 for founders
	Founder    uint64 // root ancestor; the organism's own ID for founders
	Generation uint64
	Born       uint64 // tick of birth
	X, Y       int
	Energy     int64
	Seed       uint64
	Records    int    // records set by this organism
	Submitted  uint64 // submissions evaluated for this organism
	Immigrant  bool   // founder added by immigration, not at tick 0
	Genome     genome.Genome
	GenomeHash string
	State      *vm.State
}

// Age is the number of ticks the organism has lived (VM runs).
func (o *Organism) Age() uint64 { return o.State.Age }

// Stats are the world counters.
type Stats struct {
	Tick          uint64 `json:"tick"`
	Population    int    `json:"population"`
	Births        uint64 `json:"births"`
	Deaths        uint64 `json:"deaths"`
	Records       uint64 `json:"records"`
	Immigrants    uint64 `json:"immigrants"`
	InitialEnergy int64  `json:"initial_energy"` // energy given to the initial founders
	Immigration   int64  `json:"immigration"`    // energy given to immigrants
	Rewards       int64  `json:"rewards"`
	Costs         int64  `json:"costs"`
	Dissipated    int64  `json:"dissipated"` // energy held by organisms when they died
	AliveEnergy   int64  `json:"alive_energy"`

	Submissions    uint64 `json:"submissions"`      // submissions evaluated (charged)
	NewNumbers     uint64 `json:"new_numbers"`      // odd numbers > 0 not among the remembered ones
	Candidates     uint64 `json:"candidates"`       // new numbers that did not descend within the evaluator budget
	MaxSubmitBits  int    `json:"max_submit_bits"`  // largest bit length of an evaluated odd number
	LastRecordTick uint64 `json:"last_record_tick"` // 0 if no record yet
}

// World is the simulation state. It is not safe for concurrent use.
type World struct {
	cfg    Config
	eval   *evaluator.Evaluator
	events EventSink
	pcg    *rand.PCG
	rng    *rand.Rand
	grid   []*Organism // row-major, len Width*Height
	alive  []*Organism // sorted by ID
	nextID uint64
	stats  Stats
	seen   *seenSet
}

// New creates a world with InitialPopulation random founders on distinct
// random cells. events may be nil.
func New(cfg Config, eval *evaluator.Evaluator, events EventSink) (*World, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if eval == nil {
		return nil, fmt.Errorf("%w: evaluator is required", ErrInvalidConfig)
	}
	if events == nil {
		events = discard{}
	}
	pcg := rand.NewPCG(cfg.Seed, 0x43414c) // "CAL"
	w := &World{
		cfg:    cfg,
		eval:   eval,
		events: events,
		pcg:    pcg,
		rng:    rand.New(pcg),
		grid:   make([]*Organism, cfg.Width*cfg.Height),
		nextID: 1,
		seen:   newSeenSet(cfg.SeenCapacity),
	}
	for _, c := range w.rng.Perm(len(w.grid))[:cfg.InitialPopulation] {
		if err := w.found(c, EventFound); err != nil {
			return nil, err
		}
	}
	w.sortAlive()
	return w, nil
}

// found places a random founder with InitialEnergy on the empty cell c and
// emits kind (EventFound or EventImmigrate).
func (w *World) found(c int, kind string) error {
	o := w.newOrganism(genome.Random(w.cfg.Genome, w.rng), w.cfg.InitialEnergy, c%w.cfg.Width, c/w.cfg.Width, nil)
	if kind == EventFound {
		w.stats.InitialEnergy += o.Energy
	} else {
		o.Immigrant = true
		w.stats.Immigrants++
		w.stats.Immigration += o.Energy
	}
	return w.events.Emit(Event{Tick: w.stats.Tick, Kind: kind, Organism: o.ID, Founder: o.ID,
		GenomeHash: o.GenomeHash, X: o.X, Y: o.Y, Energy: o.Energy})
}

// immigrate fills the population up to MinPopulation with random founders on
// random free cells (as many as there are free cells).
func (w *World) immigrate() error {
	need := w.cfg.MinPopulation - len(w.alive)
	if need <= 0 {
		return nil
	}
	free := make([]int, 0, len(w.grid)-len(w.alive))
	for i, o := range w.grid {
		if o == nil {
			free = append(free, i)
		}
	}
	for i := 0; i < need && i < len(free); i++ {
		j := i + w.rng.IntN(len(free)-i) // partial Fisher–Yates shuffle
		free[i], free[j] = free[j], free[i]
		if err := w.found(free[i], EventImmigrate); err != nil {
			return err
		}
	}
	return nil
}

func (w *World) newOrganism(g genome.Genome, energy int64, x, y int, parent *Organism) *Organism {
	o := &Organism{
		ID:         w.nextID,
		X:          x,
		Y:          y,
		Energy:     energy,
		Seed:       w.rng.Uint64(),
		Genome:     g,
		GenomeHash: g.Hash(),
		State:      vm.NewState(w.cfg.VM),
		Born:       w.stats.Tick,
	}
	w.nextID++
	if parent == nil {
		o.Founder = o.ID
	} else {
		o.Parent, o.Founder, o.Generation = parent.ID, parent.Founder, parent.Generation+1
	}
	w.grid[y*w.cfg.Width+x] = o
	w.alive = append(w.alive, o)
	return o
}

func (w *World) sortAlive() {
	sort.Slice(w.alive, func(i, j int) bool { return w.alive[i].ID < w.alive[j].ID })
}

// Step advances the world by one tick. Only organisms alive at the start of
// the tick act, in ID order; organisms born or immigrating during the tick act
// from the next one. Immigration happens after all organisms have acted. An error from the event sink or the evaluator stops the tick; the
// world is then inconsistent with its logs and should not be stepped further.
func (w *World) Step() (err error) {
	s := &w.stats
	if max(s.InitialEnergy+s.Immigration, s.Rewards, s.Costs, s.Dissipated) > counterLimit {
		return ErrCounterLimit
	}
	w.stats.Tick++
	actors := append([]*Organism(nil), w.alive...)
	dead := map[uint64]bool{}
	// Remove the dead from the alive list also when the tick stops early, so
	// that Stats, StateHash and the grid stay consistent.
	defer func() {
		if len(dead) > 0 {
			kept := w.alive[:0]
			for _, o := range w.alive {
				if !dead[o.ID] {
					kept = append(kept, o)
				}
			}
			w.alive = kept
		}
		if err == nil {
			err = w.immigrate()
		}
		w.sortAlive()
	}()
	for _, o := range actors {
		cause, err := w.live(o)
		if err != nil {
			return err
		}
		if cause != "" {
			dead[o.ID] = true
			if err := w.kill(o, cause); err != nil {
				return err
			}
			continue
		}
		if o.Energy >= w.cfg.ReproduceThreshold {
			if err := w.reproduce(o); err != nil {
				return err
			}
		}
	}
	return nil
}

// live runs one organism for one tick and returns a death cause or "".
// Submissions are evaluated in order while the organism has energy; a reward
// earned by the last affordable submission counts.
func (w *World) live(o *Organism) (string, error) {
	w.charge(o, w.cfg.Upkeep)
	if o.Energy <= 0 {
		return CauseEnergy, nil
	}
	limits := w.cfg.VM
	limits.Fuel = min(limits.Fuel, uint64(o.Energy))
	res := vm.Run(o.Genome.Code, limits, w.cfg.Costs, o.State, rand.New(rand.NewPCG(o.Seed, o.State.Age)))
	w.charge(o, int64(res.FuelUsed))

	for _, n := range res.Submissions {
		if o.Energy <= 0 {
			break // the remaining submissions cannot be paid for
		}
		out, err := w.eval.Evaluate(evaluator.Submission{N: n, Organism: w.provenance(o)})
		// The outcome is valid also on error (see evaluator.Evaluate).
		w.charge(o, int64(out.Cost))
		o.Energy += int64(out.Reward)
		w.stats.Rewards += int64(out.Reward)
		w.stats.Submissions++
		o.Submitted++
		if n.Sign() > 0 && n.Bit(0) == 1 {
			w.stats.MaxSubmitBits = max(w.stats.MaxSubmitBits, n.BitLen())
			if w.seen.add(n) {
				w.stats.NewNumbers++
				if out.Undescended {
					w.stats.Candidates++
					if e := w.events.Emit(Event{Tick: w.stats.Tick, Kind: EventCandidate, Organism: o.ID,
						Parent: o.Parent, Founder: o.Founder, Generation: o.Generation, GenomeHash: o.GenomeHash,
						X: o.X, Y: o.Y, Energy: o.Energy, Number: n.String()}); e != nil && err == nil {
						err = e
					}
				}
			}
		}
		if len(out.Records) > 0 {
			w.stats.LastRecordTick = w.stats.Tick
		}
		for _, r := range out.Records {
			o.Records++
			w.stats.Records++
			if e := w.events.Emit(recordEvent(w.stats.Tick, o, r)); e != nil && err == nil {
				err = e
			}
		}
		if err != nil {
			return "", err
		}
	}
	switch {
	case o.Energy <= 0:
		return CauseEnergy, nil
	case o.Age() >= w.cfg.MaxAge:
		return CauseAge, nil
	}
	return "", nil
}

// charge takes cost from o, or all of its energy if that is less.
func (w *World) charge(o *Organism, cost int64) {
	paid := min(cost, o.Energy)
	o.Energy -= paid
	w.stats.Costs += paid
}

func (w *World) provenance(o *Organism) ledger.Provenance {
	p := ledger.Provenance{
		OrganismID:    organismID(o.ID),
		GenomeHash:    o.GenomeHash,
		GenomeVersion: genome.FormatVersion,
		Generation:    o.Generation,
		Seed:          o.Seed,
	}
	if o.Parent != 0 {
		p.Parents = []string{organismID(o.Parent)}
	}
	return p
}

func organismID(id uint64) string { return fmt.Sprintf("o%d", id) }

func (w *World) kill(o *Organism, cause string) error {
	w.grid[o.Y*w.cfg.Width+o.X] = nil
	w.stats.Deaths++
	w.stats.Dissipated += o.Energy
	return w.events.Emit(Event{Tick: w.stats.Tick, Kind: EventDeath, Organism: o.ID, Parent: o.Parent,
		Founder: o.Founder, Generation: o.Generation, GenomeHash: o.GenomeHash, X: o.X, Y: o.Y,
		Energy: o.Energy, Age: o.Age(), Cause: cause})
}

// neighbours returns the cells around (x, y) on the torus in a fixed order.
func (w *World) neighbours(x, y int) [][2]int {
	offs := [][2]int{{0, -1}, {1, 0}, {0, 1}, {-1, 0}}
	if w.cfg.Neighbourhood == Moore {
		offs = append(offs, [2]int{1, -1}, [2]int{1, 1}, [2]int{-1, 1}, [2]int{-1, -1})
	}
	out := make([][2]int, 0, len(offs))
	for _, d := range offs {
		nx := (x + d[0] + w.cfg.Width) % w.cfg.Width
		ny := (y + d[1] + w.cfg.Height) % w.cfg.Height
		c := [2]int{nx, ny}
		if (nx == x && ny == y) || slices.Contains(out, c) {
			continue // fields 1 or 2 cells wide or high wrap onto the same cells
		}
		out = append(out, c)
	}
	return out
}

// reproduce places a mutated child in a random empty neighbouring cell and
// gives it half of the parent's energy. Without an empty cell nothing happens.
func (w *World) reproduce(p *Organism) error {
	var free [][2]int
	for _, c := range w.neighbours(p.X, p.Y) {
		if w.grid[c[1]*w.cfg.Width+c[0]] == nil {
			free = append(free, c)
		}
	}
	if len(free) == 0 {
		return nil
	}
	cell := free[w.rng.IntN(len(free))]
	g, muts := genome.Mutate(p.Genome, w.cfg.Genome, w.rng)
	share := p.Energy / 2
	p.Energy -= share
	c := w.newOrganism(g, share, cell[0], cell[1], p)
	w.stats.Births++
	return w.events.Emit(Event{Tick: w.stats.Tick, Kind: EventBirth, Organism: c.ID, Parent: p.ID,
		Founder: c.Founder, Generation: c.Generation, GenomeHash: c.GenomeHash, X: c.X, Y: c.Y,
		Energy: c.Energy, Mutations: muts})
}

// Stats returns the world counters.
func (w *World) Stats() Stats {
	s := w.stats
	s.Population = len(w.alive)
	for _, o := range w.alive {
		s.AliveEnergy += o.Energy
	}
	return s
}

// Config returns the world configuration.
func (w *World) Config() Config { return w.cfg }

// Organisms returns copies of the living organisms in ID order. Genome code
// and VM state are shared and must not be modified.
func (w *World) Organisms() []Organism {
	out := make([]Organism, len(w.alive))
	for i, o := range w.alive {
		out[i] = *o
	}
	return out
}

// At returns a copy of the organism at (x, y), if any.
func (w *World) At(x, y int) (Organism, bool) {
	if x < 0 || y < 0 || x >= w.cfg.Width || y >= w.cfg.Height {
		return Organism{}, false
	}
	o := w.grid[y*w.cfg.Width+x]
	if o == nil {
		return Organism{}, false
	}
	return *o, true
}

// StateHash returns a SHA-256 over the world state: the world random
// generator, counters, the next ID and every organism (position, energy,
// genome, VM memory). The evaluator's niche records are not included; they
// follow from the discovery ledger. Equal hashes with equal evaluator state
// mean equal futures.
func (w *World) StateHash() string {
	h := sha256.New()
	rngState, _ := w.pcg.MarshalBinary()
	h.Write(rngState)
	put := func(v uint64) { binary.Write(h, binary.LittleEndian, v) }
	s := w.Stats()
	for _, v := range []int64{int64(s.Tick), int64(s.Births), int64(s.Deaths), int64(s.Records), s.Rewards, s.Costs, s.Dissipated, int64(w.nextID),
		int64(s.Immigrants), s.Immigration, int64(s.Submissions), int64(s.NewNumbers), int64(s.Candidates),
		int64(s.MaxSubmitBits), int64(s.LastRecordTick), int64(w.seen.digest), int64(len(w.seen.ring)), int64(w.seen.next)} {
		put(uint64(v))
	}
	for _, o := range w.alive {
		for _, v := range []uint64{o.ID, o.Parent, o.Founder, o.Generation, o.Born, uint64(o.X), uint64(o.Y),
			uint64(o.Energy), o.Seed, o.State.Age, uint64(o.Records), o.Submitted, boolBit(o.Immigrant)} {
			put(v)
		}
		h.Write(o.Genome.Encode())
		for _, m := range o.State.Mem {
			h.Write(signedBytes(m))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func boolBit(b bool) uint64 {
	if b {
		return 1
	}
	return 0
}

func signedBytes(x *big.Int) []byte {
	b := x.Bytes()
	sign := byte(0)
	if x.Sign() < 0 {
		sign = 1
	}
	out := binary.LittleEndian.AppendUint32([]byte{sign}, uint32(len(b)))
	return append(out, b...)
}
