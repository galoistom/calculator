package scheme

import "fmt"

// A local macro can refer to a binder that exists only in the expansion
// environment. Emit the corresponding runtime name instead of retaining
// a reference to that temporary scope. Rename shadowing locals hygienically.
type coreLocal struct{ Symbol }

func coreName(v Expr, env *Environment) Expr {
	if s, ok := v.(Symbol); ok {
		if scope, key := env.binding(s); scope != nil {
			if local, ok := scope.bindings[key].(coreLocal); ok {
				return local.Symbol
			}
		}
	}
	return v
}

func coreTarget(v Expr, env *Environment, declare bool) Expr {
	if p, ok := v.(*pattern); ok {
		names := make([]Expr, len(p.names))
		for i, name := range p.names {
			names[i] = name
			if !named(name, "_") {
				names[i] = coreTarget(name, env, declare)
			}
		}
		return &pattern{names}
	}
	if !declare {
		return coreName(v, env)
	}
	s, ok := v.(Symbol)
	if !ok {
		return v
	}
	key := s.key()
	if prior, ok := env.bindings[key].(coreLocal); ok {
		return prior.Symbol
	}
	if s.mark == nil || !s.mark.local {
		s.mark = &syntaxMark{local: true, prefix: fmt.Sprintf("\x00local%d:", nextSymbol.Add(1)), previous: s.mark}
	}
	env.Define(key, coreLocal{s})
	return s
}

func coreFormals(v Expr, env *Environment) Expr {
	n, end, _ := spine(v)
	params := snapshot(v, n)
	for i, x := range params {
		if !named(x, "&rest") {
			params[i] = coreTarget(x, env, true)
		}
	}
	if end != (Nil{}) {
		end = coreTarget(end, env, true)
	}
	return prepend(params, end)
}

func maskCoreDefinition(env *Environment, v Expr) {
	switch x := v.(type) {
	case Symbol:
		key := x.key()
		if x.mark != nil && x.mark.local {
			original := x
			original.mark = x.mark.previous
			key = original.key()
		}
		env.Define(key, coreLocal{x})
	case *pattern:
		for _, n := range x.names {
			if !named(n, "_") {
				maskCoreDefinition(env, n)
			}
		}
	}
}
