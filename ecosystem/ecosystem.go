// Package ecosystem runs the CAL world (docs/ARCH.md 12.6, 14.5, 17.1, 28.0):
// a population of at most Slots organisms. A slot is only a place in the
// population; it has no geometry and does not affect life (a field drawn from
// slot numbers is a projection).
//
// A tick has two phases (ARCH 12.6, item 1). In the execution phase every
// organism pays upkeep and runs its genome in the VM, where it may request
// task instances and answer them (correctness is checked at once); a run
// depends only on the organism's own state and the state of the world at the
// start of the tick, so the order of runs does not matter. In the commit
// phase, in ID order, the task pool of the tick is shared among the correct
// answers, submissions are judged by the evaluator (the submitter pays for
// evaluation, records are discovery rewards; equal records go to the smaller
// ID), then the dead are removed, then organisms at the reproduction threshold
// give birth on a random free slot, energy above the cap dissipates and, every
// level_window ticks, task levels open. Organisms born during a tick act from
// the next one. Immigration (only for tests, MinPopulation 0 by default) comes
// last.
//
// The world is deterministic: the same configuration, seed and evaluator
// state give the same sequence of states. Energy is conserved by accounting:
//
//	alive energy = initial energy + immigration + rewards + pool paid − costs − energy of the dead − overflow
//
// where costs = compute + upkeep + memory + verify + request + reproduction. Energy
// never goes below zero: a charge larger than the remaining energy takes what
// is left, and costs count only energy actually paid.
package ecosystem

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"math/big"
	"math/rand/v2"
	"slices"
	"sort"

	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/ledger"
	"github.com/andysu/collatz-game/tasks"
	"github.com/andysu/collatz-game/vm"
)

// ErrInvalidConfig is returned for inconsistent configuration.
var ErrInvalidConfig = errors.New("ecosystem: invalid config")

// ErrCounterLimit is returned by Step when an energy counter has grown so
// large that further ticks could overflow it.
var ErrCounterLimit = errors.New("ecosystem: energy counter limit reached")

// Config holds the world parameters. Energy is in VM fuel units (ARCH 14.5,
// item 1). The economic values are starting points to be calibrated.
type Config struct {
	Slots              int     `json:"slots"` // places in the population
	InitialPopulation  int     `json:"initial_population"`
	MinPopulation      int     `json:"min_population"`      // immigrants keep at least this many alive; 0 disables (tests only)
	InitialEnergy      int64   `json:"initial_energy"`      // energy of each founder
	Upkeep             int64   `json:"upkeep"`              // base charge every tick
	GenomeUpkeep       int64   `json:"genome_upkeep"`       // charge every tick per genome instruction
	MemoryUpkeep       int64   `json:"memory_upkeep"`       // charge every tick per 64 bits held in persistent memory (total rounded up)
	ReproduceThreshold int64   `json:"reproduce_threshold"` // energy needed to give birth
	BirthCost          int64   `json:"birth_cost"`          // fixed price of a birth
	CopyCost           int64   `json:"copy_cost"`           // price of a birth per instruction of the parent's genome
	ChildShare         float64 `json:"child_share"`         // share of the parent's energy left after the price that goes to the child
	EnergyCap          int64   `json:"energy_cap"`          // energy above energy_cap × reproduce_threshold dissipates
	MaxAge             uint64  `json:"max_age"`             // ticks lived before death
	Seed               uint64  `json:"seed"`
	SeenCapacity       int     `json:"seen_capacity"` // distinct recent numbers remembered to tell new submissions

	VM     vm.Limits     `json:"vm"`
	Costs  vm.Costs      `json:"vm_costs"`
	Genome genome.Config `json:"genome"`
	Tasks  TasksConfig   `json:"tasks"`
}

// DefaultConfig is the initial configuration.
var DefaultConfig = Config{
	Slots:              1024,
	InitialPopulation:  256,
	MinPopulation:      0,
	InitialEnergy:      50_000,
	Upkeep:             50,
	GenomeUpkeep:       1,
	MemoryUpkeep:       1,
	ReproduceThreshold: 100_000,
	BirthCost:          1_000,
	CopyCost:           10,
	ChildShare:         0.5,
	EnergyCap:          4,
	MaxAge:             1_000,
	Seed:               1,
	SeenCapacity:       1 << 20,
	VM:                 vm.Limits{Fuel: 10_000, MaxSteps: 10_000, MaxBits: 4_096, MaxSubmits: 4, MemSize: 8},
	Costs:              vm.DefaultCosts,
	Genome:             genome.DefaultConfig,
	Tasks:              DefaultTasks,
}

// maxTickEnergy bounds the energy configured to enter the world at once (all
// founders, or all immigrants of one tick) and the reproduction threshold.
// Step also stops with ErrCounterLimit once a counter exceeds counterLimit.
const (
	maxTickEnergy = 1 << 40
	counterLimit  = 1 << 62
	maxSlots      = 1 << 20
	maxPrice      = 1 << 20 // bound of every per-unit price
	maxEnergyCap  = 64
)

// fitsMemory bounds the memory of a full population: genomes, memory cells
// and the bits they may hold (about 1 GiB at most).
func (c Config) fitsMemory() bool {
	slots := uint64(c.Slots)
	mem := slots * uint64(max(c.VM.MemSize, 0))
	return slots*uint64(max(c.Genome.MaxSize(), 0)) <= 1<<25 && mem <= 1<<22 && mem*uint64(c.VM.MaxBits) <= 1<<33
}

// Validate checks the configuration.
func (c Config) Validate() error {
	bad := func(msg string) error { return fmt.Errorf("%w: %s", ErrInvalidConfig, msg) }
	switch {
	case c.Slots < 1 || c.Slots > maxSlots:
		return bad("slots must be in [1, 2^20]")
	case c.InitialPopulation < 1 || c.InitialPopulation > c.Slots:
		return bad("initial_population must be in [1, slots]")
	case c.MinPopulation < 0 || c.MinPopulation > c.InitialPopulation:
		return bad("min_population must be in [0, initial_population]")
	case c.InitialEnergy < 1 || c.ReproduceThreshold < 2:
		return bad("initial_energy >= 1, reproduce_threshold >= 2")
	case c.InitialEnergy > maxTickEnergy/int64(c.InitialPopulation) || c.ReproduceThreshold > maxTickEnergy:
		return bad("initial_energy * initial_population and reproduce_threshold must be at most 2^40")
	case !inRange(c.Upkeep) || !inRange(c.GenomeUpkeep) || !inRange(c.MemoryUpkeep) || !inRange(c.BirthCost) || !inRange(c.CopyCost):
		return bad("upkeep, genome_upkeep, memory_upkeep, birth_cost and copy_cost must be in [0, 2^20]")
	case !(c.ChildShare > 0 && c.ChildShare < 1):
		return bad("child_share must be in (0, 1)")
	case c.EnergyCap < 1 || c.EnergyCap > maxEnergyCap:
		return bad("energy_cap must be in [1, 64]")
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
		return bad("population too large for the genome and memory limits: slots*max_len <= 2^25, slots*mem_size <= 2^22, slots*mem_size*max_bits <= 2^33")
	}
	if err := c.Genome.Validate(); err != nil {
		return err
	}
	if err := c.Tasks.validate(c.VM.MaxBits); err != nil {
		return err
	}
	// The parent pays the price and keeps at least 1, the child gets at least 1.
	if c.BirthCost+c.CopyCost*int64(c.Genome.MaxSize()) > c.ReproduceThreshold-2 {
		return bad("birth_cost + copy_cost * the largest genome length (genome.max_len; 1024 nodes for format 2) must be at most reproduce_threshold - 2")
	}
	if c.Genome.Version() == 2 {
		switch v := c.VM; {
		case v.MaxDepth < 0 || v.MaxDepth > 1<<10:
			return bad("vm.max_depth must be in [0, 2^10] (0: 64)")
		case v.MaxVecLen != 0 && (v.MaxVecLen < 3 || v.MaxVecLen > 1<<16):
			return bad("vm.max_vec_len must be 0 (1024) or in [3, 2^16]: task gives a Vec of 3")
		case v.HeapWords != 0 && (v.HeapWords < 3 || v.HeapWords > 1<<26):
			return bad("vm.heap_words must be 0 (65536) or in [3, 2^26]: a task Vec takes 3 words")
		}
	} else if c.VM.MaxDepth != 0 || c.VM.MaxVecLen != 0 || c.VM.HeapWords != 0 {
		return bad("vm.max_depth, vm.max_vec_len and vm.heap_words are limits of genome format 2")
	}
	return nil
}

func inRange(v int64) bool { return v >= 0 && v <= maxPrice }

// Organism is one living program. Fields are owned by the World; callers get
// copies through Organisms and Organism.
type Organism struct {
	ID         uint64
	Parent     uint64 // 0 for founders
	Founder    uint64 // root ancestor; the organism's own ID for founders
	Generation uint64
	Born       uint64 // tick of birth
	Slot       int    // place in the population
	Energy     int64
	Seed       uint64
	Records    int    // records set by this organism
	Submitted  uint64 // submissions evaluated for this organism
	Earned     int64  // rewards received over the life
	Children   uint64 // births given
	Failed     uint64 // format 2: births that failed after all mutation attempts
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
	Rewards       int64  `json:"rewards"`        // discovery rewards: records and P1 certificates
	PoolPaid      int64  `json:"pool_paid"`      // task pool shares paid
	Costs         int64  `json:"costs"`          // sum of the six cost components below
	Dissipated    int64  `json:"dissipated"`     // energy held by organisms when they died
	Overflow      int64  `json:"overflow"`       // energy above the cap, dissipated
	AliveEnergy   int64  `json:"alive_energy"`

	ComputeCosts      int64 `json:"compute_costs"`      // VM fuel
	UpkeepCosts       int64 `json:"upkeep_costs"`       // base upkeep and genome length
	MemoryCosts       int64 `json:"memory_costs"`       // persistent memory
	VerifyCosts       int64 `json:"verify_costs"`       // evaluation of submissions and verification of answers
	RequestCosts      int64 `json:"request_costs"`      // task requests
	ReproductionCosts int64 `json:"reproduction_costs"` // birth and copy prices

	FailedBirths uint64 `json:"failed_births"` // births at the threshold prevented by a full population
	AgeDeaths    uint64 `json:"age_deaths"`    // deaths at MaxAge; the rest of Deaths ran out of energy

	Mutations *MutationStats `json:"mutations,omitempty"` // format 2 only

	Tasks TaskStats `json:"tasks"` // per family

	Submissions    uint64 `json:"submissions"`      // submissions evaluated (charged)
	NewNumbers     uint64 `json:"new_numbers"`      // odd numbers > 0 not among the remembered ones
	Candidates     uint64 `json:"candidates"`       // new numbers that did not descend within the evaluator budget
	MaxSubmitBits  int    `json:"max_submit_bits"`  // largest bit length of an evaluated odd number
	LastRecordTick uint64 `json:"last_record_tick"` // 0 if no record yet
}

// MutationStats counts the genetic operators of a format 2 world (ARCH
// 11.7, items 3 and 5).
type MutationStats struct {
	Kinds    map[string]uint64 `json:"kinds"`    // applied mutations by kind
	Classes  [4]uint64         `json:"classes"`  // applied mutations by class 1–4
	Attempts uint64            `json:"attempts"` // mutation attempts of births
	Retries  uint64            `json:"retries"`  // attempts after a failed one
	Invalid  uint64            `json:"invalid"`  // births failed after all attempts (ARCH 17.1, item 7)
}

// Sub returns m − p (p may be nil: zero); nil if m is nil.
func (m *MutationStats) Sub(p *MutationStats) *MutationStats {
	if m == nil {
		return nil
	}
	d := m.clone()
	if p == nil {
		return d
	}
	for k, v := range p.Kinds {
		if d.Kinds[k] -= v; d.Kinds[k] == 0 {
			delete(d.Kinds, k)
		}
	}
	for i := range d.Classes {
		d.Classes[i] -= p.Classes[i]
	}
	d.Attempts, d.Retries, d.Invalid = m.Attempts-p.Attempts, m.Retries-p.Retries, m.Invalid-p.Invalid
	return d
}

func (m *MutationStats) clone() *MutationStats {
	if m == nil {
		return nil
	}
	c := *m
	c.Kinds = maps.Clone(m.Kinds)
	if c.Kinds == nil {
		c.Kinds = map[string]uint64{}
	}
	return &c
}

// World is the simulation state. It is not safe for concurrent use.
type World struct {
	cfg    Config
	eval   *evaluator.Evaluator
	events EventSink
	pcg    *rand.PCG
	rng    *rand.Rand
	slots  []*Organism // len Slots; nil for a free slot
	free   []int       // free slots; the order is part of the state
	alive  []*Organism // sorted by ID
	nextID uint64
	// nextModule is the counter of module ids of format 2 (ARCH 11.6, item 6).
	nextModule uint64
	stats      Stats
	seen       *seenSet
	levels     [tasks.NumIDs]levelState
	// answered holds the most recent paid task instances; certified the
	// archive of P1 classes.
	answered  answeredSet
	certified certifiedSet

	permuteRuns *rand.Rand // tests only: run the execution phase in a random order
}

// New creates a world with InitialPopulation random founders on distinct
// random slots. events may be nil.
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
		slots:  make([]*Organism, cfg.Slots),
		nextID: 1,

		nextModule: 1,
		seen:       newSeenSet(cfg.SeenCapacity),

		answered: newAnsweredSet(cfg.Tasks.AnsweredCapacity),
	}
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		if cfg.Tasks.Weights.Of(id) > 0 {
			w.levels[id].open = 1
		}
	}
	if cfg.Genome.Version() == 2 {
		w.stats.Mutations = &MutationStats{Kinds: map[string]uint64{}}
	}
	for _, c := range w.rng.Perm(len(w.slots))[:cfg.InitialPopulation] {
		if err := w.found(c, EventFound); err != nil {
			return nil, err
		}
	}
	for i, o := range w.slots {
		if o == nil {
			w.free = append(w.free, i)
		}
	}
	w.sortAlive()
	return w, nil
}

// found places a random founder with InitialEnergy on the free slot c (not
// in the free list) and emits kind (EventFound or EventImmigrate).
func (w *World) found(c int, kind string) error {
	var g genome.Genome
	if w.cfg.Genome.Version() == 2 {
		g, w.nextModule = genome.RandomV2(w.cfg.Genome, w.rng, w.nextModule)
	} else {
		g = genome.Random(w.cfg.Genome, w.rng)
	}
	o := w.newOrganism(g, w.cfg.InitialEnergy, c, w.rng.Uint64(), nil)
	if kind == EventFound {
		w.stats.InitialEnergy += o.Energy
	} else {
		o.Immigrant = true
		w.stats.Immigrants++
		w.stats.Immigration += o.Energy
	}
	return w.events.Emit(Event{Tick: w.stats.Tick, Kind: kind, Organism: o.ID, Founder: o.ID,
		GenomeHash: o.GenomeHash, Slot: o.Slot, Energy: o.Energy, Genome: o.Genome})
}

// immigrate fills the population up to MinPopulation with random founders on
// random free slots (as many as there are free slots).
func (w *World) immigrate() error {
	for need := w.cfg.MinPopulation - len(w.alive); need > 0; need-- {
		c, ok := w.takeFree()
		if !ok {
			return nil
		}
		if err := w.found(c, EventImmigrate); err != nil {
			return err
		}
	}
	return nil
}

// takeFree removes a random slot from the free list.
func (w *World) takeFree() (int, bool) {
	n := len(w.free)
	if n == 0 {
		return 0, false
	}
	i := w.rng.IntN(n)
	c := w.free[i]
	w.free[i] = w.free[n-1]
	w.free = w.free[:n-1]
	return c, true
}

func (w *World) newOrganism(g genome.Genome, energy int64, slot int, seed uint64, parent *Organism) *Organism {
	o := &Organism{
		ID:         w.nextID,
		Slot:       slot,
		Energy:     energy,
		Seed:       seed,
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
	w.slots[slot] = o
	w.alive = append(w.alive, o)
	return o
}

func (w *World) sortAlive() {
	sort.Slice(w.alive, func(i, j int) bool { return w.alive[i].ID < w.alive[j].ID })
}

// Step advances the world by one tick in two phases (see the package
// documentation). Only organisms alive at the start of the tick act. An error
// from the event sink or the evaluator stops the tick; the world is then
// inconsistent with its logs and should not be stepped further.
func (w *World) Step() (err error) {
	s := &w.stats
	if max(s.InitialEnergy+s.Immigration, s.Rewards, s.PoolPaid, s.Costs, s.Dissipated, s.Overflow) > counterLimit {
		return ErrCounterLimit
	}
	s.Tick++
	actors := append([]*Organism(nil), w.alive...)
	dead := map[uint64]bool{}
	// Remove the dead from the alive list also when the tick stops early, so
	// that Stats, StateHash and the slots stay consistent.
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

	// Execution phase: each run uses only the organism's own state.
	subs := make([][]*big.Int, len(actors))
	envs := make([]*taskEnv, len(actors))
	order := make([]int, len(actors))
	for i := range order {
		order[i] = i
	}
	if w.permuteRuns != nil {
		w.permuteRuns.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
	}
	for _, i := range order {
		subs[i], envs[i] = w.run(actors[i])
	}
	// Commit phase, in ID order: task pool, judgement, deaths, births, energy
	// cap, levels.
	for _, e := range envs {
		for id := tasks.ID(1); id < tasks.NumIDs; id++ {
			a, r := s.Tasks.Of(id), e.stats.Of(id)
			a.Requests += r.Requests
			a.Issued += r.Issued
			a.Correct += r.Correct
			a.Wrong += r.Wrong
			a.Known += r.Known
			w.levels[id].attempts += e.top[id].attempts
			w.levels[id].correct += e.top[id].correct
		}
	}
	if err := w.payPool(envs); err != nil {
		return err
	}
	for i, o := range actors {
		if err := w.judge(o, subs[i]); err != nil {
			return err
		}
	}
	for _, o := range actors {
		cause := ""
		switch {
		case o.Energy <= 0:
			cause = CauseEnergy
		case o.Age() >= w.cfg.MaxAge:
			cause = CauseAge
		}
		if cause != "" {
			dead[o.ID] = true
			if err := w.kill(o, cause); err != nil {
				return err
			}
		}
	}
	for _, o := range actors {
		if !dead[o.ID] && o.Energy >= w.cfg.ReproduceThreshold {
			if err := w.reproduce(o); err != nil {
				return err
			}
		}
	}
	limit := w.cfg.EnergyCap * w.cfg.ReproduceThreshold
	for _, o := range w.alive { // still holds this tick's dead; their energy is already dissipated
		if !dead[o.ID] && o.Energy > limit {
			s.Overflow += o.Energy - limit
			o.Energy = limit
		}
	}
	if s.Tick%w.cfg.Tasks.LevelWindow == 0 {
		return w.updateLevels()
	}
	return nil
}

// run is the execution phase of one organism: upkeep, then one VM run with
// fuel limited by the remaining energy. It returns the submissions and the
// task results of the run. Task request and verification prices are paid as
// fuel and counted as request and verify costs.
func (w *World) run(o *Organism) ([]*big.Int, *taskEnv) {
	s := &w.stats
	env := &taskEnv{w: w, o: o, energy: big.NewInt(o.Energy)}
	w.charge(o, w.cfg.Upkeep+w.cfg.GenomeUpkeep*int64(o.Genome.Len()), &s.UpkeepCosts)
	w.charge(o, (w.cfg.MemoryUpkeep*memoryBits(o.State)+63)/64, &s.MemoryCosts)
	if o.Energy <= 0 {
		return nil, env
	}
	limits := w.cfg.VM
	limits.Fuel = min(limits.Fuel, uint64(o.Energy))
	res := o.Genome.Run(limits, w.cfg.Costs, o.State, rand.New(rand.NewPCG(o.Seed, o.State.Age)), env)
	w.charge(o, int64(env.spentRequest), &s.RequestCosts)
	w.charge(o, int64(env.spentVerify), &s.VerifyCosts)
	w.charge(o, int64(res.FuelUsed-env.spentRequest-env.spentVerify), &s.ComputeCosts)
	return res.Submissions, env
}

// memoryBits is the number of bits held in persistent memory (ARCH 14.5,
// item 10: the charge is proportional to them).
func memoryBits(st *vm.State) int64 {
	n := int64(0)
	for _, m := range st.Mem {
		n += int64(m.BitLen())
	}
	return n
}

// judge evaluates the submissions of o in order while it has energy; a reward
// earned by the last affordable submission counts.
func (w *World) judge(o *Organism, subs []*big.Int) error {
	for _, n := range subs {
		if o.Energy <= 0 {
			break // the remaining submissions cannot be paid for
		}
		out, err := w.eval.Evaluate(evaluator.Submission{N: n, Organism: w.provenance(o)})
		// The outcome is valid also on error (see evaluator.Evaluate).
		w.charge(o, int64(out.Cost), &w.stats.VerifyCosts)
		o.Energy += int64(out.Reward)
		o.Earned += int64(out.Reward)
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
						Slot: o.Slot, Energy: o.Energy, Number: n.String()}); e != nil && err == nil {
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
			return err
		}
	}
	return nil
}

// charge takes cost from o, or all of its energy if that is less, and adds
// the amount paid to Costs and to the component *part.
func (w *World) charge(o *Organism, cost int64, part *int64) {
	paid := min(cost, o.Energy)
	o.Energy -= paid
	w.stats.Costs += paid
	*part += paid
}

func (w *World) provenance(o *Organism) ledger.Provenance {
	p := ledger.Provenance{
		OrganismID:    organismID(o.ID),
		GenomeHash:    o.GenomeHash,
		GenomeVersion: uint64(o.Genome.Format()),
		Generation:    o.Generation,
		Seed:          o.Seed,
	}
	if o.Parent != 0 {
		p.Parents = []string{organismID(o.Parent)}
	}
	return p
}

func organismID(id uint64) string { return fmt.Sprintf("o%d", id) }

// kill frees the slot and emits the death event with the summary of the life
// (ARCH 17.1, item 3).
func (w *World) kill(o *Organism, cause string) error {
	w.slots[o.Slot] = nil
	w.free = append(w.free, o.Slot)
	w.stats.Deaths++
	if cause == CauseAge {
		w.stats.AgeDeaths++
	}
	w.stats.Dissipated += o.Energy
	return w.events.Emit(Event{Tick: w.stats.Tick, Kind: EventDeath, Organism: o.ID, Parent: o.Parent,
		Founder: o.Founder, Generation: o.Generation, GenomeHash: o.GenomeHash, Slot: o.Slot,
		Energy: o.Energy, Age: o.Age(), Cause: cause, Life: &Life{Records: o.Records,
			Submitted: o.Submitted, Earned: o.Earned, Children: o.Children, Born: o.Born}})
}

// reproduce gives birth on a random free slot (ARCH 17.1, items 4–8). The
// parent pays the birth price and the copy price per instruction, and the
// child gets ChildShare of what is left. Without a free slot nothing is paid.
// The mutation stream depends only on the world seed, the parent's ID and its
// birth number (ARCH 11.7, item 6).
func (w *World) reproduce(p *Organism) error {
	if w.cfg.Genome.Version() == 2 {
		return w.reproduceV2(p)
	}
	slot, ok := w.takeFree()
	if !ok {
		w.stats.FailedBirths++
		return nil
	}
	w.charge(p, w.cfg.BirthCost+w.cfg.CopyCost*int64(len(p.Genome.Code)), &w.stats.ReproductionCosts)
	rng := rand.New(birthSource(w.cfg.Seed, p.ID, p.Children))
	g, muts := genome.Mutate(p.Genome, w.cfg.Genome, rng)
	// Validate keeps the price at most threshold - 2, so p keeps at least 2.
	share := min(max(int64(float64(p.Energy)*w.cfg.ChildShare), 1), p.Energy-1)
	p.Energy -= share
	p.Children++
	c := w.newOrganism(g, share, slot, rng.Uint64(), p)
	w.stats.Births++
	return w.events.Emit(Event{Tick: w.stats.Tick, Kind: EventBirth, Organism: c.ID, Parent: p.ID,
		Founder: c.Founder, Generation: c.Generation, GenomeHash: c.GenomeHash, Slot: c.Slot,
		Energy: c.Energy, Mutations: muts, Genome: c.Genome})
}

// reproduceV2 is reproduce for format 2 (ARCH 17.1, item 7). Without a
// free slot nothing is paid. The parent pays the price once; the child is
// mutated with up to 1 + retries attempts, attempt a from its own stream. If
// every attempt breaks a limit, no child is born and a birth_failed event
// gives the reason. The birth number of the streams counts the failed
// births too, so that the next birth of the parent draws anew.
func (w *World) reproduceV2(p *Organism) error {
	if len(w.free) == 0 {
		w.stats.FailedBirths++
		return nil
	}
	w.charge(p, w.cfg.BirthCost+w.cfg.CopyCost*int64(p.Genome.Len()), &w.stats.ReproductionCosts)
	n := p.Children + p.Failed
	var rng *rand.Rand
	g, b, err := genome.MutateV2(p.Genome, w.cfg.Genome, w.nextModule, func(a int) *rand.Rand {
		rng = rand.New(attemptSource(w.cfg.Seed, p.ID, n, a))
		return rng
	})
	ms := w.stats.Mutations
	ms.Attempts += uint64(b.Attempts)
	ms.Retries += uint64(max(b.Attempts-1, 0))
	if err != nil {
		ms.Invalid++
		p.Failed++
		return w.events.Emit(Event{Tick: w.stats.Tick, Kind: EventBirthFailed, Organism: p.ID, Parent: p.Parent,
			Founder: p.Founder, Generation: p.Generation, GenomeHash: p.GenomeHash, Slot: p.Slot, Energy: p.Energy,
			Cause: err.Error(), Attempts: b.Attempts})
	}
	w.nextModule = b.NextID
	for _, m := range b.Mutations {
		ms.Kinds[m.Kind]++
		ms.Classes[m.Class-1]++
	}
	slot, _ := w.takeFree()
	share := min(max(int64(float64(p.Energy)*w.cfg.ChildShare), 1), p.Energy-1)
	p.Energy -= share
	p.Children++
	c := w.newOrganism(g, share, slot, rng.Uint64(), p)
	w.stats.Births++
	return w.events.Emit(Event{Tick: w.stats.Tick, Kind: EventBirth, Organism: c.ID, Parent: p.ID,
		Founder: c.Founder, Generation: c.Generation, GenomeHash: c.GenomeHash, Slot: c.Slot,
		Energy: c.Energy, ModuleMutations: b.Mutations, Attempts: b.Attempts, Genome: c.Genome})
}

// attemptSource returns the random source of mutation attempt a of the
// birth number n of parent id: the birth source for the first attempt.
func attemptSource(seed, id, n uint64, a int) *rand.PCG {
	if a == 0 {
		return birthSource(seed, id, n)
	}
	var b [40]byte
	copy(b[:8], "CALretry")
	binary.LittleEndian.PutUint64(b[8:], seed)
	binary.LittleEndian.PutUint64(b[16:], id)
	binary.LittleEndian.PutUint64(b[24:], n)
	binary.LittleEndian.PutUint64(b[32:], uint64(a))
	h := sha256.Sum256(b[:])
	return rand.NewPCG(binary.LittleEndian.Uint64(h[:8]), binary.LittleEndian.Uint64(h[8:16]))
}

// birthSource returns the random source of the birth number n of parent id.
func birthSource(seed, id, n uint64) *rand.PCG {
	var b [32]byte
	copy(b[:8], "CALbirth")
	binary.LittleEndian.PutUint64(b[8:], seed)
	binary.LittleEndian.PutUint64(b[16:], id)
	binary.LittleEndian.PutUint64(b[24:], n)
	h := sha256.Sum256(b[:])
	return rand.NewPCG(binary.LittleEndian.Uint64(h[:8]), binary.LittleEndian.Uint64(h[8:16]))
}

// Stats returns the world counters.
func (w *World) Stats() Stats {
	s := w.stats
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		s.Tasks.Of(id).Level = w.levels[id].open
	}
	s.Population = len(w.alive)
	for _, o := range w.alive {
		s.AliveEnergy += o.Energy
	}
	s.Mutations = s.Mutations.clone()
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

// At returns a copy of the organism in slot, if any.
func (w *World) At(slot int) (Organism, bool) {
	if slot < 0 || slot >= len(w.slots) {
		return Organism{}, false
	}
	o := w.slots[slot]
	if o == nil {
		return Organism{}, false
	}
	return *o, true
}

// StateHash returns a SHA-256 over the world state: the world random
// generator, counters, the next ID, the free slot list and every organism
// (slot, energy, genome, VM memory). The evaluator's niche records are not included; they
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
		int64(s.MaxSubmitBits), int64(s.LastRecordTick), int64(w.seen.digest), int64(len(w.seen.ring)), int64(w.seen.next),
		s.Overflow, s.ComputeCosts, s.UpkeepCosts, s.MemoryCosts, s.VerifyCosts, s.ReproductionCosts,
		int64(s.FailedBirths), int64(s.AgeDeaths), int64(len(w.free)), s.PoolPaid, s.RequestCosts,
		int64(len(w.answered.ring)), int64(w.answered.next), int64(len(w.certified.keys))} {
		put(uint64(v))
	}
	if m := s.Mutations; m != nil { // format 2 only: the hash of a format 1 world does not change
		for _, v := range []uint64{w.nextModule, m.Attempts, m.Retries, m.Invalid, m.Classes[0], m.Classes[1], m.Classes[2], m.Classes[3]} {
			put(v)
		}
		for _, k := range slices.Sorted(maps.Keys(m.Kinds)) {
			h.Write([]byte(k))
			put(m.Kinds[k])
		}
		for _, o := range w.alive {
			put(o.Failed)
		}
	}
	h.Write(w.answered.digest[:])
	h.Write(w.certified.digest[:])
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		f, l := s.Tasks.Of(id), w.levels[id]
		for _, v := range []uint64{uint64(f.Level), f.Requests, f.Issued, f.Correct, f.Wrong, f.Known, f.Rewarded, uint64(f.Paid),
			uint64(l.open), l.attempts, l.correct} {
			put(v)
		}
	}
	for _, c := range w.free {
		put(uint64(c))
	}
	for _, o := range w.alive {
		for _, v := range []uint64{o.ID, o.Parent, o.Founder, o.Generation, o.Born, uint64(o.Slot),
			uint64(o.Energy), o.Seed, o.State.Age, uint64(o.Records), o.Submitted, uint64(o.Earned), o.Children,
			boolBit(o.Immigrant)} {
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
