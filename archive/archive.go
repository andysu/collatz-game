// Package archive is the archive of algorithms of a run (docs/ARCH.md 28.0
// item 6, 28.3; item 8.11.3): a MAP-Elites grid over a description of the
// behavior of genomes, for analysis only. It never returns a genome to the
// population.
//
// archive.jsonl holds one line per archived genome, written when the genome
// falls into an empty cell, beats the quality of its cell, sets a record,
// earns a certificate or founded a family that reached the configured size.
// A genome is archived at most once.
package archive

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"

	"github.com/andysu/collatz-game/measure"
	"github.com/andysu/collatz-game/tasks"
)

// Reasons of an entry.
const (
	ReasonNewCell     = "new_cell"    // the first genome of its cell
	ReasonQuality     = "quality"     // better than the best archived genome of its cell
	ReasonRecord      = "record"      // set a niche record
	ReasonCertificate = "certificate" // earned a P1 certificate
	ReasonFamily      = "family"      // founded a family that reached the family size
)

// Descriptor describes the behavior of a genome (measure.Probe).
type Descriptor struct {
	Family     string  `json:"family"` // the most requested family; empty without requests
	Level      int     `json:"level"`
	SubmitBits int     `json:"submit_bits"` // the largest bit length of a submitted number
	FuelShare  float64 `json:"fuel_share"`
	Length     int     `json:"length"`
}

// Describe turns a probe into a descriptor.
func Describe(b measure.Behavior) Descriptor {
	d := Descriptor{Level: b.Level, SubmitBits: b.SubmitBits, FuelShare: b.FuelShare, Length: b.Length}
	if b.Family != 0 {
		f, _ := tasks.Lookup(b.Family)
		d.Family = f.Name
	}
	return d
}

// Cell is a cell of the grid: family (0 none, else the task ID), level
// (0 none, 1..3, 4 for 4 and above), submission bits (0 none, 1 for ≤ 8,
// then one per doubling up to 8 for > 512), fuel quarter (0..3) and genome
// length (one per doubling, up to 8 for ≥ 128). The grid has
// 8·5·9·4·9 = 12,960 cells.
type Cell [5]int

// GridSize is the number of cells.
const GridSize = int(tasks.NumIDs) * 5 * 9 * 4 * 9

// CellOf returns the cell of a descriptor.
func CellOf(d Descriptor) Cell {
	var c Cell
	for id := tasks.ID(1); id < tasks.NumIDs; id++ {
		if f, err := tasks.Lookup(id); err == nil && f.Name == d.Family {
			c[0] = int(id)
		}
	}
	if c[0] != 0 {
		c[1] = min(max(d.Level, 1), 4)
	}
	if d.SubmitBits > 0 {
		c[2] = min(max(bits.Len(uint(d.SubmitBits-1))-2, 1), 8)
	}
	c[3] = min(max(int(d.FuelShare*4), 0), 3)
	c[4] = min(bits.Len(uint(max(d.Length, 0))), 8)
	return c
}

// Quality is what a genome achieved in the world, over all its organisms.
type Quality struct {
	Correct uint64 `json:"correct"` // paid task answers (pool shares and certificates)
	Income  int64  `json:"income"`  // energy from the task pool; the fixed payments of discovery families are not counted
	Records uint64 `json:"records"` // niche records
}

// Compare orders qualities by correct answers, then income, then records.
func (q Quality) Compare(o Quality) int {
	if c := cmp.Compare(q.Correct, o.Correct); c != 0 {
		return c
	}
	if c := cmp.Compare(q.Income, o.Income); c != 0 {
		return c
	}
	return cmp.Compare(q.Records, o.Records)
}

// Entry is one line of archive.jsonl.
type Entry struct {
	Seq        uint64     `json:"seq"`
	Tick       uint64     `json:"tick"` // when the genome was archived
	Reason     string     `json:"reason"`
	Hash       string     `json:"hash"`
	Code       string     `json:"code"` // hex of the canonical encoding (genome.Decode reads it)
	Organism   uint64     `json:"organism"`
	Parent     uint64     `json:"parent"`                // 0 for a founder
	ParentHash string     `json:"parent_hash,omitempty"` // empty for a founder
	Founder    uint64     `json:"founder"`
	Generation uint64     `json:"generation"`
	Born       uint64     `json:"born"` // tick of birth of Organism
	Descriptor Descriptor `json:"descriptor"`
	Cell       Cell       `json:"cell"`
	Quality    Quality    `json:"quality"` // at Tick
}

// ErrInvalid is returned for a line that cannot be read.
var ErrInvalid = errors.New("archive: invalid entry")

// ErrUnfinished is returned for a last line without its newline: a line
// being written by a running run, or cut by a crash. It wraps ErrInvalid.
var ErrUnfinished = fmt.Errorf("%w: unfinished last line", ErrInvalid)

// ReadAll reads archive entries; a missing trailing newline on the last line
// is an error, so that a line being written is not taken.
func ReadAll(r io.Reader) ([]Entry, error) {
	br := bufio.NewReader(r)
	var out []Entry
	for {
		line, err := br.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			if len(line) != 0 {
				return out, fmt.Errorf("%w %d", ErrUnfinished, len(out)+1)
			}
			return out, nil
		}
		if err != nil {
			return out, err
		}
		var e Entry
		if err := json.Unmarshal(line, &e); err != nil || e.Seq != uint64(len(out)) || e.Hash == "" {
			return out, fmt.Errorf("%w: line %d", ErrInvalid, len(out)+1)
		}
		out = append(out, e)
	}
}

// ReadFile reads the archive at path; a missing file is an empty archive.
func ReadFile(path string) ([]Entry, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return ReadAll(f)
}
