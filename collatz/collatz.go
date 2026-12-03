// Package collatz is the trusted mathematical core of CAL: the exact Collatz
// map, the accelerated odd map, trajectory metrics, cycle detection and the
// block transform between odd states with r(n) = 1.
//
// All arithmetic uses math/big without a fixed bit-width limit. Every function
// that iterates takes an explicit step budget, so a single call never runs
// unbounded; the budget limits one computation, not the mathematical domain.
//
// Functions never modify their arguments and always return fresh values.
package collatz

import (
	"errors"
	"math/big"
)

var (
	// ErrNonPositive is returned when an argument must be a positive integer.
	ErrNonPositive = errors.New("collatz: argument must be a positive integer")
	// ErrNotOdd is returned when an argument must be odd.
	ErrNotOdd = errors.New("collatz: argument must be odd")
	// ErrNotBlockStart is returned by Block when r(y) != 1, i.e. y is not 1 mod 4.
	ErrNotBlockStart = errors.New("collatz: block start must satisfy y = 1 mod 4")
	// ErrUnknownMap is returned for an unsupported Map value.
	ErrUnknownMap = errors.New("collatz: unknown map")
)

var (
	one   = big.NewInt(1)
	three = big.NewInt(3)
)

// Map selects which iteration a computation uses. Metrics of different maps
// are never mixed: a Metrics value always records the Map it was computed with.
type Map int

const (
	// Standard is C(n) = n/2 for even n, 3n+1 for odd n. Domain: n >= 1.
	Standard Map = iota + 1
	// Accelerated is T(n) = (3n+1) / 2^v2(3n+1) on odd states. Domain: odd n >= 1.
	Accelerated
)

// String returns the map name used in logs and records.
func (m Map) String() string {
	switch m {
	case Standard:
		return "standard"
	case Accelerated:
		return "accelerated"
	default:
		return "unknown"
	}
}

// checkStart validates n as a starting value for map m.
func (m Map) checkStart(n *big.Int) error {
	switch m {
	case Standard:
		return checkPositive(n)
	case Accelerated:
		return checkOdd(n)
	default:
		return ErrUnknownMap
	}
}

// stepFunc returns the in-place step function for map m. dst may alias x.
func (m Map) stepFunc() func(dst, x *big.Int) {
	if m == Accelerated {
		return stepAccelerated
	}
	return stepStandard
}

func checkPositive(n *big.Int) error {
	if n == nil || n.Sign() <= 0 {
		return ErrNonPositive
	}
	return nil
}

func checkOdd(n *big.Int) error {
	if err := checkPositive(n); err != nil {
		return err
	}
	if n.Bit(0) == 0 {
		return ErrNotOdd
	}
	return nil
}

// stepStandard sets dst = C(x). dst may alias x.
func stepStandard(dst, x *big.Int) {
	if x.Bit(0) == 0 {
		dst.Rsh(x, 1)
		return
	}
	dst.Mul(x, three)
	dst.Add(dst, one)
}

// stepAcceleratedA sets dst = T(x) and returns a = v2(3x+1). dst may alias x.
func stepAcceleratedA(dst, x *big.Int) uint {
	dst.Mul(x, three)
	dst.Add(dst, one)
	a := dst.TrailingZeroBits()
	dst.Rsh(dst, a)
	return a
}

// stepAccelerated sets dst = T(x). dst may alias x.
func stepAccelerated(dst, x *big.Int) { stepAcceleratedA(dst, x) }

// C returns the standard Collatz step C(n) for n >= 1.
func C(n *big.Int) (*big.Int, error) {
	if err := checkPositive(n); err != nil {
		return nil, err
	}
	out := new(big.Int)
	stepStandard(out, n)
	return out, nil
}

// T returns the accelerated odd step T(n) = (3n+1)/2^v2(3n+1) for odd n >= 1.
func T(n *big.Int) (*big.Int, error) {
	if err := checkOdd(n); err != nil {
		return nil, err
	}
	out := new(big.Int)
	stepAccelerated(out, n)
	return out, nil
}

// V2 returns the 2-adic valuation of m >= 1: the largest k with 2^k | m.
func V2(m *big.Int) (uint, error) {
	if err := checkPositive(m); err != nil {
		return 0, err
	}
	return m.TrailingZeroBits(), nil
}

// R returns r(n) = v2(n+1) for odd n >= 1: the number of trailing 1 bits of n.
func R(n *big.Int) (uint, error) {
	if err := checkOdd(n); err != nil {
		return 0, err
	}
	return r(n), nil
}

// r computes v2(n+1) without validation.
func r(n *big.Int) uint {
	return new(big.Int).Add(n, one).TrailingZeroBits()
}
