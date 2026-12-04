// Package measure runs genomes on the measurement sets of the task families
// (docs/ARCH.md 22.7, item 7): isolated from the world, without rewards and
// without changing any state. Every genome runs in a fresh VM state; its TASK
// requests get the instances of the set, its answers are only checked. As in
// the world (ARCH 14.4), a correct answer counts once per genome: a repeated
// one (the same instance drawn twice in a small level, or the same P1 class,
// whose instances name only the depth) gets the code of a known answer.
package measure

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"
	"math/rand/v2"
	"runtime"
	"slices"
	"sync"

	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/tasks"
	"github.com/andysu/collatz-game/vm"
)

// ErrInvalidOptions is returned for options that cannot be used.
var ErrInvalidOptions = errors.New("measure: invalid options")

// Options set what is measured.
type Options struct {
	Set      string // tasks.SetAnchor, SetValidation or SetHidden
	Seed     uint64 // seed of the set; ignored for the anchor set
	PerLevel int    // instances of each family and level
	Levels   int    // levels 1..Levels are offered
	Runs     int    // VM runs of every genome
}

// Limits of the options.
const (
	MaxPerLevel = 1 << 12
	MaxRuns     = 1 << 12
)

// Genome is a genome to measure.
type Genome struct {
	Hash      string
	Genome    genome.Genome
	Organisms int // living organisms with it
}

// Cell is the result of one family and level over all genomes.
type Cell struct {
	Family     string  `json:"family"`
	Level      int     `json:"level"`
	Issued     uint64  `json:"issued"`  // instances requested by all genomes
	Correct    uint64  `json:"correct"` // new correct answers
	Known      uint64  `json:"known"`   // repeated correct answers, not counted as correct
	Wrong      uint64  `json:"wrong"`
	Percent    float64 `json:"percent"`     // correct of PerLevel × genomes
	PopPercent float64 `json:"pop_percent"` // the same, each genome weighted by its organisms
	Solvers    int     `json:"solvers"`     // genomes with a correct answer
	Best       int     `json:"best"`        // the most correct answers of one genome
}

// GenomeResult is the result of one genome.
type GenomeResult struct {
	Hash      string         `json:"hash"`
	Organisms int            `json:"organisms"`
	Issued    uint64         `json:"issued"`
	Correct   uint64         `json:"correct"`
	Solved    map[string]int `json:"solved,omitempty"` // correct answers by "family/level"
}

// Report is the result of a measurement.
type Report struct {
	Set      string         `json:"set"`
	Seed     uint64         `json:"seed"`
	PerLevel int            `json:"per_level"`
	Levels   int            `json:"levels"`
	Runs     int            `json:"runs"`
	Genomes  int            `json:"genomes"`
	Cells    []Cell         `json:"cells"`
	Top      []GenomeResult `json:"top"` // genomes with correct answers, most first (at most TopGenomes)
}

// TopGenomes bounds Report.Top.
const TopGenomes = 20

// Families returns the families of cfg measured in set: enabled (positive
// weight), implemented and present in the set.
func Families(cfg ecosystem.Config, set string) []tasks.Family {
	var out []tasks.Family
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		f, err := tasks.Lookup(id)
		if err == nil && cfg.Tasks.Weights.Of(id) > 0 && tasks.InSet(set, f) {
			out = append(out, f)
		}
	}
	return out
}

// Measure runs every genome on the set under the rules of cfg.
// Cancelling ctx stops it between genomes with ctx.Err().
func Measure(ctx context.Context, cfg ecosystem.Config, genomes []Genome, opt Options) (Report, error) {
	switch {
	case !slices.Contains(tasks.Sets, opt.Set):
		return Report{}, fmt.Errorf("%w: unknown set %q", ErrInvalidOptions, opt.Set)
	case opt.PerLevel < 1 || opt.PerLevel > MaxPerLevel:
		return Report{}, fmt.Errorf("%w: per_level must be in [1, %d]", ErrInvalidOptions, MaxPerLevel)
	case opt.Levels < 1 || opt.Levels > cfg.Tasks.MaxLevel:
		return Report{}, fmt.Errorf("%w: levels must be in [1, %d]", ErrInvalidOptions, cfg.Tasks.MaxLevel)
	case opt.Runs < 1 || opt.Runs > MaxRuns:
		return Report{}, fmt.Errorf("%w: runs must be in [1, %d]", ErrInvalidOptions, MaxRuns)
	}
	if opt.Set == tasks.SetAnchor {
		opt.Seed = 0
	}
	fams := Families(cfg, opt.Set)
	results := make([]counts, len(genomes))
	var wg sync.WaitGroup
	next := make(chan int)
	for range runtime.GOMAXPROCS(0) {
		wg.Go(func() {
			for i := range next {
				if ctx.Err() == nil {
					results[i] = run(cfg, genomes[i], fams, opt)
				}
			}
		})
	}
	for i := range genomes {
		next <- i
	}
	close(next)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}

	rep := Report{Set: opt.Set, Seed: opt.Seed, PerLevel: opt.PerLevel, Levels: opt.Levels, Runs: opt.Runs, Genomes: len(genomes),
		Cells: []Cell{}, Top: []GenomeResult{}}
	orgs := 0
	for _, g := range genomes {
		orgs += g.Organisms
	}
	for _, f := range fams {
		for l := 1; l <= opt.Levels; l++ {
			c := Cell{Family: f.Name, Level: l}
			weighted := 0.0
			for i, r := range results {
				k := r.cells[cellKey{f.ID, l}]
				c.Issued += k.issued
				c.Correct += k.correct
				c.Known += k.known
				c.Wrong += k.wrong
				weighted += float64(k.correct) * float64(genomes[i].Organisms)
				if k.correct > 0 {
					c.Solvers++
				}
				c.Best = max(c.Best, int(k.correct))
			}
			if len(genomes) > 0 {
				c.Percent = float64(c.Correct) * 100 / float64(opt.PerLevel*len(genomes))
			}
			if orgs > 0 {
				c.PopPercent = weighted * 100 / float64(opt.PerLevel*orgs)
			}
			rep.Cells = append(rep.Cells, c)
		}
	}
	for i, r := range results {
		if r.correct == 0 {
			continue
		}
		g := GenomeResult{Hash: genomes[i].Hash, Organisms: genomes[i].Organisms, Issued: r.issued, Correct: r.correct, Solved: map[string]int{}}
		for k, v := range r.cells {
			if v.correct > 0 {
				f, _ := tasks.Lookup(k.family)
				g.Solved[fmt.Sprintf("%s/%d", f.Name, k.level)] = int(v.correct)
			}
		}
		rep.Top = append(rep.Top, g)
	}
	slices.SortFunc(rep.Top, func(a, b GenomeResult) int {
		if c := cmp.Compare(b.Correct, a.Correct); c != 0 {
			return c
		}
		return cmp.Compare(a.Hash, b.Hash)
	})
	if len(rep.Top) > TopGenomes {
		rep.Top = rep.Top[:TopGenomes]
	}
	return rep, nil
}

type cellKey struct {
	family tasks.ID
	level  int
}

type cellCounts struct{ issued, correct, known, wrong uint64 }

type counts struct {
	cells           map[cellKey]cellCounts
	issued, correct uint64
}

// run measures one genome: Runs VM runs from a fresh state.
func run(cfg ecosystem.Config, g Genome, fams []tasks.Family, opt Options) counts {
	e := &env{cfg: cfg, opt: opt, energy: big.NewInt(cfg.InitialEnergy), res: counts{cells: map[cellKey]cellCounts{}}, seen: map[string]bool{}}
	for _, f := range fams {
		e.enabled[f.ID] = true
	}
	limits := cfg.VM
	limits.Fuel = min(limits.Fuel, uint64(cfg.InitialEnergy))
	st := vm.NewState(cfg.VM)
	h := sha256.Sum256([]byte(g.Hash))
	seed := binary.LittleEndian.Uint64(h[:8])
	for range opt.Runs {
		e.calls, e.open = 0, nil
		g.Genome.Run(limits, cfg.Costs, st, rand.New(rand.NewPCG(seed, st.Age)), e)
	}
	return e.res
}

// env is the vm.Env of a measurement: the set instead of the world.
type env struct {
	cfg     ecosystem.Config
	opt     Options
	energy  *big.Int
	enabled [tasks.NumIDs]bool
	next    [tasks.NumIDs]map[int]uint64 // next instance number by level
	calls   uint64
	open    *tasks.Instance
	res     counts
	seen    map[string]bool // novelty keys of the correct answers so far

	requests map[[2]int]uint64 // TASK requests by (family, level), refused ones included (Probe)
}

func (e *env) RequestPrice() uint64 { return uint64(e.cfg.Tasks.RequestPrice) }

func (e *env) Drop() { e.open = nil }

func (e *env) Task(family, level *big.Int) ([2]*big.Int, bool) {
	if e.requests != nil && family.IsInt64() && family.Int64() >= 1 && family.Int64() < tasks.NumIDs &&
		level.IsInt64() && level.Int64() >= 1 && level.Int64() <= int64(e.cfg.Tasks.MaxLevel) {
		e.requests[[2]int{int(family.Int64()), int(level.Int64())}]++
	}
	e.calls++
	e.open = nil
	if !family.IsInt64() || family.Int64() < 1 || family.Int64() >= tasks.NumIDs || !e.enabled[family.Int64()] ||
		!level.IsInt64() || level.Int64() < 1 || level.Int64() > int64(e.opt.Levels) || e.calls > uint64(e.cfg.Tasks.MaxTasks) {
		return [2]*big.Int{}, false
	}
	id, lv := tasks.ID(family.Int64()), int(level.Int64())
	if e.next[id] == nil {
		e.next[id] = map[int]uint64{}
	}
	i := e.next[id][lv]
	if i >= uint64(e.opt.PerLevel) {
		return [2]*big.Int{}, false // the set of this family and level is used up
	}
	e.next[id][lv] = i + 1
	f, _ := tasks.Lookup(id)
	inst := tasks.SetInstance(e.opt.Set, e.opt.Seed, f, lv, i)
	e.open = &inst
	k := cellKey{id, lv}
	c := e.res.cells[k]
	c.issued++
	e.res.cells[k] = c
	e.res.issued++
	return inst.Params, true
}

func (e *env) AnswerLen() int {
	if e.open == nil {
		return 0
	}
	f, _ := tasks.Lookup(e.open.Family)
	return f.AnswerLen
}

func (e *env) AnswerPrice() uint64 {
	if e.open == nil {
		return 0
	}
	return uint64(e.cfg.Tasks.VerifyPrice.Of(e.open.Family)) * uint64(e.open.Level)
}

func (e *env) Answer(vals []*big.Int) int64 {
	inst := *e.open
	e.open = nil
	f, _ := tasks.Lookup(inst.Family)
	k := cellKey{inst.Family, inst.Level}
	c := e.res.cells[k]
	defer func() { e.res.cells[k] = c }()
	if !f.Check(inst, vals) {
		c.wrong++
		return 0 // vm.AnswerWrong
	}
	key := fmt.Sprint(inst.Family, f.NoveltyValues(inst, vals))
	if e.seen[key] {
		c.known++
		return 2 // vm.AnswerKnown
	}
	e.seen[key] = true
	c.correct++
	e.res.correct++
	return 1 // vm.AnswerReward: the code of a new correct answer, without a reward
}

func (e *env) Energy() *big.Int { return new(big.Int).Set(e.energy) }

func (e *env) Level(family *big.Int) int64 {
	if !family.IsInt64() || family.Int64() < 1 || family.Int64() >= tasks.NumIDs || !e.enabled[family.Int64()] {
		return 0
	}
	return int64(e.opt.Levels)
}
