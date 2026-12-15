package main

import (
	"embed"
	"fmt"
	"slices"
)

//go:embed stdlib/*.scm
var library embed.FS

func loadLibrary(builtins *Environment) (*Environment, error) {
	env := NewEnvironment(builtins)
	// Keep the dependency order explicit. Control macros use list searches.
	for _, path := range []string{
		"stdlib/base.scm",
		"stdlib/list.scm",
		"stdlib/functional.scm",
		"stdlib/number.scm",
		"stdlib/control.scm",
	} {
		data, err := library.ReadFile(path)
		if err != nil {
			return nil, err
		}
		if err := loadForms(env, path, string(data)); err != nil {
			return nil, err
		}
	}
	return NewEnvironment(env), nil
}

func loadForms(env *Environment, path, source string) error {
	lexer := Lexer{input: source}
	parser := Parser{tokens: lexer.GetToken()}
	for i := 1; parser.position < len(parser.tokens); i++ {
		form, err := parser.Parse()
		if err == nil && form != nil {
			_, err = actualValue(form, env)
		}
		if err != nil {
			return fmt.Errorf("%s form %d: %w", path, i, err)
		}
	}
	return nil
}

func primitive(env *Environment, name string, n int, f func([]Expr) (Expr, error)) {
	env.Define(name, Action{name, func(args []Expr) (Expr, error) {
		if len(args) != n {
			return nil, fmt.Errorf("%s expects %d arguments", name, n)
		}
		return f(args)
	}})
}

func registerBase(env *Environment) {
	primitive(env, "procedure?", 1, func(a []Expr) (Expr, error) {
		switch a[0].(type) {
		case Procedure, Action, contextualAction:
			return truth(true), nil
		}
		return truth(false), nil
	})
	primitive(env, "eqv?", 2, func(a []Expr) (Expr, error) { return truth(equivalent(a[0], a[1])), nil })
	primitive(env, "equal?", 2, func(a []Expr) (Expr, error) {
		ok, err := structuralEqual(a[0], a[1])
		return truth(ok), err
	})
	primitive(env, "vector-fill!", 2, func(a []Expr) (Expr, error) {
		v, ok := a[0].(*Vector)
		if !ok {
			return nil, fmt.Errorf("vector-fill! expects a vector")
		}
		for i := range v.elements {
			v.elements[i] = a[1]
		}
		return Symbol{"ok"}, nil
	})
}

func equivalent(a, b Expr) bool {
	x, xok := a.(Number)
	y, yok := b.(Number)
	if xok && yok {
		return normalized(x.value) == normalized(y.value)
	}
	return sameObject(a, b)
}

func normalized(v Value) Value {
	if r, ok := v.(Rational); ok {
		return Reduce(r.simp())
	}
	return v
}

// Track pairs of nodes, not individual objects. Sharing may differ between
// structurally equal graphs. Only aggregate pointers are used as map keys.
func structuralEqual(a, b Expr) (bool, error) {
	type comparison struct{ left, right Expr }
	pending := []comparison{{a, b}}
	seen := make(map[comparison]bool)
	for len(pending) > 0 {
		i := len(pending) - 1
		c := pending[i]
		pending = pending[:i]
		l, err := forceValue(c.left)
		if err != nil {
			return false, err
		}
		r, err := forceValue(c.right)
		if err != nil {
			return false, err
		}
		if equivalent(l, r) {
			continue
		}
		key := comparison{l, r}
		switch x := l.(type) {
		case *String:
			y, ok := r.(*String)
			if !ok || !slices.Equal(x.chars, y.chars) {
				return false, nil
			}
		case *Pair:
			y, ok := r.(*Pair)
			if !ok {
				return false, nil
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			pending = append(pending, comparison{x.cdr, y.cdr}, comparison{x.car, y.car})
		case *Vector:
			y, ok := r.(*Vector)
			if !ok || len(x.elements) != len(y.elements) {
				return false, nil
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			for j := len(x.elements) - 1; j >= 0; j-- {
				pending = append(pending, comparison{x.elements[j], y.elements[j]})
			}
		default:
			return false, nil
		}
	}
	return true, nil
}
