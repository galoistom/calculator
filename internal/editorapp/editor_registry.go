package editorapp

import (
	"slices"
	"strings"
	"sync"

	"calculator/internal/scheme"
)

type editorCommandEntry struct {
	doc  string
	proc scheme.Expr
}

type editorRegistry struct {
	mu         sync.RWMutex
	commands   map[string]editorCommandEntry
	sorted     []string
	sortedExpr scheme.Expr
	dirty      bool
}

var (
	editorRegistriesMu sync.RWMutex
	editorRegistries   = make(map[*EditorApp]*editorRegistry)
)

func getEditorRegistry(a *EditorApp) *editorRegistry {
	editorRegistriesMu.RLock()
	reg, ok := editorRegistries[a]
	editorRegistriesMu.RUnlock()
	if ok {
		return reg
	}
	editorRegistriesMu.Lock()
	defer editorRegistriesMu.Unlock()
	if reg, ok = editorRegistries[a]; ok {
		return reg
	}
	reg = &editorRegistry{
		commands: make(map[string]editorCommandEntry),
		dirty:    true,
	}
	editorRegistries[a] = reg
	return reg
}

func (a *EditorApp) cleanupRegistryState() {
	editorRegistriesMu.Lock()
	delete(editorRegistries, a)
	editorRegistriesMu.Unlock()
}

// editorRegistryExprToString mirrors editor->string in stdlib/editor/core.scm.
func editorRegistryExprToString(v scheme.Expr) string {
	switch x := v.(type) {
	case *scheme.String:
		return x.Print()
	case scheme.Symbol:
		return x.Name()
	case scheme.Number:
		return x.Print()
	default:
		return ""
	}
}

// splitKeySequenceGo mirrors split-key-sequence in stdlib/editor/core.scm:
// " " maps to [" "], and all other inputs split on ASCII space with trimming
// and collapsing of consecutive spaces.
func splitKeySequenceGo(s string) []string {
	if s == " " {
		return []string{" "}
	}
	var out []string
	start := -1
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' {
			if start >= 0 {
				out = append(out, s[start:i])
				start = -1
			}
		} else if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		out = append(out, s[start:])
	}
	return out
}

func (r *editorRegistry) defineCommand(name, doc string, proc scheme.Expr) {
	r.mu.Lock()
	_, exists := r.commands[name]
	r.commands[name] = editorCommandEntry{doc: doc, proc: proc}
	if !exists {
		r.dirty = true
		r.sortedExpr = nil
	}
	r.mu.Unlock()
}

func (r *editorRegistry) commandDoc(name string) string {
	r.mu.RLock()
	entry, ok := r.commands[name]
	r.mu.RUnlock()
	if !ok {
		return ""
	}
	return entry.doc
}

func (r *editorRegistry) commandProc(name string) (scheme.Expr, bool) {
	r.mu.RLock()
	entry, ok := r.commands[name]
	r.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return entry.proc, true
}

func (r *editorRegistry) commandCount() int {
	r.mu.RLock()
	n := len(r.commands)
	r.mu.RUnlock()
	return n
}

func (r *editorRegistry) ensureSortedLocked() {
	if !r.dirty && r.sortedExpr != nil {
		return
	}
	if r.dirty {
		names := make([]string, 0, len(r.commands))
		for k := range r.commands {
			names = append(names, k)
		}
		slices.SortFunc(names, strings.Compare)
		r.sorted = names
		r.dirty = false
	}
	items := make([]scheme.Expr, len(r.sorted))
	for i, name := range r.sorted {
		items[i] = scheme.NewString(name)
	}
	r.sortedExpr = scheme.MakeList(items...)
}

func (r *editorRegistry) listCommands() []string {
	r.mu.RLock()
	if !r.dirty {
		out := make([]string, len(r.sorted))
		copy(out, r.sorted)
		r.mu.RUnlock()
		return out
	}
	r.mu.RUnlock()

	r.mu.Lock()
	r.ensureSortedLocked()
	out := make([]string, len(r.sorted))
	copy(out, r.sorted)
	r.mu.Unlock()
	return out
}

func (r *editorRegistry) listCommandsExpr() scheme.Expr {
	r.mu.RLock()
	if !r.dirty && r.sortedExpr != nil {
		res := r.sortedExpr
		r.mu.RUnlock()
		return res
	}
	r.mu.RUnlock()

	r.mu.Lock()
	r.ensureSortedLocked()
	res := r.sortedExpr
	r.mu.Unlock()
	return res
}

func (a *EditorApp) registryCommandDoc(name string) string {
	return getEditorRegistry(a).commandDoc(name)
}

func (a *EditorApp) registryCommandProc(name string) (scheme.Expr, bool) {
	return getEditorRegistry(a).commandProc(name)
}

func (a *EditorApp) registryListCommands() []string {
	return getEditorRegistry(a).listCommands()
}

func (a *EditorApp) registerRegistryPrimitives() {
	env := a.env
	reg := getEditorRegistry(a)

	scheme.Primitive(env, "editor-reg-define-command!", 3, func(args []scheme.Expr) (scheme.Expr, error) {
		name := editorRegistryExprToString(args[0])
		doc := editorRegistryExprToString(args[1])
		reg.defineCommand(name, doc, args[2])
		return scheme.NewString(name), nil
	})
	scheme.Primitive(env, "editor-reg-command-doc", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		name := editorRegistryExprToString(args[0])
		return scheme.NewString(reg.commandDoc(name)), nil
	})
	scheme.Primitive(env, "editor-reg-command-proc", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		name := editorRegistryExprToString(args[0])
		proc, ok := reg.commandProc(name)
		if !ok {
			return scheme.Boolean(false), nil
		}
		return proc, nil
	})
	scheme.Primitive(env, "editor-reg-list-commands", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return reg.listCommandsExpr(), nil
	})
	scheme.Primitive(env, "editor-reg-command-count", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(reg.commandCount()), nil
	})
	scheme.Primitive(env, "editor-split-key-sequence", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		parts := splitKeySequenceGo(editorRegistryExprToString(args[0]))
		if len(parts) == 0 {
			return scheme.Nil{}, nil
		}
		items := make([]scheme.Expr, len(parts))
		for i, p := range parts {
			items[i] = scheme.NewString(p)
		}
		return scheme.MakeList(items...), nil
	})
}
