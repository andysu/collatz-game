package evaluator

import (
	"bytes"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andysu/collatz-game/collatz"
	"github.com/andysu/collatz-game/ledger"
)

var fixed = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }

func org(id string) ledger.Provenance {
	return ledger.Provenance{OrganismID: id, GenomeHash: "g-" + id, GenomeVersion: 1, Generation: 3, Seed: 42}
}

func sub(n int64, id string) Submission { return Submission{N: big.NewInt(n), Organism: org(id)} }

func newEval(t *testing.T, cfg Config) (*Evaluator, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	e, err := New(cfg, ledger.NewWriter(&buf, nil), fixed, nil)
	if err != nil {
		t.Fatal(err)
	}
	return e, &buf
}

func TestConfigValidate(t *testing.T) {
	if err := DefaultConfig.Validate(); err != nil {
		t.Fatal(err)
	}
	mod := func(f func(*Config)) Config { c := DefaultConfig; f(&c); return c }
	for _, c := range []Config{{BucketBits: 1}, {Budget: 1},
		mod(func(c *Config) { c.Budget = 1<<24 + 1 }),
		mod(func(c *Config) { c.CostBase = 1<<20 + 1 }),
		mod(func(c *Config) { c.CostPerWordStep = 1<<20 + 1 }),
		mod(func(c *Config) { c.RecordReward = 1<<40 + 1 }),
	} {
		if _, err := New(c, nil, fixed, nil); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%+v: error = %v", c, err)
		}
	}
}

func TestEvaluate27(t *testing.T) {
	e, buf := newEval(t, DefaultConfig)
	out, err := e.Evaluate(sub(27, "a"))
	if err != nil {
		t.Fatal(err)
	}
	// 111 standard + 41 accelerated steps, peak 9232 fits one word.
	if out.Cost != 10+111+41 {
		t.Errorf("cost %d; want 162", out.Cost)
	}
	want := map[ledger.Metric]string{
		ledger.FirstDescentTime:    "96",
		ledger.OddFirstDescentTime: "37",
		ledger.TotalStoppingTime:   "111",
		ledger.PeakRatio:           "9232/27",
	}
	if len(out.Records) != 4 || out.Reward != 4*DefaultConfig.RecordReward {
		t.Fatalf("%d records, reward %d", len(out.Records), out.Reward)
	}
	for _, r := range out.Records {
		if want[r.Metric] != r.Value || r.Start != "27" || r.Organism.OrganismID != "a" || r.Budget != DefaultConfig.Budget {
			t.Errorf("record %+v", r)
		}
		if len(r.Verifications) != 1 || !r.Verifications[0].OK || r.ComputeCost != out.Cost {
			t.Errorf("record verification/cost %+v", r)
		}
	}
	got, err := ledger.ReadAll(bytes.NewReader(buf.Bytes()))
	if err != nil || len(got) != 4 {
		t.Fatalf("ledger: %d records, %v", len(got), err)
	}
	for _, r := range got {
		if err := ledger.Reproduce(r); err != nil {
			t.Errorf("ledger record %s not reproduced: %v", r.Metric, err)
		}
	}
	if best, ok := e.Best(Niche{ledger.TotalStoppingTime, 5}); !ok || best.Value != "111" || best.Start.Int64() != 27 {
		t.Errorf("best %+v %v", best, ok)
	}
}

func TestRepeatedSubmissionNotRewarded(t *testing.T) {
	e, buf := newEval(t, DefaultConfig)
	first, _ := e.Evaluate(sub(27, "a"))
	for _, id := range []string{"a", "b"} {
		out, err := e.Evaluate(sub(27, id))
		if err != nil || out.Reward != 0 || len(out.Records) != 0 || out.Cost != first.Cost {
			t.Fatalf("repeat by %s: %+v %v", id, out, err)
		}
	}
	if recs, _ := ledger.ReadAll(bytes.NewReader(buf.Bytes())); len(recs) != 4 {
		t.Fatalf("ledger has %d records; want 4", len(recs))
	}
}

func TestStrictImprovementPerNiche(t *testing.T) {
	// Submit every number with bit length 8 (128..255) in order and count the
	// records the evaluator should set: one per strict improvement among odd
	// numbers (even numbers are never measured).
	e, _ := newEval(t, DefaultConfig)
	bestTotal := uint64(0)
	wantRecords := 0
	gotRecords := 0
	for n := int64(128); n < 256; n++ {
		m, _ := collatz.Analyze(big.NewInt(n), collatz.Standard, DefaultConfig.Budget)
		if n%2 == 1 && m.StoppingTime > bestTotal {
			bestTotal = m.StoppingTime
			wantRecords++
		}
		out, err := e.Evaluate(sub(n, "x"))
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range out.Records {
			if r.Metric == ledger.TotalStoppingTime {
				gotRecords++
			}
		}
	}
	best, _ := e.Best(Niche{ledger.TotalStoppingTime, 8})
	if gotRecords != wantRecords || best.Value != big.NewInt(int64(bestTotal)).String() {
		t.Fatalf("records %d, want %d; best %s, want %d", gotRecords, wantRecords, best.Value, bestTotal)
	}
}

func TestTrivialAndInvalidSubmissions(t *testing.T) {
	e, _ := newEval(t, DefaultConfig)
	for _, s := range []Submission{{N: nil, Organism: org("a")}, sub(0, "a"), sub(-27, "a")} {
		out, err := e.Evaluate(s)
		if err != nil || out.Cost != DefaultConfig.CostBase || out.Reward != 0 {
			t.Errorf("%v: %+v %v", s.N, out, err)
		}
	}
	// 1 has zero steps and no rise: no records.
	if out, err := e.Evaluate(sub(1, "a")); err != nil || len(out.Records) != 0 {
		t.Errorf("n=1: %+v %v", out, err)
	}
	// Even numbers are not measured: powers of two (trivial stopping time
	// b, first descent 1) and any other even number cost CostBase only.
	for _, n := range []int64{2, 1024, 54, 1 << 40} {
		out, err := e.Evaluate(sub(n, "a"))
		if err != nil || len(out.Records) != 0 || out.Cost != DefaultConfig.CostBase {
			t.Errorf("even %d: %+v %v", n, out, err)
		}
	}
	big2 := new(big.Int).Lsh(big.NewInt(1), 600)
	if out, _ := e.Evaluate(Submission{N: big2, Organism: org("a")}); len(out.Records) != 0 || out.Cost != DefaultConfig.CostBase {
		t.Errorf("2^600: %+v", out)
	}
}

func TestCostFollowsConfig(t *testing.T) {
	cfg := DefaultConfig
	cfg.CostBase, cfg.CostPerWordStep, cfg.RecordReward = 7, 3, 11
	e, _ := newEval(t, cfg)
	out, err := e.Evaluate(sub(27, "a"))
	if err != nil {
		t.Fatal(err)
	}
	if out.Cost != 7+3*(111+41) || out.Reward != 4*11 {
		t.Fatalf("cost %d reward %d; want %d and %d", out.Cost, out.Reward, 7+3*(111+41), 44)
	}
}

func TestBudgetLimitsMetrics(t *testing.T) {
	cfg := DefaultConfig
	cfg.Budget = 50
	e, _ := newEval(t, cfg)
	out, err := e.Evaluate(sub(27, "a"))
	if err != nil {
		t.Fatal(err)
	}
	// Standard: no descent within 50 steps (96), not reached 1. Accelerated:
	// descends at 37 and reaches 1 at 41.
	if len(out.Records) != 1 || out.Records[0].Metric != ledger.OddFirstDescentTime || out.Cost != 10+50+41 {
		t.Fatalf("%+v", out)
	}
	if !out.Undescended {
		t.Fatal("27 with budget 50 must be reported as undescended")
	}
}

func TestUndescended(t *testing.T) {
	cfg := DefaultConfig
	cfg.Budget = 96 // first_descent_time(27) = 96: just enough
	e, _ := newEval(t, cfg)
	for _, n := range []int64{27, 1, 2, 0, -27, 1 << 20} {
		if out, _ := e.Evaluate(sub(n, "a")); out.Undescended {
			t.Errorf("%d: undescended", n)
		}
	}
	cfg.Budget = 95
	e, _ = newEval(t, cfg)
	if out, _ := e.Evaluate(sub(27, "a")); !out.Undescended {
		t.Error("27 with budget 95: not undescended")
	}
}

func TestBucketBitsAndBigNumbers(t *testing.T) {
	cfg := DefaultConfig
	cfg.BucketBits = 4
	e, _ := newEval(t, cfg)
	e.Evaluate(sub(27, "a")) // bit length 5 -> bucket 1
	out, _ := e.Evaluate(sub(17, "a"))
	for _, r := range out.Records {
		if r.Metric == ledger.TotalStoppingTime {
			t.Errorf("17 (12 steps) beat 27 (111) in the same bucket")
		}
	}
	// A 300-bit number: costs grow with words; records still reproduce.
	n := new(big.Int).Lsh(big.NewInt(1), 300)
	n.Sub(n, big.NewInt(1))
	out, err := e.Evaluate(Submission{N: n, Organism: org("big")})
	if err != nil || len(out.Records) == 0 {
		t.Fatalf("%+v %v", out, err)
	}
	std, _ := collatz.Analyze(n, collatz.Standard, cfg.Budget)
	acc, _ := collatz.Analyze(n, collatz.Accelerated, cfg.Budget)
	words := uint64(std.PeakValue.BitLen())/64 + 1
	if want := cfg.CostBase + (std.Steps+acc.Steps)*words; out.Cost != want || words < 5 {
		t.Errorf("cost %d; want %d (peak %d words)", out.Cost, want, words)
	}
}

type failSink struct{}

func (failSink) Append(ledger.Record) (ledger.Record, error) {
	return ledger.Record{}, errors.New("disk full")
}

func TestSinkErrorPropagates(t *testing.T) {
	e, err := New(DefaultConfig, failSink{}, fixed, nil)
	if err != nil {
		t.Fatal(err)
	}
	out, err := e.Evaluate(sub(27, "a"))
	if err == nil || out.Cost == 0 || out.Reward != 0 {
		t.Fatalf("%+v %v", out, err)
	}
	if e.Niches() != 0 {
		t.Fatal("niche set although the record was not stored")
	}
	// An empty organism id fails ledger validation inside Reproduce, before the sink.
	e2, _ := newEval(t, DefaultConfig)
	if out, err := e2.Evaluate(sub(27, "")); err == nil || out.Reward != 0 || e2.Niches() != 0 {
		t.Fatalf("empty organism id: %+v %v", out, err)
	}
}

// flakySink stores records in a ledger buffer; it fails on call failAt with
// either a plain error (nothing stored, plainErr) or a stored-but-not-durable error.
type flakySink struct {
	w        *ledger.Writer
	calls    int
	failAt   int
	plainErr bool
}

func (s *flakySink) Append(r ledger.Record) (ledger.Record, error) {
	s.calls++
	if s.calls == s.failAt && s.plainErr {
		return ledger.Record{}, errors.New("disk full")
	}
	stored, err := s.w.Append(r)
	if err != nil {
		return stored, err
	}
	if s.calls == s.failAt {
		return stored, ledger.ErrNotDurable
	}
	return stored, nil
}

func TestPartialSinkFailure(t *testing.T) {
	for _, stored := range []bool{false, true} {
		var buf bytes.Buffer
		sink := &flakySink{w: ledger.NewWriter(&buf, nil), failAt: 2, plainErr: !stored}
		e, _ := New(DefaultConfig, sink, fixed, nil)
		out, err := e.Evaluate(sub(27, "a"))
		if err == nil {
			t.Fatal("expected sink error")
		}
		recs, _ := ledger.ReadAll(bytes.NewReader(buf.Bytes()))
		// Reward, records and niches match what reached the ledger exactly.
		if len(out.Records) != len(recs) || out.Reward != uint64(len(recs))*DefaultConfig.RecordReward || e.Niches() != len(recs) {
			t.Fatalf("stored=%v: %d outcome records, %d in ledger, reward %d, niches %d", stored, len(out.Records), len(recs), out.Reward, e.Niches())
		}
		want := 1
		if stored {
			want = 2
		}
		if len(recs) != want {
			t.Fatalf("stored=%v: %d records in ledger; want %d", stored, len(recs), want)
		}
		// A record already in the ledger is never rewarded twice.
		sink.failAt = 0
		again, err := e.Evaluate(sub(27, "b"))
		if err != nil {
			t.Fatal(err)
		}
		recs2, _ := ledger.ReadAll(bytes.NewReader(buf.Bytes()))
		if len(recs2) != 4 || again.Reward != uint64(4-want)*DefaultConfig.RecordReward {
			t.Fatalf("stored=%v: retry wrote %d total, reward %d", stored, len(recs2), again.Reward)
		}
	}
}

func TestPriorIgnoresForeignRecords(t *testing.T) {
	// Records the evaluator would not write (wrong map, even start) do not
	// occupy niches.
	var buf bytes.Buffer
	w := ledger.NewWriter(&buf, nil)
	foreign := []ledger.Record{
		{RecordedAt: fixed(), Start: "27", Map: "accelerated", Metric: ledger.PeakRatio, Value: "9232/27", Budget: 10, Status: ledger.Empirical, Organism: org("x")},
		{RecordedAt: fixed(), Start: "28", Map: "standard", Metric: ledger.TotalStoppingTime, Value: "18", Budget: 100, Status: ledger.Empirical, Organism: org("x")},
	}
	var prior []ledger.Record
	for _, r := range foreign {
		s, err := w.Append(r)
		if err != nil {
			t.Fatal(err)
		}
		prior = append(prior, s)
	}
	e, err := New(DefaultConfig, ledger.NewWriter(&bytes.Buffer{}, nil), fixed, prior)
	if err != nil || e.Niches() != 0 {
		t.Fatalf("niches %d, %v", e.Niches(), err)
	}
}

func TestFileLedgerRestartAndAnchor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	lf, prior, err := ledger.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := New(DefaultConfig, lf, fixed, prior)
	var total int
	for _, n := range []int64{27, 31, 41, 97, 871} {
		out, err := e.Evaluate(sub(n, "a"))
		if err != nil {
			t.Fatal(err)
		}
		total += len(out.Records)
	}
	niches := e.Niches()
	lf.Close()

	// Restart: the best values are rebuilt from the ledger, so repeating the
	// same submissions earns nothing.
	lf, prior, err = ledger.OpenFile(path)
	if err != nil || len(prior) != total {
		t.Fatalf("reopen: %d records (want %d), %v", len(prior), total, err)
	}
	e2, err := New(DefaultConfig, lf, fixed, prior)
	if err != nil || e2.Niches() != niches {
		t.Fatalf("rebuilt %d niches; want %d (%v)", e2.Niches(), niches, err)
	}
	for _, n := range []int64{27, 31, 41, 97, 871} {
		if out, _ := e2.Evaluate(sub(n, "b")); out.Reward != 0 {
			t.Fatalf("%d rewarded again after restart", n)
		}
	}
	lf.Close()

	// Dropping the last ledger line is detected by the head anchor.
	data, _ := os.ReadFile(path)
	lines := bytes.SplitAfter(data, []byte("\n"))
	os.WriteFile(path, bytes.Join(lines[:len(lines)-2], nil), 0o644)
	if _, _, err := ledger.OpenFile(path); !errors.Is(err, ledger.ErrAnchorMismatch) {
		t.Fatalf("truncated ledger: error = %v", err)
	}
}
