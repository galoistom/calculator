package scheme

import (
	"errors"
	"fmt"
)

// The stack is immutable after capture. Scheme locations, including memoized
// thunks, keep their identity across every invocation.
type Continuation struct {
	stack []frame
	trace expansionTrace
}

func (*Continuation) exprNode()     {}
func (*Continuation) Print() string { return "#<continuation>" }

// A distinct pointer identifies each dynamic extent, even in recursive calls
// to the same before/after procedures.
type extent struct {
	leave         func() error
	reenter       func() error
	before, after Expr
	env           *Environment
}

func registerControl(env *Environment) {
	for _, name := range []string{"call/cc", "call-with-current-continuation", "dynamic-wind"} {
		env.Define(name, contextualAction{name, func(args []Expr, caller *Environment) evalStep {
			n := 1
			if name == "dynamic-wind" {
				n = 3
			}
			if len(args) != n {
				return finish(nil, fmt.Errorf("%s expects %d arguments", name, n))
			}
			return arguments(name, args, caller, func(a []Expr) evalStep {
				if name != "dynamic-wind" {
					return evalStep{kind: capture, value: a[0], env: caller}
				}
				for _, proc := range a {
					switch proc.(type) {
					case Action, *dataProc, Procedure, contextualAction, *Continuation, *VMClosure, *VMContinuation:
					default:
						return finish(nil, errors.New("dynamic-wind expects three procedures"))
					}
				}
				return await("before", tailValues(a[0], nil, caller), func(Expr) evalStep {
					d := &extent{before: a[0], after: a[2], env: caller}
					return push(tailValues(a[1], nil, caller), frame{name: "dynamic-wind", strict: true, guard: d, resume: returned})
				})
			})
		}})
	}
}

func (d *extent) exit(next evalStep) evalStep {
	if d == nil {
		return next
	}
	if d.leave != nil {
		if err := d.leave(); err != nil {
			return finish(nil, errors.Join(next.err, err))
		}
	}
	// Host cancellation must never start arbitrary Scheme code.
	if d.after != nil && !interrupted(next.err) {
		return await("after", tailValues(d.after, nil, d.env), func(Expr) evalStep { return next })
	}
	return next
}

// Only a shared dynamic prefix survives a jump. Each callback runs on the
// machine outside its own extent and may capture or redirect the jump.
func (m *Machine) transfer(s evalStep) {
	k := s.target
	common := 0
	for i := range min(len(m.stack), len(k.stack)) {
		if m.stack[i].guard != k.stack[i].guard {
			break
		}
		if m.stack[i].guard != nil {
			common = i + 1
		}
	}
	for len(m.stack) > common {
		i := len(m.stack) - 1
		f := m.stack[i]
		m.stack[i] = frame{}
		m.stack = m.stack[:i]
		m.trace = f.trace
		if f.guard != nil {
			m.current = f.guard.exit(s)
			return
		}
	}
	s.kind = restore
	m.current = s
}

func (m *Machine) restore(s evalStep) {
	k := s.target
	for len(m.stack) < len(k.stack) {
		f := k.stack[len(m.stack)]
		if d := f.guard; d != nil {
			if d.before != nil {
				m.trace = f.trace
				m.current = await("before", tailValues(d.before, nil, d.env), func(Expr) evalStep { return push(s, f) })
				return
			}
			if d.reenter != nil {
				if err := d.reenter(); err != nil {
					m.current = finish(nil, err)
					return
				}
			}
		}
		m.stack = append(m.stack, f)
	}
	m.trace = k.trace
	m.current = returned(s.value)
}
