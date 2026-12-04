package ecosystem

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"slices"

	"github.com/andysu/collatz-game/evaluator"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/tasks"
	"github.com/andysu/collatz-game/vm"
)

// SnapshotVersion is the format version of a world snapshot.
const SnapshotVersion = 1

// ErrInvalidSnapshot is returned by Restore for a snapshot that cannot be
// used: unknown version, inconsistent state or a state hash that does not
// match.
var ErrInvalidSnapshot = errors.New("ecosystem: invalid snapshot")

// snapshot is the complete state of a World between ticks (docs/ARCH.md 36):
// everything that StateHash covers and everything the next ticks depend on.
// The evaluator's niche records are not included; they are rebuilt from the
// discovery ledger, whose length the caller records with the snapshot.
type snapshot struct {
	Version    int     `json:"version"`
	ConfigHash string  `json:"config_hash"`
	Config     Config  `json:"config"`
	StateHash  string  `json:"state_hash"`
	Stats      Stats   `json:"stats"`
	RNG        []byte  `json:"rng"` // PCG state of the world generator
	NextID     uint64  `json:"next_id"`
	NextModule uint64  `json:"next_module,omitempty"` // format 2: the counter of module ids
	Free       []int   `json:"free"`                  // free slots in their order
	Organisms  []orgV1 `json:"organisms"`

	Seen      seenV1                `json:"seen"`
	Levels    [tasks.NumIDs]levelV1 `json:"levels"`
	Answered  ringV1                `json:"answered"`
	Certified certifiedV1           `json:"certified"`
}

type orgV1 struct {
	ID         uint64   `json:"id"`
	Parent     uint64   `json:"parent"`
	Founder    uint64   `json:"founder"`
	Generation uint64   `json:"generation"`
	Born       uint64   `json:"born"`
	Slot       int      `json:"slot"`
	Energy     int64    `json:"energy"`
	Seed       uint64   `json:"seed"`
	Records    int      `json:"records"`
	Submitted  uint64   `json:"submitted"`
	Earned     int64    `json:"earned"`
	Children   uint64   `json:"children"`
	Failed     uint64   `json:"failed,omitempty"` // format 2: failed births
	Immigrant  bool     `json:"immigrant,omitempty"`
	Genome     []byte   `json:"genome"` // genome.Encode
	Age        uint64   `json:"age"`
	Mem        []string `json:"mem"` // decimal
}

type seenV1 struct {
	Ring   []uint64 `json:"ring"`
	Next   int      `json:"next"`
	Digest uint64   `json:"digest"`
}

type levelV1 struct {
	Open     int    `json:"open"`
	Attempts uint64 `json:"attempts"`
	Correct  uint64 `json:"correct"`
}

type ringV1 struct {
	Keys   []byte `json:"keys"` // 16-byte keys in ring order
	Next   int    `json:"next"`
	Digest []byte `json:"digest"`
}

type certifiedV1 struct {
	Keys   []byte `json:"keys"` // 16-byte keys in ascending order
	Digest []byte `json:"digest"`
}

// ConfigHash returns the hex SHA-256 of the JSON encoding of c.
func ConfigHash(c Config) string {
	b, _ := json.Marshal(c) // a Config always encodes
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// WriteSnapshot writes the complete state of the world as JSON. It must be
// called between ticks; it does not change the world.
func (w *World) WriteSnapshot(out io.Writer) error {
	rngState, err := w.pcg.MarshalBinary()
	if err != nil {
		return err
	}
	s := snapshot{
		Version: SnapshotVersion, ConfigHash: ConfigHash(w.cfg), Config: w.cfg, StateHash: w.StateHash(),
		Stats: w.stats, RNG: rngState, NextID: w.nextID, Free: slices.Clone(w.free),
		Seen:      seenV1{Ring: slices.Clone(w.seen.ring), Next: w.seen.next, Digest: w.seen.digest},
		Answered:  ringV1{Next: w.answered.next, Digest: slices.Clone(w.answered.digest[:])},
		Certified: certifiedV1{Digest: slices.Clone(w.certified.digest[:])},
	}
	if w.cfg.Genome.Version() == 2 {
		s.NextModule = w.nextModule
	}
	if s.Free == nil {
		s.Free = []int{}
	}
	for id := range s.Levels {
		l := w.levels[id]
		s.Levels[id] = levelV1{Open: l.open, Attempts: l.attempts, Correct: l.correct}
	}
	for _, k := range w.answered.ring {
		s.Answered.Keys = append(s.Answered.Keys, k[:]...)
	}
	certs := make([]instanceKey, 0, len(w.certified.keys))
	for k := range w.certified.keys {
		certs = append(certs, k)
	}
	slices.SortFunc(certs, func(a, b instanceKey) int { return bytes.Compare(a[:], b[:]) })
	for _, k := range certs {
		s.Certified.Keys = append(s.Certified.Keys, k[:]...)
	}
	for _, o := range w.alive {
		mem := make([]string, len(o.State.Mem))
		for i, m := range o.State.Mem {
			mem[i] = m.String()
		}
		s.Organisms = append(s.Organisms, orgV1{
			ID: o.ID, Parent: o.Parent, Founder: o.Founder, Generation: o.Generation, Born: o.Born, Slot: o.Slot,
			Energy: o.Energy, Seed: o.Seed, Records: o.Records, Submitted: o.Submitted, Earned: o.Earned,
			Children: o.Children, Failed: o.Failed, Immigrant: o.Immigrant, Genome: o.Genome.Encode(), Age: o.State.Age, Mem: mem,
		})
	}
	if s.Organisms == nil {
		s.Organisms = []orgV1{}
	}
	return json.NewEncoder(out).Encode(s)
}

// Restore rebuilds a world from a snapshot written by WriteSnapshot. eval
// must hold the niche records of the discovery ledger up to the snapshot;
// events may be nil. The restored world has the snapshot's state hash and
// continues exactly as the original would have.
func Restore(in io.Reader, eval *evaluator.Evaluator, events EventSink) (*World, error) {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidSnapshot, fmt.Sprintf(format, args...))
	}
	var s snapshot
	dec := json.NewDecoder(in)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return nil, bad("%v", err)
	}
	if s.Version != SnapshotVersion {
		return nil, bad("version %d, want %d", s.Version, SnapshotVersion)
	}
	if ConfigHash(s.Config) != s.ConfigHash {
		return nil, bad("config hash does not match")
	}
	cfg := s.Config
	if err := cfg.Validate(); err != nil {
		return nil, bad("config: %v", err)
	}
	if eval == nil {
		return nil, fmt.Errorf("%w: evaluator is required", ErrInvalidConfig)
	}
	if events == nil {
		events = discard{}
	}
	pcg := &rand.PCG{}
	if err := pcg.UnmarshalBinary(s.RNG); err != nil {
		return nil, bad("rng: %v", err)
	}
	w := &World{
		cfg: cfg, eval: eval, events: events, pcg: pcg, rng: rand.New(pcg),
		slots: make([]*Organism, cfg.Slots), nextID: s.NextID, stats: s.Stats, nextModule: s.NextModule,
		seen: newSeenSet(cfg.SeenCapacity), answered: newAnsweredSet(cfg.Tasks.AnsweredCapacity),
	}

	prev := uint64(0)
	for _, so := range s.Organisms {
		if so.ID <= prev || so.ID >= s.NextID || so.Slot < 0 || so.Slot >= cfg.Slots || w.slots[so.Slot] != nil {
			return nil, bad("organism %d: id or slot", so.ID)
		}
		prev = so.ID
		g, err := genome.Decode(so.Genome)
		if err != nil {
			return nil, bad("organism %d: %v", so.ID, err)
		}
		if err := g.Validate(cfg.Genome); err != nil {
			return nil, bad("organism %d: %v", so.ID, err)
		}
		if len(so.Mem) != int(cfg.VM.MemSize) || so.Energy <= 0 {
			return nil, bad("organism %d: memory or energy", so.ID)
		}
		st := vm.NewState(cfg.VM)
		st.Age = so.Age
		for i, m := range so.Mem {
			if _, ok := st.Mem[i].SetString(m, 10); !ok || uint(st.Mem[i].BitLen()) > cfg.VM.MaxBits {
				return nil, bad("organism %d: memory cell %d", so.ID, i)
			}
		}
		o := &Organism{
			ID: so.ID, Parent: so.Parent, Founder: so.Founder, Generation: so.Generation, Born: so.Born, Slot: so.Slot,
			Energy: so.Energy, Seed: so.Seed, Records: so.Records, Submitted: so.Submitted, Earned: so.Earned,
			Children: so.Children, Failed: so.Failed, Immigrant: so.Immigrant, Genome: g, GenomeHash: g.Hash(), State: st,
		}
		if g.V2 != nil {
			for _, m := range g.V2.Modules {
				if m.ID >= s.NextModule {
					return nil, bad("organism %d: module id %d not below next_module %d", so.ID, m.ID, s.NextModule)
				}
			}
		}
		if so.Failed != 0 && cfg.Genome.Version() != 2 {
			return nil, bad("organism %d: failed births in a format 1 world", so.ID)
		}
		w.slots[o.Slot] = o
		w.alive = append(w.alive, o)
	}
	if v2 := cfg.Genome.Version() == 2; v2 != (s.Stats.Mutations != nil) || v2 != (s.NextModule != 0) {
		return nil, bad("mutation counters or next_module do not match the genome format")
	}
	if m := s.Stats.Mutations; m != nil && m.Kinds == nil {
		w.stats.Mutations = m.clone()
	}
	if len(s.Free)+len(w.alive) != cfg.Slots {
		return nil, bad("free slots do not complement the organisms")
	}
	seenFree := make([]bool, cfg.Slots)
	for _, c := range s.Free {
		if c < 0 || c >= cfg.Slots || w.slots[c] != nil || seenFree[c] {
			return nil, bad("free slot %d", c)
		}
		seenFree[c] = true
	}
	w.free = slices.Clone(s.Free)

	if len(s.Seen.Ring) > cfg.SeenCapacity || s.Seen.Next < 0 || s.Seen.Next >= max(len(s.Seen.Ring), 1) ||
		s.Seen.Next != 0 && len(s.Seen.Ring) < cfg.SeenCapacity {
		return nil, bad("seen set")
	}
	w.seen.ring = append(w.seen.ring, s.Seen.Ring...)
	for _, k := range s.Seen.Ring {
		w.seen.keys[k] = struct{}{}
	}
	w.seen.next, w.seen.digest = s.Seen.Next, s.Seen.Digest

	for id := range s.Levels {
		l := s.Levels[id]
		if l.Open < 0 || l.Open > cfg.Tasks.MaxLevel {
			return nil, bad("level of family %d", id)
		}
		w.levels[id] = levelState{open: l.Open, attempts: l.Attempts, correct: l.Correct}
	}

	keys := func(b []byte) ([]instanceKey, bool) {
		if len(b)%len(instanceKey{}) != 0 {
			return nil, false
		}
		out := make([]instanceKey, len(b)/len(instanceKey{}))
		for i := range out {
			copy(out[i][:], b[i*len(instanceKey{}):])
		}
		return out, true
	}
	ring, ok := keys(s.Answered.Keys)
	if !ok || len(ring) > cfg.Tasks.AnsweredCapacity || len(s.Answered.Digest) != 32 || s.Answered.Next < 0 ||
		s.Answered.Next >= max(len(ring), 1) || s.Answered.Next != 0 && len(ring) < cfg.Tasks.AnsweredCapacity {
		return nil, bad("answered set")
	}
	w.answered.ring = append(w.answered.ring, ring...)
	for _, k := range ring {
		w.answered.keys[k] = struct{}{}
	}
	w.answered.next = s.Answered.Next
	copy(w.answered.digest[:], s.Answered.Digest)

	certs, ok := keys(s.Certified.Keys)
	if !ok || len(s.Certified.Digest) != 32 {
		return nil, bad("certified set")
	}
	for _, k := range certs {
		if w.certified.keys == nil {
			w.certified.keys = map[instanceKey]struct{}{}
		}
		w.certified.keys[k] = struct{}{}
	}
	copy(w.certified.digest[:], s.Certified.Digest)

	if len(w.seen.keys) != len(w.seen.ring) || len(w.answered.keys) != len(w.answered.ring) || len(w.certified.keys) != len(certs) {
		return nil, bad("duplicate keys")
	}
	if h := w.StateHash(); h != s.StateHash {
		return nil, bad("state hash %s, snapshot says %s", h, s.StateHash)
	}
	return w, nil
}
