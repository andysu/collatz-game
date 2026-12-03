package tasks

import (
	"errors"
	"math/big"
	"testing"

	"github.com/andysu/collatz-game/collatz"
)

func TestSigma(t *testing.T) {
	for n, want := range map[int64]uint64{3: 6, 7: 11, 27: 96, 2: 1, 5: 3} {
		if got, ok := Sigma(big.NewInt(n), 1000); !ok || got != want {
			t.Errorf("σ(%d) = %d, %v; want %d", n, got, ok, want)
		}
	}
	if _, ok := Sigma(big.NewInt(27), 95); ok {
		t.Error("σ(27) found within 95 steps")
	}
}

func TestParityVector(t *testing.T) {
	// 3 -> 5 -> 8 -> 4 -> 2: parities 1, 1, 0, 0.
	if v := ParityVector(big.NewInt(3), 4); v.Int64() != 3 {
		t.Fatalf("got %s", v)
	}
	// 27 -> 41 -> 62 -> 31 -> 47: parities 1, 1, 0, 1 (bit i is step i).
	if v := ParityVector(big.NewInt(27), 4); v.Int64() != 0b1011 {
		t.Fatalf("got %b", v)
	}
}

func TestPredecessor(t *testing.T) {
	for m, want := range map[int64]int64{5: 3, 2: 1, 4: 0, 6: 0, 8: 5, 11: 7, 0: 0, -1: 0} {
		if got := Predecessor(big.NewInt(m)); got.Int64() != want {
			t.Errorf("predecessor(%d) = %s; want %d", m, got, want)
		}
	}
	for m := int64(1); m < 200; m++ {
		x := Predecessor(big.NewInt(m)).Int64()
		if (x != 0) != (m%3 == 2) || x != 0 && (x%2 != 1 || (3*x+1)/2 != m) {
			t.Fatalf("predecessor(%d) = %d", m, x)
		}
	}
}

func TestFamilies(t *testing.T) {
	for _, id := range []ID{C1, S1, S3} {
		f, err := Lookup(id)
		if err != nil || f.ID != id || f.Name != Name(id) || f.AnswerLen != 1 {
			t.Fatalf("%d: %+v, %v", id, f, err)
		}
		for level := 1; level <= 8; level++ {
			for req := uint64(0); req < 20; req++ {
				inst := f.Generate(level, Stream(1, id, level, 5, 9, req))
				n := inst.Params[0]
				if n.BitLen() != BitsPerLevel*level || inst.Level != level || inst.Family != id {
					t.Fatalf("%s level %d: parameter %s", f.Name, level, n)
				}
				var want *big.Int
				switch id {
				case C1:
					s, _ := Sigma(n, SigmaBudget)
					want = new(big.Int).SetUint64(s)
					if n.Bit(0) != 1 {
						t.Fatalf("C1: even n %s", n)
					}
				case S1:
					if inst.Params[1].Int64() != int64(BitsPerLevel*level) {
						t.Fatalf("S1: k = %s", inst.Params[1])
					}
					want = ParityVector(n, BitsPerLevel*level)
				case S3:
					want = Predecessor(n)
				}
				if !f.Check(inst, []*big.Int{want}) {
					t.Fatalf("%s: the correct answer is rejected", f.Name)
				}
				if f.Check(inst, []*big.Int{new(big.Int).Add(want, big.NewInt(1))}) || f.Check(inst, nil) || f.Check(inst, []*big.Int{nil}) {
					t.Fatalf("%s: a wrong answer is accepted", f.Name)
				}
			}
		}
	}
	for _, id := range []ID{0, NumIDs} {
		if _, err := Lookup(id); !errors.Is(err, ErrUnknownFamily) || Implemented(id) {
			t.Errorf("%d: %v", id, err)
		}
	}
	if Name(P1) != "P1" || Name(0) != "" || Name(NumIDs) != "" {
		t.Fatal("Name")
	}
}

func TestStream(t *testing.T) {
	a := Stream(1, C1, 2, 3, 4, 5).Uint64()
	if a != Stream(1, C1, 2, 3, 4, 5).Uint64() {
		t.Fatal("stream not deterministic")
	}
	for i, s := range []uint64{Stream(2, C1, 2, 3, 4, 5).Uint64(), Stream(1, S1, 2, 3, 4, 5).Uint64(), Stream(1, C1, 3, 3, 4, 5).Uint64(),
		Stream(1, C1, 2, 4, 4, 5).Uint64(), Stream(1, C1, 2, 3, 5, 5).Uint64(), Stream(1, C1, 2, 3, 4, 6).Uint64()} {
		if s == a {
			t.Fatalf("argument %d does not change the stream", i)
		}
	}
}

// The block of y = 41 (HANDOFF.md 11.4): a = 2, z = 31, q = 5, w = 161.
func TestC5(t *testing.T) {
	f, _ := Lookup(C5)
	if f.AnswerLen != 3 {
		t.Fatal(f.AnswerLen)
	}
	for level := 1; level <= 8; level++ {
		for req := uint64(0); req < 20; req++ {
			inst := f.Generate(level, Stream(1, C5, level, 5, 9, req))
			n := inst.Params[0]
			if n.BitLen() != BitsPerLevel*level || n.Bit(0) != 1 || n.Bit(1) != 0 || inst.Params[1] != nil {
				t.Fatalf("level %d: n = %s", level, n)
			}
			b, _ := collatz.Block(n)
			want := []*big.Int{big.NewInt(int64(b.A)), big.NewInt(int64(b.Q)), b.W}
			if !f.Check(inst, want) {
				t.Fatalf("n = %s: correct answer rejected", n)
			}
			for i := range want {
				bad := append([]*big.Int(nil), want...)
				bad[i] = new(big.Int).Add(want[i], big.NewInt(1))
				if f.Check(inst, bad) || f.Check(inst, want[:2]) {
					t.Fatalf("n = %s: wrong answer accepted", n)
				}
			}
		}
	}
	inst := Instance{Family: C5, Level: 1, Params: [2]*big.Int{big.NewInt(41)}, want: []*big.Int{big.NewInt(2), big.NewInt(5), big.NewInt(161)}}
	b, _ := collatz.Block(big.NewInt(41))
	if !f.Check(inst, []*big.Int{big.NewInt(int64(b.A)), big.NewInt(int64(b.Q)), b.W}) {
		t.Fatalf("block of 41: %+v", b)
	}
}

// T^k(n) = (3^o·n + b)/2^k for every n ≡ c mod 2^k, checked by direct iteration.
func TestS2Affine(t *testing.T) {
	f, _ := Lookup(S2)
	terras := func(n *big.Int, k int) *big.Int {
		x := new(big.Int).Set(n)
		for i := 0; i < k; i++ {
			if x.Bit(0) == 1 {
				x.Mul(x, big.NewInt(3)).Add(x, big.NewInt(1))
			}
			x.Rsh(x, 1)
		}
		return x
	}
	for level := 1; level <= 4; level++ {
		k := BitsPerLevel * level
		for req := uint64(0); req < 20; req++ {
			inst := f.Generate(level, Stream(1, S2, level, 5, 9, req))
			c := inst.Params[0]
			if c.Sign() < 0 || c.BitLen() > k || inst.Params[1].Int64() != int64(k) {
				t.Fatalf("level %d: c = %s, k = %s", level, c, inst.Params[1])
			}
			o, b := Affine(c, k)
			if !f.Check(inst, []*big.Int{o, b}) || f.Check(inst, []*big.Int{o, new(big.Int).Add(b, big.NewInt(1))}) {
				t.Fatal("check")
			}
			pow := new(big.Int).Exp(big.NewInt(3), o, nil)
			for m := int64(0); m < 5; m++ {
				n := new(big.Int).Add(c, new(big.Int).Lsh(big.NewInt(m), uint(k)))
				want := new(big.Int).Mul(pow, n)
				want.Add(want, b).Rsh(want, uint(k))
				if terras(n, k).Cmp(want) != 0 {
					t.Fatalf("c = %s, k = %d, m = %d: formula %s", c, k, m, want)
				}
			}
		}
	}
	if o, b := Affine(big.NewInt(0), 8); o.Sign() != 0 || b.Sign() != 0 {
		t.Fatal("class 0")
	}
}

// R2 accepts exactly the odd n with the given upper half and σ(n) ≥ τ(b).
func TestR2(t *testing.T) {
	f, _ := Lookup(R2)
	solvable := 0
	for level := 1; level <= 2; level++ {
		b := BitsPerLevel * level
		low := b / 2
		for req := uint64(0); req < 20; req++ {
			inst := f.Generate(level, Stream(1, R2, level, 5, 9, req))
			base, tau := inst.Params[0], inst.Params[1].Int64()
			if base.BitLen() != b || base.Int64()&(1<<low-1) != 0 || tau != int64(Tau(b)) {
				t.Fatalf("level %d: base %b, τ %d", level, base, tau)
			}
			found := false
			for x := int64(-1); x <= 1<<low; x++ {
				n := new(big.Int).Add(base, big.NewInt(x))
				want := x >= 0 && x < 1<<low && x%2 == 1
				if want {
					s, _ := Sigma(n, SigmaBudget)
					want = s >= uint64(tau)
				}
				if got := f.Check(inst, []*big.Int{n}); got != want {
					t.Fatalf("base %d, n %d: %v", base, n, got)
				}
				found = found || want
			}
			if found {
				solvable++
			}
			if f.Check(inst, []*big.Int{nil}) || f.Check(inst, nil) {
				t.Fatal("empty answer accepted")
			}
		}
	}
	if solvable < 25 {
		t.Fatalf("only %d of 40 instances solvable", solvable)
	}
	inst := f.Generate(8, Stream(1, R2, 8, 5, 9, 0))
	if inst.Params[0].BitLen() != 64 || inst.Params[0].Uint64()&(1<<32-1) != 0 {
		t.Fatalf("base %x", inst.Params[0])
	}
}

// canonicalP1 returns the canonical certificate of the class c mod 2^j with
// the smallest threshold, or nil if j is not the first descent step of c.
func canonicalP1(c *big.Int, j int) []*big.Int {
	v := ParityVector(c, j)
	pow3 := big.NewInt(1)
	for i := 0; i < j; i++ {
		if v.Bit(i) == 1 {
			pow3.Mul(pow3, big.NewInt(3))
		}
		if (pow3.BitLen() <= i+1) != (i+1 == j) {
			return nil
		}
	}
	_, b := Affine(c, j)
	gap := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), uint(j)), pow3)
	n0 := new(big.Int).Quo(b, gap)
	n0.Add(n0, big.NewInt(1))
	return []*big.Int{new(big.Int).Set(c), big.NewInt(int64(j)), big.NewInt(int64(j)), v, n0}
}

// Canonical certificates exist exactly for the classes whose first descent
// step is j: 1, 1, 0, 1, 2, 0, 3, 7, 0, 12, 0, 30 classes for j = 1..12, and
// those up to j = 8 leave 19 of the 128 odd classes mod 2^8 (14.8 %, TRY.md
// section 4) uncovered.
func TestP1Canonical(t *testing.T) {
	f, _ := Lookup(P1)
	if !f.Discovery || f.AnswerLen != 5 {
		t.Fatalf("%+v", f)
	}
	inst := f.Generate(2, nil) // depth up to 16
	want := []int{1, 1, 0, 1, 2, 0, 3, 7, 0, 12, 0, 30}
	covered := 0
	for j := 1; j <= 12; j++ {
		count := 0
		for c := int64(0); c < 1<<j; c++ {
			cert := canonicalP1(big.NewInt(c), j)
			if cert == nil {
				continue
			}
			count++
			if j <= 8 {
				covered += 1 << (8 - j)
			}
			if !f.Check(inst, cert) {
				t.Fatalf("c = %d, j = %d: canonical certificate rejected", c, j)
			}
			if k := f.NoveltyValues(inst, cert); k[0].Int64() != c || k[1].Int64() != int64(j) {
				t.Fatalf("novelty %v", k)
			}
		}
		if count != want[j-1] {
			t.Fatalf("j = %d: %d classes, want %d", j, count, want[j-1])
		}
	}
	if 256-covered != 19 {
		t.Fatalf("uncovered classes mod 2^8: %d", 256-covered)
	}
}

// Non-canonical or false certificates are rejected.
func TestP1Rejects(t *testing.T) {
	f, _ := Lookup(P1)
	inst := f.Generate(1, nil)            // depth up to 8
	good := canonicalP1(big.NewInt(3), 4) // 3 -> 5 -> 8 -> 4 -> 2: o = 2, 9 < 16
	if good == nil || !f.Check(inst, good) {
		t.Fatal("certificate of 3 mod 16 rejected")
	}
	mod := func(i int, v *big.Int) []*big.Int {
		a := append([]*big.Int(nil), good...)
		a[i] = v
		return a
	}
	n := func(x int64) *big.Int { return big.NewInt(x) }
	var deep []*big.Int // a canonical certificate of depth 10 > 8
	for c := int64(1); deep == nil; c += 2 {
		deep = canonicalP1(n(c), 10)
	}
	for name, ans := range map[string][]*big.Int{
		"m differs from j":  mod(1, n(5)),
		"wrong vector":      mod(3, n(0b0111)),
		"threshold too low": mod(4, new(big.Int).Sub(good[4], n(1))),
		"zero threshold":    mod(4, n(0)),
		"c above 2^j":       mod(0, n(19)),
		"negative c":        mod(0, n(-13)),
		"nil value":         mod(2, nil),
		"huge threshold":    mod(4, new(big.Int).Lsh(n(1), 40)),
		// 1 mod 4 descends at j = 2, so 1 mod 8 is not canonical.
		"not first descent": {n(1), n(3), n(3), ParityVector(n(1), 3), n(2)},
		// -1 mod 2^8 climbs for all 8 steps: no descent.
		"no descent":        {n(255), n(8), n(8), ParityVector(n(255), 8), n(1 << 20)},
		"deeper than level": deep,
	} {
		if ans == nil {
			t.Fatalf("%s: no answer", name)
		}
		if f.Check(inst, ans) {
			t.Errorf("%s: accepted", name)
		}
	}
	// Only the smallest threshold is canonical: a larger one would only make
	// the checker test more numbers directly.
	if f.Check(inst, mod(4, new(big.Int).Add(good[4], n(16*100)))) {
		t.Fatal("larger threshold accepted")
	}
}
