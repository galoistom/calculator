package main

import "errors"

// Promise hides its thunk from the automatic forcing of procedure arguments.
// Even after forcing, the promise itself keeps its identity and opaque print form.
type Promise struct{ computation *Thunk }

func (*Promise) exprNode()     {}
func (*Promise) Print() string { return "#<promise>" }

func registerPromises(env *Environment) {
	primitive(env, "promise?", 1, func(args []Expr) (Expr, error) {
		_, ok := args[0].(*Promise)
		return truth(ok), nil
	})
	primitive(env, "force", 1, func(args []Expr) (Expr, error) {
		p, ok := args[0].(*Promise)
		if !ok {
			return nil, errors.New("force expects a promise")
		}
		if p.computation.state == thunkEvaluating {
			return nil, errors.New("cyclic promise evaluation")
		}
		return forceIt(p.computation)
	})
}
