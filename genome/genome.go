// Package genome creates, mutates, hashes and serializes organism genomes:
// programs for the vm package (HANDOFF.md sections 5, 6.1).
//
// A genome is canonical when every opcode is below vm.NumOps, every register
// operand is below vm.NumRegs and its length is within the configured bounds.
// Random and Mutate only produce canonical genomes. The VM accepts any
// program, so canonical form keeps genomes tidy and hashes meaningful, not safe.
package genome

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"

	"github.com/andysu/collatz-game/dsl"
	"github.com/andysu/collatz-game/vm"
)

// FormatVersion is the first byte of an encoded genome.
const FormatVersion = 1

// Upper bounds accepted by Config.Validate. They keep arithmetic on immediates
// free of overflow and memory for one genome bounded.
const (
	MaxImmRange  = 1 << 40
	MaxGenomeLen = 1 << 16
	// MaxMutationRate bounds the Poisson mean; Knuth's sampler stays exact
	// well beyond it.
	MaxMutationRate = 16
)

const instrSize = 12 // op, a, b, c, imm (int64 little-endian)

var (
	// ErrInvalidGenome is returned for a genome that is not canonical.
	ErrInvalidGenome = errors.New("genome: invalid genome")
	// ErrInvalidEncoding is returned by Decode for malformed bytes.
	ErrInvalidEncoding = errors.New("genome: invalid encoding")
	// ErrInvalidConfig is returned for inconsistent configuration.
	ErrInvalidConfig = errors.New("genome: invalid config")
)

// Genome is a program for the VM: the instructions of format 1, or a module
// genome of format 2 (V2, see v2.go).
type Genome struct {
	Code []vm.Instr
	V2   *dsl.Genome
	prog *vm.Program // V2 compiled
}

// Clone returns an independent copy.
func (g Genome) Clone() Genome {
	if g.V2 != nil {
		c := g.V2.Clone()
		return Genome{V2: &c, prog: g.prog} // the compiled program is never changed
	}
	return Genome{Code: append([]vm.Instr(nil), g.Code...)}
}

// Weights are the relative probabilities of each mutation kind.
type Weights struct {
	Point     float64 `json:"point"`     // replace an opcode
	Operand   float64 `json:"operand"`   // replace one register operand
	Constant  float64 `json:"constant"`  // change an immediate (small step or new value)
	Insert    float64 `json:"insert"`    // insert a random instruction
	Delete    float64 `json:"delete"`    // delete an instruction
	Duplicate float64 `json:"duplicate"` // copy a segment to another position
}

// Config holds genome generation and mutation parameters.
type Config struct {
	MinLen       int     `json:"min_len"`       // minimum length; also the shortest random genome
	InitMaxLen   int     `json:"init_max_len"`  // longest random genome
	MaxLen       int     `json:"max_len"`       // hard length limit for mutation
	ImmRange     int64   `json:"imm_range"`     // random immediates are drawn from [-ImmRange, ImmRange]
	MaxDupLen    int     `json:"max_dup_len"`   // longest duplicated segment
	MutationRate float64 `json:"mutation_rate"` // mean of the Poisson number of mutations per child (ARCH 11.7)
	MaxMutations int     `json:"max_mutations"` // cap on mutations per child
	Weights      Weights `json:"weights"`
	// Format is the genome format of the world: 0 or 1 for the linear
	// genome, 2 for module genomes (V2 holds their parameters; nil selects
	// DefaultV2). Both are left out of the JSON of a format 1 world, so its
	// configuration hash does not change. The fields above are those of
	// format 1.
	Format int       `json:"format,omitempty"`
	V2     *V2Config `json:"v2,omitempty"`
}

// DefaultConfig is the initial configuration.
var DefaultConfig = Config{
	MinLen:       8,
	InitMaxLen:   32,
	MaxLen:       256,
	ImmRange:     64,
	MaxDupLen:    8,
	MutationRate: 1,
	MaxMutations: 16,
	Weights:      Weights{Point: 0.2, Operand: 0.2, Constant: 0.2, Insert: 0.12, Delete: 0.2, Duplicate: 0.08},
}

// Validate checks the configuration.
func (c Config) Validate() error {
	w := c.Weights
	ws := []float64{w.Point, w.Operand, w.Constant, w.Insert, w.Delete, w.Duplicate}
	sum := 0.0
	for _, x := range ws {
		if !(x >= 0) || math.IsInf(x, 1) {
			return fmt.Errorf("%w: mutation weights must be finite and non-negative", ErrInvalidConfig)
		}
		sum += x
	}
	switch {
	case math.IsInf(sum, 1):
		return fmt.Errorf("%w: sum of mutation weights overflows", ErrInvalidConfig)
	case sum <= 0:
		return fmt.Errorf("%w: all mutation weights are zero", ErrInvalidConfig)
	case c.MinLen < 1 || c.InitMaxLen < c.MinLen || c.MaxLen < c.InitMaxLen || c.MaxLen > MaxGenomeLen:
		return fmt.Errorf("%w: need 1 <= min_len <= init_max_len <= max_len <= %d", ErrInvalidConfig, MaxGenomeLen)
	case c.ImmRange < 0 || c.ImmRange > MaxImmRange:
		return fmt.Errorf("%w: imm_range must be in [0, %d]", ErrInvalidConfig, MaxImmRange)
	case c.MaxDupLen < 1:
		return fmt.Errorf("%w: max_dup_len < 1", ErrInvalidConfig)
	case !(c.MutationRate >= 0 && c.MutationRate <= MaxMutationRate):
		return fmt.Errorf("%w: mutation_rate must be in [0, %d]", ErrInvalidConfig, MaxMutationRate)
	case c.MaxMutations < 1:
		return fmt.Errorf("%w: max_mutations < 1", ErrInvalidConfig)
	}
	return c.validateV2()
}

// Validate checks that g is canonical for cfg: of its format, a checked
// module genome for format 2.
func (g Genome) Validate(cfg Config) error {
	if g.Format() != cfg.Version() {
		return fmt.Errorf("%w: format %d in a world of format %d", ErrInvalidGenome, g.Format(), cfg.Version())
	}
	if g.V2 != nil {
		if err := dsl.Check(*g.V2); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidGenome, err)
		}
		return nil
	}
	if len(g.Code) < cfg.MinLen || len(g.Code) > cfg.MaxLen {
		return fmt.Errorf("%w: length %d outside [%d, %d]", ErrInvalidGenome, len(g.Code), cfg.MinLen, cfg.MaxLen)
	}
	for i, in := range g.Code {
		if int(in.Op) >= vm.NumOps || in.A >= vm.NumRegs || in.B >= vm.NumRegs || in.C >= vm.NumRegs {
			return fmt.Errorf("%w: instruction %d is not canonical", ErrInvalidGenome, i)
		}
	}
	return nil
}

func randomImm(cfg Config, rng *rand.Rand) int64 {
	return rng.Int64N(2*cfg.ImmRange+1) - cfg.ImmRange
}

func randomInstr(cfg Config, rng *rand.Rand) vm.Instr {
	return vm.Instr{
		Op:  vm.Op(rng.IntN(vm.NumOps)),
		A:   uint8(rng.IntN(vm.NumRegs)),
		B:   uint8(rng.IntN(vm.NumRegs)),
		C:   uint8(rng.IntN(vm.NumRegs)),
		Imm: randomImm(cfg, rng),
	}
}

// Random returns a random canonical genome with length in [MinLen, InitMaxLen].
func Random(cfg Config, rng *rand.Rand) Genome {
	n := cfg.MinLen + rng.IntN(cfg.InitMaxLen-cfg.MinLen+1)
	g := Genome{Code: make([]vm.Instr, n)}
	for i := range g.Code {
		g.Code[i] = randomInstr(cfg, rng)
	}
	return g
}

// Encode returns the binary form: one version byte, then 12 bytes per
// instruction (op, a, b, c, imm as little-endian int64); for format 2 the
// canonical form of dsl, whose first byte is 2.
func (g Genome) Encode() []byte {
	if g.V2 != nil {
		return g.V2.Encode()
	}
	out := make([]byte, 1, 1+instrSize*len(g.Code))
	out[0] = FormatVersion
	for _, in := range g.Code {
		out = append(out, byte(in.Op), in.A, in.B, in.C)
		out = binary.LittleEndian.AppendUint64(out, uint64(in.Imm))
	}
	return out
}

// Decode parses the output of Encode. For format 1 it does not check
// canonical form (use Validate); a format 2 genome is checked.
func Decode(data []byte) (Genome, error) {
	if len(data) > 0 && data[0] == dsl.Format {
		d, err := dsl.Decode(data)
		if err != nil {
			return Genome{}, fmt.Errorf("%w: %v", ErrInvalidEncoding, err)
		}
		return FromV2(d)
	}
	if len(data) < 1 || data[0] != FormatVersion {
		return Genome{}, fmt.Errorf("%w: missing or unknown version byte", ErrInvalidEncoding)
	}
	body := data[1:]
	if len(body)%instrSize != 0 {
		return Genome{}, fmt.Errorf("%w: length %d is not a multiple of %d", ErrInvalidEncoding, len(body), instrSize)
	}
	g := Genome{Code: make([]vm.Instr, len(body)/instrSize)}
	for i := range g.Code {
		b := body[i*instrSize:]
		g.Code[i] = vm.Instr{Op: vm.Op(b[0]), A: b[1], B: b[2], C: b[3], Imm: int64(binary.LittleEndian.Uint64(b[4:12]))}
	}
	return g, nil
}

// Hash returns the hex SHA-256 of the encoded genome; for format 2 the
// hash of dsl, which leaves out module versions and provenance.
func (g Genome) Hash() string {
	if g.V2 != nil {
		return g.V2.Hash()
	}
	sum := sha256.Sum256(g.Encode())
	return hex.EncodeToString(sum[:])
}

// String returns a one-instruction-per-line disassembly for logs and the
// UI; for format 2 the S-form.
func (g Genome) String() string {
	if g.V2 != nil {
		return g.V2.String()
	}
	var sb strings.Builder
	for i, in := range g.Code {
		fmt.Fprintf(&sb, "%3d  %-6s r%d, r%d, r%d, %d\n", i, in.Op, in.A, in.B, in.C, in.Imm)
	}
	return sb.String()
}
