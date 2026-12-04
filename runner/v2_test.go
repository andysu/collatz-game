package runner

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/andysu/collatz-game/archive"
	"github.com/andysu/collatz-game/dsl"
	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/genome"
)

// v2RunConfig is a short format 2 run whose founders give birth at once.
func v2RunConfig() Config {
	cfg := shortConfig()
	cfg.World.Genome.Format = 2
	cfg.World.Seed = 4
	cfg.World.ReproduceThreshold = 20_000
	cfg.Archive.FamilySize = 2
	cfg.Ticks, cfg.MetricsEvery, cfg.SnapshotEvery = 60, 10, 20
	return cfg
}

// A format 2 run writes decodable genomes of format 2, mutation metrics and
// an archive; its resumption equals the run without a stop, and a control
// branch repeats the rest of its parent.
func TestFormat2Run(t *testing.T) {
	cfg := v2RunConfig()
	base := t.TempDir()
	whole, part := filepath.Join(base, "whole"), filepath.Join(base, "part")
	full := cfg
	full.Ticks = 120
	sa, err := Run(context.Background(), full, whole, Options{Now: fixed})
	if err != nil || sa.Stopped != StopTicks {
		t.Fatalf("%v, %s", err, sa.Stopped)
	}
	if sa.Stats.Births < 20 || sa.Stats.Mutations == nil || sa.Stats.Mutations.Attempts < sa.Stats.Births {
		t.Fatalf("too quiet: %+v", sa.Stats)
	}

	// genomes.jsonl: format 2, length in nodes.
	entries := readLines[GenomeEntry](t, filepath.Join(whole, "genomes.jsonl"))
	if len(entries) <= cfg.World.InitialPopulation {
		t.Fatalf("%d genomes", len(entries))
	}
	for _, g := range entries {
		raw, err := hex.DecodeString(g.Code)
		if err != nil {
			t.Fatal(err)
		}
		dec, err := genome.Decode(raw)
		if err != nil || dec.Format() != 2 || dec.Hash() != g.Hash || dec.Len() != g.Length || dec.Len() != dec.V2.Size() {
			t.Fatalf("genome entry %+v: %v", g, err)
		}
	}

	// metrics.jsonl: cumulative counters and their windows add up.
	lines := readLines[Metrics](t, filepath.Join(whole, "metrics.jsonl"))
	var births, attempts uint64
	for _, m := range lines {
		if m.Mutations == nil || m.Window.Mutations == nil {
			t.Fatalf("tick %d: no mutation metrics", m.Tick)
		}
		births += m.Window.Births
		attempts += m.Window.Mutations.Attempts
		if attempts != m.Mutations.Attempts {
			t.Fatalf("tick %d: windows add up to %d attempts, the total is %d", m.Tick, attempts, m.Mutations.Attempts)
		}
	}
	if last := lines[len(lines)-1]; births != sa.Stats.Births || !reflect.DeepEqual(last.Mutations, sa.Stats.Mutations) {
		t.Fatalf("last line %+v, stats %+v", last.Mutations, sa.Stats.Mutations)
	}

	// The archive holds format 2 genomes.
	arch, err := ReadArchiveFile(whole)
	if err != nil || len(arch) == 0 {
		t.Fatalf("%d archived, %v", len(arch), err)
	}
	for _, e := range arch {
		raw, _ := hex.DecodeString(e.Code)
		g, err := genome.Decode(raw)
		if err != nil || g.Format() != 2 || g.Hash() != e.Hash || e.Descriptor.Length != g.Len() {
			t.Fatalf("archive entry %d: %v", e.Seq, err)
		}
	}

	// Resumption.
	if _, err := Run(context.Background(), cfg, part, Options{Now: fixed}); err != nil {
		t.Fatal(err)
	}
	sb, err := Resume(context.Background(), part, 60, Options{Now: fixed})
	if err != nil || !statsEqual(sa, sb) {
		t.Fatalf("resume: %v\n%+v\n%+v", err, sa.Stats, sb.Stats)
	}
	files := []string{"events.jsonl", "metrics.jsonl", "genomes.jsonl", "archive.jsonl", "ledger.jsonl",
		"snapshots/tick-000000000060.json.gz", "snapshots/tick-000000000120.json.gz"}
	sameFiles(t, whole, part, files)

	// A control branch from tick 60 of the whole run.
	snap := filepath.Join(whole, SnapshotDir, "tick-000000000060.json.gz")
	branched := cfg
	branched.Ticks = 60
	dir := filepath.Join(base, "control")
	sc, err := Branch(context.Background(), snap, branched, dir, "control", Options{Now: fixed})
	if err != nil || !statsEqual(sa, sc) {
		t.Fatalf("branch: %v\n%+v\n%+v", err, sa.Stats, sc.Stats)
	}
	sameFiles(t, whole, dir, files[:5])

	// Measuring a snapshot runs the format 2 genomes.
	rep, _, err := Measure(context.Background(), snap, MeasureOptions{HiddenSeed: 7, PerLevel: 2, Runs: 4, Now: fixed})
	if err != nil || rep.Organisms == 0 || rep.Sets[0].Genomes == 0 {
		t.Fatalf("measure: %v, %+v", err, rep)
	}
}

// statsEqual compares the statistics of two summaries, including the
// mutation counters behind a pointer.
func statsEqual(a, b Summary) bool {
	ma, mb := a.Stats.Mutations, b.Stats.Mutations
	a.Stats.Mutations, b.Stats.Mutations = nil, nil
	return a.Stats == b.Stats && reflect.DeepEqual(ma, mb)
}

func sameFiles(t *testing.T, a, b string, names []string) {
	t.Helper()
	for _, name := range names {
		x, err := os.ReadFile(filepath.Join(a, name))
		if err != nil {
			t.Fatal(err)
		}
		y, _ := os.ReadFile(filepath.Join(b, name))
		if len(x) == 0 && name != "archive.jsonl" || !bytes.Equal(x, y) {
			t.Errorf("%s differs (%d and %d bytes)", name, len(x), len(y))
		}
	}
}

// In format 2 genomes of one hash may differ in module versions and
// provenance; an archive line encodes the genome of its own organism.
func TestArchiveOwnGenome(t *testing.T) {
	d, err := dsl.Parse(`(genome (vm 1) (entry m1) (def m1 (s0:Int) -> Unit (submit (add 27 s0))))`)
	if err != nil {
		t.Fatal(err)
	}
	g1, _ := genome.FromV2(d)
	d2 := d.Clone()
	d2.Modules[0].Version = 2
	g2, _ := genome.FromV2(d2)
	if g1.Hash() != g2.Hash() || bytes.Equal(g1.Encode(), g2.Encode()) {
		t.Fatal("the two genomes should share the hash and differ in encoding")
	}
	world := ecosystem.DefaultConfig
	world.Genome.Format = 2
	var buf bytes.Buffer
	a := newArchiver(&buf, world, ArchiveConfig{})
	for _, e := range []ecosystem.Event{
		{Tick: 0, Kind: ecosystem.EventFound, Organism: 1, Founder: 1, GenomeHash: g1.Hash(), Genome: g1},
		{Tick: 1, Kind: ecosystem.EventBirth, Organism: 2, Parent: 1, Founder: 1, Generation: 1, GenomeHash: g2.Hash(), Genome: g2},
		{Tick: 2, Kind: ecosystem.EventDeath, Organism: 1},
		{Tick: 3, Kind: ecosystem.EventBirth, Organism: 3, Parent: 2, Founder: 1, Generation: 2, GenomeHash: g2.Hash(), Genome: g2},
	} {
		if err := a.Emit(e); err != nil {
			t.Fatal(err)
		}
	}
	// Organism 1 took the cell; force a record line for organism 3.
	a.archived = map[string]archive.Cell{}
	if err := a.check(4, 3, archive.ReasonRecord); err != nil {
		t.Fatal(err)
	}
	es := readEntries(t, buf.Bytes())
	if len(es) != 2 || es[0].Code != hex.EncodeToString(g1.Encode()) || es[1].Organism != 3 || es[1].Code != hex.EncodeToString(g2.Encode()) {
		t.Fatalf("entries %+v", es)
	}
}

// "format": 1 is the default world with its configuration hash; a branch
// that returns a format 2 limit to its default lists the change.
func TestFormat2ConfigChanges(t *testing.T) {
	c, err := LoadConfig(strings.NewReader(`{"world": {"genome": {"format": 1}}}`))
	if err != nil || c.World.Genome.Format != 0 {
		t.Fatalf("%+v, %v", c.World.Genome, err)
	}
	parent, err := LoadConfig(strings.NewReader(`{"world": {"genome": {"format": 2}, "vm": {"max_depth": 32}}}`))
	if err != nil {
		t.Fatal(err)
	}
	child, err := LoadConfigOver(parent, strings.NewReader(`{"world": {"vm": {"max_depth": 0}}}`))
	if err != nil {
		t.Fatal(err)
	}
	ch, err := configChanges(parent, child)
	if err != nil || len(ch) != 1 || ch[0].Path != "world.vm.max_depth" || string(ch[0].Old) != "32" || ch[0].New != nil {
		t.Fatalf("%+v, %v", ch, err)
	}
	if b, _ := json.Marshal(ch[0]); !strings.Contains(string(b), `"new":null`) {
		t.Fatalf("%s", b)
	}
}
