package main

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
	return Symbol{fmt.Sprintf("\x00g%d", nextSymbol.Add(1))}, nil
}

func registerExpansion(env *Environment) {
	env.Define("gensym", Action{"gensym", gensym})
	for _, name := range []string{"macroexpand-1", "macroexpand", "macroexpand-all"} {
		env.Define(name, contextualAction{name, func(args []Expr, env *Environment) evalStep {
			if len(args) != 1 {
				return finish(nil, fmt.Errorf("%s expects one argument", name))
			}
			code, err := actualValue(args[0], env)
			if err != nil {
				return finish(nil, err)
			}
			if cyclicCode(code, make(map[*Pair]bool)) {
				return finish(nil, fmt.Errorf("%s: cyclic code", name))
			}
			if name == "macroexpand-all" {
				return finish(expandTree(code, env, 0))
			}
			return finish(expandHead(code, env, name == "macroexpand-1"))
		}})
	}
}

const expansionLimit = 1024

// A chain covers consecutive outer rewrites, independent of tail calls.
type expansionTrace struct {
	steps int
	names []string
}

func (t *expansionTrace) expand(m Macro, args []Expr) (Expr, error) {
	t.steps++
	if len(t.names) == 8 {
		t.names = t.names[1:]
	}
	t.names = append(t.names, m.name)
	if t.steps > expansionLimit || *m.defEnv.expansionDepth >= 128 {
		return nil, fmt.Errorf("macro expansion limit exceeded (%s)", strings.Join(t.names, " -> "))
	}
	code, err := expandMacro(m, args)
	if err == nil && cyclicCode(code, make(map[*Pair]bool)) {
		err = fmt.Errorf("cyclic code")
	}
	if err != nil {
		return nil, fmt.Errorf("expanding %s: %w", strings.Join(t.names, " -> "), err)
	}
	return code, nil
}

// Only the transformer runs here. Its result belongs to the caller.
func expandMacro(m Macro, args []Expr) (Expr, error) {
	vars, vals, err := bindParameters(m.para, args)
	if err != nil {
		return nil, err
	}
	local, err := m.defEnv.Extend(vars, vals)
	if err != nil {
		return nil, err
	}
	depth := local.expansionDepth
	*depth++
	defer func() { *depth-- }()
	code, err := EvalSequence(m.body, local)
	if err != nil {
		return nil, err
	}
	return forceValue(code)
}

// Inspection never evaluates a computed operator or forces a delayed binding.
func expandHead(code Expr, env *Environment, once bool) (Expr, error) {
	var trace expansionTrace
	for {
		p, ok := code.(*Pair)
		if !ok {
			return code, nil
		}
		head := p.car
		if sym, ok := head.(Symbol); ok {
			head, _ = env.Lookup(sym.content)
		}
		m, ok := head.(Macro)
		if !ok {
			return code, nil
		}
		args, err := unpack(p.cdr)
		if err != nil {
			return nil, fmt.Errorf("expanding %s: %w", m.name, err)
		}
		code, err = trace.expand(m, args)
		if err != nil || once {
			return code, err
		}
	}
}
