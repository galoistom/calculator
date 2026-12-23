package scheme

import "errors"

// Promise hides its thunk from the automatic forcing of procedure arguments.
// Even after forcing, the promise itself keeps its identity and opaque print form.
type Promise struct{ computation *Thunk }

func (*Promise) exprNode()     {}
func (*Promise) Print() string { return "#<promise>" }

func registerPromises(env *Environment) {
	registerPromiseConstructor(env)
	primitive(env, "promise?", 1, func(args []Expr) (Expr, error) {
		_, ok := args[0].(*Promise)
		return truth(ok), nil
	})
	env.Define("force", contextualAction{"force", func(args []Expr, env *Environment) evalStep {
		if len(args) != 1 {
			return finish(nil, errors.New("force expects one argument"))
		}
		return await("promise", tailEval(args[0], env), func(v Expr) evalStep {
			p, ok := v.(*Promise)
			if !ok {
				return finish(nil, errors.New("force expects a promise"))
			}
			if p.computation.state == thunkEvaluating {
				return finish(nil, errors.New("cyclic promise evaluation"))
			}
			return forceStep(p.computation)
		})
	}})
}
