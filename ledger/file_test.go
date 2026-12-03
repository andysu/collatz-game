package ledger

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func openAppend(t *testing.T, path string, recs []Record) *File {
	t.Helper()
	lf, _, err := OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range recs {
		if _, err := lf.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	return lf
}

func TestFileAppendAndReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	recs := knownRecords()
	lf := openAppend(t, path, recs[:3])
	if lf.Count() != 3 {
		t.Fatalf("count %d", lf.Count())
	}
	lf.Close()

	lf, got, err := OpenFile(path)
	if err != nil || len(got) != 3 || lf.LastHash() != got[2].Hash {
		t.Fatalf("reopen: %d records, %v", len(got), err)
	}
	s, err := lf.Append(recs[3])
	if err != nil || s.Seq != 3 || s.PrevHash != got[2].Hash || lf.LastHash() != s.Hash {
		t.Fatalf("continued append: seq %d, %v", s.Seq, err)
	}
	lf.Close()
	h, err := readHead(HeadPath(path))
	if err != nil || h.Count != 4 || h.LastHash != s.Hash {
		t.Fatalf("head %+v, %v", h, err)
	}
}

func TestFileNewLedgerGetsHead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	lf, recs, err := OpenFile(path)
	if err != nil || len(recs) != 0 {
		t.Fatal(err)
	}
	lf.Close()
	if h, err := readHead(HeadPath(path)); err != nil || h.Count != 0 || h.LastHash != "" {
		t.Fatalf("head %+v, %v", h, err)
	}
	// Reopening the empty ledger with its head works.
	lf, _, err = OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lf.Close()
}

func TestFileAnchorDetectsTampering(t *testing.T) {
	setup := func(t *testing.T) (string, []byte) {
		path := filepath.Join(t.TempDir(), "ledger.jsonl")
		openAppend(t, path, knownRecords()[:4]).Close()
		data, _ := os.ReadFile(path)
		return path, data
	}
	t.Run("last line removed", func(t *testing.T) {
		path, data := setup(t)
		ls := bytes.SplitAfter(data, []byte("\n"))
		os.WriteFile(path, bytes.Join(ls[:3], nil), 0o644)
		if _, _, err := OpenFile(path); !errors.Is(err, ErrAnchorMismatch) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("all lines removed", func(t *testing.T) {
		path, _ := setup(t)
		os.WriteFile(path, nil, 0o644)
		if _, _, err := OpenFile(path); !errors.Is(err, ErrAnchorMismatch) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("tail rewritten", func(t *testing.T) {
		path, data := setup(t)
		ls := bytes.SplitAfter(data, []byte("\n"))
		recs, _ := ReadAll(bytes.NewReader(bytes.Join(ls[:3], nil)))
		forged := knownRecords()[5]
		var buf bytes.Buffer
		buf.Write(bytes.Join(ls[:3], nil))
		NewWriter(&buf, &recs[2]).Append(forged) // valid chain, different 4th record
		os.WriteFile(path, buf.Bytes(), 0o644)
		if _, _, err := OpenFile(path); !errors.Is(err, ErrAnchorMismatch) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("head missing", func(t *testing.T) {
		path, _ := setup(t)
		os.Remove(HeadPath(path))
		if _, _, err := OpenFile(path); !errors.Is(err, ErrAnchorMismatch) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("head damaged", func(t *testing.T) {
		path, _ := setup(t)
		os.WriteFile(HeadPath(path), []byte("{not json"), 0o644)
		if _, _, err := OpenFile(path); !errors.Is(err, ErrAnchorMismatch) {
			t.Fatalf("error = %v", err)
		}
	})
	t.Run("corrupted line", func(t *testing.T) {
		path, data := setup(t)
		data[len(data)/2] ^= 1
		os.WriteFile(path, data, 0o644)
		if _, _, err := OpenFile(path); err == nil {
			t.Fatal("corrupted ledger opened")
		}
	})
}

// A failed head update after a written line returns the stored record with
// ErrNotDurable, stops the File, and the ledger reopens with that record.
func TestFileNotDurableStopsAppends(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "ledger.jsonl")
	lf := openAppend(t, path, knownRecords()[:1])
	if err := os.Chmod(dir, 0o500); err != nil { // head temp file cannot be created
		t.Fatal(err)
	}
	stored, err := lf.Append(knownRecords()[1])
	os.Chmod(dir, 0o700)
	if !errors.Is(err, ErrNotDurable) || stored.Hash == "" || stored.Seq != 1 {
		t.Fatalf("append: %+v, %v", stored, err)
	}
	if _, err := lf.Append(knownRecords()[2]); !errors.Is(err, ErrWriterFailed) {
		t.Fatalf("append after not-durable: %v", err)
	}
	lf.Close()
	lf, recs, err := OpenFile(path)
	if err != nil || len(recs) != 2 || recs[1].Hash != stored.Hash {
		t.Fatalf("reopen: %d records, %v", len(recs), err)
	}
	lf.Close()
}

// A crash after writing a line but before updating the head leaves one
// unanchored record; OpenFile accepts exactly one and advances the head.
func TestFileCrashRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	openAppend(t, path, knownRecords()[:2]).Close()

	appendWithoutHead := func(r Record) {
		recs, err := readFileRecords(path)
		if err != nil {
			t.Fatal(err)
		}
		f, _ := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
		defer f.Close()
		if _, err := NewWriter(f, &recs[len(recs)-1]).Append(r); err != nil {
			t.Fatal(err)
		}
	}
	appendWithoutHead(knownRecords()[2])
	lf, recs, err := OpenFile(path)
	if err != nil || len(recs) != 3 {
		t.Fatalf("one unanchored record: %d, %v", len(recs), err)
	}
	lf.Close()
	if h, _ := readHead(HeadPath(path)); h.Count != 3 || h.LastHash != recs[2].Hash {
		t.Fatalf("head not advanced: %+v", h)
	}

	appendWithoutHead(knownRecords()[3])
	appendWithoutHead(knownRecords()[4])
	if _, _, err := OpenFile(path); !errors.Is(err, ErrAnchorMismatch) {
		t.Fatalf("two unanchored records: error = %v", err)
	}
}

func TestCopyPrefix(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "ledger.jsonl")
	recs := knownRecords()
	lf := openAppend(t, src, recs[:4])
	lf.Close()
	_, stored, err := OpenFile(src)
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(dir, "copy.jsonl")
	if err := CopyPrefix(src, dst, 2, stored[1].Hash); err != nil {
		t.Fatal(err)
	}
	lf, got, err := OpenFile(dst)
	if err != nil || len(got) != 2 || lf.LastHash() != stored[1].Hash {
		t.Fatalf("copy: %d records, %v", len(got), err)
	}
	lf.Close()
	if err := CopyPrefix(src, filepath.Join(dir, "empty.jsonl"), 0, ""); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		n    uint64
		hash string
	}{"wrong hash": {2, stored[2].Hash}, "too many": {5, ""}} {
		if err := CopyPrefix(src, filepath.Join(dir, name), c.n, c.hash); !errors.Is(err, ErrAnchorMismatch) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := CopyPrefix(src, dst, 1, stored[0].Hash); err == nil {
		t.Error("overwrote an existing ledger")
	}
}
