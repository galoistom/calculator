package scheme

import (
	"fmt"
	"slices"
)

// Each interpreter owns its compiler and the syntax marks it emits. The
// compiler sees the standard library but never inherits user definitions.
type schemeCompiler struct {
	expander      *schemeExpander
	host, derived *Environment
	active        Procedure
	infer         Expr
	typesEnv      *Environment
	opt           bool
	optimizer     Expr
}

type compileContext struct {
	inBlock     bool
	env         *Environment
	origin      *Origin
	depth       int
	typed       *typedSyntax
	annotation  annotation
	derivedForm string
	plan        *matchPlan
	handler     *matchClause
}

func (*compileContext) exprNode()     {}
func (*compileContext) Print() string { return "#<compiler-context>" }
func (ctx *compileContext) with(env *Environment) *compileContext {
	child := *ctx
	child.env = env
	return &child
}

// A block owns a single expansion scope. Templates created earlier in
// the block can then resolve runtime names declared before their use.
func (ctx *compileContext) blockScope() *compileContext {
	if ctx.inBlock {
		return ctx
	}
	next := ctx.with(NewEnvironment(ctx.env))
	next.inBlock = true
	if ctx.typed != nil && ctx.depth == 1 {
		ctx.typed.topScope = next.env
	}
	return next
}

func newCompiler(standard *Environment) (*schemeCompiler, error) {
	return compilerWithExpander(standard, standard.activeExpander())
}

func compilerWithExpander(standard *Environment, engine *schemeExpander) (*schemeCompiler, error) {
	c := &schemeCompiler{host: NewEnvironment(standard), derived: NewEnvironment(nil), expander: engine}
	c.derived.expander = engine
	data, err := ReadStdlibFile("stdlib/syntax.scm")
	if err != nil {
		return nil, err
	}
	if err := LoadForms(c.derived, "stdlib/syntax.scm", string(data)); err != nil {
		return nil, err
	}
	registerCorePrimitives(c.derived)
	c.bridge()
	return c, nil
}
func (c *schemeCompiler) ensureTypes() (*Environment, error) {
	if c.typesEnv != nil {
		return c.typesEnv, nil
	}
	standard := c.host.parent
	types, err := newTypeLibrary(standard)
	if err != nil {
		return nil, err
	}
	infer, err := types.Lookup("infer-program")
	if err != nil {
		return nil, err
	}
	c.typesEnv = types
	c.infer = infer
	for _, name := range typeExports {
		if value, err := types.Lookup(name); err == nil {
			standard.Define(name, value)
		}
	}
	return types, nil
}

func registerCore(builtins, standard *Environment) error {
	c, err := newCompiler(standard)
	if err != nil {
		return err
	}
	standard.compiler = c
	for _, name := range []string{"core-expand", "core-optimize", "type-infer", "type-of", "type-check"} {
		builtins.Define(name, contextualAction{name, func(args []Expr, caller *Environment) evalStep {
			if len(args) != 1 && !(name == "type-check" && len(args) == 2) {
				return finish(nil, fmt.Errorf("%s: wrong number of arguments", name))
			}
			return arguments(name, args, caller, func(values []Expr) evalStep {
				code := values[0]
				if cyclicCode(code) {
					return finish(nil, fmt.Errorf("%s: cyclic code", name))
				}
				if name == "core-optimize" {
					return c.ready(func() evalStep {
						return await(name, compileStep(c.active, code, caller), func(core Expr) evalStep {
							return c.rewrite(core, caller, false, false)
						})
					})
				}
				if name == "core-expand" {
					return c.ready(func() evalStep { return compileStep(c.active, code, caller) })
				}
				var expected Expr
				if len(values) == 2 {
					expected = values[1]
				}
				step := c.typedStep(code, caller, expected, nil, false)
				if name == "type-check" {
					return await(name, step, func(Expr) evalStep { return returned(Boolean(true)) })
				}
				return step
			})
		}})
	}
	builtins.Define("core?", contextualAction{"core?", func(args []Expr, caller *Environment) evalStep {
		if len(args) != 1 {
			return finish(nil, fmt.Errorf("core? expects one argument"))
		}
		return await("core?", tailEval(args[0], caller), func(v Expr) evalStep { _, err := AnalyzeCore(v, caller); return returned(Boolean(err == nil)) })
	}})
	return nil
}

func compileStep(proc Procedure, code Expr, env *Environment) evalStep {
	code = expansionUnit(code, env, false)
	ctx := &compileContext{env: NewEnvironment(env)}
	return await("validate core", tailValues(proc, []Expr{code, ctx}, env), func(v Expr) evalStep {
		_, err := AnalyzeCore(v, env)
		return finish(v, err)
	})
}

func (c *schemeCompiler) load(code Expr) evalStep {
	local := NewEnvironment(c.host)
	return await("load compiler", tailEval(code, local), func(Expr) evalStep {
		entry, err := local.Lookup("lower")
		if err != nil {
			return finish(nil, err)
		}
		if _, ok := entry.(Procedure); !ok {
			return finish(nil, fmt.Errorf("compiler has no lower procedure"))
		}
		return returned(entry)
	})
}

func compilerSource() (Expr, error) {
	return moduleSource("stdlib/compiler.scm")
}

// Stage zero is the ordinary interpreter running compiler.scm. Publish
// stage one only after the compiler has compiled and loaded its own source.
func (c *schemeCompiler) bootstrap() evalStep {
	source, err := compilerSource()
	if err != nil {
		return finish(nil, err)
	}
	return then("interpret compiler", c.load(source), func(seed Expr) evalStep {
		return then("compile compiler", compileStep(seed.(Procedure), source, c.host), c.load)
	})
}

func syntaxTag(env *Environment, v Expr) Symbol {
	if p, ok := v.(*Pair); ok {
		if s, ok := p.car.(Symbol); ok && isKeyword(s) {
			if _, err := env.lookupSymbol(s); err != nil {
				return Symbol{content: s.content}
			}
		}
	}
	return Symbol{content: "application"}
}

// Only the host can resolve marked identifiers or invoke transformers
// with the evaluator's expansion limits and continuation frames.
func (c *schemeCompiler) expand(ctx *compileContext, v Expr, trace expansionTrace) evalStep {
	return c.expandOne(ctx, v, trace, false)
}

func (c *schemeCompiler) expandOne(ctx *compileContext, v Expr, trace expansionTrace, driving bool) evalStep {
	if p, ok := v.(*Pair); ok {
		args, err := unpack(p.cdr)
		if err != nil {
			return finish(nil, ctx.origin.wrap(err))
		}
		if id, ok := p.car.(Symbol); ok {
			value, err := ctx.env.lookupSymbol(id)
			if err != nil {
				value, _ = c.derived.Lookup(id.content)
			}
			if macro, ok := value.(Macro); ok {
				if e := ctx.env.activeExpander(); e != nil && !driving {
					return e.drive(v, false, func(form Expr) evalStep { return c.expandOne(ctx, form, trace, true) })
				}
				origin := &Origin{}
				if ctx.origin != nil {
					*origin = *ctx.origin
				}
				origin.Macros = append(slices.Clip(origin.Macros), macro.name)
				next := *ctx
				next.origin = origin
				// Only the compiler's own macros have these lowering rules.
				// A local transformer with the same spelling is unrelated.
				if ctx.typed != nil && len(args) > 0 {
					switch macro.name {
					case "match-compile":
						std, _ := c.host.parent.Lookup(macro.name)
						if sameObject(macro, std) {
							// The first macro parameter is a private reporting
							// hook. Dynamic expansion leaves it disabled.
							next.plan = &matchPlan{}
							args[0] = Action{name: "report-match", arity: -1, f: next.reportMatch}
						}
					case "let", "and", "or":
						derived, _ := c.derived.Lookup(macro.name)
						_, namedLet := args[0].(Symbol)
						if macro.rules == derived.(Macro).rules &&
							((macro.name == "let" && !namedLet) || (macro.name != "let" && len(args) > 1)) {
							next.derivedForm = macro.name
						}
					}
				}
				return push(trace.expand(macro, args, ctx.env, p, returned), frame{name: "core rewrite", unwind: origin.wrap, resume: func(code Expr) evalStep {
					if driving {
						return headResult(code, func(form Expr) evalStep { return c.expandOne(&next, form, trace, true) })
					}
					return c.expand(&next, code, trace)
				}})
			}
		}
		if ctx.typed != nil {
			v, err = ctx.prepare(p, args)
			if err != nil {
				return finish(nil, ctx.origin.wrap(err))
			}
		}
	}
	result := &Tuple{[]Expr{v, ctx}}
	if driving {
		return headResult(result, nil)
	}
	return returned(result)
}

func (c *schemeCompiler) bridge() {
	mark := &syntaxMark{prefix: "\x00core:", definition: c.derived}
	primitive(c.host, "core-id", 1, func(a []Expr) (Expr, error) {
		s, ok := a[0].(Symbol)
		if !ok {
			return nil, fmt.Errorf("expected core identifier")
		}
		return Symbol{content: s.content, mark: mark}, nil
	})
	bind := func(name string, n int, f func(*compileContext, []Expr) evalStep) {
		strictSteps(c.host, name, func(a []Expr) evalStep {
			if len(a) != n+1 {
				return finish(nil, fmt.Errorf("%s: wrong arity", name))
			}
			ctx, ok := a[0].(*compileContext)
			if !ok {
				return finish(nil, fmt.Errorf("%s: expected expansion context", name))
			}
			return f(ctx, a[1:])
		})
	}
	bind("expand-head", 1, func(ctx *compileContext, a []Expr) evalStep {
		if ctx.depth >= 512 {
			return finish(nil, ctx.origin.wrap(fmt.Errorf("core expansion depth limit exceeded")))
		}
		child := *ctx
		child.inBlock = false
		child.depth++
		child.derivedForm = ""
		child.annotation = annotation{}
		child.plan, child.handler = nil, nil
		if p, ok := a[0].(*Pair); ok && child.typed != nil {
			child.handler = child.typed.handlers[p]
		}
		if p, ok := a[0].(*Pair); ok && p.origin != nil {
			child.origin = p.origin
		}
		return c.expand(&child, a[0], expansionTrace{})
	})
	bind("syntax-tag", 1, func(ctx *compileContext, a []Expr) evalStep { return returned(syntaxTag(ctx.env, a[0])) })
	bind("attach-origin", 1, func(ctx *compileContext, a []Expr) evalStep {
		if p, ok := a[0].(*Pair); ok && p.origin == nil {
			a[0] = &Pair{car: p.car, cdr: p.cdr, origin: ctx.origin}
		}
		if ctx.handler != nil {
			ctx.handler.handler = a[0].(*Pair)
		}
		if ctx.plan != nil {
			ctx.typed.matches[a[0].(*Pair)] = ctx.plan
		}
		if ctx.annotation.datum != nil {
			node := a[0].(*Pair)
			if named(node.car, "define") {
				node = node.cdr.(*Pair)
			}
			ctx.typed.annotations[node] = ctx.annotation
		}
		if ctx.derivedForm != "" {
			ctx.typed.derived[a[0].(*Pair)] = ctx.derivedForm
		}
		return returned(a[0])
	})
	bind("child-scope", 0, func(ctx *compileContext, _ []Expr) evalStep { return returned(ctx.with(NewEnvironment(ctx.env))) })
	bind("resolve-name", 1, func(ctx *compileContext, a []Expr) evalStep { return returned(coreName(a[0], ctx.env)) })
	bind("bind-target", 2, func(ctx *compileContext, a []Expr) evalStep { return returned(coreTarget(a[0], ctx.env, isTrue(a[1]))) })
	bind("bind-formals", 1, func(ctx *compileContext, a []Expr) evalStep {
		if _, err := parameters(a[0]); err != nil {
			return finish(nil, ctx.origin.wrap(err))
		}
		return returned(coreFormals(a[0], ctx.env))
	})
	bind("mask-definition", 1, func(ctx *compileContext, a []Expr) evalStep {
		next := ctx.blockScope()
		maskCoreDefinition(next.env, a[0])
		return returned(next)
	})
	bind("syntax-scope", 2, func(ctx *compileContext, a []Expr) evalStep {
		name, ok := a[0].(Symbol)
		if !ok {
			return finish(nil, fmt.Errorf("invalid syntax binding"))
		}
		local, err := syntaxScope(name.content, a[1], ctx.env)
		return finish(ctx.with(local), ctx.origin.wrap(err))
	})
	bind("install-syntax", 1, func(ctx *compileContext, a []Expr) evalStep {
		name := syntaxTag(ctx.env, a[0]).content
		if !phaseDeclaration(name) {
			return finish(nil, fmt.Errorf("invalid transformer declaration"))
		}
		args, err := unpack(a[0].(*Pair).cdr)
		if err != nil {
			return finish(nil, err)
		}
		next := ctx.blockScope()
		return push(evalSpecialForm(name, args, next.env), frame{name: "core transformer", unwind: a[0].(*Pair).origin.wrap, resume: func(Expr) evalStep {
			return returned(next)
		}})
	})
}

func (c *schemeCompiler) ready(next func() evalStep) evalStep {
	if c.active.env != nil {
		return next()
	}
	return then("bootstrap", c.bootstrap(), func(proc Expr) evalStep {
		c.active = proc.(Procedure)
		return next()
	})
}
