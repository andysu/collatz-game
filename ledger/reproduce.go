package ledger

import (
	"fmt"
	"math/big"
	"strconv"

	"github.com/andysu/collatz-game/collatz"
)

// Reproduce recomputes the record's claim with the collatz core, using the
// record's start, map and budget, and returns nil only if the recomputed value
// equals the stored one exactly.
func Reproduce(r Record) error {
	if err := r.validate(); err != nil {
		return err
	}
	got, err := compute(r)
	if err != nil {
		return err
	}
	if got != r.Value {
		return fmt.Errorf("%w: %s of %s is %s, record says %s", ErrNotReproduced, r.Metric, r.Start, got, r.Value)
	}
	return nil
}

// compute returns the canonical Value string for the record's metric.
func compute(r Record) (string, error) {
	start, _ := new(big.Int).SetString(r.Start, 10)
	mp, _ := parseMap(r.Map)
	u := func(v uint64) string { return strconv.FormatUint(v, 10) }
	notReached := func(what string) error {
		return fmt.Errorf("%w: %s not reached within budget %d", ErrNotReproduced, what, r.Budget)
	}

	switch r.Metric {
	case MacrocycleLength:
		b, err := collatz.Block(start)
		if err != nil {
			return "", err
		}
		return u(uint64(b.Steps)), nil
	case CycleCandidate:
		c, err := collatz.DetectCycle(start, mp, r.Budget)
		if err != nil {
			return "", err
		}
		if !c.Found {
			return "", notReached("cycle")
		}
		if c.Trivial {
			return "", fmt.Errorf("%w: trajectory of %s ends in the trivial cycle", ErrNotReproduced, r.Start)
		}
		return u(c.Length), nil
	}

	m, err := collatz.Analyze(start, mp, r.Budget)
	if err != nil {
		return "", err
	}
	switch r.Metric {
	case TotalStoppingTime, OddStoppingTime:
		if !m.Reached1 {
			return "", notReached("1")
		}
		return u(m.StoppingTime), nil
	case FirstDescentTime, OddFirstDescentTime:
		if !m.Descended {
			return "", notReached("descent")
		}
		return u(m.FirstDescentTime), nil
	case PeakValue:
		return m.PeakValue.String(), nil
	case PeakRatio:
		return m.PeakRatio().String(), nil
	case PeakTime:
		return u(m.PeakTime), nil
	case TrajectoryLength:
		return u(m.Steps), nil
	default:
		return "", invalid("unknown metric %q", r.Metric)
	}
}
