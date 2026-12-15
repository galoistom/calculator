package main

import "fmt"

// This explicit inspection pass walks syntax only. Bindings mask outer
// macros without evaluating initializers or modifying the caller's scope.
func expandTree(code Expr, env *Environment, depth int) (Expr, error) {
	if depth >= 512 {
		return nil, fmt.Errorf("macro expansion limit exceeded in syntax tree")
	}
	if _, ok := code.(*Pair); !ok {
		return code, nil
	}
	code, err := expandHead(code, env, false)
	if err != nil {
		return nil, err
	}
	if _, ok := code.(*Pair); !ok {
		return code, nil
	}
	items, err := unpack(code)
	if err != nil {
		return nil, fmt.Errorf("macroexpand-all: %w", err)
	}
	depth++
	head, _ := items[0].(Symbol)
	name := head.content
	if _, err := env.Lookup(name); err == nil {
		name = ""
	}
	start := 0
	sequence := false
	switch name {
	case "quote":
		return code, nil
	case "quasiquote":
		if len(items) != 2 {
			return nil, fmt.Errorf("quasiquote expects one argument")
		}
		value, err := expandTemplate(items[1], env, 1, depth, make(map[Expr]bool))
		if err != nil {
			return nil, err
		}
		return makeList(head, value), nil
	case "define", "defmacro", "lambda":
		sequence = true
		if len(items) < 3 {
			return nil, fmt.Errorf("%s: missing body", name)
		}
		start = 2
		env = NewEnvironment(env)
		formals := items[1]
		if name == "defmacro" {
			if len(items) < 4 {
				return nil, fmt.Errorf("defmacro: missing body")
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
			return nil, err
		}
		for _, param := range params {
			mask(env, param)
		}
	case "let", "let*", "letrec":
		sequence = true
		env, start, err = expandBindings(items, env, depth)
		if err != nil {
			return nil, err
		}
	case "set!":
		start = 2
	case "cond":
		for i := 1; i < len(items); i++ {
			clause, err := unpack(items[i])
			if err != nil {
				return nil, err
			}
			for j, part := range clause {
				clause[j], err = expandTree(part, env, depth)
				if err != nil {
					return nil, err
				}
			}
			items[i] = makeList(clause...)
		}
		return makeList(items...), nil
	case "begin":
		sequence = true
		env = NewEnvironment(env)
		start = 1
	}
	for i := start; i < len(items); i++ {
		items[i], err = expandTree(items[i], env, depth)
		if err != nil {
			return nil, err
		}
		if sequence {
			maskDefinition(env, items[i])
		}
	}
	return makeList(items...), nil
}

// Initializers see the outer scope in let, earlier bindings in let*,
// and all bindings in letrec. A named let masks its name only in the body.
func expandBindings(items []Expr, env *Environment, depth int) (*Environment, int, error) {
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
		return nil, 0, fmt.Errorf("%s: missing body", name)
	}
	bindings, err := unpack(items[start-1])
	if err != nil {
		return nil, 0, err
	}
	if name == "letrec" {
		for _, binding := range bindings {
			sym, _, err := parseBinding(binding)
			if err != nil {
				return nil, 0, err
			}
			mask(local, sym)
		}
	}
	for i, binding := range bindings {
		sym, rhs, err := parseBinding(binding)
		if err != nil {
			return nil, 0, err
		}
		scope := local
		if name == "let" {
			scope = env
		}
		rhs, err = expandTree(rhs, scope, depth)
		if err != nil {
			return nil, 0, err
		}
		bindings[i] = makeList(sym, rhs)
		mask(local, sym)
	}
	items[start-1] = makeList(bindings...)
	return local, start, nil
}

func mask(env *Environment, v Expr) {
	if sym, ok := v.(Symbol); ok {
		env.Define(sym.content, nil)
	}
}

func maskDefinition(env *Environment, code Expr) {
	p, ok := code.(*Pair)
	if !ok || p.car != (Symbol{"define"}) && p.car != (Symbol{"defmacro"}) {
		return
	}
	if _, err := env.Lookup(p.car.(Symbol).content); err == nil {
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

// Only unquoted positions at the matching nesting level contain executable code.
func expandTemplate(v Expr, env *Environment, level, depth int, path map[Expr]bool) (Expr, error) {
	switch v.(type) {
	case *Pair, *Vector:
		if path[v] {
			return nil, fmt.Errorf("cyclic quasiquote")
		}
		path[v] = true
		defer delete(path, v)
	default:
		return v, nil
	}
	if vector, ok := v.(*Vector); ok {
		values := make([]Expr, len(vector.elements))
		for i, item := range vector.elements {
			value, err := expandTemplate(item, env, level, depth, path)
			if err != nil {
				return nil, err
			}
			values[i] = value
		}
		return &Vector{values}, nil
	}
	p := v.(*Pair)
	if sym, ok := p.car.(Symbol); ok {
		switch sym.content {
		case "quasiquote", "unquote", "unquote-splicing":
			arg, ok := p.cdr.(*Pair)
			if !ok || arg.cdr != (Nil{}) {
				return nil, fmt.Errorf("%s expects one argument", sym.content)
			}
			if sym.content == "quasiquote" {
				level++
			} else {
				level--
			}
			var value Expr
			var err error
			if level == 0 {
				value, err = expandTree(arg.car, env, depth)
			} else {
				value, err = expandTemplate(arg.car, env, level, depth, path)
			}
			if err != nil {
				return nil, err
			}
			return makeList(sym, value), nil
		}
	}
	a, err := expandTemplate(p.car, env, level, depth, path)
	if err != nil {
		return nil, err
	}
	d, err := expandTemplate(p.cdr, env, level, depth, path)
	if err != nil {
		return nil, err
	}
	return &Pair{a, d}, nil
}
