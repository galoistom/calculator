package editorapp

import (
	"os"
	"os/exec"
	"path/filepath"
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

	// C-h ? opens *Which-Key* in a centered floating popup buffer.
	sendKeys(app, "C-h", "?")
	if !sess.FloatBufferVisible() {
		t.Fatalf("expected *Which-Key* to open as a floating buffer")
	}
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
	if len(sess.Windows()) != 1 {
		t.Fatalf("expected 1 tiled window under floating *Which-Key*, got %d windows", len(sess.Windows()))
	}

	// q closes *Which-Key* float cleanly back to *scratch*.
	sendKeys(app, "q")
	if sess.FloatBufferVisible() {
		t.Fatalf("expected q to close floating *Which-Key*")
	}
	if got := sess.ActiveBuffer().Name(); got != "*scratch*" {
		t.Fatalf("expected q to return to *scratch*, got %q", got)
	}
	if len(sess.Windows()) != 1 {
		t.Fatalf("expected 1 window after closing float, got %d windows", len(sess.Windows()))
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
	if !strings.Contains(sess.ActiveBuffer().Text(), "lsp-auto-start is a customizable variable.") {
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
	if !sess.FloatBufferVisible() {
		t.Fatalf("expected C-h k C-c x to open floating *Help*")
	}
	if !strings.Contains(sess.Message(), "test-minor-prefix-cmd") || !strings.Contains(sess.ActiveBuffer().Text(), "test-minor-prefix-cmd") {
		t.Fatalf("C-h k C-c x msg=%q text=%q, want test-minor-prefix-cmd", sess.Message(), sess.ActiveBuffer().Text())
	}
	sendKeys(app, "q")
	sendKeys(app, "C-h", "k", "C-c", "w", "v")
	if !sess.FloatBufferVisible() {
		t.Fatalf("expected C-h k C-c w v to open floating *Help*")
	}
	if !strings.Contains(sess.Message(), "split-window-right") || !strings.Contains(sess.ActiveBuffer().Text(), "split-window-right") {
		t.Fatalf("C-h k C-c w v msg=%q text=%q, want split-window-right", sess.Message(), sess.ActiveBuffer().Text())
	}
	sendKeys(app, "q")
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

func TestIntrospectDescribeAllFunctionsAndFloatingHelp(t *testing.T) {
	app := newIntrospectTestApp(t)
	sess := app.Session()
	buf := sess.ActiveBuffer()

	// 1. Describe a non-command Scheme procedure (map) and a Go editor primitive (editor-insert!).
	mapText := exprString(evalIntrospectSource(t, app, "desc-map", `(describe-function-text 'map)`))
	for _, want := range []string{
		"map is a",
		"Signature:",
		"Type:",
		"Accepts:",
		"Procedure",
	} {
		if !strings.Contains(mapText, want) {
			t.Fatalf("describe-function-text 'map missing %q:\n%s", want, mapText)
		}
	}

	insText := exprString(evalIntrospectSource(t, app, "desc-ins", `(describe-function-text 'editor-insert!)`))
	for _, want := range []string{
		"editor-insert! is a built-in primitive",
		"(-> (U String (Pair Integer String)) Symbol)",
		"Accepts:",
	} {
		if !strings.Contains(insText, want) {
			t.Fatalf("describe-function-text 'editor-insert! missing %q:\n%s", want, insText)
		}
	}

	// 2. Symbol-at-point prioritization in C-h f: put "(editor-insert! \"x\")" and place cursor on editor-insert!.
	buf.Delete(0, buf.Len())
	buf.Insert(0, "(editor-insert! \"x\")\n")
	buf.SetPoint(2)
	sendKeys(app, "C-h", "f")
	if !sess.Minibuffer().Active {
		t.Fatalf("expected minibuffer active for C-h f")
	}
	if !strings.Contains(sess.Minibuffer().Prompt, "editor-insert!") {
		t.Fatalf("expected default symbol-at-point in C-h f prompt, got %q", sess.Minibuffer().Prompt)
	}
	// Pressing RET immediately selects the prioritized symbol at point!
	sendKeys(app, "RET")
	if !sess.FloatBufferVisible() || sess.ActiveBuffer().Name() != "*Help*" {
		t.Fatalf("expected floating *Help* after C-h f RET, got visible=%v buf=%q", sess.FloatBufferVisible(), sess.ActiveBuffer().Name())
	}
	if !strings.Contains(sess.ActiveBuffer().Text(), "editor-insert! is a built-in primitive") {
		t.Fatalf("expected editor-insert! docs in *Help*, got:\n%s", sess.ActiveBuffer().Text())
	}
	// ESC closes floating *Help*.
	sendKeys(app, "ESC")
	if sess.FloatBufferVisible() {
		t.Fatalf("expected ESC to close floating *Help*")
	}

	// 3. C-h c (describe-key-briefly) echoes without opening floating *Help*.
	sendKeys(app, "C-h", "c", "C-x", "C-f")
	if sess.FloatBufferVisible() {
		t.Fatalf("C-h c should not open floating *Help*")
	}
	if !strings.Contains(sess.Message(), "ido-find-file") {
		t.Fatalf("C-h c C-x C-f msg = %q, want ido-find-file", sess.Message())
	}

	// 4. C-h k opens centered floating *Help* with keymap source, signature, type, and doc; C-g closes it.
	sendKeys(app, "C-h", "k", "C-x", "C-f")
	if !sess.FloatBufferVisible() || sess.ActiveBuffer().Name() != "*Help*" {
		t.Fatalf("C-h k expected floating *Help*, got visible=%v buf=%q", sess.FloatBufferVisible(), sess.ActiveBuffer().Name())
	}
	helpText := sess.ActiveBuffer().Text()
	for _, want := range []string{
		"C-x C-f runs the command ido-find-file",
		"(found in global keymap)",
		"Signature:",
		"Type:",
		"Documentation:",
	} {
		if !strings.Contains(helpText, want) {
			t.Fatalf("C-h k *Help* missing %q:\n%s", want, helpText)
		}
	}
	sendKeys(app, "C-g")
	if sess.FloatBufferVisible() {
		t.Fatalf("expected C-g to close floating *Help*")
	}

	// 5. F1 / C-h C-h opens floating *Help* and q closes it.
	sendKeys(app, "F1")
	if !sess.FloatBufferVisible() || sess.ActiveBuffer().Name() != "*Help*" {
		t.Fatalf("F1 expected floating *Help*, got visible=%v buf=%q", sess.FloatBufferVisible(), sess.ActiveBuffer().Name())
	}
	sendKeys(app, "q")
	if sess.FloatBufferVisible() {
		t.Fatalf("expected q to close floating F1 *Help*")
	}

	// 6. C-h f * RET should not exceed step budget and should describe '*'.
	buf.Delete(0, buf.Len())
	buf.SetPoint(0)
	sendKeys(app, "C-h", "f")
	if !sess.Minibuffer().Active {
		t.Fatalf("C-h f failed to open minibuffer, msg=%q", sess.Message())
	}
	sendKeys(app, "*")
	if !sess.Minibuffer().Active {
		t.Fatalf("C-h f * exited minibuffer unexpectedly, msg=%q", sess.Message())
	}
	sendKeys(app, "RET")
	if !sess.FloatBufferVisible() || sess.ActiveBuffer().Name() != "*Help*" {
		t.Fatalf("C-h f * RET expected floating *Help*, got visible=%v buf=%q msg=%q", sess.FloatBufferVisible(), sess.ActiveBuffer().Name(), sess.Message())
	}
	sendKeys(app, "q")

	// 7. C-h f -> RET jumps into Go primitive source (editor-insert!) and Scheme source (describe-function-text).
	sendKeys(app, "C-h", "f")
	sendText(app, "editor-insert!")
	sendKeys(app, "RET")
	if !sess.FloatBufferVisible() || sess.ActiveBuffer().Name() != "*Help*" {
		t.Fatalf("expected floating *Help* for editor-insert!, got visible=%v buf=%q", sess.FloatBufferVisible(), sess.ActiveBuffer().Name())
	}
	insHelp := sess.ActiveBuffer().Text()
	if !strings.Contains(insHelp, "Source:\n  ") || !strings.Contains(insHelp, "editor_bridge.go:") || !strings.Contains(insHelp, "RET / s: jump to source") {
		t.Fatalf("expected Source section with Go file:line + jump hint in *Help*, got:\n%s", insHelp)
	}
	// Verify help-mode highlights the Source link line with underline + type color.
	hl := editor.NewSyntaxHighlighter("help-mode", app.styles)
	linkLineIdx := -1
	linkLine := ""
	for idx, ln := range strings.Split(insHelp, "\n") {
		if strings.Contains(ln, "editor_bridge.go:") {
			linkLineIdx = idx
			linkLine = ln
			break
		}
	}
	spans := hl.HighlightLine(sess.ActiveBuffer(), linkLineIdx, linkLine)
	hasLinkStyle := false
	for _, sp := range spans {
		if (sp.Attr&editor.AttrUnderline) != 0 && sp.FG == app.styles.Color("type") {
			hasLinkStyle = true
			break
		}
	}
	if !hasLinkStyle {
		t.Fatalf("expected underlined link highlight for %q, got spans=%+v", linkLine, spans)
	}
	sendKeys(app, "RET")
	if sess.FloatBufferVisible() {
		t.Fatalf("expected RET in *Help* to close float and jump to source")
	}
	if !strings.HasSuffix(sess.ActiveBuffer().Path(), "internal/editorapp/editor_bridge.go") &&
		!strings.HasSuffix(sess.ActiveBuffer().Name(), "editor_bridge.go") {
		t.Fatalf("expected jump to editor_bridge.go, got buf name=%q path=%q", sess.ActiveBuffer().Name(), sess.ActiveBuffer().Path())
	}
	lineIdx, _ := sess.ActiveBuffer().OffsetToLineCol(sess.ActiveBuffer().Point())
	lineStart, lineEnd := sess.ActiveBuffer().LineBounds(lineIdx)
	if lineText := sess.ActiveBuffer().ReadAt(lineStart, lineEnd-lineStart); !strings.Contains(lineText, "editor-insert!") {
		t.Fatalf("expected cursor on editor-insert! registration line, got line %d: %q", lineIdx+1, lineText)
	}

	// 8. C-h F (find-function) jumps directly into Scheme source (describe-function-text) and activates scheme-mode.
	sendKeys(app, "C-h", "F")
	sendText(app, "describe-function-text")
	sendKeys(app, "RET")
	if sess.FloatBufferVisible() {
		t.Fatalf("expected find-function not to leave float open")
	}
	if !strings.Contains(sess.ActiveBuffer().Name(), "describe.scm") &&
		!strings.Contains(sess.ActiveBuffer().Path(), "describe.scm") {
		t.Fatalf("expected jump to describe.scm, got buf name=%q path=%q", sess.ActiveBuffer().Name(), sess.ActiveBuffer().Path())
	}
	if gotMode := exprString(evalIntrospectSource(t, app, "chk-scheme-mode", `(editor->string editor-current-mode)`)); gotMode != "scheme-mode" {
		t.Fatalf("expected scheme-mode after jumping into describe.scm, got %q", gotMode)
	}
	if mode := editor.DetectMode("*stdlib:stdlib/editor/describe.scm*", "", ""); mode != "scheme-mode" {
		t.Fatalf("DetectMode for embedded stdlib buffer = %q, want scheme-mode", mode)
	}
	sLine, _ := sess.ActiveBuffer().OffsetToLineCol(sess.ActiveBuffer().Point())
	sStart, sEnd := sess.ActiveBuffer().LineBounds(sLine)
	if sText := sess.ActiveBuffer().ReadAt(sStart, sEnd-sStart); !strings.Contains(sText, "(define (describe-function-text") {
		t.Fatalf("expected cursor on (define (describe-function-text ...), got line %d: %q", sLine+1, sText)
	}
}

func TestIdoStartingDirDiredAndEshellLinkage(t *testing.T) {
	app := newIntrospectTestApp(t)
	sess := app.Session()

	// 1. In dired-mode: opening ../../stdlib makes C-x C-f start in .../stdlib/.
	evalIntrospectSource(t, app, "dired-open-stdlib", `(dired-open-dir! "../../stdlib")`)
	sendKeys(app, "C-x", "C-f")
	if !sess.Minibuffer().Active || !strings.Contains(sess.Minibuffer().Prompt, "stdlib/") {
		t.Fatalf("C-x C-f from dired prompt = %q (active=%v), want stdlib/", sess.Minibuffer().Prompt, sess.Minibuffer().Active)
	}
	sendKeys(app, "C-g")

	// 2. In eshell-mode: cd into ../../stdlib/editor makes C-x C-f start in .../stdlib/editor/.
	evalIntrospectSource(t, app, "eshell-open", `(eshell-start-buffer! "*eshell*" (editor-cwd))`)
	sendText(app, "cd ../../stdlib/editor")
	sendKeys(app, "RET")
	sendKeys(app, "C-x", "C-f")
	if !sess.Minibuffer().Active || !strings.Contains(sess.Minibuffer().Prompt, "stdlib/editor/") {
		t.Fatalf("C-x C-f from eshell prompt = %q (active=%v), want stdlib/editor/", sess.Minibuffer().Prompt, sess.Minibuffer().Active)
	}
	sendKeys(app, "C-g")

	// 3. Buffer-local default-directory linkage for C-x g (magit-status) from dired & eshell into a separate repo.
	repoDir := filepath.Join(t.TempDir(), "subrepo")
	if out, err := exec.Command("git", "init", repoDir).CombinedOutput(); err != nil {
		t.Skipf("git init unavailable: %v (%s)", err, out)
	}
	evalIntrospectSource(t, app, "dired-subrepo", `(dired-open-dir! "`+filepath.ToSlash(repoDir)+`")`)
	sendKeys(app, "C-x", "g")
	if sess.ActiveBuffer().Name() != "*magit: subrepo*" {
		t.Fatalf("C-x g from dired buffer = %q (msg=%q), want *magit: subrepo*", sess.ActiveBuffer().Name(), sess.Message())
	}
	sendKeys(app, "q")

	evalIntrospectSource(t, app, "eshell-subrepo", `(eshell-start-buffer! "*eshell*" (editor-cwd))`)
	sendText(app, "cd "+filepath.ToSlash(repoDir))
	sendKeys(app, "RET")
	sendKeys(app, "C-x", "g")
	if sess.ActiveBuffer().Name() != "*magit: subrepo*" {
		t.Fatalf("C-x g from eshell buffer = %q (msg=%q), want *magit: subrepo*", sess.ActiveBuffer().Name(), sess.Message())
	}
	sendKeys(app, "q")
}

func TestForwardAndBackwardSexpCommands(t *testing.T) {
	app := newIntrospectTestApp(t)
	sess := app.Session()
	buf := sess.ActiveBuffer()

	buf.Delete(0, buf.Len())
	buf.Insert(0, "(alpha beta) '(gamma [delta]) \"str\"\n")
	buf.SetPoint(0)

	// C-M-f jumps over "(alpha beta)".
	sendKeys(app, "C-M-f")
	if got := buf.Point(); got != len("(alpha beta)") {
		t.Fatalf("after C-M-f point = %d, want %d", got, len("(alpha beta)"))
	}

	// C-M-RIGHT jumps over "'(gamma [delta])".
	sendKeys(app, "C-M-RIGHT")
	want2 := len("(alpha beta) '(gamma [delta])")
	if got := buf.Point(); got != want2 {
		t.Fatalf("after C-M-RIGHT point = %d, want %d", got, want2)
	}

	// C-M-b jumps back before "'(gamma [delta])".
	sendKeys(app, "C-M-b")
	wantBack := len("(alpha beta) ")
	if got := buf.Point(); got != wantBack {
		t.Fatalf("after C-M-b point = %d, want %d", got, wantBack)
	}

	// C-M-LEFT jumps back to 0.
	sendKeys(app, "C-M-LEFT")
	if got := buf.Point(); got != 0 {
		t.Fatalf("after C-M-LEFT point = %d, want 0", got)
	}

	// C-u 2 C-M-f jumps over two sexps at once.
	sendKeys(app, "C-u", "2", "C-M-f")
	if got := buf.Point(); got != want2 {
		t.Fatalf("after C-u 2 C-M-f point = %d, want %d", got, want2)
	}

	// C-h k C-M-f reports forward-sexp.
	sendKeys(app, "C-h", "k", "C-M-f")
	if !sess.FloatBufferVisible() || !strings.Contains(sess.ActiveBuffer().Text(), "forward-sexp") {
		t.Fatalf("C-h k C-M-f text = %q", sess.ActiveBuffer().Text())
	}
	sendKeys(app, "q")
}

func TestIdoDiredTabDescendsMultipleSubdirs(t *testing.T) {
	root := t.TempDir()
	for _, sub := range []string{"alpha/nested", "beta"} {
		if err := exec.Command("mkdir", "-p", filepath.Join(root, sub)).Run(); err != nil {
			t.Fatalf("mkdir %s: %v", sub, err)
		}
	}
	app := newIntrospectTestApp(t)
	sess := app.Session()
	evalIntrospectSource(t, app, "set-root-dir", `(editor-set-default-directory! "`+filepath.ToSlash(root)+`")`)

	// Start dired (C-x d) with multiple subdirs (alpha/, beta/): TAB descends into selected dir even when n > 1.
	sendKeys(app, "C-x", "d")
	if !sess.Minibuffer().Active {
		t.Fatalf("expected minibuffer active for C-x d")
	}
	// Cycle to second item or keep first: C-n moves to beta/, C-p back to alpha/, then TAB enters alpha/.
	sendKeys(app, "C-n", "C-p", "TAB")
	if !sess.Minibuffer().Active || !strings.Contains(sess.Minibuffer().Prompt, "alpha/") {
		t.Fatalf("expected TAB to descend into alpha/, got active=%v prompt=%q", sess.Minibuffer().Active, sess.Minibuffer().Prompt)
	}
	// Another TAB enters nested/ (single match) or RET opens *dired* at alpha/.
	sendKeys(app, "TAB")
	if !sess.Minibuffer().Active || !strings.Contains(sess.Minibuffer().Prompt, "alpha/nested/") {
		t.Fatalf("expected second TAB to descend into alpha/nested/, got prompt=%q", sess.Minibuffer().Prompt)
	}
	sendKeys(app, "RET")
	if sess.ActiveBuffer().Name() != "*dired*" || !strings.Contains(sess.Message(), "nested") {
		t.Fatalf("expected *dired* at nested/, got buf=%q msg=%q", sess.ActiveBuffer().Name(), sess.Message())
	}
}

func TestSchemeTypedHeaderOptInOnSave(t *testing.T) {
	dir := t.TempDir()

	// 1. Plain Scheme extension file (no #typed header) skips type-check on save.
	plainPath := filepath.Join(dir, "my-fill.scm")
	plainSrc := "(define (f) (editor-replace-range! 0 0 \"x\"))\n"
	if err := os.WriteFile(plainPath, []byte(plainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	app1 := newIntrospectTestApp(t)
	if err := app1.OpenInitialFile(plainPath); err != nil {
		t.Fatal(err)
	}
	sess1 := app1.Session()
	sendKeys(app1, "C-x", "C-s")
	if strings.Contains(sess1.Message(), "Type error") {
		t.Fatalf("plain .scm without #typed should skip type-check on save, got %q", sess1.Message())
	}

	// 2. File starting with #typed runs type-check on save and still supports C-c C-e (eval-buffer).
	typedPath := filepath.Join(dir, "typed.scm")
	typedSrc := "#typed\n(define (add1 x) (+ x 1))\n(add1 41)\n"
	if err := os.WriteFile(typedPath, []byte(typedSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	app2 := newIntrospectTestApp(t)
	if err := app2.OpenInitialFile(typedPath); err != nil {
		t.Fatal(err)
	}
	sess2 := app2.Session()
	sendKeys(app2, "C-x", "C-s")
	if !strings.Contains(sess2.Message(), "Saved ") || !strings.Contains(sess2.Message(), "Type: Number") {
		t.Fatalf("expected #typed file save to include Type: Number, got %q", sess2.Message())
	}
	sendKeys(app2, "C-c", "C-e")
	if !strings.Contains(sess2.Message(), "=> 42") {
		t.Fatalf("expected C-c C-e on #typed file to eval => 42, got %q", sess2.Message())
	}

	// 3. Invalid #typed file (using ;; #typed) reports Type error on save.
	badTypedPath := filepath.Join(dir, "bad_typed.scm")
	badTypedSrc := ";; #typed\n(ann 42 String)\n"
	if err := os.WriteFile(badTypedPath, []byte(badTypedSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	app3 := newIntrospectTestApp(t)
	if err := app3.OpenInitialFile(badTypedPath); err != nil {
		t.Fatal(err)
	}
	sess3 := app3.Session()
	sendKeys(app3, "C-x", "C-s")
	if !strings.Contains(sess3.Message(), "Type error L2:") {
		t.Fatalf("expected Type error L2: for ;; #typed file on save, got %q", sess3.Message())
	}
}

func TestOpenInitialDirOpensDired(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := newIntrospectTestApp(t)
	if err := app.OpenInitialFile(dir); err != nil {
		t.Fatalf("OpenInitialFile(dir) failed: %v", err)
	}
	sess := app.Session()
	if sess.ActiveBuffer().Name() != "*dired*" || sess.ModeName() != "Dired" {
		t.Fatalf("expected *dired* in Dired mode, got buf=%q mode=%q msg=%q", sess.ActiveBuffer().Name(), sess.ModeName(), sess.Message())
	}
	if !strings.Contains(sess.ActiveBuffer().Text(), "hello.txt") {
		t.Fatalf("expected hello.txt in *dired* listing:\n%s", sess.ActiveBuffer().Text())
	}
	if gotDir := sess.ActiveBuffer().DefaultDir(); gotDir == "" || !strings.Contains(gotDir, filepath.Base(dir)) {
		t.Fatalf("expected DefaultDir on *dired* buffer, got %q", gotDir)
	}
}
