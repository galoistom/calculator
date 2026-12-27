package scheme

import (
	"fmt"
	"strings"
	"sync/atomic"
)

var nextSymbol atomic.Uint64

// The reader cannot produce a NUL-prefixed identifier. Keep the private
// binding key distinct from the diagnostic spelling returned by Print.
func gensym(args []Expr) (Expr, error) {
	if len(args) != 0 {
		return nil, fmt.Errorf("gensym expects no arguments")
	}
	return Symbol{content: fmt.Sprintf("\x00g%d", nextSymbol.Add(1))}, nil
}

func registerExpansion(env *Environment) {
	registerSyntaxObjects(env)
	registerSyntaxCase(env)
	env.Define("gensym", Action{name: "gensym", arity: -1, f: gensym})
	for _, name := range []string{"macroexpand-1", "macroexpand", "macroexpand-all"} {
		env.Define(name, contextualAction{name, func(args []Expr, env *Environment) evalStep {
			if len(args) != 1 {
				return finish(nil, fmt.Errorf("%s expects one argument", name))
			}
			return await(name, tailEval(args[0], env), func(code Expr) evalStep {
				if stx, ok := code.(*syntaxObject); ok {
					raw, err := copySyntaxTree(stx.datum, nil, expandSyntax, stx.scope)
					if err != nil {
						return finish(nil, err)
					}
					scope := stx.scope
					if scope == nil {
						scope = NewEnvironment(nil)
					}
					return then(name, inspectExpansion(name, raw, scope), func(v Expr) evalStep {
						if v == raw {
							return returned(stx)
						}
						return finish(captureSyntax(v, stx.scope, stx.generatedOrigin(), nil))
					})
				}
				if cyclicCode(code) {
					return finish(nil, fmt.Errorf("%s: cyclic code", name))
				}
				return inspectExpansion(name, code, env)
			})
		}})
	}
}

func inspectExpansion(name string, code Expr, env *Environment) evalStep {
	if name == "macroexpand-all" {
		return expandTree(code, env, 0)
	}
	return expandHead(code, env, name == "macroexpand-1")
}

const expansionLimit = 1024

// A chain covers consecutive outer rewrites, independent of tail calls.
type expansionTrace struct {
	steps int
	names []string
}

func (t *expansionTrace) expand(m Macro, args []Expr, use *Environment, site *Pair, next continuation) evalStep {
	t.steps++
	if len(t.names) == 8 {
		t.names = t.names[1:]
	}
	t.names = append(t.names[:len(t.names):len(t.names)], m.name)
	chain := strings.Join(t.names, " -> ")
	if t.steps > expansionLimit || *m.defEnv.expansionDepth >= 128 {
		return finish(nil, fmt.Errorf("macro expansion limit exceeded (%s)", chain))
	}
	if m.rules != nil {
		e := use.activeExpander()
		if e == nil {
			e = m.rules.owner
		}
		if e != nil {
			return push(e.rewrite(m, args, use), frame{name: "syntax " + m.name, strict: true, resume: next,
				unwind: func(err error) error { return fmt.Errorf("expanding %s: %w", chain, err) }})
		}
		code, err := m.rules.rewrite(makeList(args...), m.defEnv, use)
		if err != nil {
			return finish(nil, fmt.Errorf("expanding %s: %w", chain, err))
		}
		return then("syntax "+m.name, returned(code), next)
	}
	var input *syntaxObject
	if m.transformer != nil {
		head := Expr(Symbol{content: m.name})
		var origin *Origin
		if site != nil {
			head, origin = site.car, site.origin
		}
		stx, err := captureSyntax(&Pair{car: head, cdr: makeList(args...), origin: origin}, use, origin, nil)
		if err != nil {
			return finish(nil, err)
		}
		input = stx.(*syntaxObject)
		args = []Expr{input}
	}
	vars, vals, err := bindParameters(m.para, args)
	if err != nil {
		return finish(nil, fmt.Errorf("expanding %s: %w", chain, err))
	}
	execution := m.defEnv
	if m.transformer != nil {
		execution = m.transformer
	}
	local, err := execution.Extend(vars, vals)
	if err != nil {
		return finish(nil, err)
	}
	if m.transformer != nil {
		local.template = newTemplateMatch(m.defEnv, use)
	}
	depth := local.expansionDepth
	*depth++
	return push(tailSequence(m.body, local), frame{guard: &extent{leave: func() error { *depth--; return nil }, reenter: func() error { *depth++; return nil }}, name: "macro " + m.name, strict: true,
		resume: func(code Expr) evalStep {
			if m.transformer != nil {
				out, ok := code.(*syntaxObject)
				if !ok {
					return finish(nil, input.origin.wrap(fmt.Errorf("expanding %s: expected a syntax object", chain)))
				}
				raw, err := copySyntaxTree(out, nil, expandSyntax, use)
				if err != nil {
					return finish(nil, err)
				}
				code = raw
				if p, ok := code.(*Pair); ok && p.origin == nil {
					p.origin = input.origin
				}
			}
			if cyclicCode(code) {
				return finish(nil, fmt.Errorf("expanding %s: cyclic code", chain))
			}
			return next(code)
		},
		unwind: func(err error) error {
			return fmt.Errorf("expanding %s: %w", chain, err)
		}})
}

// Inspection never evaluates a computed operator or forces a delayed binding.
func expandHead(code Expr, env *Environment, once bool) evalStep {
	engine := env.activeExpander()
	stop := returned
	if engine != nil {
		stop = func(v Expr) evalStep { return headResult(v, nil) }
	}
	var visit func(Expr, expansionTrace) evalStep
	visit = func(code Expr, trace expansionTrace) evalStep {
		p, ok := code.(*Pair)
		if !ok {
			return stop(code)
		}
		head := p.car
		if sym, ok := head.(Symbol); ok {
			head, _ = env.lookupSymbol(sym)
		}
		m, ok := head.(Macro)
		if !ok {
			return stop(code)
		}
		args, err := unpack(p.cdr)
		if err != nil {
			return finish(nil, fmt.Errorf("expanding %s: %w", m.name, err))
		}
		if engine != nil {
			return trace.expand(m, args, env, p, func(v Expr) evalStep {
				return headResult(v, func(next Expr) evalStep { return visit(next, trace) })
			})
		}
		if once {
			return trace.expand(m, args, env, p, returned)
		}
		return trace.expand(m, args, env, p, func(v Expr) evalStep { return visit(v, trace) })
	}
	if engine != nil {
		return engine.drive(code, once, func(v Expr) evalStep { return visit(v, expansionTrace{}) })
	}
	return visit(code, expansionTrace{})
}
