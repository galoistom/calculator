package scheme

import "fmt"

// A session retains only successfully checked top-level bindings. Each
// submission gets a child scope and a fresh immutable substitution.
type typeSession struct {
	expansion *Environment
	scope     *Environment
	entries   Expr
	next      int
	written   Expr
	aliases   Expr
}

func (c *schemeCompiler) typedStep(code Expr, caller *Environment, expected Expr, session *typeSession, execute bool) evalStep {
	if _, err := c.ensureTypes(); err != nil {
		return finish(nil, err)
	}
	return c.ready(func() evalStep {
		prev := typeSession{scope: caller, entries: Nil{}, written: Nil{}, aliases: Nil{}}
		if session != nil && session.scope != nil {
			prev = *session
		}
		// In a check-only REPL no runtime definitions have been installed.
		// Still respect prior bindings that shadow syntax.
		expansion := caller
		if prev.expansion != nil {
			expansion = prev.expansion
		} else if !execute {
			expansion = prev.scope
		}
		code = expansionUnit(code, expansion, session != nil)
		ctx := &compileContext{env: NewEnvironment(expansion), typed: newTypedSyntax()}
		ctx.typed.topScope = expansion
		ctx.env.expander = c.expander
		return await("typed expansion", tailValues(c.active, []Expr{code, ctx}, caller), func(core Expr) evalStep {
			if _, err := AnalyzeCore(core, expansion); err != nil {
				return finish(nil, err)
			}
			scope := NewEnvironment(prev.scope)
			r := typeResolver{
				typedSyntax: ctx.typed, standard: c.host.parent, primitives: c.derived,
				next: prev.next, top: scope, sites: make(boundarySites),
			}
			tree, err := r.resolve(core, scope)
			if err != nil {
				return finish(nil, err)
			}
			root := &Pair{car: core, cdr: Nil{}}
			if expected != nil {
				var origin *Origin
				if p, ok := core.(*Pair); ok {
					origin = p.origin
				}
				tree = r.annotate(tree, annotation{datum: expected, origin: origin}, root)
			}
			var exports []Expr
			for _, binding := range scope.bindings {
				if b, ok := binding.(typeBinding); ok {
					exports = append(exports, b.Number)
				}
			}
			// A previously submitted closure can still assign its captured
			// binding. Keep those writes across submissions, even in check mode.
			written := prepend(r.written, prev.written)
			// REPL definitions and assignments can retain closures or promises
			// across future mutations that the current write scan cannot see.
			escapes := session != nil && (r.mayRetain || len(exports) != 0 || len(r.written) != 0)
			inputs := []Expr{tree, written, prev.entries, makeList(exports...), Boolean(escapes), prev.aliases, makeList(ctx.typed.aliases...)}
			return await("check program", tailValues(c.infer, inputs, caller), func(v Expr) evalStep {
				values := v.(*Tuple).elements
				if err := r.sites.install(values[4], execute); err != nil {
					return finish(nil, err)
				}
				commit := func(result Expr) evalStep {
					if session != nil {
						*session = typeSession{expansion: ctx.typed.topScope, scope: scope, entries: values[1], next: r.next, written: values[2], aliases: values[3]}
					}
					return returned(result)
				}
				if execute {
					for _, call := range r.evals {
						call.car = contextualAction{"typed eval", typedEval}
					}
					step := tailEval(root.car, caller)
					if c.opt {
						step = c.optimizedEval(root.car, caller, false)
					}
					return await("typed execution", step, commit)
				}
				return commit(values[0])
			})
		})
	})
}

func (r *typeResolver) annotate(expr Expr, a annotation, slot *Pair) Expr {
	tag := a.tag
	if tag == "" {
		tag = "ann"
	}
	node := &Pair{car: Symbol{content: tag}, cdr: makeList(expr, a.datum), origin: a.origin}
	r.sites[node] = slot
	return node
}

type typeResolver struct {
	*typedSyntax
	module                    *moduleInterface
	owner                     string
	sites                     boundarySites
	evals                     []*Pair
	top, standard, primitives *Environment
	next                      int
	written                   []Expr
	mayRetain                 bool
}

type typeBinding struct {
	Number
	data *dataProc
}

func (r *typeResolver) declare(env *Environment, v Expr) (Expr, error) {
	// Each slot gets an ID, including discarded values. Only named
	// slots enter the lexical environment or escape into a REPL session.
	if p, ok := v.(*pattern); ok {
		ids := make([]Expr, len(p.names))
		for i, name := range p.names {
			if named(name, "_") {
				r.next++
				ids[i] = integer(r.next)
				continue
			}
			id, err := r.declare(env, name)
			if err != nil {
				return nil, err
			}
			ids[i] = id
		}
		return makeList(ids...), nil
	}
	s, ok := v.(Symbol)
	if !ok || named(v, "&rest") {
		return nil, fmt.Errorf("type inference requires fixed symbol bindings")
	}
	r.next++
	id := integer(r.next)
	env.defineSymbol(s, typeBinding{Number: id})
	return id, nil
}

func (r *typeResolver) reference(env *Environment, s Symbol) (Expr, error) {
	scope, key := env.binding(s)
	if scope != nil {
		if id, ok := scope.bindings[key].(typeBinding); ok {
			return id.Number, nil
		}
		if r.module != nil {
			if named(s, "at-type-source") && scope == r.top.parent {
				return s, nil
			}
			if t, ok := r.module.imports[s.content]; ok {
				return makeList(Symbol{content: "literal"}, t), nil
			}
		}
		constant := scope == r.standard.parent.parent && (s.content == "null" || s.content == "true" || s.content == "false")
		if scope == r.standard || scope == r.standard.parent || scope == r.primitives || constant {
			return Symbol{content: s.content}, nil
		}
	}
	if r.typedSyntax != nil && r.topScope.phaseOnly(s) {
		return nil, fmt.Errorf("phase 0: %s is only bound in phase 1", s.content)
	}
	return nil, fmt.Errorf("unbound type for %s", s.content)
}

func literalType(v Expr) (Expr, error) {
	return datumType(v, 0)
}

func datumType(v Expr, depth int) (Expr, error) {
	if depth >= 512 {
		return nil, fmt.Errorf("literal nesting too deep")
	}

	name := ""
	switch x := v.(type) {
	case *Pair, *Vector:
		var items []Expr
		tag := "Vector"
		if vec, ok := v.(*Vector); ok {
			items = vec.elements
		} else {
			tag = "List"
			n, tail, err := spine(v)
			if err != nil {
				return nil, err
			}
			if tail != (Nil{}) {
				tag = "Pairof"
				p := v.(*Pair)
				items = []Expr{p.car, p.cdr}
			} else {
				items = snapshot(v, n)
			}
		}
		types := make([]Expr, len(items))
		for i, item := range items {
			t, err := datumType(item, depth+1)
			if err != nil {
				return nil, err
			}
			types[i] = t
		}
		return &Pair{car: Symbol{content: tag}, cdr: makeList(types...)}, nil
	case *syntaxObject:
		name = "Syntax"
	case Boolean:
		if x {
			name = "True"
		} else {
			name = "False"
		}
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
		ref, err := r.reference(env, s)
		if named(ref, "eval") {
			return nil, fmt.Errorf("unsupported higher-order use of eval")
		}
		return ref, err
	}
	if f, ok := v.(*dataProc); ok {
		if !f.constructor {
			return makeList(Symbol{content: "literal"}, makeList(Symbol{content: "->"}, Symbol{content: "Any"}, Symbol{content: "Boolean"})), nil
		}
		return makeList(Symbol{content: "data-proc"}, f.family.name, Symbol{content: f.name}), nil
	}
	p, ok := v.(*Pair)
	if !ok {
		t, err := literalType(v)
		if n, ok := v.(Number); ok && named(t, "Integer") {
			return makeList(Symbol{content: "literal"}, t, n), nil
		}
		return makeList(Symbol{content: "literal"}, t), err
	}
	if plan := r.matches[p]; plan != nil {
		node, err := r.resolveMatch(p, plan, env)
		return node, p.origin.wrap(err)
	}
	xs, _ := unpack(p) // AnalyzeCore has validated all shapes.
	args := xs[1:]
	tag := syntaxTag(env, p).content
	form := func(name string, operands ...Expr) (Expr, error) {
		node := &Pair{car: Symbol{content: name}, cdr: makeList(operands...), origin: p.origin}
		switch name {
		case "call":
			r.sites[node], _ = p.cdr.(*Pair)
			if named(operands[0], "eval") {
				r.evals = append(r.evals, p)
			}
		case "lambda", "set!":
			r.sites[node] = p.cdr.(*Pair).cdr.(*Pair)
		}
		return node, nil
	}
	a, hasAnnotation := r.annotations[p]
	if hasAnnotation && tag == "begin" {
		node, err := r.resolve(args[0], env)
		if err != nil {
			return nil, err
		}
		if a.tag == "assert" {
			if pred, ok := a.datum.(Symbol); ok {
				if _, err := env.lookupSymbol(pred); err == nil {
					ref, err := r.reference(env, pred)
					if err != nil || !named(ref, pred.content) {
						return nil, p.origin.wrap(fmt.Errorf("assert requires a built-in predicate"))
					}
				}
			}
		}
		return r.annotate(node, a, p.cdr.(*Pair)), nil
	}
	switch tag {
	case "syntax":
		return form("literal", Symbol{content: "Syntax"})
	case "quote":
		t, err := literalType(args[0])
		if err != nil {
			return nil, p.origin.wrap(err)
		}
		if sym, ok := args[0].(Symbol); ok {
			return form("literal", t, makeList(Symbol{content: "quote"}, sym))
		}
		if n, ok := args[0].(Number); ok && named(t, "Integer") {
			return form("literal", t, n)
		}
		return form("literal", t)
	case "lambda":
		// Includes the closure produced by delay. A mutable container
		// may retain it even without a new top-level definition.
		r.mayRetain = true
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
		node, _ := form(tag, makeList(params...), body)
		if hasAnnotation {
			return r.annotate(node, a, r.sites[node.(*Pair)]), nil
		}
		return node, nil
	case "set!":
		names := []Expr{args[0]}
		pattern, destructure := args[0].(*pattern)
		if destructure {
			names = pattern.names
		}
		ids := make([]Expr, len(names))
		for i, name := range names {
			if destructure && named(name, "_") {
				ids[i] = name
				continue
			}
			s := name.(Symbol)
			id, err := r.reference(env, s)
			if err != nil {
				return nil, p.origin.wrap(err)
			}
			if _, ok := id.(Number); !ok {
				return nil, p.origin.wrap(fmt.Errorf("cannot assign primitive %s", s.content))
			}
			if val, _ := env.lookupSymbol(s); val != nil {
				if b, ok := val.(typeBinding); ok && b.data != nil {
					return nil, p.origin.wrap(fmt.Errorf("cannot assign data binding %s", s.content))
				}
			}
			r.written = append(r.written, id)
			ids[i] = id
		}
		id := makeList(ids...)
		if !destructure {
			id = ids[0]
		}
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
		if r.derived[p] == "and" {
			// (if first rest #f)
			tag, args = "and", args[:2]
		}
	default:
		switch r.derived[p] {
		case "or":
			// syntax.scm saves the first value and delays the rest in
			// a zero-argument closure. Check each source operand once.
			if len(args) != 2 {
				return nil, p.origin.wrap(fmt.Errorf("invalid or expansion"))
			}
			fallback, err := unpack(args[1])
			if err != nil || len(fallback) != 3 || !named(fallback[0], "lambda") {
				return nil, p.origin.wrap(fmt.Errorf("invalid or fallback"))
			}
			tag, args = "or", []Expr{args[0], fallback[2]}
		case "let":
			tag, args = "let", xs
		default:
			tag, args = "call", xs
		}
	}
	for i, arg := range args {
		if tag == "call" && i == 0 && named(arg, "eval") {
			ref, err := r.reference(env, arg.(Symbol))
			if err != nil {
				return nil, p.origin.wrap(err)
			}
			args[i] = ref
			continue
		}
		node, err := r.resolve(arg, NewEnvironment(env))
		if err != nil {
			return nil, p.origin.wrap(err)
		}
		args[i] = node
	}
	if tag == "call" {
		// A user procedure can store a lazy argument without forcing it.
		fn, direct := args[0].(Symbol)
		if !direct || fn.content == "apply" {
			r.mayRetain = true
		}
	}
	if tag == "let" && named(args[0].(*Pair).car, "ann") {
		// An annotated let is lowered through a synthetic lambda. Keep
		// the generalization point on each initializer.
		wrapped, _ := unpack(args[0])
		types, _ := unpack(wrapped[2])
		args[0] = wrapped[1]
		slots := p.cdr
		for i := 1; i < len(args); i++ {
			slot := slots.(*Pair)
			slots = slot.cdr
			if !named(types[i], "_") {
				args[i] = r.annotate(args[i], annotation{datum: types[i], origin: p.origin}, slot)
			}
		}
	}
	return form(tag, args...)
}

// Consecutive definitions form a recursive block. Install every target
// before resolving RHSs, including forward references from sibling closures.
func (r *typeResolver) sequence(forms []Expr, env *Environment) (Expr, error) {
	// A nested begin shares the surrounding scope, including its definitions.
	for syntaxTag(env, forms[0]).content == "begin" {
		if _, ok := r.annotations[forms[0].(*Pair)]; ok {
			break
		}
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
		names := row[:1]
		if pat, ok := row[0].(*pattern); ok {
			names = pat.names
		}
		for _, name := range names {
			if named(name, "_") && isPattern(row[0]) {
				continue
			}
			key := name.(Symbol)
			if key.mark != nil && key.mark.local {
				key.mark = key.mark.previous
			}
			if seen[key.key()] {
				return nil, fmt.Errorf("duplicate type binding %s", key.content)
			}
			seen[key.key()] = true
		}
		if f, ok := row[1].(*dataProc); ok {
			if env != r.top {
				return nil, fmt.Errorf("define-data requires a top-level block")
			}
			name, ok := row[0].(Symbol)
			if !ok || name.content != f.name {
				return nil, fmt.Errorf("invalid data binding")
			}
			env.defineSymbol(name, typeBinding{Number: id.(Number), data: f})
			if f.name == f.family.name.content+"?" {
				decl := *f.family.declaration
				decl.origin = b.(*Pair).origin
				r.aliases = append(r.aliases, &decl)
			}
		}
		ids[i], values[i] = id, row[1]
	}
	for i, v := range values {
		owner := r.owner
		var sig Expr
		if r.module != nil {
			target := bindings[i].(*Pair).car
			if name, ok := target.(Symbol); ok {
				if env == r.top {
					r.owner = name.content
					sig = r.module.globals[r.owner]
					if sig == nil {
						return nil, fmt.Errorf("missing module signature for %s", r.owner)
					}
				} else if head, ok := v.(*Pair); ok && named(head.car, "lambda") {
					sig = r.module.locals[owner+"/"+name.content]
				}
			}
		}
		node, err := r.resolve(v, NewEnvironment(env))
		r.owner = owner
		if err != nil {
			return nil, err
		}
		if a, ok := r.annotations[bindings[i].(*Pair)]; ok {
			node = r.annotate(node, a, bindings[i].(*Pair).cdr.(*Pair))
		}
		if r.module != nil {
			if pat, ok := bindings[i].(*Pair).car.(*pattern); ok {
				slots := []Expr{Symbol{content: "Tuple"}}
				for range pat.names {
					slots = append(slots, Symbol{content: "Dynamic"})
				}
				sig = makeList(slots...)
			}
		}
		if sig != nil {
			wrapped := &Pair{car: Symbol{content: "signed"}, cdr: makeList(node, sig), origin: bindings[i].(*Pair).origin}
			r.sites[wrapped] = bindings[i].(*Pair).cdr.(*Pair)
			node = wrapped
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

// Tarjan's algorithm emits dependencies before their users. Each slot
// of a destructured definition depends on the same initializer.
func typeComponents(ids, values []Expr) Expr {
	index := map[Expr]int{}
	for i, id := range ids {
		if _, ok := id.(Number); ok {
			index[id] = i
			continue
		}
		slots, _ := unpack(id)
		for _, slot := range slots {
			index[slot] = i
		}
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
				if named(p.car, "literal") || named(p.car, "quote") || named(p.car, "data-proc") {
					return
				}
				// Constructor names are metadata, even when a user calls
				// a nullary variant ann or inst. Only scan child patterns.
				if named(p.car, "ctor") {
					fields, _ := unpack(p.cdr)
					if len(fields) >= 2 {
						for _, sub := range fields[2:] {
							scan(sub)
						}
					}
					return
				}
				if named(p.car, "signed") || named(p.car, "ann") || named(p.car, "inst") || named(p.car, "cast") || named(p.car, "assert") {
					if args, ok := p.cdr.(*Pair); ok {
						scan(args.car)
					}
					return
				}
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
