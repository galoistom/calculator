package editorapp

import (
	"strings"
	"testing"

	"calculator/editor"
	"calculator/internal/scheme"
)

func evalFloatExpr(t *testing.T, app *EditorApp, src string) scheme.Expr {
	t.Helper()
	chunk, err := scheme.CompileSource("<test>", src, app.Env())
	if err != nil {
		t.Fatalf("compile %q failed: %v", src, err)
	}
	res, err := runVMWithBudget(scheme.NewVM(chunk, app.Env()), DefaultEditorStepBudget)
	if err != nil {
		t.Fatalf("eval %q failed: %v", src, err)
	}
	return res
}

func evalFloatExpectErr(t *testing.T, app *EditorApp, src string) {
	t.Helper()
	chunk, err := scheme.CompileSource("<test>", src, app.Env())
	if err != nil {
		t.Fatalf("compile %q failed unexpectedly: %v", src, err)
	}
	_, err = runVMWithBudget(scheme.NewVM(chunk, app.Env()), DefaultEditorStepBudget)
	if err == nil {
		t.Fatalf("eval %q succeeded, expected error", src)
	}
}

func TestEditorFloatDefaultsAndLifecycle(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "hello")
	sess := app.Session()

	// Closed state for all query/mutator primitives.
	if got := evalFloatExpr(t, app, `(editor-float-visible?)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("visible? closed = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-info)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("info closed = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-get-selected)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("get-selected closed = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-selected-text)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("selected-text closed = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-set-selected! 0)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("set-selected! closed = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-move-selected! 1)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("move-selected! closed = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-scroll! 2)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("scroll! closed = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-set-lines! '("a"))`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("set-lines! closed = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-set-title! "t")`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("set-title! closed = %v, want #f", got)
	}

	// Open with default options.
	if got := evalFloatExpr(t, app, `(editor-float-open! '("alpha" "beta" "gamma"))`); !editorExprEqual(got, scheme.Boolean(true)) {
		t.Fatalf("open! = %v, want #t", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-visible?)`); !editorExprEqual(got, scheme.Boolean(true)) {
		t.Fatalf("visible? open = %v, want #t", got)
	}
	fw := sess.GetFloat()
	if fw == nil {
		t.Fatalf("GetFloat() = nil after open!")
	}
	if fw.Anchor != editor.FloatAnchorCursor || !fw.AutoCursor || !fw.Border || fw.ASCIIBorder || fw.PadX != 1 || fw.HasSelection {
		t.Fatalf("unexpected default FloatWindow: %+v", fw)
	}
	if len(fw.Lines) != 3 || fw.Lines[0] != "alpha" || fw.Lines[2] != "gamma" {
		t.Fatalf("unexpected Lines: %#v", fw.Lines)
	}

	// Close returns #t and hides window.
	if got := evalFloatExpr(t, app, `(editor-float-close!)`); !editorExprEqual(got, scheme.Boolean(true)) {
		t.Fatalf("close! = %v, want #t", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-visible?)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("visible? after close! = %v, want #f", got)
	}
}

func TestEditorFloatOpenWithOptsAndInfo(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "hello")
	sess := app.Session()

	src := `(editor-float-open!
		'("one" "two" "three" "four")
		'((title . "Completions")
		  (anchor . bottom-right)
		  (border . #f)
		  (ascii-border . #t)
		  (width . 24)
		  (height . 6)
		  (max-width . 40)
		  (max-height . 10)
		  (scroll-top . 1)
		  (pad-x . 2)
		  (selected . 2)))`
	if got := evalFloatExpr(t, app, src); !editorExprEqual(got, scheme.Boolean(true)) {
		t.Fatalf("open! with opts = %v, want #t", got)
	}
	fw := sess.GetFloat()
	if fw == nil {
		t.Fatalf("GetFloat() = nil")
	}
	if fw.Title != "Completions" || fw.Anchor != editor.FloatAnchorBottomRight || fw.AutoCursor ||
		fw.Border || !fw.ASCIIBorder || fw.Width != 24 || fw.Height != 6 ||
		fw.MaxWidth != 40 || fw.MaxHeight != 10 || fw.ScrollTop != 1 || fw.PadX != 2 ||
		!fw.HasSelection || fw.Selected != 2 {
		t.Fatalf("unexpected FloatWindow fields: %+v", fw)
	}

	// Verify editor-float-info alist contents.
	checkInfo := func(expr string, want scheme.Expr) {
		t.Helper()
		got := evalFloatExpr(t, app, `(cdr (assq '`+expr+` (editor-float-info)))`)
		if !editorExprEqual(got, want) {
			t.Fatalf("info[%s] = %v, want %v", expr, got, want)
		}
	}
	x, y, w, h := sess.FloatRect()
	checkInfo("title", scheme.NewString("Completions"))
	checkInfo("anchor", scheme.NewSymbol("bottom-right"))
	checkInfo("x", scheme.Integer(x))
	checkInfo("y", scheme.Integer(y))
	checkInfo("width", scheme.Integer(w))
	checkInfo("height", scheme.Integer(h))
	checkInfo("scroll-top", scheme.Integer(1))
	checkInfo("selected", scheme.Integer(2))
	checkInfo("line-count", scheme.Integer(4))

	// Explicit row/col disables AutoCursor on cursor anchor.
	evalFloatExpr(t, app, `(editor-float-open! '("a") '((anchor . "cursor") (row . 5) (col . 10)))`)
	fw = sess.GetFloat()
	if fw.AutoCursor || fw.Row != 5 || fw.Col != 10 || fw.Anchor != editor.FloatAnchorCursor {
		t.Fatalf("explicit row/col should disable AutoCursor: %+v", fw)
	}

	// All remaining anchors accepted.
	for _, tc := range []struct {
		opt  string
		want editor.FloatAnchor
		sym  string
	}{
		{"'bottom-full", editor.FloatAnchorBottomFull, "bottom-full"},
		{"'center", editor.FloatAnchorCenter, "center"},
		{"\"top-right\"", editor.FloatAnchorTopRight, "top-right"},
	} {
		evalFloatExpr(t, app, `(editor-float-open! '("x") (list (cons 'anchor `+tc.opt+`)))`)
		if sess.GetFloat().Anchor != tc.want {
			t.Fatalf("anchor %s got %v, want %v", tc.opt, sess.GetFloat().Anchor, tc.want)
		}
		if got := evalFloatExpr(t, app, `(cdr (assq 'anchor (editor-float-info)))`); !editorExprEqual(got, scheme.NewSymbol(tc.sym)) {
			t.Fatalf("info[anchor] = %v, want %s", got, tc.sym)
		}
	}

	// selected #f and negative disable selection; empty list lines works.
	evalFloatExpr(t, app, `(editor-float-open! '() '((selected . 3)))`)
	if fw := sess.GetFloat(); fw.Lines == nil || len(fw.Lines) != 0 || fw.HasSelection {
		t.Fatalf("empty open! unexpected state: %+v", fw)
	}
	evalFloatExpr(t, app, `(editor-float-open! '("a" "b") '((selected . #f)))`)
	if sess.GetFloat().HasSelection {
		t.Fatalf("selected . #f should leave HasSelection=false")
	}
	evalFloatExpr(t, app, `(editor-float-open! '("a" "b") '((selected . -1)))`)
	if sess.GetFloat().HasSelection {
		t.Fatalf("selected . -1 should leave HasSelection=false")
	}
}

func TestEditorFloatSelectionLinesTitleAndScroll(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "hello")

	evalFloatExpr(t, app, `(editor-float-open! '("zero" "one" "two" "three"))`)

	// No selection initially.
	if got := evalFloatExpr(t, app, `(editor-float-get-selected)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("initial get-selected = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-selected-text)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("initial selected-text = %v, want #f", got)
	}

	// move-selected! from no selection.
	if got := evalFloatExpr(t, app, `(editor-float-move-selected! 1)`); !editorExprEqual(got, scheme.Integer(0)) {
		t.Fatalf("move-selected! 1 from none = %v, want 0", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-selected-text)`); !editorExprEqual(got, scheme.NewString("zero")) {
		t.Fatalf("selected-text = %v, want \"zero\"", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-move-selected! 2)`); !editorExprEqual(got, scheme.Integer(2)) {
		t.Fatalf("move-selected! 2 = %v, want 2", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-move-selected! 10)`); !editorExprEqual(got, scheme.Integer(3)) {
		t.Fatalf("move-selected! 10 = %v, want 3 (clamped)", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-selected-text)`); !editorExprEqual(got, scheme.NewString("three")) {
		t.Fatalf("selected-text = %v, want \"three\"", got)
	}

	// Clear selection with #f and negative index.
	if got := evalFloatExpr(t, app, `(editor-float-set-selected! #f)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("set-selected! #f = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-get-selected)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("get-selected after #f = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-move-selected! -1)`); !editorExprEqual(got, scheme.Integer(3)) {
		t.Fatalf("move-selected! -1 from none = %v, want 3", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-set-selected! -5)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("set-selected! -5 = %v, want #f", got)
	}

	// set-selected! clamps high index.
	if got := evalFloatExpr(t, app, `(editor-float-set-selected! 99)`); !editorExprEqual(got, scheme.Integer(3)) {
		t.Fatalf("set-selected! 99 = %v, want 3", got)
	}

	// set-lines! clamps selected when shrinking.
	if got := evalFloatExpr(t, app, `(editor-float-set-lines! '("first" "second"))`); !editorExprEqual(got, scheme.Boolean(true)) {
		t.Fatalf("set-lines! = %v, want #t", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-get-selected)`); !editorExprEqual(got, scheme.Integer(1)) {
		t.Fatalf("get-selected after shrink = %v, want 1", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-selected-text)`); !editorExprEqual(got, scheme.NewString("second")) {
		t.Fatalf("selected-text after shrink = %v, want \"second\"", got)
	}

	// set-title! updates title.
	if got := evalFloatExpr(t, app, `(editor-float-set-title! "Updated")`); !editorExprEqual(got, scheme.Boolean(true)) {
		t.Fatalf("set-title! = %v, want #t", got)
	}
	if got := evalFloatExpr(t, app, `(cdr (assq 'title (editor-float-info)))`); !editorExprEqual(got, scheme.NewString("Updated")) {
		t.Fatalf("info[title] after set-title! = %v, want \"Updated\"", got)
	}

	// scroll! updates and clamps >= 0.
	if got := evalFloatExpr(t, app, `(editor-float-scroll! 3)`); !editorExprEqual(got, scheme.Integer(3)) {
		t.Fatalf("scroll! 3 = %v, want 3", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-scroll! -10)`); !editorExprEqual(got, scheme.Integer(0)) {
		t.Fatalf("scroll! -10 = %v, want 0", got)
	}

	// Empty lines clears selection and move-selected! returns #f.
	evalFloatExpr(t, app, `(editor-float-set-lines! '())`)
	if got := evalFloatExpr(t, app, `(editor-float-get-selected)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("get-selected on empty = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-float-move-selected! 1)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("move-selected! on empty = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(cdr (assq 'scroll-top (editor-float-info)))`); !editorExprEqual(got, scheme.Integer(0)) {
		t.Fatalf("scroll-top on empty = %v, want 0", got)
	}
}

func TestEditorFloatInvalidArgs(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "hello")

	cases := []string{
		`(editor-float-open!)`,
		`(editor-float-open! '("a") '() 'extra)`,
		`(editor-float-open! "not-a-list")`,
		`(editor-float-open! '(1 2 3))`,
		`(editor-float-open! '("a") 'not-an-alist)`,
		`(editor-float-open! '("a") '(123))`,
		`(editor-float-open! '("a") '(("title" . "bad-key")))`,
		`(editor-float-open! '("a") '((unknown . 1)))`,
		`(editor-float-open! '("a") '((title . 42)))`,
		`(editor-float-open! '("a") '((anchor . invalid-anchor)))`,
		`(editor-float-open! '("a") '((anchor . 123)))`,
		`(editor-float-open! '("a") '((width . "wide")))`,
		`(editor-float-open! '("a") '((selected . "zero")))`,
		`(editor-float-set-lines! 123)`,
		`(editor-float-set-title! 123)`,
		`(editor-float-set-selected! "bad")`,
		`(editor-float-move-selected! "bad")`,
		`(editor-float-scroll! "bad")`,
	}
	for _, src := range cases {
		t.Run(strings.TrimSpace(src), func(t *testing.T) {
			evalFloatExpectErr(t, app, src)
		})
	}
}
