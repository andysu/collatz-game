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

// Family IDs. Only C1, S1 and S3 are implemented so far; the others are
// reserved for items 8.9.2 and 8.9.3.
const (
	C1     ID = 1 // σ(n) for odd n
	C5     ID = 2 // block parameters (a, q, w)
	S1     ID = 3 // parity vector of n for k Terras steps
	S2     ID = 4 // affine formula of a residue class
	S3     ID = 5 // odd predecessor under (3x+1)/2
	R2     ID = 6 // odd n with a long first descent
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
	want   []*big.Int  // expected answer of exact families
}

// Family describes one task family.
type Family struct {
	ID        ID
	Name      string
	Version   int
	AnswerLen int
	generate  func(bits int, rng *rand.Rand) (params [2]*big.Int, want []*big.Int)
}

// Generate draws an instance of level l (bits = BitsPerLevel·l).
func (f Family) Generate(level int, rng *rand.Rand) Instance {
	p, want := f.generate(BitsPerLevel*level, rng)
	return Instance{Family: f.ID, Level: level, Params: p, want: want}
}

// Check reports whether ans is a correct answer to inst. ans must have
// AnswerLen values; the slices are not kept.
func (f Family) Check(inst Instance, ans []*big.Int) bool {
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
