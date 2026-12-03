package runner

import (
	"encoding/json"

	"github.com/andysu/collatz-game/ecosystem"
)

// Metrics is one line of metrics.jsonl: the state of the process at a tick
// (HANDOFF.md, section 10). It is written at tick 0, every MetricsEvery
// ticks and when the run stops, so that the course of a run can be followed
// also when it sets no records.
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
	Rewards     int64  `json:"rewards"`
	Costs       int64  `json:"costs"`
	Immigration int64  `json:"immigration"` // energy given to immigrants
	Dissipated  int64  `json:"dissipated"`  // energy held by organisms when they died
}

// The change of alive_energy between two lines is exactly
// immigration + rewards − costs − dissipated of the later line's window.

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
	c := countAlive(w)
	p := m.prev
	line := Metrics{
		Tick: s.Tick, Population: s.Population, Families: c.families, MaxGeneration: c.maxGeneration,
		FoundersAlive: c.founders, ImmigrantsAlive: c.immigrants, SubmittersAlive: c.submitters,
		AliveEnergy: s.AliveEnergy, Records: s.Records, Niches: niches, Candidates: s.Candidates,
		MaxSubmitBits: s.MaxSubmitBits, TicksSinceRecord: s.Tick - s.LastRecordTick,
		Window: Window{
			Ticks: s.Tick - p.Tick, Births: s.Births - p.Births, Deaths: s.Deaths - p.Deaths,
			Immigrants: s.Immigrants - p.Immigrants, Submissions: s.Submissions - p.Submissions,
			NewNumbers: s.NewNumbers - p.NewNumbers, Candidates: s.Candidates - p.Candidates,
			Records: s.Records - p.Records, Rewards: s.Rewards - p.Rewards, Costs: s.Costs - p.Costs,
			Immigration: s.Immigration - p.Immigration, Dissipated: s.Dissipated - p.Dissipated,
		},
	}
	m.prev, m.written = s, true
	return m.enc.Encode(line)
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
