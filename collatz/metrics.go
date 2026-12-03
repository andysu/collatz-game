package collatz

import "math/big"

// Metrics describes one computed trajectory fragment of a single Map.
//
// Mapping to the metric names of HANDOFF.md section 10:
//
//	Standard:    StoppingTime = total_stopping_time, FirstDescentTime = first_descent_time
//	Accelerated: StoppingTime = odd_stopping_time,   FirstDescentTime = odd_first_descent_time
//	Both:        PeakValue = peak_value, PeakTime = peak_time, PeakRatio() = peak_ratio,
//	             Steps = trajectory_length
//
// Fields marked "valid if" carry a value only when the matching flag is true;
// otherwise the event did not happen within the budget.
type Metrics struct {
	Map   Map
	Start *big.Int
	// Steps is the number of map applications actually computed.
	Steps uint64
	// Reached1 reports whether the trajectory reached 1 within the budget.
	Reached1 bool
	// StoppingTime is the first k with map^k(n) = 1. Valid if Reached1.
	StoppingTime uint64
	// Descended reports whether a value below Start was reached (Start > 1 only).
	Descended bool
	// FirstDescentTime is the first k >= 1 with map^k(n) < n. Valid if Descended.
	FirstDescentTime uint64
	// PeakValue is the maximum value among the computed states, Start included.
	PeakValue *big.Int
	// PeakTime is the first step at which PeakValue occurs.
	PeakTime uint64
}

// PeakRatio returns peak_value / initial_value as an exact rational.
func (m Metrics) PeakRatio() *big.Rat {
	return new(big.Rat).SetFrac(m.PeakValue, m.Start)
}

// Analyze computes the metrics of the trajectory of n under map m, applying the
// map at most budget times. It stops early once the trajectory reaches 1.
// For n = 1 the result has Reached1 = true, StoppingTime = 0 and no descent.
func Analyze(n *big.Int, m Map, budget uint64) (Metrics, error) {
	if err := m.checkStart(n); err != nil {
		return Metrics{}, err
	}
	step := m.stepFunc()
	res := Metrics{
		Map:       m,
		Start:     new(big.Int).Set(n),
		PeakValue: new(big.Int).Set(n),
	}
	x := new(big.Int).Set(n)
	if x.Cmp(one) == 0 {
		res.Reached1 = true
		return res, nil
	}
	for res.Steps < budget {
		step(x, x)
		res.Steps++
		if x.Cmp(res.PeakValue) > 0 {
			res.PeakValue.Set(x)
			res.PeakTime = res.Steps
		}
		if !res.Descended && x.Cmp(res.Start) < 0 {
			res.Descended = true
			res.FirstDescentTime = res.Steps
		}
		if x.Cmp(one) == 0 {
			res.Reached1 = true
			res.StoppingTime = res.Steps
			break
		}
	}
	return res, nil
}
