package main

import "fmt"

func evalQuasi(e Expr, depth int, env *Environment) (Expr, error) {
	return quasi(e, depth, env, make(map[Expr]bool))
}

func quasi(e Expr, depth int, env *Environment, path map[Expr]bool) (Expr, error) {
	switch e.(type) {
	case *Pair, *Vector:
		if path[e] {
			return nil, fmt.Errorf("cyclic quasiquote")
		}
		path[e] = true
		defer delete(path, e)
	default:
		return e, nil
	}
	if v, ok := e.(*Vector); ok {
		var out []Expr
		for _, item := range v.elements {
			value, err := quasi(item, depth, env, path)
			if err != nil {
				return nil, err
			}
			if s, ok := value.(*splice); ok {
				out = append(out, s.args...)
			} else {
				out = append(out, value)
			}
		}
		return &Vector{out}, nil
	}
	p := e.(*Pair)
	if sym, ok := p.car.(Symbol); ok {
		switch sym.content {
		case "unquote", "unquote-splicing", "quasiquote":
			arg, ok := p.cdr.(*Pair)
			if !ok || arg.cdr != (Nil{}) {
				return nil, fmt.Errorf("%s requires exactly one argument", sym.content)
			}
			if sym.content == "quasiquote" {
				depth++
			} else {
				depth--
			}
			if depth == 0 {
				value, err := actualValue(arg.car, env)
				if err != nil || sym.content == "unquote" {
					return value, err
				}
				items, err := unpack(value)
				if err != nil {
					return nil, fmt.Errorf("unquote-splicing requires a list: %w", err)
				}
				return &splice{items}, nil
			}
			inner, err := quasi(arg.car, depth, env, path)
			if err != nil {
				return nil, err
			}
			return makeList(sym, inner), nil
		}
	}
	head, err := quasi(p.car, depth, env, path)
	if err != nil {
		return nil, err
	}
	tail, err := quasi(p.cdr, depth, env, path)
	if err != nil {
		return nil, err
	}
	if _, ok := tail.(*splice); ok {
		return nil, fmt.Errorf("unquote-splicing is not allowed in a dotted tail")
	}
	if s, ok := head.(*splice); ok {
		return prepend(s.args, tail), nil
	}
	return &Pair{head, tail}, nil
}
