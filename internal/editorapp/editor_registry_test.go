package editorapp

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"calculator/editor"
	"calculator/internal/scheme"
)

func newTestRegistryApp(t *testing.T) *EditorApp {
	t.Helper()
	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("*scratch*", ""), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	t.Cleanup(func() {
		app.cleanupRegistryState()
	})
	app.registerRegistryPrimitives()
	return app
}

func evalRegistryExpr(t *testing.T, app *EditorApp, src string) scheme.Expr {
	t.Helper()
	chunk, err := scheme.CompileSource("editor_registry_test.scm", src, app.env)
	if err != nil {
		t.Fatalf("compile %q: %v", src, err)
	}
	val, err := runVMWithBudget(scheme.NewVM(chunk, app.env), app.stepBudget)
	if err != nil {
		t.Fatalf("eval %q: %v", src, err)
	}
	return val
}

func TestEditorRegistryCommandsAndCaching(t *testing.T) {
	app := newTestRegistryApp(t)
	reg := getEditorRegistry(app)
	reg.mu.Lock()
	reg.commands = make(map[string]editorCommandEntry)
	reg.sorted = nil
	reg.sortedExpr = nil
	reg.dirty = true
	reg.mu.Unlock()

	if got := evalRegistryExpr(t, app, `(editor-reg-command-count)`); !editorExprEqual(got, scheme.Integer(0)) {
		t.Fatalf("initial count = %v, want 0", got)
	}
	if got := evalRegistryExpr(t, app, `(editor-reg-command-doc "missing")`); got.Print() != "" {
		t.Fatalf("missing doc = %q, want empty", got.Print())
	}
	if got := evalRegistryExpr(t, app, `(editor-reg-command-proc "missing")`); got != scheme.Boolean(false) {
		t.Fatalf("missing proc = %v, want #f", got)
	}
	if got := evalRegistryExpr(t, app, `(editor-reg-list-commands)`); !isNull(got) {
		t.Fatalf("empty list = %v, want null", got)
	}

	// Insert with string and symbol names.
	res := evalRegistryExpr(t, app, `(editor-reg-define-command! "save-buffer" "Save current buffer" (lambda () 'saved))`)
	if res.Print() != "save-buffer" {
		t.Fatalf("define-command! returned %q, want %q", res.Print(), "save-buffer")
	}
	res = evalRegistryExpr(t, app, `(editor-reg-define-command! 'find-file "Open a file" (lambda () 'opened))`)
	if res.Print() != "find-file" {
		t.Fatalf("define-command! (symbol) returned %q, want %q", res.Print(), "find-file")
	}
	evalRegistryExpr(t, app, `(editor-reg-define-command! "alpha-cmd" "First alphabetically" (lambda () 'alpha))`)

	if got := evalRegistryExpr(t, app, `(editor-reg-command-count)`); !editorExprEqual(got, scheme.Integer(3)) {
		t.Fatalf("count = %v, want 3", got)
	}

	// Doc/proc lookup (both string and symbol).
	if got := evalRegistryExpr(t, app, `(editor-reg-command-doc 'save-buffer)`); got.Print() != "Save current buffer" {
		t.Fatalf("doc(save-buffer) = %q", got.Print())
	}
	if got := evalRegistryExpr(t, app, `(editor-reg-command-doc "find-file")`); got.Print() != "Open a file" {
		t.Fatalf("doc(find-file) = %q", got.Print())
	}
	if got := evalRegistryExpr(t, app, `((editor-reg-command-proc "save-buffer"))`); got != (scheme.NewSymbol("saved")) {
		t.Fatalf("calling proc(save-buffer) = %v, want saved", got)
	}

	// Go helpers.
	if doc := app.registryCommandDoc("find-file"); doc != "Open a file" {
		t.Fatalf("registryCommandDoc = %q, want %q", doc, "Open a file")
	}
	if doc := app.registryCommandDoc("nonexistent"); doc != "" {
		t.Fatalf("registryCommandDoc(missing) = %q, want empty", doc)
	}
	if _, ok := app.registryCommandProc("save-buffer"); !ok {
		t.Fatalf("registryCommandProc(save-buffer) ok = false, want true")
	}
	if _, ok := app.registryCommandProc("nonexistent"); ok {
		t.Fatalf("registryCommandProc(missing) ok = true, want false")
	}
	wantSorted := []string{"alpha-cmd", "find-file", "save-buffer"}
	if got := app.registryListCommands(); !slices.Equal(got, wantSorted) {
		t.Fatalf("registryListCommands = %v, want %v", got, wantSorted)
	}

	// Mutating returned slice must not corrupt cached sorted slice.
	goList := app.registryListCommands()
	goList[0] = "MUTATED"
	if got := app.registryListCommands(); !slices.Equal(got, wantSorted) {
		t.Fatalf("cached slice corrupted: %v", got)
	}

	// Scheme sorted list cache: exact same *scheme.Pair returned when unchanged.
	list1 := evalRegistryExpr(t, app, `(editor-reg-list-commands)`)
	list2 := evalRegistryExpr(t, app, `(editor-reg-list-commands)`)
	if list1 != list2 {
		t.Fatalf("expected cached sorted list to be identical pointer when unchanged")
	}
	gotNames, err := exprToStringList("test", list1)
	if err != nil {
		t.Fatalf("exprToStringList: %v", err)
	}
	if !slices.Equal(gotNames, wantSorted) {
		t.Fatalf("scheme list-commands = %v, want %v", gotNames, wantSorted)
	}

	// Updating an existing command must keep the cached sorted list intact.
	evalRegistryExpr(t, app, `(editor-reg-define-command! "save-buffer" "Updated doc" (lambda () 'saved-v2))`)
	list3 := evalRegistryExpr(t, app, `(editor-reg-list-commands)`)
	if list3 != list1 {
		t.Fatalf("expected cache preserved on existing command update")
	}
	if got := app.registryCommandDoc("save-buffer"); got != "Updated doc" {
		t.Fatalf("updated doc = %q, want %q", got, "Updated doc")
	}
	if got := evalRegistryExpr(t, app, `((editor-reg-command-proc "save-buffer"))`); got != (scheme.NewSymbol("saved-v2")) {
		t.Fatalf("updated proc returned %v, want saved-v2", got)
	}

	// Inserting a brand-new command must invalidate the cache.
	evalRegistryExpr(t, app, `(editor-reg-define-command! "beta-cmd" "Inserted later" (lambda () 'beta))`)
	list4 := evalRegistryExpr(t, app, `(editor-reg-list-commands)`)
	if list4 == list1 {
		t.Fatalf("expected cache invalidated on new command insert")
	}
	wantSorted = []string{"alpha-cmd", "beta-cmd", "find-file", "save-buffer"}
	gotNames, err = exprToStringList("test", list4)
	if err != nil {
		t.Fatalf("exprToStringList after insert: %v", err)
	}
	if !slices.Equal(gotNames, wantSorted) {
		t.Fatalf("scheme list-commands after insert = %v, want %v", gotNames, wantSorted)
	}

	// cleanupRegistryState drops entry cleanly.
	app.cleanupRegistryState()
	if got := app.registryListCommands(); len(got) != 0 {
		t.Fatalf("after cleanup, registryListCommands = %v, want empty", got)
	}
}

func TestEditorRegistrySplitKeySequence(t *testing.T) {
	app := newTestRegistryApp(t)

	cases := []struct {
		expr string
		want []string
	}{
		{`(editor-split-key-sequence "")`, nil},
		{`(editor-split-key-sequence "   ")`, nil},
		{`(editor-split-key-sequence " ")`, []string{" "}},
		{`(editor-split-key-sequence "C-x   C-f")`, []string{"C-x", "C-f"}},
		{`(editor-split-key-sequence "  M-x   save-buffer  ")`, []string{"M-x", "save-buffer"}},
		{`(editor-split-key-sequence "M-.")`, []string{"M-."}},
		{`(editor-split-key-sequence 'C-x)`, []string{"C-x"}},
		{`(editor-split-key-sequence 42)`, []string{"42"}},
	}

	for _, tc := range cases {
		gotExpr := evalRegistryExpr(t, app, tc.expr)
		got, err := exprToStringList("split", gotExpr)
		if err != nil {
			t.Fatalf("%s: exprToStringList: %v", tc.expr, err)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%s = %v, want %v", tc.expr, got, tc.want)
		}
	}
}

func TestEditorRegistryDefine500Performance(t *testing.T) {
	app := newTestRegistryApp(t)
	reg := getEditorRegistry(app)
	reg.mu.Lock()
	reg.commands = make(map[string]editorCommandEntry)
	reg.sorted = nil
	reg.sortedExpr = nil
	reg.dirty = true
	reg.mu.Unlock()
	proc := scheme.NewSymbol("noop")

	start := time.Now()
	for i := 0; i < 500; i++ {
		reg.defineCommand(fmt.Sprintf("cmd-%04d", 500-i), "doc", proc)
	}
	elapsed := time.Since(start)
	if elapsed >= 5*time.Millisecond {
		t.Fatalf("registering 500 commands took %v, want < 5ms", elapsed)
	}
	if reg.commandCount() != 500 {
		t.Fatalf("commandCount = %d, want 500", reg.commandCount())
	}
	sorted := reg.listCommands()
	if len(sorted) != 500 || sorted[0] != "cmd-0001" || sorted[499] != "cmd-0500" {
		t.Fatalf("unexpected sorted bounds: len=%d first=%q last=%q", len(sorted), sorted[0], sorted[len(sorted)-1])
	}
}
