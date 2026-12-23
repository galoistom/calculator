package scheme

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
	var collect func(int, Expr, Expr, [][]Expr) evalStep
	collect = func(i int, proc, acc Expr, inputs [][]Expr) evalStep {
		if i == len(args) {
			return iterate(name, proc, acc, inputs, env)
		}
		return await(name+" input", tailEval(args[i], env), func(v Expr) evalStep {
			switch {
			case i == 0:
				return collect(i+1, v, acc, inputs)
			case i < offset:
				return collect(i+1, proc, v, inputs)
			default:
				j := i - offset
				var row []Expr
				if vector {
					x, ok := v.(*Vector)
					if !ok {
						return finish(nil, fmt.Errorf("%s expects a vector at argument %d", name, i+1))
					}
					row = x.elements
				} else {
					list, err := unpack(v)
					if err != nil {
						return finish(nil, fmt.Errorf("%s expects a list at argument %d: %w", name, i+1, err))
					}
					row = list
				}
				if j > 0 && len(row) != len(inputs[0]) {
					return finish(nil, fmt.Errorf("%s expects sequences of equal length", name))
				}
				return collect(i+1, proc, acc, append(inputs[:j:j], row))
			}
		})
	}
	return collect(0, nil, nil, nil)
}

func iterate(name string, proc, acc Expr, inputs [][]Expr, env *Environment) evalStep {
	var advance func(int, Expr, *collected) evalStep
	advance = func(i int, acc Expr, results *collected) evalStep {
		if i == len(inputs[0]) {
			switch name {
			case "fold":
				return returned(acc)
			case "for-each", "vector-for-each":
				return returned(nil)
			case "vector-map":
				return returned(&Vector{results.slice()})
			default:
				return returned(makeList(results.slice()...))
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
					return advance(i+1, acc, results.add(row[0]))
				}
			case "fold":
				return advance(i+1, v, results)
			case "map", "vector-map":
				return advance(i+1, acc, results.add(v))
			}
			return advance(i+1, acc, results)
		})
	}
	return advance(0, acc, nil)
}
