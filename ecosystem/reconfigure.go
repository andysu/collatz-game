package ecosystem

import (
	"errors"
	"fmt"

	"github.com/andysu/collatz-game/tasks"
)

// ErrIncompatible is returned by Reconfigure for a configuration that the
// current state of the world cannot take.
var ErrIncompatible = errors.New("ecosystem: configuration incompatible with the world")

// Reconfigure changes the rules of the world between ticks, for a branch of
// an experiment (docs/ARCH.md 37). The parameters that shape the stored state
// must stay: slots, vm.mem_size, seen_capacity and tasks.answered_capacity;
// every living genome must be valid and every memory cell must fit under the
// new limits; no open level may exceed tasks.max_level. A family whose weight
// becomes positive opens level 1, one whose weight becomes 0 is closed; both
// start their level statistics anew. Everything else takes effect from the
// next tick.
func (w *World) Reconfigure(cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	old := w.cfg
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrIncompatible, fmt.Sprintf(format, args...))
	}
	switch {
	case cfg.Slots != old.Slots:
		return bad("slots must stay %d", old.Slots)
	case cfg.VM.MemSize != old.VM.MemSize:
		return bad("vm.mem_size must stay %d", old.VM.MemSize)
	case cfg.SeenCapacity != old.SeenCapacity:
		return bad("seen_capacity must stay %d", old.SeenCapacity)
	case cfg.Tasks.AnsweredCapacity != old.Tasks.AnsweredCapacity:
		return bad("tasks.answered_capacity must stay %d", old.Tasks.AnsweredCapacity)
	}
	for _, o := range w.alive {
		if err := o.Genome.Validate(cfg.Genome); err != nil {
			return bad("organism %d: %v", o.ID, err)
		}
		for i, m := range o.State.Mem {
			if uint(m.BitLen()) > cfg.VM.MaxBits {
				return bad("organism %d: memory cell %d has %d bits, vm.max_bits is %d", o.ID, i, m.BitLen(), cfg.VM.MaxBits)
			}
		}
	}
	levels := w.levels
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		l := &levels[id]
		switch on := cfg.Tasks.Weights.Of(id) > 0; {
		case on && l.open == 0:
			*l = levelState{open: 1}
		case !on && l.open > 0:
			*l = levelState{}
		}
		if l.open > cfg.Tasks.MaxLevel {
			return bad("family %s has level %d open, tasks.max_level is %d", tasks.Name(id), l.open, cfg.Tasks.MaxLevel)
		}
	}
	w.cfg, w.levels = cfg, levels
	return nil
}
