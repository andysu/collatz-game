package dsl

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
)

// Bounds of the provenance in the binary form.
const (
	maxParentLen   = 128
	maxMutations   = 64
	maxMutationLen = 256
)

// usesVal reports whether a node of op encodes its Val.
func usesVal(o Op) bool {
	switch o {
	case IntConst, BoolConst, Var, Set, VSet, Push, Call:
		return true
	}
	return false
}

// arity returns the number of kids of op, or -1 if it is variable (Call,
// Values) and written before the kids, or -2 for an unknown op.
func arity(o Op) int {
	switch o {
	case IntConst, BoolConst, Skip, Var:
		return 0
	case Set, Push:
		return 1
	case Seq, Let, Repeat, While, VSet:
		return 2
	case If:
		return 3
	case Call, Values:
		return -1
	}
	if p, ok := prims[o]; ok {
		return len(p.args)
	}
	return -2
}

type writer struct{ bytes.Buffer }

func (w *writer) uvarint(x uint64) { w.Write(binary.AppendUvarint(nil, x)) }
func (w *writer) varint(x int64)   { w.Write(binary.AppendVarint(nil, x)) }
func (w *writer) str(s string)     { w.uvarint(uint64(len(s))); w.WriteString(s) }

func (w *writer) sig(s Signature) {
	w.uvarint(uint64(len(s.Params)))
	for _, k := range s.Params {
		w.WriteByte(byte(k))
	}
	w.uvarint(uint64(s.Results.Len()))
	for i := range s.Results.Len() {
		w.WriteByte(byte(s.Results.At(i)))
	}
}

// node writes n in prefix order: op, Val if used, the number of kids if
// variable, the kids.
func (w *writer) node(n *Node) {
	w.WriteByte(byte(n.Op))
	if usesVal(n.Op) {
		w.varint(n.Val)
	}
	if arity(n.Op) == -1 {
		w.uvarint(uint64(len(n.Kids)))
	}
	for _, k := range n.Kids {
		w.node(k)
	}
}

// Encode returns the canonical binary form of a genome: the format, the vm
// version, the entry and every module with its id, version, signature,
// body and provenance. The genome must satisfy Check.
func (g Genome) Encode() []byte {
	var w writer
	w.WriteByte(Format)
	w.uvarint(uint64(g.VMVersion))
	w.uvarint(g.Entry)
	w.uvarint(uint64(len(g.Modules)))
	for _, m := range g.Modules {
		w.uvarint(m.ID)
		w.uvarint(m.Version)
		w.sig(m.Sig)
		w.node(m.Body)
		w.str(m.Provenance.Parent)
		w.uvarint(uint64(len(m.Provenance.Mutations)))
		for _, s := range m.Provenance.Mutations {
			w.str(s)
		}
	}
	return w.Bytes()
}

// Hash returns the hex SHA-256 of the canonical form of the signature and
// the body (docs/ARCH.md 11.6, item 6).
func (m Module) Hash() string {
	var w writer
	w.sig(m.Sig)
	w.node(m.Body)
	sum := sha256.Sum256(w.Bytes())
	return hex.EncodeToString(sum[:])
}

// Hash returns the hex SHA-256 of what decides the behavior of a genome:
// the format, the vm version, the entry and the id, signature and body of
// every module. Versions and provenance are history and are left out, so
// equal programs reached by different paths have the same hash.
func (g Genome) Hash() string {
	var w writer
	w.WriteByte(Format)
	w.uvarint(uint64(g.VMVersion))
	w.uvarint(g.Entry)
	w.uvarint(uint64(len(g.Modules)))
	for _, m := range g.Modules {
		w.uvarint(m.ID)
		w.sig(m.Sig)
		w.node(m.Body)
	}
	sum := sha256.Sum256(w.Bytes())
	return hex.EncodeToString(sum[:])
}

type reader struct {
	b     []byte
	nodes int
	err   error
}

func (r *reader) fail(format string, a ...any) {
	if r.err == nil {
		r.err = fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
	}
}

func (r *reader) byte() byte {
	if r.err != nil || len(r.b) == 0 {
		r.fail("unexpected end")
		return 0
	}
	c := r.b[0]
	r.b = r.b[1:]
	return c
}

func (r *reader) uvarint(limit uint64) uint64 {
	if r.err != nil {
		return 0
	}
	x, n := binary.Uvarint(r.b)
	if n <= 0 {
		r.fail("bad varint")
		return 0
	}
	r.b = r.b[n:]
	if x > limit {
		r.fail("%d exceeds %d", x, limit)
		return 0
	}
	return x
}

func (r *reader) varint() int64 {
	if r.err != nil {
		return 0
	}
	x, n := binary.Varint(r.b)
	if n <= 0 {
		r.fail("bad varint")
		return 0
	}
	r.b = r.b[n:]
	return x
}

func (r *reader) str(limit int) string {
	n := int(r.uvarint(uint64(limit)))
	if r.err != nil || len(r.b) < n {
		r.fail("unexpected end")
		return ""
	}
	s := string(r.b[:n])
	r.b = r.b[n:]
	return s
}

func (r *reader) kinds(limit int) []Kind {
	n := int(r.uvarint(uint64(limit)))
	var ks []Kind
	for range n {
		ks = append(ks, Kind(r.byte()))
	}
	return ks
}

func (r *reader) node(depth int) *Node {
	if r.err != nil {
		return nil
	}
	if depth > MaxDepth {
		r.fail("deeper than %d", MaxDepth)
		return nil
	}
	if r.nodes++; r.nodes > MaxNodes {
		r.fail("more than %d nodes", MaxNodes)
		return nil
	}
	n := &Node{Op: Op(r.byte())}
	if usesVal(n.Op) {
		n.Val = r.varint()
	}
	k := arity(n.Op)
	switch k {
	case -2:
		r.fail("unknown operation %d", n.Op)
		return nil
	case -1:
		k = int(r.uvarint(MaxResults))
	}
	if k > 0 {
		n.Kids = make([]*Node, k)
		for i := range n.Kids {
			n.Kids[i] = r.node(depth + 1)
		}
	}
	return n
}

// Decode reads the canonical binary form and checks the genome. A form
// that is not the canonical encoding of what it decodes to is rejected, so
// a genome has exactly one encoding.
func Decode(data []byte) (Genome, error) {
	r := &reader{b: data}
	if f := r.byte(); r.err == nil && f != Format {
		return Genome{}, fmt.Errorf("%w: format %d, want %d", ErrInvalid, f, Format)
	}
	g := Genome{VMVersion: int(r.uvarint(1 << 16)), Entry: r.uvarint(^uint64(0))}
	nm := int(r.uvarint(MaxModules))
	for range nm {
		var m Module
		m.ID = r.uvarint(^uint64(0))
		m.Version = r.uvarint(^uint64(0))
		m.Sig.Params = r.kinds(MaxParams)
		m.Sig.Results = T(r.kinds(MaxResults)...)
		m.Body = r.node(1)
		m.Provenance.Parent = r.str(maxParentLen)
		nmut := int(r.uvarint(maxMutations))
		for range nmut {
			m.Provenance.Mutations = append(m.Provenance.Mutations, r.str(maxMutationLen))
		}
		g.Modules = append(g.Modules, m)
	}
	if r.err != nil {
		return Genome{}, r.err
	}
	if len(r.b) != 0 {
		return Genome{}, fmt.Errorf("%w: %d bytes after the genome", ErrInvalid, len(r.b))
	}
	if err := Check(g); err != nil {
		return Genome{}, err
	}
	if !bytes.Equal(g.Encode(), data) {
		return Genome{}, fmt.Errorf("%w: not the canonical encoding", ErrInvalid)
	}
	return g, nil
}
