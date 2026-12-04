// Package dsl is genome v2 (docs/ARCH.md 11.6, item 8.12.2): a small typed
// language of modules over the types Int, Bool, Vec and Unit, with a
// canonical binary form for hashes and logs, a text S-form for people and a
// compiler into the format 2 bytecode of package vm.
//
// A genome is a graph of modules. A module is a function with up to four
// typed parameters and up to four results; its body is an expression tree.
// Local variables are numbered slots: the parameters are slots 0…P−1 and
// every let binds the next free slots, so a mutation cannot refer to a
// variable that does not exist without the checker noticing. The semantics
// is total: division by zero gives 0, an index out of range gives 0 or
// changes nothing; a run stops only on its resources (fuel, number size,
// call depth, heap).
package dsl

import (
	"fmt"
	"strings"
)

// Kind is a base type.
type Kind uint8

const (
	Int  Kind = iota + 1 // arbitrary-precision integer
	Bool                 // 0 or 1
	Vec                  // bounded array of Int
)

func (k Kind) String() string {
	switch k {
	case Int:
		return "Int"
	case Bool:
		return "Bool"
	case Vec:
		return "Vec"
	}
	return fmt.Sprintf("Kind(%d)", uint8(k))
}

// Type is the type of an expression: Unit (no value), one base type, or a
// tuple of 2…MaxResults base types (the results of a module).
type Type struct {
	k [MaxResults]Kind
	n uint8
}

// Unit is the type of an expression without a value.
var Unit = Type{}

// T returns the type of the given base types: Unit for none.
func T(ks ...Kind) Type {
	var t Type
	for i, k := range ks {
		if i < MaxResults {
			t.k[i] = k
		}
	}
	t.n = uint8(min(len(ks), MaxResults))
	return t
}

// Len is the number of values: 0 for Unit, 1 for a base type.
func (t Type) Len() int { return int(t.n) }

// At returns the base type of value i.
func (t Type) At(i int) Kind { return t.k[i] }

// Kinds returns the base types.
func (t Type) Kinds() []Kind { return append([]Kind(nil), t.k[:t.n]...) }

// Is reports whether t is the single base type k.
func (t Type) Is(k Kind) bool { return t.n == 1 && t.k[0] == k }

func (t Type) String() string {
	switch t.n {
	case 0:
		return "Unit"
	case 1:
		return t.k[0].String()
	}
	parts := make([]string, t.n)
	for i := range parts {
		parts[i] = t.k[i].String()
	}
	return "(" + strings.Join(parts, " ") + ")"
}

// Limits of genome v2 (docs/ARCH.md 11.7, item 4).
const (
	MaxParams  = 4    // parameters of a module
	MaxResults = 4    // results of a module
	MaxSlots   = 16   // slots in scope: parameters and let bindings
	MaxModules = 16   // modules of a genome
	MaxNodes   = 1024 // nodes of all module bodies of a genome
	MaxDepth   = 16   // depth of a module body; a leaf has depth 1
)

// Op is the kind of a node.
type Op uint8

// Nodes. The codes are part of the binary form and of every hash: a new
// node is added after Level, never between. Val holds the constant of IntConst and BoolConst, the slot of Var,
// Set, VSet and Push, and the module id of Call.
const (
	IntConst  Op = iota + 1 // Int constant Val
	BoolConst               // Bool constant Val (0 or 1)
	Skip                    // Unit: nothing
	Var                     // the value of slot Val
	Set                     // Unit: slot Val = kid 0
	Seq                     // kid 0 (Unit), then kid 1: the type of kid 1
	If                      // if kid 0 (Bool) then kid 1 else kid 2: kids 1 and 2 have the same type
	Let                     // bind the values of kid 0 to the next slots, then kid 1: the type of kid 1
	Repeat                  // Unit: kid 1 (Unit) kid 0 (Int) times; none if kid 0 ≤ 0
	While                   // Unit: kid 1 (Unit) while kid 0 (Bool)
	Call                    // call module Val with the kids as parameters: the results of the module
	Values                  // the tuple of the kids (2…MaxResults base values)
	VSet                    // Unit: slot Val (Vec)[kid 0] = kid 1; nothing out of range
	Push                    // Unit: append kid 0 to slot Val (Vec)
	firstPrim
)

// Primitives: fixed signatures (prims).
const (
	Add Op = iota + firstPrim
	Sub
	Mul
	Div // truncated; 0 if the divisor is 0
	Mod // Euclidean; 0 if the divisor is 0
	Shl
	Shr
	BAnd // bitwise on Int
	BOr
	BXor
	Popcount
	Bitlen
	V2
	Gcd
	Col // C(n), 0 if n ≤ 0
	Acc // T(n), 0 unless n is a positive odd number
	Rand
	Pow    // 0 for a negative exponent
	PowMod // b^e mod |m|; 0 if m = 0 or e < 0
	Lt
	Eq
	And // on Bool
	Or
	Not
	Len
	Get    // 0 out of range
	NewVec // the empty Vec
	Task   // task(family, level) → [status, p1, p2]
	Answer // answer(v) → result code; v[0…4] are the answer
	MemGet
	MemSet
	Submit
	Energy
	Level
	numOps
)

type prim struct {
	name string
	args []Kind
	res  Type
}

var prims = map[Op]prim{
	Add: {"add", []Kind{Int, Int}, T(Int)}, Sub: {"sub", []Kind{Int, Int}, T(Int)}, Mul: {"mul", []Kind{Int, Int}, T(Int)},
	Div: {"div", []Kind{Int, Int}, T(Int)}, Mod: {"mod", []Kind{Int, Int}, T(Int)},
	Shl: {"shl", []Kind{Int, Int}, T(Int)}, Shr: {"shr", []Kind{Int, Int}, T(Int)},
	BAnd: {"band", []Kind{Int, Int}, T(Int)}, BOr: {"bor", []Kind{Int, Int}, T(Int)}, BXor: {"bxor", []Kind{Int, Int}, T(Int)},
	Popcount: {"popcount", []Kind{Int}, T(Int)}, Bitlen: {"bitlen", []Kind{Int}, T(Int)}, V2: {"v2", []Kind{Int}, T(Int)},
	Gcd: {"gcd", []Kind{Int, Int}, T(Int)}, Col: {"C", []Kind{Int}, T(Int)}, Acc: {"T", []Kind{Int}, T(Int)},
	Rand: {"rand", []Kind{Int}, T(Int)}, Pow: {"pow", []Kind{Int, Int}, T(Int)}, PowMod: {"powmod", []Kind{Int, Int, Int}, T(Int)},
	Lt: {"lt", []Kind{Int, Int}, T(Bool)}, Eq: {"eq", []Kind{Int, Int}, T(Bool)},
	And: {"and", []Kind{Bool, Bool}, T(Bool)}, Or: {"or", []Kind{Bool, Bool}, T(Bool)}, Not: {"not", []Kind{Bool}, T(Bool)},
	Len: {"len", []Kind{Vec}, T(Int)}, Get: {"get", []Kind{Vec, Int}, T(Int)}, NewVec: {"vec", nil, T(Vec)},
	Task: {"task", []Kind{Int, Int}, T(Vec)}, Answer: {"answer", []Kind{Vec}, T(Int)},
	MemGet: {"mem_get", []Kind{Int}, T(Int)}, MemSet: {"mem_set", []Kind{Int, Int}, Unit},
	Submit: {"submit", []Kind{Int}, Unit}, Energy: {"energy", nil, T(Int)}, Level: {"level", []Kind{Int}, T(Int)},
}

var nodeNames = map[Op]string{
	Skip: "skip", Set: "set", Seq: "seq", If: "if", Let: "let", Repeat: "repeat", While: "while",
	Call: "call", Values: "values", VSet: "vset", Push: "push",
}

// Name returns the S-form name of an operation ("" for constants and Var).
func (o Op) Name() string {
	if p, ok := prims[o]; ok {
		return p.name
	}
	return nodeNames[o]
}

// Node is a node of a module body.
type Node struct {
	Op   Op
	Val  int64
	Kids []*Node
}

// Clone returns a deep copy.
func (n *Node) Clone() *Node {
	if n == nil {
		return nil
	}
	c := &Node{Op: n.Op, Val: n.Val}
	if len(n.Kids) > 0 {
		c.Kids = make([]*Node, len(n.Kids))
		for i, k := range n.Kids {
			c.Kids[i] = k.Clone()
		}
	}
	return c
}

// Size returns the number of nodes.
func (n *Node) Size() int {
	if n == nil {
		return 0
	}
	s := 1
	for _, k := range n.Kids {
		s += k.Size()
	}
	return s
}

// Depth returns the depth of the tree; a leaf has depth 1.
func (n *Node) Depth() int {
	if n == nil {
		return 0
	}
	d := 0
	for _, k := range n.Kids {
		d = max(d, k.Depth())
	}
	return d + 1
}

// Signature is the interface of a module.
type Signature struct {
	Params  []Kind
	Results Type
}

// Equal reports whether two signatures are the same.
func (s Signature) Equal(o Signature) bool {
	if len(s.Params) != len(o.Params) || s.Results != o.Results {
		return false
	}
	for i := range s.Params {
		if s.Params[i] != o.Params[i] {
			return false
		}
	}
	return true
}

// EntrySignature is the signature of the entry module: (age: Int) -> Unit.
var EntrySignature = Signature{Params: []Kind{Int}, Results: Unit}

// Provenance is the origin of a module (docs/ARCH.md 11.6, item 6).
type Provenance struct {
	Parent    string   // hash of the parent module; empty for a founder
	Mutations []string // the mutations that made this version
}

// Module is a function of a genome.
type Module struct {
	ID         uint64 // stable number from the world's counter
	Version    uint64 // +1 on every change of the body
	Sig        Signature
	Body       *Node
	Provenance Provenance
}

// Format is the genome format of package dsl.
const Format = 2

// VMVersion is the version of the vm instruction table the compiler emits.
const VMVersion = 1

// Genome is a genome v2: {format=2, vm_version, entry, modules[]}.
type Genome struct {
	VMVersion int
	Entry     uint64 // id of the entry module
	Modules   []Module
}

// Module returns the module with the given id.
func (g *Genome) Module(id uint64) (*Module, bool) {
	for i := range g.Modules {
		if g.Modules[i].ID == id {
			return &g.Modules[i], true
		}
	}
	return nil, false
}

// Clone returns a deep copy.
func (g Genome) Clone() Genome {
	c := Genome{VMVersion: g.VMVersion, Entry: g.Entry, Modules: make([]Module, len(g.Modules))}
	for i, m := range g.Modules {
		m.Sig.Params = append([]Kind(nil), m.Sig.Params...)
		m.Body = m.Body.Clone()
		m.Provenance.Mutations = append([]string(nil), m.Provenance.Mutations...)
		c.Modules[i] = m
	}
	return c
}

// Size returns the number of nodes of all module bodies: the length of the
// genome for its upkeep and copy price.
func (g Genome) Size() int {
	s := 0
	for _, m := range g.Modules {
		if m.Body != nil {
			s += m.Body.Size()
		}
	}
	return s
}
