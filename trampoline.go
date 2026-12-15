package main

import (
	"context"
	"errors"
)

type stepKind uint8

const (
	finished stepKind = iota
	evaluate
	invoke
	enter
)

// A tail transition replaces the current instruction. Only a subcomputation
// whose result is needed by its caller installs a continuation frame.
type evalStep struct {
	kind    stepKind
	value   Expr
	env     *Environment
	args    []Expr
	err     error
	request *request
}

type continuation func(Expr) evalStep

type frame struct {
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
func (m *Machine) Done() bool { return m.current.kind == finished && len(m.stack) == 0 }
func (m *Machine) Depth() int { return len(m.stack) }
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
			m.current = m.trace.expand(macro, s.args, func(code Expr) evalStep { return tailEval(code, s.env) })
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
			m.current = finish(nil, s.err)
		} else {
			m.current = f.resume(s.value)
		}
	}
	return m.Done()
}

func (m *Machine) RunSteps(n int) bool {
	for range n {
		if m.Step() {
			return true
		}
	}
	return m.Done()
}
func (m *Machine) Run() (Expr, error) {
	for !m.Step() {
	}
	return m.current.value, m.current.err
}

// Cancel unwinds pending resource guards without evaluating more Lisp code.
func (m *Machine) Cancel() {
	if m.Done() {
		return
	}
	for m.current.kind == enter {
		m.Step()
	}
	m.current = finish(nil, context.Canceled)
	m.Run()
}

func run(s evalStep) (Expr, error)                              { return (&Machine{current: s}).Run() }
func Eval(exp Expr, env *Environment) (Expr, error)             { return run(tailEval(exp, env)) }
func EvalSequence(exprs []Expr, env *Environment) (Expr, error) { return run(tailSequence(exprs, env)) }

func forceStep(t *Thunk) evalStep {
	switch t.state {
	case thunkEvaluating:
		return finish(nil, errors.New("cyclic thunk evaluation"))
	case thunkEvaluated, thunkFailed:
		return finish(t.value, t.err)
	}
	t.state = thunkEvaluating
	return push(tailEval(t.exp, t.env), frame{name: "force", strict: true,
		resume: func(value Expr) evalStep {
			*t = Thunk{state: thunkEvaluated, value: value}
			return returned(value)
		},
		unwind: func(err error) error {
			if errors.Is(err, context.Canceled) {
				t.state = thunkPending
			} else {
				*t = Thunk{state: thunkFailed, err: err}
			}
			return err
		}})
}
