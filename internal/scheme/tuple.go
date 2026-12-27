package scheme

import "fmt"

// Tuple slots are immutable. Objects held in the slots retain their identity.
type Tuple struct{ elements []Expr }

func (*Tuple) exprNode()       {}
func (t *Tuple) Print() string { return diagnosticValue(t) }

func pack(values []Expr) Expr {
	if len(values) == 1 {
		return values[0]
	}
	return &Tuple{values}
}

func spread(v Expr) []Expr {
	if t, ok := v.(*Tuple); ok {
		return t.elements
	}
	return []Expr{v}
}

func registerTuples(env *Environment) {
	env.Define("values", Action{name: "values", arity: -1, f: func(a []Expr) (Expr, error) { return pack(a), nil }})
	env.Define("tuple", Action{name: "tuple", arity: -1, f: func(a []Expr) (Expr, error) { return &Tuple{a}, nil }})
	primitive(env, "tuple?", 1, func(a []Expr) (Expr, error) { _, ok := a[0].(*Tuple); return truth(ok), nil })
	primitive(env, "list->tuple", 1, func(a []Expr) (Expr, error) {
		xs, err := unpack(a[0])
		if err != nil {
			return nil, fmt.Errorf("list->tuple: %w", err)
		}
		return &Tuple{xs}, nil
	})
	for name, n := range map[string]int{"tuple-ref": 2, "tuple-length": 1, "tuple->list": 1} {
		primitive(env, name, n, func(a []Expr) (Expr, error) {
			t, ok := a[0].(*Tuple)
			if !ok {
				return nil, fmt.Errorf("%s expects a tuple", name)
			}
			switch name {
			case "tuple-length":
				return integer(len(t.elements)), nil
			case "tuple->list":
				return makeList(t.elements...), nil
			}
			i, err := indexValue(name, a[1])
			if err != nil {
				return nil, err
			}
			if i >= len(t.elements) {
				return nil, fmt.Errorf("tuple-ref: index %d out of range", i)
			}
			return t.elements[i], nil
		})
	}
	env.Define("call-with-values", contextualAction{"call-with-values", func(args []Expr, caller *Environment) evalStep {
		if len(args) != 2 {
			return finish(nil, fmt.Errorf("call-with-values expects two procedures"))
		}
		return arguments("call-with-values", args, caller, func(a []Expr) evalStep {
			return await("producer", tailValues(a[0], nil, caller), func(v Expr) evalStep { return tailValues(a[1], spread(v), caller) })
		})
	}})
}
