package main

import (
	"math"
	"math/big"
	"testing"

	"github.com/andysu/collatz-game/collatz"
)

// sigma agrees with collatz.Analyze, also for numbers whose trajectory goes
// beyond 64 bits before the descent (the big integer path).
func TestSigma(t *testing.T) {
	limit := new(big.Int).SetUint64((math.MaxUint64 - 1) / 3)
	big64 := 0
	for _, n := range []uint64{3, 7, 27, 703, 63728127, 1980976057, 12235060455, 34980046495, 1<<40 - 1} {
		s, err := collatz.Analyze(new(big.Int).SetUint64(n), collatz.Standard, 1<<20)
		if err != nil || !s.Descended {
			t.Fatal(n, err)
		}
		a, _ := collatz.Analyze(new(big.Int).SetUint64(n), collatz.Accelerated, 1<<20)
		if s.PeakValue.Cmp(limit) > 0 && s.PeakTime < s.FirstDescentTime {
			big64++
		}
		if steps, odds := sigma(n); steps != s.FirstDescentTime || odds != a.FirstDescentTime {
			t.Errorf("sigma(%d) = %d, %d; want %d, %d", n, steps, odds, s.FirstDescentTime, a.FirstDescentTime)
		}
	}
	if big64 == 0 {
		t.Fatal("no number took the big integer path")
	}
}

func TestScan(t *testing.T) {
	for _, workers := range []int{1, 3} {
		if r := scan(5, workers); r != (row{bits: 5, sigma: 96, sigmaStart: 27, odd: 37, oddStart: 27}) {
			t.Errorf("scan(5, %d) = %+v", workers, r)
		}
		if r := scan(2, workers); r != (row{bits: 2, sigma: 6, sigmaStart: 3, odd: 2, oddStart: 3}) {
			t.Errorf("scan(2, %d) = %+v", workers, r)
		}
	}
}
