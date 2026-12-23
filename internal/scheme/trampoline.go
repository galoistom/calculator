package scheme

import (
	"context"
	"errors"
	"runtime"
	"slices"
)

type stepKind uint8

const (
	finished stepKind = iota
	evaluate
	invoke
	enter
	capture
	transfer
	restore
)

// A tail transition replaces the current instruction. Only a subcomputation
// whose result is needed by its caller installs a continuation frame.
type evalStep struct {
	site    *Pair
	kind    stepKind
	value   Expr
	env     *Environment
	args    []Expr
	err     error
	request *request
	target  *Continuation
}

type continuation func(Expr) evalStep

type frame struct {
	// Mutable traversal buffers need a private snapshot only when captured.
	freeze func() continuation
	guard  *extent
	name   string
	strict bool
	resume continuation
	unwind func(error) error
	trace  expansionTrace
}

type request struct {
	child evalStep
	frame frame
}

func finish(value Expr, err error) evalStep { return evalStep{value: value, err: err} }
func tailEval(exp Expr, env *Environment) evalStep {
	return evalStep{kind: evaluate, value: exp, env: env}
}

func tailCall(proc Expr, args []Expr, env *Environment) evalStep {
	return evalStep{kind: invoke, value: proc, args: args, env: env}
}

func push(child evalStep, f frame) evalStep {
	return evalStep{kind: enter, request: &request{child, f}}
}

func await(name string, child evalStep, next continuation) evalStep {
	return push(child, frame{name: name, strict: true, resume: next})
}

// Syntax and definitions pass raw data through without demanding thunks.
func then(name string, child evalStep, next continuation) evalStep {
	return push(child, frame{name: name, resume: next})
}

func returned(v Expr) evalStep { return finish(v, nil) }

// Machine owns a single evaluation. Pause by retaining it between calls to
// Step or RunSteps. Finish or cancel it before reusing its dynamic resources.
type Machine struct {
	current evalStep
	stack   []frame
	trace   expansionTrace
}

// NewMachine demands the final value, just like the interactive evaluator.
func NewMachine(expr Expr, env *Environment) *Machine {
	return &Machine{current: await("result", tailEval(expr, env), returned)}
}

// NewSequenceMachine runs a program with the same strict result boundary
// as NewMachine, retaining the lexical scope across top-level forms.
func NewSequenceMachine(exprs []Expr, env *Environment) *Machine {
	return &Machine{current: await("result", tailSequence(exprs, env), returned)}
}

// Current exposes the upcoming expression or procedure and its environment.
// On a return transition, the value is the result and the scope is nil.
func (m *Machine) Current() (operation string, value Expr, env *Environment) {
	s := m.current
	switch s.kind {
	case evaluate:
		return "evaluate", s.value, s.env
	case invoke:
		return "invoke", s.value, s.env
	case capture:
		return "capture", s.value, s.env
	case transfer, restore:
		return "transfer", s.value, nil
	case enter:
		return "push", nil, nil
	default:
		return "return", s.value, nil
	}
}

func (m *Machine) Done() bool { return m.current.kind == finished && len(m.stack) == 0 }
func (m *Machine) Depth() int { return len(m.stack) }

// Stack returns pending operations from the outermost to the innermost.
func (m *Machine) Stack() []string {
	names := make([]string, len(m.stack))
	for i, f := range m.stack {
		names[i] = f.name
	}
	return names
}

// Step performs one transition and reports whether evaluation has finished.
func (m *Machine) Step() bool {
	s := m.current
	switch s.kind {
	case capture:
		k := &Continuation{slices.Clone(m.stack), m.trace}
		for i, f := range k.stack {
			if f.freeze != nil {
				k.stack[i].resume = f.freeze()
				k.stack[i].freeze = nil
			}
		}
		m.current = tailValues(s.value, []Expr{k}, s.env)
	case transfer:
		m.transfer(s)
	case restore:
		m.restore(s)
	case enter:
		f := s.request.frame
		f.trace = m.trace
		m.trace = expansionTrace{}
		m.stack = append(m.stack, f)
		m.current = s.request.child
	case evaluate:
		m.current = evalExpression(s.value, s.env)
	case invoke:
		if macro, ok := s.value.(Macro); ok {
			m.current = m.trace.expand(macro, s.args, s.env, s.site, func(code Expr) evalStep { return tailEval(code, s.env) })
		} else {
			m.trace = expansionTrace{}
			m.current = applyExpressions(s.value, s.args, s.env)
		}
	case finished:
		if len(m.stack) == 0 {
			return true
		}
		i := len(m.stack) - 1
		f := m.stack[i]
		if s.err == nil && f.strict {
			if t, ok := s.value.(*Thunk); ok {
				m.current = forceStep(t)
				return false
			}
		}
		m.stack[i] = frame{}
		m.stack = m.stack[:i]
		m.trace = f.trace
		if s.err != nil {
			if f.unwind != nil {
				s.err = f.unwind(s.err)
			}
			m.current = f.guard.exit(finish(nil, s.err))
		} else {
			m.current = f.guard.exit(f.resume(s.value))
		}
	}
	return m.Done()
}

// RunSteps runs at most n transitions, leaving unfinished work resumable.
func (m *Machine) RunSteps(n int) bool {
	for range n {
		if m.Step() {
			return true
		}
	}
	return m.Done()
}

func (m *Machine) Run() (Expr, error) {
	for steps := 1; !m.Step(); steps++ {
		// WebAssembly has no asynchronous preemption during long evaluations.
		if runtime.GOARCH == "wasm" && steps%4096 == 0 {
			runtime.Gosched()
		}
	}
	return m.current.value, m.current.err
}

// Cancel unwinds pending resource guards without evaluating more Lisp code.
func (m *Machine) Cancel() {
	m.cancel(context.Canceled)
}

// RunContext checks cancellation between transitions. A host operation
// such as a blocking read must itself return before evaluation can stop.
func (m *Machine) RunContext(ctx context.Context) (Expr, error) {
	for !m.Done() {
		if err := ctx.Err(); err != nil {
			m.cancel(err)
			break
		}
		m.Step()
	}
	return m.current.value, m.current.err
}

func (m *Machine) cancel(reason error) {
	if m.Done() {
		return
	}
	// A transition may have acquired a resource immediately before pausing.
	// Install any pending guards before propagating cancellation.
	for m.current.kind == enter {
		m.Step()
	}
	m.current = finish(nil, reason)
	m.Run()
}

func run(s evalStep) (Expr, error) { return (&Machine{current: s}).Run() }

// Eval and EvalSequence preserve the final lazy result for Go callers.
func Eval(exp Expr, env *Environment) (Expr, error)             { return run(tailEval(exp, env)) }
func EvalSequence(exprs []Expr, env *Environment) (Expr, error) { return run(tailSequence(exprs, env)) }

func interrupted(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func forceStep(t *Thunk) evalStep {
	switch t.state {
	case thunkEvaluating:
		return finish(nil, errors.New("cyclic thunk evaluation"))
	case thunkEvaluated, thunkFailed:
		return finish(t.value, t.err)
	}
	t.state = thunkEvaluating
	d := &extent{leave: func() error {
		if t.state == thunkEvaluating {
			t.state = thunkPending
		}
		return nil
	}, reenter: func() error {
		switch t.state {
		case thunkPending:
			t.state = thunkEvaluating
		case thunkEvaluating:
			return errors.New("cyclic thunk evaluation")
		}
		return nil
	}}
	child := tailEval(t.exp, t.env)
	if t.vmProc != nil {
		child = tailValues(t.vmProc, nil, t.vmProc.env)
	}
	return push(child, frame{name: "force", strict: true, guard: d,
		resume: func(value Expr) evalStep {
			if t.state != thunkEvaluating {
				return finish(t.value, t.err)
			}
			*t = Thunk{state: thunkEvaluated, value: value}
			return returned(value)
		},
		unwind: func(err error) error {
			if !interrupted(err) && t.state == thunkEvaluating {
				*t = Thunk{state: thunkFailed, err: err}
			}
			return err
		}})
}
