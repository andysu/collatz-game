package runner

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andysu/colatz-game/ecosystem"
	"github.com/andysu/colatz-game/ledger"
)

var fixed = func() time.Time { return time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC) }

func shortConfig() Config {
	c := DefaultConfig
	c.Ticks = 40
	c.World.Width, c.World.Height, c.World.InitialPopulation, c.World.MinPopulation = 12, 10, 40, 10
	c.World.MaxAge = 15 // turnover, so immigrants appear within the run
	return c
}

func TestLoadConfig(t *testing.T) {
	c, err := LoadConfig(strings.NewReader(`{"ticks": 5, "world": {"width": 8, "vm": {"fuel": 777}}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := DefaultConfig
	want.Ticks, want.World.Width, want.World.VM.Fuel = 5, 8, 777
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
		"unknown field":     `{"world": {"widht": 8}}`,
		"wrong type":        `{"ticks": "many"}`,
		"trailing data":     `{"ticks": 5} {"ticks": 6}`,
		"not an object":     `[1]`,
		"empty":             ``,
		"zero ticks":        `{"ticks": 0}`,
		"bad world":         `{"world": {"neighbourhood": "hex"}}`,
		"min over initial":  `{"world": {"initial_population": 10, "min_population": 11}}`,
		"bad genome":        `{"world": {"genome": {"min_len": 0}}}`,
		"bad evaluator":     `{"evaluator": {"budget": 0}}`,
		"huge reward":       `{"evaluator": {"record_reward": 2000000000000}}`,
		"negative energy":   `{"world": {"initial_energy": -5}}`,
		"too many ticks":    `{"ticks": 1099511627777}`,
		"vm bits too large": `{"world": {"vm": {"max_bits": 2000000}}}`,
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
	if got := readSummary(t, dir); got != sum {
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
	sc := bufio.NewScanner(ef)
	for sc.Scan() {
		var e ecosystem.Event
		dec := json.NewDecoder(bytes.NewReader(sc.Bytes()))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&e); err != nil {
			t.Fatal(err)
		}
		kinds[e.Kind]++
	}
	s := sum.Stats
	if kinds[ecosystem.EventFound] != 40 || kinds[ecosystem.EventImmigrate] != s.Immigrants ||
		kinds[ecosystem.EventDeath] != s.Deaths || kinds[ecosystem.EventBirth] != s.Births || kinds[ecosystem.EventRecord] != s.Records {
		t.Fatalf("events %v, stats %+v", kinds, s)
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
		ev, _ := os.ReadFile(filepath.Join(dir, "events.jsonl"))
		led, _ := os.ReadFile(filepath.Join(dir, "ledger.jsonl"))
		return ev, led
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
