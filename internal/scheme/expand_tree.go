package scheme

import (
	"fmt"
	"slices"
)

// This explicit inspection pass walks syntax only. Bindings mask outer
// macros without evaluating initializers or modifying the caller's scope.
func expandTree(code Expr, env *Environment, depth int) evalStep {
	if depth >= 512 {
		return finish(nil, fmt.Errorf("macro expansion limit exceeded in syntax tree"))
	}
	return then("expand syntax", expandHead(code, env, false), func(code Expr) evalStep {
		if _, ok := code.(*Pair); !ok {
			return returned(code)
		}
		return expandForm(code, env, depth+1)
	})
}

func expandForm(code Expr, env *Environment, depth int) evalStep {
	items, err := unpack(code)
	if err != nil {
		return finish(nil, fmt.Errorf("macroexpand-all: %w", err))
	}
	head, _ := items[0].(Symbol)
	name := head.content
	if _, err := env.lookupSymbol(head); err == nil {
		name = ""
	}
	if name == "define-values" || name == "let-values" {
		simple, args, err := valuesForm(name, items[1:])
		if err != nil {
			return finish(nil, err)
		}
		name = simple
		items = append([]Expr{Symbol{content: name}}, args...)
	}
	start := 0
	sequence := false
	switch name {
	case "begin-for-syntax", "define-for-syntax", "syntax-case", "with-syntax", "define-syntax", "syntax-rules", "syntax", "quote":
		return returned(code)
	case "let-syntax", "letrec-syntax":
		if len(items) < 3 {
			return finish(nil, fmt.Errorf("%s: missing body", name))
		}
		local, err := syntaxScope(name, items[1], env)
		if err != nil {
			return finish(nil, err)
		}
		return expandItems(items, 2, local, depth, true)
	case "quasiquote":
		if len(items) != 2 {
			return finish(nil, fmt.Errorf("quasiquote expects one argument"))
		}
		template := newTemplate(env, depth)
		return then("expand template", template.walk(items[1], 1), func(value Expr) evalStep { return returned(makeList(head, value)) })
	case "define", "defmacro", "lambda":
		sequence = true
		if len(items) < 3 {
			return finish(nil, fmt.Errorf("%s: missing body", name))
		}
		start = 2
		env = NewEnvironment(env)
		formals := items[1]
		if name == "defmacro" {
			if len(items) < 4 {
				return finish(nil, fmt.Errorf("defmacro: missing body"))
			}
			start = 3
			formals = items[2]
		} else if name == "define" {
			if signature, ok := items[1].(*Pair); ok {
				mask(env, signature.car)
				formals = signature.cdr
			} else {
				formals = Nil{}
			}
		}
		params, err := parameters(formals)
		if err != nil {
			return finish(nil, err)
		}
		for _, param := range params {
			mask(env, param)
		}
	case "let", "let*", "letrec":
		return expandBindings(items, env, depth)
	case "set!":
		start = 2
	case "cond":
		return expandClauses(items, 1, env, depth)
	case "begin":
		sequence = true
		env = NewEnvironment(env)
		start = 1
	}
	return expandItems(items, start, env, depth, sequence)
}

func expandItems(items []Expr, i int, env *Environment, depth int, sequence bool) evalStep {
	if i >= len(items) {
		return returned(makeList(items...))
	}
	return then("expand item", expandTree(items[i], env, depth), func(v Expr) evalStep {
		items := slices.Clone(items)
		items[i] = v
		scope := env
		if sequence {
			scope = NewEnvironment(env)
			maskDefinition(scope, v)
		}
		return expandItems(items, i+1, scope, depth, sequence)
	})
}

func expandClauses(items []Expr, i int, env *Environment, depth int) evalStep {
	if i == len(items) {
		return returned(makeList(items...))
	}
	clause, err := unpack(items[i])
	if err != nil {
		return finish(nil, err)
	}
	return then("expand clause", expandItems(clause, 0, env, depth, false), func(v Expr) evalStep {
		items := slices.Clone(items)
		items[i] = v
		return expandClauses(items, i+1, env, depth)
	})
}

// Initializers see the outer scope in let, earlier bindings in let*,
// and all bindings in letrec. A named let masks its name only in the body.
func expandBindings(items []Expr, env *Environment, depth int) evalStep {
	name := items[0].(Symbol).content
	start := 2
	local := NewEnvironment(env)
	if name == "let" && len(items) > 1 {
		if _, named := items[1].(Symbol); named {
			mask(local, items[1])
			start++
		}
	}
	if len(items) <= start {
		return finish(nil, fmt.Errorf("%s: missing body", name))
	}
	bindings, err := unpack(items[start-1])
	if err != nil {
		return finish(nil, err)
	}
	if name == "letrec" {
		for _, binding := range bindings {
			sym, _, err := parseBinding(binding)
			if err != nil {
				return finish(nil, err)
			}
			mask(local, sym)
		}
	}
	var advance func(int, []Expr, *Environment) evalStep
	advance = func(i int, bindings []Expr, local *Environment) evalStep {
		if i == len(bindings) {
			items := slices.Clone(items)
			items[start-1] = makeList(bindings...)
			return expandItems(items, start, local, depth, true)
		}
		sym, rhs, err := bindingTarget(bindings[i])
		if err != nil {
			return finish(nil, err)
		}
		scope := local
		if name == "let" {
			scope = env
		}
		return then("expand binding", expandTree(rhs, scope, depth), func(v Expr) evalStep {
			bindings := slices.Clone(bindings)
			local := NewEnvironment(local)
			bindings[i] = makeList(sym, v)
			mask(local, sym)
			return advance(i+1, bindings, local)
		})
	}
	return advance(0, bindings, local)
}

func mask(env *Environment, v Expr) {
	if p, ok := v.(*pattern); ok {
		for _, n := range p.names {
			if !named(n, "_") {
				if sym, ok := n.(Symbol); ok {
					env.Define(sym.key(), nil)
				}
			}
		}
	}
	if sym, ok := v.(Symbol); ok {
		env.Define(sym.key(), nil)
	}
}

func maskDefinition(env *Environment, code Expr) {
	p, ok := code.(*Pair)
	if !ok || !named(p.car, "define") && !named(p.car, "defmacro") && !named(p.car, "define-syntax") {
		return
	}
	if _, err := env.lookupSymbol(p.car.(Symbol)); err == nil {
		return
	}
	if args, ok := p.cdr.(*Pair); ok {
		target := args.car
		if signature, ok := target.(*Pair); ok {
			target = signature.car
		}
		mask(env, target)
	}
}
