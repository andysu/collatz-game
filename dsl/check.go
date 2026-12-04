package dsl

import (
	"errors"
	"fmt"
	"strconv"
)

// ErrInvalid is returned for a genome that breaks a type rule or a limit.
var ErrInvalid = errors.New("dsl: invalid genome")

// Check verifies the genome: the format version, the limits, unique module
// ids, the entry module with EntrySignature and the types of every body.
// Genomes made by mutations are typed by construction; Check is the guard.
func Check(g Genome) error {
	if g.VMVersion != VMVersion {
		return fmt.Errorf("%w: vm version %d, want %d", ErrInvalid, g.VMVersion, VMVersion)
	}
	if len(g.Modules) == 0 || len(g.Modules) > MaxModules {
		return fmt.Errorf("%w: %d modules, want 1…%d", ErrInvalid, len(g.Modules), MaxModules)
	}
	ids := map[uint64]bool{}
	nodes := 0
	for _, m := range g.Modules {
		if ids[m.ID] {
			return fmt.Errorf("%w: module id %d repeated", ErrInvalid, m.ID)
		}
		ids[m.ID] = true
		if err := checkSig(m.Sig); err != nil {
			return fmt.Errorf("%w: module %d: %w", ErrInvalid, m.ID, err)
		}
		if m.Body == nil {
			return fmt.Errorf("%w: module %d has no body", ErrInvalid, m.ID)
		}
		if d := m.Body.Depth(); d > MaxDepth {
			return fmt.Errorf("%w: module %d has depth %d, more than %d", ErrInvalid, m.ID, d, MaxDepth)
		}
		nodes += m.Body.Size()
	}
	if nodes > MaxNodes {
		return fmt.Errorf("%w: %d nodes, more than %d", ErrInvalid, nodes, MaxNodes)
	}
	entry, ok := g.Module(g.Entry)
	if !ok {
		return fmt.Errorf("%w: no entry module %d", ErrInvalid, g.Entry)
	}
	if !entry.Sig.Equal(EntrySignature) {
		return fmt.Errorf("%w: entry module %d has signature %s, want %s", ErrInvalid, g.Entry, entry.Sig, EntrySignature)
	}
	for _, m := range g.Modules {
		c := checker{g: &g}
		t, err := c.typeOf(m.Body, m.Sig.Params, nil)
		if err != nil {
			return fmt.Errorf("%w: module %d: %w", ErrInvalid, m.ID, err)
		}
		if t != m.Sig.Results {
			return fmt.Errorf("%w: module %d: the body is %s, the results %s", ErrInvalid, m.ID, t, m.Sig.Results)
		}
	}
	return nil
}

func validKind(k Kind) bool { return k == Int || k == Bool || k == Vec }

func checkSig(s Signature) error {
	if len(s.Params) > MaxParams {
		return fmt.Errorf("%d parameters, more than %d", len(s.Params), MaxParams)
	}
	for _, k := range s.Params {
		if !validKind(k) {
			return fmt.Errorf("parameter of %s", k)
		}
	}
	if s.Results.Len() > MaxResults {
		return fmt.Errorf("%d results", s.Results.Len())
	}
	for i := range s.Results.Len() {
		if !validKind(s.Results.At(i)) {
			return fmt.Errorf("result of %s", s.Results.At(i))
		}
	}
	for i := s.Results.Len(); i < MaxResults; i++ {
		if s.Results.k[i] != 0 {
			return fmt.Errorf("a type with garbage beyond its length")
		}
	}
	return nil
}

func (s Signature) String() string {
	ps := "("
	for i, k := range s.Params {
		if i > 0 {
			ps += " "
		}
		ps += fmt.Sprintf("s%d:%s", i, k)
	}
	return ps + ") -> " + s.Results.String()
}

type checker struct{ g *Genome }

// nodePath is the path of a node for errors: kid indices from the root,
// rendered only when an error needs it.
type nodePath struct {
	up  *nodePath
	kid int
}

func (p *nodePath) String() string {
	if p == nil {
		return ""
	}
	return p.up.String() + strconv.Itoa(p.kid) + "."
}

// typeOf returns the type of n in a scope of slot kinds; path names the node
// for errors (nil for the root).
func (c checker) typeOf(n *Node, scope []Kind, path *nodePath) (Type, error) {
	if n == nil {
		return Type{}, fmt.Errorf("node %q: missing", path.String())
	}
	fail := func(format string, a ...any) (Type, error) {
		at := path.String()
		if at == "" {
			at = "root"
		}
		return Type{}, fmt.Errorf("node %s (%s): %s", at, opString(n.Op), fmt.Sprintf(format, a...))
	}
	kid := func(i int, sc []Kind) (Type, error) {
		return c.typeOf(n.Kids[i], sc, &nodePath{path, i})
	}
	want := func(nk int, val bool) error {
		if len(n.Kids) != nk {
			return fmt.Errorf("%d kids, want %d", len(n.Kids), nk)
		}
		if !val && n.Val != 0 {
			return fmt.Errorf("value %d where none is used", n.Val)
		}
		return nil
	}
	slot := func() (Kind, bool) {
		if n.Val < 0 || n.Val >= int64(len(scope)) {
			return 0, false
		}
		return scope[n.Val], true
	}
	// kids checks kids from..to-1 against base kinds.
	kids := func(from int, ks []Kind) error {
		for i, k := range ks {
			t, err := kid(from+i, scope)
			if err != nil {
				return err
			}
			if !t.Is(k) {
				return fmt.Errorf("kid %d is %s, want %s", from+i, t, k)
			}
		}
		return nil
	}

	switch n.Op {
	case IntConst:
		if err := want(0, true); err != nil {
			return fail("%v", err)
		}
		return T(Int), nil
	case BoolConst:
		if err := want(0, true); err != nil {
			return fail("%v", err)
		}
		if n.Val != 0 && n.Val != 1 {
			return fail("Bool %d", n.Val)
		}
		return T(Bool), nil
	case Skip:
		if err := want(0, false); err != nil {
			return fail("%v", err)
		}
		return Unit, nil
	case Var:
		if err := want(0, true); err != nil {
			return fail("%v", err)
		}
		k, ok := slot()
		if !ok {
			return fail("slot %d of %d", n.Val, len(scope))
		}
		return T(k), nil
	case Set:
		if err := want(1, true); err != nil {
			return fail("%v", err)
		}
		k, ok := slot()
		if !ok {
			return fail("slot %d of %d", n.Val, len(scope))
		}
		if err := kids(0, []Kind{k}); err != nil {
			return fail("%v", err)
		}
		return Unit, nil
	case Seq:
		if err := want(2, false); err != nil {
			return fail("%v", err)
		}
		t, err := kid(0, scope)
		if err != nil {
			return Type{}, err
		}
		if t != Unit {
			return fail("kid 0 is %s, want Unit", t)
		}
		return kid(1, scope)
	case If:
		if err := want(3, false); err != nil {
			return fail("%v", err)
		}
		if err := kids(0, []Kind{Bool}); err != nil {
			return fail("%v", err)
		}
		a, err := kid(1, scope)
		if err != nil {
			return Type{}, err
		}
		b, err := kid(2, scope)
		if err != nil {
			return Type{}, err
		}
		if a != b {
			return fail("branches of %s and %s", a, b)
		}
		return a, nil
	case Let:
		if err := want(2, false); err != nil {
			return fail("%v", err)
		}
		t, err := kid(0, scope)
		if err != nil {
			return Type{}, err
		}
		if t.Len() == 0 {
			return fail("binds Unit")
		}
		if len(scope)+t.Len() > MaxSlots {
			return fail("more than %d slots", MaxSlots)
		}
		inner := append(append(make([]Kind, 0, len(scope)+t.Len()), scope...), t.Kinds()...)
		return kid(1, inner)
	case Repeat, While:
		if err := want(2, false); err != nil {
			return fail("%v", err)
		}
		cond := Int
		if n.Op == While {
			cond = Bool
		}
		if err := kids(0, []Kind{cond}); err != nil {
			return fail("%v", err)
		}
		t, err := kid(1, scope)
		if err != nil {
			return Type{}, err
		}
		if t != Unit {
			return fail("body is %s, want Unit", t)
		}
		return Unit, nil
	case Call:
		if n.Val < 0 {
			return fail("module %d", n.Val)
		}
		m, ok := c.g.Module(uint64(n.Val))
		if !ok {
			return fail("no module %d", n.Val)
		}
		if len(n.Kids) != len(m.Sig.Params) {
			return fail("%d arguments, module %d takes %d", len(n.Kids), n.Val, len(m.Sig.Params))
		}
		if err := kids(0, m.Sig.Params); err != nil {
			return fail("%v", err)
		}
		return m.Sig.Results, nil
	case Values:
		if len(n.Kids) < 2 || len(n.Kids) > MaxResults || n.Val != 0 {
			return fail("%d values", len(n.Kids))
		}
		ks := make([]Kind, len(n.Kids))
		for i := range n.Kids {
			t, err := kid(i, scope)
			if err != nil {
				return Type{}, err
			}
			if t.Len() != 1 {
				return fail("value %d is %s", i, t)
			}
			ks[i] = t.At(0)
		}
		return T(ks...), nil
	case VSet, Push:
		args := []Kind{Int, Int}
		if n.Op == Push {
			args = []Kind{Int}
		}
		if err := want(len(args), true); err != nil {
			return fail("%v", err)
		}
		if k, ok := slot(); !ok || k != Vec {
			return fail("slot %d is not a Vec", n.Val)
		}
		if err := kids(0, args); err != nil {
			return fail("%v", err)
		}
		return Unit, nil
	}
	p, ok := prims[n.Op]
	if !ok {
		return fail("unknown operation")
	}
	if err := want(len(p.args), false); err != nil {
		return fail("%v", err)
	}
	if err := kids(0, p.args); err != nil {
		return fail("%v", err)
	}
	return p.res, nil
}

func opString(o Op) string {
	switch o {
	case IntConst:
		return "Int constant"
	case BoolConst:
		return "Bool constant"
	case Var:
		return "variable"
	}
	if s := o.Name(); s != "" {
		return s
	}
	return fmt.Sprintf("Op(%d)", uint8(o))
}
