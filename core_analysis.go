package main

import "fmt"

// BindingID is local to one analysis. Zero denotes a dynamic reference.
type BindingID int
type CoreReference struct {
	Name        string
	ID          BindingID
	Declaration bool
	Origin      *Origin
}
type bindingSite struct {
	scope *Environment
	key   string
}
type coreAnalysis struct {
	ids  map[bindingSite]BindingID
	refs []CoreReference
}

// AnalyzeCore validates the seven special forms and resolves identifiers in
// evaluation order. Keep occurrence data separate from mutable Lisp values.
func AnalyzeCore(code Expr, env *Environment) ([]CoreReference, error) {
	if cyclicCode(code) {
		return nil, fmt.Errorf("cyclic core code")
	}
	a := coreAnalysis{ids: make(map[bindingSite]BindingID)}
	if err := a.visit(code, NewEnvironment(env), nil, 0); err != nil {
		return nil, err
	}
	return a.refs, nil
}

func (a *coreAnalysis) record(s Symbol, env *Environment, decl bool, o *Origin) {
	if decl {
		env.defineSymbol(s, nil)
	}
	scope, key := env.binding(s)
	site := bindingSite{scope, key}
	id := a.ids[site]
	if scope != nil && id == 0 {
		id = BindingID(len(a.ids) + 1)
		a.ids[site] = id
	}
	a.refs = append(a.refs, CoreReference{s.content, id, decl, o})
}

func (a *coreAnalysis) target(v Expr, env *Environment, decl bool, o *Origin) error {
	switch x := v.(type) {
	case Symbol:
		a.record(x, env, decl, o)
	case *pattern:
		if err := x.validate(make(map[string]bool)); err != nil {
			return o.wrap(err)
		}
		for _, name := range x.names {
			if !named(name, "_") {
				a.record(name.(Symbol), env, decl, o)
			}
		}
	default:
		return o.wrap(fmt.Errorf("expected a binding target"))
	}
	return nil
}

func (a *coreAnalysis) visit(v Expr, env *Environment, o *Origin, depth int) error {
	if depth >= 512 {
		return o.wrap(fmt.Errorf("core syntax depth limit exceeded"))
	}
	switch x := v.(type) {
	case Symbol:
		a.record(x, env, false, o)
		return nil
	case Nil, *pattern, nil:
		return o.wrap(fmt.Errorf("invalid core expression"))
	case *Pair:
		if x.origin != nil {
			o = x.origin
		}
	default:
		return nil
	}
	xs, err := unpack(v)
	if err != nil {
		return o.wrap(err)
	}
	args := xs[1:]
	name := ""
	if head, ok := xs[0].(Symbol); ok {
		op, err := env.lookupSymbol(head)
		if _, macro := op.(Macro); macro {
			return o.wrap(fmt.Errorf("unexpanded macro %s", head.content))
		}
		if err != nil && isKeyword(head) {
			name = head.content
		}
	}
	arity := func(n int) error {
		return o.wrap(fmt.Errorf("core %s expects %d operands, got %d", name, n, len(args)))
	}
	switch name {
	case "quote":
		if len(args) != 1 {
			return arity(1)
		}
		return nil
	case "if":
		if len(args) != 3 {
			return arity(3)
		}
	case "begin":
		if len(args) == 0 {
			return o.wrap(fmt.Errorf("empty core begin"))
		}
	case "define", "set!":
		if len(args) != 2 {
			return arity(2)
		}
		if err := a.target(args[0], env, name == "define", o); err != nil {
			return err
		}
		args = args[1:]
	case "lambda":
		if len(args) != 2 {
			return arity(2)
		}
		params, err := parameters(args[0])
		if err != nil {
			return o.wrap(err)
		}
		env = NewEnvironment(env)
		for _, param := range params {
			if named(param, "&rest") {
				continue
			}
			if err := a.target(param, env, true, o); err != nil {
				return err
			}
		}
		args = args[1:]
	case "letrec":
		if len(args) != 2 {
			return arity(2)
		}
		bindings, err := unpack(args[0])
		if err != nil {
			return o.wrap(err)
		}
		env = NewEnvironment(env)
		for i, b := range bindings {
			id, rhs, err := parseBinding(b)
			if err != nil {
				return o.wrap(err)
			}
			if env.hasLocal(id.key()) {
				return o.wrap(fmt.Errorf("duplicate letrec binding %s", id.content))
			}
			a.record(id, env, true, o)
			bindings[i] = rhs
		}
		args = append(bindings, args[1])
	case "":
		args = xs
	default:
		return o.wrap(fmt.Errorf("non-core syntax %s", name))
	}
	for _, arg := range args {
		scope := env
		if name == "if" || name == "" {
			scope = NewEnvironment(env)
		}
		if err := a.visit(arg, scope, o, depth+1); err != nil {
			return err
		}
	}
	return nil
}
