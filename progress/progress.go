// Package progress measures a run against the external scientific goal
// (docs/ARCH.md 32.1, 43.3; item 8.11.2): how close the niche records are to
// the exact maxima where those are known, how they compare with a random
// search where they are not, which share of the odd numbers the P1
// certificates cover, and where the run stands with respect to the goal.
package progress

//go:generate go run ./gen -max 36 -o sigma_table.go

import (
	"errors"
	"fmt"
	"math/big"
	"strconv"

	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/knowledge"
	"github.com/andysu/collatz-game/ledger"
	"github.com/andysu/collatz-game/tasks"
)

// ErrInconsistent is returned when a record exceeds the exact maximum of its
// niche: the table or the record is wrong.
var ErrInconsistent = errors.New("progress: a record exceeds the exact maximum")

// SigmaMax is the exact maximum of the first descent time over the odd
// numbers of one bit length, with the smallest number that reaches it.
type SigmaMax struct {
	Bits       int
	Sigma      uint64 // standard map: first_descent_time
	SigmaStart uint64
	OddSigma   uint64 // accelerated map: odd_first_descent_time
	OddStart   uint64
}

// Max returns the exact largest value of metric over the odd numbers n > 1
// whose bit length is in [lo, hi], and the smallest number that reaches it.
// ok is false for a metric without a table, for bit lengths beyond
// MaxTableBits and for a range without such numbers.
func Max(metric ledger.Metric, lo, hi int) (value, start uint64, ok bool) {
	if metric != ledger.FirstDescentTime && metric != ledger.OddFirstDescentTime {
		return 0, 0, false
	}
	lo = max(lo, 2) // n = 1 has no descent
	if hi > MaxTableBits || lo > hi {
		return 0, 0, false
	}
	for b := lo; b <= hi; b++ {
		r := sigmaTable[b-2]
		v, s := r.Sigma, r.SigmaStart
		if metric == ledger.OddFirstDescentTime {
			v, s = r.OddSigma, r.OddStart
		}
		if v > value { // bit lengths grow, so the first one reached is the smallest number
			value, start = v, s
		}
	}
	return value, start, true
}

// Niche is the progress of one niche.
type Niche struct {
	Metric   string  `json:"metric"`
	Bucket   uint    `json:"bucket"`
	MinBits  int     `json:"min_bits"` // bit lengths of the niche
	MaxBits  int     `json:"max_bits"`
	Record   string  `json:"record"`
	Start    string  `json:"start"`
	Max      string  `json:"max,omitempty"` // the exact maximum, where known
	MaxStart string  `json:"max_start,omitempty"`
	Progress float64 `json:"progress,omitempty"` // record / max
	Random   *Random `json:"random,omitempty"`   // the comparison with a random search, where no maximum is known
}

// Random is the best value a random search found in a niche.
type Random struct {
	Evaluations int     `json:"evaluations"`
	Best        string  `json:"best,omitempty"` // empty: no number of the search has a value in the niche
	BestStart   string  `json:"best_start,omitempty"`
	Advantage   float64 `json:"advantage,omitempty"` // record / best
	Beats       bool    `json:"beats"`               // the record is larger than the best of the search
}

// Depth is the coverage of the odd numbers by P1 certificates up to a depth.
type Depth struct {
	Depth     int     `json:"depth"`
	Certified int     `json:"certified"` // odd classes certified at exactly this depth
	Possible  string  `json:"possible"`  // odd classes whose first descent is at exactly this depth
	Covered   float64 `json:"covered"`   // share of the odd numbers in classes certified at depths ≤ depth
	Max       float64 `json:"max"`       // the largest share certificates of depths ≤ depth can cover
}

// Coverage are the P1 certificates of a run.
type Coverage struct {
	Certificates int     `json:"certificates"` // not rejected by cal -verify
	Rejected     int     `json:"rejected"`
	Even         int     `json:"even"`   // the class 0 mod 2, without odd numbers
	Beyond       int     `json:"beyond"` // deeper than MaxCoverageDepth, not in Depths
	Depths       []Depth `json:"depths"`
}

// MaxCoverageDepth bounds the depths of Coverage.
const MaxCoverageDepth = 1024

// Candidates count the candidates by their latest status.
type Candidates struct {
	Total      int `json:"total"`
	Unchecked  int `json:"unchecked"`  // observations
	Persisting int `json:"persisting"` // no descent with a larger budget either (cal -verify)
	Refuted    int `json:"refuted"`    // descended on a recheck
}

// Goal is where the run stands with respect to the main challenge
// (docs/ARCH.md 2.2): a counterexample, a proof, or neither yet.
type Goal struct {
	Counterexample string     `json:"counterexample"`
	Candidates     Candidates `json:"candidates"`
	Proof          string     `json:"proof"`
	Evolution      string     `json:"evolution"`
}

// RandomInfo describes the random search of a report.
type RandomInfo struct {
	Seed        uint64 `json:"seed"`
	Submissions uint64 `json:"submissions"`   // evaluations of the world
	Buckets     int    `json:"buckets"`       // buckets with records, among which they are split
	PerBucket   int    `json:"per_bucket"`    // evaluations of the search in each compared bucket
	Cap         int    `json:"cap,omitempty"` // the limit per bucket; 0: none
	Capped      bool   `json:"capped"`        // PerBucket was cut to Cap: the search had fewer evaluations than the world
}

// Report is the progress of a run at a tick.
type Report struct {
	Tick     uint64      `json:"tick"`
	Niches   []Niche     `json:"niches"`
	Coverage Coverage    `json:"coverage"`
	Goal     Goal        `json:"goal"`
	Random   *RandomInfo `json:"random,omitempty"` // only in a full report (Full)
}

// Input is the state of a run the report is made from.
type Input struct {
	Tick       uint64
	Records    []evaluator.NicheRecord
	BucketBits uint
	Knowledge  []knowledge.Entry // the archive; results first written after Tick are left out
	Population int
	P1Level    int // the open P1 level: certificates up to depth P1Level·tasks.BitsPerLevel are possible
}

// Short returns the report without the random search: exact progress where
// the maximum is known, the coverage and the goal.
func Short(in Input) (Report, error) {
	r := Report{Tick: in.Tick, Niches: []Niche{}}
	for _, nr := range in.Records {
		lo, hi := bitRange(nr.Bucket, in.BucketBits)
		n := Niche{Metric: string(nr.Metric), Bucket: nr.Bucket, MinBits: lo, MaxBits: hi, Record: nr.Value, Start: nr.Start.String()}
		if mx, start, ok := Max(nr.Metric, lo, hi); ok {
			v, err := strconv.ParseUint(nr.Value, 10, 64)
			if err != nil {
				return Report{}, fmt.Errorf("progress: record %q: %w", nr.Value, err)
			}
			if v > mx {
				return Report{}, fmt.Errorf("%w: %s %s of %s, the maximum of %d-%d bits is %d", ErrInconsistent, nr.Metric, nr.Value, n.Start, lo, hi, mx)
			}
			n.Max, n.MaxStart, n.Progress = strconv.FormatUint(mx, 10), strconv.FormatUint(start, 10), float64(v)/float64(mx)
		}
		r.Niches = append(r.Niches, n)
	}
	latest := results(in.Knowledge, in.Tick)
	cov, err := coverage(latest, in.P1Level*tasks.BitsPerLevel)
	if err != nil {
		return Report{}, err
	}
	r.Coverage = cov
	r.Goal = goal(latest, in.Population)
	return r, nil
}

// bitRange returns the bit lengths of a bucket.
func bitRange(bucket, width uint) (lo, hi int) {
	return int(bucket * width), int(bucket*width + width - 1)
}

// results returns the latest version of every result first written at or
// before tick.
func results(entries []knowledge.Entry, tick uint64) []knowledge.Entry {
	var out []knowledge.Entry
	for _, e := range knowledge.Latest(entries) {
		if e.Source.Tick <= tick {
			out = append(out, e)
		}
	}
	return out
}

func coverage(latest []knowledge.Entry, openDepth int) (Coverage, error) {
	c := Coverage{Depths: []Depth{}}
	certified := map[int]int{} // depth → odd classes
	deepest := 0
	for _, e := range latest {
		if e.Kind != knowledge.KindCertificate {
			continue
		}
		if e.Status == knowledge.Rejected {
			c.Rejected++
			continue
		}
		c.Certificates++
		class, ok := new(big.Int).SetString(e.Claim.Class, 10)
		switch {
		case !ok:
			return Coverage{}, fmt.Errorf("progress: certificate %d: class %q", e.ID, e.Claim.Class)
		case class.Bit(0) == 0:
			c.Even++
		case e.Claim.Depth > MaxCoverageDepth:
			c.Beyond++
		default:
			certified[e.Claim.Depth]++
			deepest = max(deepest, e.Claim.Depth)
		}
	}
	top := min(max(deepest, openDepth), MaxCoverageDepth)
	if top < 2 {
		return c, nil
	}
	counts := ClassCounts(top)
	covered, possible := new(big.Rat), new(big.Rat)
	for d := 2; d <= top; d++ {
		w := new(big.Rat).SetFrac(big.NewInt(1), new(big.Int).Lsh(big.NewInt(1), uint(d-1))) // one class mod 2^d of the odd numbers
		covered.Add(covered, new(big.Rat).Mul(w, new(big.Rat).SetInt64(int64(certified[d]))))
		possible.Add(possible, new(big.Rat).Mul(w, new(big.Rat).SetInt(counts[d])))
		cf, _ := covered.Float64()
		pf, _ := possible.Float64()
		c.Depths = append(c.Depths, Depth{Depth: d, Certified: certified[d], Possible: counts[d].String(), Covered: cf, Max: pf})
	}
	return c, nil
}

// ClassCounts returns, for every depth j ≤ top, the number of classes mod
// 2^j whose first descent under the Terras map is at step j (index j; index
// 0 is zero). Each parity vector of length j is the vector of exactly one
// class mod 2^j, so these are the vectors with 3^o < 2^j at step j and
// 3^o ≥ 2^i at every earlier step i, o counting the odd steps.
func ClassCounts(top int) []*big.Int {
	counts := make([]*big.Int, top+1)
	for i := range counts {
		counts[i] = new(big.Int)
	}
	// alive[o]: vectors of the current length with o odd steps that have not descended.
	alive := map[int]*big.Int{0: big.NewInt(1)}
	pow3Bits := []int{1} // bit length of 3^o
	for j := 1; j <= top; j++ {
		next := map[int]*big.Int{}
		add := func(o int, v *big.Int) {
			for len(pow3Bits) <= o {
				p := new(big.Int).Exp(big.NewInt(3), big.NewInt(int64(len(pow3Bits))), nil)
				pow3Bits = append(pow3Bits, p.BitLen())
			}
			if pow3Bits[o] <= j { // 3^o < 2^j: descends at step j
				counts[j].Add(counts[j], v)
				return
			}
			if next[o] == nil {
				next[o] = new(big.Int)
			}
			next[o].Add(next[o], v)
		}
		for o, v := range alive {
			add(o, v)   // even step
			add(o+1, v) // odd step
		}
		alive = next
	}
	return counts
}

func goal(latest []knowledge.Entry, population int) Goal {
	var c Candidates
	for _, e := range latest {
		if e.Kind != knowledge.KindCandidate {
			continue
		}
		c.Total++
		switch e.Status {
		case knowledge.Rejected:
			c.Refuted++
		case knowledge.Reproduced:
			c.Persisting++
		default:
			c.Unchecked++
		}
	}
	g := Goal{Candidates: c, Proof: "not applicable: the world does not produce proofs", Evolution: "continues"}
	switch open := c.Unchecked + c.Persisting; {
	case c.Total == 0:
		g.Counterexample = "not found: no candidates"
	case open == 0:
		g.Counterexample = fmt.Sprintf("not found: all %d candidates descended on a recheck", c.Total)
	default:
		g.Counterexample = fmt.Sprintf("not found: %d candidates did not descend within their budgets (%d also with a larger one); a finite budget proves nothing", open, c.Persisting)
	}
	if population == 0 {
		g.Evolution = "extinct"
	}
	return g
}
