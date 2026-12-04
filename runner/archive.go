package runner

import (
	"bufio"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/andysu/collatz-game/archive"
	"github.com/andysu/collatz-game/ecosystem"
	"github.com/andysu/collatz-game/genome"
	"github.com/andysu/collatz-game/measure"
	"github.com/andysu/collatz-game/tasks"
)

// ArchiveFile is the archive of algorithms of a run (package archive).
const ArchiveFile = "archive.jsonl"

// ArchiveConfig sets the archive of algorithms.
type ArchiveConfig struct {
	FamilySize int `json:"family_size"` // archive a founder when its family reaches this many living organisms; 0 never
}

// DefaultArchive is the default archive configuration.
var DefaultArchive = ArchiveConfig{FamilySize: 32}

// orgInfo is what the archive keeps of a living organism or a founder.
type orgInfo struct {
	hash       string
	parent     uint64
	parentHash string
	founder    uint64
	generation uint64
	born       uint64
	gen        genome.Genome // its own genome: in format 2 genomes of one hash may differ in provenance
}

// genomeRef is a genome of living organisms or founders, with its probe.
type genomeRef struct {
	gen  genome.Genome
	desc archive.Descriptor
	cell archive.Cell
	refs int
}

// archiver writes archive.jsonl from the world events (docs/ARCH.md 28.3,
// item 8.11.3). Its state is derived from the run files, so a resumed run
// continues it exactly (load).
type archiver struct {
	enc        *json.Encoder
	world      ecosystem.Config
	familySize int

	next     uint64
	archived map[string]archive.Cell    // archived genomes
	top      map[archive.Cell]string    // the archived genome of each cell with the highest quality
	quality  map[string]archive.Quality // of every genome with a paid answer or a record
	genomes  map[string]*genomeRef      // genomes of living organisms and founders
	living   map[uint64]orgInfo         // living organisms
	founders map[uint64]orgInfo         // founders with their genomes kept
	family   map[uint64]int             // living organisms per founder
}

func newArchiver(w io.Writer, world ecosystem.Config, a ArchiveConfig) *archiver {
	return &archiver{enc: json.NewEncoder(w), world: world, familySize: a.FamilySize,
		archived: map[string]archive.Cell{}, top: map[archive.Cell]string{}, quality: map[string]archive.Quality{},
		genomes: map[string]*genomeRef{}, living: map[uint64]orgInfo{}, founders: map[uint64]orgInfo{}, family: map[uint64]int{}}
}

// hold keeps a genome; the first time it is probed.
func (a *archiver) hold(hash string, gen genome.Genome) *genomeRef {
	g := a.genomes[hash]
	if g == nil {
		g = &genomeRef{gen: gen}
		g.desc = archive.Describe(measure.Probe(a.world, gen, hash, a.world.Seed))
		g.cell = archive.CellOf(g.desc)
		a.genomes[hash] = g
	}
	g.refs++
	return g
}

func (a *archiver) release(hash string) {
	if g := a.genomes[hash]; g != nil {
		if g.refs--; g.refs <= 0 {
			delete(a.genomes, hash)
		}
	}
}

func (a *archiver) Emit(e ecosystem.Event) error {
	switch e.Kind {
	case ecosystem.EventFound, ecosystem.EventImmigrate:
		info := orgInfo{hash: e.GenomeHash, founder: e.Organism, born: e.Tick, gen: e.Genome}
		a.living[e.Organism], a.founders[e.Organism] = info, info
		a.hold(e.GenomeHash, e.Genome)
		a.hold(e.GenomeHash, e.Genome) // once for the founder record
		a.family[e.Organism]++
		if err := a.check(e.Tick, e.Organism, ""); err != nil {
			return err
		}
		return a.grown(e.Tick, e.Organism)
	case ecosystem.EventBirth:
		a.living[e.Organism] = orgInfo{hash: e.GenomeHash, parent: e.Parent, parentHash: a.living[e.Parent].hash,
			founder: e.Founder, generation: e.Generation, born: e.Tick, gen: e.Genome}
		a.hold(e.GenomeHash, e.Genome)
		a.family[e.Founder]++
		if err := a.check(e.Tick, e.Organism, ""); err != nil {
			return err
		}
		return a.grown(e.Tick, e.Founder)
	case ecosystem.EventDeath:
		info, ok := a.living[e.Organism]
		if !ok {
			return nil
		}
		delete(a.living, e.Organism)
		a.release(info.hash)
		if a.family[info.founder]--; a.family[info.founder] <= 0 {
			delete(a.family, info.founder)
			if f, ok := a.founders[info.founder]; ok {
				delete(a.founders, info.founder) // no family left to grow
				a.release(f.hash)
			}
		}
	case ecosystem.EventReward:
		family := ""
		if e.Task != nil {
			family = e.Task.Family
		}
		a.paid(e.GenomeHash, family, e.Reward)
		return a.check(e.Tick, e.Organism, "")
	case ecosystem.EventRecord:
		a.recorded(e.GenomeHash)
		return a.check(e.Tick, e.Organism, archive.ReasonRecord)
	case ecosystem.EventCertificate:
		return a.check(e.Tick, e.Organism, archive.ReasonCertificate)
	}
	return nil
}

func (a *archiver) isArchived(hash string) bool { _, ok := a.archived[hash]; return ok }

// grown archives a founder whose family has reached the family size.
func (a *archiver) grown(tick, founder uint64) error {
	if a.familySize <= 0 || a.family[founder] < a.familySize {
		return nil
	}
	if f, ok := a.founders[founder]; ok && !a.isArchived(f.hash) {
		return a.write(tick, founder, f, archive.ReasonFamily)
	}
	return nil
}

// paid counts a paid answer of a genome. Income is the energy from the task
// pool: the fixed payments of discovery families (P1 certificates) are left
// out of it.
func (a *archiver) paid(hash, family string, reward int64) {
	q := a.quality[hash]
	q.Correct++
	if !discovery(family) {
		q.Income += reward
	}
	a.raise(hash, q)
}

func (a *archiver) recorded(hash string) {
	q := a.quality[hash]
	q.Records++
	a.raise(hash, q)
}

// raise sets the quality of a genome, which never decreases, and keeps the
// highest quality of its cell if it is archived.
func (a *archiver) raise(hash string, q archive.Quality) {
	a.quality[hash] = q
	if c, ok := a.archived[hash]; ok && q.Compare(a.quality[a.top[c]]) > 0 {
		a.top[c] = hash
	}
}

// discovery reports whether the family named name is a discovery family.
func discovery(name string) bool {
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		if tasks.Name(id) == name {
			f, err := tasks.Lookup(id)
			return err == nil && f.Discovery
		}
	}
	return false
}

// check archives the genome of a living organism for reason, or if it is
// the first of its cell or better than every archived genome of its cell.
func (a *archiver) check(tick, organism uint64, reason string) error {
	info, ok := a.living[organism]
	if !ok || a.isArchived(info.hash) {
		return nil
	}
	if reason == "" {
		g := a.genomes[info.hash]
		switch best, ok := a.top[g.cell]; {
		case !ok:
			reason = archive.ReasonNewCell
		case a.quality[info.hash].Compare(a.quality[best]) > 0:
			reason = archive.ReasonQuality
		default:
			return nil
		}
	}
	return a.write(tick, organism, info, reason)
}

func (a *archiver) write(tick, organism uint64, info orgInfo, reason string) error {
	g := a.genomes[info.hash]
	if g == nil {
		return fmt.Errorf("runner: archive: genome %s of organism %d is unknown", info.hash, organism)
	}
	e := archive.Entry{Seq: a.next, Tick: tick, Reason: reason, Hash: info.hash,
		Code: hex.EncodeToString(info.gen.Encode()), Organism: organism, Parent: info.parent,
		ParentHash: info.parentHash, Founder: info.founder, Generation: info.generation, Born: info.born,
		Descriptor: g.desc, Cell: g.cell, Quality: a.quality[info.hash]}
	if err := a.enc.Encode(e); err != nil {
		return err
	}
	a.next++
	a.setArchived(info.hash, g.cell)
	return nil
}

// setArchived marks a genome archived in cell c.
func (a *archiver) setArchived(hash string, c archive.Cell) {
	a.archived[hash] = c
	if best, ok := a.top[c]; !ok || a.quality[hash].Compare(a.quality[best]) > 0 {
		a.top[c] = hash
	}
}

// load rebuilds the state of a run continued from a snapshot: the archive
// file, the qualities from rewards.jsonl and the record events, and the
// living organisms and their founders from the world and the event log. The
// files must be exactly as at the snapshot.
func (a *archiver) load(dir string, w *ecosystem.World) error {
	entries, err := archive.ReadFile(filepath.Join(dir, ArchiveFile))
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrSnapshot, ArchiveFile, err)
	}
	a.next = uint64(len(entries))

	err = eachLine(filepath.Join(dir, "rewards.jsonl"), func(b []byte) error {
		var r Reward
		if err := json.Unmarshal(b, &r); err != nil {
			return err
		}
		a.paid(r.GenomeHash, r.Family, r.Reward)
		return nil
	})
	if err != nil {
		return err
	}

	// Living organisms; the hashes of dead parents and of founders come from
	// the event log.
	need := map[uint64]string{}
	for _, o := range w.Organisms() {
		a.living[o.ID] = orgInfo{hash: o.GenomeHash, parent: o.Parent, founder: o.Founder, generation: o.Generation, born: o.Born, gen: o.Genome}
		a.hold(o.GenomeHash, o.Genome)
		a.family[o.Founder]++
	}
	for id, info := range a.living {
		if p, ok := a.living[info.parent]; ok {
			info.parentHash = p.hash
			a.living[id] = info
		} else if info.parent != 0 {
			need[info.parent] = ""
		}
	}
	born := map[uint64]uint64{}
	for f := range a.family {
		need[f] = ""
	}
	err = eachLine(filepath.Join(dir, "events.jsonl"), func(b []byte) error {
		var e ecosystem.Event
		if err := json.Unmarshal(b, &e); err != nil {
			return err
		}
		switch e.Kind {
		case ecosystem.EventRecord:
			a.recorded(e.GenomeHash)
		case ecosystem.EventFound, ecosystem.EventImmigrate, ecosystem.EventBirth:
			if _, ok := need[e.Organism]; ok {
				need[e.Organism] = e.GenomeHash
				born[e.Organism] = e.Tick
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	// The archived genomes, after the qualities: the highest of each cell.
	for _, e := range entries {
		a.setArchived(e.Hash, e.Cell)
	}
	for id, info := range a.living {
		if info.parent != 0 && info.parentHash == "" {
			info.parentHash = need[info.parent]
			a.living[id] = info
		}
	}
	// The founders' genomes: of a living founder from the world, else from
	// genomes.jsonl. A founder's genome is the first of its hash there: its
	// module ids are new at its founding, so only its descendants can share
	// the hash.
	codes := map[string]*genome.Genome{}
	for f := range a.family {
		if o, ok := a.living[f]; ok {
			codes[o.hash] = &o.gen
		} else {
			codes[need[f]] = nil
		}
	}
	err = eachLine(filepath.Join(dir, "genomes.jsonl"), func(b []byte) error {
		var g GenomeEntry
		if err := json.Unmarshal(b, &g); err != nil {
			return err
		}
		if c, ok := codes[g.Hash]; ok && c == nil {
			raw, err := hex.DecodeString(g.Code)
			if err != nil {
				return err
			}
			gen, err := genome.Decode(raw)
			if err != nil {
				return err
			}
			codes[g.Hash] = &gen
		}
		return nil
	})
	if err != nil {
		return err
	}
	for f := range a.family {
		hash := need[f]
		if hash == "" || codes[hash] == nil {
			return fmt.Errorf("%w: the genome of founder %d is not in the run files", ErrSnapshot, f)
		}
		a.founders[f] = orgInfo{hash: hash, founder: f, born: born[f], gen: *codes[hash]}
		a.hold(hash, *codes[hash])
	}
	return nil
}

// eachLine calls fn for every line of the file at path.
func eachLine(path string, fn func([]byte) error) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("runner: %w", err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<26)
	for n := 1; sc.Scan(); n++ {
		if err := fn(sc.Bytes()); err != nil {
			return fmt.Errorf("%w: %s line %d: %w", ErrSnapshot, filepath.Base(path), n, err)
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("runner: %s: %w", filepath.Base(path), err)
	}
	return nil
}

// ReadArchiveFile reads archive.jsonl of the run in dir. An unfinished last
// line (a run writing it) is left out; any other invalid line is an error
// wrapping archive.ErrInvalid.
func ReadArchiveFile(dir string) ([]archive.Entry, error) {
	entries, err := archive.ReadFile(filepath.Join(dir, ArchiveFile))
	if errors.Is(err, archive.ErrUnfinished) {
		return entries, nil
	}
	if err != nil {
		return nil, fmt.Errorf("runner: %s: %w", ArchiveFile, err)
	}
	return entries, nil
}
