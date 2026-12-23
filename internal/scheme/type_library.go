package scheme

import "fmt"

// The solver has a private scope and ID supply per interpreter. Only
// operations on external type syntax are part of the Scheme library.
func typeHost(standard *Environment) *Environment {
	env := NewEnvironment(standard)
	primitive(env, "cyclic-type?", 1, func(a []Expr) (Expr, error) { return truth(cyclicCode(a[0])), nil })
	for _, name := range []string{"type-conflict", "check-conflict"} {
		strictSteps(env, name, func(a []Expr) evalStep {
			if len(a) != 4 {
				return finish(nil, fmt.Errorf("type-conflict expects a source, reason and two types"))
			}
			var origin *Origin
			if p, ok := a[0].(*Pair); ok {
				origin = p.origin
			}
			return renderStep(a[2], writeMode, func(left string) evalStep {
				return renderStep(a[3], writeMode, func(right string) evalStep {
					if name == "check-conflict" {
						label := "expression"
						if p, ok := a[0].(*Pair); ok {
							if tag, ok := p.car.(Symbol); ok {
								label = tag.content
							}
							if tail, ok := p.cdr.(*Pair); ok && label == "call" {
								if fn, ok := tail.car.(Symbol); ok {
									label += " to " + fn.content
								}
							}
						}
						return finish(nil, origin.wrap(fmt.Errorf("%s in %s: expected %s, got %s", Print(a[1]), label, left, right)))
					}
					return finish(nil, origin.wrap(fmt.Errorf("%s: cannot unify %s with %s", Print(a[1]), left, right)))
				})
			})
		})
	}
	// Reuse call inference for higher-order procedures. Synthetic arguments
	// carry types only and retain the source of the outer application.
	primitive(env, "callback-call", 3, func(a []Expr) (Expr, error) {
		args, err := unpack(a[2])
		if err != nil {
			return nil, err
		}
		for i, t := range args {
			args[i] = makeList(Symbol{content: "literal"}, t)
		}
		return &Pair{car: Symbol{content: "call"}, cdr: prepend([]Expr{a[1]}, makeList(args...)), origin: a[0].(*Pair).origin}, nil
	})

	// Retain the declaration site when a Scheme type operation fails.
	strictSteps(env, "at-type-source", func(a []Expr) evalStep {
		var origin *Origin
		if p, ok := a[0].(*Pair); ok {
			origin = p.origin
		}
		return push(tailValues(a[1], a[2:], env), frame{name: "type syntax", unwind: origin.wrap, resume: returned})
	})
	return env
}

var typeSources = []string{
	"stdlib/types/base.scm", "stdlib/types/subtype.scm", "stdlib/types/unify.scm",
	"stdlib/types/numeric.scm", "stdlib/types/collections.scm", "stdlib/types/occurrence.scm",
	"stdlib/types/aliases.scm", "stdlib/types/match.scm", "stdlib/types/infer.scm",
}

func newTypeLibrary(standard *Environment) (*Environment, error) {
	env := typeHost(standard)
	return env, loadSources(env, typeSources...)
}
