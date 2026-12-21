package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"calculator/editor"
)

func newTestEditorApp(t *testing.T, name, content string) *EditorApp {
	t.Helper()
	var buf *editor.Buffer
	if name != "" || content != "" {
		if name == "" {
			name = "*scratch*"
		}
		buf = editor.NewBuffer(name, content)
	}
	app, err := NewEditorApp(80, 24, buf)
	if err != nil {
		t.Fatalf("NewEditorApp failed: %v", err)
	}
	return app
}

func sendKeys(app *EditorApp, keys ...string) {
	sess := app.Session()
	for _, k := range keys {
		ev := editor.KeyEvent{Key: k}
		if len([]rune(k)) == 1 {
			ev.Rune = []rune(k)[0]
		}
		sess.HandleKey(ev)
	}
}

func sendText(app *EditorApp, text string) {
	app.Session().HandleBytes([]byte(text))
}

func TestEditorEditingNavigationKillYankUndo(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "hello world\nsecond line\nthird line")
	sess := app.Session()
	buf := sess.ActiveBuffer()

	// Navigation: C-e (end of line 0), C-a (start), C-f x6, C-k (kill "world")
	sendKeys(app, "C-e")
	if buf.Point() != len("hello world") {
		t.Fatalf("after C-e point = %d, want %d", buf.Point(), len("hello world"))
	}
	sendKeys(app, "C-a")
	if buf.Point() != 0 {
		t.Fatalf("after C-a point = %d, want 0", buf.Point())
	}
	for i := 0; i < 6; i++ {
		sendKeys(app, "C-f")
	}
	sendKeys(app, "C-k")
	if got := buf.Line(0); got != "hello " {
		t.Fatalf("after C-k line 0 = %q, want %q", got, "hello ")
	}

	// Move down with C-n, go to end with C-e, yank with C-y.
	sendKeys(app, "C-n", "C-e", " ", "C-y")
	if got := buf.Line(1); got != "second line world" {
		t.Fatalf("after C-n C-e space C-y line 1 = %q, want %q", got, "second line world")
	}

	// Undo with C-_ and C-/.
	sendKeys(app, "C-_") // undoes yank
	if got := buf.Line(1); got != "second line " {
		t.Fatalf("after C-_ line 1 = %q, want %q", got, "second line ")
	}
	sendKeys(app, "C-/") // undoes space
	if got := buf.Line(1); got != "second line" {
		t.Fatalf("after C-/ line 1 = %q, want %q", got, "second line")
	}

	// Mark + region + keyboard-quit (C-g).
	sendKeys(app, "C-a", "C-SPC", "C-f", "C-f", "C-f", "C-f", "C-f", "C-f")
	if got := buf.RegionText(); got != "second" {
		t.Fatalf("region text = %q, want %q", got, "second")
	}
	sendKeys(app, "C-g")
	if buf.MarkActive() {
		t.Fatal("expected C-g to clear mark")
	}
	if sess.Message() != "Quit" {
		t.Fatalf("after C-g message = %q, want Quit", sess.Message())
	}

	// C-x C-g cancels prefix cleanly.
	sendKeys(app, "C-x")
	if sess.Message() != "C-x-" {
		t.Fatalf("after C-x message = %q, want C-x-", sess.Message())
	}
	sendKeys(app, "C-g")
	if sess.Message() != "Quit" {
		t.Fatalf("after C-x C-g message = %q, want Quit", sess.Message())
	}

	// Arrow keys, HOME, END, BACKSPACE, C-d, RET, TAB.
	sendKeys(app, "UP", "END", "RET", "TAB")
	sendText(app, "ab")
	sendKeys(app, "BACKSPACE", "LEFT", "C-d")
	if got := buf.Line(1); got != "  " {
		t.Fatalf("after RET/TAB/ab/BACKSPACE/LEFT/C-d line 1 = %q, want %q", got, "  ")
	}

	// PGUP / PGDN movement on a multi-line buffer.
	var many strings.Builder
	for i := 0; i < 60; i++ {
		many.WriteString("row\n")
	}
	pgApp := newTestEditorApp(t, "pg.scm", many.String())
	sendKeys(pgApp, "PGDN")
	pgLine, _ := pgApp.Session().ActiveBuffer().OffsetToLineCol(pgApp.Session().ActiveBuffer().Point())
	if pgLine < 10 {
		t.Fatalf("after PGDN line = %d, expected >= 10", pgLine)
	}
	sendKeys(pgApp, "PGUP")
	pgLine2, _ := pgApp.Session().ActiveBuffer().OffsetToLineCol(pgApp.Session().ActiveBuffer().Point())
	if pgLine2 != 0 {
		t.Fatalf("after PGUP line = %d, want 0", pgLine2)
	}

	// C-x C-c quits session.
	if !sess.Running() {
		t.Fatal("expected session running before C-x C-c")
	}
	sendKeys(app, "C-x", "C-c")
	if sess.Running() {
		t.Fatal("expected session stopped after C-x C-c")
	}
}

func TestEditorFilesBuffersAndAutoTypeCheckOnSave(t *testing.T) {
	dir := t.TempDir()
	scmPath := filepath.Join(dir, "demo.scm")
	txtPath := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(scmPath, []byte("(+ 1 2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(txtPath, []byte("plain notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := newTestEditorApp(t, "*scratch*", "")
	sess := app.Session()

	// Open demo.scm via C-x C-f.
	sendKeys(app, "C-x", "C-f")
	if !sess.Minibuffer().Active {
		t.Fatal("expected minibuffer active for C-x C-f")
	}
	sendText(app, scmPath+"\r")
	if sess.ActiveBuffer().Name() != "demo.scm" {
		t.Fatalf("active buffer = %q, want demo.scm", sess.ActiveBuffer().Name())
	}
	if sess.ModeName() != "Scheme" || sess.HighlightLine == nil {
		t.Fatalf("expected Scheme mode + highlighter for .scm, got mode=%q hl=%v", sess.ModeName(), sess.HighlightLine != nil)
	}

	// Append a valid typed expression and save via C-x C-s.
	sendKeys(app, "C-n")
	sendText(app, "(ann 42 Integer)\r")
	sendKeys(app, "C-x", "C-s")

	savedBytes, err := os.ReadFile(scmPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(savedBytes) != "(+ 1 2)\n(ann 42 Integer)\n" {
		t.Fatalf("saved file content = %q", string(savedBytes))
	}
	if sess.ActiveBuffer().Dirty() {
		t.Fatal("expected buffer clean after C-x C-s")
	}
	// Auto type-check on save in scheme-mode should refresh status with Integer.
	if !strings.Contains(sess.StatusText(), "Integer") {
		t.Fatalf("expected status to include inferred type Integer on save, got %q", sess.StatusText())
	}

	// Open notes.txt -> should enter Text mode and disable Scheme highlighter.
	sendKeys(app, "C-x", "C-f")
	sendText(app, txtPath+"\r")
	if sess.ActiveBuffer().Name() != "notes.txt" {
		t.Fatalf("active buffer = %q, want notes.txt", sess.ActiveBuffer().Name())
	}
	if sess.ModeName() != "Text" || sess.HighlightLine != nil {
		t.Fatalf("expected Text mode + nil highlighter for .txt, got mode=%q hl=%v", sess.ModeName(), sess.HighlightLine != nil)
	}

	// Switch back to demo.scm via C-x b with fuzzy query "dem".
	sendKeys(app, "C-x", "b")
	sendText(app, "dem\r")
	if sess.ActiveBuffer().Name() != "demo.scm" {
		t.Fatalf("after C-x b dem active buffer = %q, want demo.scm", sess.ActiveBuffer().Name())
	}
	if sess.ModeName() != "Scheme" || sess.HighlightLine == nil {
		t.Fatalf("expected Scheme mode restored on switch, got mode=%q", sess.ModeName())
	}
}

func TestEditorMxFuzzyCommandDispatchAndLiveDefineCommand(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "mx.scm")
	if err := os.WriteFile(p, []byte("(+ 3 4)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := newTestEditorApp(t, "*scratch*", "")
	if err := app.OpenInitialFile(p); err != nil {
		t.Fatal(err)
	}
	sess := app.Session()

	// M-x "sche" should preview and dispatch scheme-check-types.
	sendKeys(app, "M-x")
	sendText(app, "sche")
	if !strings.Contains(sess.Minibuffer().Prompt, "scheme-check-types") {
		t.Fatalf("expected M-x prompt preview to contain scheme-check-types, got %q", sess.Minibuffer().Prompt)
	}
	sendKeys(app, "RET")
	if !strings.Contains(sess.Message(), "Integer") {
		t.Fatalf("after M-x sche RET message = %q, want Integer", sess.Message())
	}

	// Modify buffer and run M-x "save" -> save-buffer.
	sendKeys(app, "C-e")
	sendText(app, " ; ok")
	sendKeys(app, "M-x")
	sendText(app, "save\r")
	if sess.ActiveBuffer().Dirty() {
		t.Fatal("expected M-x save -> save-buffer to save and clear dirty flag")
	}

	// Define a new command live via M-: and invoke it via M-x fuzzy subsequence + TAB.
	sendKeys(app, "M-:")
	sendText(app, `(define-command 'insert-banner (lambda () (editor-insert! ";; BANNER")))`+"\r")
	sendKeys(app, "C-a")
	sendKeys(app, "M-x")
	sendText(app, "insban")
	sendKeys(app, "TAB")
	if got := sess.Minibuffer().Input; got != "insert-banner" {
		t.Fatalf("after TAB completion minibuffer input = %q, want insert-banner", got)
	}
	sendKeys(app, "RET")
	if !strings.HasPrefix(sess.ActiveBuffer().Text(), ";; BANNER") {
		t.Fatalf("buffer after live command = %q", sess.ActiveBuffer().Text())
	}
}

func TestEditorEvalExpressionVMAndStepBudget(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "hello ")
	sess := app.Session()
	buf := sess.ActiveBuffer()
	buf.SetPoint(buf.Len())

	// Basic arithmetic via M-:.
	sendKeys(app, "M-:")
	sendText(app, "(+ 20 22)\r")
	if sess.Message() != "=> 42" {
		t.Fatalf("M-: (+ 20 22) message = %q, want '=> 42'", sess.Message())
	}

	// Live buffer mutation via M-: (editor-insert! "hi").
	sendKeys(app, "M-:")
	sendText(app, `(editor-insert! "hi")`+"\r")
	if got := buf.Text(); got != "hello hi" {
		t.Fatalf("after M-: (editor-insert! \"hi\") buffer = %q, want %q", got, "hello hi")
	}

	// Runaway infinite loop in M-: must be cleanly interrupted by VM step budget.
	sendKeys(app, "M-:")
	sendText(app, "(let loop () (loop))\r")
	if !strings.Contains(sess.Message(), "interrupted") {
		t.Fatalf("expected runaway loop to be interrupted, got message = %q", sess.Message())
	}

	// Editor must remain completely responsive afterwards.
	sendText(app, "!")
	if got := buf.Text(); got != "hello hi!" {
		t.Fatalf("after interrupted loop, buffer = %q, want %q", got, "hello hi!")
	}
}

func TestEditorEvalLastSexp(t *testing.T) {
	content := ";; 中文注释 (unclosed paren in comment\n(define base 10)\n(string-length \"a)b(c\")\n(+ base (* 3 4) 1)\n"
	app := newTestEditorApp(t, "*scratch*", content)
	sess := app.Session()
	buf := sess.ActiveBuffer()

	// Eval (define base 10) at end of line 1.
	buf.SetPoint(buf.LineColToOffset(1, len("(define base 10)")))
	sendKeys(app, "C-x", "C-e")
	if strings.Contains(sess.Message(), "Error") || strings.Contains(sess.Message(), "Eval error") {
		t.Fatalf("C-x C-e on define failed: %q", sess.Message())
	}

	// Eval (string-length "a)b(c") at end of line 2.
	buf.SetPoint(buf.LineColToOffset(2, len(`(string-length "a)b(c")`)))
	sendKeys(app, "C-x", "C-e")
	if sess.Message() != "=> 5" {
		t.Fatalf("C-x C-e on string with parens = %q, want '=> 5'", sess.Message())
	}

	// Eval inner (* 3 4) with point inside (+ base (* 3 4)| 1).
	buf.SetPoint(buf.LineColToOffset(3, len("(+ base (* 3 4)")))
	sendKeys(app, "C-x", "C-e")
	if sess.Message() != "=> 12" {
		t.Fatalf("C-x C-e on inner sexp = %q, want '=> 12'", sess.Message())
	}

	// Eval outer (+ base (* 3 4) 1) at end of line 3.
	buf.SetPoint(buf.LineColToOffset(3, len("(+ base (* 3 4) 1)")))
	sendKeys(app, "C-x", "C-e")
	if sess.Message() != "=> 23" {
		t.Fatalf("C-x C-e on outer sexp = %q, want '=> 23'", sess.Message())
	}
}

func TestEditorLiveTypedSchemeDiagnosticsAndGotoError(t *testing.T) {
	// Valid Typed Scheme (including default *scratch* starter text).
	app := newTestEditorApp(t, "*scratch*", DefaultScratchContent)
	sess := app.Session()
	sendKeys(app, "C-c", "C-t")
	if !strings.Contains(sess.Message(), "Integer") || !strings.Contains(sess.StatusText(), "Integer") {
		t.Fatalf("expected Integer diagnostic for DefaultScratchContent, msg=%q status=%q", sess.Message(), sess.StatusText())
	}

	// Invalid Typed Scheme on line 3: (ann 42 String).
	badSrc := "(define a 1)\n(define b 2)\n(ann 42 String)\n"
	badApp := newTestEditorApp(t, "bad.scm", badSrc)
	badSess := badApp.Session()
	badBuf := badSess.ActiveBuffer()
	badBuf.SetPoint(0)

	sendKeys(badApp, "C-c", "C-t")
	if !strings.Contains(badSess.Message(), "Type error") || !strings.Contains(badSess.Message(), "L3:") {
		t.Fatalf("expected type error at line 3, got msg=%q", badSess.Message())
	}
	if !strings.Contains(strings.ToLower(badSess.Message()), "mismatch") && !strings.Contains(badSess.Message(), "String") {
		t.Fatalf("expected mismatch/String details, got msg=%q", badSess.Message())
	}
	if !strings.Contains(badSess.StatusText(), "Type error L3:") {
		t.Fatalf("expected status line to show Type error L3:, got %q", badSess.StatusText())
	}

	// M-x scheme-goto-error jumps to line 3 (0-based line 2).
	sendKeys(badApp, "M-x")
	sendText(badApp, "scheme-goto-error\r")
	line, _ := badBuf.OffsetToLineCol(badBuf.Point())
	if line != 2 {
		t.Fatalf("after scheme-goto-error line = %d (1-based %d), want 2 (1-based 3)", line, line+1)
	}

	// Verify C-c C-t does NOT execute runtime side effects: (/ 1 0) type-checks as Number without dividing by zero.
	sideEffectApp := newTestEditorApp(t, "noexec.scm", "(define (boom) (/ 1 0))\n(boom)\n")
	sendKeys(sideEffectApp, "C-c", "C-t")
	if !strings.Contains(sideEffectApp.Session().Message(), "Type:") || strings.Contains(sideEffectApp.Session().Message(), "division by zero") {
		t.Fatalf("expected type-check without runtime execution, got %q", sideEffectApp.Session().Message())
	}

	// Verify raw terminal byte sequences (ESC x, ESC :, C-x C-e, C-c C-t) work end-to-end.
	rawApp := newTestEditorApp(t, "*scratch*", "(+ 19 23)")
	rawSess := rawApp.Session()
	rawSess.ActiveBuffer().SetPoint(rawSess.ActiveBuffer().Len())
	rawSess.HandleBytes([]byte{0x18, 0x05}) // C-x C-e
	if rawSess.Message() != "=> 42" {
		t.Fatalf("raw C-x C-e message = %q, want '=> 42'", rawSess.Message())
	}
	rawSess.HandleBytes([]byte{0x03, 0x14}) // C-c C-t
	if !strings.Contains(rawSess.Message(), "Integer") {
		t.Fatalf("raw C-c C-t message = %q, want Integer", rawSess.Message())
	}
	rawSess.HandleBytes([]byte{0x1b, ':'}) // M-:
	rawSess.HandleBytes([]byte("(display \"echo-ok\")\r"))
	if rawSess.Message() != "=> echo-ok" {
		t.Fatalf("raw M-: display message = %q, want '=> echo-ok'", rawSess.Message())
	}
}

func TestEditorDraculaHighlightAndHeadlessANSIRender(t *testing.T) {
	line := `(define (f [x : Integer]) (if #t (list 'ok "hi" 42) #f)) ; note`
	spans := HighlightSchemeLine(0, line)
	if len(spans) == 0 {
		t.Fatal("expected non-empty syntax spans")
	}
	// Verify spans are strictly sorted and non-overlapping.
	for i := 0; i < len(spans); i++ {
		if spans[i].Start >= spans[i].End || spans[i].Start < 0 || spans[i].End > len(line) {
			t.Fatalf("invalid span[%d]: %+v", i, spans[i])
		}
		if i > 0 && spans[i-1].End > spans[i].Start {
			t.Fatalf("overlapping spans: %+v and %+v", spans[i-1], spans[i])
		}
	}

	spanColorAt := func(substr string) (editor.Color, editor.Attr, bool) {
		idx := strings.Index(line, substr)
		if idx < 0 {
			return editor.Color{}, 0, false
		}
		for _, sp := range spans {
			if sp.Start == idx && sp.End == idx+len(substr) {
				return sp.FG, sp.Attr, true
			}
		}
		return editor.Color{}, 0, false
	}

	theme := editor.DraculaTheme
	checks := []struct {
		tok  string
		fg   editor.Color
		attr editor.Attr
	}{
		{"define", theme.Pink, editor.AttrBold},
		{"Integer", theme.Cyan, editor.AttrNone},
		{"if", theme.Pink, editor.AttrBold},
		{"#t", theme.Purple, editor.AttrNone},
		{"'ok", theme.Cyan, editor.AttrNone},
		{`"hi"`, theme.Yellow, editor.AttrNone},
		{"42", theme.Purple, editor.AttrNone},
		{"#f", theme.Purple, editor.AttrNone},
		{"; note", theme.Comment, editor.AttrItalic},
	}
	for _, tc := range checks {
		fg, attr, ok := spanColorAt(tc.tok)
		if !ok {
			t.Errorf("missing exact span for %q in spans %+v", tc.tok, spans)
			continue
		}
		if fg != tc.fg || attr != tc.attr {
			t.Errorf("span %q got (fg=%+v, attr=%d), want (fg=%+v, attr=%d)", tc.tok, fg, attr, tc.fg, tc.attr)
		}
	}

	// Headless ANSI render check via EditorApp + RenderTo.
	app := newTestEditorApp(t, "*scratch*", line+"\n")
	sess := app.Session()
	var ansi bytes.Buffer
	n, err := sess.RenderTo(&ansi)
	if err != nil || n == 0 {
		t.Fatalf("RenderTo failed: n=%d err=%v", n, err)
	}
	out := ansi.String()
	// Check 24-bit truecolor Dracula pink (255;121;198) and comment (98;114;164) appear in ANSI output.
	if !strings.Contains(out, "38;2;255;121;198") {
		t.Fatalf("expected Dracula pink ANSI escape in rendered output")
	}
	if !strings.Contains(out, "38;2;98;114;164") {
		t.Fatalf("expected Dracula comment ANSI escape in rendered output")
	}

	// Verify screen cell for 'd' in 'define' has Dracula pink + bold.
	gw := sess.Frame().GutterWidth(sess.ActiveBuffer())
	cell := sess.Screen().CellAt(gw+1, 0)
	if cell.Rune != 'd' || cell.FG != theme.Pink || cell.Attr != editor.AttrBold {
		t.Fatalf("rendered 'd' cell = %+v, want pink bold", cell)
	}
}

func TestEditorSchemePrimitivesSmoke(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "abc\ndef")
	res := app.evalVMSource(`
(begin
  (define n1 (editor-buffer-name))
  (define l1 (editor-buffer-len))
  (define lc (editor-buffer-line-count))
  (define line1 (editor-buffer-line 1))
  (editor-set-point! 3)
  (define pt (editor-point))
  (define pos (editor-point-line-col))
  (editor-insert! 0 "X")
  (editor-delete! 0 1)
  (editor-undo!)
  (editor-redo!)
  (define nb (editor-new-buffer! "extra.scm" "(+ 1 1)"))
  (define bufs (editor-list-buffers))
  (editor-switch-buffer! "*scratch*")
  (list n1 l1 lc line1 pt pos nb (length bufs) (editor-buffer-dirty?)))
`, DefaultEditorStepBudget)

	text, err := render(res, writeMode)
	if err != nil {
		t.Fatal(err)
	}
	want := `(ok "(listof *scratch* 7 2 def 3 (listof 0 3) extra.scm 2 #t)")`
	if text != want {
		t.Fatalf("primitives smoke = %s, want %s", text, want)
	}

	// Verify minibuffer, mark/region, kill-ring, and PGUP/PGDN primitives.
	res2 := app.evalVMSource(`
(begin
  (editor-set-point! 0)
  (editor-set-mark! 0)
  (editor-move-char! 3)
  (define reg (editor-region-text))
  (editor-clear-mark!)
  (editor-kill-ring-push! "killed")
  (define kr (editor-kill-ring-top))
  (editor-minibuffer-start! "Prompt: " "init")
  (define mb1 (list (editor-minibuffer-active?) (editor-minibuffer-prompt) (editor-minibuffer-text)))
  (editor-minibuffer-set-text! "updated")
  (define mb2 (editor-minibuffer-text))
  (editor-minibuffer-cancel!)
  (define mb3 (editor-minibuffer-active?))
  (list reg kr mb1 mb2 mb3))
`, DefaultEditorStepBudget)
	text2, err := render(res2, writeMode)
	if err != nil {
		t.Fatal(err)
	}
	want2 := `(ok "(listof abc killed (listof #t Prompt:  init) updated #f)")`
	if text2 != want2 {
		t.Fatalf("primitives smoke 2 = %s, want %s", text2, want2)
	}
}
