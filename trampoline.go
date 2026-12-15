package main

type stepKind uint8

const (
	finished stepKind = iota
	evaluate
	evaluateBoolean
	invoke
)

// An evalStep belongs to the interpreter, never to a Lisp binding or thunk.
// value holds a result, an expression, or the callee of a pending invocation.
type evalStep struct {
	kind  stepKind
	value Expr
	env   *Environment
	args  []Expr
	err   error
}

func finish(value Expr, err error) evalStep {
	return evalStep{value: value, err: err}
}

func tailEval(exp Expr, env *Environment) evalStep {
	return evalStep{kind: evaluate, value: exp, env: env}
}

func tailCall(proc Expr, args []Expr, env *Environment) evalStep {
	return evalStep{kind: invoke, value: proc, args: args, env: env}
}

// Only computations that still need the result of a subexpression start a
// nested run. A tail position replaces the current step instead.
func run(step evalStep) (Expr, error) {
	// Repeated and/or conversions are idempotent, so one flag is enough.
	wantBoolean := false
	var trace expansionTrace
	for {
		switch step.kind {
		case evaluateBoolean:
			wantBoolean = true
			fallthrough
		case evaluate:
			step = evalExpression(step.value, step.env)
		case invoke:
			if m, ok := step.value.(Macro); ok {
				code, err := trace.expand(m, step.args)
				if err != nil {
					return nil, err
				}
				step = tailEval(code, step.env)
				continue
			}
			trace = expansionTrace{}
			step = applyExpressions(step.value, step.args, step.env)
		case finished:
			if wantBoolean && step.err == nil {
				return booleanValue(step.value)
			}
			return step.value, step.err
		}
	}
}

// Eval evaluates an expression without forcing a lazy result.
func Eval(exp Expr, env *Environment) (Expr, error) {
	return run(tailEval(exp, env))
}

// EvalSequence forces discarded expressions and preserves the final result.
func EvalSequence(exprs []Expr, env *Environment) (Expr, error) {
	return run(tailSequence(exprs, env))
}
