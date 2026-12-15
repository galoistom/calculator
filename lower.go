package main

import (
	"fmt"
	"slices"
)

// Derived syntax lives outside the interaction environment. Generated
// keywords and primitive references cannot be captured by caller bindings.
type corePass struct {
	library *Environment
	mark    *syntaxMark
}

func registerCore(env *Environment) error {
	lib := NewEnvironment(nil)
	pass := corePass{lib, &syntaxMark{prefix: "\x00core:", definition: lib}}
	data, err := library.ReadFile("stdlib/syntax.scm")
	if err != nil {
		return err
	}
	if err := loadForms(lib, "stdlib/syntax.scm", string(data)); err != nil {
		return err
	}
	registerCorePrimitives(lib)
	env.Define("core-expand", contextualAction{"core-expand", func(args []Expr, caller *Environment) evalStep {
		if len(args) != 1 {
			return finish(nil, fmt.Errorf("core-expand expects one argument"))
		}
		return await("core-expand", tailEval(args[0], caller), func(code Expr) evalStep {
			if cyclicCode(code) {
				return finish(nil, fmt.Errorf("core-expand: cyclic code"))
			}
			return then("validate core", pass.lower(code, NewEnvironment(caller), nil, 0), func(v Expr) evalStep {
				_, err := AnalyzeCore(v, caller)
				return finish(v, err)
			})
		})
	}})
	env.Define("core?", contextualAction{"core?", func(args []Expr, caller *Environment) evalStep {
		if len(args) != 1 {
			return finish(nil, fmt.Errorf("core? expects one argument"))
		}
		return await("core?", tailEval(args[0], caller), func(v Expr) evalStep { _, err := AnalyzeCore(v, caller); return returned(Boolean(err == nil)) })
	}})
	return nil
}

func (c corePass) id(name string) Symbol { return Symbol{content: name, mark: c.mark} }
func (c corePass) form(name string, args ...Expr) Expr {
	return &Pair{car: c.id(name), cdr: makeList(args...)}
}
func (c corePass) body(xs []Expr) Expr {
	if len(xs) == 1 {
		return xs[0]
	}
	return c.form("begin", xs...)
}

func (c corePass) lower(v Expr, env *Environment, origin *Origin, depth int) evalStep {
	if depth >= 512 {
		return finish(nil, origin.wrap(fmt.Errorf("core expansion depth limit exceeded")))
	}
	p, ok := v.(*Pair)
	if !ok {
		return returned(coreName(v, env))
	}
	if p.origin != nil {
		origin = p.origin
	}
	return push(returned(nil), frame{name: "core syntax", resume: func(Expr) evalStep {
		return c.head(p, env, origin, depth+1, expansionTrace{})
	}})
}

func (c corePass) head(v Expr, env *Environment, o *Origin, depth int, trace expansionTrace) evalStep {
	p, ok := v.(*Pair)
	if !ok {
		return returned(coreName(v, env))
	}
	fail := func(err error) evalStep { return finish(nil, o.wrap(err)) }
	args, err := unpack(p.cdr)
	if err != nil {
		return fail(err)
	}
	op := p.car
	name := ""
	if id, ok := op.(Symbol); ok {
		value, err := env.lookupSymbol(id)
		if err != nil {
			name = id.content
			value, _ = c.library.Lookup(name)
		}
		if macro, ok := value.(Macro); ok {
			origin := &Origin{}
			if o != nil {
				*origin = *o
			}
			origin.Macros = append(slices.Clip(origin.Macros), macro.name)
			step := trace.expand(macro, args, env, returned)
			return push(step, frame{name: "core rewrite", unwind: origin.wrap, resume: func(code Expr) evalStep { return c.head(code, env, origin, depth, trace) }})
		}
	}
	if name == "define-values" || name == "let-values" {
		simple, values, err := valuesForm(name, args)
		if err != nil {
			return fail(err)
		}
		return c.head(c.form(simple, values...), env, o, depth, trace)
	}
	build := func(head Expr, values []Expr) evalStep {
		return returned(&Pair{car: head, cdr: makeList(values...), origin: o})
	}
	switch name {
	case "quote":
		return build(op, args)
	case "define-syntax", "defmacro", "syntax-rules":
		return fail(fmt.Errorf("%s requires a core expansion sequence", name))
	case "let-syntax", "letrec-syntax":
		if len(args) < 2 {
			return fail(fmt.Errorf("%s: missing body", name))
		}
		local, err := syntaxScope(name, args[0], env)
		if err != nil {
			return fail(err)
		}
		return c.lower(makeList(c.form("lambda", Nil{}, c.body(args[1:]))), local, o, depth)
	case "lambda":
		if len(args) < 2 {
			return fail(fmt.Errorf("lambda: missing body"))
		}
		_, err := parameters(args[0])
		if err != nil {
			return fail(err)
		}
		local := NewEnvironment(env)
		formals := coreFormals(args[0], local)
		return then("core lambda", c.lower(c.body(args[1:]), local, o, depth), func(body Expr) evalStep { return build(op, []Expr{formals, body}) })
	case "define", "set!":
		if len(args) < 2 {
			return fail(fmt.Errorf("%s: missing value", name))
		}
		target, rhs := args[0], args[1]
		if sig, ok := target.(*Pair); ok && name == "define" {
			target = sig.car
			rhs = c.form("lambda", sig.cdr, c.body(args[1:]))
		} else if len(args) != 2 {
			return fail(fmt.Errorf("%s: expected one value", name))
		}
		local := env
		if name == "define" {
			local = NewEnvironment(env)
			target = coreTarget(target, local, true)
		} else {
			target = coreTarget(target, env, false)
		}
		return then("core binding", c.lower(rhs, local, o, depth), func(value Expr) evalStep { return build(op, []Expr{target, value}) })
	case "begin":
		return c.sequence(args, env, o, depth, true, func(xs []Expr) evalStep { return build(op, xs) })
	case "if":
		return c.sequence(args, env, o, depth, false, func(xs []Expr) evalStep { return build(op, xs) })
	case "letrec":
		if len(args) < 2 {
			return fail(fmt.Errorf("letrec: missing body"))
		}
		bindings, err := unpack(args[0])
		if err != nil {
			return fail(err)
		}
		local := NewEnvironment(env)
		names := make([]Symbol, len(bindings))
		exprs := make([]Expr, len(bindings)+1)
		for i, b := range bindings {
			sym, rhs, err := parseBinding(b)
			if err != nil {
				return fail(err)
			}
			names[i], exprs[i] = coreTarget(sym, local, true).(Symbol), rhs
		}
		exprs[len(bindings)] = c.body(args[1:])
		return c.sequence(exprs, local, o, depth, false, func(xs []Expr) evalStep {
			bs := make([]Expr, len(names))
			for i, n := range names {
				bs[i] = makeList(n, xs[i])
			}
			return build(op, []Expr{makeList(bs...), xs[len(bs)]})
		})
	case "cond":
		code, err := c.cond(args)
		if err != nil {
			return fail(err)
		}
		return c.lower(code, env, o, depth)
	case "quasiquote":
		if len(args) != 1 {
			return fail(fmt.Errorf("quasiquote expects one argument"))
		}
		code, err := c.template(args[0], 1, 0)
		if err != nil {
			return fail(err)
		}
		return c.lower(code, env, o, depth)
	case "unquote", "unquote-splicing":
		return fail(fmt.Errorf("%s outside quasiquote", name))
	}
	return c.sequence(append([]Expr{op}, args...), env, o, depth, false, func(xs []Expr) evalStep { return build(xs[0], xs[1:]) })
}

// Only declarations affect the expansion scope. No initializer or program
// body is evaluated. A new scope per declaration keeps continuations reusable.
func (c corePass) sequence(xs []Expr, env *Environment, o *Origin, depth int, block bool, done func([]Expr) evalStep) evalStep {
	var visit func(int, *Environment, *collected) evalStep
	visit = func(i int, scope *Environment, out *collected) evalStep {
		if i == len(xs) {
			return done(out.slice())
		}
		if block {
			if p, ok := xs[i].(*Pair); ok && (named(p.car, "define-syntax") || named(p.car, "defmacro")) {
				id := p.car.(Symbol)
				if _, err := scope.lookupSymbol(id); err != nil {
					args, err := unpack(p.cdr)
					if err != nil {
						return finish(nil, err)
					}
					local := NewEnvironment(scope)
					step := evalSpecialForm(id.content, args, local)
					return then("core transformer", step, func(Expr) evalStep { return visit(i+1, local, out.add(c.form("quote", Symbol{content: "ok"}))) })
				}
			}
		}
		return then("core item", c.lower(xs[i], scope, o, depth), func(expr Expr) evalStep {
			next := scope
			if block {
				if p, ok := expr.(*Pair); ok && named(p.car, "define") {
					if _, err := scope.lookupSymbol(p.car.(Symbol)); err != nil {
						if targets, ok := p.cdr.(*Pair); ok {
							next = NewEnvironment(scope)
							maskCoreDefinition(next, targets.car)
						}
					}
				}
			}
			return visit(i+1, next, out.add(expr))
		})
	}
	return visit(0, env, nil)
}

func (c corePass) cond(args []Expr) (Expr, error) {
	var rest Expr = Boolean(false)
	for i := len(args) - 1; i >= 0; i-- {
		clause, err := unpack(args[i])
		if err != nil || len(clause) == 0 {
			return nil, fmt.Errorf("cond: invalid clause")
		}
		test, body := clause[0], clause[1:]
		if named(test, "else") {
			if i != len(args)-1 || len(body) == 0 {
				return nil, fmt.Errorf("cond: invalid else")
			}
			rest = c.body(body)
			continue
		}
		if len(body) == 0 || named(body[0], "=>") {
			tmp, _ := gensym(nil)
			fallback, _ := gensym(nil)
			params := []Expr{tmp, fallback}
			operands := []Expr{test, c.form("lambda", Nil{}, rest)}
			yes := tmp
			if len(body) > 0 {
				if len(body) != 2 {
					return nil, fmt.Errorf("cond: => requires one recipient")
				}
				receiver, _ := gensym(nil)
				params = append(params, receiver)
				operands = append(operands, c.form("lambda", Nil{}, body[1]))
				yes = makeList(c.form("core-run", receiver), tmp)
			}
			fn := c.form("lambda", makeList(params...), c.form("if", tmp, yes, c.form("core-run", fallback)))
			rest = &Pair{car: fn, cdr: makeList(operands...)}
		} else {
			rest = c.form("if", test, c.body(body), rest)
		}
	}
	return rest, nil
}
