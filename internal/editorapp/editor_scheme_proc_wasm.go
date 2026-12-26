//go:build js && wasm

package editorapp

import (
	"fmt"
	"time"

	"calculator/internal/scheme"
)

func validateSchemeCallable(name string, v scheme.Expr) error {
	if v == nil {
		return fmt.Errorf("%s expects a procedure", name)
	}
	switch v.(type) {
	case scheme.Boolean, scheme.Number, *scheme.String, scheme.Symbol, scheme.Nil, *scheme.Pair, *scheme.Vector, scheme.Character:
		return fmt.Errorf("%s expects a procedure, got %s", name, scheme.Print(v))
	default:
		return nil
	}
}

func (a *EditorApp) callSchemeExpr(fn scheme.Expr, args []scheme.Expr) (scheme.Expr, error) {
	if a == nil || fn == nil {
		return scheme.Boolean(false), nil
	}
	if c, ok := fn.(*scheme.VMClosure); ok {
		return runVMClosureBudget(c, args, a.env, a.stepBudget)
	}
	quoted := make([]scheme.Expr, 0, len(args)+1)
	quoted = append(quoted, scheme.MakeList(scheme.NewSymbol("quote"), fn))
	for _, arg := range args {
		quoted = append(quoted, scheme.MakeList(scheme.NewSymbol("quote"), arg))
	}
	chunk, err := scheme.CompileExpr(scheme.MakeList(quoted...), a.env)
	if err != nil {
		return nil, err
	}
	return runVMWithBudget(scheme.NewVM(chunk, a.env), a.stepBudget)
}

func (a *EditorApp) closeSchemeProcs() {}

func (a *EditorApp) waitSchemeProcs(_ time.Duration) bool { return true }

func (a *EditorApp) registerSchemeProcPrimitives() {
	env := a.env
	varPrim := func(name string, f func([]scheme.Expr) (scheme.Expr, error)) {
		env.Define(name, scheme.NewAction(name, f))
	}

	varPrim("editor-process-start", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 4 || len(args) > 5 {
			return nil, fmt.Errorf("editor-process-start expects 4 or 5 arguments")
		}
		if _, ok := args[0].(*scheme.String); !ok {
			if _, okSym := args[0].(scheme.Symbol); !okSym {
				return nil, fmt.Errorf("editor-process-start expects a string or symbol name")
			}
		}
		if _, err := expectString("editor-process-start dir", args[1]); err != nil {
			return nil, err
		}
		if _, err := expectString("editor-process-start cmd", args[2]); err != nil {
			return nil, err
		}
		if err := validateSchemeCallable("editor-process-start on-line-cb", args[3]); err != nil {
			return nil, err
		}
		if len(args) == 5 && scheme.IsTrue(args[4]) {
			if err := validateSchemeCallable("editor-process-start on-exit-cb", args[4]); err != nil {
				return nil, err
			}
		}
		return scheme.Boolean(false), nil
	})

	scheme.Primitive(env, "editor-process-send!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		if _, err := expectInt("editor-process-send! proc-id", args[0]); err != nil {
			return nil, err
		}
		if _, err := expectString("editor-process-send! data", args[1]); err != nil {
			return nil, err
		}
		return scheme.Boolean(false), nil
	})

	scheme.Primitive(env, "editor-process-eof!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		if _, err := expectInt("editor-process-eof! proc-id", args[0]); err != nil {
			return nil, err
		}
		return scheme.Boolean(false), nil
	})

	scheme.Primitive(env, "editor-process-alive?", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		if _, err := expectInt("editor-process-alive? proc-id", args[0]); err != nil {
			return nil, err
		}
		return scheme.Boolean(false), nil
	})

	scheme.Primitive(env, "editor-process-kill!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		if _, err := expectInt("editor-process-kill! proc-id", args[0]); err != nil {
			return nil, err
		}
		return scheme.Boolean(false), nil
	})

	a.registerTimerAndJSONPrimitives()
}
