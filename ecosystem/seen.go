package ecosystem

import (
	"hash/fnv"
	"math/big"
)

// seenSet remembers the most recent distinct numbers submitted in the world,
// so that a repeated number is not counted as new. It holds at most capacity
// numbers and forgets the oldest first, so its memory is bounded and its
// contents depend only on the order of submissions (deterministic).
//
// Numbers are stored as 64-bit FNV-1a hashes of their bytes. A new number
// whose hash matches one of the k remembered hashes is wrongly counted as
// seen; over a run with N new numbers this happens with probability about
// N·k/2^64 (about 6·10^-5 for k = 2^20, N = 2^30). A number forgotten after
// eviction counts as new again, so a candidate may be reported more than
// once in a long run.
type seenSet struct {
	keys   map[uint64]struct{}
	ring   []uint64 // insertion order; next is the oldest slot once full
	next   int
	digest uint64 // running hash of all insertions, for StateHash
}

func newSeenSet(capacity int) *seenSet {
	return &seenSet{keys: make(map[uint64]struct{}), ring: make([]uint64, 0, capacity), digest: 14695981039346656037}
}

func seenKey(n *big.Int) uint64 {
	h := fnv.New64a()
	h.Write(n.Bytes())
	return h.Sum64()
}

// add records n and reports whether it was not in the set.
func (s *seenSet) add(n *big.Int) bool {
	k := seenKey(n)
	if _, ok := s.keys[k]; ok {
		return false
	}
	if len(s.ring) < cap(s.ring) {
		s.ring = append(s.ring, k)
	} else {
		delete(s.keys, s.ring[s.next])
		s.ring[s.next] = k
		s.next = (s.next + 1) % len(s.ring)
	}
	s.keys[k] = struct{}{}
	s.digest = (s.digest ^ k) * 1099511628211
	return true
}
