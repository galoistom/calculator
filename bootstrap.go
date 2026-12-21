package main

import (
	"fmt"
	"io"
	"strings"
)

// Signatures are separate from the seed sources so the untyped interpreter
// and the two checked generations run exactly the same definitions.
type moduleInterface struct {
	imports, globals, locals map[string]Expr
	signatures               []Expr
}

func moduleSource(paths ...string) (Expr, error) {
	var forms []Expr
	for _, path := range paths {
		data, err := library.ReadFile(path)
		if err != nil {
			return nil, err
		}
		lexer := Lexer{file: path, input: string(data)}
		parser := Parser{tokens: lexer.GetToken()}
		block, err := parser.ParseSequence()
		if err != nil {
			return nil, err
		}
		forms = append(forms, block...)
	}
	return &Pair{car: Symbol{content: "begin"}, cdr: makeList(forms...)}, nil
}

func readInterface(name string) (*moduleInterface, error) {
	source, err := moduleSource("stdlib/interfaces.scm")
	if err != nil {
		return nil, err
	}
	groups, _ := unpack(source.(*Pair).cdr)
	m := &moduleInterface{imports: map[string]Expr{}, globals: map[string]Expr{}, locals: map[string]Expr{}}
	for _, group := range groups {
		rows, err := unpack(group)
		if err != nil || len(rows) == 0 {
			return nil, fmt.Errorf("invalid interface section")
		}
		var dst map[string]Expr
		switch {
		case named(rows[0], "imports"):
			dst = m.imports
		case named(rows[0], name):
			dst = m.globals
		case named(rows[0], "locals"):
			dst = m.locals
		default:
			continue
		}
		for _, row := range rows[1:] {
			fields, err := unpack(row)
			if err != nil || len(fields) != 2 {
				return nil, fmt.Errorf("invalid signature %s", Print(row))
			}
			id, ok := fields[0].(Symbol)
			if !ok || dst[id.content] != nil {
				return nil, fmt.Errorf("invalid or duplicate signature %s", Print(row))
			}
			dst[id.content] = fields[1]
			m.signatures = append(m.signatures, fields[1])
		}
	}
	return m, nil
}

// Each generation expands and checks the next one before installing any
// of its procedures. No user environment supplies private host operations.
func (c *schemeCompiler) checkedModule(name string, source Expr, host *Environment) (*Environment, error) {
	if c.infer == nil {
		if _, err := c.ensureTypes(); err != nil {
			return nil, err
		}
	}
	m, err := readInterface(name)
	if err != nil {
		return nil, err
	}
	env := NewEnvironment(host)
	ctx := &compileContext{env: NewEnvironment(env), typed: newTypedSyntax()}
	ctx.env.expander = c.expander
	core, err := run(tailValues(c.active, []Expr{source, ctx}, env))
	if err != nil {
		return nil, err
	}
	if _, err := AnalyzeCore(core, env); err != nil {
		return nil, err
	}
	scope := NewEnvironment(host)
	r := typeResolver{typedSyntax: ctx.typed, top: scope, standard: c.host.parent, primitives: c.derived, sites: make(boundarySites), module: m}
	tree, err := r.resolve(core, scope)
	if err != nil {
		return nil, err
	}
	for id := range m.globals {
		if !scope.hasLocal(id) {
			return nil, fmt.Errorf("missing module definition for %s", id)
		}
	}
	tree = makeList(Symbol{content: "module"}, tree, makeList(m.signatures...))
	inputs := []Expr{tree, makeList(r.written...), Nil{}, Nil{}, Boolean(false), Nil{}, Nil{}}
	result, err := run(tailValues(c.infer, inputs, env))
	if err != nil {
		return nil, err
	}
	checked, ok := result.(*Tuple)
	if !ok || len(checked.elements) != 5 {
		return nil, fmt.Errorf("invalid module checker result")
	}
	if err = r.sites.install(checked.elements[4], true); err != nil {
		return nil, err
	}
	if _, err = run(tailEval(core, env)); err != nil {
		return nil, err
	}
	return env, nil
}

// Exercise the public inference path, including rejection, before
// publishing a new generation. A checker that accepts every input fails.
func (c schemeCompiler) verifyGeneration() error {
	// Exercise the rebuilt optimizer without changing the user's CLI mode.
	c.opt = true
	for _, probe := range []struct {
		src    string
		reject bool
	}{
		{"(let ((id (lambda (x) x))) (id #t) (+ (id 19) 23))", false},
		{"(begin (define-syntax plus-one (lambda (s) (syntax-case s () [(_ x) #'(+ x 1)]))) (plus-one 41))", false},
		{"(string-length 42)", true},
	} {
		src := probe.src
		l := Lexer{file: "<bootstrap>", input: src}
		p := Parser{tokens: l.GetToken()}
		expr, err := p.Parse()
		if err != nil {
			return err
		}
		negative := probe.reject
		result, err := run(c.typedStep(expr, NewEnvironment(c.host.parent), nil, nil, !negative))
		if negative {
			if err == nil || !strings.Contains(err.Error(), "type mismatch") {
				return fmt.Errorf("expected type mismatch for %s, got %v", src, err)
			}
		} else if err != nil || Print(result) != "42" {
			return fmt.Errorf("%s returned %v (%v)", src, result, err)
		}
	}
	return nil
}

func bootstrapTyped(env *Environment, out io.Writer) error {
	standard := env.parent
	c := standard.compiler
	if _, err := c.ensureTypes(); err != nil {
		return err
	}
	if _, err := run(c.ready(func() evalStep { return returned(Boolean(true)) })); err != nil {
		return err
	}
	compiler, err := compilerSource()
	if err != nil {
		return err
	}
	checker, err := moduleSource(typeSources...)
	if err != nil {
		return err
	}
	var types *Environment
	for stage := 1; stage <= 2; stage++ {
		engine, err := buildExpander(c, c.expander)
		if err != nil {
			return fmt.Errorf("stage %d expander: %w", stage, err)
		}
		if err = engine.verify(); err != nil {
			return fmt.Errorf("stage %d expander validation: %w", stage, err)
		}
		fmt.Fprintf(out, "stage %d expander rebuilt and verified\n", stage)
		// Use this generation to expand both checked modules without
		// publishing it into the user's interpreter until validation passes.
		builder := *c
		builder.expander = engine
		next, err := compilerWithExpander(standard, engine)
		if err != nil {
			return err
		}
		front, err := builder.checkedModule("compiler", compiler, next.host)
		if err != nil {
			return fmt.Errorf("stage %d compiler: %w", stage, err)
		}
		fmt.Fprintf(out, "stage %d compiler checked and loaded\n", stage)
		types, err = builder.checkedModule("checker", checker, typeHost(standard))
		if err != nil {
			return fmt.Errorf("stage %d checker: %w", stage, err)
		}
		lower, err := front.Lookup("lower")
		if err != nil {
			return err
		}
		var ok bool
		next.active, ok = lower.(Procedure)
		if !ok {
			return fmt.Errorf("stage %d: lower is not a procedure", stage)
		}
		next.infer, err = types.Lookup("infer-program")
		if err != nil {
			return err
		}
		if err = next.buildOptimizer(); err != nil {
			return fmt.Errorf("stage %d optimizer: %w", stage, err)
		}
		if err = next.verifyGeneration(); err != nil {
			return fmt.Errorf("stage %d validation: %w", stage, err)
		}
		fmt.Fprintf(out, "stage %d checker checked, loaded and verified\n", stage)
		c = next
	}
	exports := make(map[string]Expr)
	for _, name := range typeExports {
		proc, ok := types.bindings[name].(Procedure)
		if !ok {
			return fmt.Errorf("missing checked procedure %s", name)
		}
		exports[name] = proc
	}
	// registerCore closures retain the original compiler pointer.
	c.typesEnv = types
	*standard.compiler = *c
	standard.expander = c.expander
	for name, proc := range exports {
		standard.Define(name, proc)
	}
	return nil
}
