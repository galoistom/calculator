package scheme

import (
	"fmt"
	"strings"
)

var expanderSources = []string{
	"stdlib/expander/pattern.scm",
	"stdlib/expander/matcher.scm",
	"stdlib/expander/template.scm",
	"stdlib/expander/expand.scm",
}

// A generation owns its compiled transformers. Existing seed definitions
// (including private derived forms) are compiled on first use.
type schemeExpander struct {
	env                                             *Environment
	compile, match, instantiate, loop, selectClause Procedure
	seed                                            map[*syntaxRules]Procedure
}

func (env *Environment) activeExpander() *schemeExpander {
	for ; env != nil; env = env.parent {
		if env.expander != nil {
			return env.expander
		}
	}
	return nil
}

func (*ruleMatch) exprNode()     {}
func (*ruleMatch) Print() string { return "#<syntax-context>" }

func (m *ruleMatch) introduce(s Symbol) Symbol {
	if s.content == "&rest" {
		return s
	}
	mark := m.marks[s.mark]
	if mark == nil {
		mark = &syntaxMark{prefix: fmt.Sprintf("\x00s%d:", nextSymbol.Add(1)), definition: m.def, previous: s.mark}
		m.marks[s.mark] = mark
	}
	s.mark = mark
	return s
}

// Only the private expander sees identity, binding and mark operations.
// It does not inherit user redefinitions of list operations or equality.
func expanderHost() (*Environment, error) {
	env := primitiveEnvironment(newPorts())
	if err := loadSources(env, "stdlib/base.scm", "stdlib/list.scm"); err != nil {
		return nil, err
	}
	primitive(env, "same-id?", 2, func(a []Expr) (Expr, error) {
		x, ok := a[0].(Symbol)
		y, other := a[1].(Symbol)
		return truth(ok && other && x == y), nil
	})
	primitive(env, "introduce-id", 2, func(a []Expr) (Expr, error) {
		return a[0].(*ruleMatch).introduce(a[1].(Symbol)), nil
	})
	primitive(env, "literal-binding=?", 3, func(a []Expr) (Expr, error) {
		m := a[0].(*ruleMatch)
		scope, v := m.use, a[2]
		if stx, ok := v.(*syntaxObject); ok {
			scope, v = stx.scope, stx.datum
		}
		id, ok := v.(Symbol)
		if !ok {
			return Boolean(false), nil
		}
		l, k := m.def.binding(a[1].(Symbol))
		r, j := scope.binding(id)
		return truth(l == r && k == j), nil
	})
	primitive(env, "list->bracket", 1, func(a []Expr) (Expr, error) {
		items, err := unpack(a[0])
		if err != nil {
			return nil, err
		}
		return &pattern{items}, nil
	})
	primitive(env, "template-origin", 2, func(a []Expr) (Expr, error) {
		p := a[1].(*Pair)
		if o := a[0].(*Pair).origin; o != nil {
			p.origin = &Origin{Span: o.Span}
		}
		return p, nil
	})
	return env, nil
}

func (e *schemeExpander) call(proc Procedure, args ...Expr) (Expr, error) {
	return run(await("expander", tailValues(proc, args, e.env), returned))
}

func (e *schemeExpander) compileRules(r *syntaxRules) (Procedure, error) {
	if p, ok := e.seed[r]; ok {
		return p, nil
	}
	xs, err := unpack(r.source)
	if err != nil || len(xs) < 3 {
		return Procedure{}, fmt.Errorf("invalid syntax-rules source")
	}
	if err := validateSyntaxTree(r.source); err != nil {
		return Procedure{}, err
	}
	v, err := e.call(e.compile, xs[1], makeList(xs[2:]...))
	if err != nil {
		return Procedure{}, err
	}
	p, ok := v.(Procedure)
	if !ok {
		return Procedure{}, fmt.Errorf("expected a compiled transformer")
	}
	if r.owner != e {
		e.seed[r] = p
	}
	return p, nil
}

// Reject cycles before Scheme descends through compound syntax. Shared
// subtrees are valid, including vectors referenced from several places.
func validateSyntaxTree(v Expr) error {
	_, err := copySyntaxTree(v, nil, snapshotSyntax, nil)
	return err
}

func (e *schemeExpander) rewrite(m Macro, args []Expr, use *Environment) evalStep {
	proc := m.rules.program
	if m.rules.owner != e {
		var err error
		proc, err = e.compileRules(m.rules)
		if err != nil {
			return finish(nil, err)
		}
	}
	return tailValues(proc, []Expr{makeList(args...), newTemplateMatch(m.defEnv, use)}, e.env)
}

func buildExpander(c *schemeCompiler, previous *schemeExpander) (*schemeExpander, error) {
	host, err := expanderHost()
	if err != nil {
		return nil, err
	}
	host.expander = previous
	src, err := moduleSource(expanderSources...)
	if err != nil {
		return nil, err
	}
	core, err := run(compileStep(c.active, src, host))
	if err != nil {
		return nil, err
	}
	local := NewEnvironment(host)
	if _, err = run(tailEval(core, local)); err != nil {
		return nil, err
	}
	e := &schemeExpander{env: local, seed: make(map[*syntaxRules]Procedure)}
	for name, dest := range map[string]*Procedure{
		"compile-rules":    &e.compile,
		"match-clause":     &e.match,
		"instantiate":      &e.instantiate,
		"expand-head-loop": &e.loop,
		"select-case":      &e.selectClause,
	} {
		p, ok := local.bindings[name].(Procedure)
		if !ok {
			return nil, fmt.Errorf("expander missing %s", name)
		}
		*dest = p
	}
	host.expander = nil
	return e, nil
}

// Each step resolves and invokes at most one transformer. Keep the expansion
// trace in an immutable continuation, so call/cc can revisit an earlier step.
func headAction(step continuation) Expr {
	return contextualAction{"expand-step", func(args []Expr, env *Environment) evalStep {
		return await("head input", tailEval(args[0], env), step)
	}}
}

func headResult(code Expr, next continuation) evalStep {
	var more Expr = Boolean(false)
	if next != nil {
		more = headAction(next)
	}
	return returned(&Pair{car: more, cdr: code})
}

func (e *schemeExpander) drive(code Expr, once bool, step continuation) evalStep {
	return tailValues(e.loop, []Expr{headAction(step), code, Boolean(once)}, e.env)
}

func (e *schemeExpander) verify() error {
	env := NewEnvironment(e.env)
	env.expander = e
	for _, src := range []string{
		"(define-syntax hygienic (syntax-rules () ((_ x) (let ((tmp 0)) (+ x 1))))) (let ((tmp 41) (+ -)) (hygienic tmp))",
		"(define-syntax forward (syntax-rules () ((_ x) (hygienic x)))) (eval (macroexpand '(forward 41)))",
		"(define-syntax collect (syntax-rules () ((_ ((x ...) ...)) (list (list x ...) ...)))) (if (equal? (collect ((1) () (2 3))) '((1) () (2 3))) 42 0)",
		"(define-syntax add-one (lambda (s) (syntax-case s () [(_ x) (with-syntax ([y #'x]) #'(+ y 1))]))) (add-one 41)",
	} {
		v, err := run(await("expander probe", sourceStep(src, env), returned))
		if err != nil {
			return err
		}
		if Print(v) != "42" {
			return fmt.Errorf("expander probe returned %s", Print(v))
		}
	}
	if _, err := run(sourceStep("(hygienic)", env)); err == nil || !strings.Contains(err.Error(), "no matching syntax-rules pattern") {
		return fmt.Errorf("expected an unmatched macro error, got %v", err)
	}
	return nil
}

func schemeClause(env *Environment, m *ruleMatch, bindings Expr) *Environment {
	local := NewEnvironment(env)
	captures := *m
	captures.bindings = bindings
	local.template = &captures
	return local
}

func (e *schemeExpander) selectCase(input *syntaxObject, args []Expr, env *Environment) evalStep {
	clauses := makeList(args[2:]...)
	if err := validateSyntaxTree(clauses); err != nil {
		return finish(nil, err)
	}
	m, _ := clauseContext(env, input)
	guard := contextualAction{"syntax-case guard", func(xs []Expr, caller *Environment) evalStep {
		return arguments("syntax-case guard", xs, caller, func(values []Expr) evalStep {
			return tailEval(values[1], schemeClause(env, m, values[0]))
		})
	}}
	step := tailValues(e.selectClause, []Expr{input, args[1], clauses, m.bindings, m, guard}, e.env)
	return await("syntax-case", step, func(v Expr) evalStep {
		selected, ok := v.(*Pair)
		if !ok {
			return finish(nil, input.origin.wrap(fmt.Errorf("no matching syntax-case clause")))
		}
		return tailEval(selected.cdr, schemeClause(env, m, selected.car))
	})
}
