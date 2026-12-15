package main

import (
	"fmt"
	"slices"
	"strings"
)

// Brackets survive quote and macro expansion as a distinct binding target.
type pattern struct{ names []Expr }

func (*pattern) exprNode() {}
func (p *pattern) Print() string {
	parts := make([]string, len(p.names))
	for i, v := range p.names {
		if sym, ok := v.(Symbol); ok {
			parts[i] = sym.content
		} else {
			parts[i] = Print(v)
		}
	}
	return "[" + strings.Join(parts, " ") + "]"
}

func (p *pattern) validate(seen map[string]bool) error {
	for _, v := range p.names {
		sym, ok := v.(Symbol)
		if !ok || sym.content == "&rest" {
			return fmt.Errorf("destructuring requires variable names")
		}
		if sym.content == "_" {
			continue
		}
		if seen[sym.key()] {
			return fmt.Errorf("duplicate binding %s", sym.content)
		}
		seen[sym.key()] = true
	}
	return nil
}

func (p *pattern) match(v Expr) ([]Expr, error) {
	xs := spread(v)
	if len(xs) != len(p.names) {
		return nil, fmt.Errorf("destructuring: expected %d values, got %d", len(p.names), len(xs))
	}
	return xs, nil
}

func (p *pattern) bind(env *Environment, xs []Expr) {
	for i, v := range p.names {
		name := v.(Symbol).key()
		if name != "_" {
			env.Define(name, xs[i])
		}
	}
}

func (p *pattern) assign(rhs Expr, env *Environment, update bool) evalStep {
	if err := p.validate(make(map[string]bool)); err != nil {
		return finish(nil, err)
	}
	scopes := make([]*Environment, len(p.names))
	keys := make([]string, len(p.names))
	if update {
		// Resolve every destination before any RHS side effects.
		for i, v := range p.names {
			name := v.(Symbol).key()
			if name == "_" {
				continue
			}
			scope, key := env.binding(v.(Symbol))
			keys[i] = key
			if scope == nil {
				return finish(nil, fmt.Errorf("unbound variable: %s", Print(v)))
			}
			scopes[i] = scope
		}
	}
	return await("destructure", tailEval(rhs, env), func(v Expr) evalStep {
		xs, err := p.match(v)
		if err != nil {
			return finish(nil, err)
		}
		if update {
			for i, scope := range scopes {
				if scope != nil {
					scope.Define(keys[i], xs[i])
				}
			}
		} else {
			p.bind(env, xs)
		}
		return returned(Symbol{content: "ok"})
	})
}

// Ordinary parameters stay delayed. Demand only pattern arguments and
// allocate the body scope once all matches have succeeded.
func bindBody(env *Environment, names, vals, body []Expr) evalStep {
	if !slices.ContainsFunc(names, isPattern) {
		local, err := env.Extend(names, vals)
		if err != nil {
			return finish(nil, err)
		}
		return tailSequence(body, local)
	}
	seen := make(map[string]bool)
	for _, name := range names {
		if p, ok := name.(*pattern); ok {
			if err := p.validate(seen); err != nil {
				return finish(nil, err)
			}
		} else {
			key := name.(Symbol).key()
			if seen[key] {
				return finish(nil, fmt.Errorf("duplicate binding %s", key))
			}
			seen[key] = true
		}
	}
	var advance func(int, [][]Expr) evalStep
	advance = func(i int, matched [][]Expr) evalStep {
		for ; i < len(names); i++ {
			if p, ok := names[i].(*pattern); ok {
				return await("pattern argument", returned(vals[i]), func(v Expr) evalStep {
					xs, err := p.match(v)
					if err != nil {
						return finish(nil, err)
					}
					next := slices.Clone(matched)
					next[i] = xs
					return advance(i+1, next)
				})
			}
		}
		local := NewEnvironment(env)
		for i, name := range names {
			if p, ok := name.(*pattern); ok {
				p.bind(local, matched[i])
			} else {
				local.Define(name.(Symbol).key(), vals[i])
			}
		}
		return tailSequence(body, local)
	}
	return advance(0, make([][]Expr, len(names)))
}

func isPattern(v Expr) bool { _, ok := v.(*pattern); return ok }

// Normalize the long forms once, sharing validation and binding semantics.
func valuesForm(name string, args []Expr) (string, []Expr, error) {
	if len(args) < 2 {
		return "", nil, fmt.Errorf("%s expects bindings and a body", name)
	}
	out := slices.Clone(args)
	if name == "define-values" {
		names, err := unpack(args[0])
		if err != nil {
			return "", nil, err
		}
		out[0] = &pattern{names}
		return "define", out, nil
	}
	bindings, err := unpack(args[0])
	if err != nil {
		return "", nil, err
	}
	for i, b := range bindings {
		pair, err := unpack(b)
		if err != nil || len(pair) != 2 {
			return "", nil, fmt.Errorf("let-values expects (names expression) bindings")
		}
		names, err := unpack(pair[0])
		if err != nil {
			return "", nil, err
		}
		bindings[i] = makeList(&pattern{names}, pair[1])
	}
	out[0] = makeList(bindings...)
	return "let", out, nil
}
