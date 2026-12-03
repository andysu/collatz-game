package tasks

import (
	"crypto/sha256"
	"encoding/binary"
	"math/rand/v2"
)

// Measurement sets (docs/ARCH.md 22.7, item 7). Their instances come from
// their own random streams, apart from Stream, and the world never draws from
// them; they serve only to measure genomes. The same instance can still be
// issued in the world by chance where a level has few instances (C1/1 has 64
// starting numbers, R2/1 eight bases, a P1 instance names only the depth), so
// a set measures generalisation only at levels with many instances.
const (
	SetAnchor     = "anchor"     // fixed instances with known answers, the same in every world
	SetValidation = "validation" // instances drawn from the world seed
	SetHidden     = "hidden"     // instances drawn from a seed given only at measurement time
)

// Sets lists the measurement sets.
var Sets = []string{SetAnchor, SetValidation, SetHidden}

// Exact reports whether the answer of every instance of f is known when it
// is generated (the checker compares with it).
func (f Family) Exact() bool { return f.check == nil }

// InSet reports whether family f has instances in set: the anchor set holds
// only exact families, whose answers are known; the others hold all.
func InSet(set string, f Family) bool { return set != SetAnchor || f.Exact() }

// SetInstance returns instance number i of family f at level in set under
// seed. The anchor set ignores seed: its instances are fixed.
func SetInstance(set string, seed uint64, f Family, level int, i uint64) Instance {
	if set == SetAnchor {
		seed = 0
	}
	b := append([]byte("CALset1"), byte(len(set)))
	b = append(b, set...)
	for _, v := range []uint64{seed, uint64(f.ID), uint64(level), i} {
		b = binary.LittleEndian.AppendUint64(b, v)
	}
	h := sha256.Sum256(b)
	return f.Generate(level, rand.New(rand.NewPCG(binary.LittleEndian.Uint64(h[:8]), binary.LittleEndian.Uint64(h[8:16]))))
}
