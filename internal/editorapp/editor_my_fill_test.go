package editorapp

import (
	"os"
	"path/filepath"
	"testing"

	"calculator/editor"
	"calculator/internal/scheme"
)

func TestPostSelfInsertHookAndUndoGroupPrimitives(t *testing.T) {
	app := newTestEditorApp(t, "notes.org", "")
	buf := app.Session().ActiveBuffer()

	// post-self-insert fires once per writable printable key insertion, not on Ctrl/Meta navigation or read-only buffers.
	evalFloatExpr(t, app, `(define test-psi-count 0)`)
	evalFloatExpr(t, app, `(add-hook! 'post-self-insert (lambda () (set! test-psi-count (+ test-psi-count 1))))`)

	sendText(app, "ab")
	if got := evalFloatExpr(t, app, `test-psi-count`); !editorExprEqual(got, scheme.Integer(2)) {
		t.Fatalf("after typing 'ab', test-psi-count = %v, want 2", got)
	}

	// Non-printable movement key does not trigger post-self-insert.
	sendKeys(app, "C-a")
	if got := evalFloatExpr(t, app, `test-psi-count`); !editorExprEqual(got, scheme.Integer(2)) {
		t.Fatalf("after C-a, test-psi-count = %v, want 2", got)
	}

	// Read-only buffer does not insert or trigger post-self-insert.
	buf.SetReadOnly(true)
	sendText(app, "c")
	if got := evalFloatExpr(t, app, `test-psi-count`); !editorExprEqual(got, scheme.Integer(2)) {
		t.Fatalf("on read-only buffer, test-psi-count = %v, want 2", got)
	}
	buf.SetReadOnly(false)

	// editor-begin-undo-group! / editor-end-undo-group! coalesce multiple edits into one Undo step.
	buf.Delete(0, buf.Len())
	sendKeys(app, "C-e")
	evalFloatExpr(t, app, `(begin
		(editor-insert! "seed")
		(editor-begin-undo-group!)
		(editor-delete! 0 4)
		(editor-set-point! 0)
		(editor-insert! "alpha-")
		(editor-insert! "beta")
		(editor-end-undo-group!))`)
	if got := buf.Text(); got != "alpha-beta" {
		t.Fatalf("after grouped edits buffer = %q, want %q", got, "alpha-beta")
	}
	sendKeys(app, "C-/")
	if got := buf.Text(); got != "seed" {
		t.Fatalf("single C-/ should revert entire undo group back to %q, got %q", "seed", got)
	}
}

func TestUserConfigModularLoadWithPostSelfInsert(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	cfgDir := filepath.Join(fakeHome, ".config", "calculator")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}

	pluginSrc := `(define user-auto-fill-on #f)
(define (user-expand-arrow)
  (if (and user-auto-fill-on (not (editor-read-only?)))
      (let ((pt (editor-point)))
        (if (and (>= pt 2) (string=? (editor-read-at (- pt 2) 2) "->"))
            (begin
              (editor-replace-range! (- pt 2) pt "\\rightarrow ")
              (editor-set-point! (editor-point)))
            #f))
      #f))
(add-hook! 'post-self-insert user-expand-arrow)
(define-command 'user-toggle-fill "Toggle test arrow expansion."
  (lambda () (set! user-auto-fill-on (not user-auto-fill-on))))`
	if err := os.WriteFile(filepath.Join(cfgDir, "my-fill.scm"), []byte(pluginSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	initSrc := `(editor-load-init-file! "~/.config/calculator/my-fill.scm")
(cc-set-key! "m" 'user-toggle-fill)`
	if err := os.WriteFile(filepath.Join(cfgDir, "init.scm"), []byte(initSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	app, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("math.org", ""), DefaultEditorOptions())
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions failed: %v", err)
	}
	t.Cleanup(func() { app.Close() })

	sendText(app, "-> ")
	if got := app.Session().ActiveBuffer().Text(); got != "-> " {
		t.Fatalf("before toggle, buffer = %q, want %q", got, "-> ")
	}

	sendKeys(app, "C-c", "m")
	sendText(app, "->")
	want := `-> \rightarrow `
	if got := app.Session().ActiveBuffer().Text(); got != want {
		t.Fatalf("after modular user plugin expansion, buffer = %q, want %q", got, want)
	}
}
