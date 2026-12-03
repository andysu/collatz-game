package collatz

import (
	"errors"
	"math/big"
	"testing"
)

const testSeed = 20261203

func bi(v int64) *big.Int { return big.NewInt(v) }

func mustBig(t *testing.T, s string) *big.Int {
	t.Helper()
	v, ok := new(big.Int).SetString(s, 10)
	if !ok {
		t.Fatalf("bad integer literal %q", s)
	}
	return v
}

// refMetrics is an independent uint64 reference implementation used to
// cross-check Analyze on small inputs.
type refMetrics struct {
	stopping, descent, peak, peakTime uint64
	descended                         bool
}

func refStandard(n uint64) uint64 {
	if n%2 == 0 {
		return n / 2
	}
	return 3*n + 1
}

func refAccelerated(n uint64) uint64 {
	x := 3*n + 1
	for x%2 == 0 {
		x /= 2
	}
	return x
}

func refAnalyze(n uint64, step func(uint64) uint64) refMetrics {
	r := refMetrics{peak: n}
	x := n
	for k := uint64(1); x != 1; k++ {
		x = step(x)
		if x > r.peak {
			r.peak, r.peakTime = x, k
		}
		if !r.descended && x < n {
			r.descended, r.descent = true, k
		}
		if x == 1 {
			r.stopping = k
		}
	}
	return r
}

func TestStepFunctions(t *testing.T) {
	cases := []struct{ n, c int64 }{{1, 4}, {2, 1}, {3, 10}, {6, 3}, {7, 22}, {27, 82}}
	for _, tc := range cases {
		got, err := C(bi(tc.n))
		if err != nil || got.Cmp(bi(tc.c)) != 0 {
			t.Errorf("C(%d) = %v, %v; want %d", tc.n, got, err, tc.c)
		}
	}
	// T on the n = 41 odd trajectory from HANDOFF.md section 11.4.
	chain := []int64{41, 31, 47, 71, 107, 161, 121}
	for i := 0; i+1 < len(chain); i++ {
		got, err := T(bi(chain[i]))
		if err != nil || got.Cmp(bi(chain[i+1])) != 0 {
			t.Errorf("T(%d) = %v, %v; want %d", chain[i], got, err, chain[i+1])
		}
	}
	if got, _ := T(bi(1)); got.Cmp(bi(1)) != 0 {
		t.Errorf("T(1) = %v; want 1", got)
	}
}

func TestArgumentsNotModified(t *testing.T) {
	n := bi(27)
	_, _ = C(n)
	_, _ = T(n)
	_, _ = Analyze(n, Standard, 1000)
	_, _ = DetectCycle(n, Standard, 1000)
	if n.Cmp(bi(27)) != 0 {
		t.Fatalf("argument modified: %v", n)
	}
	y := bi(41)
	_, _ = Block(y)
	if y.Cmp(bi(41)) != 0 {
		t.Fatalf("Block modified argument: %v", y)
	}
}

func TestV2AndR(t *testing.T) {
	v2cases := []struct {
		m    int64
		want uint
	}{{1, 0}, {2, 1}, {12, 2}, {1024, 10}, {124, 2}}
	for _, tc := range v2cases {
		got, err := V2(bi(tc.m))
		if err != nil || got != tc.want {
			t.Errorf("V2(%d) = %d, %v; want %d", tc.m, got, err, tc.want)
		}
	}
	rcases := []struct {
		n    int64
		want uint
	}{{1, 1}, {3, 2}, {5, 1}, {7, 3}, {31, 5}, {41, 1}, {161, 1}}
	for _, tc := range rcases {
		got, err := R(bi(tc.n))
		if err != nil || got != tc.want {
			t.Errorf("R(%d) = %d, %v; want %d", tc.n, got, err, tc.want)
		}
	}
	// v2 of a big power of two.
	p := new(big.Int).Lsh(bi(3), 5000)
	if got, _ := V2(p); got != 5000 {
		t.Errorf("V2(3*2^5000) = %d; want 5000", got)
	}
}

func TestDomainErrors(t *testing.T) {
	if _, err := C(bi(0)); !errors.Is(err, ErrNonPositive) {
		t.Errorf("C(0) error = %v", err)
	}
	if _, err := C(nil); !errors.Is(err, ErrNonPositive) {
		t.Errorf("C(nil) error = %v", err)
	}
	if _, err := C(bi(-3)); !errors.Is(err, ErrNonPositive) {
		t.Errorf("C(-3) error = %v", err)
	}
	if _, err := T(bi(4)); !errors.Is(err, ErrNotOdd) {
		t.Errorf("T(4) error = %v", err)
	}
	if _, err := V2(bi(0)); !errors.Is(err, ErrNonPositive) {
		t.Errorf("V2(0) error = %v", err)
	}
	if _, err := R(bi(8)); !errors.Is(err, ErrNotOdd) {
		t.Errorf("R(8) error = %v", err)
	}
	if _, err := Analyze(bi(10), Accelerated, 10); !errors.Is(err, ErrNotOdd) {
		t.Errorf("Analyze(10, Accelerated) error = %v", err)
	}
	if _, err := Analyze(bi(5), Map(0), 10); !errors.Is(err, ErrUnknownMap) {
		t.Errorf("Analyze with Map(0) error = %v", err)
	}
	if _, err := DetectCycle(bi(0), Standard, 10); !errors.Is(err, ErrNonPositive) {
		t.Errorf("DetectCycle(0) error = %v", err)
	}
	if _, err := Block(bi(8)); !errors.Is(err, ErrNotOdd) {
		t.Errorf("Block(8) error = %v", err)
	}
	if _, err := Block(bi(7)); !errors.Is(err, ErrNotBlockStart) {
		t.Errorf("Block(7) error = %v", err)
	}
}

func TestMapString(t *testing.T) {
	if Standard.String() != "standard" || Accelerated.String() != "accelerated" || Map(9).String() != "unknown" {
		t.Fatal("unexpected Map names")
	}
}
