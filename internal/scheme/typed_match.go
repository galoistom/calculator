package scheme

import "fmt"

// match-compile reports the actual handler lambdas, in fallback-first
// order. Keep the lowered bodies so user macros run exactly once.
type matchPlan struct {
	clauses []*matchClause
}
type matchClause struct {
	pattern Expr
	guards  int
	handler *Pair
}

func (ctx *compileContext) reportMatch(a []Expr) (Expr, error) {
	if len(a) != 2 {
		return nil, fmt.Errorf("invalid match report")
	}
	row, err := unpack(a[0])
	handler, ok := a[1].(*Pair)
	if err != nil || len(row) < 2 || !ok {
		return nil, fmt.Errorf("invalid match clause")
	}
	cl := &matchClause{pattern: row[0]}
	rest := row[1:]
	for len(rest) > 1 && named(rest[0], "#:when") {
		cl.guards++
		rest = rest[2:]
	}
	if len(rest) == 0 || named(rest[0], "#:do") {
		return nil, fmt.Errorf("unsupported typed match clause")
	}
	if p, ok := rest[0].(*Pair); ok && named(p.car, "=>") {
		return nil, fmt.Errorf("typed match does not support retry")
	}
	ctx.typed.handlers[handler] = cl
	ctx.plan.clauses = append(ctx.plan.clauses, cl)
	return Boolean(true), nil
}

func (r *typeResolver) resolveMatch(p *Pair, plan *matchPlan, env *Environment) (Expr, error) {
	call, err := unpack(p)
	if err != nil || len(call) != 2 {
		return nil, fmt.Errorf("invalid match expansion")
	}
	value, err := r.resolve(call[1], NewEnvironment(env))
	if err != nil {
		return nil, err
	}
	args := []Expr{value}
	for i := len(plan.clauses) - 1; i >= 0; i-- {
		cl := plan.clauses[i]
		if cl.handler == nil {
			return nil, fmt.Errorf("missing match handler")
		}
		fn, _ := unpack(cl.handler)
		params, _ := unpack(fn[1])
		local := NewEnvironment(env)
		names := map[string]Expr{}
		for _, param := range params {
			id, err := r.declare(local, param)
			if err != nil {
				return nil, err
			}
			names[param.(Symbol).content] = id
		}
		pat, err := r.resolvePattern(cl.pattern, names, env)
		if err != nil {
			return nil, err
		}
		body := fn[2]
		var guards []Expr
		for range cl.guards {
			guard, err := unpack(body)
			if err != nil || len(guard) != 4 || !named(guard[0], "if") {
				return nil, fmt.Errorf("invalid match guard")
			}
			test, err := r.resolve(guard[1], local)
			if err != nil {
				return nil, err
			}
			guards = append(guards, test)
			body = guard[2]
		}
		result, err := r.resolve(body, local)
		if err != nil {
			return nil, err
		}
		args = append(args, makeList(pat, makeList(guards...), result))
	}
	return &Pair{car: Symbol{content: "match"}, cdr: makeList(args...), origin: p.origin}, nil
}

func (r *typeResolver) resolvePattern(v Expr, names map[string]Expr, env *Environment) (Expr, error) {
	if s, ok := v.(Symbol); ok {
		if s.content == "_" {
			return s, nil
		}
		if id := names[s.content]; id != nil {
			return id, nil
		}
		return nil, fmt.Errorf("unsupported match binding %s", s.content)
	}
	if _, ok := v.(*Pair); !ok {
		t, err := literalType(v)
		return makeList(Symbol{content: "lit"}, t), err
	}
	xs, err := unpack(v)
	if err != nil || len(xs) == 0 {
		return nil, fmt.Errorf("invalid pattern")
	}
	op, ok := xs[0].(Symbol)
	if !ok {
		return nil, fmt.Errorf("invalid pattern operator")
	}
	args := xs[1:]
	head := []Expr{op}
	switch op.content {
	case "tuple", "cons", "and", "list", "list*":
	case "quote":
		if len(args) != 1 {
			return nil, fmt.Errorf("invalid quoted pattern")
		}
		if _, ok := args[0].(Symbol); ok {
			return makeList(Symbol{content: "lit"}, v), nil
		}
		t, err := literalType(args[0])
		return makeList(Symbol{content: "lit"}, t), err
	case "?":
		if len(args) == 0 {
			return nil, fmt.Errorf("missing match predicate")
		}
		s, ok := args[0].(Symbol)
		if !ok {
			return nil, fmt.Errorf("typed match requires a named predicate")
		}
		id, err := r.reference(env, s)
		if err != nil {
			return nil, err
		}
		head = append(head, id)
		args = args[1:]
	default:
		val, _ := env.lookupSymbol(op)
		b, ok := val.(typeBinding)
		if !ok || b.data == nil || !b.data.constructor {
			return nil, fmt.Errorf("unknown constructor or unsupported typed pattern %s", op.content)
		}
		head = []Expr{Symbol{content: "ctor"}, b.data.family.name, op}
	}
	for i, arg := range args {
		if op.content == "list" && (named(arg, "...") || named(arg, "..1")) {
			if i == 0 || i != len(args)-1 {
				return nil, fmt.Errorf("typed repetition requires a final element pattern")
			}
			head[i] = makeList(Symbol{content: "repeat"}, head[i])
			continue
		}
		sub, err := r.resolvePattern(arg, names, env)
		if err != nil {
			return nil, err
		}
		head = append(head, sub)
	}
	return makeList(head...), nil
}
