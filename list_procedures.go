package main

import (
	"errors"
	"fmt"
)

func evalListCall(name string, args []Expr, env *Environment) (Expr, error) {
	if len(args) < 2 {
		return nil, fmt.Errorf("%s expects a procedure and at least one list", name)
	}
	proc, err := actualValue(args[0], env)
	if err != nil {
		return nil, err
	}
	vector := name == "vector-map" || name == "vector-for-each"
	collect := name == "map" || name == "vector-map"
	lists := make([][]Expr, len(args)-1)
	for i, arg := range args[1:] {
		value, err := actualValue(arg, env)
		if err != nil {
			return nil, err
		}
		if vector {
			v, ok := value.(*Vector)
			if !ok {
				return nil, fmt.Errorf("%s expects a vector at argument %d", name, i+2)
			}
			lists[i] = v.elements
		} else {
			lists[i], err = unpack(value)
			if err != nil {
				return nil, fmt.Errorf("%s expects a list at argument %d: %w", name, i+2, err)
			}
		}
		if i > 0 && len(lists[i]) != len(lists[0]) {
			return nil, fmt.Errorf("%s expects sequences of equal length", name)
		}
	}
	var results []Expr
	if collect {
		results = make([]Expr, len(lists[0]))
	}
	for i := range lists[0] {
		row := make([]Expr, len(lists))
		for j, list := range lists {
			row[j] = list[i]
		}
		result, err := applyValues(proc, row, env)
		if err != nil {
			return nil, err
		}
		result, err = forceValue(result)
		if err != nil {
			return nil, err
		}
		if collect {
			results[i] = result
		}
	}
	if !collect {
		return nil, nil
	}
	if vector {
		return &Vector{results}, nil
	}
	return makeList(results...), nil
}

func evalFilter(args []Expr, env *Environment) (Expr, error) {
	if len(args) != 2 {
		return nil, errors.New("filter expects a procedure and a list")
	}
	proc, err := actualValue(args[0], env)
	if err != nil {
		return nil, err
	}
	xs, err := actualValue(args[1], env)
	if err != nil {
		return nil, err
	}
	l, err := unpack(xs)
	if err != nil {
		return nil, errors.New("filter expects a list")
	}

	res := []Expr{}
	for _, k := range l {
		r, err := applyValues(proc, []Expr{k}, env)
		if err != nil {
			return nil, err
		}
		r, err = forceValue(r)
		if err != nil {
			return nil, err
		}
		b, err := evalTrue(r)
		if err != nil {
			return nil, err
		}
		if b {
			res = append(res, k)
		}
	}
	return makeList(res...), nil
}

func evalFold(args []Expr, env *Environment) (Expr, error) {
	if len(args) != 3 {
		return nil, fmt.Errorf("wrong number of arguments of fold, need 3, get %d", len(args))
	}
	proc, err := actualValue(args[0], env)
	if err != nil {
		return nil, err
	}
	init, err := actualValue(args[1], env)
	if err != nil {
		return nil, err
	}
	plist, err := actualValue(args[2], env)
	if err != nil {
		return nil, err
	}
	list, err := unpack(plist)
	if err != nil {
		return nil, fmt.Errorf("fold expects a list as its third argument, got %T", plist)
	}
	for _, k := range list {
		init, err = applyValues(proc, []Expr{init, k}, env)
		if err != nil {
			return nil, err
		}
		init, err = forceValue(init)
		if err != nil {
			return nil, err
		}
	}
	return init, nil
}
