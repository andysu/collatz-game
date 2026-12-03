package ecosystem

import (
	"errors"
	"testing"

	"github.com/andysu/collatz-game/tasks"
)

func TestReconfigure(t *testing.T) {
	cfg := smallConfig()
	cfg.Tasks.Weights.S2 = 0
	w, _, _ := newWorld(t, cfg)
	for i := 0; i < 5; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
	}
	if w.levels[tasks.S2].open != 0 || w.levels[tasks.C1].open != 1 {
		t.Fatalf("levels %+v", w.levels)
	}
	w.levels[tasks.C1].attempts = 7

	for name, f := range map[string]func(c *Config){
		"slots":             func(c *Config) { c.Slots++ },
		"mem size":          func(c *Config) { c.VM.MemSize++ },
		"seen capacity":     func(c *Config) { c.SeenCapacity++ },
		"answered capacity": func(c *Config) { c.Tasks.AnsweredCapacity++ },
		"genome length": func(c *Config) {
			c.Genome.MaxLen, c.Genome.InitMaxLen, c.Genome.MinLen, c.Genome.MaxDupLen = 2, 2, 1, 1
		},
	} {
		c := w.Config()
		f(&c)
		if err := w.Reconfigure(c); !errors.Is(err, ErrIncompatible) && !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	before := w.StateHash()
	if err := w.Reconfigure(w.Config()); err != nil || w.StateHash() != before {
		t.Fatalf("an unchanged configuration changed the world: %v", err)
	}

	c := w.Config()
	c.Tasks.Weights.S2, c.Tasks.Weights.C1 = 1, 0
	c.MaxAge = 3
	if err := w.Reconfigure(c); err != nil {
		t.Fatal(err)
	}
	if w.levels[tasks.S2] != (levelState{open: 1}) || w.levels[tasks.C1] != (levelState{}) || w.Config().MaxAge != 3 {
		t.Fatalf("levels %+v, config %+v", w.levels, w.Config())
	}
	if err := w.Step(); err != nil {
		t.Fatal(err)
	}
	if w.Stats().AgeDeaths == 0 {
		t.Fatal("the new max_age did not take effect")
	}
}
