package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/knowledge"
	"github.com/andysu/collatz-game/ledger"
)

func readKnowledge(t *testing.T, dir string) []knowledge.Entry {
	t.Helper()
	e, _, err := knowledge.ReadFile(filepath.Join(dir, KnowledgeFile))
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// The world archives every record and candidate; cal -verify adds checked
// versions, after which the run still resumes; a first version after the
// snapshot (a crash) is refused.
func TestKnowledgeArchive(t *testing.T) {
	cfg := shortConfig()
	cfg.World.Seed = 4
	cfg.Evaluator.Budget = 3 // candidates: only n ≡ 1 (mod 4) descends within 3 steps
	dir := filepath.Join(t.TempDir(), "run")
	sum, err := Run(context.Background(), cfg, dir, Options{Now: fixed})
	if err != nil {
		t.Fatal(err)
	}
	entries := readKnowledge(t, dir)
	recs, cands := 0, 0
	f, _ := os.Open(filepath.Join(dir, "ledger.jsonl"))
	ledgerRecs, _ := ledger.ReadAll(f)
	f.Close()
	for _, e := range entries {
		switch e.Kind {
		case knowledge.KindRecord:
			r := ledgerRecs[*e.Claim.LedgerSeq]
			if e.Status != knowledge.Tested || e.Claim.Number != r.Start || e.Claim.Value != r.Value || int(*e.Claim.LedgerSeq) != recs {
				t.Fatalf("record %+v", e)
			}
			recs++
		case knowledge.KindCandidate:
			if e.Status != knowledge.Observation || e.Claim.Budget != 3 || e.Source.GenomeHash == "" {
				t.Fatalf("candidate %+v", e)
			}
			cands++
		}
	}
	if recs != len(ledgerRecs) || uint64(recs) != sum.Stats.Records || uint64(cands) != sum.Stats.Candidates || cands == 0 {
		t.Fatalf("%d records (%d in the ledger), %d candidates, stats %+v", recs, len(ledgerRecs), cands, sum.Stats)
	}

	vs, err := Verify(context.Background(), dir, VerifyOptions{Now: fixed})
	if err != nil || vs.Results != len(entries) || vs.Checked != len(entries) || vs.Reproduced < recs || vs.Rejected == 0 {
		t.Fatalf("verify %+v, %v", vs, err)
	}
	after := readKnowledge(t, dir)
	for _, e := range knowledge.Latest(after) {
		if e.Version != 2 || e.Verifier != knowledge.VerifierName || !e.VerifiedAt.Equal(fixed()) ||
			e.Kind == knowledge.KindRecord && e.Status != knowledge.Reproduced ||
			e.Kind == knowledge.KindCandidate && (e.Status == knowledge.Rejected) != strings.HasPrefix(e.Note, "descends at step") {
			t.Fatalf("checked version %+v", e)
		}
	}
	if again, err := Verify(context.Background(), dir, VerifyOptions{Now: fixed}); err != nil || again.Checked != 0 {
		t.Fatalf("second verify %+v, %v", again, err)
	}

	// The run resumes after the checked versions and appends first versions.
	if _, err := Resume(context.Background(), dir, 40, Options{Now: fixed}); err != nil {
		t.Fatalf("resume after verify: %v", err)
	}
	resumed := readKnowledge(t, dir)
	if len(resumed) < len(after) || !reflectPrefix(resumed, after) {
		t.Fatal("the resumed archive does not continue the verified one")
	}

	// A first version written after the last snapshot means a crash.
	kf, _ := os.OpenFile(filepath.Join(dir, KnowledgeFile), os.O_WRONLY|os.O_APPEND, 0)
	if _, err := knowledge.NewWriter(kf, resumed).Append(knowledge.Entry{Kind: knowledge.KindCandidate, Status: knowledge.Observation,
		Verifier: verifierBudget, Claim: knowledge.Claim{Number: "27", Budget: 3}}); err != nil {
		t.Fatal(err)
	}
	kf.Close()
	if _, err := Resume(context.Background(), dir, 1, Options{Now: fixed}); !errors.Is(err, ErrSnapshot) {
		t.Fatalf("resume after a world entry past the snapshot: %v", err)
	}
}

func reflectPrefix(long, short []knowledge.Entry) bool {
	for i := range short {
		if long[i].Hash != short[i].Hash {
			return false
		}
	}
	return true
}

// Certificates are archived from certificate events and checked again.
func TestVerifyCertificates(t *testing.T) {
	dir := t.TempDir()
	if err := writeStatus(dir, RunStatus{Status: StatusStopped}); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "ledger.jsonl"), nil, 0o644)
	var buf bytes.Buffer
	log := knowledgeLog{w: knowledge.NewWriter(&buf, nil)}
	for _, ans := range [][]string{{"1", "2", "2", "1", "2"}, {"3", "2", "2", "3", "2"}, {"1", "2", "2", "1", "3"}} {
		e := ecosystem.Event{Tick: 5, Kind: ecosystem.EventCertificate, Organism: 9, GenomeHash: "ab",
			Task: &ecosystem.TaskRef{Family: "P1", Level: 1, Params: []string{"8"}, Answer: ans}}
		if err := log.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	os.WriteFile(filepath.Join(dir, KnowledgeFile), buf.Bytes(), 0o644)
	vs, err := Verify(context.Background(), dir, VerifyOptions{Now: fixed})
	if err != nil || vs.Reproduced != 1 || vs.Rejected != 2 {
		t.Fatalf("%+v, %v", vs, err)
	}
	l := knowledge.Latest(readKnowledge(t, dir))
	if l[0].Kind != knowledge.KindCertificate || l[0].Claim.Class != "1" || l[0].Claim.Depth != 2 || l[0].Status != knowledge.Reproduced ||
		l[0].Source.Organism != 9 || l[1].Status != knowledge.Rejected || l[2].Status != knowledge.Rejected || !strings.Contains(l[2].Note, "threshold") {
		t.Fatalf("%+v", l)
	}

	// Beyond the limits: left unchecked. A candidate that descends within its
	// own budget: the observation was wrong.
	var more bytes.Buffer
	w := knowledge.NewWriter(&more, readKnowledge(t, dir))
	deep := new(big.Int).Lsh(big.NewInt(1), knowledge.MaxCandidateBits+1) // one bit too many
	for _, c := range []knowledge.Claim{
		{Class: "1", Depth: knowledge.MaxDepth + 1, Vector: "1", Threshold: "2"},
		{Number: deep.Sub(deep, big.NewInt(1)).String(), Budget: 10},
		{Number: "5", Budget: 10},
	} {
		kind := knowledge.KindCandidate
		if c.Depth > 0 {
			kind = knowledge.KindCertificate
		}
		if _, err := w.Append(knowledge.Entry{Kind: kind, Status: knowledge.Tested, Verifier: "test", Claim: c}); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := os.OpenFile(filepath.Join(dir, KnowledgeFile), os.O_WRONLY|os.O_APPEND, 0)
	f.Write(more.Bytes())
	f.Close()
	vs, err = Verify(context.Background(), dir, VerifyOptions{Now: fixed})
	if err != nil || vs.Checked != 1 || vs.Rejected != 1 || vs.Skipped != 2 {
		t.Fatalf("limits: %+v, %v", vs, err)
	}
	l = knowledge.Latest(readKnowledge(t, dir))
	if l[3].Version != 1 || l[4].Version != 1 || l[5].Status != knowledge.Rejected || !strings.Contains(l[5].Note, "within its budget 10") {
		t.Fatalf("%+v", l[3:])
	}

	// Another process holding the archive blocks a check.
	lock, _ := os.Open(filepath.Join(dir, KnowledgeFile))
	if err := lockFile(lock); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(context.Background(), dir, VerifyOptions{}); !errors.Is(err, ErrBusy) {
		t.Fatalf("locked: %v", err)
	}
	lock.Close()

	writeStatus(dir, RunStatus{Status: StatusRunning})
	if _, err := Verify(context.Background(), dir, VerifyOptions{}); !errors.Is(err, ErrRunning) {
		t.Fatalf("running: %v", err)
	}
	os.Remove(filepath.Join(dir, KnowledgeFile))
	writeStatus(dir, RunStatus{Status: StatusStopped})
	if _, err := Verify(context.Background(), dir, VerifyOptions{}); !errors.Is(err, ErrKnowledge) {
		t.Fatalf("no archive: %v", err)
	}
}

// A run holds the lock on its archive: a resume of the same directory while
// it is held fails instead of writing a second chain.
func TestKnowledgeLockedResume(t *testing.T) {
	_, parent := branchParent(t)
	lock, _ := os.Open(filepath.Join(parent, KnowledgeFile))
	defer lock.Close()
	if err := lockFile(lock); err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(context.Background(), parent, 1, Options{Now: fixed}); !errors.Is(err, ErrBusy) {
		t.Fatalf("resume of a locked run: %v", err)
	}
}

// A run of 8.10 (no knowledge.jsonl and archive.jsonl, no sizes in the
// manifest) resumes and branches with archives that start empty.
func TestKnowledgeOldRun(t *testing.T) {
	cfg, parent := branchParent(t)
	os.Remove(filepath.Join(parent, KnowledgeFile))
	os.Remove(filepath.Join(parent, ArchiveFile))
	path := filepath.Join(parent, SnapshotDir, "manifest.jsonl")
	data, _ := os.ReadFile(path)
	var out []byte
	for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
		dec := json.NewDecoder(bytes.NewReader(line))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		delete(m["files"].(map[string]any), KnowledgeFile)
		delete(m["files"].(map[string]any), ArchiveFile)
		b, _ := json.Marshal(m)
		out = append(append(out, b...), '\n')
	}
	os.WriteFile(path, out, 0o644)
	cfg.Ticks = 5
	if _, err := Branch(context.Background(), filepath.Join(parent, SnapshotDir, "tick-000000000040.json.gz"), cfg,
		filepath.Join(t.TempDir(), "b"), "", Options{Now: fixed}); err != nil {
		t.Fatalf("branch of an old run: %v", err)
	}
	if _, err := Resume(context.Background(), parent, 5, Options{Now: fixed}); err != nil {
		t.Fatalf("resume of an old run: %v", err)
	}
	for _, name := range []string{KnowledgeFile, ArchiveFile} {
		if _, err := os.Stat(filepath.Join(parent, name)); err != nil {
			t.Fatal(err)
		}
	}
}
