package editorapp

import (
	"strings"
	"testing"

	"calculator/editor"
	"calculator/internal/scheme"
)

func evalIntrospectSource(t *testing.T, app *EditorApp, name, src string) scheme.Expr {
	t.Helper()
	chunk, err := scheme.CompileSource(name, src, app.env)
	if err != nil {
		t.Fatalf("CompileSource(%s) failed: %v", name, err)
	}
	res, err := scheme.NewVM(chunk, app.env).Run()
	if err != nil {
		t.Fatalf("Run(%s) failed: %v", name, err)
	}
	return res
}

func newIntrospectTestApp(t *testing.T) *EditorApp {
	t.Helper()
	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	opts.AutoStartLSP = false
	app, err := NewEditorAppWithOptions(100, 32, editor.NewBuffer("*scratch*", "hello\nworld\n"), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions failed: %v", err)
	}
	t.Cleanup(func() { app.Close() })

	// Load whichkey.scm and describe.scm (until coordinator registers them in stdlib.go).
	for _, path := range []string{
		"stdlib/editor/whichkey.scm",
		"stdlib/editor/describe.scm",
	} {
		data, err := scheme.ReadStdlibFile(path)
		if err != nil {
			t.Fatalf("scheme.ReadStdlibFile(%s) failed: %v", path, err)
		}
		evalIntrospectSource(t, app, path, string(data))
	}
	return app
}

func exprString(e scheme.Expr) string {
	if s, ok := e.(*scheme.String); ok {
		return string(s.Chars())
	}
	return scheme.Print(e)
}

func exprBool(e scheme.Expr) bool {
	if b, ok := e.(scheme.Boolean); ok {
		return bool(b)
	}
	return false
}

func exprPairListToStrings(e scheme.Expr) []string {
	var out []string
	cur := e
	for !isNull(cur) {
		p, ok := cur.(*scheme.Pair)
		if !ok {
			break
		}
		out = append(out, exprString(p.Car()))
		cur = p.Cdr()
	}
	return out
}

func TestIntrospectWhichKeyPrefixEntriesAndFormat(t *testing.T) {
	app := newIntrospectTestApp(t)

	// Default enabled + mode toggle.
	if !exprBool(evalIntrospectSource(t, app, "wk-default", "which-key-enabled")) {
		t.Fatalf("expected which-key-enabled to default to #t")
	}
	evalIntrospectSource(t, app, "wk-toggle1", "(call-command 'which-key-mode)")
	if exprBool(evalIntrospectSource(t, app, "wk-off", "which-key-enabled")) {
		t.Fatalf("expected which-key-mode to toggle which-key-enabled to #f")
	}
	evalIntrospectSource(t, app, "wk-toggle2", "(call-command 'which-key-mode)")
	if !exprBool(evalIntrospectSource(t, app, "wk-on", "which-key-enabled")) {
		t.Fatalf("expected second which-key-mode to restore #t")
	}

	// Verify C-c d finds LSP bindings and is sorted.
	res := evalIntrospectSource(t, app, "wk-ccd", `(which-key-prefix-entries "C-c d")`)
	entries := make(map[string]string)
	var keys []string
	cur := res
	for !isNull(cur) {
		p, ok := cur.(*scheme.Pair)
		if !ok {
			t.Fatalf("expected list of pairs, got %T (%v)", cur, scheme.Print(cur))
		}
		entry, ok := p.Car().(*scheme.Pair)
		if !ok {
			t.Fatalf("expected pair entry, got %T (%v)", p.Car(), scheme.Print(p.Car()))
		}
		k := exprString(entry.Car())
		v := exprString(entry.Cdr())
		entries[k] = v
		keys = append(keys, k)
		cur = p.Cdr()
	}
	for i := 1; i < len(keys); i++ {
		if keys[i] < keys[i-1] {
			t.Fatalf("expected sorted entries, got %q before %q", keys[i-1], keys[i])
		}
	}
	for sub, wantCmd := range map[string]string{
		"d": "lsp-goto-definition",
		"r": "lsp-references",
		"h": "lsp-hover",
		"c": "lsp-complete",
		"f": "lsp-format",
		"l": "lsp-diagnostics",
	} {
		if got := entries[sub]; got != wantCmd {
			t.Fatalf("C-c d %s: got %q, want %q (all=%v)", sub, got, wantCmd, entries)
		}
	}

	// Verify C-c groups deeper prefixes as "+prefix".
	ccRes := evalIntrospectSource(t, app, "wk-cc", `(which-key-prefix-entries "C-c")`)
	ccMap := make(map[string]string)
	cur = ccRes
	for !isNull(cur) {
		p := cur.(*scheme.Pair)
		entry := p.Car().(*scheme.Pair)
		ccMap[exprString(entry.Car())] = exprString(entry.Cdr())
		cur = p.Cdr()
	}
	if ccMap["d"] != "+prefix" {
		t.Fatalf("expected C-c d to be grouped as +prefix, got %q", ccMap["d"])
	}
	if ccMap["w"] != "+prefix" {
		t.Fatalf("expected C-c w to be grouped as +prefix, got %q", ccMap["w"])
	}

	// Verify mode keymap overrides global keymap.
	evalIntrospectSource(t, app, "wk-mode", `
		(set! editor-current-mode 'wk-test-mode)
		(mode-set-key! 'wk-test-mode "C-c d d" 'custom-mode-def)
	`)
	overrideRes := evalIntrospectSource(t, app, "wk-override", `(alist-get (which-key-prefix-entries "C-c d") "d")`)
	if got := exprString(overrideRes); got != "custom-mode-def" {
		t.Fatalf("expected mode override for C-c d d, got %q", got)
	}
	evalIntrospectSource(t, app, "wk-restore-mode", `(set! editor-current-mode 'text-mode)`)

	// Verify format lines produces compact multi-column output.
	linesExpr := evalIntrospectSource(t, app, "wk-lines", `(which-key-format-lines "C-c d" 80)`)
	lines := exprPairListToStrings(linesExpr)
	if len(lines) == 0 {
		t.Fatalf("expected non-empty formatted lines")
	}
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "lsp-goto-definition") || !strings.Contains(joined, "lsp-references") {
		t.Fatalf("expected formatted lines to contain LSP commands, got:\n%s", joined)
	}
	if len(lines) >= len(entries) {
		t.Fatalf("expected multi-column packing (fewer lines %d than entries %d), got:\n%s", len(lines), len(entries), joined)
	}
}

func TestIntrospectWhichKeyBuffersAndQuit(t *testing.T) {
	app := newIntrospectTestApp(t)
	sess := app.Session()

	// C-h ? opens *Which-Key* in a split window.
	sendKeys(app, "C-h", "?")
	if got := sess.ActiveBuffer().Name(); got != "*Which-Key*" {
		t.Fatalf("expected active buffer *Which-Key*, got %q (msg=%q)", got, sess.Message())
	}
	if !sess.ActiveBuffer().ReadOnly() {
		t.Fatalf("expected *Which-Key* to be read-only")
	}
	wkText := sess.ActiveBuffer().Text()
	if !strings.Contains(wkText, "C-c -> +prefix") || !strings.Contains(wkText, "C-x -> +prefix") {
		t.Fatalf("expected top-level prefixes in *Which-Key*, got:\n%s", wkText)
	}
	if len(sess.Windows()) < 2 {
		t.Fatalf("expected *Which-Key* to open in a split window, got %d windows", len(sess.Windows()))
	}

	// q closes *Which-Key* cleanly back to *scratch*.
	sendKeys(app, "q")
	if got := sess.ActiveBuffer().Name(); got != "*scratch*" {
		t.Fatalf("expected q to return to *scratch*, got %q", got)
	}
	if len(sess.Windows()) != 1 {
		t.Fatalf("expected q to delete created split window, got %d windows", len(sess.Windows()))
	}

	// which-key-show-prefix prompt.
	evalIntrospectSource(t, app, "wk-show-prefix", `(call-command 'which-key-show-prefix)`)
	for _, ch := range []string{"C-c", " ", "d"} {
		sendKeys(app, ch)
	}
	// Send raw text directly via minibuffer for multi-char key prefix, then RET.
	evalIntrospectSource(t, app, "wk-mb-set", `(editor-minibuffer-set-text! "C-c d")`)
	sendKeys(app, "RET")
	if got := sess.ActiveBuffer().Name(); got != "*Which-Key*" {
		t.Fatalf("expected *Which-Key* after prefix prompt, got %q", got)
	}
	if !strings.Contains(sess.ActiveBuffer().Text(), "lsp-goto-definition") {
		t.Fatalf("expected lsp-goto-definition in *Which-Key* for C-c d, got:\n%s", sess.ActiveBuffer().Text())
	}
	sendKeys(app, "q")
}

func TestIntrospectDescribeCommandVariableAndSymbol(t *testing.T) {
	app := newIntrospectTestApp(t)
	sess := app.Session()

	// describe-command formats docstring and keybindings.
	cmdText := exprString(evalIntrospectSource(t, app, "desc-cmd-text", `(describe-command-text 'lsp-goto-definition)`))
	if !strings.Contains(cmdText, "lsp-goto-definition") {
		t.Fatalf("expected command name in describe-command-text, got:\n%s", cmdText)
	}
	if !strings.Contains(cmdText, "Jump to definition") {
		t.Fatalf("expected docstring in describe-command-text, got:\n%s", cmdText)
	}
	if !strings.Contains(cmdText, "C-c d d") || !strings.Contains(cmdText, "M-.") {
		t.Fatalf("expected keybindings in describe-command-text, got:\n%s", cmdText)
	}

	// C-h f interactive via ido-start!.
	sendKeys(app, "C-h", "f")
	sendText(app, "lsp-goto-definition")
	sendKeys(app, "RET")
	if got := sess.ActiveBuffer().Name(); got != "*Help*" {
		t.Fatalf("expected *Help* after C-h f, got %q (msg=%q)", got, sess.Message())
	}
	if !sess.ActiveBuffer().ReadOnly() {
		t.Fatalf("expected *Help* to be read-only")
	}
	if !strings.Contains(sess.ActiveBuffer().Text(), "C-c d d") {
		t.Fatalf("expected keybindings in *Help*, got:\n%s", sess.ActiveBuffer().Text())
	}
	sendKeys(app, "q")
	if got := sess.ActiveBuffer().Name(); got != "*scratch*" {
		t.Fatalf("expected q from *Help* to restore *scratch*, got %q", got)
	}

	// describe-variable shows live value and description.
	for _, v := range []struct {
		name string
		want string
	}{
		{"tab-width", "4"},
		{"line-numbers", "#"},
		{"which-key-enabled", "#t"},
		{"lsp-auto-start", "#t"},
		{"ido-mode-enabled", "#t"},
	} {
		text := exprString(evalIntrospectSource(t, app, "desc-var-"+v.name, `(describe-variable-text '`+v.name+`)`))
		if !strings.Contains(text, v.name) {
			t.Fatalf("expected variable name %q in:\n%s", v.name, text)
		}
		if !strings.Contains(text, v.want) {
			t.Fatalf("expected value %q for %s in:\n%s", v.want, v.name, text)
		}
	}

	// Live mutation reflected by describe-variable.
	evalIntrospectSource(t, app, "toggle-wk-for-var", `(call-command 'which-key-mode)`)
	mutText := exprString(evalIntrospectSource(t, app, "desc-var-mut", `(describe-variable-text 'which-key-enabled)`))
	if !strings.Contains(mutText, "#f") {
		t.Fatalf("expected updated #f for which-key-enabled, got:\n%s", mutText)
	}

	// C-h o (describe-symbol) works for both commands and variables.
	sendKeys(app, "C-h", "o")
	sendText(app, "lsp-auto-start")
	sendKeys(app, "RET")
	if got := sess.ActiveBuffer().Name(); got != "*Help*" {
		t.Fatalf("expected *Help* after C-h o, got %q", got)
	}
	if !strings.Contains(sess.ActiveBuffer().Text(), "=== Variable: lsp-auto-start ===") {
		t.Fatalf("expected variable section in *Help*, got:\n%s", sess.ActiveBuffer().Text())
	}
	sendKeys(app, "q")
}

func TestMinorModeKeymapLayerPrecedenceAndIntrospection(t *testing.T) {
	app := newIntrospectTestApp(t)
	sess := app.Session()

	// Register an active/toggleable minor mode with both a single-key override and a nested prefix
	// sharing "C-c" with major-mode and global keymaps.
	evalIntrospectSource(t, app, "minor-setup", `
		(define test-minor-active #t)
		(define test-minor-ran #f)
		(define-command 'test-minor-cmd "Minor command." (lambda () (set! test-minor-ran 'minor)))
		(define-command 'test-minor-prefix-cmd "Minor prefix command." (lambda () (set! test-minor-ran 'minor-prefix)))
		(define-command 'test-major-cmd "Major command." (lambda () (set! test-minor-ran 'major)))
		(set! editor-current-mode 'minor-test-mode)
		(mode-set-key! 'minor-test-mode "a" 'test-major-cmd)
		(mode-set-key! 'minor-test-mode "C-c y" 'test-major-cmd)
		(register-minor-mode-keymap! 'test-minor (lambda () test-minor-active) null)
		(minor-mode-set-key! 'test-minor "a" 'test-minor-cmd)
		(minor-mode-set-key! 'test-minor "C-c x" 'test-minor-prefix-cmd)
	`)

	// 1. Active minor-mode overrides major-mode and global keymaps.
	if got := exprString(evalIntrospectSource(t, app, "lk-active", `(editor->string (lookup-key-sequence '("a")))`)); got != "test-minor-cmd" {
		t.Fatalf("lookup-key-sequence '(\"a\") with active minor = %q, want test-minor-cmd", got)
	}
	// 2. Multi-map prefix under "C-c": C-c is a keymap-node?, "C-c x" hits minor, "C-c y" hits major, "C-c w v" hits global.
	if !exprBool(evalIntrospectSource(t, app, "lk-cc-node", `(keymap-node? (lookup-key-sequence '("C-c")))`)) {
		t.Fatalf("expected C-c to resolve to a keymap-node")
	}
	if got := exprString(evalIntrospectSource(t, app, "lk-cc-x", `(editor->string (lookup-key-sequence '("C-c" "x")))`)); got != "test-minor-prefix-cmd" {
		t.Fatalf("lookup C-c x = %q, want test-minor-prefix-cmd", got)
	}
	if got := exprString(evalIntrospectSource(t, app, "lk-cc-y", `(editor->string (lookup-key-sequence '("C-c" "y")))`)); got != "test-major-cmd" {
		t.Fatalf("lookup C-c y = %q, want test-major-cmd", got)
	}
	if got := exprString(evalIntrospectSource(t, app, "lk-cc-wv", `(editor->string (lookup-key-sequence '("C-c" "w" "v")))`)); got != "split-window-right" {
		t.Fatalf("lookup C-c w v = %q, want split-window-right", got)
	}

	// 3. which-key-prefix-entries merges minor + major + global when active.
	if got := exprString(evalIntrospectSource(t, app, "wk-minor-x", `(alist-get (which-key-prefix-entries "C-c") "x")`)); got != "test-minor-prefix-cmd" {
		t.Fatalf("which-key C-c x when active = %q, want test-minor-prefix-cmd", got)
	}
	if got := exprString(evalIntrospectSource(t, app, "wk-minor-w", `(alist-get (which-key-prefix-entries "C-c") "w")`)); got != "+prefix" {
		t.Fatalf("which-key C-c w when active = %q, want +prefix", got)
	}

	// 4. C-h k / C-h b / C-h f reflect active minor-mode bindings, and dispatching C-c x / C-c w v works.
	sendKeys(app, "C-h", "k", "C-c", "x")
	if !strings.Contains(sess.Message(), "test-minor-prefix-cmd") {
		t.Fatalf("C-h k C-c x msg = %q, want test-minor-prefix-cmd", sess.Message())
	}
	sendKeys(app, "C-h", "k", "C-c", "w", "v")
	if !strings.Contains(sess.Message(), "split-window-right") {
		t.Fatalf("C-h k C-c w v msg = %q, want split-window-right", sess.Message())
	}
	sendKeys(app, "C-c", "x")
	if got := exprString(evalIntrospectSource(t, app, "ran-minor-prefix", `(editor->string test-minor-ran)`)); got != "minor-prefix" {
		t.Fatalf("dispatch C-c x ran = %q, want minor-prefix", got)
	}
	cmdText := exprString(evalIntrospectSource(t, app, "desc-minor-cmd", `(describe-command-text 'test-minor-prefix-cmd)`))
	if !strings.Contains(cmdText, "test-minor: C-c x") {
		t.Fatalf("expected minor-mode binding in describe-command-text, got:\n%s", cmdText)
	}

	// 5. Deactivating minor mode immediately falls back to major-mode / global and removes minor entries from which-key.
	evalIntrospectSource(t, app, "minor-off", `(set! test-minor-active #f)`)
	if got := exprString(evalIntrospectSource(t, app, "lk-inactive", `(editor->string (lookup-key-sequence '("a")))`)); got != "test-major-cmd" {
		t.Fatalf("lookup '(\"a\") with inactive minor = %q, want test-major-cmd", got)
	}
	if exprBool(evalIntrospectSource(t, app, "lk-inactive-x", `(if (lookup-key-sequence '("C-c" "x")) #t #f)`)) {
		t.Fatalf("expected C-c x to be unbound when minor mode is inactive")
	}
	if exprBool(evalIntrospectSource(t, app, "wk-inactive-x", `(if (alist-get (which-key-prefix-entries "C-c") "x") #t #f)`)) {
		t.Fatalf("expected which-key C-c x to disappear when minor mode is inactive")
	}
	evalIntrospectSource(t, app, "minor-cleanup", `(set! editor-current-mode 'text-mode)`)
}
