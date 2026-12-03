// Package ledger defines the append-only discovery ledger of CAL
// (HANDOFF.md sections 9, 10): one JSON object per line (JSON Lines).
//
// Every record carries its position (seq), the hash of the previous record
// and the SHA-256 hash of its own line bytes, so ReadAll detects any byte
// change in a line, removed or reordered lines inside the ledger and a cut-off
// last line. Records outlive the organisms that found them.
//
// Limitation: the chain only links backwards. Removing whole lines from the
// end, or rewriting a line together with every line after it, leaves a valid
// shorter or different chain. Detecting that needs an external anchor: the
// last seq and hash stored or published outside the ledger file.
//
// The ledger stores claims; Reproduce recomputes a claim with the collatz
// core and is the check a trusted evaluator runs before or after recording.
package ledger

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"
	"unicode/utf8"

	"github.com/andysu/collatz-game/collatz"
)

// SchemaVersion is the record format version written by this package.
const SchemaVersion = 1

var (
	// ErrInvalidRecord is returned when a record violates the format.
	ErrInvalidRecord = errors.New("ledger: invalid record")
	// ErrBrokenChain is returned when seq or prev_hash do not follow the previous record.
	ErrBrokenChain = errors.New("ledger: broken chain")
	// ErrHashMismatch is returned when a stored hash does not match the record content.
	ErrHashMismatch = errors.New("ledger: hash mismatch")
	// ErrTruncated is returned when the last line has no terminating newline.
	ErrTruncated = errors.New("ledger: truncated last line")
	// ErrNotReproduced is returned when recomputation does not confirm a record.
	ErrNotReproduced = errors.New("ledger: record not reproduced")
)

// Status is the epistemic status of a record (HANDOFF.md section 9).
type Status string

const (
	Empirical      Status = "empirical"
	Candidate      Status = "candidate"
	Counterexample Status = "counterexample"
	FormallyProven Status = "formally_proven"
)

// Metric names a reproducible quantity from HANDOFF.md section 10.
type Metric string

const (
	TotalStoppingTime   Metric = "total_stopping_time"
	OddStoppingTime     Metric = "odd_stopping_time"
	FirstDescentTime    Metric = "first_descent_time"
	OddFirstDescentTime Metric = "odd_first_descent_time"
	PeakValue           Metric = "peak_value"
	PeakRatio           Metric = "peak_ratio"
	PeakTime            Metric = "peak_time"
	TrajectoryLength    Metric = "trajectory_length"
	MacrocycleLength    Metric = "macrocycle_length"
	CycleCandidate      Metric = "cycle_candidate"
)

// requiredMap returns the map a metric must be recorded with; 0 means either.
func (m Metric) requiredMap() (collatz.Map, bool) {
	switch m {
	case TotalStoppingTime, FirstDescentTime:
		return collatz.Standard, true
	case OddStoppingTime, OddFirstDescentTime, MacrocycleLength:
		return collatz.Accelerated, true
	case PeakValue, PeakRatio, PeakTime, TrajectoryLength, CycleCandidate:
		return 0, true
	default:
		return 0, false
	}
}

// Provenance identifies who produced a record and from which genome.
type Provenance struct {
	OrganismID    string   `json:"organism_id"`
	GenomeHash    string   `json:"genome_hash"`
	GenomeVersion uint64   `json:"genome_version"`
	Generation    uint64   `json:"generation"`
	Parents       []string `json:"parents"`
	Seed          uint64   `json:"seed"`
}

// Verification is one independent reproduction of the record before it was appended.
type Verification struct {
	By string `json:"by"`
	OK bool   `json:"ok"`
}

// Record is one ledger line. Start and Value are decimal strings so numbers of
// any size survive JSON exactly; a peak_ratio Value is a reduced fraction "p/q".
// For cycle_candidate, Value is the cycle length.
type Record struct {
	Schema        int            `json:"schema"`
	Seq           uint64         `json:"seq"`
	PrevHash      string         `json:"prev_hash"`
	RecordedAt    time.Time      `json:"recorded_at"`
	Start         string         `json:"start"`
	Map           string         `json:"map"`
	Metric        Metric         `json:"metric"`
	Value         string         `json:"value"`
	Budget        uint64         `json:"budget"`
	Status        Status         `json:"status"`
	ComputeCost   uint64         `json:"compute_cost"`
	Organism      Provenance     `json:"organism"`
	Verifications []Verification `json:"verifications"`
	Hash          string         `json:"hash"`
}

// Line layout: the JSON object always ends with the hash field. The hash is
// the hex SHA-256 of the exact line bytes with that field set to "" (the
// "pre-image"), so verification depends only on the stored bytes, not on how a
// future encoding/json would re-encode the record.
var (
	emptyHashTail = []byte(`,"hash":""}`)
	hashKey       = []byte(`,"hash":"`)
)

const hashHexLen = 2 * sha256.Size

// encodeLine returns the full ledger line (with trailing newline) and its hash.
func encodeLine(r Record) ([]byte, string, error) {
	r.Hash = ""
	pre, err := json.Marshal(r)
	if err != nil {
		return nil, "", err
	}
	if !bytes.HasSuffix(pre, emptyHashTail) {
		return nil, "", errors.New("ledger: hash must be the last encoded field")
	}
	sum := sha256.Sum256(pre)
	h := hex.EncodeToString(sum[:])
	line := make([]byte, 0, len(pre)+hashHexLen+1)
	line = append(line, pre[:len(pre)-2]...) // drop the closing `"}`
	line = append(line, h...)
	line = append(line, '"', '}', '\n')
	return line, h, nil
}

// lineHash checks that body (a line without its newline) ends with the hash
// field and returns the stored hash and the hash recomputed from the pre-image.
func lineHash(body []byte) (stored, computed string, err error) {
	tail := len(hashKey) + hashHexLen + 2
	if len(body) < tail || !bytes.Equal(body[len(body)-tail:len(body)-hashHexLen-2], hashKey) ||
		!bytes.HasSuffix(body, []byte(`"}`)) {
		return "", "", invalid("line must end with the hash field")
	}
	stored = string(body[len(body)-hashHexLen-2 : len(body)-2])
	pre := make([]byte, 0, len(body)-hashHexLen)
	pre = append(pre, body[:len(body)-hashHexLen-2]...)
	pre = append(pre, '"', '}')
	sum := sha256.Sum256(pre)
	return stored, hex.EncodeToString(sum[:]), nil
}

func parseMap(s string) (collatz.Map, bool) {
	switch s {
	case collatz.Standard.String():
		return collatz.Standard, true
	case collatz.Accelerated.String():
		return collatz.Accelerated, true
	default:
		return 0, false
	}
}

// parseCanonicalInt parses a canonical decimal integer: no sign, no leading zeros.
func parseCanonicalInt(s string) (*big.Int, bool) {
	v, ok := new(big.Int).SetString(s, 10)
	if !ok || v.String() != s {
		return nil, false
	}
	return v, true
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidRecord, fmt.Sprintf(format, args...))
}

// validate checks the claim content. It does not check schema, seq, prev_hash
// or hash: Append sets those itself, and ReadAll checks them separately.
func (r Record) validate() error {
	if r.RecordedAt.IsZero() {
		return invalid("recorded_at is empty")
	}
	start, ok := parseCanonicalInt(r.Start)
	if !ok || start.Sign() <= 0 {
		return invalid("start %q is not a canonical positive integer", r.Start)
	}
	mp, ok := parseMap(r.Map)
	if !ok {
		return invalid("unknown map %q", r.Map)
	}
	need, ok := r.Metric.requiredMap()
	if !ok {
		return invalid("unknown metric %q", r.Metric)
	}
	if need != 0 && need != mp {
		return invalid("metric %s requires map %s", r.Metric, need)
	}
	if mp == collatz.Accelerated && start.Bit(0) == 0 {
		return invalid("accelerated map requires an odd start")
	}
	if r.Metric == MacrocycleLength && start.Bit(1) != 0 {
		return invalid("macrocycle_length requires start = 1 mod 4")
	}
	if r.Metric == PeakRatio {
		q, ok := new(big.Rat).SetString(r.Value)
		if !ok || q.String() != r.Value || q.Sign() <= 0 {
			return invalid("value %q is not a reduced positive fraction p/q", r.Value)
		}
	} else if v, ok := parseCanonicalInt(r.Value); !ok || v.Sign() < 0 {
		return invalid("value %q is not a canonical non-negative integer", r.Value)
	}
	switch r.Status {
	case Empirical, Candidate, Counterexample, FormallyProven:
	default:
		return invalid("unknown status %q", r.Status)
	}
	if r.Status == Counterexample && r.Metric != CycleCandidate {
		return invalid("status counterexample requires metric cycle_candidate")
	}
	if r.Organism.OrganismID == "" {
		return invalid("organism.organism_id is empty")
	}
	// encoding/json silently replaces invalid UTF-8, which would make the
	// stored record differ from the one passed to Append.
	texts := []string{r.Organism.OrganismID, r.Organism.GenomeHash}
	texts = append(texts, r.Organism.Parents...)
	for _, v := range r.Verifications {
		texts = append(texts, v.By)
	}
	for _, s := range texts {
		if !utf8.ValidString(s) {
			return invalid("text field is not valid UTF-8")
		}
	}
	return nil
}
