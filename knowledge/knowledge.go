// Package knowledge is the archive of the results of a run (docs/ARCH.md 30,
// 31): niche records, P1 descent certificates and candidates, each with its
// provenance and an epistemic status.
//
// The archive is one JSON object per line and is only appended to. Every
// entry carries its position (seq), the hash of the previous entry and the
// SHA-256 hash of its own line bytes, as in the discovery ledger. An entry is
// never rewritten: a change of status is a new version of the result, a new
// entry with the same id, the next version number and the seq of the version
// it replaces.
package knowledge

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

// SchemaVersion is the entry format version written by this package.
const SchemaVersion = 1

var (
	// ErrInvalid is returned for an entry that violates the format.
	ErrInvalid = errors.New("knowledge: invalid entry")
	// ErrBrokenChain is returned when seq, prev_hash or the version links do not follow.
	ErrBrokenChain = errors.New("knowledge: broken chain")
	// ErrHashMismatch is returned when a stored hash does not match the line.
	ErrHashMismatch = errors.New("knowledge: hash mismatch")
	// ErrTruncated is returned when the last line has no terminating newline.
	ErrTruncated = errors.New("knowledge: truncated last line")
)

// Status is the epistemic status of a result (docs/ARCH.md 31, version 1).
type Status string

const (
	// Observation: seen, not established; a candidate that did not descend
	// within the evaluator budget.
	Observation Status = "observation"
	// Tested: checked by the trusted evaluator or task checker when found.
	Tested Status = "computationally_tested"
	// Reproduced: checked again by an independent pass (cal -verify).
	Reproduced Status = "independently_reproduced"
	// Rejected: the independent pass did not confirm it.
	Rejected Status = "rejected"
)

// Kinds of results.
const (
	KindRecord      = "record"      // niche record, also in the discovery ledger
	KindCertificate = "certificate" // P1 certificate of first descent of a class
	KindCandidate   = "candidate"   // new odd number without a descent within the evaluator budget
)

// Claim is what a result states. Numbers are decimal strings.
type Claim struct {
	LedgerSeq *uint64 `json:"ledger_seq,omitempty"` // record: its line in ledger.jsonl
	Metric    string  `json:"metric,omitempty"`     // record
	Number    string  `json:"number,omitempty"`     // record: start; candidate: the number
	Value     string  `json:"value,omitempty"`      // record
	Budget    uint64  `json:"budget,omitempty"`     // candidate: steps without descent
	Class     string  `json:"class,omitempty"`      // certificate: c of the class c mod 2^depth
	Depth     int     `json:"depth,omitempty"`      // certificate: j = m
	Vector    string  `json:"vector,omitempty"`     // certificate: parity vector of c, bit i = step i
	Threshold string  `json:"threshold,omitempty"`  // certificate: N, numbers below it checked directly
}

// Source is who found a result and when.
type Source struct {
	Tick       uint64 `json:"tick"`
	Organism   uint64 `json:"organism"`
	GenomeHash string `json:"genome_hash"`
	Generation uint64 `json:"generation"`
}

// Entry is one line of the archive.
type Entry struct {
	Schema     int       `json:"schema"`
	Seq        uint64    `json:"seq"`
	PrevHash   string    `json:"prev_hash"`
	ID         uint64    `json:"id"`                   // seq of the first version of the result
	Version    int       `json:"version"`              // 1 for the first version
	Supersedes *uint64   `json:"supersedes,omitempty"` // seq of the version this one replaces
	Kind       string    `json:"kind"`
	Claim      Claim     `json:"claim"`
	Source     Source    `json:"source"`
	Status     Status    `json:"status"`
	Verifier   string    `json:"verifier"`             // what set the status, with its version
	Note       string    `json:"note,omitempty"`       // e.g. why a result was rejected
	VerifiedAt time.Time `json:"verified_at,omitzero"` // wall time of a later version; first versions are deterministic
	Hash       string    `json:"hash"`
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func (e Entry) validate() error {
	switch e.Kind {
	case KindRecord, KindCertificate, KindCandidate:
	default:
		return invalid("unknown kind %q", e.Kind)
	}
	switch e.Status {
	case Observation, Tested, Reproduced, Rejected:
	default:
		return invalid("unknown status %q", e.Status)
	}
	if e.Verifier == "" {
		return invalid("verifier is empty")
	}
	if (e.Version == 1) != (e.Supersedes == nil) || e.Version < 1 {
		return invalid("version %d with supersedes %v", e.Version, e.Supersedes)
	}
	return nil
}

var (
	emptyHashTail = []byte(`,"hash":""}`)
	hashKey       = []byte(`,"hash":"`)
)

const hashHexLen = 2 * sha256.Size

// encodeLine returns the line (with its newline) and its hash: the SHA-256
// of the line bytes with the hash field empty.
func encodeLine(e Entry) ([]byte, string, error) {
	e.Hash = ""
	pre, err := json.Marshal(e)
	if err != nil {
		return nil, "", err
	}
	if !bytes.HasSuffix(pre, emptyHashTail) {
		return nil, "", errors.New("knowledge: hash must be the last encoded field")
	}
	sum := sha256.Sum256(pre)
	h := hex.EncodeToString(sum[:])
	line := make([]byte, 0, len(pre)+hashHexLen+1)
	line = append(line, pre[:len(pre)-2]...)
	line = append(line, h...)
	line = append(line, '"', '}', '\n')
	return line, h, nil
}

// Writer appends entries to an archive stream. It is not safe for concurrent use.
type Writer struct {
	w        io.Writer
	next     uint64
	prevHash string
	err      error
}

// NewWriter returns a Writer that continues after the entries already in the
// stream (as read by ReadAll), or starts a new archive when prior is empty.
func NewWriter(w io.Writer, prior []Entry) *Writer {
	kw := &Writer{w: w}
	if n := len(prior); n > 0 {
		kw.next, kw.prevHash = prior[n-1].Seq+1, prior[n-1].Hash
	}
	return kw
}

// Append fills Schema, Seq, PrevHash, Hash and, for a first version (Version
// 0 or 1), ID and Version, and writes e. A write error makes every later
// Append fail.
func (kw *Writer) Append(e Entry) (Entry, error) {
	if kw.err != nil {
		return Entry{}, fmt.Errorf("knowledge: writer failed: %w", kw.err)
	}
	e.Schema, e.Seq, e.PrevHash = SchemaVersion, kw.next, kw.prevHash
	if e.Version <= 1 {
		e.ID, e.Version, e.Supersedes = e.Seq, 1, nil
	}
	if !e.VerifiedAt.IsZero() {
		e.VerifiedAt = e.VerifiedAt.UTC()
	}
	if err := e.validate(); err != nil {
		return Entry{}, err
	}
	line, h, err := encodeLine(e)
	if err != nil {
		return Entry{}, err
	}
	if _, err := kw.w.Write(line); err != nil {
		kw.err = err
		return Entry{}, err
	}
	e.Hash = h
	kw.next++
	kw.prevHash = h
	return e, nil
}

// Next returns a new version of the result whose latest version is prev:
// the same id, kind, claim and source; the caller sets the status, verifier,
// note and time.
func Next(prev Entry) Entry {
	seq := prev.Seq
	return Entry{ID: prev.ID, Version: prev.Version + 1, Supersedes: &seq, Kind: prev.Kind, Claim: prev.Claim, Source: prev.Source}
}

// ReadAll reads and verifies a whole archive stream: strict JSON, entry
// validity, seq continuity, the prev_hash chain, the hash of every line and
// the version links (a later version names the latest version of an earlier
// result, with the same kind, claim and source). It also returns the byte
// offset after each entry. On error it returns the entries read before.
func ReadAll(r io.Reader) ([]Entry, []int64, error) {
	br := bufio.NewReader(r)
	var out []Entry
	var ends []int64
	latest := map[uint64]int{} // id → index of its latest version
	prevHash, off := "", int64(0)
	for lineNo := 1; ; lineNo++ {
		line, err := br.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			if len(line) != 0 {
				return out, ends, fmt.Errorf("line %d: %w", lineNo, ErrTruncated)
			}
			return out, ends, nil
		}
		if err != nil {
			return out, ends, err
		}
		fail := func(err error) ([]Entry, []int64, error) { return out, ends, fmt.Errorf("line %d: %w", lineNo, err) }
		body := line[:len(line)-1]
		dec := json.NewDecoder(bytes.NewReader(body))
		dec.DisallowUnknownFields()
		var e Entry
		if err := dec.Decode(&e); err != nil {
			return fail(fmt.Errorf("%w: %v", ErrInvalid, err))
		}
		if err := e.validate(); err != nil {
			return fail(err)
		}
		if e.Schema != SchemaVersion {
			return fail(invalid("schema %d", e.Schema))
		}
		if e.Seq != uint64(len(out)) || e.PrevHash != prevHash {
			return fail(fmt.Errorf("%w: seq %d prev_hash %q", ErrBrokenChain, e.Seq, e.PrevHash))
		}
		if e.Version == 1 {
			if e.ID != e.Seq {
				return fail(fmt.Errorf("%w: a first version has id %d", ErrBrokenChain, e.ID))
			}
		} else {
			i, ok := latest[e.ID]
			if !ok || *e.Supersedes != out[i].Seq || e.Version != out[i].Version+1 || e.Kind != out[i].Kind ||
				!sameClaim(e.Claim, out[i].Claim) || e.Source != out[i].Source {
				return fail(fmt.Errorf("%w: version %d of %d does not follow its latest version", ErrBrokenChain, e.Version, e.ID))
			}
		}
		tail := len(hashKey) + hashHexLen + 2
		if len(body) < tail || !bytes.Equal(body[len(body)-tail:len(body)-hashHexLen-2], hashKey) || !bytes.HasSuffix(body, []byte(`"}`)) {
			return fail(invalid("line must end with the hash field"))
		}
		pre := append(append([]byte{}, body[:len(body)-hashHexLen-2]...), '"', '}')
		sum := sha256.Sum256(pre)
		if stored := string(body[len(body)-hashHexLen-2 : len(body)-2]); stored != hex.EncodeToString(sum[:]) || e.Hash != stored {
			return fail(ErrHashMismatch)
		}
		latest[e.ID] = len(out)
		off += int64(len(line))
		out = append(out, e)
		ends = append(ends, off)
		prevHash = e.Hash
	}
}

func sameClaim(a, b Claim) bool {
	if (a.LedgerSeq == nil) != (b.LedgerSeq == nil) || a.LedgerSeq != nil && *a.LedgerSeq != *b.LedgerSeq {
		return false
	}
	a.LedgerSeq, b.LedgerSeq = nil, nil
	return a == b
}

// ReadFile reads the archive at path; a missing file is an empty archive.
func ReadFile(path string) ([]Entry, []int64, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	return ReadAll(f)
}

// Latest returns the latest version of every result, in the order of their ids.
func Latest(entries []Entry) []Entry {
	idx := map[uint64]int{}
	var ids []uint64
	for i, e := range entries {
		if _, ok := idx[e.ID]; !ok {
			ids = append(ids, e.ID)
		}
		idx[e.ID] = i
	}
	out := make([]Entry, len(ids))
	for i, id := range ids {
		out[i] = entries[idx[id]]
	}
	return out
}
