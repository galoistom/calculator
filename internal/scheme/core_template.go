package scheme

import "fmt"

func registerCorePrimitives(lib *Environment) {
	registerPairs(lib)
	// These zero-argument closures transport expressions with their lexical
	// environments. Running the body directly avoids an extra definition scope.
	primitive(lib, "make-promise", 1, func(args []Expr) (Expr, error) {
		if vc, ok := args[0].(*VMClosure); ok && vc.proto.arity == 0 && !vc.proto.hasRest {
			return &Promise{computation: &Thunk{vmProc: vc}}, nil
		}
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
		if vc, ok := args[0].(*VMClosure); ok && vc.proto.arity == 0 && !vc.proto.hasRest {
			return tailValues(vc, nil, vc.env)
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
		if vc, ok := args[0].(*VMClosure); ok && vc.proto.arity == 0 && !vc.proto.hasRest {
			return &Promise{computation: &Thunk{vmProc: vc}}, nil
		}
		p, ok := args[0].(Procedure)
		if !ok || len(p.parameters) != 0 {
			return nil, fmt.Errorf("make-promise expects a zero-argument closure")
		}
		return &Promise{computation: delayIt(makeList(p), p.env)}, nil
	})
}
