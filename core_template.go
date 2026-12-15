package main

import "fmt"

func registerCorePrimitives(lib *Environment) {
	registerPairs(lib)
	// These zero-argument closures transport expressions with their lexical
	// environments. Running the body directly avoids an extra definition scope.
	primitive(lib, "make-promise", 1, func(args []Expr) (Expr, error) {
		p, ok := coreClosure(args[0])
		if !ok {
			return nil, fmt.Errorf("invalid delay closure")
		}
		return &Promise{computation: delayIt(p.body[0], p.env)}, nil
	})
	strictSteps(lib, "core-run", func(args []Expr) evalStep {
		if len(args) != 1 {
			return finish(nil, fmt.Errorf("core-run expects one argument"))
		}
		p, ok := coreClosure(args[0])
		if !ok {
			return finish(nil, fmt.Errorf("invalid core closure"))
		}
		return tailEval(p.body[0], p.env)
	})
	primitive(lib, "core-splice", 1, func(args []Expr) (Expr, error) {
		xs, err := unpack(args[0])
		if err != nil {
			return nil, fmt.Errorf("unquote-splicing requires a list: %w", err)
		}
		return &splice{xs}, nil
	})
	primitive(lib, "core-append", 2, func(args []Expr) (Expr, error) {
		s, ok := args[0].(*splice)
		if !ok {
			return nil, fmt.Errorf("invalid splice")
		}
		return prepend(s.args, args[1]), nil
	})
	primitive(lib, "list->vector", 1, func(args []Expr) (Expr, error) { return vectorOp("list->vector", args) })
}

func coreClosure(v Expr) (Procedure, bool) {
	p, ok := v.(Procedure)
	return p, ok && len(p.parameters) == 0 && len(p.body) == 1
}

func registerPromiseConstructor(env *Environment) {
	primitive(env, "make-promise", 1, func(args []Expr) (Expr, error) {
		p, ok := args[0].(Procedure)
		if !ok || len(p.parameters) != 0 {
			return nil, fmt.Errorf("make-promise expects a zero-argument closure")
		}
		return &Promise{computation: delayIt(makeList(p), p.env)}, nil
	})
}

// Preserve left-to-right unquote evaluation. Snapshot a splice before
// evaluating the tail, which may mutate the list being copied.
func (c corePass) template(v Expr, level, depth int) (Expr, error) {
	if depth >= 512 {
		return nil, fmt.Errorf("quasiquote depth limit exceeded")
	}
	quote := func(x Expr) Expr { return c.form("quote", x) }
	switch x := v.(type) {
	case *Vector:
		tail := quote(Nil{})
		for i := len(x.elements) - 1; i >= 0; i-- {
			head, splice, err := c.element(x.elements[i], level, depth+1)
			if err != nil {
				return nil, err
			}
			tail = c.join(head, tail, splice)
		}
		return c.form("list->vector", tail), nil
	case *Pair:
		if named(x.car, "quasiquote") || named(x.car, "unquote") || named(x.car, "unquote-splicing") {
			a, ok := x.cdr.(*Pair)
			if !ok || a.cdr != (Nil{}) {
				return nil, fmt.Errorf("invalid quasiquote escape")
			}
			if named(x.car, "quasiquote") {
				level++
			} else {
				level--
			}
			if level == 0 {
				if named(x.car, "unquote-splicing") {
					return nil, fmt.Errorf("unquote-splicing outside sequence")
				}
				return a.car, nil
			}
			sub, err := c.template(a.car, level, depth+1)
			if err != nil {
				return nil, err
			}
			return c.form("cons", quote(x.car), c.form("cons", sub, quote(Nil{}))), nil
		}
		head, splice, err := c.element(x.car, level, depth+1)
		if err != nil {
			return nil, err
		}
		tail, err := c.template(x.cdr, level, depth+1)
		if err != nil {
			return nil, err
		}
		return c.join(head, tail, splice), nil
	default:
		return quote(v), nil
	}
}

func (c corePass) element(v Expr, level, depth int) (Expr, bool, error) {
	if p, ok := v.(*Pair); ok && level == 1 && named(p.car, "unquote-splicing") {
		a, ok := p.cdr.(*Pair)
		if !ok || a.cdr != (Nil{}) {
			return nil, false, fmt.Errorf("invalid unquote-splicing")
		}
		return c.form("core-splice", a.car), true, nil
	}
	e, err := c.template(v, level, depth)
	return e, false, err
}
func (c corePass) join(head, tail Expr, splice bool) Expr {
	if splice {
		return c.form("core-append", head, tail)
	}
	return c.form("cons", head, tail)
}
