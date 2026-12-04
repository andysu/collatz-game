package ecosystem

import (
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/andysu/collatz-game/collatz"
	"github.com/andysu/collatz-game/tasks"
	"github.com/andysu/collatz-game/vm"
)

// c1Solver requests C1 tasks at the highest open level until refused and
// answers each with σ(n) computed by stepping C until it goes below n.
var c1Solver = []vm.Instr{
	{Op: vm.SET, A: 1, Imm: int64(tasks.C1)},
	{Op: vm.LEVEL, A: 2, B: 1},
	{Op: vm.SET, A: 9, Imm: 1},
	{Op: vm.TASK, A: 4, B: 1, C: 2}, // 3: r4 = status, r5 = n
	{Op: vm.JZ, A: 4, Imm: 13},
	{Op: vm.MOV, A: 7, B: 5},
	{Op: vm.SET, A: 8, Imm: 0},
	{Op: vm.COL, A: 7, B: 7}, // 7
	{Op: vm.ADD, A: 8, B: 8, C: 9},
	{Op: vm.JLT, A: 7, B: 5, Imm: 11},
	{Op: vm.JMP, Imm: 7},
	{Op: vm.ANSWER, A: 8}, // 11
	{Op: vm.JMP, Imm: 3},
	{Op: vm.HALT}, // 13
}

// s3Solver answers one S3 task at level 1: (2m-1)/3 if m = 2 mod 3, else 0.
var s3Solver = []vm.Instr{
	{Op: vm.SET, A: 1, Imm: int64(tasks.S3)},
	{Op: vm.SET, A: 2, Imm: 1},
	{Op: vm.TASK, A: 4, B: 1, C: 2}, // r5 = m
	{Op: vm.SET, A: 10, Imm: 3},
	{Op: vm.MOD, A: 11, B: 5, C: 10},
	{Op: vm.SET, A: 12, Imm: 2},
	{Op: vm.JEQ, A: 11, B: 12, Imm: 10},
	{Op: vm.SET, A: 8, Imm: 0},
	{Op: vm.ANSWER, A: 8},
	{Op: vm.HALT},
	{Op: vm.ADD, A: 8, B: 5, C: 5}, // 10
	{Op: vm.SET, A: 13, Imm: 1},
	{Op: vm.SUB, A: 8, B: 8, C: 13},
	{Op: vm.DIV, A: 8, B: 8, C: 10},
	{Op: vm.ANSWER, A: 8},
	{Op: vm.HALT},
}

func countKind(events []Event, kind string) (n int, sum int64) {
	for _, e := range events {
		if e.Kind == kind {
			n++
			sum += e.Reward
		}
	}
	return
}

// Two correct answers share the family pool in proportion to their levels,
// up to reward_cap per level.
func TestPoolShares(t *testing.T) {
	for _, tc := range []struct{ cap, want int64 }{{5_000, 500}, {100, 100}} {
		cfg := smallConfig()
		cfg.Tasks.Weights = PerFamily{C1: 1}
		cfg.Tasks.Pool, cfg.Tasks.RewardCap, cfg.Tasks.MaxTasks = 1_000, tc.cap, 1
		w, sink, _ := emptyWorld(t, cfg)
		a := place(w, c1Solver, 50_000, 3)
		b := place(w, c1Solver, 50_000, 7)
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
		s := w.Stats()
		n, sum := countKind(sink.events, EventReward)
		if a.Earned != tc.want || b.Earned != tc.want || s.PoolPaid != 2*tc.want || n != 2 || sum != 2*tc.want {
			t.Fatalf("cap %d: earned %d %d, pool paid %d, %d reward events (%d)", tc.cap, a.Earned, b.Earned, s.PoolPaid, n, sum)
		}
		if c := s.Tasks.C1; c.Requests != 4 || c.Issued != 2 || c.Correct != 2 || c.Wrong != 0 || c.Rewarded != 2 || c.Paid != 2*tc.want {
			t.Fatalf("C1 counters %+v", c)
		}
		checkInvariants(t, w)
	}
}

// Request and verification prices are paid as fuel and counted apart from
// compute; refused requests are paid too.
func TestTaskPrices(t *testing.T) {
	cfg := smallConfig()
	cfg.Upkeep, cfg.GenomeUpkeep = 0, 0
	cfg.Tasks.Weights.P1 = 0
	w, _, _ := emptyWorld(t, cfg)
	o := place(w, s3Solver, 50_000, 0)
	// P1 is disabled: one refused request.
	place(w, []vm.Instr{{Op: vm.SET, A: 1, Imm: int64(tasks.P1)}, {Op: vm.SET, A: 2, Imm: 1},
		{Op: vm.TASK, A: 4, B: 1, C: 2}, {Op: vm.HALT}}, 50_000, 1)
	if err := w.Step(); err != nil {
		t.Fatal(err)
	}
	s := w.Stats()
	tc := cfg.Tasks
	if s.RequestCosts != 2*tc.RequestPrice || s.VerifyCosts != tc.VerifyPrice.S3 {
		t.Fatalf("request costs %d, verify costs %d", s.RequestCosts, s.VerifyCosts)
	}
	if s.Tasks.S3.Correct != 1 || s.Tasks.P1.Requests != 1 || s.Tasks.P1.Issued != 0 || s.Tasks.P1.Level != 0 || o.Earned == 0 {
		t.Fatalf("%+v, earned %d", s.Tasks, o.Earned)
	}
	checkInvariants(t, w)
}

// solverWorld has C1 solvers that also feed their mutated descendants.
func solverWorld(t *testing.T) (*World, *memSink) {
	t.Helper()
	cfg := smallConfig()
	cfg.MaxAge = 60
	cfg.ReproduceThreshold, cfg.BirthCost, cfg.CopyCost = 20_000, 500, 5
	cfg.Tasks.LevelWindow, cfg.Tasks.LevelMinAttempts = 20, 20
	cfg.Tasks.Weights = PerFamily{C1: 1}
	w, sink, _ := emptyWorld(t, cfg)
	place(w, c1Solver, 20_000, 10)
	place(w, c1Solver, 20_000, 90)
	return w, sink
}

// A world of task solvers lives on the pool: no immigrants, and records (set
// only by mutants that submit numbers) are a small part of the income.
func TestSolversLiveOnThePool(t *testing.T) {
	w, sink := solverWorld(t)
	for i := 0; i < 300; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
		checkInvariants(t, w)
		if w.Stats().Population == 0 {
			t.Fatalf("extinct at tick %d", i+1)
		}
	}
	s := w.Stats()
	n, sum := countKind(sink.events, EventReward)
	levels, _ := countKind(sink.events, EventLevel)
	if s.Births < 20 || s.Population < 10 || s.PoolPaid != sum || uint64(n) != s.Tasks.C1.Rewarded ||
		s.Tasks.C1.Level < 2 || levels != s.Tasks.C1.Level-1 {
		t.Fatalf("%+v; %d reward events, %d level events", s, n, levels)
	}
	if s.Rewards*10 > s.PoolPaid {
		t.Fatalf("records %d outweigh the pool %d", s.Rewards, s.PoolPaid)
	}
	replayLog(t, w, sink.events)
}

// The execution phase does not depend on the order of runs, also with tasks.
func TestOrderIndependenceWithTasks(t *testing.T) {
	run := func(perm uint64) string {
		w, _ := solverWorld(t)
		if perm != 0 {
			w.permuteRuns = rand.New(rand.NewPCG(perm, perm))
		}
		for i := 0; i < 150; i++ {
			if err := w.Step(); err != nil {
				t.Fatal(err)
			}
		}
		if w.Stats().PoolPaid == 0 {
			t.Fatal("no pool payments")
		}
		return w.StateHash()
	}
	want := run(0)
	for _, p := range []uint64{1, 2} {
		if run(p) != want {
			t.Fatalf("permutation %d changed the world", p)
		}
	}
}

// A level opens only when enough answers at the highest open level are correct.
func TestLevels(t *testing.T) {
	cfg := smallConfig()
	cfg.Tasks.Weights = PerFamily{C1: 1}
	cfg.Tasks.LevelWindow, cfg.Tasks.LevelMinAttempts, cfg.Tasks.LevelUpPercent, cfg.Tasks.MaxLevel = 5, 10, 60, 3
	w, sink, _ := emptyWorld(t, cfg)
	o := place(w, c1Solver, 1_000_000, 0) // 4 correct answers per tick at the top level
	for i := 0; i < 4; i++ {
		w.Step()
	}
	if l := w.Stats().Tasks.C1.Level; l != 1 {
		t.Fatalf("level %d before the window ends", l)
	}
	w.Step() // tick 5: 20 correct of 20
	if l := w.Stats().Tasks.C1.Level; l != 2 {
		t.Fatalf("level %d after the window", l)
	}
	for i := 0; i < 20; i++ {
		w.Step()
	}
	if l := w.Stats().Tasks.C1.Level; l != 3 || o.Energy <= 0 {
		t.Fatalf("level %d; max_level is 3", l)
	}
	if n, _ := countKind(sink.events, EventLevel); n != 2 {
		t.Fatalf("%d level events", n)
	}
	// Wrong answers keep the level closed.
	cfg.Tasks.MaxLevel = 64
	w2, _, _ := emptyWorld(t, cfg)
	wrong := append([]vm.Instr(nil), c1Solver...)
	wrong[6] = vm.Instr{Op: vm.SET, A: 8, Imm: 5} // starts counting at 5: always off by 5
	place(w2, wrong, 90_000, 0)                   // below the reproduction threshold: no descendants
	for i := 0; i < 20; i++ {
		w2.Step()
	}
	if s := w2.Stats().Tasks.C1; s.Level != 1 || s.Wrong != 80 || s.Correct != 0 {
		t.Fatalf("%+v", s)
	}
}

// Parameters beyond the VM bit limit cannot reach the registers: max_level is
// validated against vm.max_bits.
func TestTaskConfigValidate(t *testing.T) {
	mod := func(f func(*Config)) Config { c := DefaultConfig; f(&c); return c }
	for name, c := range map[string]Config{
		"certificate reward": mod(func(c *Config) { c.Tasks.CertReward = -1 }),
		"negative weight":    mod(func(c *Config) { c.Tasks.Weights.C1 = -1 }),
		"pool":               mod(func(c *Config) { c.Tasks.Pool = -1 }),
		"request price":      mod(func(c *Config) { c.Tasks.RequestPrice = 1<<20 + 1 }),
		"reward cap":         mod(func(c *Config) { c.Tasks.RewardCap = -1 }),
		"max tasks":          mod(func(c *Config) { c.Tasks.MaxTasks = 65 }),
		"max level 0":        mod(func(c *Config) { c.Tasks.MaxLevel = 0 }),
		"max level bits":     mod(func(c *Config) { c.Tasks.MaxLevel = int(c.VM.MaxBits) / 8 }),
		"window":             mod(func(c *Config) { c.Tasks.LevelWindow = 0 }),
		"percent":            mod(func(c *Config) { c.Tasks.LevelUpPercent = 100 }),
		"answered capacity":  mod(func(c *Config) { c.Tasks.AnsweredCapacity = 0 }),
		"attempts":           mod(func(c *Config) { c.Tasks.LevelMinAttempts = 0 }),
	} {
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := mod(func(c *Config) { c.Tasks.Weights = PerFamily{} }).Validate(); err != nil {
		t.Fatalf("no families: %v", err)
	}
}

// An instance earns once in a run (ARCH 14.4): at level 1 C1 has 64
// instances, so solvers kept at level 1 are paid at most 64 times and the
// other correct answers are known.
func TestKnownInstances(t *testing.T) {
	cfg := smallConfig()
	cfg.Tasks.Weights = PerFamily{C1: 1}
	cfg.Tasks.MaxLevel = 1
	w, _, _ := emptyWorld(t, cfg)
	place(w, c1Solver, 1_000_000, 0)
	for i := 0; i < 100; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
	}
	c := w.Stats().Tasks.C1
	if c.Rewarded > 64 || c.Rewarded+c.Known != c.Correct || c.Known == 0 {
		t.Fatalf("%+v", c)
	}
	checkInvariants(t, w)

	// Without payments no instance becomes known for later ticks; only repeats
	// within one tick count as known.
	cfg.Tasks.Pool = 0
	w2, _, _ := emptyWorld(t, cfg)
	place(w2, c1Solver, 1_000_000, 0)
	for i := 0; i < 50; i++ {
		if err := w2.Step(); err != nil {
			t.Fatal(err)
		}
	}
	if c := w2.Stats().Tasks.C1; c.Correct == 0 || c.Known*2 >= c.Correct || c.Rewarded != 0 || len(w2.answered.ring) != 0 {
		t.Fatalf("pool 0: %+v", c)
	}
}

// The set of paid instances forgets the oldest first.
func TestAnsweredSetEviction(t *testing.T) {
	a := newAnsweredSet(2)
	k := func(b byte) instanceKey { return instanceKey{b} }
	a.add(k(1))
	a.add(k(2))
	a.add(k(1)) // already there: no change
	a.add(k(3)) // forgets 1
	if a.has(k(1)) || !a.has(k(2)) || !a.has(k(3)) || len(a.keys) != 2 {
		t.Fatalf("%v", a.keys)
	}
}

// When two organisms answer the same new instance in one tick, the smaller ID
// is paid and the other answer counts as known.
func TestSameInstanceSmallerID(t *testing.T) {
	cfg := smallConfig()
	cfg.Tasks.Weights = PerFamily{C1: 1}
	w, _, _ := emptyWorld(t, cfg)
	a := place(w, c1Solver, 50_000, 3)
	b := place(w, c1Solver, 50_000, 7)
	inst := tasks.Instance{Family: tasks.C1, Level: 1, Params: [2]*big.Int{big.NewInt(27)}}
	s := success{inst: inst, key: keyOf(inst, nil), answer: []*big.Int{big.NewInt(96)}}
	envs := []*taskEnv{{w: w, o: a, successes: []success{s}}, {w: w, o: b, successes: []success{s}}}
	if err := w.payPool(envs); err != nil {
		t.Fatal(err)
	}
	if c := w.stats.Tasks.C1; a.Earned == 0 || b.Earned != 0 || c.Rewarded != 1 || c.Known != 1 || !w.answered.has(s.key) {
		t.Fatalf("earned %d %d, %+v", a.Earned, b.Earned, c)
	}
}

// A level opens only when the success share exceeds the threshold (ARCH 22.7
// item 6), and a request limit counts refused requests too.
func TestLevelThresholdAndRequestLimit(t *testing.T) {
	cfg := smallConfig()
	cfg.Tasks.Weights = PerFamily{C1: 1}
	cfg.Tasks.LevelMinAttempts, cfg.Tasks.LevelUpPercent = 10, 50
	w, _, _ := emptyWorld(t, cfg)
	for _, tc := range []struct {
		correct uint64
		open    int
	}{{5, 1}, {6, 2}} {
		w.levels[tasks.C1] = levelState{open: 1, attempts: 10, correct: tc.correct}
		if err := w.updateLevels(); err != nil {
			t.Fatal(err)
		}
		if w.levels[tasks.C1].open != tc.open {
			t.Fatalf("%d of 10 correct: level %d", tc.correct, w.levels[tasks.C1].open)
		}
	}

	cfg.Tasks.MaxTasks = 2
	w2, _, _ := emptyWorld(t, cfg)
	// Two requests of the disabled P1, then C1: the third request is refused.
	place(w2, []vm.Instr{{Op: vm.SET, A: 1, Imm: int64(tasks.P1)}, {Op: vm.SET, A: 2, Imm: 1},
		{Op: vm.TASK, A: 4, B: 1, C: 2}, {Op: vm.TASK, A: 4, B: 1, C: 2},
		{Op: vm.SET, A: 1, Imm: int64(tasks.C1)}, {Op: vm.TASK, A: 4, B: 1, C: 2}, {Op: vm.HALT}}, 50_000, 0)
	if err := w2.Step(); err != nil {
		t.Fatal(err)
	}
	if s := w2.Stats().Tasks; s.P1.Requests != 2 || s.C1.Requests != 1 || s.C1.Issued != 0 {
		t.Fatalf("%+v", s)
	}
}

// An R2 instance earns once, whichever of its solutions is given.
func TestR2Instance(t *testing.T) {
	cfg := smallConfig()
	cfg.Tasks.MaxTasks = 64
	w, _, _ := emptyWorld(t, cfg)
	w.levels[tasks.R2].open = 2
	o := place(w, c1Solver, 50_000, 0)
	e := &taskEnv{w: w, o: o, energy: big.NewInt(o.Energy)}
	var sols []*big.Int
	for len(sols) < 2 {
		p, ok := e.Task(big.NewInt(int64(tasks.R2)), big.NewInt(2))
		if !ok {
			t.Fatal("refused")
		}
		sols = sols[:0]
		for x := int64(1); x < 256; x += 2 {
			n := new(big.Int).Add(p[0], big.NewInt(x))
			if s, _ := tasks.Sigma(n, tasks.SigmaBudget); s >= p[1].Uint64() {
				sols = append(sols, n)
			}
		}
	}
	inst := *e.open
	if code := e.Answer([]*big.Int{sols[0]}); code != vm.AnswerReward {
		t.Fatalf("first solution: code %d", code)
	}
	e.open = &inst
	if code := e.Answer([]*big.Int{sols[1]}); code != vm.AnswerKnown {
		t.Fatalf("second solution: code %d", code)
	}
	if len(e.successes) != 1 || e.stats.R2.Correct != 2 || e.stats.R2.Known != 1 {
		t.Fatalf("%d successes, %+v", len(e.successes), e.stats.R2)
	}
}

// Answers of several values reach the checker: C5 through the world's Env.
func TestC5ThroughEnv(t *testing.T) {
	cfg := smallConfig()
	w, _, _ := emptyWorld(t, cfg)
	o := place(w, c1Solver, 50_000, 0)
	e := &taskEnv{w: w, o: o, energy: big.NewInt(o.Energy)}
	p, ok := e.Task(big.NewInt(int64(tasks.C5)), big.NewInt(1))
	if !ok || e.AnswerLen() != 3 {
		t.Fatalf("issued %v, answer length %d", ok, e.AnswerLen())
	}
	blk, err := collatz.Block(p[0])
	if err != nil {
		t.Fatal(err)
	}
	if code := e.Answer([]*big.Int{big.NewInt(int64(blk.A)), big.NewInt(int64(blk.Q)), blk.W}); code != vm.AnswerReward {
		t.Fatalf("code %d", code)
	}
}

// p1Prover submits the certificate of the class 1 mod 4: T^2(n) = (3n+1)/4,
// vector 01, threshold 2.
var p1Prover = []vm.Instr{
	{Op: vm.SET, A: 1, Imm: int64(tasks.P1)}, {Op: vm.SET, A: 2, Imm: 1},
	{Op: vm.TASK, A: 4, B: 1, C: 2},
	{Op: vm.SET, A: 8, Imm: 1}, {Op: vm.SET, A: 9, Imm: 2}, {Op: vm.SET, A: 10, Imm: 2},
	{Op: vm.SET, A: 11, Imm: 1}, {Op: vm.SET, A: 12, Imm: 2},
	{Op: vm.ANSWER, A: 8}, {Op: vm.HALT},
}

// A P1 certificate earns certificate_reward once, outside the pool and as a
// discovery reward: the smaller ID in the tick, nobody afterwards.
func TestCertificateReward(t *testing.T) {
	cfg := smallConfig()
	w, sink, _ := emptyWorld(t, cfg)
	a := place(w, p1Prover, 50_000, 3)
	b := place(w, p1Prover, 50_000, 7)
	for i := 0; i < 2; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
	}
	s := w.Stats()
	p := s.Tasks.P1
	n, sum := countKind(sink.events, EventReward)
	if a.Earned != cfg.Tasks.CertReward || b.Earned != 0 || p.Correct != 4 || p.Known != 3 || p.Rewarded != 1 ||
		p.Paid != cfg.Tasks.CertReward || s.PoolPaid != 0 || s.Rewards != cfg.Tasks.CertReward || n != 1 || sum != cfg.Tasks.CertReward ||
		len(w.certified.keys) != 1 {
		t.Fatalf("earned %d %d, %+v, pool %d, rewards %d, %d events", a.Earned, b.Earned, p, s.PoolPaid, s.Rewards, n)
	}
	// One certificate event, before its reward, with the certificate.
	var kinds []string
	for _, e := range sink.events {
		if e.Kind == EventCertificate || e.Kind == EventReward {
			kinds = append(kinds, e.Kind)
		}
		if e.Kind == EventCertificate && (e.Organism != a.ID || e.Task == nil || strings.Join(e.Task.Answer, " ") != "1 2 2 1 2") {
			t.Fatalf("certificate event %+v", e)
		}
	}
	if strings.Join(kinds, " ") != "certificate reward" {
		t.Fatalf("events %v", kinds)
	}
	// Without certificate_reward the certificate is still reported.
	cfg.Tasks.CertReward = 0
	w, sink, _ = emptyWorld(t, cfg)
	place(w, p1Prover, 50_000, 3)
	if err := w.Step(); err != nil {
		t.Fatal(err)
	}
	if n, _ := countKind(sink.events, EventCertificate); n != 1 {
		t.Fatalf("%d certificate events without a reward", n)
	}
	checkInvariants(t, w)
	if DefaultTasks.Weights.poolSum() != 6 {
		t.Fatalf("the P1 weight must not dilute the pool: ΣW = %d", DefaultTasks.Weights.poolSum())
	}
}
