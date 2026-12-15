package main

import "fmt"

// Use the same hygienic expansion as core-expand, without evaluating the
// program. Binding numbers and the write set belong to this expansion only.
func inferStep(proc Procedure, infer, code Expr, caller, standard *Environment) evalStep {
	ctx := &compileContext{env: NewEnvironment(caller), lets: make(map[*Pair]bool)}
	return await("type inference", tailValues(proc, []Expr{code, ctx}, caller), func(core Expr) evalStep {
		if _, err := AnalyzeCore(core, caller); err != nil {
			return finish(nil, err)
		}
		r := typeResolver{lets: ctx.lets, standard: standard}
		tree, err := r.resolve(core, NewEnvironment(caller))
		if err != nil {
			return finish(nil, err)
		}
		return tailValues(infer, []Expr{tree, makeList(r.written...)}, caller)
	})
}

type typeResolver struct {
	lets     map[*Pair]bool
	standard *Environment
	next     int
	written  []Expr
}

type typeBinding struct{ Number }

func (r *typeResolver) declare(env *Environment, v Expr) (Expr, error) {
	s, ok := v.(Symbol)
	if !ok || named(v, "&rest") {
		return nil, fmt.Errorf("type inference requires fixed symbol bindings")
	}
	r.next++
	id := integer(r.next)
	env.defineSymbol(s, typeBinding{id})
	return id, nil
}

func (r *typeResolver) reference(env *Environment, s Symbol) (Expr, error) {
	scope, key := env.binding(s)
	if scope != nil {
		if id, ok := scope.bindings[key].(typeBinding); ok {
			return id.Number, nil
		}
		if scope == r.standard || scope == r.standard.parent {
			return Symbol{content: s.content}, nil
		}
	}
	return nil, fmt.Errorf("unbound type for %s", s.content)
}

func literalType(v Expr) (Expr, error) {
	name := ""
	switch x := v.(type) {
	case Boolean:
		name = "Boolean"
	case Character:
		name = "Char"
	case *String:
		name = "String"
	case Symbol:
		name = "Symbol"
	case Nil:
		name = "Null"
	case Number:
		switch {
		case !x.real():
			name = "Complex"
		case !x.exact():
			name = "Real"
		case x.integer():
			name = "Integer"
		default:
			name = "Rational"
		}
	default:
		return nil, fmt.Errorf("unsupported type literal %T", v)
	}
	return Symbol{content: name}, nil
}

// Normalized forms use numbers for local references, symbols for primitives,
// and explicit call nodes so a shadowed keyword is an ordinary procedure.
func (r *typeResolver) resolve(v Expr, env *Environment) (Expr, error) {
	if s, ok := v.(Symbol); ok {
		return r.reference(env, s)
	}
	p, ok := v.(*Pair)
	if !ok {
		t, err := literalType(v)
		return makeList(Symbol{content: "literal"}, t), err
	}
	xs, _ := unpack(p) // AnalyzeCore has validated all shapes.
	args := xs[1:]
	tag := syntaxTag(env, p).content
	form := func(name string, operands ...Expr) (Expr, error) {
		return &Pair{car: Symbol{content: name}, cdr: makeList(operands...), origin: p.origin}, nil
	}
	switch tag {
	case "quote":
		t, err := literalType(args[0])
		if err != nil {
			return nil, p.origin.wrap(err)
		}
		return form("literal", t)
	case "lambda":
		local := NewEnvironment(env)
		params, _ := parameters(args[0])
		for i, param := range params {
			id, err := r.declare(local, param)
			if err != nil {
				return nil, p.origin.wrap(err)
			}
			params[i] = id
		}
		body, err := r.resolve(args[1], local)
		if err != nil {
			return nil, err
		}
		return form(tag, makeList(params...), body)
	case "set!":
		s, ok := args[0].(Symbol)
		if !ok {
			return nil, fmt.Errorf("unsupported assignment pattern")
		}
		id, err := r.reference(env, s)
		if err != nil {
			return nil, p.origin.wrap(err)
		}
		if _, ok := id.(Number); !ok {
			return nil, p.origin.wrap(fmt.Errorf("cannot assign primitive %s", s.content))
		}
		r.written = append(r.written, id)
		rhs, err := r.resolve(args[1], env)
		if err != nil {
			return nil, err
		}
		return form(tag, id, rhs)
	case "letrec":
		bindings, _ := unpack(args[0])
		return r.group(bindings, []Expr{args[1]}, NewEnvironment(env))
	case "define":
		return r.sequence([]Expr{p}, env)
	case "begin":
		return r.sequence(args, env)
	case "if":
	default:
		tag = "call"
		if r.lets[p] {
			tag = "let"
		}
		args = xs
	}
	for i, arg := range args {
		node, err := r.resolve(arg, NewEnvironment(env))
		if err != nil {
			return nil, p.origin.wrap(err)
		}
		args[i] = node
	}
	return form(tag, args...)
}

// Consecutive definitions form a recursive block. Install every target
// before resolving RHSs, including forward references from sibling closures.
func (r *typeResolver) sequence(forms []Expr, env *Environment) (Expr, error) {
	// A nested begin shares the surrounding scope, including its definitions.
	for syntaxTag(env, forms[0]).content == "begin" {
		inner, _ := unpack(forms[0].(*Pair).cdr)
		forms = append(inner, forms[1:]...)
	}
	var bindings []Expr
	for len(forms) > 0 && syntaxTag(env, forms[0]).content == "define" {
		bindings = append(bindings, forms[0].(*Pair).cdr)
		forms = forms[1:]
	}
	if len(bindings) > 0 {
		return r.group(bindings, forms, env)
	}
	first, err := r.resolve(forms[0], env)
	if err != nil || len(forms) == 1 {
		return first, err
	}
	rest, err := r.sequence(forms[1:], env)
	return makeList(Symbol{content: "begin"}, first, rest), err
}

func (r *typeResolver) group(bindings, body []Expr, env *Environment) (Expr, error) {
	ids := make([]Expr, len(bindings))
	values := make([]Expr, len(bindings))
	seen := map[string]bool{}
	for i, b := range bindings {
		row, _ := unpack(b)
		id, err := r.declare(env, row[0])
		if err != nil {
			return nil, err
		}
		key := row[0].(Symbol)
		if key.mark != nil && key.mark.local {
			key.mark = key.mark.previous
		}
		if seen[key.key()] {
			return nil, fmt.Errorf("duplicate type binding %s", key.content)
		}
		seen[key.key()] = true
		ids[i], values[i] = id, row[1]
	}
	for i, v := range values {
		node, err := r.resolve(v, NewEnvironment(env))
		if err != nil {
			return nil, err
		}
		values[i] = node
	}
	var result Expr
	if len(body) == 0 {
		result = makeList(Symbol{content: "definition"}, ids[len(ids)-1])
	} else {
		var err error
		result, err = r.sequence(body, env)
		if err != nil {
			return nil, err
		}
	}
	return makeList(Symbol{content: "group"}, typeComponents(ids, values), result), nil
}

// Tarjan's algorithm emits dependencies before their users. All numbers
// in the normalized tree are unique binding IDs (literals carry only types).
func typeComponents(ids, values []Expr) Expr {
	index := map[Expr]int{}
	for i, id := range ids {
		index[id] = i
	}
	order, low, active := make([]int, len(ids)), make([]int, len(ids)), make([]bool, len(ids))
	var stack []int
	var groups []Expr
	clock := 0
	var visit func(int)
	visit = func(i int) {
		clock++
		order[i], low[i], active[i] = clock, clock, true
		stack = append(stack, i)
		var scan func(Expr)
		scan = func(v Expr) {
			if p, ok := v.(*Pair); ok {
				scan(p.car)
				scan(p.cdr)
				return
			}
			j, ok := index[v]
			if !ok {
				return
			}
			if order[j] == 0 {
				visit(j)
				low[i] = min(low[i], low[j])
			} else if active[j] {
				low[i] = min(low[i], order[j])
			}
		}
		scan(values[i])
		if low[i] != order[i] {
			return
		}
		var rows []Expr
		for {
			j := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			active[j] = false
			rows = append(rows, makeList(ids[j], values[j]))
			if j == i {
				break
			}
		}
		groups = append(groups, makeList(rows...))
	}
	for i := range ids {
		if order[i] == 0 {
			visit(i)
		}
	}
	return makeList(groups...)
}
