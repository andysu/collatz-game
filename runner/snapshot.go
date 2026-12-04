package runner

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"

	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/evaluator"
)

// ErrSnapshot is returned by Resume when the run cannot be continued from its
// last snapshot.
var ErrSnapshot = errors.New("runner: cannot continue from the snapshot")

// Snapshot reasons.
const (
	ReasonSchedule = "schedule" // every snapshot_every ticks
	ReasonStop     = "stop"     // the run stopped
	ReasonFreeze   = "freeze"   // the run froze
	ReasonBranch   = "branch"   // the snapshot a branch starts from, copied from its parent
)

// SnapshotDir is the directory of snapshots inside a run directory; its
// manifest.jsonl lists them in order.
const SnapshotDir = "snapshots"

// SnapshotEntry is one line of snapshots/manifest.jsonl: a snapshot of the
// world and the state of the run files at that moment, so that the run can be
// continued (Resume) or branched from it.
type SnapshotEntry struct {
	Tick           uint64           `json:"tick"`
	Reason         string           `json:"reason"`
	File           string           `json:"file"`   // relative to the snapshot directory
	SHA256         string           `json:"sha256"` // of the file
	StateHash      string           `json:"state_hash"`
	ConfigHash     string           `json:"config_hash"`  // of the run configuration without ticks
	MetricsTick    uint64           `json:"metrics_tick"` // tick of the last metrics.jsonl line
	LedgerRecords  uint64           `json:"ledger_records"`
	LedgerLastHash string           `json:"ledger_last_hash"`
	Files          map[string]int64 `json:"files"`  // sizes of the run files in bytes
	Freeze         FreezeState      `json:"freeze"` // state of the freeze triggers
}

// runConfigHash returns the hex SHA-256 of the JSON encoding of c without its
// number of ticks and its freeze triggers, which a resumed run may change.
func runConfigHash(c Config) string {
	// The fields of Config except ticks and freeze, in their order: the hash
	// of a run made before the freeze section existed stays the same. The
	// archive section changes what archive.jsonl holds, so a resume with
	// another one is refused; it is hashed only when it differs from the
	// default, so the runs made before it existed keep their hash.
	h := struct {
		Ticks         uint64           `json:"ticks"`
		MetricsEvery  uint64           `json:"metrics_every"`
		SnapshotEvery uint64           `json:"snapshot_every"`
		World         ecosystem.Config `json:"world"`
		Evaluator     evaluator.Config `json:"evaluator"`
		Archive       *ArchiveConfig   `json:"archive,omitempty"`
	}{0, c.MetricsEvery, c.SnapshotEvery, c.World, c.Evaluator, nil}
	if c.Archive != DefaultArchive {
		h.Archive = &c.Archive
	}
	b, _ := json.Marshal(h) // a Config always encodes
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// snapshot writes the world state atomically (a temporary file, then a
// rename) and appends its manifest line. It flushes the run files first so
// that their sizes describe the state. A second snapshot of the same tick is
// skipped when nothing was written since (the stop of a run at a scheduled
// snapshot); it is taken when a metrics line was added after it.
func (r *runFiles) snapshot(w *ecosystem.World, reason string) error {
	tick := w.Stats().Tick
	sizes, err := r.outs.sizes()
	if err != nil {
		return err
	}
	if l := r.last; l != nil && l.Tick == tick && maps.Equal(l.Files, sizes) && l.LedgerRecords == r.lf.Count() {
		return nil
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf) // no name or time in the header: equal states give equal files
	if err := w.WriteSnapshot(zw); err != nil {
		return fmt.Errorf("runner: snapshot: %w", err)
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("runner: snapshot: %w", err)
	}
	sdir := filepath.Join(r.dir, SnapshotDir)
	if err := os.MkdirAll(sdir, 0o755); err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	name := SnapshotFile(tick)
	if err := writeAtomic(filepath.Join(sdir, name), buf.Bytes()); err != nil {
		return err
	}
	sum := sha256.Sum256(buf.Bytes())
	e := SnapshotEntry{Tick: tick, Reason: reason, File: name, SHA256: hex.EncodeToString(sum[:]), StateHash: w.StateHash(),
		ConfigHash: runConfigHash(r.cfg), MetricsTick: r.metrics.prev.Tick,
		LedgerRecords: r.lf.Count(), LedgerLastHash: r.lf.LastHash(), Files: sizes, Freeze: r.freeze}
	line, _ := json.Marshal(e)
	mf, err := os.OpenFile(filepath.Join(sdir, "manifest.jsonl"), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	_, err = mf.Write(append(line, '\n'))
	if err == nil {
		err = mf.Sync()
	}
	if cerr := mf.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("runner: snapshot manifest: %w", err)
	}
	r.last = &e
	return nil
}

// SnapshotFile is the name of the snapshot of a tick in the snapshot directory.
func SnapshotFile(tick uint64) string { return fmt.Sprintf("tick-%012d.json.gz", tick) }

// writeAtomic writes data to path through a synced temporary file.
func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	err = tmp.Chmod(0o644) // CreateTemp makes files readable only by the owner
	if err == nil {
		_, err = tmp.Write(data)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return fmt.Errorf("runner: %w", err)
	}
	return nil
}

// ReadManifest returns the snapshot entries of the run in dir, oldest first.
func ReadManifest(dir string) ([]SnapshotEntry, error) {
	f, err := os.Open(filepath.Join(dir, SnapshotDir, "manifest.jsonl"))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSnapshot, err)
	}
	defer f.Close()
	var out []SnapshotEntry
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var e SnapshotEntry
		if err := json.Unmarshal(sc.Bytes(), &e); err != nil {
			return nil, fmt.Errorf("%w: manifest line %d: %w", ErrSnapshot, len(out)+1, err)
		}
		out = append(out, e)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%w: manifest: %w", ErrSnapshot, err)
	}
	return out, nil
}

func lastSnapshot(dir string) (SnapshotEntry, error) {
	m, err := ReadManifest(dir)
	if err != nil {
		return SnapshotEntry{}, err
	}
	if len(m) == 0 {
		return SnapshotEntry{}, fmt.Errorf("%w: no snapshots", ErrSnapshot)
	}
	return m[len(m)-1], nil
}

// matches checks that the ledger and the run files are exactly as at the
// snapshot: nothing was written after it.
func (r *runFiles) matches(e SnapshotEntry) error {
	if r.lf.Count() != e.LedgerRecords || r.lf.LastHash() != e.LedgerLastHash {
		return fmt.Errorf("%w: the ledger has %d records, the snapshot of tick %d expects %d", ErrSnapshot, r.lf.Count(), e.Tick, e.LedgerRecords)
	}
	sizes, err := r.outs.sizes()
	if err != nil {
		return err
	}
	for _, name := range runFileNames {
		if name == KnowledgeFile {
			if err := checkKnowledgeTail(r.knowledge, r.knowledgeEnds, sizes[name], e.Files[name]); err != nil {
				return err
			}
			continue
		}
		if sizes[name] != e.Files[name] {
			return fmt.Errorf("%w: %s has %d bytes, the snapshot of tick %d expects %d; continue from a snapshot in a new branch",
				ErrSnapshot, name, sizes[name], e.Tick, e.Files[name])
		}
	}
	return nil
}

// readSnapshot verifies the checksum of the snapshot file and restores the
// world.
func readSnapshot(dir string, e SnapshotEntry, ev *evaluator.Evaluator, sink ecosystem.EventSink) (*ecosystem.World, error) {
	if filepath.Base(e.File) != e.File {
		return nil, fmt.Errorf("%w: bad file name %q", ErrSnapshot, e.File)
	}
	data, err := os.ReadFile(filepath.Join(dir, SnapshotDir, e.File))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSnapshot, err)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != e.SHA256 {
		return nil, fmt.Errorf("%w: %s does not match its checksum", ErrSnapshot, e.File)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSnapshot, err)
	}
	w, err := ecosystem.Restore(zr, ev, sink)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrSnapshot, err)
	}
	if w.StateHash() != e.StateHash {
		return nil, fmt.Errorf("%w: state hash differs from the manifest", ErrSnapshot)
	}
	return w, nil
}

// sizes flushes the run files and returns their sizes.
func (o *outputs) sizes() (map[string]int64, error) {
	out := map[string]int64{}
	for i, f := range o.files {
		if err := o.bufs[i].Flush(); err != nil {
			return nil, fmt.Errorf("runner: %s: %w", filepath.Base(f.Name()), err)
		}
		st, err := f.Stat()
		if err != nil {
			return nil, fmt.Errorf("runner: %w", err)
		}
		out[filepath.Base(f.Name())] = st.Size()
	}
	return out, nil
}

// load marks the genomes already in genomes.jsonl as written.
func (g *genomeLog) load(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	defer f.Close()
	dec := json.NewDecoder(f)
	for {
		var e GenomeEntry
		if err := dec.Decode(&e); err == io.EOF {
			return nil
		} else if err != nil {
			return fmt.Errorf("runner: genomes.jsonl: %w", err)
		}
		g.seen[e.Hash] = true
	}
}
