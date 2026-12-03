package ledger

import (
	"bytes"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

var testTime = time.Date(2026, 12, 3, 10, 0, 0, 123456789, time.UTC)

func rec(start, mp string, metric Metric, value string, budget uint64) Record {
	return Record{
		RecordedAt:  testTime,
		Start:       start,
		Map:         mp,
		Metric:      metric,
		Value:       value,
		Budget:      budget,
		Status:      Empirical,
		ComputeCost: 42,
		Organism: Provenance{
			OrganismID:    "org-1",
			GenomeHash:    "abc",
			GenomeVersion: 1,
			Generation:    7,
			Parents:       []string{"org-0"},
			Seed:          20261203,
		},
		Verifications: []Verification{{By: "org-2", OK: true}},
	}
}

// knownRecords are correct claims about n = 27 and n = 41.
func knownRecords() []Record {
	return []Record{
		rec("27", "standard", TotalStoppingTime, "111", 1000),
		rec("27", "accelerated", OddStoppingTime, "41", 1000),
		rec("27", "standard", FirstDescentTime, "96", 1000),
		rec("27", "accelerated", OddFirstDescentTime, "37", 1000),
		rec("27", "standard", TotalStoppingTime, "111", 111), // budget exactly the stopping time
		rec("27", "standard", PeakValue, "9232", 1000),
		rec("27", "standard", PeakRatio, "9232/27", 1000),
		rec("27", "standard", PeakTime, "77", 1000),
		rec("27", "standard", TrajectoryLength, "111", 1000),
		rec("27", "standard", TrajectoryLength, "50", 50),
		rec("41", "accelerated", MacrocycleLength, "5", 0),
	}
}

func writeAll(t *testing.T, recs []Record) (*bytes.Buffer, []Record) {
	t.Helper()
	var buf bytes.Buffer
	w := NewWriter(&buf, nil)
	var stored []Record
	for _, r := range recs {
		s, err := w.Append(r)
		if err != nil {
			t.Fatalf("Append(%s %s): %v", r.Metric, r.Start, err)
		}
		stored = append(stored, s)
	}
	return &buf, stored
}

func TestRoundTrip(t *testing.T) {
	buf, stored := writeAll(t, knownRecords())
	if n := strings.Count(buf.String(), "\n"); n != len(stored) {
		t.Fatalf("%d lines for %d records", n, len(stored))
	}
	got, err := ReadAll(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, stored) {
		t.Fatalf("round trip mismatch:\n got %+v\nwant %+v", got, stored)
	}
	for i, r := range got {
		if r.Seq != uint64(i) || r.Schema != SchemaVersion || len(r.Hash) != 64 {
			t.Errorf("record %d: seq %d schema %d hash %q", i, r.Seq, r.Schema, r.Hash)
		}
		if i > 0 && r.PrevHash != got[i-1].Hash {
			t.Errorf("record %d: prev_hash does not link to record %d", i, i-1)
		}
	}
	if got[0].PrevHash != "" {
		t.Errorf("first record prev_hash = %q", got[0].PrevHash)
	}
}

func TestResumeAfterRead(t *testing.T) {
	recs := knownRecords()
	buf, _ := writeAll(t, recs[:3])
	got, err := ReadAll(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	w := NewWriter(buf, &got[len(got)-1])
	if _, err := w.Append(recs[3]); err != nil {
		t.Fatal(err)
	}
	all, err := ReadAll(bytes.NewReader(buf.Bytes()))
	if err != nil || len(all) != 4 {
		t.Fatalf("after resume: %d records, %v", len(all), err)
	}
}

func TestLocalTimeNormalizedToUTC(t *testing.T) {
	r := knownRecords()[0]
	r.RecordedAt = testTime.In(time.FixedZone("EET", 2*3600))
	buf, stored := writeAll(t, []Record{r})
	if stored[0].RecordedAt.Location() != time.UTC || !stored[0].RecordedAt.Equal(testTime) {
		t.Fatalf("recorded_at = %v", stored[0].RecordedAt)
	}
	if _, err := ReadAll(buf); err != nil {
		t.Fatal(err)
	}
}

func lines(buf *bytes.Buffer) []string {
	return strings.SplitAfter(strings.TrimSuffix(buf.String(), "\n"), "\n")
}

// hashFirst moves the trailing hash field of a line to the front of the object,
// keeping the JSON equivalent but breaking the required byte layout.
func hashFirst(line string) string {
	body := strings.TrimSuffix(line, "\n")
	i := strings.LastIndex(body, `,"hash":"`)
	field := body[i+1 : len(body)-1] // "hash":"<hex>"
	return "{" + field + "," + body[1:i] + "}\n"
}

func TestCorruptionDetected(t *testing.T) {
	buf, stored := writeAll(t, knownRecords()[:4])
	ls := lines(buf)
	if len(ls) != 4 {
		t.Fatalf("got %d lines", len(ls))
	}
	join := func(parts ...string) string {
		s := strings.Join(parts, "")
		if !strings.HasSuffix(s, "\n") {
			s += "\n"
		}
		return s
	}

	// Rewrite line 2 with another value and its own recomputed hash: line 2
	// then passes, but line 3 no longer links to it.
	forged := stored[1]
	forged.Value = "40"
	var fb bytes.Buffer
	if _, err := NewWriter(&fb, &stored[0]).Append(forged); err != nil { // valid seq, prev_hash and hash
		t.Fatal(err)
	}
	forgedLine := fb.String()

	// intact is the number of leading records ReadAll must return unchanged
	// before reporting the error.
	cases := []struct {
		name   string
		data   string
		want   error
		line   string
		intact int
	}{
		{"edited value, stale hash", join(ls[0], strings.Replace(ls[1], `"value":"41"`, `"value":"40"`, 1), ls[2], ls[3]), ErrHashMismatch, "line 2", 1},
		{"edited and rehashed", join(ls[0], forgedLine, ls[2], ls[3]), ErrBrokenChain, "line 3", 1},
		{"deleted line", join(ls[0], ls[2], ls[3]), ErrBrokenChain, "line 2", 1},
		{"swapped lines", join(ls[0], ls[2], ls[1], ls[3]), ErrBrokenChain, "line 2", 1},
		{"deleted first line", join(ls[1], ls[2], ls[3]), ErrBrokenChain, "line 1", 0},
		{"truncated last line", ls[0] + ls[1] + strings.TrimSuffix(ls[2], "\n")[:40], ErrTruncated, "line 3", 2},
		{"missing final newline", ls[0] + strings.TrimSuffix(ls[1], "\n"), ErrTruncated, "line 2", 1},
		{"unknown field", join(ls[0], strings.Replace(ls[1], `{"schema"`, `{"extra":1,"schema"`, 1)), ErrInvalidRecord, "line 2", 1},
		{"wrong schema", join(ls[0], strings.Replace(ls[1], `{"schema":1`, `{"schema":2`, 1)), ErrInvalidRecord, "line 2", 1},
		{"garbage line", join(ls[0], "not json\n"), ErrInvalidRecord, "line 2", 1},
		{"empty line", join(ls[0], "\n"), ErrInvalidRecord, "line 2", 1},
		{"two objects on one line", join(strings.TrimSuffix(ls[0], "\n") + ls[0]), ErrInvalidRecord, "line 1", 0},
		{"invalid content", join(strings.Replace(ls[0], `"map":"standard"`, `"map":"accelerated"`, 1)), ErrInvalidRecord, "line 1", 0},
		{"added whitespace", join(ls[0], strings.Replace(ls[1], `"seq":1,`, `"seq":1, `, 1)), ErrHashMismatch, "line 2", 1},
		{"key in other case", join(ls[0], strings.Replace(ls[1], `"value":`, `"Value":`, 1)), ErrHashMismatch, "line 2", 1},
		{"duplicate key", join(ls[0], strings.Replace(ls[1], `"value":"41"`, `"value":"40","value":"41"`, 1)), ErrHashMismatch, "line 2", 1},
		{"trailing junk", join(ls[0], strings.TrimSuffix(ls[1], "\n")+"]]}}\n"), ErrInvalidRecord, "line 2", 1},
		{"CRLF line ending", join(ls[0], strings.TrimSuffix(ls[1], "\n")+"\r\n"), ErrInvalidRecord, "line 2", 1},
		{"extra hash key", join(ls[0], strings.Replace(ls[1], `{"schema":1,`, `{"schema":1,"hash":"x",`, 1)), ErrHashMismatch, "line 2", 1},
		{"hash moved first", join(ls[0], hashFirst(ls[1])), ErrInvalidRecord, "line 2", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadAll(strings.NewReader(tc.data))
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v; want %v", err, tc.want)
			}
			if !strings.Contains(err.Error(), tc.line) {
				t.Errorf("error %q does not name %s", err, tc.line)
			}
			if len(got) < tc.intact {
				t.Fatalf("want the first %d stored records before the error, got %d records", tc.intact, len(got))
			}
			for i := 0; i < tc.intact; i++ {
				if !reflect.DeepEqual(got[i], stored[i]) {
					t.Errorf("record %d returned before the error differs from the stored one", i)
				}
			}
		})
	}
}

func TestAppendRejectsInvalid(t *testing.T) {
	good := knownRecords()[0]
	mod := func(f func(*Record)) Record { r := good; f(&r); return r }
	cases := map[string]Record{
		"leading zero start":     mod(func(r *Record) { r.Start = "027" }),
		"plus sign start":        mod(func(r *Record) { r.Start = "+27" }),
		"zero start":             mod(func(r *Record) { r.Start = "0" }),
		"negative start":         mod(func(r *Record) { r.Start = "-5" }),
		"non-numeric start":      mod(func(r *Record) { r.Start = "27a" }),
		"unknown map":            mod(func(r *Record) { r.Map = "syracuse" }),
		"metric needs standard":  mod(func(r *Record) { r.Map = "accelerated" }),
		"metric needs odd map":   mod(func(r *Record) { r.Metric = OddStoppingTime }),
		"accelerated even start": mod(func(r *Record) { r.Map = "accelerated"; r.Metric = PeakValue; r.Start = "28" }),
		"block start 3 mod 4":    mod(func(r *Record) { r.Map = "accelerated"; r.Metric = MacrocycleLength; r.Start = "27" }),
		"unknown metric":         mod(func(r *Record) { r.Metric = "speed" }),
		"non-integer value":      mod(func(r *Record) { r.Value = "1.5" }),
		"negative value":         mod(func(r *Record) { r.Value = "-1" }),
		"unreduced ratio":        mod(func(r *Record) { r.Metric = PeakRatio; r.Value = "18464/54" }),
		"ratio without slash":    mod(func(r *Record) { r.Metric = PeakRatio; r.Value = "4" }),
		"unknown status":         mod(func(r *Record) { r.Status = "proven" }),
		"counterexample status":  mod(func(r *Record) { r.Status = Counterexample }),
		"empty organism":         mod(func(r *Record) { r.Organism.OrganismID = "" }),
		"zero time":              mod(func(r *Record) { r.RecordedAt = time.Time{} }),
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			var buf bytes.Buffer
			w := NewWriter(&buf, nil)
			if _, err := w.Append(bad); !errors.Is(err, ErrInvalidRecord) {
				t.Fatalf("error = %v; want ErrInvalidRecord", err)
			}
			if buf.Len() != 0 {
				t.Fatalf("invalid record was written")
			}
			s, err := w.Append(good)
			if err != nil || s.Seq != 0 || s.PrevHash != "" {
				t.Fatalf("writer state advanced after rejection: seq %d prev %q err %v", s.Seq, s.PrevHash, err)
			}
		})
	}
}

// partialWriter accepts writes until it has stored limit bytes, then stores
// what fits and fails, like a disk filling up in the middle of a line.
type partialWriter struct {
	buf   bytes.Buffer
	limit int
}

func (p *partialWriter) Write(b []byte) (int, error) {
	room := p.limit - p.buf.Len()
	if len(b) <= room {
		return p.buf.Write(b)
	}
	p.buf.Write(b[:room])
	return room, errors.New("disk full")
}

func TestAppendAfterWriteErrorFails(t *testing.T) {
	recs := knownRecords()
	var probe bytes.Buffer
	if _, err := NewWriter(&probe, nil).Append(recs[0]); err != nil {
		t.Fatal(err)
	}
	pw := &partialWriter{limit: probe.Len() + 20} // first line fits, second is cut after 20 bytes
	w := NewWriter(pw, nil)
	if _, err := w.Append(recs[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Append(recs[1]); err == nil {
		t.Fatal("expected write error")
	}
	pw.limit = 1 << 20 // disk has room again
	if _, err := w.Append(recs[2]); !errors.Is(err, ErrWriterFailed) {
		t.Fatalf("append after write error: %v; want ErrWriterFailed", err)
	}
	// The stream holds one good line and a cut-off fragment: ReadAll returns
	// the good record and reports the truncation.
	got, err := ReadAll(bytes.NewReader(pw.buf.Bytes()))
	if !errors.Is(err, ErrTruncated) || len(got) != 1 {
		t.Fatalf("ReadAll: %d records, %v; want 1 and ErrTruncated", len(got), err)
	}
}

func TestAppendRejectsInvalidUTF8(t *testing.T) {
	fields := map[string]func(*Record){
		"organism_id": func(r *Record) { r.Organism.OrganismID = "o\xff" },
		"genome_hash": func(r *Record) { r.Organism.GenomeHash = "\xfe" },
		"parents":     func(r *Record) { r.Organism.Parents = []string{"p\xff"} },
		"verified_by": func(r *Record) { r.Verifications = []Verification{{By: "\xff", OK: true}} },
	}
	for name, f := range fields {
		r := knownRecords()[0]
		f(&r)
		var buf bytes.Buffer
		if _, err := NewWriter(&buf, nil).Append(r); !errors.Is(err, ErrInvalidRecord) {
			t.Errorf("%s: error = %v; want ErrInvalidRecord", name, err)
		}
	}
}

func TestReproduceKnownRecords(t *testing.T) {
	for _, r := range knownRecords() {
		if err := Reproduce(r); err != nil {
			t.Errorf("%s of %s: %v", r.Metric, r.Start, err)
		}
	}
}

func TestReproduceRejectsWrongClaims(t *testing.T) {
	cases := []Record{
		rec("27", "standard", TotalStoppingTime, "110", 1000),
		rec("27", "standard", TotalStoppingTime, "111", 110), // budget one step short
		rec("27", "accelerated", OddFirstDescentTime, "36", 1000),
		rec("27", "accelerated", CycleCandidate, "1", 1000), // trivial fixed point 1
		rec("27", "standard", FirstDescentTime, "96", 90),   // budget too small
		rec("27", "standard", PeakValue, "9233", 1000),
		rec("27", "standard", PeakRatio, "9232/29", 1000),
		rec("27", "standard", PeakTime, "78", 1000),
		rec("41", "accelerated", MacrocycleLength, "4", 0),
		rec("27", "standard", CycleCandidate, "3", 1000), // trivial cycle only
		rec("27", "standard", CycleCandidate, "3", 10),   // budget too small
	}
	for _, r := range cases {
		if err := Reproduce(r); !errors.Is(err, ErrNotReproduced) {
			t.Errorf("%s=%s of %s (budget %d): error = %v; want ErrNotReproduced", r.Metric, r.Value, r.Start, r.Budget, err)
		}
	}
	bad := rec("27", "accelerated", TotalStoppingTime, "111", 1000)
	if err := Reproduce(bad); !errors.Is(err, ErrInvalidRecord) {
		t.Errorf("invalid record: error = %v; want ErrInvalidRecord", err)
	}
}

func TestFileRoundTripAndReproduce(t *testing.T) {
	// A start far beyond 64 bits: 2^3000 + 1.
	big3000 := new(big.Int).Lsh(big.NewInt(1), 3000)
	big3000.Add(big3000, big.NewInt(1))
	recs := append(knownRecords(), rec(big3000.String(), "standard", FirstDescentTime, "3", 100))

	path := filepath.Join(t.TempDir(), "ledger.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	w := NewWriter(f, nil)
	for _, r := range recs {
		if _, err := w.Append(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	f, err = os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, err := ReadAll(f)
	if err != nil || len(got) != len(recs) {
		t.Fatalf("read %d records, %v", len(got), err)
	}
	for _, r := range got {
		if err := Reproduce(r); err != nil {
			t.Errorf("seq %d %s: %v", r.Seq, r.Metric, err)
		}
	}
}
