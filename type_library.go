package main

import "fmt"

// The solver has a private scope and ID supply per interpreter. Only
// operations on external type syntax are part of the Scheme library.
func newTypeLibrary(standard *Environment) (*Environment, error) {
	env := NewEnvironment(standard)
	primitive(env, "cyclic-type?", 1, func(a []Expr) (Expr, error) { return truth(cyclicCode(a[0])), nil })
	strictSteps(env, "type-conflict", func(a []Expr) evalStep {
		if len(a) != 4 {
			return finish(nil, fmt.Errorf("type-conflict expects a source, reason and two types"))
		}
		var origin *Origin
		if p, ok := a[0].(*Pair); ok {
			origin = p.origin
		}
		return renderStep(a[2], writeMode, func(left string) evalStep {
			return renderStep(a[3], writeMode, func(right string) evalStep {
				return finish(nil, origin.wrap(fmt.Errorf("%s: cannot unify %s with %s", Print(a[1]), left, right)))
			})
		})
	})
	return env, loadSources(env, "stdlib/types/base.scm", "stdlib/types/unify.scm", "stdlib/types/infer.scm")
}
