package scheme

import "fmt"

// Syntax owns its datum. Subobjects inserted by datum->syntax retain their
// own scopes. No mutable pair, vector or string escapes through the API.
type syntaxObject struct {
	datum  Expr
	scope  *Environment
	origin *Origin
}

func (*syntaxObject) exprNode()     {}
func (*syntaxObject) Print() string { return "#<syntax>" }

// A generated tree can inherit the enclosing location, but its children
// need not correspond to the original operands.
func (s *syntaxObject) generatedOrigin() *Origin {
	if s.origin == nil {
		return nil
	}
	o := *s.origin
	o.children = nil
	return &o
}

func (s *syntaxObject) identifier() (Symbol, bool) {
	id, ok := s.datum.(Symbol)
	return id, ok
}

func (s *syntaxObject) child(v Expr, index int) *syntaxObject {
	if child, ok := v.(*syntaxObject); ok {
		return child
	}
	o := s.origin
	if o != nil && index < len(o.children) {
		o = o.children[index]
	} else if p, ok := v.(*Pair); ok && p.origin != nil {
		o = p.origin
	}
	return &syntaxObject{v, s.scope, o}
}

// Peel a single syntactic layer. A proper list stays a list and a dotted
// tail becomes a syntax object, just like each element.
func (s *syntaxObject) expose() Expr {
	switch x := s.datum.(type) {
	case *Pair:
		var elems []Expr
		tail := s.datum
		for {
			p, ok := tail.(*Pair)
			if !ok {
				break
			}
			elems = append(elems, s.child(p.car, len(elems)))
			tail = p.cdr
		}
		if _, empty := tail.(Nil); !empty {
			tail = s.child(tail, len(elems))
		}
		return prepend(elems, tail)
	case *Vector:
		out := make([]Expr, len(x.elements))
		for i, e := range x.elements {
			out[i] = s.child(e, i)
		}
		return &Vector{out}
	case *pattern:
		out := make([]Expr, len(x.names))
		for i, e := range x.names {
			out[i] = s.child(e, i)
		}
		return &pattern{out}
	case *String:
		return newString(x.Print())
	case Symbol:
		return Symbol{content: x.content}
	}
	return s.datum
}

func captureSyntax(v Expr, env *Environment, origin *Origin, mark *syntaxMark) (Expr, error) {
	if stx, ok := v.(*syntaxObject); ok {
		return stx, nil
	}
	copy, err := copySyntaxTree(v, mark, snapshotSyntax, nil)
	if err != nil {
		return nil, err
	}
	return &syntaxObject{copy, env, origin}, nil
}

type syntaxCopyMode int

const (
	snapshotSyntax syntaxCopyMode = iota
	stripSyntax
	expandSyntax
)

// Copy the tree before exposing it to Scheme or a transformer. A nil memo entry marks a
// back edge. Completed subtrees may safely be shared within one copy.
func copySyntaxTree(v Expr, mark *syntaxMark, mode syntaxCopyMode, scope *Environment) (Expr, error) {
	memo := make(map[Expr]Expr)
	var visit func(Expr) (Expr, error)
	visit = func(v Expr) (Expr, error) {
		switch x := v.(type) {
		case *syntaxObject:
			switch mode {
			case snapshotSyntax:
				return x, nil
			case expandSyntax:
				if x.scope != scope {
					// An embedded fragment from another lexical environment
					// needs a mark when crossing into the raw macro engine.
					return copySyntaxTree(x.datum, &syntaxMark{
						prefix:     fmt.Sprintf("\x00s%d:", nextSymbol.Add(1)),
						definition: x.scope,
					}, mode, x.scope)
				}
			}
			return visit(x.datum)
		case Symbol:
			if mode == expandSyntax && mark != nil {
				m := *mark
				m.previous = x.mark
				x.mark = &m
			} else if mode == stripSyntax || x.mark == nil {
				x.mark = mark
			}
			return x, nil
		case Nil, Boolean, Character, Number:
			return v, nil
		case *String:
			return newString(x.Print()), nil
		case *Pair, *Vector, *pattern:
		default:
			return nil, fmt.Errorf("syntax: unsupported datum %T", v)
		}
		if prior, seen := memo[v]; seen {
			if prior == nil {
				return nil, fmt.Errorf("syntax: cyclic datum")
			}
			return prior, nil
		}
		memo[v] = nil
		var out Expr
		switch x := v.(type) {
		case *Pair:
			head, err := visit(x.car)
			if err != nil {
				return nil, err
			}
			tail, err := visit(x.cdr)
			if err != nil {
				return nil, err
			}
			p := &Pair{car: head, cdr: tail}
			if mode != stripSyntax {
				p.origin = x.origin
			}
			out = p
		case *Vector, *pattern:
			var items []Expr
			if vec, ok := x.(*Vector); ok {
				items = vec.elements
			} else {
				items = x.(*pattern).names
			}
			values := make([]Expr, len(items))
			for i, item := range items {
				e, err := visit(item)
				if err != nil {
					return nil, err
				}
				values[i] = e
			}
			if _, ok := x.(*Vector); ok {
				out = &Vector{values}
			} else {
				out = &pattern{values}
			}
		}
		memo[v] = out
		return out, nil
	}
	return visit(v)
}

func registerSyntaxObjects(env *Environment) {
	primitive(env, "syntax?", 1, func(a []Expr) (Expr, error) {
		_, ok := a[0].(*syntaxObject)
		return truth(ok), nil
	})
	primitive(env, "identifier?", 1, func(a []Expr) (Expr, error) {
		s, ok := a[0].(*syntaxObject)
		if !ok {
			return Boolean(false), nil
		}
		_, ok = s.identifier()
		return truth(ok), nil
	})
	primitive(env, "datum->syntax", 2, func(a []Expr) (Expr, error) {
		if a[0] == Boolean(false) {
			return captureSyntax(a[1], nil, nil, nil)
		}
		ctx, ok := a[0].(*syntaxObject)
		if !ok {
			return nil, fmt.Errorf("datum->syntax expects syntax or #f as context")
		}
		id, _ := ctx.identifier()
		return captureSyntax(a[1], ctx.scope, ctx.generatedOrigin(), id.mark)
	})
	for _, name := range []string{"free-identifier=?", "bound-identifier=?"} {
		primitive(env, name, 2, func(a []Expr) (Expr, error) {
			x, ok := a[0].(*syntaxObject)
			y, other := a[1].(*syntaxObject)
			if ok && other {
				left, l := x.identifier()
				right, r := y.identifier()
				if l && r {
					if name == "bound-identifier=?" {
						return truth(x.scope == y.scope && left.key() == right.key()), nil
					}
					s, k := x.scope.binding(left)
					t, j := y.scope.binding(right)
					return truth(s == t && k == j), nil
				}
			}
			return nil, fmt.Errorf("%s expects two syntax identifiers", name)
		})
	}
	for _, name := range []string{"syntax-e", "syntax->datum", "syntax-source", "syntax-line", "syntax-column", "syntax-position", "syntax-span"} {
		primitive(env, name, 1, func(a []Expr) (Expr, error) {
			s, ok := a[0].(*syntaxObject)
			if !ok {
				return nil, fmt.Errorf("%s expects a syntax object", name)
			}
			switch name {
			case "syntax-e":
				return s.expose(), nil
			case "syntax->datum":
				return copySyntaxTree(s.datum, nil, stripSyntax, nil)
			}
			if s.origin == nil || s.origin.Span.Line == 0 {
				return Boolean(false), nil
			}
			loc := s.origin.Span
			switch name {
			case "syntax-source":
				if loc.File == "" {
					return Boolean(false), nil
				}
				return newString(loc.File), nil
			case "syntax-line":
				return integer(loc.Line), nil
			case "syntax-column":
				return integer(loc.Column), nil
			case "syntax-position":
				return integer(loc.Offset + 1), nil
			default:
				return integer(loc.Length), nil
			}
		})
	}
}
