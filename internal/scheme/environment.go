package scheme

import "fmt"

// Environment holds one lexical scope. Closures share the bindings of their ancestors.
type Environment struct {
	expander       *schemeExpander
	phase          *Environment    // lazily allocated helper bindings for this scope
	target         *Environment    // non-nil in phase 1, points to the generated code's scope
	template       *ruleMatch      // lexical syntax-case captures
	compiler       *schemeCompiler // only set on the standard library scope
	expansionDepth *int
	epoch          *uint64
	bindings       map[string]Expr
	parent         *Environment
}

func NewEnvironment(parent *Environment) *Environment {
	var depth *int
	var epoch *uint64
	var target *Environment
	if parent == nil {
		depth = new(int)
		epoch = new(uint64)
		*epoch = 1
	} else {
		depth = parent.expansionDepth
		epoch = parent.epoch
		target = parent.target
	}
	return &Environment{target: target, expansionDepth: depth, epoch: epoch, bindings: make(map[string]Expr), parent: parent}
}

// Define creates or replaces a binding in this scope only.
func (env *Environment) Define(name string, value Expr) {
	env.bindings[name] = value
	if env.epoch != nil {
		*env.epoch++
	}
}

func (env *Environment) hasLocal(name string) bool {
	_, ok := env.bindings[name]
	return ok
}

func (env *Environment) resolve(name string) (*Environment, error) {
	for scope := env; scope != nil; scope = scope.parent {
		if scope.hasLocal(name) {
			return scope, nil
		}
	}
	return nil, fmt.Errorf("unbound variable: '%s", name)
}

// Lookup returns the nearest binding without forcing a delayed value.
func (env *Environment) Lookup(name string) (Expr, error) {
	scope, err := env.resolve(name)
	if err != nil {
		return nil, err
	}
	return scope.bindings[name], nil
}

// BoundNames returns all unique symbol names bound in env and its ancestor scopes.
func (env *Environment) BoundNames() []string {
	seen := make(map[string]struct{})
	var out []string
	for scope := env; scope != nil; scope = scope.parent {
		for k := range scope.bindings {
			if _, ok := seen[k]; !ok {
				seen[k] = struct{}{}
				out = append(out, k)
			}
		}
	}
	return out
}

// Set updates an existing binding in the nearest enclosing scope.
func (env *Environment) Set(name string, value Expr) error {
	scope, err := env.resolve(name)
	if err != nil {
		return err
	}
	scope.Define(name, value)
	return nil
}

// Extend binds procedure or macro arguments in a fresh child scope.
func (env *Environment) Extend(names, values []Expr) (*Environment, error) {
	if len(names) != len(values) {
		return nil, fmt.Errorf("expected %d bindings, got %d", len(names), len(values))
	}
	child := NewEnvironment(env)
	for i, name := range names {
		sym, ok := name.(Symbol)
		if !ok {
			return nil, fmt.Errorf("binding %d must be a symbol", i+1)
		}
		child.defineSymbol(sym, values[i])
	}
	return child, nil
}

// An environment is an opaque handle. Equality uses scope identity.
func (*Environment) exprNode()     {}
func (*Environment) Print() string { return "#<environment>" }

func registerEnvironments(builtins, interaction *Environment, ioState *ports) {
	primitive(builtins, "environment?", 1, func(args []Expr) (Expr, error) {
		_, ok := args[0].(*Environment)
		return truth(ok), nil
	})
	primitive(builtins, "interaction-environment", 0, func([]Expr) (Expr, error) {
		return interaction, nil
	})
	for _, name := range []string{"scheme-report-environment", "null-environment"} {
		primitive(builtins, name, 1, func(args []Expr) (Expr, error) {
			if !sameObject(args[0], integer(5)) {
				return nil, fmt.Errorf("%s supports only version 5", name)
			}
			if name == "null-environment" {
				return NewEnvironment(nil), nil
			}
			return initEnvironment(ioState)
		})
	}
}

// A resolved local key selects its exact lexical frame. The value itself
// lives under the original name so eval and set! share the same location.
func (env *Environment) defineSymbol(s Symbol, value Expr) {
	if s.mark != nil && s.mark.local {
		env.Define(s.key(), nil)
		s.mark = s.mark.previous
	}
	env.Define(s.key(), value)
}
