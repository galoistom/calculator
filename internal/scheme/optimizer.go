package scheme

// A closure or delayed operand can outlive the syntax binding seen during
// analysis. Fall back to the source form if the keyword became a variable.
type guardedRewrite struct {
	keyword        Symbol
	source, result Expr
}

func (*guardedRewrite) exprNode()       {}
func (g *guardedRewrite) Print() string { return Print(g.result) }

// Optimize one submission at a time so earlier definitions and transformer
// declarations are visible before classifying the next form.
func (c *schemeCompiler) optimizedSequence(forms []Expr, env *Environment) evalStep {
	first := c.optimizedEval(forms[0], env, true)
	if len(forms) == 1 {
		return first
	}
	return await("begin", first, func(Expr) evalStep {
		return c.optimizedSequence(forms[1:], env)
	})
}

func (c *schemeCompiler) optimizedEval(code Expr, env *Environment, surface bool) evalStep {
	return await("optimize", c.rewrite(code, env, surface, true), func(v Expr) evalStep {
		return tailEval(v, env)
	})
}

func (c *schemeCompiler) rewrite(code Expr, env *Environment, surface, execute bool) evalStep {
	if _, ok := code.(*Pair); !ok {
		return returned(code)
	}
	a := coreAnalysis{ids: make(map[bindingSite]BindingID), tags: make(map[*Pair]Symbol), surface: surface}
	if err := a.visit(code, NewEnvironment(env), nil, 0); err != nil {
		// Dynamic evaluation expands macros on demand. Never execute a
		// transformer or report an error in an unused argument here.
		if surface {
			return returned(code)
		}
		return finish(nil, err)
	}
	if c.optimizer == nil {
		if err := c.buildOptimizer(); err != nil {
			return finish(nil, err)
		}
	}
	tag := Action{name: "optimizer-tag", arity: -1, f: func(xs []Expr) (Expr, error) {
		return a.tags[xs[0].(*Pair)], nil
	}}
	guard := Action{name: "optimizer-guard", arity: -1, f: func(xs []Expr) (Expr, error) {
		if !execute || xs[0] == code {
			return xs[1], nil
		}
		head := xs[0].(*Pair).car
		if lambda, ok := head.(*Pair); ok {
			head = lambda.car
		}
		return &guardedRewrite{head.(Symbol), xs[0], xs[1]}, nil
	}}
	return tailValues(c.optimizer, []Expr{code, tag, guard}, env)
}

func (c *schemeCompiler) buildOptimizer() error {
	// User set! can replace even car and cons in the interaction
	// environment. Keep the optimizer's primitives independent.
	local := primitiveEnvironment(newPorts())
	primitive(local, "same-id?", 2, func(xs []Expr) (Expr, error) {
		x, ok := xs[0].(Symbol)
		y, other := xs[1].(Symbol)
		return truth(ok && other && x.key() == y.key()), nil
	})
	primitive(local, "with-origin", 2, func(xs []Expr) (Expr, error) {
		p := *xs[1].(*Pair)
		p.origin = xs[0].(*Pair).origin
		return &p, nil
	})

	if err := loadSources(local, "stdlib/base.scm", "stdlib/list.scm"); err != nil {
		return err
	}
	if c.expander == nil {
		if err := loadSources(local, "stdlib/optimizer.scm"); err != nil {
			return err
		}
	} else {
		local.expander = c.expander
		source, err := moduleSource("stdlib/optimizer.scm")
		if err != nil {
			return err
		}
		core, err := run(compileStep(c.active, source, local))
		if err != nil {
			return err
		}
		if _, err = run(tailEval(core, local)); err != nil {
			return err
		}
	}
	c.optimizer = local.bindings["optimize-core"]
	return nil
}
