package ledger

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ErrWriterFailed is returned by Append after an earlier write error: a
// partially written line may already be in the stream, so the Writer refuses
// to append after it. Recover by reading the ledger back and resuming.
var ErrWriterFailed = errors.New("ledger: writer failed after a write error")

// Writer appends records to a ledger stream. It is not safe for concurrent use.
type Writer struct {
	w        io.Writer
	nextSeq  uint64
	prevHash string
	err      error
}

// NewWriter returns a Writer that continues after last, the final record
// already present in the stream, or starts a new ledger when last is nil.
func NewWriter(w io.Writer, last *Record) *Writer {
	lw := &Writer{w: w}
	if last != nil {
		lw.nextSeq = last.Seq + 1
		lw.prevHash = last.Hash
	}
	return lw
}

// Append validates r, fills Schema, Seq, PrevHash and Hash, normalizes
// RecordedAt to UTC and writes it as one line. It returns the stored record.
// A validation error leaves the Writer usable; a write error makes every
// later Append fail with ErrWriterFailed.
func (lw *Writer) Append(r Record) (Record, error) {
	if lw.err != nil {
		return Record{}, fmt.Errorf("%w: %v", ErrWriterFailed, lw.err)
	}
	r.Schema = SchemaVersion
	r.Seq = lw.nextSeq
	r.PrevHash = lw.prevHash
	r.RecordedAt = r.RecordedAt.UTC()
	if err := r.validate(); err != nil {
		return Record{}, err
	}
	line, h, err := encodeLine(r)
	if err != nil {
		return Record{}, err
	}
	if _, err := lw.w.Write(line); err != nil {
		lw.err = err
		return Record{}, err
	}
	r.Hash = h
	lw.nextSeq++
	lw.prevHash = h
	return r, nil
}

// ReadAll reads and verifies a whole ledger stream: strict JSON with no
// unknown fields, record validity, seq continuity, the prev_hash chain and
// the hash of every line's bytes. It returns the records read before the
// first error. Errors name the 1-based line number.
func ReadAll(r io.Reader) ([]Record, error) {
	br := bufio.NewReader(r)
	var out []Record
	prevHash := ""
	for lineNo := 1; ; lineNo++ {
		line, err := br.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			if len(line) != 0 {
				return out, fmt.Errorf("line %d: %w", lineNo, ErrTruncated)
			}
			return out, nil
		}
		if err != nil {
			return out, err
		}
		body := line[:len(line)-1]
		rec, err := decodeLine(body)
		if err != nil {
			return out, fmt.Errorf("line %d: %w", lineNo, err)
		}
		if rec.Seq != uint64(len(out)) || rec.PrevHash != prevHash {
			return out, fmt.Errorf("line %d: %w: seq %d prev_hash %q", lineNo, ErrBrokenChain, rec.Seq, rec.PrevHash)
		}
		stored, computed, err := lineHash(body)
		if err != nil {
			return out, fmt.Errorf("line %d: %w", lineNo, err)
		}
		if stored != computed || rec.Hash != stored {
			return out, fmt.Errorf("line %d: %w", lineNo, ErrHashMismatch)
		}
		out = append(out, rec)
		prevHash = rec.Hash
	}
}

func decodeLine(body []byte) (Record, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var rec Record
	if err := dec.Decode(&rec); err != nil {
		return Record{}, fmt.Errorf("%w: %v", ErrInvalidRecord, err)
	}
	if dec.InputOffset() != int64(len(body)) {
		return Record{}, fmt.Errorf("%w: trailing data after record", ErrInvalidRecord)
	}
	if rec.Schema != SchemaVersion {
		return Record{}, invalid("schema %d, want %d", rec.Schema, SchemaVersion)
	}
	if err := rec.validate(); err != nil {
		return Record{}, err
	}
	return rec, nil
}
