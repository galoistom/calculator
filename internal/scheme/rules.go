package scheme

import (
	"fmt"
	"slices"
	"strconv"
)

type syntaxRules struct {
	source   Expr
	program  Procedure
	owner    *schemeExpander
	literals map[Symbol]bool
	rules    []syntaxRule
}
type syntaxRule struct {
	pattern, template *ruleNode
	depths            map[Symbol]int
}

// Sequence nodes retain their original shape. Repetition belongs to the
// preceding element. vars lists the captures that determine its length.
type ruleNode struct {
	source  Expr
	items   []*ruleNode
	tail    *ruleNode
	repeat  bool
	literal bool
	vars    []Symbol
}

func syntaxLiterals(v Expr) (map[Symbol]bool, error) {
	xs, err := unpack(v)
	if err != nil {
		return nil, fmt.Errorf("expected a literal list")
	}
	out := make(map[Symbol]bool)
	for _, x := range xs {
		s, ok := x.(Symbol)
		if !ok || s.content == "..." || out[s] {
			return nil, fmt.Errorf("invalid or duplicate literal")
		}
		out[s] = true
	}
	return out, nil
}

func compileSyntax(name Symbol, rhs Expr, env *Environment) (Macro, error) {
	if id, ok := rhs.(Symbol); ok {
		phase, err := env.phaseScope()
		if err != nil {
			return Macro{}, err
		}
		value, err := phase.lookupSymbol(id)
		if err != nil {
			return Macro{}, fmt.Errorf("phase 1: %w (use define-for-syntax)", err)
		}
		proc, ok := value.(Procedure)
		if !ok {
			return Macro{}, fmt.Errorf("%s: expected a transformer procedure", name.content)
		}
		return procedureMacro(name, proc, env)
	}
	xs, err := unpack(rhs)
	if err == nil && len(xs) >= 3 && named(xs[0], "lambda") {
		phase, err := env.phaseScope()
		if err != nil {
			return Macro{}, err
		}
		proc, err := makeProcedure(xs[1], xs[2:], phase)
		if err != nil {
			return Macro{}, err
		}
		return procedureMacro(name, proc.(Procedure), env)
	}
	if err != nil || len(xs) < 3 || !named(xs[0], "syntax-rules") {
		return Macro{}, fmt.Errorf("%s: expected syntax-rules with at least one rule or a transformer lambda", name.content)
	}
	literals, err := syntaxLiterals(xs[1])
	if err != nil {
		return Macro{}, fmt.Errorf("syntax-rules: %w", err)
	}
	rules := &syntaxRules{source: rhs, literals: literals, owner: env.activeExpander()}
	if rules.owner != nil {
		rules.program, err = rules.owner.compileRules(rules)
		if err != nil {
			return Macro{}, fmt.Errorf("syntax-rules %s: %w", name.content, err)
		}
		return Macro{name: name.content, defEnv: env, rules: rules}, nil
	}
	for _, clause := range xs[2:] {
		pair, err := unpack(clause)
		if err != nil || len(pair) != 2 {
			return Macro{}, fmt.Errorf("syntax-rules: expected (pattern template)")
		}
		p, ok := pair[0].(*Pair)
		if !ok {
			return Macro{}, fmt.Errorf("syntax-rules: expected a pattern starting with a keyword")
		}
		if _, ok := p.car.(Symbol); !ok || named(p.car, "...") {
			return Macro{}, fmt.Errorf("syntax-rules: invalid pattern keyword")
		}
		rule := syntaxRule{depths: make(map[Symbol]int)}
		rule.pattern, err = rule.compile(p.cdr, rules.literals, 0, false, make(map[Expr]bool))
		if err == nil {
			rule.template, err = rule.compile(pair[1], rules.literals, 0, true, make(map[Expr]bool))
		}
		if err != nil {
			return Macro{}, fmt.Errorf("syntax-rules %s: %w", name.content, err)
		}
		rules.rules = append(rules.rules, rule)
	}
	return Macro{name: name.content, defEnv: env, rules: rules}, nil
}

func named(v Expr, name string) bool { s, ok := v.(Symbol); return ok && s.content == name }

func (r *syntaxRule) compile(v Expr, literals map[Symbol]bool, depth int, template bool, active map[Expr]bool) (*ruleNode, error) {
	n := &ruleNode{source: v}
	var items []Expr
	var tail Expr = Nil{}
	switch x := v.(type) {
	case Symbol:
		if x.content == "..." {
			return nil, fmt.Errorf("misplaced ellipsis")
		}
		n.literal = literals[x]
		if !template && !literals[x] && x.content != "_" {
			if _, exists := r.depths[x]; exists {
				return nil, fmt.Errorf("duplicate pattern variable %s", x.content)
			}
			r.depths[x] = depth
		}
		if d, ok := r.depths[x]; ok {
			if d > depth {
				return nil, fmt.Errorf("missing ellipsis for %s", x.content)
			}
			n.vars = []Symbol{x}
		}
		return n, nil
	case *Pair:
		size, end, err := spine(x)
		if err != nil {
			return nil, err
		}
		items, tail = snapshot(x, size), end
	case *Vector:
		items = x.elements
	case *pattern:
		items = x.names
	default:
		return n, nil
	}
	if active[v] {
		return nil, fmt.Errorf("cyclic syntax-rules clause")
	}
	active[v] = true
	defer delete(active, v)
	for i := 0; i < len(items); i++ {
		repeat := i+1 < len(items) && named(items[i+1], "...")
		level := depth
		if repeat {
			level++
			if !template && (i+2 != len(items) || tail != (Nil{})) {
				return nil, fmt.Errorf("pattern ellipsis must be final")
			}
		}
		child, err := r.compile(items[i], literals, level, template, active)
		if err != nil {
			return nil, err
		}
		if repeat {
			child.repeat = true
			if template && !slices.ContainsFunc(child.vars, func(s Symbol) bool { return r.depths[s] > depth }) {
				return nil, fmt.Errorf("ellipsis needs a repeated pattern variable")
			}
			i++
		}
		n.items = append(n.items, child)
		n.vars = append(n.vars, child.vars...)
	}
	if tail != (Nil{}) {
		child, err := r.compile(tail, literals, depth, template, active)
		if err != nil {
			return nil, err
		}
		n.tail = child
		n.vars = append(n.vars, child.vars...)
	}
	return n, nil
}

// Each repetition adds one index. Record lengths separately so an empty
// row in a nested pattern still drives its surrounding template.
type captureKey struct {
	name Symbol
	path string
}
type ruleMatch struct {
	bindings Expr
	rule     syntaxRule
	def, use *Environment
	values   map[captureKey]Expr
	counts   map[captureKey]int
	marks    map[*syntaxMark]*syntaxMark
}

func (r *syntaxRules) rewrite(input Expr, def, use *Environment) (Expr, error) {
	for _, rule := range r.rules {
		m := newTemplateMatch(def, use)
		m.rule = rule
		if m.match(rule.pattern, input, "") {
			return m.emit(rule.template, []string{""})
		}
	}
	return nil, fmt.Errorf("no matching syntax-rules pattern")
}

func indexPath(path string, i int) string { return path + "/" + strconv.Itoa(i) }

func (m *ruleMatch) match(n *ruleNode, v Expr, path string) bool {
	var items []Expr
	use := m.use
	// Keep the syntax object intact when binding an entire subtree.
	if p, ok := n.source.(Symbol); ok {
		if _, captured := m.rule.depths[p]; captured {
			m.values[captureKey{p, path}] = v
			return true
		}
		if p.content == "_" && !n.literal {
			return true
		}
	}
	if stx, ok := v.(*syntaxObject); ok {
		use = stx.scope
		switch stx.datum.(type) {
		case *Pair, *Vector, *pattern:
			v = stx.expose()
		default:
			v = stx.datum
		}
	}
	switch p := n.source.(type) {
	case Symbol:
		id, ok := v.(Symbol)
		if !ok {
			return false
		}
		a, x := m.def.binding(p)
		b, y := use.binding(id)
		return a == b && x == y
	case *Pair:
		// Walk the actual spine directly so a dotted tail captures the
		// original remainder, including the empty list.
		for _, child := range n.items {
			if child.repeat {
				xs, err := unpack(v)
				return err == nil && m.repeat(child, xs, path)
			}
			pair, ok := v.(*Pair)
			if !ok || !m.match(child, pair.car, path) {
				return false
			}
			v = pair.cdr
		}
		if n.tail != nil {
			return m.match(n.tail, v, path)
		}
		return v == (Nil{})
	case *Vector:
		x, ok := v.(*Vector)
		if !ok {
			return false
		}
		items = x.elements
	case *pattern:
		x, ok := v.(*pattern)
		if !ok {
			return false
		}
		items = x.names
	case *String:
		x, ok := v.(*String)
		return ok && slices.Equal(p.chars, x.chars)
	default:
		return sameObject(n.source, v)
	}
	for i, child := range n.items {
		if child.repeat {
			return m.repeat(child, items[i:], path)
		}
		if i >= len(items) || !m.match(child, items[i], path) {
			return false
		}
	}
	return len(items) == len(n.items)
}

func (m *ruleMatch) repeat(n *ruleNode, xs []Expr, path string) bool {
	for _, s := range n.vars {
		m.counts[captureKey{s, path}] = len(xs)
	}
	for i, x := range xs {
		if !m.match(n, x, indexPath(path, i)) {
			return false
		}
	}
	return true
}

func (m *ruleMatch) emit(n *ruleNode, paths []string) (Expr, error) {
	depth := len(paths) - 1
	path := paths[depth]
	switch s := n.source.(type) {
	case Symbol:
		if d, ok := m.rule.depths[s]; ok {
			return m.values[captureKey{s, paths[d]}], nil
		}
		return m.introduce(s), nil
	case *Pair, *Vector, *pattern:
	default:
		return n.source, nil
	}
	var out []Expr
	for _, child := range n.items {
		count := 1
		if child.repeat {
			count = -1
			for _, s := range child.vars {
				if m.rule.depths[s] <= depth {
					continue
				}
				length := m.counts[captureKey{s, path}]
				if count >= 0 && count != length {
					return nil, fmt.Errorf("inconsistent ellipsis lengths")
				}
				count = length
			}
		}
		for i := 0; i < count; i++ {
			sub := paths
			if child.repeat {
				sub = append(paths, indexPath(path, i))
			}
			v, err := m.emit(child, sub)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
	}
	switch n.source.(type) {
	case *Vector:
		return &Vector{out}, nil
	case *pattern:
		return &pattern{out}, nil
	}
	var tail Expr = Nil{}
	if n.tail != nil {
		v, err := m.emit(n.tail, paths)
		if err != nil {
			return nil, err
		}
		tail = v
	}
	result := prepend(out, tail)
	// A syntax quotation in a template has a source location even when
	// the dynamic evaluator expands it without a compiler context.
	if p, ok := result.(*Pair); ok && len(out) > 0 && named(p.car, "syntax") {
		if o := n.source.(*Pair).origin; o != nil {
			p.origin = &Origin{Span: o.Span}
		}
	}
	return result, nil
}
