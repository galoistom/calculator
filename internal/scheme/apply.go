package scheme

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
	for _, name := range []string{"map", "for-each", "vector-map", "vector-for-each", "filter", "fold"} {
		env.Define(name, contextualAction{name, func(args []Expr, env *Environment) evalStep {
			return sequenceCall(name, args, env)
		}})
	}
	env.Define("apply", contextualAction{"apply", evalFuncApply})
	registerExpansion(env)
	registerControl(env)
	registerTuples(env)
	env.Define("eval", contextualAction{"eval", evalCodeValue})
}

// Protect data values from interpretation as code.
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
	case *Continuation:
		return arguments("continuation", args, env, func(v []Expr) evalStep { return evalStep{kind: transfer, target: p, value: pack(v)} })
	case contextualAction:
		return p.call(args, env)
	case *dataProc:
		return applyExpressions(p.Action, args, env)
	case Action:
		return arguments(p.name, args, env, func(a []Expr) evalStep { return finish(p.f(a)) })
	case *VMClosure:
		return arguments("procedure", args, env, func(a []Expr) evalStep {
			return finish(runVMClosure(p, a, env))
		})
	case Procedure:
		return arguments("procedure", args, env, func(a []Expr) evalStep {
			vars, vals, err := bindParameters(p.parameters, a)
			if err != nil {
				return finish(nil, err)
			}
			return bindBody(p.env, vars, vals, p.body)
		})
	}
	return finish(nil, fmt.Errorf("invalid procedure: %s", Print(proc)))
}

func evalApply(exps []Expr, env *Environment, site *Pair) evalStep {
	return await("operator", tailEval(exps[0], env), func(proc Expr) evalStep {
		step := tailCall(proc, exps[1:], env)
		step.site = site
		return step
	})
}

func arguments(name string, args []Expr, env *Environment, next func([]Expr) evalStep) evalStep {
	var advance func(int, *collected) evalStep
	advance = func(i int, values *collected) evalStep {
		if i == len(args) {
			return next(values.slice())
		}
		return await(name, tailEval(args[i], env), func(v Expr) evalStep { return advance(i+1, values.add(v)) })
	}
	return advance(0, nil)
}

// Persistent prefixes let repeated returns share work without aliasing the
// mutable argument slice eventually handed to a primitive.
type collected struct {
	previous *collected
	value    Expr
	size     int
}

func (c *collected) add(v Expr) *collected {
	n := 1
	if c != nil {
		n += c.size
	}
	return &collected{c, v, n}
}
func (c *collected) slice() []Expr {
	if c == nil {
		return nil
	}
	out := make([]Expr, c.size)
	for ; c != nil; c = c.previous {
		out[c.size-1] = c.value
	}
	return out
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
	return arguments("apply", args, env, func(vals []Expr) evalStep {
		proc := vals[0]
		argList := vals[len(vals)-1]
		prefix := vals[1 : len(vals)-1]
		var tail []Expr
		if t, ok := argList.(*Tuple); ok {
			tail = t.elements
		} else {
			var err error
			tail, err = unpack(argList)
			if err != nil {
				return finish(nil, fmt.Errorf("apply expects a list as its last argument, got %T", argList))
			}
		}
		all := make([]Expr, 0, len(prefix)+len(tail))
		all = append(all, prefix...)
		all = append(all, tail...)
		return tailValues(proc, all, env)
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
	if cyclicCode(code) {
		return finish(nil, fmt.Errorf("cannot evaluate cyclic code"))
	}
	return tailEval(code, env)
}

func cyclicCode(code Expr) bool {
	type visit struct {
		expr    Expr
		leaving bool
	}
	active := make(map[*Pair]bool)
	pending := []visit{{expr: code}}
	for len(pending) > 0 {
		i := len(pending) - 1
		item := pending[i]
		pending = pending[:i]
		p, ok := item.expr.(*Pair)
		if !ok {
			continue
		}
		if item.leaving {
			active[p] = false
			continue
		}
		if visiting, seen := active[p]; seen {
			if visiting {
				return true
			}
			continue
		}
		active[p] = true
		pending = append(pending, visit{p, true}, visit{expr: p.cdr}, visit{expr: p.car})
	}
	return false
}

// Strict built-ins that may demand delayed elements inside aggregates
// schedule those demands on the caller's machine.
func strictSteps(env *Environment, name string, next func([]Expr) evalStep) {
	env.Define(name, contextualAction{name, func(args []Expr, caller *Environment) evalStep {
		return arguments(name, args, caller, next)
	}})
}
