package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andysu/collatz-game/runner"
	"github.com/andysu/collatz-game/visualizer"
)

func call(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(context.Background(), args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestShortRun(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "cal.json")
	os.WriteFile(cfgPath, []byte(`{"world": {"slots": 100, "initial_population": 30, "min_population": 10}}`), 0o644)
	runs := filepath.Join(dir, "runs")
	code, out, errOut := call(t, "-config", cfgPath, "-ticks", "20", "-seed", "9", "-runs", runs, "-every", "5")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "tick 20 ") || !strings.Contains(out, "stopped: ticks after 20 ticks") {
		t.Fatalf("output:\n%s", out)
	}
	entries, _ := os.ReadDir(runs)
	if len(entries) != 1 || !strings.HasPrefix(entries[0].Name(), "9-") {
		t.Fatalf("run directories %v", entries)
	}
	runDir := filepath.Join(runs, entries[0].Name())
	for _, f := range []string{"config.json", "ledger.jsonl", "ledger.jsonl.head", "events.jsonl", "summary.json"} {
		if _, err := os.Stat(filepath.Join(runDir, f)); err != nil {
			t.Error(err)
		}
	}
	f, _ := os.Open(filepath.Join(runDir, "config.json"))
	cfg, err := runner.LoadConfig(f)
	f.Close()
	if err != nil || cfg.Ticks != 20 || cfg.World.Seed != 9 || cfg.World.Slots != 100 {
		t.Fatalf("config.json: %+v, %v", cfg, err)
	}
}

func TestInterruptedExitCode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out, errOut bytes.Buffer
	if code := run(ctx, []string{"-runs", t.TempDir()}, &out, &errOut); code != exitInterrupted ||
		!strings.Contains(out.String(), "stopped: interrupted after 0 ticks") {
		t.Fatalf("exit %d:\n%s%s", code, out.String(), errOut.String())
	}
}

func TestPrintConfig(t *testing.T) {
	code, out, _ := call(t, "-print-config", "-ticks", "7")
	if code != 0 {
		t.Fatal(code)
	}
	cfg, err := runner.LoadConfig(strings.NewReader(out))
	if err != nil || cfg.Ticks != 7 || cfg.World != runner.DefaultConfig.World {
		t.Fatalf("%+v, %v", cfg, err)
	}
}

func TestBadInput(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte(`{"world": {"slots": 0}}`), 0o644)
	for name, args := range map[string][]string{
		"bad config":    {"-config", bad, "-runs", dir},
		"missing file":  {"-config", filepath.Join(dir, "none.json"), "-runs", dir},
		"unknown flag":  {"-speed", "3"},
		"extra args":    {"now"},
		"zero ticks":    {"-ticks", "0", "-runs", dir},
		"negative tick": {"-ticks", "-1"},
	} {
		if code, _, errOut := call(t, args...); code != 2 || errOut == "" {
			t.Errorf("%s: exit %d, stderr %q", name, code, errOut)
		}
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("bad input created files: %v", entries)
	}
}

// -resume continues a stopped run in its directory; it refuses the flags that
// would change the run and a directory without snapshots.
func TestResume(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "cal.json")
	os.WriteFile(cfgPath, []byte(`{"world": {"slots": 100, "initial_population": 30, "min_population": 10}}`), 0o644)
	runs := filepath.Join(dir, "runs")
	if code, _, errOut := call(t, "-config", cfgPath, "-ticks", "20", "-seed", "9", "-runs", runs, "-every", "0"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	entries, _ := os.ReadDir(runs)
	runDir := filepath.Join(runs, entries[0].Name())
	code, out, errOut := call(t, "-resume", runDir, "-ticks", "15", "-every", "0")
	if code != 0 || !strings.Contains(out, "stopped: ticks after 35 ticks") || !strings.Contains(out, "results: "+runDir) {
		t.Fatalf("exit %d:\n%s%s", code, out, errOut)
	}
	m, err := runner.ReadManifest(runDir)
	if err != nil || len(m) != 2 || m[1].Tick != 35 {
		t.Fatalf("manifest %+v, %v", m, err)
	}
	for name, args := range map[string][]string{
		"config":       {"-resume", runDir, "-config", cfgPath},
		"seed":         {"-resume", runDir, "-seed", "3"},
		"runs":         {"-resume", runDir, "-runs", dir},
		"print-config": {"-resume", runDir, "-print-config"},
		"no snapshots": {"-resume", dir},
		"empty":        {"-resume", "", "-runs", dir},
	} {
		if code, _, errOut := call(t, args...); code != 2 || errOut == "" {
			t.Errorf("%s: exit %d, stderr %q", name, code, errOut)
		}
	}
	if m, _ := runner.ReadManifest(runDir); len(m) != 2 {
		t.Fatalf("refused resumes changed the run: %d snapshots", len(m))
	}
}

// A run that freezes prints its triggers and the report; -archive-run records
// the decision, after which -resume refuses the run.
func TestFreezeAndArchive(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "cal.json")
	os.WriteFile(cfgPath, []byte(`{"freeze": {"every": 10}, "world": {"slots": 100, "initial_population": 30, "min_population": 10}}`), 0o644)
	runs := filepath.Join(dir, "runs")
	code, out, errOut := call(t, "-config", cfgPath, "-ticks", "25", "-seed", "9", "-runs", runs, "-every", "0")
	if code != 0 || !strings.Contains(out, "stopped: frozen after 10 ticks") || !strings.Contains(out, "freeze: schedule: ") ||
		!strings.Contains(out, "freeze-000000000010.json") {
		t.Fatalf("exit %d:\n%s%s", code, out, errOut)
	}
	entries, _ := os.ReadDir(runs)
	runDir := filepath.Join(runs, entries[0].Name())
	if code, _, _ := call(t, "-archive-run", runDir, "-ticks", "5"); code != 2 {
		t.Fatalf("-archive-run with another flag: exit %d", code)
	}
	if code, out, errOut := call(t, "-archive-run", runDir); code != 0 || !strings.Contains(out, "archived: ") {
		t.Fatalf("exit %d:\n%s%s", code, out, errOut)
	}
	if code, _, errOut := call(t, "-resume", runDir); code != 2 || !strings.Contains(errOut, "archived") {
		t.Fatalf("resumed an archived run: exit %d, %s", code, errOut)
	}
	if code, _, _ := call(t, "-archive-run", dir); code != 2 {
		t.Fatalf("archived a directory that is not a run: exit %d", code)
	}
}

// -branch starts a new run directory from a snapshot of a run with changed
// values and records them in branch.json.
func TestBranch(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "cal.json")
	os.WriteFile(cfgPath, []byte(`{"snapshot_every": 10, "world": {"slots": 100, "initial_population": 30, "min_population": 10}}`), 0o644)
	runs := filepath.Join(dir, "runs")
	if code, _, errOut := call(t, "-config", cfgPath, "-ticks", "30", "-seed", "9", "-runs", runs, "-every", "0"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	entries, _ := os.ReadDir(runs)
	parent := filepath.Join(runs, entries[0].Name())
	snap := filepath.Join(parent, "snapshots", "tick-000000000010.json.gz")
	changes := filepath.Join(dir, "changes.json")
	os.WriteFile(changes, []byte(`{"world": {"max_age": 5}}`), 0o644)
	code, out, errOut := call(t, "-branch", snap, "-config", changes, "-reason", "shorter lives", "-ticks", "5", "-runs", runs, "-every", "0")
	if code != 0 || !strings.Contains(out, "stopped: ticks after 15 ticks") || !strings.Contains(out, entries[0].Name()+"-b10-") {
		t.Fatalf("exit %d:\n%s%s", code, out, errOut)
	}
	entries, _ = os.ReadDir(runs)
	if len(entries) != 2 {
		t.Fatalf("run directories %v", entries)
	}
	var info runner.BranchInfo
	b, _ := os.ReadFile(filepath.Join(runs, entries[1].Name(), "branch.json"))
	if err := json.Unmarshal(b, &info); err != nil || info.Reason != "shorter lives" || len(info.Changes) != 1 ||
		info.Changes[0].Path != "world.max_age" || info.Tick != 10 {
		t.Fatalf("branch.json %+v, %v", info, err)
	}
	for name, args := range map[string][]string{
		"seed":           {"-branch", snap, "-seed", "3"},
		"resume":         {"-branch", snap, "-resume", parent},
		"reason alone":   {"-reason", "x", "-runs", runs},
		"empty":          {"-branch", "", "-runs", runs},
		"not a snapshot": {"-branch", cfgPath, "-runs", runs},
		"bad change":     {"-branch", snap, "-config", cfgPath, "-runs", runs},
	} {
		if name == "bad change" {
			os.WriteFile(cfgPath, []byte(`{"world": {"slots": 99}}`), 0o644)
		}
		if code, _, errOut := call(t, args...); code != 2 || errOut == "" {
			t.Errorf("%s: exit %d, stderr %q", name, code, errOut)
		}
	}
	if entries, _ := os.ReadDir(runs); len(entries) != 2 {
		t.Fatalf("refused branches left directories: %v", entries)
	}
}

// -measure writes a report next to the run and prints the cells.
func TestMeasure(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "cal.json")
	os.WriteFile(cfgPath, []byte(`{"world": {"slots": 100, "initial_population": 30, "min_population": 10}}`), 0o644)
	runs := filepath.Join(dir, "runs")
	if code, _, errOut := call(t, "-config", cfgPath, "-ticks", "10", "-seed", "9", "-runs", runs, "-every", "0"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	entries, _ := os.ReadDir(runs)
	snap := filepath.Join(runs, entries[0].Name(), "snapshots", "tick-000000000010.json.gz")
	code, out, errOut := call(t, "-measure", snap, "-set", "anchor,hidden", "-hidden-seed", "3", "-per-level", "2", "-vm-runs", "2")
	if code != 0 || !strings.Contains(out, "set anchor (seed 0)") || !strings.Contains(out, "set hidden (seed 3)") ||
		!strings.Contains(out, "  C1/1: ") || !strings.Contains(out, "report: ") {
		t.Fatalf("exit %d:\n%s%s", code, out, errOut)
	}
	for name, args := range map[string][]string{
		"other flag":     {"-measure", snap, "-ticks", "5"},
		"empty":          {"-measure", ""},
		"bad set":        {"-measure", snap, "-set", "active"},
		"repeated set":   {"-measure", snap, "-set", "anchor,anchor"},
		"seed no hidden": {"-measure", snap, "-set", "anchor", "-hidden-seed", "3"},
		"set alone":      {"-set", "anchor", "-runs", runs},
		"per-level":      {"-measure", snap, "-per-level", "0"},
		"not a snapshot": {"-measure", cfgPath},
	} {
		if code, _, errOut := call(t, args...); code != 2 || errOut == "" {
			t.Errorf("%s: exit %d, stderr %q", name, code, errOut)
		}
	}
}

func TestVerify(t *testing.T) {
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	if code, _, errOut := call(t, "-ticks", "200", "-seed", "1", "-runs", runs, "-every", "0"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	entries, _ := os.ReadDir(runs)
	run := filepath.Join(runs, entries[0].Name())
	code, out, errOut := call(t, "-verify", run, "-recheck", "10")
	if code != 0 || !strings.Contains(out, ", rejected 0") || strings.Contains(out, "checked now 0") || !strings.Contains(out, "archive: ") {
		t.Fatalf("exit %d:\n%s%s", code, out, errOut)
	}
	if code, out, _ := call(t, "-verify", run); code != 0 || !strings.Contains(out, "checked now 0") {
		t.Fatalf("second verify: exit %d: %s", code, out)
	}
	for name, args := range map[string][]string{
		"other flag":    {"-verify", run, "-ticks", "5"},
		"empty":         {"-verify", ""},
		"recheck 0":     {"-verify", run, "-recheck", "0"},
		"recheck alone": {"-recheck", "5", "-runs", runs},
		"not a run":     {"-verify", dir},
	} {
		if code, _, errOut := call(t, args...); code != 2 || errOut == "" {
			t.Errorf("%s: exit %d, stderr %q", name, code, errOut)
		}
	}
}

func TestProgress(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "cal.json")
	os.WriteFile(cfgPath, []byte(`{"world": {"slots": 100, "initial_population": 30, "min_population": 10}}`), 0o644)
	runs := filepath.Join(dir, "runs")
	if code, _, errOut := call(t, "-config", cfgPath, "-ticks", "10", "-seed", "9", "-runs", runs, "-every", "0"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	entries, _ := os.ReadDir(runs)
	snap := filepath.Join(runs, entries[0].Name(), "snapshots", "tick-000000000010.json.gz")
	code, out, errOut := call(t, "-progress", snap, "-random-cap", "4")
	if code != 0 || !strings.Contains(out, "tick 10: ") || !strings.Contains(out, "random search: seed 9, ") ||
		!strings.Contains(out, "P1: 0 certificates") || !strings.Contains(out, "evolution: continues") || !strings.Contains(out, "progress-000000000010.json") {
		t.Fatalf("exit %d:\n%s%s", code, out, errOut)
	}
	if code, out, _ := call(t, "-progress", snap, "-random-seed", "3", "-random-cap", "1"); code != 0 || !strings.Contains(out, "seed 3, ") {
		t.Fatalf("seed: exit %d: %s", code, out)
	}
	for name, args := range map[string][]string{
		"other flag":     {"-progress", snap, "-ticks", "5"},
		"empty":          {"-progress", ""},
		"cap -1":         {"-progress", snap, "-random-cap", "-1"},
		"seed alone":     {"-random-seed", "3", "-runs", runs},
		"not a snapshot": {"-progress", cfgPath},
	} {
		if code, _, errOut := call(t, args...); code != 2 || errOut == "" {
			t.Errorf("%s: exit %d, stderr %q", name, code, errOut)
		}
	}
}

func TestArchiveCmd(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "cal.json")
	os.WriteFile(cfgPath, []byte(`{"archive": {"family_size": 2}, "world": {"slots": 100, "initial_population": 30, "min_population": 10, "reproduce_threshold": 20000}}`), 0o644)
	runs := filepath.Join(dir, "runs")
	if code, _, errOut := call(t, "-config", cfgPath, "-ticks", "10", "-seed", "9", "-runs", runs, "-every", "0"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	entries, _ := os.ReadDir(runs)
	run := filepath.Join(runs, entries[0].Name())
	code, out, errOut := call(t, "-archive", run)
	if code != 0 || !strings.Contains(out, " cells\n") || !strings.Contains(out, "new_cell") || !strings.Contains(out, "family") {
		t.Fatalf("exit %d:\n%s%s", code, out, errOut)
	}
	b, _ := os.ReadFile(filepath.Join(run, "archive.jsonl"))
	var first struct{ Hash string }
	json.Unmarshal(b[:bytes.IndexByte(b, '\n')], &first)
	if code, out, errOut := call(t, "-archive", run, "-show", first.Hash[:10]); code != 0 || !strings.Contains(out, "genome "+first.Hash) ||
		!strings.Contains(out, "behavior: ") || !strings.Contains(out, "  0  ") {
		t.Fatalf("show: exit %d:\n%s%s", code, out, errOut)
	}
	snap := filepath.Join(run, "snapshots", "tick-000000000010.json.gz")
	code, out, errOut = call(t, "-measure", snap, "-archived", "-hidden-seed", "3", "-per-level", "2", "-vm-runs", "2")
	if code != 0 || !strings.Contains(out, "archived genomes") || strings.Contains(out, "set anchor") || !strings.Contains(out, "set validation (seed 9)") ||
		!strings.Contains(out, "set hidden (seed 3)") {
		t.Fatalf("measure archived: exit %d:\n%s%s", code, out, errOut)
	}
	for name, args := range map[string][]string{
		"other flag":     {"-archive", run, "-ticks", "5"},
		"empty":          {"-archive", ""},
		"empty show":     {"-archive", run, "-show", ""},
		"no match":       {"-archive", run, "-show", "zz"},
		"show alone":     {"-show", "ab", "-runs", runs},
		"archived alone": {"-archived", "-runs", runs},
		"not a run":      {"-archive", dir},
	} {
		if code, _, errOut := call(t, args...); code != 2 || errOut == "" {
			t.Errorf("%s: exit %d, stderr %q", name, code, errOut)
		}
	}
}

// A format 2 run: the archive shows a genome in the S-form, and archived
// genomes are measured.
func TestArchiveCmdFormat2(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "cal.json")
	os.WriteFile(cfgPath, []byte(`{"archive": {"family_size": 2}, "world": {"genome": {"format": 2}, "slots": 100, "initial_population": 30,
		"min_population": 10, "reproduce_threshold": 20000}}`), 0o644)
	runs := filepath.Join(dir, "runs")
	if code, _, errOut := call(t, "-config", cfgPath, "-ticks", "10", "-seed", "9", "-runs", runs, "-every", "0"); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	entries, _ := os.ReadDir(runs)
	run := filepath.Join(runs, entries[0].Name())
	b, _ := os.ReadFile(filepath.Join(run, "archive.jsonl"))
	var first struct{ Hash string }
	json.Unmarshal(b[:bytes.IndexByte(b, '\n')], &first)
	code, out, errOut := call(t, "-archive", run, "-show", first.Hash[:10])
	if code != 0 || !strings.Contains(out, "genome "+first.Hash) || !strings.Contains(out, " nodes; cell ") ||
		!strings.Contains(out, "(genome (vm 1) (entry m") {
		t.Fatalf("show: exit %d:\n%s%s", code, out, errOut)
	}
	snap := filepath.Join(run, "snapshots", "tick-000000000010.json.gz")
	code, out, errOut = call(t, "-measure", snap, "-archived", "-hidden-seed", "3", "-per-level", "2", "-vm-runs", "2")
	if code != 0 || !strings.Contains(out, "archived genomes") {
		t.Fatalf("measure archived: exit %d:\n%s%s", code, out, errOut)
	}
}

// Runs started in the same second get distinct directories.
func TestSameSecondRuns(t *testing.T) {
	runs := t.TempDir()
	for i := 0; i < 3; i++ {
		if code, _, errOut := call(t, "-ticks", "1", "-runs", runs, "-every", "0"); code != 0 {
			t.Fatalf("run %d: exit %d: %s", i, code, errOut)
		}
	}
	entries, _ := os.ReadDir(runs)
	if len(entries) != 3 {
		t.Fatalf("%d run directories", len(entries))
	}
}

// syncBuffer is a bytes.Buffer safe for one writer and one reader.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestServe(t *testing.T) {
	if code, _, errOut := call(t, "-serve", "0.0.0.0:0", "-runs", t.TempDir()); code != exitUsage || !strings.Contains(errOut, "127.0.0.1") {
		t.Fatalf("non-loopback address: exit %d, %q", code, errOut)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errOut syncBuffer
	exit := make(chan int, 1)
	go func() {
		exit <- run(ctx, []string{"-serve", "127.0.0.1:0", "-ticks", "3", "-tick-delay", "1ms", "-every", "0", "-runs", t.TempDir()}, &out, &errOut)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(out.String(), "Ctrl+C to exit") {
		if time.Now().After(deadline) {
			t.Fatalf("no final message:\n%s%s", out.String(), errOut.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	m := regexp.MustCompile(`observer: (http://127\.0\.0\.1:\d+)/`).FindStringSubmatch(out.String())
	if m == nil {
		t.Fatalf("no observer address:\n%s", out.String())
	}
	res, err := http.Get(m[1] + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	var snap visualizer.Snapshot
	json.NewDecoder(res.Body).Decode(&snap)
	res.Body.Close()
	if snap.Stats.Tick != 3 || snap.Stopped != runner.StopTicks {
		t.Fatalf("final state: tick %d, stopped %q", snap.Stats.Tick, snap.Stopped)
	}
	cancel()
	select {
	case code := <-exit:
		if code != exitOK {
			t.Fatalf("exit %d: %s", code, errOut.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cal did not exit after Ctrl+C")
	}
	if _, err := http.Get(m[1] + "/api/state"); err == nil {
		t.Fatal("observer still serving after exit")
	}
}
