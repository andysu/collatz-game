// Package evaluator is the trusted judge of CAL (HANDOFF.md sections 7, 9):
// it measures numbers submitted by organisms with the collatz core, charges
// the measurement cost, keeps per-niche records and writes new records to the
// discovery ledger after an independent reproduction.
//
// Organisms never call this package directly: the ecosystem passes their
// VM submissions here. Nothing an organism does can change the metrics, the
// reward rules or the ledger.
package evaluator

import (
	"cmp"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"time"

	"github.com/andysu/collatz-game/collatz"
	"github.com/andysu/collatz-game/ledger"
)

// ErrInvalidConfig is returned for inconsistent configuration.
var ErrInvalidConfig = errors.New("evaluator: invalid config")

// Config holds the evaluation parameters. Costs and rewards are in the same
// energy units as VM fuel.
type Config struct {
	Budget          uint64 `json:"budget"`             // collatz steps per Analyze call
	BucketBits      uint   `json:"bucket_bits"`        // width of a bit-length niche
	CostBase        uint64 `json:"cost_base"`          // charged for every submission
	CostPerWordStep uint64 `json:"cost_per_word_step"` // charged per step per 64-bit word of the peak
	RecordReward    uint64 `json:"record_reward"`      // paid for each new niche record
}

// DefaultConfig is the initial configuration.
var DefaultConfig = Config{Budget: 20_000, BucketBits: 1, CostBase: 10, CostPerWordStep: 1, RecordReward: 5_000}

// Validate checks the configuration.
func (c Config) Validate() error {
	switch {
	case c.Budget == 0 || c.BucketBits == 0:
		return fmt.Errorf("%w: budget and bucket_bits must be positive", ErrInvalidConfig)
	case c.Budget > 1<<24 || c.CostBase > 1<<20 || c.CostPerWordStep > 1<<20 || c.RecordReward > 1<<40:
		// Keeps Cost and Reward below 2^63 for numbers of up to 2^20 bits.
		return fmt.Errorf("%w: budget at most 2^24, cost_base and cost_per_word_step 2^20, record_reward 2^40", ErrInvalidConfig)
	}
	return nil
}

// Metrics rewarded by the evaluator. Each is recorded only when its value is
// final: a descent that happened, or a trajectory that reached 1 (peak_ratio
// is then the true peak ratio). Values therefore do not depend on the budget.
//
// Only odd start values are measured: for even n, C(n) = n/2 < n, so the
// first descent is always 1 and every other metric reduces to the odd part
// of n. Even submissions cost CostBase and never set records.
var Metrics = []ledger.Metric{
	ledger.FirstDescentTime,
	ledger.OddFirstDescentTime,
	ledger.TotalStoppingTime,
	ledger.PeakRatio,
}

// Niche is one record slot: a metric and a bit-length bucket of the start value.
type Niche struct {
	Metric ledger.Metric
	Bucket uint
}

// Record is the current best value of a niche.
type Record struct {
	Start *big.Int
	Value string   // canonical ledger value
	num   uint64   // integer metrics
	ratio *big.Rat // peak_ratio
}

// Sink receives new ledger records; *ledger.File and *ledger.Writer satisfy it.
type Sink interface {
	Append(ledger.Record) (ledger.Record, error)
}

// Submission is one number submitted by an organism.
type Submission struct {
	N        *big.Int
	Organism ledger.Provenance
}

// Outcome is the result of one evaluation.
type Outcome struct {
	Cost    uint64          // energy charged
	Reward  uint64          // energy paid for new records
	Records []ledger.Record // ledger records written for this submission
	// Undescended reports an odd n > 1 whose standard trajectory did not go
	// below n within the budget: a candidate for a recheck with a larger
	// budget (a non-descending trajectory would refute the conjecture).
	Undescended bool
}

// Evaluator keeps the niche records. It is not safe for concurrent use.
type Evaluator struct {
	cfg  Config
	sink Sink
	now  func() time.Time
	best map[Niche]Record
}

// New creates an evaluator. prior are the records already in the ledger
// (e.g. from ledger.OpenFile); the best value per niche is rebuilt from those
// of the evaluator's metrics. now supplies record timestamps.
func New(cfg Config, sink Sink, now func() time.Time, prior []ledger.Record) (*Evaluator, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	e := &Evaluator{cfg: cfg, sink: sink, now: now, best: map[Niche]Record{}}
	for _, r := range prior {
		start, ok := new(big.Int).SetString(r.Start, 10)
		if !ok || !isRewarded(r.Metric) || r.Map != metricMap(r.Metric).String() || start.Bit(0) == 0 {
			continue // not a record this evaluator would have written
		}
		cand, err := parseValue(r.Metric, r.Value)
		if err != nil {
			return nil, fmt.Errorf("evaluator: prior record %d: %w", r.Seq, err)
		}
		cand.Start = start
		n := e.niche(r.Metric, start)
		if cur, ok := e.best[n]; !ok || better(r.Metric, cand, cur) {
			e.best[n] = cand
		}
	}
	return e, nil
}

// metricMap is the map the evaluator measures a metric with.
func metricMap(m ledger.Metric) collatz.Map {
	if m == ledger.OddFirstDescentTime {
		return collatz.Accelerated
	}
	return collatz.Standard
}

func isRewarded(m ledger.Metric) bool {
	for _, x := range Metrics {
		if x == m {
			return true
		}
	}
	return false
}

func (e *Evaluator) niche(m ledger.Metric, n *big.Int) Niche {
	return Niche{Metric: m, Bucket: uint(n.BitLen()) / e.cfg.BucketBits}
}

// Best returns the current record of a niche.
func (e *Evaluator) Best(n Niche) (Record, bool) {
	r, ok := e.best[n]
	return r, ok
}

// Niches returns the number of filled niches.
func (e *Evaluator) Niches() int { return len(e.best) }

// NicheRecord is a niche with its current record.
type NicheRecord struct {
	Niche
	Record
}

// Records returns the record of every filled niche, ordered by the metric
// (in the order of Metrics) and then by the bucket.
func (e *Evaluator) Records() []NicheRecord {
	out := make([]NicheRecord, 0, len(e.best))
	for n, r := range e.best {
		out = append(out, NicheRecord{n, r})
	}
	slices.SortFunc(out, func(a, b NicheRecord) int {
		if a.Metric != b.Metric {
			return slices.Index(Metrics, a.Metric) - slices.Index(Metrics, b.Metric)
		}
		return cmp.Compare(a.Bucket, b.Bucket)
	})
	return out
}

// BucketBits is the width of a bit-length niche.
func (e *Evaluator) BucketBits() uint { return e.cfg.BucketBits }

func parseValue(m ledger.Metric, v string) (Record, error) {
	if m == ledger.PeakRatio {
		q, ok := new(big.Rat).SetString(v)
		if !ok {
			return Record{}, fmt.Errorf("bad ratio %q", v)
		}
		return Record{Value: v, ratio: q}, nil
	}
	u, err := strconv.ParseUint(v, 10, 64)
	if err != nil {
		return Record{}, err
	}
	return Record{Value: v, num: u}, nil
}

func better(m ledger.Metric, a, b Record) bool {
	if m == ledger.PeakRatio {
		return a.ratio.Cmp(b.ratio) > 0
	}
	return a.num > b.num
}

// meaningful rejects trivial values: zero steps, or no rise above the start.
func meaningful(m ledger.Metric, r Record) bool {
	if m == ledger.PeakRatio {
		return r.ratio.Cmp(big.NewRat(1, 1)) > 0
	}
	return r.num > 0
}

type candidate struct {
	metric ledger.Metric
	mp     collatz.Map
	rec    Record
}

// Evaluate measures one submission. The cost is always charged, also when no
// record is set; a non-positive or even number costs CostBase only. A
// submission that beats the current value of a niche (strictly) sets a
// record: the claim is reproduced through ledger.Reproduce, appended to the
// sink and rewarded.
//
// On error the Outcome is still valid and must be applied: Cost is the full
// cost, and Reward and Records cover exactly the records that reached the
// sink (including one the sink stored but reported as not durable).
func (e *Evaluator) Evaluate(s Submission) (Outcome, error) {
	out := Outcome{Cost: e.cfg.CostBase}
	if s.N == nil || s.N.Sign() <= 0 || s.N.Bit(0) == 0 {
		return out, nil
	}
	n := new(big.Int).Set(s.N)

	std, err := collatz.Analyze(n, collatz.Standard, e.cfg.Budget)
	if err != nil {
		return out, err
	}
	out.Undescended = !std.Descended && n.Cmp(big.NewInt(1)) > 0
	steps := std.Steps
	peak := std.PeakValue
	var cands []candidate
	if std.Descended { // n is odd, so this is at least 3 steps
		cands = append(cands, candidate{ledger.FirstDescentTime, collatz.Standard, Record{num: std.FirstDescentTime}})
	}
	if std.Reached1 {
		cands = append(cands,
			candidate{ledger.TotalStoppingTime, collatz.Standard, Record{num: std.StoppingTime}},
			candidate{ledger.PeakRatio, collatz.Standard, Record{ratio: std.PeakRatio()}})
	}
	acc, err := collatz.Analyze(n, collatz.Accelerated, e.cfg.Budget)
	if err != nil {
		return out, err
	}
	steps += acc.Steps
	if acc.Descended {
		cands = append(cands, candidate{ledger.OddFirstDescentTime, collatz.Accelerated, Record{num: acc.FirstDescentTime}})
	}
	words := uint64(peak.BitLen())/64 + 1
	out.Cost += e.cfg.CostPerWordStep * steps * words

	for _, c := range cands {
		c.rec.Start = n
		if c.metric == ledger.PeakRatio {
			c.rec.Value = c.rec.ratio.String()
		} else {
			c.rec.Value = strconv.FormatUint(c.rec.num, 10)
		}
		if !meaningful(c.metric, c.rec) {
			continue
		}
		nc := e.niche(c.metric, n)
		if cur, ok := e.best[nc]; ok && !better(c.metric, c.rec, cur) {
			continue
		}
		stored, err := e.record(c, s.Organism, out.Cost)
		if stored.Hash != "" { // the record is in the ledger, even if err != nil
			e.best[nc] = c.rec
			out.Reward += e.cfg.RecordReward
			out.Records = append(out.Records, stored)
		}
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func (e *Evaluator) record(c candidate, org ledger.Provenance, cost uint64) (ledger.Record, error) {
	r := ledger.Record{
		RecordedAt:  e.now(),
		Start:       c.rec.Start.String(),
		Map:         c.mp.String(),
		Metric:      c.metric,
		Value:       c.rec.Value,
		Budget:      e.cfg.Budget,
		Status:      ledger.Empirical,
		ComputeCost: cost,
		Organism:    org,
	}
	if err := ledger.Reproduce(r); err != nil {
		return ledger.Record{}, fmt.Errorf("evaluator: record not reproduced: %w", err)
	}
	r.Verifications = []ledger.Verification{{By: "ledger.Reproduce", OK: true}}
	stored, err := e.sink.Append(r)
	if err != nil {
		err = fmt.Errorf("evaluator: sink: %w", err)
	}
	return stored, err
}
