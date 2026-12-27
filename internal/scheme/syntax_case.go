package scheme

import (
	"fmt"
	"maps"
)

func procedureMacro(name Symbol, proc Procedure, target *Environment) (Macro, error) {
	if len(proc.parameters) != 1 || isPattern(proc.parameters[0]) {
		return Macro{}, fmt.Errorf("%s: expected a transformer lambda with one identifier", name.content)
	}
	return Macro{name: name.content, defEnv: target, transformer: proc.env, para: proc.parameters, body: proc.body}, nil
}

// Each invocation owns the marks shared by its templates. Pattern bindings
// are lexical, so helpers defined outside a clause cannot see its captures.
func newTemplateMatch(def, use *Environment) *ruleMatch {
	return &ruleMatch{
		bindings: Nil{}, rule: syntaxRule{depths: make(map[Symbol]int)}, def: def, use: use,
		values: make(map[captureKey]Expr), counts: make(map[captureKey]int),
		marks: make(map[*syntaxMark]*syntaxMark),
	}
}

func templateContext(env *Environment) *ruleMatch {
	for ; env != nil; env = env.parent {
		if env.template != nil {
			return env.template
		}
	}
	return nil
}

func quoteSyntax(datum Expr, env *Environment, origin *Origin) (Expr, error) {
	m := templateContext(env)
	if m == nil {
		if env.target == nil {
			return captureSyntax(datum, env, origin, nil)
		}
		m = newTemplateMatch(env.target, env.target)
	}
	if e := env.activeExpander(); e != nil {
		if err := validateSyntaxTree(datum); err != nil {
			return nil, err
		}
		out, err := e.call(e.instantiate, datum, m.bindings, m)
		if err != nil {
			return nil, origin.wrap(err)
		}
		return captureSyntax(out, m.use, origin, nil)
	}
	node, err := m.rule.compile(datum, nil, 0, true, make(map[Expr]bool))
	if err != nil {
		return nil, origin.wrap(err)
	}
	out, err := m.emit(node, []string{""})
	if err != nil {
		return nil, origin.wrap(err)
	}
	return captureSyntax(out, m.use, origin, nil)
}

// A nested clause sees outer captures except where it binds the same name.
// Never modify an enclosing match, including when a guard rejects a clause.
func clauseContext(env *Environment, input *syntaxObject) (*ruleMatch, *ruleMatch) {
	m := newTemplateMatch(env, input.scope)
	parent := templateContext(env)
	if env.target != nil {
		m.def = env.target
	}
	if parent != nil {
		m.def, m.use, m.marks = parent.def, parent.use, parent.marks
		m.bindings = parent.bindings
	}
	return m, parent
}

func matchSyntax(env *Environment, input *syntaxObject, pattern Expr, literals map[Symbol]bool) (*Environment, error) {
	m, parent := clauseContext(env, input)
	if e := env.activeExpander(); e != nil {
		if err := validateSyntaxTree(pattern); err != nil {
			return nil, err
		}
		ids := make([]Expr, 0, len(literals))
		for id := range literals {
			ids = append(ids, id)
		}
		result, err := e.call(e.match, pattern, makeList(ids...), input, m.bindings, m)
		if err != nil || result == Boolean(false) {
			return nil, err
		}
		m.bindings = result
		local := NewEnvironment(env)
		local.template = m
		return local, nil
	}
	node, err := m.rule.compile(pattern, literals, 0, false, make(map[Expr]bool))
	if err != nil {
		return nil, err
	}
	if !m.match(node, input, "") {
		return nil, nil
	}
	if parent != nil {
		for k, v := range parent.values {
			if _, shadowed := m.rule.depths[k.name]; !shadowed {
				m.values[k] = v
			}
		}
		for k, v := range parent.counts {
			if _, shadowed := m.rule.depths[k.name]; !shadowed {
				m.counts[k] = v
			}
		}
		depths := maps.Clone(parent.rule.depths)
		maps.Copy(depths, m.rule.depths)
		m.rule.depths = depths
	}
	local := NewEnvironment(env)
	local.template = m
	return local, nil
}

func syntaxFields(v Expr) ([]Expr, error) {
	if p, ok := v.(*pattern); ok {
		return p.names, nil
	}
	return unpack(v)
}

func evalSyntaxCase(args []Expr, env *Environment) evalStep {
	if len(args) < 3 {
		return finish(nil, fmt.Errorf("syntax-case expects input, literals and clauses"))
	}
	literals, err := syntaxLiterals(args[1])
	if err != nil {
		return finish(nil, fmt.Errorf("syntax-case: %w", err))
	}
	return await("syntax-case", tailEval(args[0], env), func(v Expr) evalStep {
		input, ok := v.(*syntaxObject)
		if !ok {
			return finish(nil, fmt.Errorf("syntax-case expects a syntax object"))
		}
		if e := env.activeExpander(); e != nil {
			return e.selectCase(input, args, env)
		}
		var try func(int) evalStep
		try = func(i int) evalStep {
			for ; i < len(args); i++ {
				fields, err := syntaxFields(args[i])
				if err != nil || (len(fields) != 2 && len(fields) != 3) {
					return finish(nil, fmt.Errorf("syntax-case: expected [pattern guard? result]"))
				}
				local, err := matchSyntax(env, input, fields[0], literals)
				if err != nil {
					return finish(nil, fmt.Errorf("syntax-case: %w", err))
				}
				if local == nil {
					continue
				}
				if len(fields) == 2 {
					return tailEval(fields[1], local)
				}
				return await("syntax-case guard", tailEval(fields[1], local), func(test Expr) evalStep {
					if !isTrue(test) {
						return try(i + 1)
					}
					return tailEval(fields[2], local)
				})
			}
			return finish(nil, input.origin.wrap(fmt.Errorf("no matching syntax-case clause")))
		}
		return try(2)
	})
}

func evalWithSyntax(args []Expr, env *Environment) evalStep {
	if len(args) < 2 {
		return finish(nil, fmt.Errorf("with-syntax expects bindings and body"))
	}
	rows, err := unpack(args[0])
	if err != nil {
		return finish(nil, fmt.Errorf("with-syntax: expected a binding list"))
	}
	patterns, values := make([]Expr, len(rows)), make([]Expr, len(rows))
	for i, row := range rows {
		fields, err := syntaxFields(row)
		if err != nil || len(fields) != 2 {
			return finish(nil, fmt.Errorf("with-syntax: expected [pattern expression]"))
		}
		patterns[i], values[i] = fields[0], fields[1]
	}
	return arguments("with-syntax", values, env, func(xs []Expr) evalStep {
		scope := env
		if m := templateContext(env); m != nil {
			scope = m.use
		}
		input, err := captureSyntax(makeList(xs...), scope, nil, nil)
		if err != nil {
			return finish(nil, err)
		}
		local, err := matchSyntax(env, input.(*syntaxObject), makeList(patterns...), nil)
		if err != nil {
			return finish(nil, fmt.Errorf("with-syntax: %w", err))
		}
		if local == nil {
			return finish(nil, fmt.Errorf("with-syntax: pattern mismatch"))
		}
		return tailSequence(args[1:], local)
	})
}

func registerSyntaxCase(env *Environment) {
	env.Define("raise-syntax-error", Action{name: "raise-syntax-error", arity: -1, f: func(xs []Expr) (Expr, error) {
		if len(xs) < 3 || len(xs) > 4 {
			return nil, fmt.Errorf("raise-syntax-error expects a name, message, syntax and optional detail")
		}
		name, ok := xs[0].(Symbol)
		msg, text := xs[1].(*String)
		stx, valid := xs[2].(*syntaxObject)
		if !ok || !text || !valid {
			return nil, fmt.Errorf("raise-syntax-error expects a symbol, string and syntax object")
		}
		if len(xs) == 4 {
			part, ok := xs[3].(*syntaxObject)
			if !ok {
				return nil, fmt.Errorf("raise-syntax-error expects syntax detail")
			}
			if part.origin != nil {
				stx = part
			}
		}
		return nil, stx.origin.wrap(fmt.Errorf("%s: %s", name.content, msg.Print()))
	}})
}
