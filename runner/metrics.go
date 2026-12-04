package runner

import (
	"encoding/hex"
	"encoding/json"

	"github.com/andysu/collatz-game/ecosystem"
)

// Metrics is one line of metrics.jsonl: the state of the process at a tick
// (HANDOFF.md, section 10). It is written at tick 0, every MetricsEvery
// ticks, at every snapshot and when the run stops, so that the course of a
// run can be followed also when it sets no records.
type Metrics struct {
	Tick            uint64 `json:"tick"`
	Population      int    `json:"population"`
	Families        int    `json:"families"`         // distinct founders of the living organisms
	MaxGeneration   uint64 `json:"max_generation"`   // among the living
	FoundersAlive   int    `json:"founders_alive"`   // living organisms of generation 0 (initial and immigrants)
	ImmigrantsAlive int    `json:"immigrants_alive"` // living immigrants (generation 0)
	SubmittersAlive int    `json:"submitters_alive"` // living organisms with at least one evaluated submission
	AliveEnergy     int64  `json:"alive_energy"`

	Records          uint64 `json:"records"` // since the start of the run
	Niches           int    `json:"niches"`
	Candidates       uint64 `json:"candidates"`         // since the start of the run
	MaxSubmitBits    int    `json:"max_submit_bits"`    // since the start of the run
	TicksSinceRecord uint64 `json:"ticks_since_record"` // since the start if there is no record yet

	Tasks ecosystem.TaskStats `json:"tasks"` // per family since the start of the run, with the open level

	// Mutations: format 2 only, since the start of the run. The share of
	// retries is retries/attempts, of failed births invalid/(births+invalid).
	Mutations *ecosystem.MutationStats `json:"mutations,omitempty"`

	Window Window `json:"window"`
}

// Window counts what happened since the previous metrics line.
type Window struct {
	Ticks       uint64 `json:"ticks"`
	Births      uint64 `json:"births"`
	Deaths      uint64 `json:"deaths"`
	Immigrants  uint64 `json:"immigrants"`
	Submissions uint64 `json:"submissions"`
	NewNumbers  uint64 `json:"new_numbers"`
	Candidates  uint64 `json:"candidates"`
	Records     uint64 `json:"records"`
	Rewards     int64  `json:"rewards"`   // discovery rewards: records and P1 certificates
	PoolPaid    int64  `json:"pool_paid"` // task pool shares
	Costs       int64  `json:"costs"`
	Immigration int64  `json:"immigration"` // energy given to immigrants
	Dissipated  int64  `json:"dissipated"`  // energy held by organisms when they died
	Overflow    int64  `json:"overflow"`    // energy above the cap, dissipated

	// Components of Costs.
	ComputeCosts      int64 `json:"compute_costs"`
	UpkeepCosts       int64 `json:"upkeep_costs"`
	MemoryCosts       int64 `json:"memory_costs"`
	VerifyCosts       int64 `json:"verify_costs"`
	RequestCosts      int64 `json:"request_costs"`
	ReproductionCosts int64 `json:"reproduction_costs"`

	FailedBirths uint64 `json:"failed_births"` // births prevented by a full population
	AgeDeaths    uint64 `json:"age_deaths"`    // deaths at max_age; the rest ran out of energy

	Tasks ecosystem.TaskStats `json:"tasks"` // per family in the window; level is the open level at the end

	Mutations *ecosystem.MutationStats `json:"mutations,omitempty"` // format 2 only
}

// The change of alive_energy between two lines is exactly
// immigration + rewards + pool_paid − costs − dissipated − overflow of the later line's
// window (docs/ARCH.md 14.5).

// census counts the living organisms of w.
type census struct {
	families                         int
	maxGeneration                    uint64
	founders, immigrants, submitters int
}

func countAlive(w *ecosystem.World) census {
	var c census
	families := map[uint64]bool{}
	for _, o := range w.Organisms() {
		families[o.Founder] = true
		c.maxGeneration = max(c.maxGeneration, o.Generation)
		if o.Generation == 0 {
			c.founders++
		}
		if o.Immigrant {
			c.immigrants++
		}
		if o.Submitted > 0 {
			c.submitters++
		}
	}
	c.families = len(families)
	return c
}

// metricsLog writes metrics lines; prev is the state of the previous line.
type metricsLog struct {
	enc     *json.Encoder
	prev    ecosystem.Stats
	written bool
}

func (m *metricsLog) write(w *ecosystem.World, niches int) error {
	s := w.Stats()
	if m.written && s.Tick == m.prev.Tick {
		return nil // this tick is already written
	}
	line := metricsLine(w, niches, m.prev)
	m.prev, m.written = s, true
	return m.enc.Encode(line)
}

// metricsLine is the metrics of w with the window since the state p.
func metricsLine(w *ecosystem.World, niches int, p ecosystem.Stats) Metrics {
	s := w.Stats()
	c := countAlive(w)
	return Metrics{
		Tick: s.Tick, Population: s.Population, Families: c.families, MaxGeneration: c.maxGeneration,
		FoundersAlive: c.founders, ImmigrantsAlive: c.immigrants, SubmittersAlive: c.submitters,
		AliveEnergy: s.AliveEnergy, Records: s.Records, Niches: niches, Candidates: s.Candidates,
		MaxSubmitBits: s.MaxSubmitBits, TicksSinceRecord: s.Tick - s.LastRecordTick, Tasks: s.Tasks,
		Mutations: s.Mutations,
		Window: Window{
			Ticks: s.Tick - p.Tick, Births: s.Births - p.Births, Deaths: s.Deaths - p.Deaths,
			Immigrants: s.Immigrants - p.Immigrants, Submissions: s.Submissions - p.Submissions,
			NewNumbers: s.NewNumbers - p.NewNumbers, Candidates: s.Candidates - p.Candidates,
			Records: s.Records - p.Records, Rewards: s.Rewards - p.Rewards, PoolPaid: s.PoolPaid - p.PoolPaid, Costs: s.Costs - p.Costs,
			Immigration: s.Immigration - p.Immigration, Dissipated: s.Dissipated - p.Dissipated,
			Overflow: s.Overflow - p.Overflow, ComputeCosts: s.ComputeCosts - p.ComputeCosts,
			UpkeepCosts: s.UpkeepCosts - p.UpkeepCosts, MemoryCosts: s.MemoryCosts - p.MemoryCosts,
			VerifyCosts: s.VerifyCosts - p.VerifyCosts, RequestCosts: s.RequestCosts - p.RequestCosts,
			ReproductionCosts: s.ReproductionCosts - p.ReproductionCosts, Tasks: s.Tasks.Sub(p.Tasks),
			FailedBirths: s.FailedBirths - p.FailedBirths, AgeDeaths: s.AgeDeaths - p.AgeDeaths,
			Mutations: s.Mutations.Sub(p.Mutations),
		},
	}
}

// Candidate is one line of candidates.jsonl: a new odd number whose standard
// trajectory did not go below it within the evaluator budget. It is not a
// counterexample: it needs a recheck with a larger budget.
type Candidate struct {
	Tick       uint64 `json:"tick"`
	Number     string `json:"number"`
	Budget     uint64 `json:"budget"` // evaluator steps spent without descent
	Organism   uint64 `json:"organism"`
	GenomeHash string `json:"genome_hash"`
}

// candidateLog writes the candidate events of the world to candidates.jsonl.
type candidateLog struct {
	enc    *json.Encoder
	budget uint64
}

func (c candidateLog) Emit(e ecosystem.Event) error {
	if e.Kind != ecosystem.EventCandidate {
		return nil
	}
	return c.enc.Encode(Candidate{Tick: e.Tick, Number: e.Number, Budget: c.budget, Organism: e.Organism, GenomeHash: e.GenomeHash})
}

// GenomeEntry is one line of genomes.jsonl: a genome seen for the first time
// in the run. Together with the event log (genome_hash of every organism and
// the summary of each life in death events) it is the archive of the dead
// (docs/ARCH.md 17.1, item 3).
type GenomeEntry struct {
	Tick   uint64 `json:"tick"`
	Hash   string `json:"hash"`
	Length int    `json:"length"`
	Code   string `json:"code"` // hex of the canonical encoding (genome.Decode reads it)
}

// genomeLog writes every genome of found, immigrate and birth events once.
type genomeLog struct {
	enc  *json.Encoder
	seen map[string]bool
}

func (g *genomeLog) Emit(e ecosystem.Event) error {
	if e.Genome.Len() == 0 || g.seen[e.GenomeHash] {
		return nil
	}
	g.seen[e.GenomeHash] = true
	return g.enc.Encode(GenomeEntry{Tick: e.Tick, Hash: e.GenomeHash, Length: e.Genome.Len(), Code: hex.EncodeToString(e.Genome.Encode())})
}

// Reward is one line of rewards.jsonl: a correct task answer paid from the
// pool (docs/ARCH.md 22.7, item 5). Unpaid attempts are only counted in
// metrics.jsonl; every attempt can be replayed from the seed.
type Reward struct {
	Tick       uint64   `json:"tick"`
	Organism   uint64   `json:"organism"`
	GenomeHash string   `json:"genome_hash"`
	Family     string   `json:"family"`
	Level      int      `json:"level"`
	Params     []string `json:"params"`
	Answer     []string `json:"answer"`
	Reward     int64    `json:"reward"`
}

// rewardLog writes the reward events of the world to rewards.jsonl.
type rewardLog struct{ enc *json.Encoder }

func (r rewardLog) Emit(e ecosystem.Event) error {
	if e.Kind != ecosystem.EventReward || e.Task == nil {
		return nil
	}
	return r.enc.Encode(Reward{Tick: e.Tick, Organism: e.Organism, GenomeHash: e.GenomeHash, Family: e.Task.Family,
		Level: e.Task.Level, Params: e.Task.Params, Answer: e.Task.Answer, Reward: e.Reward})
}
