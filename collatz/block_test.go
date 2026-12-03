package collatz

import (
	"math/big"
	"math/rand/v2"
	"testing"
)

func TestBlockHandoffExamples(t *testing.T) {
	// HANDOFF.md section 11.4.
	b, err := Block(bi(41))
	if err != nil {
		t.Fatal(err)
	}
	if b.A != 2 || b.Z.Cmp(bi(31)) != 0 || b.Q != 5 || b.U.Cmp(bi(1)) != 0 || b.W.Cmp(bi(161)) != 0 || b.Steps != 5 {
		t.Errorf("Block(41) = %+v; want a=2 z=31 q=5 u=1 w=161", b)
	}
	b, err = Block(bi(161))
	if err != nil {
		t.Fatal(err)
	}
	if b.A != 2 || b.Z.Cmp(bi(121)) != 0 || b.Q != 1 || b.U.Cmp(bi(61)) != 0 || b.W.Cmp(bi(121)) != 0 || b.Steps != 1 {
		t.Errorf("Block(161) = %+v; want a=2 z=121 q=1 u=61 w=121", b)
	}
	b, _ = Block(bi(1))
	if b.W.Cmp(bi(1)) != 0 || b.Steps != 1 {
		t.Errorf("Block(1) = %+v; want w=1", b)
	}
}

// directBlock walks T step by step until the next state with r = 1 and checks
// the intermediate r values decrease by exactly one per step (section 11.2).
func directBlock(t *testing.T, y *big.Int) (*big.Int, uint) {
	t.Helper()
	x := new(big.Int)
	stepAccelerated(x, y)
	steps := uint(1)
	prev := r(x)
	for prev > 1 {
		stepAccelerated(x, x)
		steps++
		cur := r(x)
		if cur != prev-1 {
			t.Fatalf("y=%v: r went %d -> %d, want decrease by 1", y, prev, cur)
		}
		prev = cur
	}
	return x, steps
}

func TestBlockMatchesDirectIteration(t *testing.T) {
	rng := rand.New(rand.NewPCG(testSeed, 1))
	for i := 0; i < 600; i++ {
		bits := 3 + rng.IntN(4096)
		y := randomBits(rng, bits)
		y.SetBit(y, 0, 1)
		y.SetBit(y, 1, 0) // y = 1 mod 4, so r(y) = 1
		b, err := Block(y)
		if err != nil {
			t.Fatalf("Block(%v): %v", y, err)
		}
		w, steps := directBlock(t, y)
		if b.W.Cmp(w) != 0 || b.Steps != steps {
			t.Fatalf("y with %d bits: formula w/steps (%d) != direct (%d)", y.BitLen(), b.Steps, steps)
		}
		// a, z, q, u from their definitions: a = v2(3y+1), z = T(y), z+1 = 2^q*u, u odd.
		threeY1 := new(big.Int).Mul(y, bi(3))
		threeY1.Add(threeY1, bi(1))
		z, _ := T(y)
		zq := new(big.Int).Lsh(b.U, b.Q)
		if b.A != threeY1.TrailingZeroBits() || b.Z.Cmp(z) != 0 || b.U.Bit(0) != 1 || zq.Cmp(new(big.Int).Add(z, bi(1))) != 0 {
			t.Fatalf("y with %d bits: inconsistent a=%d q=%d", y.BitLen(), b.A, b.Q)
		}
		if r(b.W) != 1 {
			t.Fatalf("r(w) = %d; want 1", r(b.W))
		}
	}
	// Exhaustive check for small y = 1 mod 4.
	for v := int64(1); v < 200000; v += 4 {
		b, _ := Block(bi(v))
		w, steps := directBlock(t, bi(v))
		if b.W.Cmp(w) != 0 || b.Steps != steps {
			t.Fatalf("y=%d: formula w=%v steps=%d, direct w=%v steps=%d", v, b.W, b.Steps, w, steps)
		}
	}
}

func TestBlockLongChain(t *testing.T) {
	// Long blocks: take z = 2^q - 1 and y = (4z - 1)/3 whenever it is an
	// integer with y = 1 mod 4. Then T(y) = z (a = 2) and the block has q
	// steps, which random inputs almost never produce for large q.
	for q := uint(2); q < 400; q++ {
		z := new(big.Int).Sub(new(big.Int).Lsh(bi(1), q), bi(1))
		num := new(big.Int).Lsh(z, 2)
		num.Sub(num, bi(1))
		y, rem := new(big.Int).QuoRem(num, bi(3), new(big.Int))
		if rem.Sign() != 0 || y.Bit(0) == 0 || y.Bit(1) != 0 {
			continue
		}
		b, err := Block(y)
		if err != nil {
			t.Fatal(err)
		}
		w, steps := directBlock(t, y)
		if b.Q != q || b.W.Cmp(w) != 0 || b.Steps != steps {
			t.Fatalf("q=%d: got q=%d steps=%d, direct steps=%d", q, b.Q, b.Steps, steps)
		}
	}
}

func randomBits(rng *rand.Rand, bits int) *big.Int {
	n := new(big.Int)
	for i := 0; i < bits; i += 64 {
		n.Lsh(n, 64)
		n.Or(n, new(big.Int).SetUint64(rng.Uint64()))
	}
	mask := new(big.Int).Sub(new(big.Int).Lsh(bi(1), uint(bits)), bi(1))
	return n.And(n, mask)
}
