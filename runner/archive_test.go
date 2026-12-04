package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/andysu/collatz-game/archive"
	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/vm"
)

func readEntries(t *testing.T, b []byte) []archive.Entry {
	t.Helper()
	es, err := archive.ReadAll(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	return es
}

// Every reason of an entry, and no genome twice.
func TestArchiver(t *testing.T) {
	var buf bytes.Buffer
	a := newArchiver(&buf, ecosystem.DefaultConfig, ArchiveConfig{FamilySize: 3})
	gen := func(code ...vm.Instr) genome.Genome { return genome.Genome{Code: code} }
	A, A2, A3, D := gen(vm.Instr{Op: vm.HALT}), gen(vm.Instr{Op: vm.NOP}), gen(vm.Instr{Op: vm.SET, A: 1}), gen(vm.Instr{Op: vm.MOV, A: 1})
	B, B2, B3 := gen(vm.Instr{Op: vm.NOP}, vm.Instr{Op: vm.HALT}), gen(vm.Instr{Op: vm.NOP}, vm.Instr{Op: vm.NOP}, vm.Instr{Op: vm.HALT}),
		gen(vm.Instr{Op: vm.NOP}, vm.Instr{Op: vm.NOP}, vm.Instr{Op: vm.NOP}, vm.Instr{Op: vm.HALT})
	found := func(tick, id uint64, g genome.Genome) ecosystem.Event {
		return ecosystem.Event{Tick: tick, Kind: ecosystem.EventFound, Organism: id, Founder: id, GenomeHash: g.Hash(), Genome: g}
	}
	birth := func(tick, id, parent, founder uint64, g genome.Genome) ecosystem.Event {
		return ecosystem.Event{Tick: tick, Kind: ecosystem.EventBirth, Organism: id, Parent: parent, Founder: founder, Generation: 1,
			GenomeHash: g.Hash(), Genome: g}
	}
	ev := func(tick uint64, kind string, id uint64, g genome.Genome, reward int64) ecosystem.Event {
		return ecosystem.Event{Tick: tick, Kind: kind, Organism: id, GenomeHash: g.Hash(), Reward: reward}
	}
	for _, e := range []ecosystem.Event{
		found(0, 1, A),                              // new cell
		found(0, 2, A2),                             // the same cell, no better
		ev(1, ecosystem.EventReward, 2, A2, 5),      // better than A: quality
		ev(1, ecosystem.EventReward, 2, A2, 5),      // archived already
		found(1, 3, B),                              // new cell
		birth(2, 4, 3, 3, B2),                       // the cell of B, no better
		birth(2, 5, 4, 3, B3),                       // new cell; family of 3 reaches 3, but B is archived
		found(2, 6, A3),                             // the cell of A
		birth(3, 7, 6, 6, A3),                       //
		birth(3, 8, 6, 6, A3),                       // family of 6 reaches 3: founder 6
		ev(4, ecosystem.EventCertificate, 4, B2, 0), // certificate
		found(4, 9, D),                              // the cell of A
		ev(5, ecosystem.EventRecord, 9, D, 0),       // record
		ev(5, ecosystem.EventRecord, 9, D, 0),       // archived already
		{Tick: 6, Kind: ecosystem.EventDeath, Organism: 6},
		birth(6, 10, 7, 6, A3), // archived already
	} {
		if err := a.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	es := readEntries(t, buf.Bytes())
	want := []struct {
		reason, hash string
		organism     uint64
	}{
		{archive.ReasonNewCell, A.Hash(), 1}, {archive.ReasonQuality, A2.Hash(), 2}, {archive.ReasonNewCell, B.Hash(), 3},
		{archive.ReasonNewCell, B3.Hash(), 5}, {archive.ReasonFamily, A3.Hash(), 6}, {archive.ReasonCertificate, B2.Hash(), 4},
		{archive.ReasonRecord, D.Hash(), 9},
	}
	if len(es) != len(want) {
		t.Fatalf("%d entries: %+v", len(es), es)
	}
	for i, w := range want {
		if e := es[i]; e.Seq != uint64(i) || e.Reason != w.reason || e.Hash != w.hash || e.Organism != w.organism {
			t.Errorf("entry %d: %s %s %d, want %s %s %d", i, e.Reason, e.Hash[:8], e.Organism, w.reason, w.hash[:8], w.organism)
		}
	}
	if e := es[1]; e.Quality != (archive.Quality{Correct: 1, Income: 5}) || e.Cell != es[0].Cell {
		t.Errorf("quality entry %+v", e)
	}
	if e := es[3]; e.Parent != 4 || e.ParentHash != B2.Hash() || e.Founder != 3 || e.Generation != 1 || e.Born != 2 || e.Tick != 2 {
		t.Errorf("birth entry %+v", e)
	}
	if e := es[4]; e.Founder != 6 || e.Parent != 0 || e.Tick != 3 || e.Born != 2 {
		t.Errorf("family entry %+v", e)
	}
	if e := es[6]; e.Quality.Records != 1 || e.Descriptor.Length != 1 {
		t.Errorf("record entry %+v", e)
	}
	raw, _ := json.Marshal(es[0])
	var back archive.Entry
	if json.Unmarshal(raw, &back); back.Code == "" || back != es[0] {
		t.Errorf("entry round trip %+v", back)
	}
}

// A resumed run continues the archive as one that did not stop, also with
// the family trigger and entries after the snapshot.
func TestArchiveResume(t *testing.T) {
	cfg := shortConfig()
	cfg.Archive.FamilySize = 2
	cfg.World.ReproduceThreshold = 20_000 // founders give birth at once: families, new genomes
	cfg.Ticks, cfg.SnapshotEvery = 80, 40
	base := t.TempDir()
	whole, part := filepath.Join(base, "whole"), filepath.Join(base, "part")
	if _, err := Run(context.Background(), cfg, whole, Options{Now: fixed}); err != nil {
		t.Fatal(err)
	}
	cfg.Ticks = 40
	if _, err := Run(context.Background(), cfg, part, Options{Now: fixed}); err != nil {
		t.Fatal(err)
	}
	if _, err := Resume(context.Background(), part, 40, Options{Now: fixed}); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(filepath.Join(whole, ArchiveFile))
	b, _ := os.ReadFile(filepath.Join(part, ArchiveFile))
	if !bytes.Equal(a, b) {
		t.Fatalf("archives differ (%d and %d bytes)", len(a), len(b))
	}
	es := readEntries(t, a)
	after, reasons, hashes := 0, map[string]int{}, map[string]bool{}
	for _, e := range es {
		if e.Tick > 40 {
			after++
		}
		reasons[e.Reason]++
		if hashes[e.Hash] {
			t.Errorf("genome %s archived twice", e.Hash)
		}
		hashes[e.Hash] = true
	}
	if after == 0 || reasons[archive.ReasonFamily] == 0 || reasons[archive.ReasonNewCell] == 0 {
		t.Fatalf("entries after tick 40: %d, reasons %v", after, reasons)
	}
	t.Logf("%d entries, %d after the snapshot, reasons %v", len(es), after, reasons)
}

// Income counts the task pool only; a family of size 1 archives its founder
// when it is founded.
func TestArchiverPoolIncomeAndFamilyOfOne(t *testing.T) {
	var buf bytes.Buffer
	a := newArchiver(&buf, ecosystem.DefaultConfig, ArchiveConfig{FamilySize: 1})
	A, A2 := genome.Genome{Code: []vm.Instr{{Op: vm.HALT}}}, genome.Genome{Code: []vm.Instr{{Op: vm.NOP}}}
	A3 := genome.Genome{Code: []vm.Instr{{Op: vm.SET, A: 1}}}
	found := func(id uint64, g genome.Genome) ecosystem.Event {
		return ecosystem.Event{Kind: ecosystem.EventFound, Organism: id, Founder: id, GenomeHash: g.Hash(), Genome: g}
	}
	reward := func(id uint64, g genome.Genome, family string, r int64) ecosystem.Event {
		return ecosystem.Event{Tick: 1, Kind: ecosystem.EventReward, Organism: id, GenomeHash: g.Hash(), Reward: r,
			Task: &ecosystem.TaskRef{Family: family, Level: 1}}
	}
	for _, e := range []ecosystem.Event{
		found(1, A),             // new cell
		found(2, A2),            // the cell of A, no better, but its family has 1 organism
		found(3, A3),            // the same
		reward(1, A, "P1", 100), // A is archived
		reward(3, A3, "C1", 7),  // A3 is archived
		reward(1, A, "C1", 3),   //
	} {
		if err := a.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	es := readEntries(t, buf.Bytes())
	if len(es) != 3 || es[0].Reason != archive.ReasonNewCell || es[1].Reason != archive.ReasonFamily || es[2].Reason != archive.ReasonFamily {
		t.Fatalf("entries %+v", es)
	}
	if q := a.quality[A.Hash()]; q != (archive.Quality{Correct: 2, Income: 3}) {
		t.Errorf("quality of A %+v: the P1 payment is not pool income", q)
	}
	if top := a.top[es[0].Cell]; top != A.Hash() {
		t.Errorf("top of the cell %s, want A (2 correct answers against 1)", top[:8])
	}
}

// An unfinished last line is left out; a broken line before it is an error.
func TestReadArchiveFile(t *testing.T) {
	dir := t.TempDir()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for i := range 2 {
		enc.Encode(archive.Entry{Seq: uint64(i), Hash: "h"})
	}
	good := buf.Bytes()
	path := filepath.Join(dir, ArchiveFile)
	os.WriteFile(path, append(append([]byte{}, good...), `{"seq":2`...), 0o644)
	if es, err := ReadArchiveFile(dir); err != nil || len(es) != 2 {
		t.Errorf("unfinished last line: %d entries, %v", len(es), err)
	}
	os.WriteFile(path, append([]byte("{}\n"), good...), 0o644)
	if _, err := ReadArchiveFile(dir); !errors.Is(err, archive.ErrInvalid) {
		t.Errorf("broken first line: %v", err)
	}
}

// The archive section is hashed only when it is not the default one.
func TestConfigHashArchive(t *testing.T) {
	c := DefaultConfig
	legacy := struct {
		Ticks         uint64           `json:"ticks"`
		MetricsEvery  uint64           `json:"metrics_every"`
		SnapshotEvery uint64           `json:"snapshot_every"`
		World         ecosystem.Config `json:"world"`
		Evaluator     evaluator.Config `json:"evaluator"`
	}{0, c.MetricsEvery, c.SnapshotEvery, c.World, c.Evaluator}
	b, _ := json.Marshal(legacy)
	sum := sha256.Sum256(b)
	if runConfigHash(c) != hex.EncodeToString(sum[:]) {
		t.Error("the default archive changes the hash of the runs made before it")
	}
	c.Archive.FamilySize = 5
	if runConfigHash(c) == runConfigHash(DefaultConfig) {
		t.Error("another family size keeps the hash")
	}
}
