package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/andysu/collatz-game/collatz"
	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/ledger"
)

var fixed = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }

func shortConfig() Config {
	c := DefaultConfig
	c.Ticks = 40
	c.World.Slots, c.World.InitialPopulation, c.World.MinPopulation = 120, 40, 10
	c.World.MaxAge = 15 // turnover, so immigrants appear within the run
	return c
}

func TestLoadConfig(t *testing.T) {
	c, err := LoadConfig(strings.NewReader(`{"ticks": 5, "world": {"slots": 300, "vm": {"fuel": 777}}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := DefaultConfig
	want.Ticks, want.World.Slots, want.World.VM.Fuel = 5, 300, 777
	if c != want {
		t.Fatalf("got %+v\nwant %+v", c, want)
	}
	if c, err := LoadConfig(strings.NewReader(`{}`)); err != nil || c != DefaultConfig {
		t.Fatalf("empty object: %+v, %v", c, err)
	}
	// The printed default configuration loads back unchanged.
	b, _ := json.Marshal(DefaultConfig)
	if c, err := LoadConfig(bytes.NewReader(b)); err != nil || c != DefaultConfig {
		t.Fatalf("round trip: %v", err)
	}

	for name, in := range map[string]string{
		"unknown field":     `{"world": {"width": 8}}`,
		"wrong type":        `{"ticks": "many"}`,
		"trailing data":     `{"ticks": 5} {"ticks": 6}`,
		"not an object":     `[1]`,
		"empty":             ``,
		"zero ticks":        `{"ticks": 0}`,
		"bad world":         `{"world": {"child_share": 1}}`,
		"min over initial":  `{"world": {"initial_population": 10, "min_population": 11}}`,
		"bad genome":        `{"world": {"genome": {"min_len": 0}}}`,
		"bad evaluator":     `{"evaluator": {"budget": 0}}`,
		"huge reward":       `{"evaluator": {"record_reward": 2000000000000}}`,
		"negative energy":   `{"world": {"initial_energy": -5}}`,
		"too many ticks":    `{"ticks": 1099511627777}`,
		"vm bits too large": `{"world": {"vm": {"max_bits": 2000000}}}`,
		"metrics_every":     `{"metrics_every": 1099511627777}`,
	} {
		if _, err := LoadConfig(strings.NewReader(in)); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: error = %v", name, err)
		}
	}
}

func readSummary(t *testing.T, dir string) Summary {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "summary.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s Summary
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRunWritesResults(t *testing.T) {
	cfg := shortConfig()
	cfg.MetricsEvery = 10
	cfg.World.Seed = 4 // a seed whose organisms submit odd numbers and set records
	dir := filepath.Join(t.TempDir(), DirName(cfg.World.Seed, fixed()))
	var progress bytes.Buffer
	sum, err := Run(context.Background(), cfg, dir, Options{Now: fixed, Progress: &progress, Every: 10})
	if err != nil {
		t.Fatal(err)
	}
	if sum.Stopped != StopTicks || sum.Stats.Tick != 40 || sum.Stats.Population < 10 || sum.Families < 1 {
		t.Fatalf("%+v", sum)
	}
	if sum.Stats.Immigrants == 0 {
		t.Fatal("short run had no immigrants; pick a config that exercises them")
	}
	if strings.Count(progress.String(), "\n") != 4 || !strings.HasPrefix(progress.String(), "tick 10 ") {
		t.Fatalf("progress:\n%s", progress.String())
	}
	if got := readSummary(t, dir); !reflect.DeepEqual(got, sum) {
		t.Fatalf("summary.json %+v != %+v", got, sum)
	}

	// config.json is the effective configuration.
	f, _ := os.Open(filepath.Join(dir, "config.json"))
	got, err := LoadConfig(f)
	f.Close()
	if err != nil || got != cfg {
		t.Fatalf("config.json: %v", err)
	}

	// The ledger reopens with its anchor and holds every record.
	lf, recs, err := ledger.OpenFile(filepath.Join(dir, "ledger.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	lf.Close()
	if uint64(len(recs)) != sum.Stats.Records {
		t.Fatalf("ledger %d records, summary %d", len(recs), sum.Stats.Records)
	}

	// Every event line parses; founder, immigrant and death counts match.
	ef, _ := os.Open(filepath.Join(dir, "events.jsonl"))
	defer ef.Close()
	kinds := map[string]uint64{}
	genomeHashes := map[string]bool{}
	sc := bufio.NewScanner(ef)
	for sc.Scan() {
		var e ecosystem.Event
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&e); err != nil {
			t.Fatal(err)
		}
		kinds[e.Kind]++
		if e.Kind == ecosystem.EventFound || e.Kind == ecosystem.EventImmigrate || e.Kind == ecosystem.EventBirth {
			genomeHashes[e.GenomeHash] = true
		}
	}
	s := sum.Stats
	if kinds[ecosystem.EventFound] != 40 || kinds[ecosystem.EventImmigrate] != s.Immigrants ||
		kinds[ecosystem.EventDeath] != s.Deaths || kinds[ecosystem.EventBirth] != s.Births || kinds[ecosystem.EventRecord] != s.Records {
		t.Fatalf("events %v, stats %+v", kinds, s)
	}

	// metrics.jsonl: ticks 0, 10, ..., 40; the windows add up to the final
	// counters and the last line agrees with the summary.
	lines := readMetrics(t, dir)
	var total Window
	var taskRequests uint64
	for i, m := range lines {
		if m.Tick != uint64(10*i) || (i > 0 && m.Window.Ticks != 10) {
			t.Fatalf("line %d: tick %d window %d", i, m.Tick, m.Window.Ticks)
		}
		w := m.Window
		total.Births += w.Births
		total.Deaths += w.Deaths
		total.Immigrants += w.Immigrants
		total.Submissions += w.Submissions
		total.NewNumbers += w.NewNumbers
		total.Candidates += w.Candidates
		total.Records += w.Records
		total.Rewards += w.Rewards
		total.Costs += w.Costs
		total.Immigration += w.Immigration
		total.Dissipated += w.Dissipated
		total.Overflow += w.Overflow
		total.ComputeCosts += w.ComputeCosts
		total.UpkeepCosts += w.UpkeepCosts
		total.MemoryCosts += w.MemoryCosts
		total.VerifyCosts += w.VerifyCosts
		total.RequestCosts += w.RequestCosts
		total.PoolPaid += w.PoolPaid
		taskRequests += w.Tasks.C1.Requests + w.Tasks.S1.Requests + w.Tasks.S3.Requests
		total.ReproductionCosts += w.ReproductionCosts
		total.FailedBirths += w.FailedBirths
		total.AgeDeaths += w.AgeDeaths
		if w.Costs != w.ComputeCosts+w.UpkeepCosts+w.MemoryCosts+w.VerifyCosts+w.RequestCosts+w.ReproductionCosts {
			t.Fatalf("line %d: cost components do not add up: %+v", i, w)
		}
		if i > 0 && m.AliveEnergy-lines[i-1].AliveEnergy != w.Immigration+w.Rewards+w.PoolPaid-w.Costs-w.Dissipated-w.Overflow {
			t.Fatalf("line %d: energy balance does not hold: %+v", i, m)
		}
	}
	last := lines[len(lines)-1]
	first := lines[0].Window
	first.Tasks = ecosystem.TaskStats{} // holds the open levels
	if len(lines) != 5 || lines[0].Population != 40 || lines[0].FoundersAlive != 40 || first != (Window{}) {
		t.Fatalf("%d lines, first %+v", len(lines), lines[0])
	}
	want := Window{Births: s.Births, Deaths: s.Deaths, Immigrants: s.Immigrants, Submissions: s.Submissions,
		NewNumbers: s.NewNumbers, Candidates: s.Candidates, Records: s.Records, Rewards: s.Rewards, Costs: s.Costs,
		Immigration: s.Immigration, Dissipated: s.Dissipated, Overflow: s.Overflow, ComputeCosts: s.ComputeCosts,
		UpkeepCosts: s.UpkeepCosts, MemoryCosts: s.MemoryCosts, VerifyCosts: s.VerifyCosts, RequestCosts: s.RequestCosts, PoolPaid: s.PoolPaid,
		ReproductionCosts: s.ReproductionCosts, FailedBirths: s.FailedBirths, AgeDeaths: s.AgeDeaths}
	if ts := s.Tasks; taskRequests != ts.C1.Requests+ts.S1.Requests+ts.S3.Requests || last.Tasks != ts {
		t.Fatalf("task windows add up to %d requests; stats %+v", taskRequests, ts)
	}
	total.Ticks = 0
	if total != want {
		t.Fatalf("windows add up to %+v, stats %+v", total, want)
	}
	if last.Population != s.Population || last.Families != sum.Families || last.MaxGeneration != sum.MaxGeneration ||
		last.Records != s.Records || last.Niches != sum.Niches || last.AliveEnergy != s.AliveEnergy ||
		last.TicksSinceRecord != s.Tick-s.LastRecordTick || last.SubmittersAlive > last.Population ||
		last.ImmigrantsAlive > last.FoundersAlive || s.Submissions == 0 || s.NewNumbers == 0 {
		t.Fatalf("last line %+v, summary %+v", last, sum)
	}
	if c := readCandidates(t, dir); uint64(len(c)) != s.Candidates || kinds[ecosystem.EventCandidate] != s.Candidates {
		t.Fatalf("%d candidates, %d events, stats %d", len(c), kinds[ecosystem.EventCandidate], s.Candidates)
	}

	// genomes.jsonl holds every genome of the event log once, decodable.
	hashes := map[string]bool{}
	for _, g := range readLines[GenomeEntry](t, filepath.Join(dir, "genomes.jsonl")) {
		raw, err := hex.DecodeString(g.Code)
		if err != nil {
			t.Fatal(err)
		}
		dec, err := genome.Decode(raw)
		if err != nil || dec.Hash() != g.Hash || len(dec.Code) != g.Length || hashes[g.Hash] {
			t.Fatalf("genome entry %+v: %v", g, err)
		}
		hashes[g.Hash] = true
	}
	for h := range genomeHashes {
		if !hashes[h] {
			t.Fatalf("genome %s of the event log is not archived", h)
		}
	}

	// The same directory cannot be reused.
	if _, err := Run(context.Background(), cfg, dir, Options{Now: fixed}); err == nil {
		t.Fatal("existing run directory reused")
	}
}

func TestRunIsDeterministic(t *testing.T) {
	cfg := shortConfig()
	base := t.TempDir()
	read := func(name string) ([]byte, []byte) {
		dir := filepath.Join(base, name)
		if _, err := Run(context.Background(), cfg, dir, Options{Now: fixed}); err != nil {
			t.Fatal(err)
		}
		var all []byte
		for _, name := range []string{"events.jsonl", "metrics.jsonl", "candidates.jsonl", "genomes.jsonl", "rewards.jsonl", "knowledge.jsonl", "archive.jsonl", "summary.json"} {
			b, _ := os.ReadFile(filepath.Join(dir, name))
			b = bytes.ReplaceAll(b, []byte(dir), nil) // summary.json holds the directory
			all = append(all, b...)
		}
		led, _ := os.ReadFile(filepath.Join(dir, "ledger.jsonl"))
		return all, led
	}
	ea, la := read("a")
	eb, lb := read("b")
	if len(ea) == 0 || !bytes.Equal(ea, eb) || !bytes.Equal(la, lb) {
		t.Fatal("two runs with the same configuration differ")
	}
}

func TestRunStops(t *testing.T) {
	t.Run("extinct", func(t *testing.T) {
		cfg := shortConfig()
		cfg.World.MinPopulation, cfg.World.MaxAge = 0, 2
		dir := filepath.Join(t.TempDir(), "run")
		sum, err := Run(context.Background(), cfg, dir, Options{Now: fixed})
		if err != nil || sum.Stopped != StopExtinct || sum.Stats.Tick != 2 || sum.Stats.Population != 0 {
			t.Fatalf("%+v, %v", sum, err)
		}
		if readSummary(t, dir).Stopped != StopExtinct {
			t.Fatal("summary.json")
		}
		// Default metrics_every 100: tick 0 and the stop.
		if m := readMetrics(t, dir); len(m) != 2 || m[1].Tick != 2 || m[1].Population != 0 || m[1].Window.Ticks != 2 {
			t.Fatalf("metrics %+v", m)
		}
	})
	t.Run("interrupted", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		dir := filepath.Join(t.TempDir(), "run")
		sum, err := Run(ctx, shortConfig(), dir, Options{Now: fixed})
		if err != nil || sum.Stopped != StopInterrupted || sum.Stats.Tick != 0 || sum.Stats.Population != 40 {
			t.Fatalf("%+v, %v", sum, err)
		}
	})
	t.Run("invalid config", func(t *testing.T) {
		cfg := shortConfig()
		cfg.Ticks = 0
		dir := filepath.Join(t.TempDir(), "run")
		if _, err := Run(context.Background(), cfg, dir, Options{Now: fixed}); !errors.Is(err, ErrInvalidConfig) {
			t.Fatal(err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("directory created for an invalid configuration")
		}
	})
}

func TestDirName(t *testing.T) {
	loc := time.FixedZone("X", 2*3600)
	if got := DirName(7, time.Date(2026, 12, 3, 14, 5, 6, 0, loc)); got != "7-20261203T120506Z" {
		t.Fatal(got)
	}
}

func readLines[T any](t *testing.T, path string) []T {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []T
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var v T
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&v); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		out = append(out, v)
	}
	return out
}

func readMetrics(t *testing.T, dir string) []Metrics {
	return readLines[Metrics](t, filepath.Join(dir, "metrics.jsonl"))
}

func readCandidates(t *testing.T, dir string) []Candidate {
	return readLines[Candidate](t, filepath.Join(dir, "candidates.jsonl"))
}

func TestRunCandidates(t *testing.T) {
	cfg := shortConfig()
	cfg.World.Seed = 4
	cfg.Evaluator.Budget = 3 // only n ≡ 1 (mod 4) descends within 3 steps
	dir := filepath.Join(t.TempDir(), "run")
	sum, err := Run(context.Background(), cfg, dir, Options{Now: fixed})
	if err != nil {
		t.Fatal(err)
	}
	c := readCandidates(t, dir)
	if len(c) == 0 || uint64(len(c)) != sum.Stats.Candidates {
		t.Fatalf("%d candidates, stats %d", len(c), sum.Stats.Candidates)
	}
	seen := map[string]bool{}
	for _, x := range c {
		n, ok := new(big.Int).SetString(x.Number, 10)
		if !ok || n.Bit(0) != 1 || x.Budget != 3 || x.GenomeHash == "" || seen[x.Number] {
			t.Fatalf("candidate %+v", x)
		}
		seen[x.Number] = true
		m, _ := collatz.Analyze(n, collatz.Standard, 3)
		if m.Descended {
			t.Fatalf("%s descends within the budget", x.Number)
		}
	}
}

// Reward events go only to rewards.jsonl; other events skip it.
func TestTeeRoutesRewards(t *testing.T) {
	var log, rewards bytes.Buffer
	tt := tee{files: []ecosystem.EventSink{ecosystem.NewJSONLSink(&log)}, rewards: rewardLog{json.NewEncoder(&rewards)}}
	reward := ecosystem.Event{Tick: 3, Kind: ecosystem.EventReward, Organism: 9, GenomeHash: "h", Reward: 77,
		Task: &ecosystem.TaskRef{Family: "C1", Level: 2, Params: []string{"201"}, Answer: []string{"6"}}}
	if err := tt.Emit(reward); err != nil {
		t.Fatal(err)
	}
	if err := tt.Emit(ecosystem.Event{Tick: 3, Kind: ecosystem.EventLevel, Task: &ecosystem.TaskRef{Family: "C1", Level: 3}}); err != nil {
		t.Fatal(err)
	}
	var r Reward
	if err := json.Unmarshal(rewards.Bytes(), &r); err != nil || r.Reward != 77 || r.Family != "C1" || r.Level != 2 || r.Answer[0] != "6" {
		t.Fatalf("rewards.jsonl %q: %v", rewards.String(), err)
	}
	if strings.Count(log.String(), "\n") != 1 || !strings.Contains(log.String(), `"kind":"level"`) {
		t.Fatalf("events.jsonl %q", log.String())
	}
}

// A run of 2T ticks and a run of T ticks resumed for T more write the same
// files, the same snapshots and the same final state.
func TestResumeContinues(t *testing.T) {
	cfg := shortConfig()
	cfg.World.Seed = 4
	cfg.Ticks, cfg.MetricsEvery, cfg.SnapshotEvery = 60, 10, 20
	base := t.TempDir()
	whole, part := filepath.Join(base, "whole"), filepath.Join(base, "part")
	full := cfg
	full.Ticks = 120
	sa, err := Run(context.Background(), full, whole, Options{Now: fixed})
	if err != nil || sa.Stopped != StopTicks {
		t.Fatalf("%v, %s", err, sa.Stopped)
	}
	if _, err := Run(context.Background(), cfg, part, Options{Now: fixed}); err != nil {
		t.Fatal(err)
	}
	sb, err := Resume(context.Background(), part, 60, Options{Now: fixed})
	if err != nil || sb.Stopped != StopTicks {
		t.Fatalf("resume: %v, %s", err, sb.Stopped)
	}
	if sa.Stats != sb.Stats || sa.Stats.Tick != 120 || sa.Stats.Records == 0 {
		t.Fatalf("stats differ:\n%+v\n%+v", sa.Stats, sb.Stats)
	}
	for _, name := range []string{"events.jsonl", "metrics.jsonl", "candidates.jsonl", "genomes.jsonl", "rewards.jsonl", "knowledge.jsonl", "archive.jsonl", "ledger.jsonl",
		"snapshots/manifest.jsonl", "snapshots/tick-000000000120.json.gz", "snapshots/tick-000000000060.json.gz"} {
		a, err := os.ReadFile(filepath.Join(whole, name))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(filepath.Join(part, name))
		if len(a) == 0 && name != "candidates.jsonl" && name != "rewards.jsonl" || !bytes.Equal(a, b) {
			t.Errorf("%s differs (%d and %d bytes)", name, len(a), len(b))
		}
	}
	m, err := ReadManifest(whole)
	if err != nil || len(m) != 6 || m[5].Tick != 120 || m[2].Reason != ReasonSchedule {
		t.Fatalf("manifest %+v, %v", m, err)
	}
}

// A run that wrote past its last snapshot, or whose snapshot is damaged,
// cannot be resumed.
func TestResumeRejects(t *testing.T) {
	cfg := shortConfig()
	cfg.Ticks, cfg.SnapshotEvery = 20, 0
	run := func(name string) string {
		dir := filepath.Join(t.TempDir(), name)
		if _, err := Run(context.Background(), cfg, dir, Options{Now: fixed}); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	appendTo := func(path, s string) {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
		if err != nil {
			t.Fatal(err)
		}
		f.WriteString(s)
		f.Close()
	}
	dir := run("extra")
	appendTo(filepath.Join(dir, "events.jsonl"), "{}\n")
	if _, err := Resume(context.Background(), dir, 5, Options{Now: fixed}); !errors.Is(err, ErrSnapshot) {
		t.Errorf("file grown after the snapshot: %v", err)
	}

	dir = run("damaged")
	m, _ := ReadManifest(dir)
	appendTo(filepath.Join(dir, SnapshotDir, m[len(m)-1].File), "x")
	if _, err := Resume(context.Background(), dir, 5, Options{Now: fixed}); !errors.Is(err, ErrSnapshot) {
		t.Errorf("damaged snapshot: %v", err)
	}

	dir = run("none")
	os.RemoveAll(filepath.Join(dir, SnapshotDir))
	if _, err := Resume(context.Background(), dir, 5, Options{Now: fixed}); !errors.Is(err, ErrSnapshot) {
		t.Errorf("no snapshot: %v", err)
	}

	dir = run("config")
	cpath := filepath.Join(dir, "config.json")
	var c map[string]any
	b, _ := os.ReadFile(cpath)
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	ev := c["evaluator"].(map[string]any)
	ev["budget"] = ev["budget"].(float64) + 1
	b, _ = json.Marshal(c)
	os.WriteFile(cpath, b, 0o644)
	if _, err := Resume(context.Background(), dir, 5, Options{Now: fixed}); !errors.Is(err, ErrSnapshot) {
		t.Errorf("evaluator changed in config.json: %v", err)
	}

	dir = run("ok")
	if s, err := Resume(context.Background(), dir, 5, Options{Now: fixed}); err != nil || s.Stats.Tick != 25 {
		t.Errorf("resume: %v, tick %d", err, s.Stats.Tick)
	}
}

// Every scheduled snapshot has a metrics line at its tick. After a crash
// whose files end exactly at such a snapshot the run is resumed with a
// complete metrics series; a snapshot without that line (made before
// branches) is refused.
func TestResumeAfterCrash(t *testing.T) {
	cfg := shortConfig()
	cfg.Ticks, cfg.MetricsEvery, cfg.SnapshotEvery = 17, 10, 15
	crash := func(name string) (string, []SnapshotEntry) {
		dir := filepath.Join(t.TempDir(), name)
		if _, err := Run(context.Background(), cfg, dir, Options{Now: fixed}); err != nil {
			t.Fatal(err)
		}
		m, _ := ReadManifest(dir)
		if len(m) != 2 || m[0].Tick != 15 || m[0].MetricsTick != 15 || m[1].MetricsTick != 17 || m[0].LedgerRecords != m[1].LedgerRecords {
			t.Fatalf("manifest %+v", m)
		}
		// The state of the disk had the process been killed after tick 15.
		for name, size := range m[0].Files {
			if err := os.Truncate(filepath.Join(dir, name), size); err != nil {
				t.Fatal(err)
			}
		}
		return dir, m
	}
	writeManifest := func(dir string, e SnapshotEntry) {
		line, _ := json.Marshal(e)
		os.WriteFile(filepath.Join(dir, SnapshotDir, "manifest.jsonl"), append(line, '\n'), 0o644)
	}

	dir, m := crash("crash")
	writeManifest(dir, m[0])
	s, err := Resume(context.Background(), dir, 5, Options{Now: fixed})
	if err != nil || s.Stats.Tick != 20 {
		t.Fatalf("resume after a crash: %v, %+v", err, s)
	}
	f, _ := os.Open(filepath.Join(dir, "metrics.jsonl"))
	defer f.Close()
	dec := json.NewDecoder(f)
	var prev uint64
	for {
		var line Metrics
		if err := dec.Decode(&line); err != nil {
			break
		}
		if line.Tick-line.Window.Ticks != prev {
			t.Fatalf("metrics line of tick %d has a window of %d ticks after tick %d", line.Tick, line.Window.Ticks, prev)
		}
		prev = line.Tick
	}
	if prev != 20 {
		t.Fatalf("metrics end at tick %d", prev)
	}

	dir, m = crash("old")
	m[0].MetricsTick = 10
	writeManifest(dir, m[0])
	if _, err := Resume(context.Background(), dir, 5, Options{Now: fixed}); !errors.Is(err, ErrSnapshot) ||
		!strings.Contains(err.Error(), "metrics.jsonl ends at tick 10") {
		t.Fatalf("resume without a metrics line at the snapshot: %v", err)
	}
}

// A scheduled snapshot at the stop tick, after its metrics line, makes the
// stop snapshot unnecessary; the run can be resumed.
func TestStopSnapshotAfterMetrics(t *testing.T) {
	cfg := shortConfig()
	cfg.Ticks, cfg.MetricsEvery, cfg.SnapshotEvery = 15, 10, 5
	dir := filepath.Join(t.TempDir(), "run")
	if _, err := Run(context.Background(), cfg, dir, Options{Now: fixed}); err != nil {
		t.Fatal(err)
	}
	m, _ := ReadManifest(dir)
	if len(m) != 3 || m[2].Tick != 15 || m[2].MetricsTick != 15 || m[0].MetricsTick != 5 {
		t.Fatalf("manifest %+v", m)
	}
	if _, err := Resume(context.Background(), dir, 5, Options{Now: fixed}); err != nil {
		t.Fatal(err)
	}
}
