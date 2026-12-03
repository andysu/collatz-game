package collatz

import (
	"math/big"
	"testing"
)

func TestAnalyzeKnownValues(t *testing.T) {
	// Published values: n = 27 needs 111 steps (41 odd), peaks at 9232 and
	// first drops below 27 after 96 steps; n = 871 needs 178 steps.
	m, err := Analyze(bi(27), Standard, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Reached1 || m.StoppingTime != 111 || m.Steps != 111 {
		t.Errorf("27: Reached1=%v StoppingTime=%d Steps=%d; want true 111 111", m.Reached1, m.StoppingTime, m.Steps)
	}
	if m.PeakValue.Cmp(bi(9232)) != 0 {
		t.Errorf("27: peak = %v; want 9232", m.PeakValue)
	}
	if !m.Descended || m.FirstDescentTime != 96 {
		t.Errorf("27: first descent = %v %d; want true 96", m.Descended, m.FirstDescentTime)
	}
	if m.PeakRatio().Cmp(big.NewRat(9232, 27)) != 0 {
		t.Errorf("27: peak ratio = %v; want 9232/27", m.PeakRatio())
	}

	odd, err := Analyze(bi(27), Accelerated, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if odd.Map != Accelerated || !odd.Reached1 || odd.StoppingTime != 41 {
		t.Errorf("27 accelerated: %+v; want odd_stopping_time 41", odd)
	}

	m871, _ := Analyze(bi(871), Standard, 1000)
	if m871.StoppingTime != 178 {
		t.Errorf("871: stopping time = %d; want 178", m871.StoppingTime)
	}
}

func TestAnalyzeOne(t *testing.T) {
	for _, mp := range []Map{Standard, Accelerated} {
		m, err := Analyze(bi(1), mp, 10)
		if err != nil {
			t.Fatal(err)
		}
		if !m.Reached1 || m.StoppingTime != 0 || m.Steps != 0 || m.Descended || m.PeakValue.Cmp(bi(1)) != 0 {
			t.Errorf("%v: Analyze(1) = %+v", mp, m)
		}
	}
}

func TestAnalyzeBudget(t *testing.T) {
	m, err := Analyze(bi(27), Standard, 50)
	if err != nil {
		t.Fatal(err)
	}
	if m.Reached1 || m.Descended || m.Steps != 50 {
		t.Errorf("budget 50: %+v; want 50 steps, no 1, no descent", m)
	}
	z, _ := Analyze(bi(27), Standard, 0)
	if z.Steps != 0 || z.Reached1 || z.PeakValue.Cmp(bi(27)) != 0 {
		t.Errorf("budget 0: %+v", z)
	}
}

func TestAnalyzeMatchesReference(t *testing.T) {
	const limit = 20000
	for n := uint64(2); n <= limit; n++ {
		want := refAnalyze(n, refStandard)
		got, err := Analyze(new(big.Int).SetUint64(n), Standard, 10000)
		if err != nil {
			t.Fatal(err)
		}
		if !got.Reached1 || got.StoppingTime != want.stopping || got.FirstDescentTime != want.descent ||
			got.Descended != want.descended || got.PeakValue.Uint64() != want.peak || got.PeakTime != want.peakTime {
			t.Fatalf("standard n=%d: got %+v, want %+v", n, got, want)
		}
		if n%2 == 1 {
			want = refAnalyze(n, refAccelerated)
			got, err = Analyze(new(big.Int).SetUint64(n), Accelerated, 10000)
			if err != nil {
				t.Fatal(err)
			}
			if !got.Reached1 || got.StoppingTime != want.stopping || got.FirstDescentTime != want.descent ||
				got.Descended != want.descended || got.PeakValue.Uint64() != want.peak || got.PeakTime != want.peakTime {
				t.Fatalf("accelerated n=%d: got %+v, want %+v", n, got, want)
			}
		}
	}
}

func TestAnalyzeBigNumbers(t *testing.T) {
	// 2^4000 halves straight down: 4000 steps, first descent after 1 step.
	p := new(big.Int).Lsh(bi(1), 4000)
	m, err := Analyze(p, Standard, 10000)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Reached1 || m.StoppingTime != 4000 || m.FirstDescentTime != 1 || m.PeakTime != 0 {
		t.Errorf("2^4000: %+v", m)
	}

	// 2^k - 1 (k trailing ones) climbs for k accelerated steps:
	// T^j(2^k-1) = 3^j * 2^(k-j) - 1, so T^(k-1) = 2*3^(k-1) - 1.
	const k = 300
	n := new(big.Int).Sub(new(big.Int).Lsh(bi(1), k), bi(1))
	odd, err := Analyze(n, Accelerated, k-1)
	if err != nil {
		t.Fatal(err)
	}
	want := new(big.Int).Exp(bi(3), bi(k-1), nil)
	want.Lsh(want, 1).Sub(want, bi(1))
	if odd.PeakValue.Cmp(want) != 0 || odd.PeakTime != k-1 || odd.Descended {
		t.Errorf("2^%d-1: peak time %d, descended %v, peak mismatch %v", k, odd.PeakTime, odd.Descended, odd.PeakValue.Cmp(want) != 0)
	}
}
