package collatz

import (
	"math/big"
	"testing"
)

func TestDetectCycleTrivial(t *testing.T) {
	c, err := DetectCycle(bi(27), Standard, 10000)
	if err != nil {
		t.Fatal(err)
	}
	// 27 reaches 1 after 111 steps; the cycle 4 -> 2 -> 1 is entered at 4, step 109.
	if !c.Found || !c.Trivial || c.Length != 3 || c.Start != 109 || c.MinElement.Cmp(bi(1)) != 0 {
		t.Errorf("27 standard: %+v", c)
	}
	if c.StepsUsed > 10000 {
		t.Errorf("StepsUsed %d exceeds budget", c.StepsUsed)
	}

	c, _ = DetectCycle(bi(27), Accelerated, 10000)
	if !c.Found || !c.Trivial || c.Length != 1 || c.Start != 41 {
		t.Errorf("27 accelerated: %+v", c)
	}

	c, _ = DetectCycle(bi(1), Standard, 100)
	if !c.Found || c.Start != 0 || c.Length != 3 || !c.Trivial {
		t.Errorf("1 standard: %+v", c)
	}
}

func TestDetectCycleMatchesStoppingTime(t *testing.T) {
	// Every n outside {1, 2, 4} enters the trivial cycle at 4, i.e. at
	// index total_stopping_time - 2.
	for n := int64(5); n <= 3000; n++ {
		m, _ := Analyze(bi(n), Standard, 10000)
		c, _ := DetectCycle(bi(n), Standard, 100000)
		if !c.Found || !c.Trivial || c.Length != 3 || c.Start != m.StoppingTime-2 {
			t.Fatalf("n=%d: cycle %+v, stopping time %d", n, c, m.StoppingTime)
		}
	}
}

func TestDetectCycleBudget(t *testing.T) {
	for _, budget := range []uint64{0, 1, 50, 111} {
		c, err := DetectCycle(bi(27), Standard, budget)
		if err != nil {
			t.Fatal(err)
		}
		if c.Found || !c.Exhausted || c.StepsUsed > budget {
			t.Errorf("budget %d: %+v", budget, c)
		}
	}
}

// The Collatz map on negative integers has known nontrivial cycles, which
// checks that the detector reports them exactly and as non-trivial.
func TestDetectCycleNontrivialNegative(t *testing.T) {
	cases := []struct {
		start, length, min int64
	}{
		{-1, 2, -2},  // -1 -> -2 -> -1
		{-5, 5, -20}, // -5 -> -14 -> -7 -> -20 -> -10 -> -5
		{-17, 18, -272},
	}
	for _, tc := range cases {
		c := detectCycle(bi(tc.start), stepStandard, 10000)
		if !c.Found || c.Trivial || c.Length != uint64(tc.length) || c.MinElement.Cmp(bi(tc.min)) != 0 || c.Start != 0 {
			t.Errorf("start %d: %+v; want length %d min %d", tc.start, c, tc.length, tc.min)
		}
	}
	// A tail before the cycle: -3 -> -8 -> -4 -> -2 -> -1 -> -2.
	c := detectCycle(bi(-3), stepStandard, 10000)
	if !c.Found || c.Start != 3 || c.Length != 2 {
		t.Errorf("-3: %+v; want start 3 length 2", c)
	}
}

func TestDetectCycleBigStart(t *testing.T) {
	n := new(big.Int).Lsh(bi(1), 2000)
	n.Add(n, bi(1))
	m, _ := Analyze(n, Standard, 1_000_000)
	c, _ := DetectCycle(n, Standard, 10_000_000)
	if !m.Reached1 || !c.Found || !c.Trivial || c.Start != m.StoppingTime-2 {
		t.Errorf("2^2000+1: reached %v, cycle %+v, stopping %d", m.Reached1, c, m.StoppingTime)
	}
}
