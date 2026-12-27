package scheme

import (
	"fmt"
	"slices"
	"strconv"
)

// Vector is a fixed-length, mutable sequence with identity and indexed access.
type Vector struct{ elements []Expr }

func (*Vector) exprNode()       {}
func (v *Vector) Print() string { return diagnosticValue(v) }

func indexValue(name string, v Expr) (int, error) {
	if n, ok := v.(Number); ok {
		if n.exact() && n.integer() && n.re.Sign() >= 0 && n.re.Num().BitLen() < strconv.IntSize {
			return int(n.re.Num().Int64()), nil
		}
	}
	return 0, fmt.Errorf("%s expects a non-negative exact integer index", name)
}

func registerVectors(env *Environment) {
	for _, name := range []string{"vector", "vector?", "make-vector", "vector-length", "vector-ref", "vector-set!", "vector-copy", "vector->list", "list->vector"} {
		env.Define(name, Action{name: name, arity: -1, f: func(args []Expr) (Expr, error) { return vectorOp(name, args) }})
	}
}

func vectorOp(name string, args []Expr) (Expr, error) {
	switch name {
	case "vector":
		return &Vector{args}, nil
	case "list->vector":
		if len(args) != 1 {
			return nil, fmt.Errorf("list->vector expects one list")
		}
		items, err := unpack(args[0])
		if err != nil {
			return nil, fmt.Errorf("list->vector: %w", err)
		}
		return &Vector{items}, nil
	case "vector?":
		if len(args) != 1 {
			return nil, fmt.Errorf("vector? expects one argument")
		}
		_, ok := args[0].(*Vector)
		return truth(ok), nil
	case "make-vector":
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("make-vector expects a length and optional fill value")
		}
		n, err := indexValue(name, args[0])
		if err != nil {
			return nil, err
		}
		if n > 1<<24 {
			return nil, fmt.Errorf("make-vector: length exceeds maximum of %d", 1<<24)
		}
		var fill Expr = Boolean(false)
		if len(args) == 2 {
			fill = args[1]
		}
		elements := make([]Expr, n)
		for i := range elements {
			elements[i] = fill
		}
		return &Vector{elements}, nil
	}
	if len(args) == 0 {
		return nil, fmt.Errorf("%s expects a vector", name)
	}
	v, ok := args[0].(*Vector)
	if !ok {
		return nil, fmt.Errorf("%s expects a vector", name)
	}
	switch name {
	case "vector->list":
		if len(args) != 1 {
			return nil, fmt.Errorf("vector->list expects one vector")
		}
		return makeList(v.elements...), nil
	case "vector-length":
		if len(args) != 1 {
			return nil, fmt.Errorf("vector-length expects one argument")
		}
		return integer(len(v.elements)), nil
	case "vector-copy":
		if len(args) > 3 {
			return nil, fmt.Errorf("vector-copy expects a vector and optional start and end")
		}
		bounds := [2]int{0, len(v.elements)}
		for i, a := range args[1:] {
			n, err := indexValue(name, a)
			if err != nil {
				return nil, err
			}
			bounds[i] = n
		}
		if bounds[0] > bounds[1] || bounds[1] > len(v.elements) {
			return nil, fmt.Errorf("vector-copy: index out of bounds")
		}
		return &Vector{slices.Clone(v.elements[bounds[0]:bounds[1]])}, nil
	}
	if (name == "vector-ref" && len(args) != 2) || (name == "vector-set!" && len(args) != 3) {
		return nil, fmt.Errorf("%s: wrong number of arguments", name)
	}
	i, err := indexValue(name, args[1])
	if err != nil {
		return nil, err
	}
	if i >= len(v.elements) {
		return nil, fmt.Errorf("%s: index out of bounds", name)
	}
	if name == "vector-set!" {
		v.elements[i] = args[2]
		return Symbol{content: "ok"}, nil
	}
	return v.elements[i], nil
}
