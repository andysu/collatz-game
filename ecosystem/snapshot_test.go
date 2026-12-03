package ecosystem

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/ledger"
)

// snapshotWorld is a busy world: random founders that set records, task
// solvers and a prover, with small memories so that the rings wrap.
func snapshotWorld(t *testing.T) (*World, *memSink, *bytes.Buffer) {
	t.Helper()
	cfg := smallConfig()
	cfg.SeenCapacity, cfg.Tasks.AnsweredCapacity = 16, 32
	cfg.Tasks.LevelWindow, cfg.Tasks.LevelMinAttempts = 20, 10
	w, sink, led := newWorld(t, cfg)
	place(w, c1Solver, 50_000, w.free[0])
	place(w, s3Solver, 50_000, w.free[0])
	place(w, p1Prover, 50_000, w.free[0])
	return w, sink, led
}

// restoreFrom rebuilds the evaluator from the ledger written so far and
// restores the world from snap; the restored world writes its ledger to a new
// buffer that continues the old one.
func restoreFrom(t *testing.T, snap []byte, led []byte) (*World, *memSink) {
	t.Helper()
	recs, err := ledger.ReadAll(bytes.NewReader(led))
	if err != nil {
		t.Fatal(err)
	}
	var last *ledger.Record
	if len(recs) > 0 {
		last = &recs[len(recs)-1]
	}
	ev, err := evaluator.New(evaluator.DefaultConfig, ledger.NewWriter(&bytes.Buffer{}, last), fixed, recs)
	if err != nil {
		t.Fatal(err)
	}
	sink := &memSink{}
	w, err := Restore(bytes.NewReader(snap), ev, sink)
	if err != nil {
		t.Fatal(err)
	}
	return w, sink
}

// A world restored from a snapshot continues exactly like the original: the
// same state hash after every tick and the same events.
func TestSnapshotContinues(t *testing.T) {
	w, sink, led := snapshotWorld(t)
	for i := 0; i < 150; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
	}
	if w.seen.next == 0 || w.answered.next == 0 {
		t.Fatalf("rings did not wrap: seen %d next %d, answered %d next %d", len(w.seen.ring), w.seen.next, len(w.answered.ring), w.answered.next)
	}
	if len(w.certified.keys) == 0 || w.Stats().Records == 0 || w.Stats().PoolPaid == 0 {
		t.Fatalf("the world is not busy enough: %+v", w.Stats())
	}
	var snap bytes.Buffer
	if err := w.WriteSnapshot(&snap); err != nil {
		t.Fatal(err)
	}
	before := w.StateHash()
	r, rsink := restoreFrom(t, snap.Bytes(), led.Bytes())
	if r.StateHash() != before || w.StateHash() != before {
		t.Fatal("snapshot changed the hash")
	}
	if !reflect.DeepEqual(r.Stats(), w.Stats()) || !reflect.DeepEqual(r.Organisms()[0].State.Mem, w.Organisms()[0].State.Mem) {
		t.Fatal("restored stats or memory differ")
	}
	n := len(sink.events)
	for i := 0; i < 150; i++ {
		if err := w.Step(); err != nil {
			t.Fatal(err)
		}
		if err := r.Step(); err != nil {
			t.Fatal(err)
		}
		if w.StateHash() != r.StateHash() {
			t.Fatalf("tick %d: the restored world diverged", w.Stats().Tick)
		}
	}
	if !reflect.DeepEqual(eventLines(t, sink.events[n:]), eventLines(t, rsink.events)) {
		t.Fatal("the restored world emitted different events")
	}
	var again bytes.Buffer
	if err := r.WriteSnapshot(&again); err != nil {
		t.Fatal(err)
	}
	var orig bytes.Buffer
	w.WriteSnapshot(&orig)
	if !bytes.Equal(again.Bytes(), orig.Bytes()) {
		t.Fatal("snapshots of the two worlds differ")
	}
}

func eventLines(t *testing.T, events []Event) []string {
	t.Helper()
	out := make([]string, len(events))
	for i, e := range events {
		b, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		out[i] = string(b)
	}
	return out
}

// Damaged snapshots are rejected.
func TestRestoreRejects(t *testing.T) {
	w, _, led := snapshotWorld(t)
	for i := 0; i < 30; i++ {
		w.Step()
	}
	var snap bytes.Buffer
	if err := w.WriteSnapshot(&snap); err != nil {
		t.Fatal(err)
	}
	edit := func(f func(m map[string]any)) []byte {
		var m map[string]any
		if err := json.Unmarshal(snap.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		f(m)
		b, _ := json.Marshal(m)
		return b
	}
	recs, _ := ledger.ReadAll(bytes.NewReader(led.Bytes()))
	for name, b := range map[string][]byte{
		"version":       edit(func(m map[string]any) { m["version"] = 2 }),
		"config":        edit(func(m map[string]any) { m["config"].(map[string]any)["slots"] = 121 }),
		"energy":        edit(func(m map[string]any) { m["organisms"].([]any)[0].(map[string]any)["energy"] = 7 }),
		"state hash":    edit(func(m map[string]any) { m["stats"].(map[string]any)["births"] = 12345 }),
		"slot":          edit(func(m map[string]any) { m["organisms"].([]any)[0].(map[string]any)["slot"] = 100_000 }),
		"free slots":    edit(func(m map[string]any) { m["free"] = []int{} }),
		"unknown field": edit(func(m map[string]any) { m["extra"] = 1 }),
		"truncated":     snap.Bytes()[:snap.Len()/2],
	} {
		ev, _ := evaluator.New(evaluator.DefaultConfig, ledger.NewWriter(&bytes.Buffer{}, nil), fixed, recs)
		if _, err := Restore(bytes.NewReader(b), ev, nil); !errors.Is(err, ErrInvalidSnapshot) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
