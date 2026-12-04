package dsl

import (
	"fmt"
	"strconv"
	"strings"
)

// The S-form is the text of a genome for people, seeds and the observer
// (docs/ARCH.md 11.6, item 7):
//
//	(genome (vm 1) (entry m1)
//	  (def m1 (s0:Int) -> Unit (submit (call m2 s0)))
//	  (def m2 (s0:Int) -> Int (if (lt s0 2) 0 (add 1 (call m2 (T s0))))))
//
// Slots are written s0, s1, …: the parameters first, then every let names
// the slots it binds, (let s1 e body) or (let (s1 s2) e body). Constants are
// decimal Int values (int64) and true/false. The S-form holds what Hash
// covers: module versions and provenance are not part of it, and Parse
// gives every module version 1 and no provenance. A ";" starts a comment
// to the end of the line.

// String returns the S-form of a genome that satisfies Check.
func (g Genome) String() string {
	var b strings.Builder
	fmt.Fprintf(&b, "(genome (vm %d) (entry m%d)", g.VMVersion, g.Entry)
	for _, m := range g.Modules {
		b.WriteString("\n  ")
		b.WriteString(m.text(&g))
	}
	b.WriteString(")")
	return b.String()
}

// text returns the S-form of a module of g.
func (m Module) text(g *Genome) string {
	var b strings.Builder
	fmt.Fprintf(&b, "(def m%d %s ", m.ID, m.Sig)
	p := printer{g: g, b: &b}
	p.node(m.Body, m.Sig.Params)
	b.WriteString(")")
	return b.String()
}

type printer struct {
	g *Genome
	b *strings.Builder
}

func (p printer) node(n *Node, scope []Kind) {
	switch n.Op {
	case IntConst:
		p.b.WriteString(strconv.FormatInt(n.Val, 10))
		return
	case BoolConst:
		p.b.WriteString(strconv.FormatBool(n.Val == 1))
		return
	case Var:
		fmt.Fprintf(p.b, "s%d", n.Val)
		return
	}
	p.b.WriteString("(" + n.Op.Name())
	switch n.Op {
	case Set, VSet, Push:
		fmt.Fprintf(p.b, " s%d", n.Val)
	case Call:
		fmt.Fprintf(p.b, " m%d", n.Val)
	case Let:
		t, _ := checker{g: p.g}.typeOf(n.Kids[0], scope, nil)
		names := make([]string, t.Len())
		for i := range names {
			names[i] = fmt.Sprintf("s%d", len(scope)+i)
		}
		if len(names) == 1 {
			p.b.WriteString(" " + names[0])
		} else {
			p.b.WriteString(" (" + strings.Join(names, " ") + ")")
		}
		p.b.WriteString(" ")
		p.node(n.Kids[0], scope)
		p.b.WriteString(" ")
		p.node(n.Kids[1], append(append([]Kind(nil), scope...), t.Kinds()...))
		p.b.WriteString(")")
		return
	}
	for _, k := range n.Kids {
		p.b.WriteString(" ")
		p.node(k, scope)
	}
	p.b.WriteString(")")
}

// sx is a parsed S-expression: an atom or a list.
type sx struct {
	atom string
	list []sx
	leaf bool
	line int
}

func (s sx) String() string {
	if s.leaf {
		return s.atom
	}
	parts := make([]string, len(s.list))
	for i, x := range s.list {
		parts[i] = x.String()
	}
	return "(" + strings.Join(parts, " ") + ")"
}

func tokenize(text string) ([]string, []int) {
	var toks []string
	var lines []int
	line := 1
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case c == ';':
			for i < len(text) && text[i] != '\n' {
				i++
			}
		case c == '(' || c == ')':
			toks, lines = append(toks, string(c)), append(lines, line)
			i++
		default:
			j := i
			for j < len(text) && !strings.ContainsRune(" \t\r\n();", rune(text[j])) {
				j++
			}
			toks, lines = append(toks, text[i:j]), append(lines, line)
			i = j
		}
	}
	return toks, lines
}

// maxSxDepth bounds the nesting of the text, so that parsing cannot
// exhaust the stack.
const maxSxDepth = 2 * (MaxDepth + 8)

func readSx(toks []string, lines []int, pos *int, depth int) (sx, error) {
	if *pos >= len(toks) {
		return sx{}, fmt.Errorf("%w: unexpected end of text", ErrInvalid)
	}
	line := lines[*pos]
	t := toks[*pos]
	*pos++
	switch t {
	case ")":
		return sx{}, fmt.Errorf("%w: line %d: unexpected )", ErrInvalid, line)
	case "(":
		if depth > maxSxDepth {
			return sx{}, fmt.Errorf("%w: line %d: nested too deep", ErrInvalid, line)
		}
		s := sx{line: line}
		for {
			if *pos >= len(toks) {
				return sx{}, fmt.Errorf("%w: line %d: unclosed (", ErrInvalid, line)
			}
			if toks[*pos] == ")" {
				*pos++
				return s, nil
			}
			x, err := readSx(toks, lines, pos, depth+1)
			if err != nil {
				return sx{}, err
			}
			s.list = append(s.list, x)
		}
	}
	return sx{atom: t, leaf: true, line: line}, nil
}

// Parse reads the S-form of a genome and checks it.
func Parse(text string) (Genome, error) {
	toks, lines := tokenize(text)
	pos := 0
	top, err := readSx(toks, lines, &pos, 0)
	if err != nil {
		return Genome{}, err
	}
	if pos != len(toks) {
		return Genome{}, fmt.Errorf("%w: line %d: text after the genome", ErrInvalid, lines[pos])
	}
	if top.leaf || len(top.list) < 3 || !top.list[0].leaf || top.list[0].atom != "genome" {
		return Genome{}, fmt.Errorf("%w: want (genome (vm N) (entry mN) (def …)…)", ErrInvalid)
	}
	vm, err := keyword(top.list[1], "vm")
	if err != nil {
		return Genome{}, err
	}
	v, err := strconv.Atoi(vm)
	if err != nil {
		return Genome{}, fmt.Errorf("%w: line %d: vm version %q", ErrInvalid, top.list[1].line, vm)
	}
	en, err := keyword(top.list[2], "entry")
	if err != nil {
		return Genome{}, err
	}
	entry, ok := moduleID(en)
	if !ok {
		return Genome{}, fmt.Errorf("%w: line %d: entry %q", ErrInvalid, top.list[2].line, en)
	}
	g := Genome{VMVersion: v, Entry: entry}
	defs := top.list[3:]
	if len(defs) > MaxModules {
		return Genome{}, fmt.Errorf("%w: %d modules, more than %d", ErrInvalid, len(defs), MaxModules)
	}
	// Headers first: calls need the signatures of every module.
	for _, d := range defs {
		m, err := parseHeader(d)
		if err != nil {
			return Genome{}, err
		}
		g.Modules = append(g.Modules, m)
	}
	for i, d := range defs {
		p := parser{g: &g}
		body, err := p.node(d.list[len(d.list)-1], g.Modules[i].Sig.Params, 1)
		if err != nil {
			return Genome{}, fmt.Errorf("module m%d: %w", g.Modules[i].ID, err)
		}
		g.Modules[i].Body = body
	}
	if err := Check(g); err != nil {
		return Genome{}, err
	}
	return g, nil
}

func keyword(s sx, key string) (string, error) {
	if s.leaf || len(s.list) != 2 || !s.list[0].leaf || s.list[0].atom != key || !s.list[1].leaf {
		return "", fmt.Errorf("%w: line %d: want (%s …), got %s", ErrInvalid, s.line, key, s)
	}
	return s.list[1].atom, nil
}

func moduleID(a string) (uint64, bool) {
	if !strings.HasPrefix(a, "m") {
		return 0, false
	}
	id, err := strconv.ParseUint(a[1:], 10, 64)
	return id, err == nil && strconv.FormatUint(id, 10) == a[1:]
}

func slotName(a string) (int64, bool) {
	if !strings.HasPrefix(a, "s") {
		return 0, false
	}
	n, err := strconv.ParseInt(a[1:], 10, 64)
	return n, err == nil && n >= 0 && strconv.FormatInt(n, 10) == a[1:]
}

func parseKind(a string) (Kind, bool) {
	for _, k := range []Kind{Int, Bool, Vec} {
		if a == k.String() {
			return k, true
		}
	}
	return 0, false
}

// parseHeader reads (def mN (s0:K …) -> R body) without the body.
func parseHeader(d sx) (Module, error) {
	bad := func(what string) (Module, error) {
		return Module{}, fmt.Errorf("%w: line %d: %s in %s", ErrInvalid, d.line, what, d)
	}
	if d.leaf || len(d.list) != 6 || !d.list[0].leaf || d.list[0].atom != "def" || !d.list[1].leaf ||
		d.list[2].leaf || !d.list[3].leaf || d.list[3].atom != "->" {
		return bad("want (def mN (s0:Kind …) -> Results body)")
	}
	id, ok := moduleID(d.list[1].atom)
	if !ok {
		return bad("module name")
	}
	m := Module{ID: id, Version: 1}
	if len(d.list[2].list) > MaxParams {
		return bad("too many parameters")
	}
	for i, p := range d.list[2].list {
		name, kind, found := strings.Cut(p.atom, ":")
		k, ok := parseKind(kind)
		if s, okName := slotName(name); !p.leaf || !found || !ok || !okName || s != int64(i) {
			return bad(fmt.Sprintf("parameter %d", i))
		}
		m.Sig.Params = append(m.Sig.Params, k)
	}
	r := d.list[4]
	switch {
	case r.leaf && r.atom == "Unit":
	case r.leaf:
		k, ok := parseKind(r.atom)
		if !ok {
			return bad("results")
		}
		m.Sig.Results = T(k)
	default:
		if len(r.list) < 2 || len(r.list) > MaxResults {
			return bad("results")
		}
		var ks []Kind
		for _, x := range r.list {
			k, ok := parseKind(x.atom)
			if !x.leaf || !ok {
				return bad("results")
			}
			ks = append(ks, k)
		}
		m.Sig.Results = T(ks...)
	}
	return m, nil
}

type parser struct{ g *Genome }

var opsByName = func() map[string]Op {
	m := map[string]Op{}
	for o, p := range prims {
		m[p.name] = o
	}
	for o, s := range nodeNames {
		m[s] = o
	}
	return m
}()

func (p parser) node(s sx, scope []Kind, depth int) (*Node, error) {
	bad := func(what string) (*Node, error) {
		return nil, fmt.Errorf("%w: line %d: %s: %s", ErrInvalid, s.line, what, s)
	}
	if depth > MaxDepth {
		return bad(fmt.Sprintf("deeper than %d", MaxDepth))
	}
	if s.leaf {
		switch {
		case s.atom == "true":
			return &Node{Op: BoolConst, Val: 1}, nil
		case s.atom == "false":
			return &Node{Op: BoolConst}, nil
		}
		if n, ok := slotName(s.atom); ok {
			return &Node{Op: Var, Val: n}, nil
		}
		v, err := strconv.ParseInt(s.atom, 10, 64)
		if err != nil || strconv.FormatInt(v, 10) != s.atom {
			return bad("unknown atom")
		}
		return &Node{Op: IntConst, Val: v}, nil
	}
	if len(s.list) == 0 || !s.list[0].leaf {
		return bad("want (operation …)")
	}
	op, ok := opsByName[s.list[0].atom]
	if !ok {
		return bad("unknown operation")
	}
	n := &Node{Op: op}
	args := s.list[1:]
	switch op {
	case Set, VSet, Push:
		if len(args) == 0 || !args[0].leaf {
			return bad("want a slot")
		}
		v, ok := slotName(args[0].atom)
		if !ok {
			return bad("want a slot")
		}
		n.Val, args = v, args[1:]
	case Call:
		if len(args) == 0 || !args[0].leaf {
			return bad("want a module")
		}
		id, ok := moduleID(args[0].atom)
		if !ok || id > 1<<63-1 {
			return bad("want a module")
		}
		n.Val, args = int64(id), args[1:]
	case Let:
		if len(args) != 3 {
			return bad("want (let names value body)")
		}
		names := []sx{args[0]}
		if !args[0].leaf {
			names = args[0].list
		}
		val, err := p.node(args[1], scope, depth+1)
		if err != nil {
			return nil, err
		}
		t, err := checker{g: p.g}.typeOf(val, scope, nil)
		if err != nil {
			return bad(err.Error())
		}
		if len(names) != t.Len() {
			return bad(fmt.Sprintf("%d names for %s", len(names), t))
		}
		for i, x := range names {
			if v, ok := slotName(x.atom); !x.leaf || !ok || v != int64(len(scope)+i) {
				return bad(fmt.Sprintf("name %s, want s%d", x, len(scope)+i))
			}
		}
		if len(scope)+t.Len() > MaxSlots {
			return bad("too many slots")
		}
		body, err := p.node(args[2], append(append([]Kind(nil), scope...), t.Kinds()...), depth+1)
		if err != nil {
			return nil, err
		}
		n.Kids = []*Node{val, body}
		return n, nil
	}
	for _, a := range args {
		k, err := p.node(a, scope, depth+1)
		if err != nil {
			return nil, err
		}
		n.Kids = append(n.Kids, k)
	}
	return n, nil
}
