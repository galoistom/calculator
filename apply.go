package main

import "fmt"

// contextualAction is a built-in that needs the caller's scope and controls
// when its arguments are evaluated. It is a value just like a strict Action.
type contextualAction struct {
	name string
	call func([]Expr, *Environment) evalStep
}

func (contextualAction) exprNode()       {}
func (a contextualAction) Print() string { return a.name }

func registerContextualActions(env *Environment) {
	for _, name := range []string{"map", "for-each", "vector-map", "vector-for-each"} {
		env.Define(name, contextualAction{name, func(args []Expr, env *Environment) evalStep {
			return finish(evalListCall(name, args, env))
		}})
	}
	env.Define("filter", contextualAction{"filter", func(args []Expr, env *Environment) evalStep {
		return finish(evalFilter(args, env))
	}})
	env.Define("fold", contextualAction{"fold", func(args []Expr, env *Environment) evalStep {
		return finish(evalFold(args, env))
	}})
	env.Define("apply", contextualAction{"apply", evalFuncApply})
	registerExpansion(env)
	env.Define("eval", contextualAction{"eval", evalCodeValue})
}

// applyValues protects data such as symbols and lists from being evaluated as code.
func applyValues(proc Expr, values []Expr, env *Environment) (Expr, error) {
	return run(tailValues(proc, values, env))
}

func tailValues(proc Expr, values []Expr, env *Environment) evalStep {
	return applyMixed(proc, nil, values, env)
}

func applyMixed(proc Expr, prefix, values []Expr, env *Environment) evalStep {
	args := make([]Expr, 0, len(prefix)+len(values))
	args = append(args, prefix...)
	for _, value := range values {
		args = append(args, asArg(value))
	}
	return tailCall(proc, args, env)
}

// applyExpressions lets the callee choose whether to force, delay or expand arguments.
func applyExpressions(proc Expr, args []Expr, env *Environment) evalStep {
	switch p := proc.(type) {
	case contextualAction:
		return p.call(args, env)
	case Action:
		return arguments(p.name, args, env, func(a []Expr) evalStep { return finish(p.f(a)) })

	case Procedure:
		a := listOfDelayedArgs(args, env)
		vars, vals, err := bindParameters(p.parameters, a)
		if err != nil {
			return finish(nil, err)
		}
		newEnv, err := p.env.Extend(vars, vals)
		if err != nil {
			return finish(nil, err)
		}
		return tailSequence(p.body, newEnv)

	}
	return finish(nil, fmt.Errorf("invalid procedure: %s", Print(proc)))
}

func evalApply(exps []Expr, env *Environment) evalStep {
	return await("operator", tailEval(exps[0], env), func(proc Expr) evalStep { return tailCall(proc, exps[1:], env) })
}

func arguments(name string, args []Expr, env *Environment, next func([]Expr) evalStep) evalStep {
	values := make([]Expr, 0, len(args))
	var advance func() evalStep
	advance = func() evalStep {
		if len(values) == len(args) {
			return next(values)
		}
		return await(name, tailEval(args[len(values)], env), func(v Expr) evalStep {
			values = append(values, v)
			return advance()
		})
	}
	return advance()
}

func delayIt(exps Expr, env *Environment) *Thunk {
	return &Thunk{exp: exps, env: env}
}

func listOfDelayedArgs(exps []Expr, env *Environment) []Expr {
	res := make([]Expr, len(exps))
	for k, i := range exps {
		if _, ok := i.(*Thunk); ok {
			res[k] = i
		} else {
			res[k] = delayIt(i, env)
		}
	}
	return res
}

func listOfArgValues(exps []Expr, env *Environment) ([]Expr, error) {
	res := make([]Expr, len(exps))
	var err error
	for k, i := range exps {
		res[k], err = actualValue(i, env)
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

func asArg(e Expr) Expr {
	if t, ok := e.(*Thunk); ok {
		return t
	}
	return &Thunk{state: thunkEvaluated, value: e}
}

func evalFuncApply(args []Expr, env *Environment) evalStep {
	if len(args) < 2 {
		return finish(nil, fmt.Errorf("wrong number of arguments of apply, need at least 2, get %d", len(args)))
	}
	return await("apply", tailEval(args[0], env), func(proc Expr) evalStep {
		return await("apply list", tailEval(args[len(args)-1], env), func(argList Expr) evalStep {
			lst, err := unpack(argList)
			if err != nil {
				return finish(nil, fmt.Errorf("apply expects a list as its last argument, got %T", argList))
			}
			return applyMixed(proc, args[1:len(args)-1], lst, env)
		})
	})
}

func evalCodeValue(args []Expr, env *Environment) evalStep {
	if len(args) < 1 || len(args) > 2 {
		return finish(nil, fmt.Errorf("eval expects one argument and an optional environment"))
	}
	return arguments("eval", args, env, func(values []Expr) evalStep {
		if len(values) == 2 {
			scope, ok := values[1].(*Environment)
			if !ok {
				return finish(nil, fmt.Errorf("eval expects an environment as its second argument"))
			}
			env = scope
		}
		return evalGenerated(values[0], env)
	})
}

// Mutable pairs can form cycles through the operator or nested operands.
// Check generated syntax once at entry, allowing shared subexpressions.
func evalGenerated(code Expr, env *Environment) evalStep {
	if cyclicCode(code, make(map[*Pair]bool)) {
		return finish(nil, fmt.Errorf("cannot evaluate cyclic code"))
	}
	return tailEval(code, env)
}

func cyclicCode(code Expr, active map[*Pair]bool) bool {
	p, ok := code.(*Pair)
	if !ok {
		return false
	}
	if visiting, seen := active[p]; seen {
		return visiting
	}
	active[p] = true
	if cyclicCode(p.car, active) || cyclicCode(p.cdr, active) {
		return true
	}
	active[p] = false
	return false
}
