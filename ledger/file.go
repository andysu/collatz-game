package ledger

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// ErrAnchorMismatch is returned by OpenFile when the ledger file does not end
// at the record named by its head file: lines were removed from the end, the
// tail was rewritten, or the head file is missing or damaged.
//
// The head lives next to the ledger and is not signed: it detects accidental
// damage and truncation, not a deliberate rewrite of both files. A line cut
// off by a crash makes OpenFile fail with ErrTruncated; it is not repaired
// automatically.
var ErrAnchorMismatch = errors.New("ledger: ledger does not match its head anchor")

// ErrNotDurable is returned by File.Append when the record line was written
// but flushing it or updating the head failed. The returned record is valid
// and is in the ledger; the File refuses further appends.
var ErrNotDurable = errors.New("ledger: record written but not made durable")

// Head is the external anchor of a ledger file, stored next to it as
// "<ledger>.head": the number of records and the hash of the last one.
type Head struct {
	Count    uint64 `json:"count"`
	LastHash string `json:"last_hash"`
}

// File is a ledger on disk together with its head anchor.
// It is not safe for concurrent use.
type File struct {
	f        *os.File
	w        *Writer
	headPath string
	count    uint64
	lastHash string // hash of the last record, "" for an empty ledger
	err      error  // set after a failure following a written line
}

// HeadPath returns the head file path for a ledger path.
func HeadPath(path string) string { return path + ".head" }

// OpenFile opens or creates the ledger at path, verifies every record and
// checks it against the head anchor. It returns the existing records.
//
// The ledger must end exactly at the anchored record, with one exception: a
// single record after the anchor is accepted and the head is advanced, which
// covers a crash between appending a line and updating the head. A missing
// head is accepted only for an empty or missing ledger.
func OpenFile(path string) (*File, []Record, error) {
	recs, err := readFileRecords(path)
	if err != nil {
		return nil, nil, err
	}
	headPath := HeadPath(path)
	head, err := readHead(headPath)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if len(recs) != 0 {
			return nil, nil, fmt.Errorf("%w: head file missing for %d records", ErrAnchorMismatch, len(recs))
		}
		head = Head{}
	case err != nil:
		return nil, nil, fmt.Errorf("%w: %v", ErrAnchorMismatch, err)
	}
	if err := checkAnchor(recs, head); err != nil {
		return nil, nil, err
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, nil, err
	}
	lf := &File{f: f, headPath: headPath, count: uint64(len(recs))}
	var last *Record
	if len(recs) > 0 {
		last = &recs[len(recs)-1]
		lf.lastHash = last.Hash
	}
	lf.w = NewWriter(f, last)
	if err := lf.writeHead(last); err != nil {
		f.Close()
		return nil, nil, err
	}
	return lf, recs, nil
}

func readFileRecords(path string) ([]Record, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ReadAll(f)
}

func readHead(path string) (Head, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Head{}, err
	}
	var h Head
	if err := json.Unmarshal(data, &h); err != nil {
		return Head{}, fmt.Errorf("head file: %v", err)
	}
	return h, nil
}

func checkAnchor(recs []Record, h Head) error {
	n := uint64(len(recs))
	anchoredHash := func(count uint64) string {
		if count == 0 {
			return ""
		}
		return recs[count-1].Hash
	}
	switch {
	case n < h.Count:
		return fmt.Errorf("%w: head names %d records, ledger has %d", ErrAnchorMismatch, h.Count, n)
	case n > h.Count+1:
		return fmt.Errorf("%w: %d records after the anchored record %d", ErrAnchorMismatch, n-h.Count, h.Count)
	case anchoredHash(h.Count) != h.LastHash:
		return fmt.Errorf("%w: record %d hash differs from the head", ErrAnchorMismatch, h.Count)
	}
	return nil
}

// Append writes r, flushes the ledger to disk and then atomically replaces
// the head file. It returns the stored record.
//
// Errors: a validation error leaves the File usable and nothing written. A
// write error makes the Writer and the File fail. If the line was written but
// the flush or the head update failed, Append returns the stored record
// together with ErrNotDurable: the record is in the ledger (OpenFile accepts
// it as the one unanchored record) and the File refuses further appends.
func (lf *File) Append(r Record) (Record, error) {
	if lf.err != nil {
		return Record{}, fmt.Errorf("%w: %v", ErrWriterFailed, lf.err)
	}
	stored, err := lf.w.Append(r)
	if err != nil {
		return Record{}, err
	}
	lf.count++
	lf.lastHash = stored.Hash
	if err := lf.f.Sync(); err != nil {
		lf.err = err
		return stored, fmt.Errorf("%w: %v", ErrNotDurable, err)
	}
	if err := lf.writeHead(&stored); err != nil {
		lf.err = err
		return stored, fmt.Errorf("%w: %v", ErrNotDurable, err)
	}
	return stored, nil
}

// Count returns the number of records in the ledger.
func (lf *File) Count() uint64 { return lf.count }

// LastHash returns the hash of the last record, "" for an empty ledger.
func (lf *File) LastHash() string { return lf.lastHash }

// Close closes the ledger file.
func (lf *File) Close() error { return lf.f.Close() }

func (lf *File) writeHead(last *Record) error {
	h := Head{Count: lf.count}
	if last != nil {
		h.LastHash = last.Hash
	}
	data, err := json.Marshal(h)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(lf.headPath), filepath.Base(lf.headPath)+".tmp*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), lf.headPath); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	// Make the rename itself durable.
	dir, err := os.Open(filepath.Dir(lf.headPath))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

// CopyPrefix copies the first n records of the ledger at src to a new ledger
// at dst with its head anchor. lastHash must be the hash of record n ("" for
// n = 0). src is only read; dst must not exist.
func CopyPrefix(src, dst string, n uint64, lastHash string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	var prefix []byte
	r := bufio.NewReader(in)
	for i := uint64(0); i < n; i++ {
		line, err := r.ReadBytes('\n')
		if err != nil {
			return fmt.Errorf("%w: %s has fewer than %d records", ErrAnchorMismatch, src, n)
		}
		prefix = append(prefix, line...)
	}
	recs, err := ReadAll(bytes.NewReader(prefix))
	if err != nil {
		return err
	}
	h := Head{Count: n}
	if n > 0 {
		h.LastHash = recs[n-1].Hash
	}
	if uint64(len(recs)) != n || h.LastHash != lastHash {
		return fmt.Errorf("%w: record %d of %s is not the expected one", ErrAnchorMismatch, n, src)
	}
	head, err := json.Marshal(h)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = out.Write(prefix)
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.WriteFile(HeadPath(dst), append(head, '\n'), 0o644)
	}
	return err
}
