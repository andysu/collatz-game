// Package tasks is the registry of task families of CAL v1 (docs/ARCH.md
// 22.7): kernel code that generates instances and checks answers. Organisms
// never see this code; they request instances and submit answers through the
// VM (docs/ARCH.md 12.6, item 6).
//
// A family has a numeric ID used by the TASK instruction, a name, a version
// and an answer length. Level l of every family works with numbers of 8·l
// bits. Instances come from a random stream that depends only on the task
// seed, the family, the level, the organism, the tick and the request number,
// so they do not depend on the order in which organisms run.
package tasks

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math/big"
	"math/rand/v2"

	"github.com/andysu/collatz-game/collatz"
)

// ID is the numeric family identifier passed to TASK.
type ID int

// Family IDs.
const (
	C1     ID = 1 // σ(n) for odd n
	C5     ID = 2 // block parameters (a, q, w)
	S1     ID = 3 // parity vector of n for k Terras steps
	S2     ID = 4 // affine formula of a residue class
	S3     ID = 5 // odd predecessor under (3x+1)/2
	R2     ID = 6 // odd n with a long first descent and a given upper half
	P1     ID = 7 // descent certificate of a residue class
	NumIDs    = 8 // IDs are 1..NumIDs-1
)

// BitsPerLevel is the bit length of the numbers of level 1.
const BitsPerLevel = 8

// SigmaBudget bounds the steps spent computing σ(n) for one instance. An
// instance whose σ exceeds it is replaced by another draw (it would be a
// candidate, not a task).
const SigmaBudget = 1 << 20

// ErrUnknownFamily is returned by Lookup for an unknown or unimplemented ID.
var ErrUnknownFamily = errors.New("tasks: unknown family")

// Instance is one issued task.
type Instance struct {
	Family ID
	Level  int
	Params [2]*big.Int // nil for an unused parameter
	want   []*big.Int  // expected answer of exact families; nil for search families
}

// Family describes one task family.
type Family struct {
	ID        ID
	Name      string
	Version   int
	AnswerLen int
	generate  func(bits int, rng *rand.Rand) (params [2]*big.Int, want []*big.Int)
	check     func(inst Instance, ans []*big.Int) bool // nil: the answer must equal want
	// Discovery families are paid a fixed sum once per discovery, outside
	// the task pool (ARCH 14.5, item 3); the others share the pool.
	Discovery bool
	novelty   func(inst Instance, ans []*big.Int) []*big.Int // nil: the instance parameters
}

// NoveltyValues returns the values that identify a correct answer for the
// rule "earns once" (ARCH 14.4, 22.7 item 8): the instance parameters, or
// for P1 the certified class (c, j).
func (f Family) NoveltyValues(inst Instance, ans []*big.Int) []*big.Int {
	if f.novelty != nil {
		return f.novelty(inst, ans)
	}
	return inst.Params[:]
}

// Generate draws an instance of level l (bits = BitsPerLevel·l).
func (f Family) Generate(level int, rng *rand.Rand) Instance {
	p, want := f.generate(BitsPerLevel*level, rng)
	return Instance{Family: f.ID, Level: level, Params: p, want: want}
}

// Check reports whether ans is a correct answer to inst. ans must have
// AnswerLen values; the slices are not kept.
func (f Family) Check(inst Instance, ans []*big.Int) bool {
	if f.check != nil {
		return len(ans) == f.AnswerLen && f.check(inst, ans)
	}
	if len(ans) != len(inst.want) {
		return false
	}
	for i, w := range inst.want {
		if ans[i] == nil || ans[i].Cmp(w) != 0 {
			return false
		}
	}
	return true
}

var registry = map[ID]Family{
	C1: {ID: C1, Name: "C1", Version: 1, AnswerLen: 1, generate: genC1},
	S1: {ID: S1, Name: "S1", Version: 1, AnswerLen: 1, generate: genS1},
	S3: {ID: S3, Name: "S3", Version: 1, AnswerLen: 1, generate: genS3},
	C5: {ID: C5, Name: "C5", Version: 1, AnswerLen: 3, generate: genC5},
	S2: {ID: S2, Name: "S2", Version: 1, AnswerLen: 2, generate: genS2},
	R2: {ID: R2, Name: "R2", Version: 1, AnswerLen: 1, generate: genR2, check: checkR2},
	P1: {ID: P1, Name: "P1", Version: 1, AnswerLen: 5, generate: genP1, check: checkP1, Discovery: true,
		novelty: func(_ Instance, ans []*big.Int) []*big.Int { return []*big.Int{ans[0], ans[2]} }},
}

// Lookup returns the family with the given ID.
func Lookup(id ID) (Family, error) {
	f, ok := registry[id]
	if !ok {
		return Family{}, ErrUnknownFamily
	}
	return f, nil
}

// Implemented reports whether id names an implemented family.
func Implemented(id ID) bool { _, ok := registry[id]; return ok }

// Name returns the family name of id ("C1", …), also for reserved IDs.
func Name(id ID) string {
	names := [NumIDs]string{"", "C1", "C5", "S1", "S2", "S3", "R2", "P1"}
	if id < 1 || id >= NumIDs {
		return ""
	}
	return names[id]
}

// Stream returns the random source of request number req of organism org at
// tick for family and level, under the task seed.
func Stream(seed uint64, family ID, level int, org, tick, req uint64) *rand.Rand {
	var b [8 + 6*8]byte
	copy(b[:8], "CALtask1")
	for i, v := range []uint64{seed, uint64(family), uint64(level), org, tick, req} {
		binary.LittleEndian.PutUint64(b[8+8*i:], v)
	}
	h := sha256.Sum256(b[:])
	return rand.New(rand.NewPCG(binary.LittleEndian.Uint64(h[:8]), binary.LittleEndian.Uint64(h[8:16])))
}

// randomBits returns a uniform number of exactly bits bits (top bit set).
func randomBits(bits int, rng *rand.Rand) *big.Int {
	buf := make([]byte, (bits+7)/8)
	for i := range buf {
		buf[i] = byte(rng.Uint32())
	}
	if r := bits % 8; r != 0 {
		buf[0] &= byte(1)<<r - 1
	}
	n := new(big.Int).SetBytes(buf)
	return n.SetBit(n, bits-1, 1)
}

// randomBelow returns a uniform number in [0, 2^bits).
func randomBelow(bits int, rng *rand.Rand) *big.Int {
	n := randomBits(bits+1, rng)
	return n.SetBit(n, bits, 0)
}

// Sigma returns σ(n) = min{k ≥ 1 : C^k(n) < n} for n > 1, or ok = false if
// the trajectory does not go below n within budget steps.
func Sigma(n *big.Int, budget uint64) (uint64, bool) {
	x := new(big.Int).Set(n)
	for k := uint64(1); k <= budget; k++ {
		x, _ = collatz.C(x) // x >= 1 throughout
		if x.Cmp(n) < 0 {
			return k, true
		}
	}
	return 0, false
}

// genC1: odd n of exactly bits bits; the answer is σ(n).
func genC1(bits int, rng *rand.Rand) ([2]*big.Int, []*big.Int) {
	for {
		n := randomBits(bits, rng)
		n.SetBit(n, 0, 1)
		if s, ok := Sigma(n, SigmaBudget); ok {
			return [2]*big.Int{n, nil}, []*big.Int{new(big.Int).SetUint64(s)}
		}
	}
}

// ParityVector returns the parity vector of n for k steps of the Terras map
// (x/2 for even x, (3x+1)/2 for odd x): bit i is the parity of T^i(n).
func ParityVector(n *big.Int, k int) *big.Int {
	x := new(big.Int).Set(n)
	v := new(big.Int)
	for i := 0; i < k; i++ {
		if x.Bit(0) == 1 {
			v.SetBit(v, i, 1)
			x.Mul(x, big.NewInt(3))
			x.Add(x, big.NewInt(1))
		}
		x.Rsh(x, 1)
	}
	return v
}

// genS1: n of exactly bits bits and k = bits; the answer is the parity vector.
func genS1(bits int, rng *rand.Rand) ([2]*big.Int, []*big.Int) {
	n := randomBits(bits, rng)
	return [2]*big.Int{n, big.NewInt(int64(bits))}, []*big.Int{ParityVector(n, bits)}
}

// Predecessor returns the odd x with (3x+1)/2 = m, or 0 if there is none
// (exactly when m ≢ 2 mod 3).
func Predecessor(m *big.Int) *big.Int {
	x := new(big.Int).Lsh(m, 1)
	x.Sub(x, big.NewInt(1))
	q, r := new(big.Int).QuoRem(x, big.NewInt(3), new(big.Int))
	if m.Sign() <= 0 || r.Sign() != 0 {
		return new(big.Int)
	}
	return q
}

// genS3: m of exactly bits bits; the answer is its odd predecessor or 0.
func genS3(bits int, rng *rand.Rand) ([2]*big.Int, []*big.Int) {
	m := randomBits(bits, rng)
	return [2]*big.Int{m, nil}, []*big.Int{Predecessor(m)}
}

// genC5: odd n ≡ 1 mod 4 (r(n) = 1) of exactly bits bits; the answer is the
// block (a, q, w) of collatz.Block: a = v2(3n+1), z = T(n), z+1 = 2^q·u with
// u odd, w = 2·3^(q-1)·u − 1 the next odd state with r = 1.
func genC5(bits int, rng *rand.Rand) ([2]*big.Int, []*big.Int) {
	n := randomBits(bits, rng)
	n.SetBit(n, 0, 1)
	n.SetBit(n, 1, 0)
	b, err := collatz.Block(n)
	if err != nil {
		panic("tasks: C5 instance outside the block domain") // n is odd, > 1 and ≡ 1 mod 4
	}
	return [2]*big.Int{n, nil}, []*big.Int{new(big.Int).SetUint64(uint64(b.A)), new(big.Int).SetUint64(uint64(b.Q)), b.W}
}

// Affine returns (o, b) with T^k(n) = (3^o·n + b)/2^k for every n ≡ c mod
// 2^k, where T is the Terras map (x/2 or (3x+1)/2) and 0 ≤ c < 2^k: o is the
// number of odd steps among the first k, fixed by c.
func Affine(c *big.Int, k int) (o, b *big.Int) {
	x := new(big.Int).Set(c)
	b = new(big.Int)
	ones := 0
	for i := 0; i < k; i++ {
		if x.Bit(0) == 1 { // (3^o·n + b)/2^i is odd: the next value is (3^(o+1)·n + 3b + 2^i)/2^(i+1)
			ones++
			b.Mul(b, big.NewInt(3))
			b.Add(b, new(big.Int).Lsh(big.NewInt(1), uint(i)))
			x.Mul(x, big.NewInt(3))
			x.Add(x, big.NewInt(1))
		}
		x.Rsh(x, 1)
	}
	return big.NewInt(int64(ones)), b
}

// genS2: the class c mod 2^k with c uniform in [0, 2^k) and k = bits; the
// answer is (o, b) of Affine.
func genS2(bits int, rng *rand.Rand) ([2]*big.Int, []*big.Int) {
	c := randomBelow(bits, rng)
	o, b := Affine(c, bits)
	return [2]*big.Int{c, big.NewInt(int64(bits))}, []*big.Int{o, b}
}

// Tau is the R2 threshold for b-bit numbers: τ(b) = 3b. Measured with the
// upper half fixed at random: 5 of the 8 possible upper halves of 8-bit
// numbers, 118 of 128 at 16 bits and all at 24 bits admit a solution, and a
// random odd lower half reaches τ with probability 9 %, 2.4 % and 1 %; at 64, 128
// and 256 bits a search over lower halves ending in many 1 bits solved all of
// 40 instances, while all ones alone fails for about half of them. σ of random
// numbers barely depends on b (99.9th percentile about 140).
func Tau(b int) int { return 3 * b }

// genR2: the upper half of n is fixed at random: the parameters are base,
// a b-bit number whose lower b/2 bits are 0, and τ(b). The organism chooses
// the lower half; each instance earns once, like the computing families.
func genR2(bits int, rng *rand.Rand) ([2]*big.Int, []*big.Int) {
	low := uint(bits / 2)
	base := new(big.Int).Lsh(randomBits(bits-int(low), rng), low)
	return [2]*big.Int{base, big.NewInt(int64(Tau(bits)))}, nil
}

// checkR2 accepts an odd n with base ≤ n < base + 2^(b/2) (the upper half of
// base, b = bit length of base) and σ(n) ≥ τ: the trajectory does not go below
// n within τ − 1 steps. It spends at most τ − 1 steps.
func checkR2(inst Instance, ans []*big.Int) bool {
	n, base, tau := ans[0], inst.Params[0], inst.Params[1].Int64()
	if n == nil || n.Bit(0) == 0 || n.Cmp(base) < 0 {
		return false
	}
	if d := new(big.Int).Sub(n, base); d.BitLen() > base.BitLen()/2 {
		return false
	}
	_, below := Sigma(n, uint64(tau-1))
	return !below
}

// MaxDirectChecks bounds the numbers below the threshold that a P1
// certificate makes the checker test directly.
const MaxDirectChecks = 1 << 12

// genP1: the parameter is the largest depth j = bits the certificate may have.
func genP1(bits int, _ *rand.Rand) ([2]*big.Int, []*big.Int) {
	return [2]*big.Int{big.NewInt(int64(bits)), nil}, nil
}

// checkP1 verifies a descent certificate (c, m, j, v, N) of the class c mod
// 2^m (TRY.md, section 4): every n ≡ c mod 2^m with n > 1 has a first descent.
// Only the canonical form is accepted, so that each class earns once and no
// class is a subclass of another certified one:
//   - m = j ≤ the instance's largest depth, 0 ≤ c < 2^j;
//   - v is the parity vector of c for j Terras steps, with o one bits;
//   - j is the first step with 3^o < 2^j (no shorter prefix descends);
//   - N = ⌊b/(2^j − 3^o)⌋ + 1, the smallest N with N·(2^j − 3^o) > b, where
//     T^j(n) = (3^o·n + b)/2^j on the class, so every n ≥ N of the class
//     satisfies T^j(n) < n; a larger N would only add direct checks;
//   - every n of the class with 1 < n < N descends, checked directly (at most
//     MaxDirectChecks numbers).
//
// Certificates of first descent cannot cover all odd numbers (TRY.md,
// section 4, lemma); the share of certified classes by depth measures progress.
func checkP1(inst Instance, ans []*big.Int) bool {
	c, m, jv, v, n0 := ans[0], ans[1], ans[2], ans[3], ans[4]
	if c == nil || m == nil || jv == nil || v == nil || n0 == nil || !jv.IsInt64() || m.Cmp(jv) != 0 {
		return false
	}
	j := jv.Int64()
	if j < 1 || j > inst.Params[0].Int64() || c.Sign() < 0 || int64(c.BitLen()) > j || v.Cmp(ParityVector(c, int(j))) != 0 {
		return false
	}
	pow3 := big.NewInt(1) // 3^(ones among the first i+1 steps)
	for i := 0; i < int(j); i++ {
		if v.Bit(i) == 1 {
			pow3.Mul(pow3, big.NewInt(3))
		}
		descends := pow3.BitLen() <= i+1 // 3^o < 2^(i+1)
		if descends != (i+1 == int(j)) {
			return false // a shorter prefix descends, or the full vector does not
		}
	}
	_, b := Affine(c, int(j))
	gap := new(big.Int).Lsh(big.NewInt(1), uint(j))
	gap.Sub(gap, pow3)
	minN := new(big.Int).Quo(b, gap)
	if n0.Cmp(minN.Add(minN, big.NewInt(1))) != 0 {
		return false
	}
	mod := new(big.Int).Lsh(big.NewInt(1), uint(j))
	if n0.Cmp(c) > 0 {
		count := new(big.Int).Sub(n0, c)
		count.Add(count, new(big.Int).Sub(mod, big.NewInt(1))).Rsh(count, uint(j))
		if count.Cmp(big.NewInt(MaxDirectChecks)) > 0 {
			return false
		}
	}
	for n := new(big.Int).Set(c); n.Cmp(n0) < 0; n.Add(n, mod) {
		if n.Cmp(big.NewInt(1)) > 0 {
			if _, ok := Sigma(n, SigmaBudget); !ok {
				return false
			}
		}
	}
	return true
}
