package collatz

import "math/big"

// BlockResult is one macro-step between consecutive odd states with r = 1
// (HANDOFF.md section 11.3).
//
// For odd y with r(y) = 1: a = v2(3y+1), z = T(y), z+1 = 2^q * u with u odd.
// After the step y -> z exactly q-1 steps x -> (3x+1)/2 follow, and the next
// state with r = 1 is W = 2 * 3^(q-1) * u - 1.
type BlockResult struct {
	Y *big.Int
	A uint
	Z *big.Int
	Q uint
	U *big.Int
	W *big.Int
	// Steps is macrocycle_length: the number of T applications from Y to W (= Q).
	Steps uint
}

// Block computes the exact macro-step from y to the next odd state w with
// r(w) = 1. y must be odd, positive and satisfy y = 1 mod 4.
// The cost is one T step plus one power of 3 with exponent q-1, where q is
// bounded by the bit length of T(y).
func Block(y *big.Int) (BlockResult, error) {
	if err := checkOdd(y); err != nil {
		return BlockResult{}, err
	}
	if y.Bit(1) != 0 {
		return BlockResult{}, ErrNotBlockStart
	}
	z := new(big.Int)
	a := stepAcceleratedA(z, y)

	zp1 := new(big.Int).Add(z, one)
	q := zp1.TrailingZeroBits()
	u := new(big.Int).Rsh(zp1, q)

	w := new(big.Int).Exp(three, big.NewInt(int64(q-1)), nil)
	w.Mul(w, u)
	w.Lsh(w, 1)
	w.Sub(w, one)

	return BlockResult{
		Y:     new(big.Int).Set(y),
		A:     a,
		Z:     z,
		Q:     q,
		U:     u,
		W:     w,
		Steps: q,
	}, nil
}
