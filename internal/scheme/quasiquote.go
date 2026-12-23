package scheme

import "fmt"

// Inspection walks the same quotation boundaries, but expands active
// unquotes as syntax instead of executing them.
type templateWalker struct {
	env          *Environment
	inspectDepth int
	path         map[Expr]bool
}

func newTemplate(env *Environment, inspectDepth int) *templateWalker {
	return &templateWalker{env, inspectDepth, make(map[Expr]bool)}
}

func (w *templateWalker) walk(v Expr, level int) evalStep {
	switch v.(type) {
	case Symbol:
		if w.inspectDepth == 0 {
			return returned(syntaxDatum(v))
		}
		return returned(v)
	case *Pair, *Vector:
		if w.path[v] {
			return finish(nil, fmt.Errorf("cyclic quasiquote"))
		}
	default:
		return returned(v)
	}
	w.path[v] = true
	// Schedule descent so a long quoted spine does not recurse in Go.
	return then("template", returned(nil), func(Expr) evalStep {
		var child evalStep
		if vector, ok := v.(*Vector); ok {
			child = w.vector(vector.elements, nil, level)
		} else {
			child = w.pair(v.(*Pair), level)
		}
		return push(child, frame{name: "template result", resume: returned, guard: &extent{leave: func() error { delete(w.path, v); return nil }, reenter: func() error { w.path[v] = true; return nil }}})
	})
}

func (w *templateWalker) vector(items []Expr, out *collected, level int) evalStep {
	if len(items) == 0 {
		return returned(&Vector{out.slice()})
	}
	return then("template element", w.walk(items[0], level), func(value Expr) evalStep {
		next := out
		if s, ok := value.(*splice); ok {
			for _, v := range s.args {
				next = next.add(v)
			}
		} else {
			next = next.add(value)
		}
		return w.vector(items[1:], next, level)
	})
}

func (w *templateWalker) pair(p *Pair, level int) evalStep {
	if sym, ok := p.car.(Symbol); ok {
		switch sym.content {
		case "quasiquote", "unquote", "unquote-splicing":
			arg, ok := p.cdr.(*Pair)
			if !ok || arg.cdr != (Nil{}) {
				return finish(nil, fmt.Errorf("%s requires exactly one argument", sym.content))
			}
			if sym.content == "quasiquote" {
				level++
			} else {
				level--
			}
			if level == 0 && w.inspectDepth == 0 {
				return await(sym.content, tailEval(arg.car, w.env), func(v Expr) evalStep {
					if sym.content == "unquote" {
						return returned(v)
					}
					items, err := unpack(v)
					if err != nil {
						return finish(nil, fmt.Errorf("unquote-splicing requires a list: %w", err))
					}
					return returned(&splice{items})
				})
			}
			var child evalStep
			if level == 0 {
				child = expandTree(arg.car, w.env, w.inspectDepth)
			} else {
				child = w.walk(arg.car, level)
			}
			if w.inspectDepth == 0 {
				sym.mark = nil
			}
			return then("nested quote", child, func(inner Expr) evalStep { return returned(makeList(sym, inner)) })
		}
	}
	return then("template car", w.walk(p.car, level), func(head Expr) evalStep {
		return then("template cdr", w.walk(p.cdr, level), func(tail Expr) evalStep {
			if _, ok := tail.(*splice); ok {
				return finish(nil, fmt.Errorf("unquote-splicing is not allowed in a dotted tail"))
			}
			if s, ok := head.(*splice); ok {
				return returned(prepend(s.args, tail))
			}
			return returned(&Pair{car: head, cdr: tail})
		})
	})
}
