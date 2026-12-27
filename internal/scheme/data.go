package scheme

import "fmt"

// The family and constructor pointers are nominal identities. Only the
// matcher can project fields, and it returns a fresh list of captures.
type dataFamily struct {
	name        Symbol
	declaration *Pair
}
type dataProc struct {
	Action
	family      *dataFamily
	constructor bool
}
type dataValue struct {
	tag    *dataProc
	fields []Expr
}

func (*dataValue) exprNode()       {}
func (v *dataValue) Print() string { return diagnosticValue(v) }

func registerData(env *Environment) {
	primitive(env, "data-declarations", 2, dataDeclarations)
	env.Define("data-fields", contextualAction{"data-fields", func(args []Expr, env *Environment) evalStep {
		if len(args) != 2 {
			return finish(nil, fmt.Errorf("data-fields expects a constructor and value"))
		}
		id, ok := args[0].(Symbol)
		value, err := env.lookupSymbol(id)
		tag, valid := value.(*dataProc)
		if !ok || err != nil || !valid || !tag.constructor {
			return finish(nil, fmt.Errorf("match: invalid pattern %s", Print(args[0])))
		}
		return await("data-fields", tailEval(args[1], env), func(value Expr) evalStep {
			v, ok := value.(*dataValue)
			if !ok || v.tag != tag {
				return returned(Boolean(false))
			}
			return returned(makeList(v.fields...))
		})
	}})
}

func dataDeclarations(args []Expr) (Expr, error) {
	spec := args[0]
	name := spec
	if p, ok := spec.(*Pair); ok {
		name = p.car
	}
	id, ok := name.(Symbol)
	rows, err := unpack(args[1])
	if !ok || err != nil || len(rows) == 0 {
		return nil, fmt.Errorf("define-data expects a name and constructors")
	}
	family := &dataFamily{name: id}
	defs := []Expr{typedKeyword("begin")}
	seen := map[string]bool{}
	add := func(s Symbol, n int, ctor bool, f func([]Expr) (Expr, error)) (*dataProc, error) {
		if seen[s.content] {
			return nil, fmt.Errorf("duplicate data binding %s", s.content)
		}
		seen[s.content] = true
		fn := &dataProc{family: family, constructor: ctor, Action: Action{name: s.content, arity: n, f: func(a []Expr) (Expr, error) {
			if len(a) != n {
				return nil, fmt.Errorf("%s expects %d arguments", s.content, n)
			}
			return f(a)
		}}}
		defs = append(defs, makeList(typedKeyword("define"), s, fn))
		return fn, nil
	}
	predicate := func(s Symbol, tag *dataProc) error {
		s.content += "?"
		_, err := add(s, 1, false, func(a []Expr) (Expr, error) {
			v, ok := a[0].(*dataValue)
			return truth(ok && v.tag.family == family && (tag == nil || v.tag == tag)), nil
		})
		return err
	}
	if err := predicate(id, nil); err != nil {
		return nil, err
	}
	for i, row := range rows {
		var parts []Expr
		if b, ok := row.(*pattern); ok {
			parts = b.names
		} else {
			parts, err = unpack(row)
		}
		if err != nil || len(parts) == 0 {
			return nil, fmt.Errorf("invalid data constructor")
		}
		s, ok := parts[0].(Symbol)
		if !ok {
			return nil, fmt.Errorf("invalid constructor name")
		}
		switch s.content {
		case "quote", "quasiquote", "==", "var", "cons", "list", "list*", "list-rest", "tuple", "vector", "and", "or", "not", "?", "app":
			return nil, fmt.Errorf("reserved match pattern name %s", s.content)
		}
		var tag *dataProc
		tag, err = add(s, len(parts)-1, true, func(fields []Expr) (Expr, error) {
			return &dataValue{tag, fields}, nil
		})
		if err != nil {
			return nil, err
		}
		if s.content != id.content {
			if err := predicate(s, tag); err != nil {
				return nil, err
			}
		} else if len(rows) != 1 {
			return nil, fmt.Errorf("ambiguous predicate %s?", s.content)
		}
		rows[i] = makeList(parts...)
	}
	family.declaration = makeList(Symbol{content: "define-data"}, spec, makeList(rows...)).(*Pair)
	return makeList(defs...), nil
}
