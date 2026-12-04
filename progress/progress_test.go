package progress

import (
	"context"
	"errors"
	"math/big"
	"reflect"
	"testing"

	"github.com/andysu/collatz-game/collatz"
	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/knowledge"
	"github.com/andysu/collatz-game/ledger"
)

// The table agrees with collatz.Analyze over every odd number of up to 16 bits.
func TestTableAgreesWithAnalyze(t *testing.T) {
	if len(sigmaTable) != MaxTableBits-1 {
		t.Fatalf("table has %d rows for bits 2..%d", len(sigmaTable), MaxTableBits)
	}
	for b := 2; b <= 16; b++ {
		var want SigmaMax
		want.Bits = b
		for n := int64(1)<<(b-1) | 1; n < int64(1)<<b; n += 2 {
			s, err := collatz.Analyze(big.NewInt(n), collatz.Standard, 1<<20)
			if err != nil || !s.Descended {
				t.Fatalf("%d: %v %v", n, err, s.Descended)
			}
			a, err := collatz.Analyze(big.NewInt(n), collatz.Accelerated, 1<<20)
			if err != nil || !a.Descended {
				t.Fatalf("%d: %v %v", n, err, a.Descended)
			}
			if s.FirstDescentTime > want.Sigma {
				want.Sigma, want.SigmaStart = s.FirstDescentTime, uint64(n)
			}
			if a.FirstDescentTime > want.OddSigma {
				want.OddSigma, want.OddStart = a.FirstDescentTime, uint64(n)
			}
		}
		if got := sigmaTable[b-2]; got != want {
			t.Errorf("bits %d: table %+v, computed %+v", b, got, want)
		}
	}
}

func TestMax(t *testing.T) {
	for _, c := range []struct {
		m        ledger.Metric
		lo, hi   int
		v, start uint64
		ok       bool
	}{
		{ledger.FirstDescentTime, 5, 5, 96, 27, true},
		{ledger.OddFirstDescentTime, 5, 5, 37, 27, true},
		{ledger.FirstDescentTime, 0, 7, 96, 27, true}, // n = 1 has no descent
		{ledger.FirstDescentTime, 9, 11, 132, 703, true},
		{ledger.FirstDescentTime, 0, 1, 0, 0, false},
		{ledger.FirstDescentTime, MaxTableBits, MaxTableBits + 1, 0, 0, false},
		{ledger.TotalStoppingTime, 5, 5, 0, 0, false},
		{ledger.PeakRatio, 5, 5, 0, 0, false},
	} {
		v, start, ok := Max(c.m, c.lo, c.hi)
		if v != c.v || start != c.start || ok != c.ok {
			t.Errorf("Max(%s, %d, %d) = %d, %d, %v; want %d, %d, %v", c.m, c.lo, c.hi, v, start, ok, c.v, c.start, c.ok)
		}
	}
}

// ClassCounts agrees with the known counts and with running every class.
func TestClassCounts(t *testing.T) {
	got := ClassCounts(16)
	for j, w := range []int64{0, 1, 1, 0, 1, 2, 0, 3, 7, 0, 12, 0, 30} {
		if got[j].Int64() != w {
			t.Errorf("depth %d: %s classes, want %d", j, got[j], w)
		}
	}
	for j := 1; j <= 16; j++ {
		count := 0
		for c := int64(0); c < 1<<j; c++ {
			x, pow3 := c+1<<j, big.NewInt(1) // the representative has the parities of the class for j steps
			first := 0
			for i := 1; i <= j && first == 0; i++ {
				if x%2 == 1 {
					x, pow3 = (3*x+1)/2, pow3.Mul(pow3, big.NewInt(3))
				} else {
					x /= 2
				}
				if pow3.BitLen() <= i {
					first = i
				}
			}
			if first == j {
				count++
			}
		}
		if got[j].Int64() != int64(count) {
			t.Errorf("depth %d: %s classes, running them gives %d", j, got[j], count)
		}
	}
}

func rec(m ledger.Metric, bucket uint, start int64, value string) evaluator.NicheRecord {
	r := evaluator.NicheRecord{Niche: evaluator.Niche{Metric: m, Bucket: bucket}}
	r.Start, r.Value = big.NewInt(start), value
	return r
}

func entry(id uint64, kind string, st knowledge.Status, tick uint64, c knowledge.Claim) knowledge.Entry {
	return knowledge.Entry{Seq: id, ID: id, Version: 1, Kind: kind, Status: st, Claim: c, Source: knowledge.Source{Tick: tick}}
}

func cert(class string, depth int) knowledge.Claim {
	return knowledge.Claim{Class: class, Depth: depth}
}

func TestShort(t *testing.T) {
	ents := []knowledge.Entry{
		entry(0, knowledge.KindCertificate, knowledge.Tested, 1, cert("1", 2)),
		entry(1, knowledge.KindCertificate, knowledge.Tested, 2, cert("3", 4)),
		entry(2, knowledge.KindCertificate, knowledge.Tested, 2, cert("0", 1)),
		entry(3, knowledge.KindCertificate, knowledge.Tested, 3, cert("11", 5)),  // rejected below
		entry(4, knowledge.KindCertificate, knowledge.Tested, 99, cert("11", 7)), // after the tick
		entry(5, knowledge.KindCandidate, knowledge.Observation, 4, knowledge.Claim{Number: "27"}),
		entry(6, knowledge.KindCandidate, knowledge.Observation, 4, knowledge.Claim{Number: "31"}),
		entry(7, knowledge.KindCandidate, knowledge.Observation, 4, knowledge.Claim{Number: "41"}),
	}
	ver := func(prev knowledge.Entry, seq uint64, st knowledge.Status) knowledge.Entry {
		e := knowledge.Next(prev)
		e.Seq, e.Status = seq, st
		return e
	}
	ents = append(ents, ver(ents[3], 8, knowledge.Rejected), ver(ents[6], 9, knowledge.Reproduced), ver(ents[7], 10, knowledge.Rejected))
	in := Input{
		Tick: 10, BucketBits: 1, Knowledge: ents, Population: 5, P1Level: 0,
		Records: []evaluator.NicheRecord{
			rec(ledger.FirstDescentTime, 5, 27, "96"),
			rec(ledger.OddFirstDescentTime, 10, 541, "25"),
			rec(ledger.FirstDescentTime, MaxTableBits+1, 1<<MaxTableBits|3, "6"),
			rec(ledger.PeakRatio, 5, 27, "9232/27"),
		},
	}
	r, err := Short(in)
	if err != nil {
		t.Fatal(err)
	}
	if n := r.Niches[0]; n.Max != "96" || n.MaxStart != "27" || n.Progress != 1 || n.MinBits != 5 || n.MaxBits != 5 {
		t.Errorf("niche 0: %+v", n)
	}
	if n := r.Niches[1]; n.Max != "51" || n.MaxStart != "703" || n.Progress != 25.0/51 {
		t.Errorf("niche 1: %+v", n)
	}
	if n := r.Niches[2]; n.Max != "" || n.Progress != 0 || n.Random != nil {
		t.Errorf("niche 2: %+v", n)
	}
	if r.Random != nil || r.Niches[3].Max != "" {
		t.Errorf("short report: %+v", r)
	}
	wantCov := Coverage{Certificates: 3, Rejected: 1, Even: 1, Depths: []Depth{
		{Depth: 2, Certified: 1, Possible: "1", Covered: 0.5, Max: 0.5},
		{Depth: 3, Certified: 0, Possible: "0", Covered: 0.5, Max: 0.5},
		{Depth: 4, Certified: 1, Possible: "1", Covered: 0.625, Max: 0.625},
	}}
	if !reflect.DeepEqual(r.Coverage, wantCov) {
		t.Errorf("coverage %+v, want %+v", r.Coverage, wantCov)
	}
	if c := r.Goal.Candidates; c != (Candidates{Total: 3, Unchecked: 1, Persisting: 1, Refuted: 1}) || r.Goal.Evolution != "continues" {
		t.Errorf("goal %+v", r.Goal)
	}

	// The open P1 level extends the depths: 8 bits per level.
	in.P1Level = 1
	if r, _ := Short(in); len(r.Coverage.Depths) != 7 || r.Coverage.Depths[6].Max != 0.5+0.125+2.0/16+3.0/64+7.0/128 {
		t.Errorf("depths to 8: %+v", r.Coverage.Depths)
	}
	// No population: the evolution has ended.
	in.Population, in.Knowledge = 0, nil
	if r, _ := Short(in); r.Goal.Evolution != "extinct" || r.Goal.Candidates.Total != 0 {
		t.Errorf("goal %+v", r.Goal)
	}
	// A record above the exact maximum.
	in.Records = []evaluator.NicheRecord{rec(ledger.FirstDescentTime, 5, 27, "97")}
	if _, err := Short(in); !errors.Is(err, ErrInconsistent) {
		t.Errorf("record above the maximum: %v", err)
	}
}

func TestFull(t *testing.T) {
	cfg := evaluator.DefaultConfig
	in := Input{Tick: 1, BucketBits: 1, Population: 1, Records: []evaluator.NicheRecord{
		rec(ledger.FirstDescentTime, 5, 27, "96"),
		rec(ledger.PeakRatio, 5, 27, "9232/27"),
		rec(ledger.TotalStoppingTime, 5, 17, "12"),
		rec(ledger.FirstDescentTime, 40, 1<<39|3, "6"),
	}}
	opt := RandomOptions{Seed: 7, Submissions: 100, Cap: 20, Evaluator: cfg}
	r, err := Full(context.Background(), in, opt)
	if err != nil {
		t.Fatal(err)
	}
	if *r.Random != (RandomInfo{Seed: 7, Submissions: 100, Buckets: 2, PerBucket: 20, Cap: 20, Capped: true}) {
		t.Errorf("random %+v", *r.Random)
	}
	if r.Niches[0].Random != nil {
		t.Errorf("a niche with a maximum is not compared: %+v", r.Niches[0])
	}
	// 27 has the largest peak ratio and stopping time of 5 bits: 20 random
	// numbers of 5 bits cannot beat it, the record 12 is beaten.
	if x := r.Niches[1].Random; x == nil || x.Evaluations != 20 || x.Best == "" || x.Advantage < 1 {
		t.Errorf("peak ratio: %+v", x)
	}
	if x := r.Niches[2].Random; x == nil || x.Beats || x.Advantage >= 1 {
		t.Errorf("stopping time: %+v", x)
	}
	if x := r.Niches[3].Random; x == nil || x.Evaluations != 20 || x.Best == "" || x.Beats != (x.Advantage > 1) {
		t.Errorf("bucket 40: %+v", x)
	}
	again, err := Full(context.Background(), in, opt)
	if err != nil || !reflect.DeepEqual(again, r) {
		t.Errorf("the search is not deterministic: %v", err)
	}
	opt.Seed = 8
	if other, _ := Full(context.Background(), in, opt); reflect.DeepEqual(other.Niches[3], r.Niches[3]) {
		t.Errorf("another seed gives the same search")
	}
	opt.Cap = -1
	if _, err := Full(context.Background(), in, opt); err == nil {
		t.Errorf("cap -1 accepted")
	}
	// Without a cap the search gets the world's share: 50 per bucket.
	opt.Cap = 0
	if r, err := Full(context.Background(), in, opt); err != nil || r.Random.PerBucket != 50 || r.Random.Capped || r.Niches[3].Random.Evaluations != 50 {
		t.Errorf("no cap: %v %+v", err, r.Random)
	}
	// Values whose quotient rounds to 1 still compare exactly.
	if q, c, _ := quotient(ledger.PeakRatio, "1152921504606846977/1152921504606846976", "1"); q != 1 || c <= 0 {
		t.Errorf("quotient %v, %d", q, c)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	opt.Cap = 20
	if _, err := Full(ctx, in, opt); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}
