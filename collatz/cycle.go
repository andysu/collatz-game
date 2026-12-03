package collatz

import "math/big"

// Cycle is the result of exact cycle detection on one trajectory.
type Cycle struct {
	// Found reports whether a repeated state was found within the budget.
	Found bool
	// Exhausted reports that the budget ran out before detection finished.
	Exhausted bool
	// Start is the index (mu) of the first trajectory state that lies on the cycle.
	Start uint64
	// Length is the cycle length (lambda) in map applications.
	Length uint64
	// MinElement is the smallest state on the cycle.
	MinElement *big.Int
	// Trivial reports whether the cycle contains 1 (1->4->2->1 for Standard,
	// 1->1 for Accelerated). A Found cycle with Trivial = false is a
	// counterexample candidate and must be re-verified independently.
	Trivial bool
	// StepsUsed is the number of map applications spent, at most the budget.
	StepsUsed uint64
}

// DetectCycle finds the cycle reached by the trajectory of n under map m using
// Brent's algorithm with exact big-integer comparisons and O(1) stored states.
// It spends at most budget map applications in total; if they run out, the
// result has Exhausted = true and Found = false.
func DetectCycle(n *big.Int, m Map, budget uint64) (Cycle, error) {
	if err := m.checkStart(n); err != nil {
		return Cycle{}, err
	}
	return detectCycle(n, m.stepFunc(), budget), nil
}

// detectCycle runs Brent's algorithm for an arbitrary in-place step function.
// It does not validate n, so tests can exercise it on maps with known
// nontrivial cycles (e.g. the Collatz map on negative integers).
func detectCycle(n *big.Int, step func(dst, x *big.Int), budget uint64) Cycle {
	var used uint64
	next := func(x *big.Int) bool {
		if used >= budget {
			return false
		}
		step(x, x)
		used++
		return true
	}
	exhausted := func() Cycle { return Cycle{Exhausted: true, StepsUsed: used} }

	// Phase 1: find the cycle length lambda.
	power, lam := uint64(1), uint64(1)
	tortoise := new(big.Int).Set(n)
	hare := new(big.Int).Set(n)
	if !next(hare) {
		return exhausted()
	}
	for tortoise.Cmp(hare) != 0 {
		if power == lam {
			tortoise.Set(hare)
			power *= 2
			lam = 0
		}
		if !next(hare) {
			return exhausted()
		}
		lam++
	}

	// Phase 2: find mu, the index of the first state on the cycle.
	tortoise.Set(n)
	hare.Set(n)
	for i := uint64(0); i < lam; i++ {
		if !next(hare) {
			return exhausted()
		}
	}
	var mu uint64
	for tortoise.Cmp(hare) != 0 {
		if !next(tortoise) || !next(hare) {
			return exhausted()
		}
		mu++
	}

	// Phase 3: walk the cycle once to find its minimum element.
	minElem := new(big.Int).Set(tortoise)
	x := new(big.Int).Set(tortoise)
	for i := uint64(1); i < lam; i++ {
		if !next(x) {
			return exhausted()
		}
		if x.Cmp(minElem) < 0 {
			minElem.Set(x)
		}
	}
	return Cycle{
		Found:      true,
		Start:      mu,
		Length:     lam,
		MinElement: minElem,
		Trivial:    minElem.Cmp(one) == 0,
		StepsUsed:  used,
	}
}
