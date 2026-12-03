package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andysu/colatz-game/runner"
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
	os.WriteFile(cfgPath, []byte(`{"world": {"width": 10, "height": 10, "initial_population": 30, "min_population": 10}}`), 0o644)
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
	if err != nil || cfg.Ticks != 20 || cfg.World.Seed != 9 || cfg.World.Width != 10 {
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
	os.WriteFile(bad, []byte(`{"world": {"width": 0}}`), 0o644)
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
