package knowledge

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/andysu/collatz-game/collatz"
	"github.com/andysu/collatz-game/ledger"
)

// The checks of an independent pass (cal -verify). They recompute a claim
// from its stored data with their own code, not the code that accepted it in
// the world (the evaluator, ledger.Reproduce and the task checkers). The
// collatz core (collatz.Analyze) is shared, so an error in it is not caught.

// VerifierName names this pass in the entries it writes.
const VerifierName = "knowledge.verify/1"

// ErrLimit is returned for a claim beyond what this pass checks: the result
// is left unchecked, not rejected.
var ErrLimit = errors.New("knowledge: beyond the limits of the check")

// Limits of the checks. The world accepts certificates up to depth 8·4096
// and numbers up to 2^20 bits (the largest tasks.max_level and vm.max_bits).
const (
	MaxDepth         = 1 << 15 // certificate depth
	MaxDirect        = 1 << 16 // numbers below a certificate threshold checked directly; the P1 checker allows 4096
	DirectBudget     = 1 << 20 // standard steps allowed for a direct check
	DefaultRecheck   = 100     // a candidate is rechecked with this many times its budget
	MaxCandidateBits = 1 << 20
)

// CheckRecord checks a record claim against its line r in the discovery
// ledger and recomputes the value with collatz.Analyze. Metrics the
// evaluator does not set (macrocycle_length, cycle_candidate) give ErrLimit.
func CheckRecord(c Claim, r ledger.Record) error {
	if c.LedgerSeq == nil || *c.LedgerSeq != r.Seq || string(r.Metric) != c.Metric || r.Start != c.Number || r.Value != c.Value {
		return fmt.Errorf("the claim differs from ledger record %d", r.Seq)
	}
	start, ok := canonical(r.Start)
	if !ok || start.Sign() <= 0 {
		return fmt.Errorf("malformed start %q", r.Start)
	}
	var mp collatz.Map
	switch r.Map {
	case collatz.Standard.String():
		mp = collatz.Standard
	case collatz.Accelerated.String():
		mp = collatz.Accelerated
	default:
		return fmt.Errorf("unknown map %q", r.Map)
	}
	m, err := collatz.Analyze(start, mp, r.Budget)
	if err != nil {
		return err
	}
	var got string
	switch r.Metric {
	case ledger.TotalStoppingTime, ledger.OddStoppingTime:
		if !m.Reached1 {
			return fmt.Errorf("does not reach 1 within %d steps", r.Budget)
		}
		got = fmt.Sprint(m.StoppingTime)
	case ledger.FirstDescentTime, ledger.OddFirstDescentTime:
		if !m.Descended {
			return fmt.Errorf("does not descend within %d steps", r.Budget)
		}
		got = fmt.Sprint(m.FirstDescentTime)
	case ledger.PeakRatio:
		got = m.PeakRatio().String()
	case ledger.PeakValue:
		got = m.PeakValue.String()
	case ledger.PeakTime:
		got = fmt.Sprint(m.PeakTime)
	case ledger.TrajectoryLength:
		got = fmt.Sprint(m.Steps)
	default:
		return fmt.Errorf("%w: metric %s", ErrLimit, r.Metric)
	}
	if got != r.Value {
		return fmt.Errorf("%s of %s is %s, not %s", r.Metric, r.Start, got, r.Value)
	}
	return nil
}

// CheckCertificate checks a P1 certificate (class c mod 2^j, parity vector v,
// threshold N) of first descent: every n ≡ c mod 2^j with n > 1 goes below n
// under the Terras map T (x/2 or (3x+1)/2) within j steps or, for 1 < n < N,
// under the standard map at all. It derives the affine form of T^j on the
// class by running T on the representative c + 2^j.
func CheckCertificate(c Claim) error {
	class, ok1 := canonical(c.Class)
	vec, ok2 := canonical(c.Vector)
	n0, ok3 := canonical(c.Threshold)
	j := c.Depth
	if !ok1 || !ok2 || !ok3 || j < 1 || class.BitLen() > j || vec.BitLen() > j {
		return fmt.Errorf("malformed certificate")
	}
	if j > MaxDepth {
		return fmt.Errorf("%w: depth %d", ErrLimit, j)
	}
	mod := new(big.Int).Lsh(big.NewInt(1), uint(j))
	r := new(big.Int).Add(class, mod) // the same parities as every n ≡ c mod 2^j for j steps
	x := new(big.Int).Set(r)
	pow3 := big.NewInt(1)
	three := big.NewInt(3)
	for i := 0; i < j; i++ {
		odd := x.Bit(0) == 1
		if odd != (vec.Bit(i) == 1) {
			return fmt.Errorf("the parity vector differs from the class at step %d", i+1)
		}
		if odd {
			x.Mul(x, three).Add(x, big.NewInt(1))
			pow3.Mul(pow3, three)
		}
		x.Rsh(x, 1)
		// After i+1 steps T^(i+1)(n) ≈ n·3^o/2^(i+1): the class descends for
		// large n first at the step where 3^o < 2^(i+1).
		if below := pow3.Cmp(new(big.Int).Lsh(big.NewInt(1), uint(i+1))) < 0; below != (i+1 == j) {
			return fmt.Errorf("the class does not first descend at step %d", j)
		}
	}
	// T^j(n) = (3^o·n + b)/2^j on the class: b = T^j(r)·2^j − 3^o·r.
	b := new(big.Int).Lsh(x, uint(j))
	b.Sub(b, new(big.Int).Mul(pow3, r))
	gap := new(big.Int).Sub(mod, pow3)
	if b.Sign() < 0 {
		return fmt.Errorf("negative offset")
	}
	// n·gap > b ⇔ T^j(n) < n; the smallest such n is ⌊b/gap⌋ + 1.
	want := new(big.Int).Quo(b, gap)
	want.Add(want, big.NewInt(1))
	if n0.Cmp(want) != 0 {
		return fmt.Errorf("threshold %s, the smallest valid is %s", n0, want)
	}
	count := 0
	for n := new(big.Int).Set(class); n.Cmp(n0) < 0; n.Add(n, mod) {
		if n.Cmp(big.NewInt(1)) <= 0 {
			continue
		}
		if count++; count > MaxDirect {
			return fmt.Errorf("more than %d numbers below the threshold", MaxDirect)
		}
		m, err := collatz.Analyze(n, collatz.Standard, DirectBudget)
		if err != nil {
			return err
		}
		if !m.Descended {
			return fmt.Errorf("%s does not descend within %d steps", n, DirectBudget)
		}
	}
	return nil
}

// CheckCandidate runs the standard trajectory of a candidate number for
// budget steps. It returns the first descent time if the number goes below
// itself: the candidate is not a counterexample.
func CheckCandidate(c Claim, budget uint64) (step uint64, descended bool, err error) {
	n, ok := canonical(c.Number)
	if !ok || n.Sign() <= 0 || n.Bit(0) == 0 {
		return 0, false, fmt.Errorf("malformed candidate")
	}
	if n.BitLen() > MaxCandidateBits {
		return 0, false, fmt.Errorf("%w: %d bits", ErrLimit, n.BitLen())
	}
	m, err := collatz.Analyze(n, collatz.Standard, budget)
	if err != nil {
		return 0, false, err
	}
	return m.FirstDescentTime, m.Descended, nil
}

func canonical(s string) (*big.Int, bool) {
	v, ok := new(big.Int).SetString(s, 10)
	if !ok || v.String() != s || v.Sign() < 0 {
		return nil, false
	}
	return v, true
}
