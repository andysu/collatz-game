package runner

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"slices"

	"github.com/andysu/collatz-game/ecosystem"
	sci "github.com/andysu/collatz-game/progress"
)

// FreezeConfig sets when a run freezes by itself (docs/ARCH.md 36, 37.1): it
// finishes the tick, writes a snapshot and a report for analysis and stops
// with the status frozen. A person then resumes it, branches it with changed
// rules or archives it. A zero value turns a trigger off.
type FreezeConfig struct {
	Every             uint64 `json:"every"`              // freeze every N ticks
	PopulationPercent int    `json:"population_percent"` // the population fell below this share of the slots
	StagnationTicks   uint64 `json:"stagnation_ticks"`   // no record, certificate, level or pool payment for this many ticks
	DominancePercent  int    `json:"dominance_percent"`  // one family holds at least this share of the population
	DominanceTicks    uint64 `json:"dominance_ticks"`    // ... for this many ticks
	PoolUsePercent    int    `json:"pool_use_percent"`   // less than this share of the task pool was paid
	PoolTicks         uint64 `json:"pool_ticks"`         // ... in a window of this many ticks
}

// DefaultFreeze are the triggers agreed for the semi-automatic mode.
var DefaultFreeze = FreezeConfig{Every: 10_000, PopulationPercent: 5, StagnationTicks: 2_000,
	DominancePercent: 90, DominanceTicks: 1_000, PoolUsePercent: 10, PoolTicks: 1_000}

// Validate checks the trigger parameters.
func (c FreezeConfig) Validate() error {
	switch {
	case c.Every > MaxTicks || c.StagnationTicks > MaxTicks || c.DominanceTicks > MaxTicks || c.PoolTicks > MaxTicks:
		return fmt.Errorf("%w: freeze: tick counts must be at most 2^40", ErrInvalidConfig)
	case c.PopulationPercent < 0 || c.PopulationPercent > 100:
		return fmt.Errorf("%w: freeze: population_percent must be in [0, 100]", ErrInvalidConfig)
	case c.DominancePercent < 0 || c.DominancePercent > 100 || c.DominancePercent > 0 && c.DominanceTicks == 0:
		return fmt.Errorf("%w: freeze: dominance_percent must be in [0, 100] and needs dominance_ticks", ErrInvalidConfig)
	case c.PoolUsePercent < 0 || c.PoolUsePercent > 100 || c.PoolUsePercent > 0 && c.PoolTicks == 0:
		return fmt.Errorf("%w: freeze: pool_use_percent must be in [0, 100] and needs pool_ticks", ErrInvalidConfig)
	}
	return nil
}

// Freeze triggers.
const (
	TriggerSchedule   = "schedule"   // every freeze.every ticks
	TriggerPopulation = "population" // threat of extinction
	TriggerStagnation = "stagnation" // no new discoveries
	TriggerDominance  = "dominance"  // one family dominates
	TriggerEconomy    = "economy"    // the task pool is hardly used
)

// Trigger is a fired freeze trigger.
type Trigger struct {
	Name   string `json:"name"`
	Detail string `json:"detail"`
}

// FreezeState is what the triggers remember between ticks. It is stored with
// every snapshot (manifest.jsonl), so that a resumed run freezes at the same
// ticks as one that did not stop.
type FreezeState struct {
	PopulationArmed bool     `json:"population_armed"` // the population was at or above the threshold since the last firing
	ProgressTick    uint64   `json:"progress_tick"`    // last tick with progress, or of the last stagnation firing
	Progress        progress `json:"progress"`         // progress counters at that tick
	DominantFounder uint64   `json:"dominant_founder"` // 0: no family dominates
	DominantSince   uint64   `json:"dominant_since"`
	PoolWindowStart uint64   `json:"pool_window_start"`
	PoolPaidAtStart int64    `json:"pool_paid_at_start"`
}

// progress are the counters whose change ends stagnation.
type progress struct {
	Records      uint64 `json:"records"`
	Certificates uint64 `json:"certificates"`
	Levels       int    `json:"levels"` // sum of the open levels
	PoolPaid     int64  `json:"pool_paid"`
}

func progressOf(s ecosystem.Stats) progress {
	t := s.Tasks
	levels := 0
	for _, f := range []ecosystem.FamilyStats{t.C1, t.C5, t.S1, t.S2, t.S3, t.R2, t.P1} {
		levels += f.Level
	}
	return progress{Records: s.Records, Certificates: t.P1.Rewarded, Levels: levels, PoolPaid: s.PoolPaid}
}

// observation is what the triggers look at after a tick.
type observation struct {
	tick              uint64
	population, slots int
	leader            uint64 // founder with the most living organisms, the smallest ID on a tie
	leaderCount       int
	pool              int64 // task pool per tick
	poolPaid          int64 // since the start of the run
	progress          progress
}

func observe(w *ecosystem.World) observation {
	s := w.Stats()
	o := observation{tick: s.Tick, population: s.Population, slots: w.Config().Slots,
		pool: w.Config().Tasks.Pool, poolPaid: s.PoolPaid, progress: progressOf(s)}
	counts := map[uint64]int{}
	for _, org := range w.Organisms() {
		counts[org.Founder]++
	}
	for f, k := range counts {
		if k > o.leaderCount || k == o.leaderCount && f < o.leader {
			o.leader, o.leaderCount = f, k
		}
	}
	return o
}

// newFreezeState starts the triggers at the observation o.
func newFreezeState(c FreezeConfig, o observation) FreezeState {
	return FreezeState{
		PopulationArmed: !o.below(c), ProgressTick: o.tick, Progress: o.progress,
		PoolWindowStart: o.tick, PoolPaidAtStart: o.poolPaid,
	}
}

func (o observation) below(c FreezeConfig) bool {
	return o.population*100 < c.PopulationPercent*o.slots
}

// check updates the state after a tick and returns the fired triggers. A
// fired trigger restarts its own window.
func (st *FreezeState) check(c FreezeConfig, o observation) []Trigger {
	var fired []Trigger
	if c.Every > 0 && o.tick%c.Every == 0 {
		fired = append(fired, Trigger{TriggerSchedule, fmt.Sprintf("tick %d is a multiple of %d", o.tick, c.Every)})
	}
	// A trigger that is off keeps its state current, so that it starts
	// afresh when a resumed run turns it on.
	if c.PopulationPercent == 0 {
		st.PopulationArmed = true
	} else {
		if !o.below(c) {
			st.PopulationArmed = true
		} else if st.PopulationArmed {
			st.PopulationArmed = false
			fired = append(fired, Trigger{TriggerPopulation, fmt.Sprintf("population %d is below %d%% of %d slots",
				o.population, c.PopulationPercent, o.slots)})
		}
	}
	if o.progress != st.Progress {
		st.Progress, st.ProgressTick = o.progress, o.tick
	} else if c.StagnationTicks > 0 && o.tick-st.ProgressTick >= c.StagnationTicks {
		fired = append(fired, Trigger{TriggerStagnation, fmt.Sprintf("no record, certificate, level or pool payment since tick %d", st.ProgressTick)})
		st.ProgressTick = o.tick
	}
	if c.DominancePercent == 0 {
		st.DominantFounder, st.DominantSince = 0, 0
	} else {
		switch {
		case o.population == 0 || o.leaderCount*100 < c.DominancePercent*o.population:
			st.DominantFounder, st.DominantSince = 0, 0
		case o.leader != st.DominantFounder:
			st.DominantFounder, st.DominantSince = o.leader, o.tick
		case o.tick-st.DominantSince >= c.DominanceTicks:
			fired = append(fired, Trigger{TriggerDominance, fmt.Sprintf("family %d holds %d of %d organisms since tick %d",
				o.leader, o.leaderCount, o.population, st.DominantSince)})
			st.DominantSince = o.tick
		}
	}
	if c.PoolUsePercent == 0 || o.pool == 0 {
		st.PoolWindowStart, st.PoolPaidAtStart = o.tick, o.poolPaid
	} else if o.tick-st.PoolWindowStart >= c.PoolTicks {
		ticks := o.tick - st.PoolWindowStart
		paid := o.poolPaid - st.PoolPaidAtStart
		if float64(paid)*100 < float64(c.PoolUsePercent)*float64(o.pool)*float64(ticks) {
			fired = append(fired, Trigger{TriggerEconomy, fmt.Sprintf("%d of %d pool energy paid in ticks %d-%d",
				paid, mulSat(o.pool, ticks), st.PoolWindowStart+1, o.tick)})
		}
		st.PoolWindowStart, st.PoolPaidAtStart = o.tick, o.poolPaid
	}
	return fired
}

// FreezeReport is freeze-<tick>.json: what a person needs to decide how the
// run goes on.
type FreezeReport struct {
	Tick      uint64          `json:"tick"`
	Triggers  []Trigger       `json:"triggers"`
	Snapshot  string          `json:"snapshot"` // in the snapshot directory
	StateHash string          `json:"state_hash"`
	Metrics   Metrics         `json:"metrics"` // the window is the whole run
	Families  []FamilyReport  `json:"families"`
	Economy   EconomyReport   `json:"economy"`
	Stats     ecosystem.Stats `json:"stats"`
	Progress  sci.Report      `json:"progress"` // without the random search (cal -progress)
	// ProgressError says why Progress is missing; the freeze itself stands.
	ProgressError string `json:"progress_error,omitempty"`
}

// FamilyReport describes one of the leading families (living organisms of
// one founder).
type FamilyReport struct {
	Founder       uint64 `json:"founder"`
	Organisms     int    `json:"organisms"`
	Percent       int    `json:"percent"` // of the population, rounded down
	Energy        int64  `json:"energy"`
	MaxGeneration uint64 `json:"max_generation"`
	Records       int    `json:"records"` // records set by the living members
	Earned        int64  `json:"earned"`  // rewards earned by the living members
}

// EconomyReport sums the energy flows of the whole run.
type EconomyReport struct {
	PoolPerTick    int64 `json:"pool_per_tick"`
	PoolOffered    int64 `json:"pool_offered"` // pool_per_tick × ticks
	PoolPaid       int64 `json:"pool_paid"`
	PoolUsePercent int   `json:"pool_use_percent"` // rounded down; 0 without a pool
	Rewards        int64 `json:"rewards"`
	Immigration    int64 `json:"immigration"`
	InitialEnergy  int64 `json:"initial_energy"`
	Costs          int64 `json:"costs"`
	AliveEnergy    int64 `json:"alive_energy"`
}

// leadingFamilies is the number of families in a freeze report.
const leadingFamilies = 10

func freezeReport(w *ecosystem.World, niches int, triggers []Trigger, snap *SnapshotEntry, prog sci.Report, progErr error) FreezeReport {
	s := w.Stats()
	r := FreezeReport{Tick: s.Tick, Triggers: triggers, Metrics: metricsLine(w, niches, ecosystem.Stats{}), Stats: s, Progress: prog}
	if progErr != nil {
		r.ProgressError = progErr.Error()
	}
	if snap != nil {
		r.Snapshot, r.StateHash = snap.File, snap.StateHash
	}
	fams := map[uint64]*FamilyReport{}
	for _, o := range w.Organisms() {
		f := fams[o.Founder]
		if f == nil {
			f = &FamilyReport{Founder: o.Founder}
			fams[o.Founder] = f
		}
		f.Organisms++
		f.Energy += o.Energy
		f.MaxGeneration = max(f.MaxGeneration, o.Generation)
		f.Records += o.Records
		f.Earned += o.Earned
	}
	for _, f := range fams {
		f.Percent = f.Organisms * 100 / s.Population
		r.Families = append(r.Families, *f)
	}
	slices.SortFunc(r.Families, func(a, b FamilyReport) int {
		if a.Organisms != b.Organisms {
			return b.Organisms - a.Organisms
		}
		return cmp.Compare(a.Founder, b.Founder)
	})
	if len(r.Families) > leadingFamilies {
		r.Families = r.Families[:leadingFamilies]
	}
	if r.Families == nil {
		r.Families = []FamilyReport{}
	}
	pool := w.Config().Tasks.Pool
	r.Economy = EconomyReport{PoolPerTick: pool, PoolOffered: mulSat(pool, s.Tick), PoolPaid: s.PoolPaid,
		Rewards: s.Rewards, Immigration: s.Immigration, InitialEnergy: s.InitialEnergy, Costs: s.Costs, AliveEnergy: s.AliveEnergy}
	if r.Economy.PoolOffered > 0 {
		r.Economy.PoolUsePercent = int(float64(s.PoolPaid) * 100 / (float64(pool) * float64(s.Tick)))
	}
	return r
}

// FreezeFile is the name of the freeze report of a tick.
func FreezeFile(tick uint64) string { return fmt.Sprintf("freeze-%012d.json", tick) }

// Run statuses of run.json.
const (
	StatusRunning  = "running"
	StatusFrozen   = "frozen"
	StatusStopped  = "stopped"
	StatusArchived = "archived"
)

// RunStatus is run.json: the state of a run and, after a freeze, the
// decision of a person (resume, branch or archive).
type RunStatus struct {
	Status   string    `json:"status"`
	Tick     uint64    `json:"tick"`
	Stopped  string    `json:"stopped,omitempty"`  // stop reason
	Triggers []Trigger `json:"triggers,omitempty"` // of a freeze
	Report   string    `json:"report,omitempty"`   // freeze report
	Snapshot string    `json:"snapshot,omitempty"` // last snapshot
	Error    string    `json:"error,omitempty"`
}

func writeStatus(dir string, st RunStatus) error {
	return writeJSON(filepath.Join(dir, "run.json"), st)
}

// ErrArchived is returned by Resume for an archived run.
var ErrArchived = errors.New("runner: the run is archived")

// ErrNoStatus is returned for a directory without a readable run status.
var ErrNoStatus = errors.New("runner: not a run directory")

// ReadStatus reads run.json of the run in dir. A run made before run.json
// existed gets its status from summary.json.
func ReadStatus(dir string) (RunStatus, error) {
	var st RunStatus
	b, err := os.ReadFile(filepath.Join(dir, "run.json"))
	if errors.Is(err, os.ErrNotExist) {
		var sum Summary
		if b, err = os.ReadFile(filepath.Join(dir, "summary.json")); err == nil {
			if err = json.Unmarshal(b, &sum); err == nil {
				return RunStatus{Status: StatusStopped, Tick: sum.Stats.Tick, Stopped: sum.Stopped, Error: sum.Error}, nil
			}
		}
	}
	if err != nil {
		return st, fmt.Errorf("%w: %w", ErrNoStatus, err)
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("%w: run.json: %w", ErrNoStatus, err)
	}
	return st, nil
}

// Archive records the decision to end the run in dir: its status becomes
// archived and Resume refuses it. The files stay as they are. A run that is
// still going on overwrites the status when it stops.
func Archive(dir string) (RunStatus, error) {
	st, err := ReadStatus(dir)
	if err != nil {
		return st, err
	}
	st.Status = StatusArchived
	return st, writeStatus(dir, st)
}

// mulSat returns a×b, or the largest int64 if that overflows.
func mulSat(a int64, b uint64) int64 {
	hi, lo := bits.Mul64(uint64(a), b)
	if a < 0 || hi != 0 || lo > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(lo)
}
