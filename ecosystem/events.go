package ecosystem

import (
	"encoding/json"
	"io"

	"github.com/andysu/collatz-game/dsl"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/ledger"
)

// Event kinds.
const (
	EventFound     = "found"     // founder placed at tick 0
	EventImmigrate = "immigrate" // random founder added to keep MinPopulation (tests only)
	EventBirth     = "birth"     // child born; Mutations (format 1) or ModuleMutations (format 2) list the applied mutations (none for an exact copy)
	// EventBirthFailed: format 2, every mutation attempt of a birth broke a
	// limit; Organism is the parent, Cause the last reason, the price is paid.
	EventBirthFailed = "birth_failed"
	EventDeath       = "death"     // organism died; Cause says why
	EventRecord      = "record"    // organism set a niche record (also in the discovery ledger)
	EventCandidate   = "candidate" // new number did not descend within the evaluator budget; Number holds it
	EventReward      = "reward"    // pool share paid for a correct answer; Task and Reward describe it
	EventLevel       = "level"     // a family opened its next level; Task names it (Organism is 0)
	// EventCertificate: a new certificate of a discovery family (P1) was
	// archived; Task holds the instance and the certificate. It comes before
	// the reward event of the certificate, also when certificate_reward is 0.
	EventCertificate = "certificate"
)

// Death causes.
const (
	CauseEnergy = "energy" // energy reached zero or below
	CauseAge    = "age"    // MaxAge reached
)

// Event is one line of the event log. It is separate from the discovery
// ledger: it describes the life of the population, not mathematical claims.
type Event struct {
	Tick       uint64            `json:"tick"`
	Kind       string            `json:"kind"`
	Organism   uint64            `json:"organism"`
	Parent     uint64            `json:"parent,omitempty"`
	Founder    uint64            `json:"founder"`
	Generation uint64            `json:"generation"`
	GenomeHash string            `json:"genome_hash,omitempty"`
	Slot       int               `json:"slot"`
	Energy     int64             `json:"energy"`
	Age        uint64            `json:"age,omitempty"`
	Cause      string            `json:"cause,omitempty"`
	Mutations  []genome.Mutation `json:"mutations,omitempty"`
	// ModuleMutations and Attempts describe a format 2 birth: the mutations
	// and the number of mutation attempts (also of a failed birth).
	ModuleMutations []dsl.Mutation `json:"module_mutations,omitempty"`
	Attempts        int            `json:"attempts,omitempty"`
	Record          *RecordRef     `json:"record,omitempty"`
	Number          string         `json:"number,omitempty"` // decimal, for EventCandidate
	Life            *Life          `json:"life,omitempty"`   // summary of the life, for EventDeath
	Task            *TaskRef       `json:"task,omitempty"`   // for EventReward, EventLevel and EventCertificate
	Reward          int64          `json:"reward,omitempty"` // for EventReward

	// Genome is the new organism's genome in found, immigrate and birth
	// events, for genome archives. It is not written to the event log.
	Genome genome.Genome `json:"-"`
}

// TaskRef describes a task instance and an answer (decimal numbers).
type TaskRef struct {
	Family string   `json:"family"`
	Level  int      `json:"level"`
	Params []string `json:"params,omitempty"`
	Answer []string `json:"answer,omitempty"`
}

// Life summarizes the life of a dead organism (ARCH 17.1, item 3).
type Life struct {
	Born      uint64 `json:"born"`
	Records   int    `json:"records"`
	Submitted uint64 `json:"submitted"`
	Earned    int64  `json:"earned"`
	Children  uint64 `json:"children"`
}

// RecordRef points to a discovery ledger record.
type RecordRef struct {
	Seq    uint64        `json:"seq"`
	Metric ledger.Metric `json:"metric"`
	Start  string        `json:"start"`
	Value  string        `json:"value"`
}

func recordEvent(tick uint64, o *Organism, r ledger.Record) Event {
	return Event{Tick: tick, Kind: EventRecord, Organism: o.ID, Parent: o.Parent, Founder: o.Founder,
		Generation: o.Generation, GenomeHash: o.GenomeHash, Slot: o.Slot, Energy: o.Energy,
		Record: &RecordRef{Seq: r.Seq, Metric: r.Metric, Start: r.Start, Value: r.Value}}
}

// EventSink receives world events in order.
type EventSink interface {
	Emit(Event) error
}

// JSONLSink writes one JSON object per line.
type JSONLSink struct{ enc *json.Encoder }

// NewJSONLSink returns a sink writing to w.
func NewJSONLSink(w io.Writer) *JSONLSink { return &JSONLSink{enc: json.NewEncoder(w)} }

// Emit writes e as one line.
func (s *JSONLSink) Emit(e Event) error { return s.enc.Encode(e) }

type discard struct{}

func (discard) Emit(Event) error { return nil }
