package main

import "fmt"

// Collect each input once, in order. A callback runs as a child of the
// current machine. Only its result frame advances the iteration.
func sequenceCall(name string, args []Expr, env *Environment) evalStep {
	offset := 1
	switch name {
	case "filter":
		if len(args) != 2 {
			return finish(nil, fmt.Errorf("filter expects a procedure and a list"))
		}
	case "fold":
		if len(args) != 3 {
			return finish(nil, fmt.Errorf("fold expects three arguments"))
		}
		offset = 2
	default:
		if len(args) < 2 {
			return finish(nil, fmt.Errorf("%s expects a procedure and at least one list", name))
		}
	}
	vector := name == "vector-map" || name == "vector-for-each"
	inputs := make([][]Expr, len(args)-offset)
	var proc, acc Expr
	var collect func(int) evalStep
	collect = func(i int) evalStep {
		if i == len(args) {
			return iterate(name, proc, acc, inputs, env)
		}
		return await(name+" input", tailEval(args[i], env), func(v Expr) evalStep {
			switch {
			case i == 0:
				proc = v
			case i < offset:
				acc = v
			default:
				j := i - offset
				if vector {
					x, ok := v.(*Vector)
					if !ok {
						return finish(nil, fmt.Errorf("%s expects a vector at argument %d", name, i+1))
					}
					inputs[j] = x.elements
				} else {
					list, err := unpack(v)
					if err != nil {
						return finish(nil, fmt.Errorf("%s expects a list at argument %d: %w", name, i+1, err))
					}
					inputs[j] = list
				}
				if j > 0 && len(inputs[j]) != len(inputs[0]) {
					return finish(nil, fmt.Errorf("%s expects sequences of equal length", name))
				}
			}
			return collect(i + 1)
		})
	}
	return collect(0)
}

func iterate(name string, proc, acc Expr, inputs [][]Expr, env *Environment) evalStep {
	var results []Expr
	var advance func(int) evalStep
	advance = func(i int) evalStep {
		if i == len(inputs[0]) {
			switch name {
			case "fold":
				return returned(acc)
			case "for-each", "vector-for-each":
				return returned(nil)
			case "vector-map":
				return returned(&Vector{results})
			default:
				return returned(makeList(results...))
			}
		}
		row := make([]Expr, 0, len(inputs)+1)
		if name == "fold" {
			row = append(row, acc)
		}
		for _, xs := range inputs {
			row = append(row, xs[i])
		}
		return await(name, tailValues(proc, row, env), func(v Expr) evalStep {
			switch name {
			case "filter":
				if isTrue(v) {
					results = append(results, row[0])
				}
			case "fold":
				acc = v
			case "map", "vector-map":
				results = append(results, v)
			}
			return advance(i + 1)
		})
	}
	return advance(0)
}
