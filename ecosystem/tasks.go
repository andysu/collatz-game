package ecosystem

import (
	"crypto/sha256"
	"fmt"
	"math/big"

	"github.com/andysu/collatz-game/tasks"
)

// TasksConfig holds the task economy (docs/ARCH.md 14.5 items 2 and 9, 22.7,
// 28.0 item 4). The values are starting points to be calibrated.
type TasksConfig struct {
	Pool             int64     `json:"pool"`               // energy shared every tick among correct answers
	Weights          PerFamily `json:"family_weights"`     // pool shares of the families; 0 disables a family
	RequestPrice     int64     `json:"request_price"`      // fuel price of one TASK
	VerifyPrice      PerFamily `json:"verify_price"`       // fuel price of verifying one answer of a family, per level
	RewardCap        int64     `json:"reward_cap"`         // largest reward of one answer, per level
	MaxTasks         int       `json:"max_tasks"`          // TASK requests per run, refused ones included
	MaxLevel         int       `json:"max_level"`          // highest level of any family
	LevelWindow      uint64    `json:"level_window"`       // ticks between level decisions
	LevelMinAttempts uint64    `json:"level_min_attempts"` // answers at the highest open level needed for a decision
	LevelUpPercent   uint64    `json:"level_up_percent"`   // success share (in %) at the highest open level to exceed to open the next
	AnsweredCapacity int       `json:"answered_capacity"`  // paid instances remembered to tell new ones; the oldest are forgotten first
	CertReward       int64     `json:"certificate_reward"` // fixed discovery reward of a new P1 certificate, outside the pool
}

// PerFamily holds one value per family: the pool shares W_f or the
// verification prices.
type PerFamily struct {
	C1 int64 `json:"c1"`
	C5 int64 `json:"c5"`
	S1 int64 `json:"s1"`
	S2 int64 `json:"s2"`
	S3 int64 `json:"s3"`
	R2 int64 `json:"r2"`
	P1 int64 `json:"p1"`
}

// Of returns the weight of family id.
func (w PerFamily) Of(id tasks.ID) int64 {
	switch id {
	case tasks.C1:
		return w.C1
	case tasks.C5:
		return w.C5
	case tasks.S1:
		return w.S1
	case tasks.S2:
		return w.S2
	case tasks.S3:
		return w.S3
	case tasks.R2:
		return w.R2
	case tasks.P1:
		return w.P1
	}
	return 0
}

// poolSum is ΣW over the families paid from the pool; a discovery family's
// weight only enables it.
func (w PerFamily) poolSum() int64 {
	s := int64(0)
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		if !isDiscovery(id) {
			s += w.Of(id)
		}
	}
	return s
}

func isDiscovery(id tasks.ID) bool {
	f, err := tasks.Lookup(id)
	return err == nil && f.Discovery
}

// DefaultTasks is the initial task economy: the implemented families with
// equal shares.
var DefaultTasks = TasksConfig{
	Pool:             50_000,
	Weights:          PerFamily{C1: 1, C5: 1, S1: 1, S2: 1, S3: 1, R2: 1, P1: 1},
	RequestPrice:     20,
	VerifyPrice:      PerFamily{C1: 5, C5: 5, S1: 5, S2: 5, S3: 5, R2: 5, P1: 5},
	RewardCap:        5_000,
	MaxTasks:         4,
	MaxLevel:         64,
	LevelWindow:      100,
	LevelMinAttempts: 50,
	LevelUpPercent:   50,
	AnsweredCapacity: 1 << 20,
	CertReward:       5_000,
}

func (c TasksConfig) validate(maxBits uint) error {
	bad := func(msg string) error { return fmt.Errorf("%w: tasks: %s", ErrInvalidConfig, msg) }
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		w := c.Weights.Of(id)
		if w < 0 || w > maxPrice {
			return bad("family weights must be in [0, 2^20]")
		}
		if !inRange(c.VerifyPrice.Of(id)) {
			return bad("verify_price must be in [0, 2^20]")
		}
		if w > 0 && !tasks.Implemented(id) {
			return bad(fmt.Sprintf("family %s is not implemented yet", tasks.Name(id)))
		}
	}
	switch {
	case c.Pool < 0 || c.Pool > maxTickEnergy:
		return bad("pool must be in [0, 2^40]")
	case !inRange(c.RequestPrice):
		return bad("request_price must be in [0, 2^20]")
	case c.RewardCap < 0 || c.RewardCap > 1<<30:
		return bad("reward_cap must be in [0, 2^30]")
	case c.MaxTasks < 0 || c.MaxTasks > 64:
		return bad("max_tasks must be in [0, 64]")
	case c.MaxLevel < 1 || uint64(tasks.BitsPerLevel*c.MaxLevel)+2 > uint64(maxBits) || c.MaxLevel > 1<<12:
		return bad("max_level must be at least 1 and 8*max_level+2 at most vm.max_bits")
	case c.LevelWindow < 1 || c.LevelWindow > 1<<40 || c.LevelMinAttempts < 1:
		return bad("level_window in [1, 2^40], level_min_attempts >= 1")
	case c.LevelUpPercent > 99:
		return bad("level_up_percent must be in [0, 99]: the share must exceed it")
	case c.CertReward < 0 || c.CertReward > 1<<30:
		return bad("certificate_reward must be in [0, 2^30]")
	case c.AnsweredCapacity < 1 || c.AnsweredCapacity > 1<<22:
		return bad("answered_capacity must be in [1, 2^22]")
	}
	return nil
}

// FamilyStats counts the activity of one family since the start of the run.
type FamilyStats struct {
	Level    int    `json:"level"`    // highest open level; 0 if the family is disabled
	Requests uint64 `json:"requests"` // TASK requests naming the family, refused ones included
	Issued   uint64 `json:"issued"`   // instances issued
	Correct  uint64 `json:"correct"`
	Wrong    uint64 `json:"wrong"`
	Known    uint64 `json:"known"`    // correct answers to instances paid before (ARCH 14.4); not paid
	Rewarded uint64 `json:"rewarded"` // new correct answers paid: a positive pool share, or certificate_reward for P1
	Paid     int64  `json:"paid"`     // energy paid: pool shares, or certificate rewards for P1
}

// TaskStats are the family counters.
type TaskStats struct {
	C1 FamilyStats `json:"c1"`
	C5 FamilyStats `json:"c5"`
	S1 FamilyStats `json:"s1"`
	S2 FamilyStats `json:"s2"`
	S3 FamilyStats `json:"s3"`
	R2 FamilyStats `json:"r2"`
	P1 FamilyStats `json:"p1"`
}

// Of returns the counters of family id, or nil for an unknown ID.
func (t *TaskStats) Of(id tasks.ID) *FamilyStats {
	switch id {
	case tasks.C1:
		return &t.C1
	case tasks.C5:
		return &t.C5
	case tasks.S1:
		return &t.S1
	case tasks.S2:
		return &t.S2
	case tasks.S3:
		return &t.S3
	case tasks.R2:
		return &t.R2
	case tasks.P1:
		return &t.P1
	}
	return nil
}

// Sub returns the counter differences t − p; Level is taken from t.
func (t TaskStats) Sub(p TaskStats) TaskStats {
	var d TaskStats
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		a, b, r := t.Of(id), p.Of(id), d.Of(id)
		*r = FamilyStats{Level: a.Level, Requests: a.Requests - b.Requests, Issued: a.Issued - b.Issued,
			Correct: a.Correct - b.Correct, Wrong: a.Wrong - b.Wrong, Known: a.Known - b.Known, Rewarded: a.Rewarded - b.Rewarded, Paid: a.Paid - b.Paid}
	}
	return d
}

// levelState is the level of one family and the answers at its highest open
// level in the current window.
type levelState struct {
	open              int
	attempts, correct uint64
}

// success is a correct answer to a new instance waiting for its pool share.
type success struct {
	inst   tasks.Instance
	key    instanceKey
	answer []*big.Int
	known  bool // set in the commit phase when a smaller ID answered the same instance in this tick
}

// instanceKey identifies what a correct answer earns for (ARCH 14.4, 22.7
// item 8): the instance (family and parameters) — for computing families the
// correct answer is a function of it, and an R2 instance earns once whichever
// solution is given — or for P1 the certified class.
type instanceKey [16]byte

func keyOf(inst tasks.Instance, ans []*big.Int) instanceKey {
	f, _ := tasks.Lookup(inst.Family)
	h := sha256.New()
	h.Write([]byte{byte(inst.Family)})
	for _, p := range f.NoveltyValues(inst, ans) {
		var b []byte
		if p != nil {
			b = p.Bytes() // parameters and correct answers are non-negative
		}
		h.Write([]byte{byte(len(b) >> 8), byte(len(b))})
		h.Write(b)
	}
	var k instanceKey
	copy(k[:], h.Sum(nil))
	return k
}

// answeredSet remembers the most recent paid instances, at most capacity of
// them, and forgets the oldest first, like seenSet. An instance forgotten
// after eviction earns again: with the default capacity of 2^20 that is one
// repeat per million paid answers at most, so the bound on memory costs
// little rent. digest hashes the insertion order for StateHash.
type answeredSet struct {
	keys   map[instanceKey]struct{}
	ring   []instanceKey // insertion order; next is the oldest slot once full
	next   int
	digest [32]byte
}

func newAnsweredSet(capacity int) answeredSet {
	return answeredSet{keys: map[instanceKey]struct{}{}, ring: make([]instanceKey, 0, capacity)}
}

func (a *answeredSet) has(k instanceKey) bool { _, ok := a.keys[k]; return ok }

// certifiedSet is the archive of certified P1 classes. It forgets nothing: a
// forgotten class would earn again, and each class costs a discovery.
type certifiedSet struct {
	keys   map[instanceKey]struct{}
	digest [32]byte
}

func (c *certifiedSet) has(k instanceKey) bool { _, ok := c.keys[k]; return ok }

func (c *certifiedSet) add(k instanceKey) {
	if c.keys == nil {
		c.keys = map[instanceKey]struct{}{}
	}
	c.keys[k] = struct{}{}
	c.digest = sha256.Sum256(append(c.digest[:], k[:]...))
}

func (a *answeredSet) add(k instanceKey) {
	if a.has(k) {
		return
	}
	if len(a.ring) < cap(a.ring) {
		a.ring = append(a.ring, k)
	} else {
		delete(a.keys, a.ring[a.next])
		a.ring[a.next] = k
		a.next = (a.next + 1) % len(a.ring)
	}
	a.keys[k] = struct{}{}
	a.digest = sha256.Sum256(append(a.digest[:], k[:]...))
}

// taskEnv is the vm.Env of one run. It reads only the organism and the world
// state of the start of the tick (levels change only in the commit phase), and
// writes only to itself; the commit phase applies its results in ID order.
type taskEnv struct {
	w      *World
	o      *Organism
	energy *big.Int // at the start of the tick

	calls        uint64 // TASK executions
	issued       int
	open         *tasks.Instance
	spentRequest uint64
	spentVerify  uint64
	stats        TaskStats // Requests, Issued, Correct, Wrong of this run
	top          [tasks.NumIDs]levelState
	successes    []success
}

func (e *taskEnv) RequestPrice() uint64 { return uint64(e.w.cfg.Tasks.RequestPrice) }

func (e *taskEnv) Task(family, level *big.Int) ([2]*big.Int, bool) {
	e.calls++
	e.spentRequest += uint64(e.w.cfg.Tasks.RequestPrice)
	e.open = nil
	if !family.IsInt64() || family.Int64() < 1 || family.Int64() >= tasks.NumIDs {
		return [2]*big.Int{}, false
	}
	id := tasks.ID(family.Int64())
	fs := e.stats.Of(id)
	fs.Requests++
	open := e.w.levels[id].open
	if open == 0 || !level.IsInt64() || level.Int64() < 1 || level.Int64() > int64(open) || e.calls > uint64(e.w.cfg.Tasks.MaxTasks) {
		return [2]*big.Int{}, false
	}
	f, _ := tasks.Lookup(id) // open > 0 only for enabled, implemented families
	lv := int(level.Int64())
	inst := f.Generate(lv, tasks.Stream(e.w.cfg.Seed, id, lv, e.o.ID, e.w.stats.Tick, e.calls))
	e.issued++
	fs.Issued++
	e.open = &inst
	return inst.Params, true
}

func (e *taskEnv) Drop() { e.open = nil }

func (e *taskEnv) AnswerLen() int {
	if e.open == nil {
		return 0
	}
	f, _ := tasks.Lookup(e.open.Family)
	return f.AnswerLen
}

func (e *taskEnv) AnswerPrice() uint64 {
	if e.open == nil {
		return 0
	}
	return uint64(e.w.cfg.Tasks.VerifyPrice.Of(e.open.Family)) * uint64(e.open.Level)
}

func (e *taskEnv) Answer(vals []*big.Int) int64 {
	inst := *e.open
	e.spentVerify += e.AnswerPrice()
	e.open = nil
	f, _ := tasks.Lookup(inst.Family)
	fs := e.stats.Of(inst.Family)
	atTop := inst.Level == e.w.levels[inst.Family].open
	if atTop {
		e.top[inst.Family].attempts++
	}
	if !f.Check(inst, vals) {
		fs.Wrong++
		return 0 // vm.AnswerWrong
	}
	fs.Correct++
	if atTop {
		e.top[inst.Family].correct++
	}
	k := keyOf(inst, vals)
	known := e.w.answered.has(k) || e.w.certified.has(k) // the sets as of the start of the tick
	for _, s := range e.successes {
		known = known || s.key == k
	}
	if known {
		fs.Known++
		return 2 // vm.AnswerKnown
	}
	e.successes = append(e.successes, success{inst: inst, key: k, answer: vals})
	return 1 // vm.AnswerReward
}

func (e *taskEnv) Energy() *big.Int { return new(big.Int).Set(e.energy) }

func (e *taskEnv) Level(family *big.Int) int64 {
	if !family.IsInt64() || family.Int64() < 1 || family.Int64() >= tasks.NumIDs {
		return 0
	}
	return int64(e.w.levels[family.Int64()].open)
}

// payPool shares the pool of this tick among the correct answers to new
// instances (ARCH 14.5 item 2, 28.0 item 4): family f gets P·W_f/ΣW, split
// among its answers in proportion to their levels, at most reward_cap·level
// each. What is not paid does not carry over. envs are in ID order; when
// several organisms answered the same new instance in this tick, the smallest
// ID gets it and the others count as known. Only a paid instance becomes
// known for later ticks (ARCH 14.4).
func (w *World) payPool(envs []*taskEnv) error {
	tick := map[instanceKey]bool{}
	for _, e := range envs {
		for i := range e.successes {
			s := &e.successes[i]
			if tick[s.key] {
				s.known = true
				w.stats.Tasks.Of(s.inst.Family).Known++
				continue
			}
			tick[s.key] = true
		}
	}
	tc := w.cfg.Tasks
	if err := w.payDiscoveries(envs); err != nil {
		return err
	}
	total := tc.Weights.poolSum()
	if total == 0 {
		return nil
	}
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		wf := tc.Weights.Of(id)
		if wf == 0 || isDiscovery(id) {
			continue
		}
		share := tc.Pool * wf / total
		levels := int64(0)
		for _, e := range envs {
			for _, s := range e.successes {
				if s.inst.Family == id && !s.known {
					levels += int64(s.inst.Level)
				}
			}
		}
		if levels == 0 {
			continue
		}
		fs := w.stats.Tasks.Of(id)
		for _, e := range envs {
			for _, s := range e.successes {
				if s.inst.Family != id || s.known {
					continue
				}
				lv := int64(s.inst.Level)
				pay := min(share*lv/levels, tc.RewardCap*lv)
				if pay <= 0 {
					continue
				}
				w.answered.add(s.key)
				e.o.Energy += pay
				e.o.Earned += pay
				w.stats.PoolPaid += pay
				fs.Paid += pay
				fs.Rewarded++
				if err := w.events.Emit(rewardEvent(w.stats.Tick, e.o, s, pay)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// payDiscoveries pays certificate_reward for every new certificate of a
// discovery family, in ID order, and archives the class (ARCH 14.5, item 3).
// The rewards count with the record rewards as discovery income.
func (w *World) payDiscoveries(envs []*taskEnv) error {
	pay := w.cfg.Tasks.CertReward
	for _, e := range envs {
		for _, s := range e.successes {
			if s.known || !isDiscovery(s.inst.Family) {
				continue
			}
			w.certified.add(s.key)
			c := rewardEvent(w.stats.Tick, e.o, s, 0)
			c.Kind = EventCertificate
			if err := w.events.Emit(c); err != nil {
				return err
			}
			if pay <= 0 {
				continue
			}
			fs := w.stats.Tasks.Of(s.inst.Family)
			e.o.Energy += pay
			e.o.Earned += pay
			w.stats.Rewards += pay
			fs.Paid += pay
			fs.Rewarded++
			if err := w.events.Emit(rewardEvent(w.stats.Tick, e.o, s, pay)); err != nil {
				return err
			}
		}
	}
	return nil
}

// updateLevels opens the next level of a family when the share of correct
// answers at its highest open level in the window exceeds LevelUpPercent
// (ARCH 22.7 item 6).
// Called at the end of every tick that is a multiple of LevelWindow.
func (w *World) updateLevels() error {
	tc := w.cfg.Tasks
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		l := &w.levels[id]
		if l.open > 0 && l.open < tc.MaxLevel && l.attempts >= tc.LevelMinAttempts && l.correct*100 > tc.LevelUpPercent*l.attempts {
			l.open++
			if err := w.events.Emit(Event{Tick: w.stats.Tick, Kind: EventLevel,
				Task: &TaskRef{Family: tasks.Name(id), Level: l.open}}); err != nil {
				return err
			}
		}
		l.attempts, l.correct = 0, 0
	}
	return nil
}

func rewardEvent(tick uint64, o *Organism, s success, pay int64) Event {
	ref := &TaskRef{Family: tasks.Name(s.inst.Family), Level: s.inst.Level}
	for _, p := range s.inst.Params {
		if p != nil {
			ref.Params = append(ref.Params, p.String())
		}
	}
	for _, a := range s.answer {
		ref.Answer = append(ref.Answer, a.String())
	}
	return Event{Tick: tick, Kind: EventReward, Organism: o.ID, Parent: o.Parent, Founder: o.Founder,
		Generation: o.Generation, GenomeHash: o.GenomeHash, Slot: o.Slot, Energy: o.Energy, Reward: pay, Task: ref}
}
