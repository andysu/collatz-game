package runner

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/knowledge"
	"github.com/andysu/collatz-game/ledger"
)

// KnowledgeFile is the archive of results of a run (docs/ARCH.md 30, 31).
const KnowledgeFile = "knowledge.jsonl"

// The verifiers of the first versions written by the world.
const (
	verifierEvaluator = "evaluator/1"        // records: recomputed by the evaluator before the ledger takes them
	verifierP1        = "tasks.P1/1"         // certificates: the P1 checker
	verifierBudget    = "evaluator.budget/1" // candidates: no descent within the evaluator budget
)

// knowledgeLog writes the results among the world events to knowledge.jsonl:
// records and certificates as computationally tested, candidates as
// observations.
type knowledgeLog struct {
	w      *knowledge.Writer
	budget uint64
}

func (k knowledgeLog) Emit(e ecosystem.Event) error {
	ent := knowledge.Entry{Source: knowledge.Source{Tick: e.Tick, Organism: e.Organism, GenomeHash: e.GenomeHash, Generation: e.Generation}}
	switch {
	case e.Kind == ecosystem.EventRecord && e.Record != nil:
		seq := e.Record.Seq
		ent.Kind, ent.Status, ent.Verifier = knowledge.KindRecord, knowledge.Tested, verifierEvaluator
		ent.Claim = knowledge.Claim{LedgerSeq: &seq, Metric: string(e.Record.Metric), Number: e.Record.Start, Value: e.Record.Value}
	case e.Kind == ecosystem.EventCertificate && e.Task != nil && len(e.Task.Answer) == 5:
		j, err := strconv.Atoi(e.Task.Answer[2])
		if err != nil {
			return fmt.Errorf("runner: certificate depth %q", e.Task.Answer[2])
		}
		ent.Kind, ent.Status, ent.Verifier = knowledge.KindCertificate, knowledge.Tested, verifierP1
		ent.Claim = knowledge.Claim{Class: e.Task.Answer[0], Depth: j, Vector: e.Task.Answer[3], Threshold: e.Task.Answer[4]}
	case e.Kind == ecosystem.EventCandidate:
		ent.Kind, ent.Status, ent.Verifier = knowledge.KindCandidate, knowledge.Observation, verifierBudget
		ent.Claim = knowledge.Claim{Number: e.Number, Budget: k.budget}
	default:
		return nil
	}
	_, err := k.w.Append(ent)
	return err
}

// checkKnowledgeTail allows knowledge.jsonl to be longer than at the
// snapshot only by versions written by cal -verify after it: the world
// writes only first versions.
func checkKnowledgeTail(entries []knowledge.Entry, ends []int64, size, want int64) error {
	if size == want {
		return nil
	}
	stale := fmt.Errorf("%w: %s has %d bytes, the snapshot expects %d; continue from a snapshot in a new branch",
		ErrSnapshot, KnowledgeFile, size, want)
	if size < want {
		return stale
	}
	boundary := want == 0 // the snapshot size must end an entry
	for i, e := range entries {
		switch {
		case ends[i] == want:
			boundary = true
		case ends[i] > want && (!boundary || e.Version == 1):
			return stale
		}
	}
	if !boundary {
		return stale
	}
	return nil
}

// VerifyOptions set an independent check of the results of a run.
type VerifyOptions struct {
	Recheck uint64           // a candidate is rechecked with Recheck times its budget; 0 means knowledge.DefaultRecheck
	Now     func() time.Time // time of the new versions; time.Now if nil
}

// VerifySummary counts what Verify did.
type VerifySummary struct {
	Results    int `json:"results"`    // results in the archive
	Checked    int `json:"checked"`    // results checked now
	Reproduced int `json:"reproduced"` // of them confirmed
	Rejected   int `json:"rejected"`   // of them not confirmed
	Skipped    int `json:"skipped"`    // beyond the limits of the check (knowledge.ErrLimit); left unchecked
}

var (
	// ErrRunning is returned by Verify for a run whose status is running: it
	// may be writing its archive, or it crashed and must be resumed first.
	ErrRunning = errors.New("runner: the run is running (or crashed: resume it first)")
	// ErrBusy is returned when another process writes the knowledge archive.
	ErrBusy = errors.New("runner: the knowledge archive is in use by another process")
	// ErrKnowledge is returned by Verify for a run without a readable archive
	// or discovery ledger.
	ErrKnowledge = errors.New("runner: cannot verify")
)

// Verify checks again every result of the run in dir that only the world
// has checked (docs/ARCH.md 31): a record is recomputed from its ledger
// line, a certificate is rederived and the numbers below its threshold are
// run directly, a candidate is run with a larger budget. Each check appends
// a new version of the result, independently_reproduced or rejected, to
// knowledge.jsonl. Results checked before are skipped. Cancelling ctx stops
// between results; the versions written stay.
func Verify(ctx context.Context, dir string, opt VerifyOptions) (VerifySummary, error) {
	var sum VerifySummary
	st, err := ReadStatus(dir)
	if err != nil {
		return sum, err
	}
	if st.Status == StatusRunning {
		return sum, ErrRunning
	}
	path := filepath.Join(dir, KnowledgeFile)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return sum, fmt.Errorf("%w: %w", ErrKnowledge, err)
	}
	defer f.Close()
	if err := lockFile(f); err != nil {
		return sum, err
	}
	entries, ends, err := knowledge.ReadFile(path) // under the lock: nobody appends meanwhile
	if err != nil {
		return sum, fmt.Errorf("%w: %s: %w", ErrKnowledge, KnowledgeFile, err)
	}
	lf, err := os.Open(filepath.Join(dir, "ledger.jsonl"))
	if err != nil {
		return sum, fmt.Errorf("%w: %w", ErrKnowledge, err)
	}
	records, err := ledger.ReadAll(lf)
	lf.Close()
	if err != nil {
		return sum, fmt.Errorf("%w: ledger.jsonl: %w", ErrKnowledge, err)
	}
	recheck := opt.Recheck
	if recheck == 0 {
		recheck = knowledge.DefaultRecheck
	}
	now := time.Now
	if opt.Now != nil {
		now = opt.Now
	}
	size := int64(0)
	if n := len(ends); n > 0 {
		size = ends[n-1]
	}
	w := knowledge.NewWriter(f, entries)
	latest := knowledge.Latest(entries)
	sum.Results = len(latest)
	var runErr error
	for _, e := range latest {
		if e.Status != knowledge.Observation && e.Status != knowledge.Tested {
			continue
		}
		if runErr = ctx.Err(); runErr != nil {
			break
		}
		next := knowledge.Next(e)
		next.Verifier, next.VerifiedAt, next.Status = knowledge.VerifierName, now(), knowledge.Reproduced
		var bad error
		switch e.Kind {
		case knowledge.KindRecord:
			if seq := e.Claim.LedgerSeq; seq == nil || *seq >= uint64(len(records)) {
				bad = errors.New("no such ledger record")
			} else {
				bad = knowledge.CheckRecord(e.Claim, records[*seq])
			}
		case knowledge.KindCertificate:
			bad = knowledge.CheckCertificate(e.Claim)
		case knowledge.KindCandidate:
			budget := e.Claim.Budget * recheck
			if e.Claim.Budget != 0 && budget/e.Claim.Budget != recheck {
				budget = ^uint64(0)
			}
			step, descended, err := knowledge.CheckCandidate(e.Claim, budget)
			switch {
			case err != nil:
				bad = err
			case descended && step <= e.Claim.Budget:
				bad = fmt.Errorf("descends at step %d, within its budget %d: the observation was wrong", step, e.Claim.Budget)
			case descended:
				bad = fmt.Errorf("descends at step %d (budget %d): not a counterexample", step, e.Claim.Budget)
			default:
				next.Note = fmt.Sprintf("no descent within %d steps", budget)
			}
		}
		if errors.Is(bad, knowledge.ErrLimit) {
			sum.Skipped++
			continue
		}
		if bad != nil {
			next.Status, next.Note = knowledge.Rejected, bad.Error()
			sum.Rejected++
		} else {
			sum.Reproduced++
		}
		sum.Checked++
		if _, runErr = w.Append(next); runErr != nil {
			f.Truncate(size) // drop a partly written line: the archive stays readable
			break
		}
		st, err := f.Stat()
		if err != nil {
			runErr = fmt.Errorf("runner: %w", err)
			break
		}
		size = st.Size()
	}
	if err := f.Sync(); err != nil && runErr == nil {
		runErr = fmt.Errorf("runner: %w", err)
	}
	return sum, runErr
}
