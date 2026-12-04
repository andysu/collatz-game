package knowledge

import (
	"bytes"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/andysu/collatz-game/ledger"
	"github.com/andysu/collatz-game/tasks"
)

func sample(t *testing.T) ([]byte, []Entry) {
	t.Helper()
	var buf bytes.Buffer
	w := NewWriter(&buf, nil)
	seq := uint64(4)
	src := Source{Tick: 7, Organism: 3, GenomeHash: "ab", Generation: 2}
	var out []Entry
	for _, e := range []Entry{
		{Kind: KindRecord, Status: Tested, Verifier: "evaluator/1", Source: src,
			Claim: Claim{LedgerSeq: &seq, Metric: "first_descent_time", Number: "27", Value: "96"}},
		{Kind: KindCandidate, Status: Observation, Verifier: "evaluator.budget/1", Source: src, Claim: Claim{Number: "27", Budget: 10}},
	} {
		got, err := w.Append(e)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got)
	}
	next := Next(out[1])
	next.Status, next.Verifier, next.Note, next.VerifiedAt = Rejected, VerifierName, "descends", time.Date(2026, 12, 4, 0, 0, 0, 0, time.FixedZone("x", 3600))
	got, err := w.Append(next)
	if err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), append(out, got)
}

func TestAppendRead(t *testing.T) {
	data, written := sample(t)
	got, ends, err := ReadAll(bytes.NewReader(data))
	if err != nil || len(got) != 3 || ends[2] != int64(len(data)) {
		t.Fatalf("%v, %d entries, ends %v", err, len(got), ends)
	}
	if got[2].ID != 1 || got[2].Version != 2 || *got[2].Supersedes != 1 || got[2].VerifiedAt.Location() != time.UTC || got[1].ID != 1 || got[0].ID != 0 {
		t.Fatalf("versions %+v", got)
	}
	if got[2].Hash != written[2].Hash || got[1].PrevHash != got[0].Hash {
		t.Fatal("hash chain")
	}
	l := Latest(got)
	if len(l) != 2 || l[0].Seq != 0 || l[1].Seq != 2 || l[1].Status != Rejected {
		t.Fatalf("latest %+v", l)
	}
	// A writer continues after the entries read.
	var more bytes.Buffer
	e, err := NewWriter(&more, got).Append(Entry{Kind: KindCandidate, Status: Observation, Verifier: "v", Claim: Claim{Number: "31"}})
	if err != nil || e.Seq != 3 || e.ID != 3 || e.PrevHash != got[2].Hash {
		t.Fatalf("%+v %v", e, err)
	}
	if _, _, err := ReadAll(bytes.NewReader(append(data, more.Bytes()...))); err != nil {
		t.Fatal(err)
	}
}

func TestReadRejects(t *testing.T) {
	data, _ := sample(t)
	lines := strings.SplitAfter(string(data), "\n")
	for name, c := range map[string]struct {
		data string
		want error
	}{
		"changed value":    {strings.Replace(string(data), `"value":"96"`, `"value":"97"`, 1), ErrHashMismatch},
		"removed line":     {lines[0] + lines[2], ErrBrokenChain},
		"truncated":        {string(data[:len(data)-1]), ErrTruncated},
		"unknown field":    {strings.Replace(string(data), `"schema":1,`, `"schema":1,"x":1,`, 1), ErrInvalid},
		"version claim":    {lines[0] + lines[1] + strings.Replace(lines[2], `"number":"27"`, `"number":"29"`, 1), ErrBrokenChain},
		"first id differs": {strings.Replace(lines[0], `"id":0`, `"id":5`, 1), ErrBrokenChain},
	} {
		if _, _, err := ReadAll(strings.NewReader(c.data)); !errors.Is(err, c.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	w := NewWriter(new(bytes.Buffer), nil)
	for _, e := range []Entry{{Kind: "x", Status: Tested, Verifier: "v"}, {Kind: KindRecord, Status: "x", Verifier: "v"}, {Kind: KindRecord, Status: Tested}} {
		if _, err := w.Append(e); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", e, err)
		}
	}
}

// certificate is the canonical P1 certificate of the class c mod 2^j, or
// false if the class does not first descend at step j.
func certificate(c *big.Int, j int) (Claim, bool) {
	v := tasks.ParityVector(c, j)
	o := 0
	for i := 0; i < j; i++ {
		o += int(v.Bit(i))
		pow3 := new(big.Int).Exp(big.NewInt(3), big.NewInt(int64(o)), nil)
		if below := pow3.BitLen() <= i+1; below != (i+1 == j) {
			return Claim{}, false
		}
	}
	_, b := tasks.Affine(c, j)
	gap := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(j)), new(big.Int).Exp(big.NewInt(3), big.NewInt(int64(o)), nil))
	n := new(big.Int).Quo(b, gap)
	n.Add(n, big.NewInt(1))
	return Claim{Class: c.String(), Depth: j, Vector: v.String(), Threshold: n.String()}, true
}

// The independent check accepts exactly the certificates that the P1 checker
// accepts: every class up to depth 12, as is and with one part changed.
func TestCheckCertificateAgreesWithP1(t *testing.T) {
	p1, _ := tasks.Lookup(tasks.P1)
	accept := func(c Claim) bool {
		var ans []*big.Int
		for _, s := range []string{c.Class, big.NewInt(int64(c.Depth)).String(), big.NewInt(int64(c.Depth)).String(), c.Vector, c.Threshold} {
			v, _ := new(big.Int).SetString(s, 10)
			ans = append(ans, v)
		}
		return p1.Check(tasks.Instance{Family: tasks.P1, Level: 2, Params: [2]*big.Int{big.NewInt(16), nil}}, ans)
	}
	counts := map[int]int{}
	for j := 1; j <= 12; j++ {
		for ci := int64(0); ci < 1<<j; ci++ {
			c := big.NewInt(ci)
			claim, ok := certificate(c, j)
			if !ok {
				claim = Claim{Class: c.String(), Depth: j, Vector: tasks.ParityVector(c, j).String(), Threshold: "2"}
			}
			mine := CheckCertificate(claim) == nil
			if mine != accept(claim) || mine != ok {
				t.Fatalf("class %d mod 2^%d: verify %v, P1 %v, canonical %v", ci, j, mine, accept(claim), ok)
			}
			if ok {
				counts[j]++
				for _, bad := range []Claim{
					{Class: claim.Class, Depth: j, Vector: claim.Vector, Threshold: inc(claim.Threshold, 1)},
					{Class: claim.Class, Depth: j, Vector: inc(claim.Vector, 1<<(j-1)), Threshold: claim.Threshold},
					{Class: claim.Class, Depth: j + 1, Vector: claim.Vector, Threshold: claim.Threshold},
				} {
					if CheckCertificate(bad) == nil || accept(bad) {
						t.Fatalf("changed certificate accepted: %+v", bad)
					}
				}
			}
		}
	}
	// Canonical classes by depth (TRY.md section 4; depth 1 is the even class 0 mod 2).
	want := []int{1, 1, 0, 1, 2, 0, 3, 7, 0, 12, 0, 30}
	for j, n := range want {
		if counts[j+1] != n {
			t.Fatalf("depth %d: %d classes, want %d", j+1, counts[j+1], n)
		}
	}
	if CheckCertificate(Claim{Class: "x", Depth: 1, Vector: "0", Threshold: "1"}) == nil {
		t.Fatal("malformed accepted")
	}
}

func inc(s string, d int64) string {
	v, _ := new(big.Int).SetString(s, 10)
	return v.Add(v, big.NewInt(d)).String()
}

func TestCheckCandidate(t *testing.T) {
	if _, ok, err := CheckCandidate(Claim{Number: "27"}, 50); ok || err != nil {
		t.Fatal("27 descends within 50 steps")
	}
	if k, ok, err := CheckCandidate(Claim{Number: "27"}, 1000); !ok || k != 96 || err != nil {
		t.Fatalf("27: %d %v %v", k, ok, err)
	}
	for _, n := range []string{"28", "0", "027", "-3"} {
		if _, _, err := CheckCandidate(Claim{Number: n}, 10); err == nil {
			t.Errorf("%s accepted", n)
		}
	}
}

func TestCheckRecord(t *testing.T) {
	var buf bytes.Buffer
	r, err := ledger.NewWriter(&buf, nil).Append(ledger.Record{RecordedAt: time.Now(), Start: "27", Map: "standard",
		Metric: ledger.FirstDescentTime, Value: "96", Budget: 1000, Status: ledger.Empirical,
		Organism: ledger.Provenance{OrganismID: "o1", GenomeHash: "ab", Parents: []string{}}})
	if err != nil {
		t.Fatal(err)
	}
	seq := r.Seq
	good := Claim{LedgerSeq: &seq, Metric: "first_descent_time", Number: "27", Value: "96"}
	if err := CheckRecord(good, r); err != nil {
		t.Fatal(err)
	}
	other := good
	other.Value = "95"
	if CheckRecord(other, r) == nil {
		t.Fatal("a claim that differs from the ledger accepted")
	}
	r.Value, good.Value = "95", "95"
	if CheckRecord(good, r) == nil {
		t.Fatal("a wrong ledger value reproduced")
	}
	for _, rec := range []ledger.Record{
		{Seq: seq, Start: "27", Map: "accelerated", Metric: ledger.OddFirstDescentTime, Value: "37", Budget: 1000},
		{Seq: seq, Start: "27", Map: "standard", Metric: ledger.TotalStoppingTime, Value: "111", Budget: 1000},
		{Seq: seq, Start: "27", Map: "standard", Metric: ledger.PeakRatio, Value: "9232/27", Budget: 1000},
	} {
		c := Claim{LedgerSeq: &seq, Metric: string(rec.Metric), Number: rec.Start, Value: rec.Value}
		if err := CheckRecord(c, rec); err != nil {
			t.Errorf("%s: %v", rec.Metric, err)
		}
	}
	cyc := ledger.Record{Seq: seq, Start: "5", Map: "standard", Metric: ledger.MacrocycleLength, Value: "1", Budget: 10}
	if err := CheckRecord(Claim{LedgerSeq: &seq, Metric: string(cyc.Metric), Number: "5", Value: "1"}, cyc); !errors.Is(err, ErrLimit) {
		t.Fatalf("macrocycle: %v", err)
	}
	if err := CheckCertificate(Claim{Class: "1", Depth: MaxDepth + 1, Vector: "1", Threshold: "2"}); !errors.Is(err, ErrLimit) {
		t.Fatalf("deep certificate: %v", err)
	}
}
