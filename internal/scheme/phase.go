package scheme

import "fmt"

// Phase 1 has its own standard library and interaction environment. A lexical
// child inherits earlier helpers but keeps its own declarations private.
func (env *Environment) phaseScope() (*Environment, error) {
	if env.target != nil {
		return nil, fmt.Errorf("phase 2 is not supported inside phase 1")
	}
	if env.phase != nil {
		return env.phase, nil
	}
	for outer := env.parent; outer != nil; outer = outer.parent {
		if outer.phase != nil {
			env.phase = NewEnvironment(outer.phase)
			break
		}
	}
	if env.phase == nil {
		local, err := InitEnvironment()
		if err != nil {
			return nil, err
		}
		env.phase = local
	}
	env.phase.expander = env.activeExpander()
	env.phase.target = env
	env.phase.expansionDepth = env.expansionDepth
	return env.phase, nil
}

func (env *Environment) phaseOnly(id Symbol) bool {
	for id.mark != nil {
		if id.mark.definition != nil {
			env = id.mark.definition
		}
		id.mark = id.mark.previous
	}
	for scope := env; scope != nil; scope = scope.parent {
		if scope.phase != nil && scope.phase.hasLocal(id.key()) {
			return true
		}
	}
	return false
}

func evalPhase(name string, args []Expr, env *Environment) evalStep {
	local, err := env.phaseScope()
	if err != nil {
		return finish(nil, err)
	}
	var step evalStep
	if name == "define-for-syntax" {
		step = evalDefinition(args, local)
	} else if len(args) == 0 {
		return returned(Symbol{content: "ok"})
	} else {
		step = tailSequence(args, local)
	}
	return await(name, step, func(Expr) evalStep { return returned(Symbol{content: "ok"}) })
}

// Standalone declarations follow the same lowering path as a file block.
// Keep an explicit begin intact so its signatures and aliases stay top-level.
func expansionUnit(code Expr, env *Environment, session bool) Expr {
	tag := syntaxTag(env, code).content
	if phaseDeclaration(tag) || (session && tag == "define") {
		return makeList(typedKeyword("begin"), code)
	}
	return code
}

func phaseDeclaration(name string) bool {
	switch name {
	case "define-for-syntax", "begin-for-syntax", "define-syntax", "defmacro":
		return true
	}
	return false
}

// Following a hygiene mark while executing a transformer must not jump back
// into the runtime value environment. Use the corresponding helper bindings
// or the isolated standard library when the defining site has no helpers.
func (env *Environment) markScope(def *Environment) *Environment {
	if def == nil || env == nil {
		return def
	}
	if env.target == nil {
		if def.target != nil {
			return def.target
		}
		return def
	}
	if def.target != nil {
		return def
	}
	for p := def; p != nil; p = p.parent {
		if p.phase != nil {
			return p.phase
		}
	}
	for env.target != nil {
		env = env.parent
	}
	return env
}

func (env *Environment) missingValue(id Symbol) error {
	if env.target != nil {
		return fmt.Errorf("phase 1: unbound variable: %s (use define-for-syntax)", Print(id))
	}
	if env.phaseOnly(id) {
		return fmt.Errorf("phase 0: %s is only bound in phase 1", Print(id))
	}
	return fmt.Errorf("unbound variable: %s", Print(id))
}
