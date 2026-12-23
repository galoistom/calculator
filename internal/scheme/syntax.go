package scheme

import "fmt"

// Each expansion adds a mark to template identifiers. A binder uses the
// private key directly. Free references follow the mark back to the scope
// where the template was written, including marks from enclosing macros.
type syntaxMark struct {
	local      bool
	prefix     string
	definition *Environment
	previous   *syntaxMark
}

func (s Symbol) key() string {
	if s.mark == nil {
		return s.content
	}
	return s.mark.prefix + s.content
}

func (env *Environment) binding(s Symbol) (*Environment, string) {
	for {
		key := s.key()
		if scope, err := env.resolve(key); err == nil {
			if s.mark != nil && s.mark.local {
				s.mark = s.mark.previous
				key = s.key()
			}
			return scope, key
		}
		if s.mark == nil {
			return nil, key
		}
		env, s.mark = env.markScope(s.mark.definition), s.mark.previous
	}
}

func (env *Environment) lookupSymbol(s Symbol) (Expr, error) {
	if s.mark == nil {
		return env.Lookup(s.content)
	}
	scope, key := env.binding(s)
	if scope == nil {
		return nil, fmt.Errorf("unbound variable: %s", s.Print())
	}
	return scope.bindings[key], nil
}

func evalSyntax(name string, args []Expr, env *Environment) evalStep {
	if name == "syntax-rules" {
		return finish(nil, fmt.Errorf("syntax-rules requires a syntax binding"))
	}
	if len(args) < 2 {
		return finish(nil, fmt.Errorf("%s requires a binding and body", name))
	}
	if name == "define-syntax" {
		sym, ok := args[0].(Symbol)
		if !ok || len(args) != 2 {
			return finish(nil, fmt.Errorf("define-syntax expects a name and transformer"))
		}
		m, err := compileSyntax(sym, args[1], env)
		if err != nil {
			return finish(nil, err)
		}
		env.Define(sym.key(), m)
		return returned(Symbol{content: "ok"})
	}
	local, err := syntaxScope(name, args[0], env)
	if err != nil {
		return finish(nil, err)
	}
	return tailSequence(args[1:], local)
}

func syntaxScope(name string, bindings Expr, env *Environment) (*Environment, error) {
	xs, err := unpack(bindings)
	if err != nil {
		return nil, err
	}
	local := NewEnvironment(env)
	def := env
	if name == "letrec-syntax" {
		def = local
	}
	for _, x := range xs {
		if row, ok := x.(*pattern); ok {
			x = makeList(row.names...)
		}
		sym, rhs, err := parseBinding(x)
		if err != nil {
			return nil, err
		}
		if local.hasLocal(sym.key()) {
			return nil, fmt.Errorf("%s: duplicate binding %s", name, sym.content)
		}
		m, err := compileSyntax(sym, rhs, def)
		if err != nil {
			return nil, err
		}
		local.Define(sym.key(), m)
	}
	return local, nil
}

// Quotation exposes ordinary symbols. Preserve the identity of unmarked
// data, and never mutate a caller's syntax while removing marks.
func syntaxDatum(v Expr) Expr {
	switch x := v.(type) {
	case Symbol:
		x.mark = nil
		return x
	case *Pair, *Vector, *pattern:
	default:
		return v
	}
	seen := make(map[Expr]bool)
	pending := []Expr{v}
	for len(pending) > 0 {
		i := len(pending) - 1
		item := pending[i]
		pending = pending[:i]
		switch x := item.(type) {
		case Symbol:
			if x.mark != nil {
				return copyDatum(v, make(map[Expr]Expr))
			}
		case *Pair, *Vector, *pattern:
			if seen[item] {
				continue
			}
			seen[item] = true
			switch y := item.(type) {
			case *Pair:
				pending = append(pending, y.car, y.cdr)
			case *Vector:
				pending = append(pending, y.elements...)
			case *pattern:
				pending = append(pending, y.names...)
			}
		}
	}
	return v
}

func copyDatum(v Expr, seen map[Expr]Expr) Expr {
	switch x := v.(type) {
	case Symbol:
		x.mark = nil
		return x
	case *Pair:
		if out := seen[x]; out != nil {
			return out
		}
		p := &Pair{}
		seen[x] = p
		p.car = copyDatum(x.car, seen)
		p.cdr = copyDatum(x.cdr, seen)
		return p
	case *Vector:
		if out := seen[x]; out != nil {
			return out
		}
		out := &Vector{make([]Expr, len(x.elements))}
		seen[x] = out
		for i, item := range x.elements {
			out.elements[i] = copyDatum(item, seen)
		}
		return out
	case *pattern:
		if out := seen[x]; out != nil {
			return out
		}
		out := &pattern{make([]Expr, len(x.names))}
		seen[x] = out
		for i, item := range x.names {
			out.names[i] = copyDatum(item, seen)
		}
		return out
	}
	return v
}
