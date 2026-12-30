package editorapp

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"calculator/editor"
	"calculator/internal/scheme"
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
	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(80, 24, buf, opts)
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
	if err := os.WriteFile(scmPath, []byte("#typed\n(+ 1 2)\n"), 0o644); err != nil {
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
	sendKeys(app, "C-n", "C-n")
	sendText(app, "(ann 42 Integer)\r")
	sendKeys(app, "C-x", "C-s")

	savedBytes, err := os.ReadFile(scmPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(savedBytes) != "#typed\n(+ 1 2)\n(ann 42 Integer)\n" {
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

	// M-x "sche" should show scheme-check-types in ido candidates and dispatch it.
	sendKeys(app, "M-x")
	sendText(app, "sche")
	if len(sess.Minibuffer().Candidates) == 0 || sess.Minibuffer().Candidates[sess.Minibuffer().ActiveCandidate] != "scheme-check-types" {
		t.Fatalf("expected M-x ido active candidate to be scheme-check-types, got cands=%v idx=%d", sess.Minibuffer().Candidates, sess.Minibuffer().ActiveCandidate)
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

	// Runaway infinite loop in M-: must be cleanly interrupted by scheme.VM step budget.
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
	// Valid Typed Scheme sample.
	app := newTestEditorApp(t, "*scratch*", "(define (square [x : Integer]) : Integer\n  (* x x))\n\n(square 7)\n")
	sess := app.Session()
	sendKeys(app, "C-c", "C-t")
	if !strings.Contains(sess.Message(), "Integer") || !strings.Contains(sess.StatusText(), "Integer") {
		t.Fatalf("expected Integer diagnostic for typed square sample, msg=%q status=%q", sess.Message(), sess.StatusText())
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

	// Verify C-c C-t does NOT execute runtime side effects: (/ 1 0) type-checks as scheme.Number without dividing by zero.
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
	spans := editor.HighlightSchemeLine(0, line)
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

func TestEditorSchemeCustomHighlighter(t *testing.T) {
	app := newTestEditorApp(t, "notes.txt", "# 标题\nTODO buy milk\n; comment\nplain\nx中y\n")
	sess := app.Session()
	buf := sess.ActiveBuffer()
	theme := editor.DraculaTheme

	res := evalIntrospectSource(t, app, "register-notes-highlighter", `
(begin
  (define highlight-calls 0)
  (define (notes-highlight line)
    (set! highlight-calls (+ highlight-calls 1))
    (let ((n (string-length line)))
      (cond
        ((= n 0) '())
        ((char=? (string-ref line 0) #\;)
         (list (list 0 n 'comment '(italic))))
        ((char=? (string-ref line 0) #\#)
         (list (list 0 n 'heading1 'bold)))
        ((char=? (string-ref line 0) #\x)
         (list (list 1 2 'number)))
        ((and (>= n 4) (string=? (substring line 0 4) "TODO"))
         (list (list 4 5 'string) (list 0 4 "#ffb86c" '(bold))))
        (else '()))))
  (editor-register-highlighter! 'notes-mode notes-highlight)
  (set-editor-mode! 'notes-mode)
  'ok)`)
	if sym, ok := res.(scheme.Symbol); !ok || sym.Name() != "ok" {
		t.Fatalf("failed to register Scheme highlighter: %s", scheme.Print(res))
	}
	if sess.ModeName() != "notes-mode" || sess.HighlightLine == nil {
		t.Fatalf("expected notes-mode active highlighter, got mode=%q hl=%v", sess.ModeName(), sess.HighlightLine != nil)
	}

	// Unicode rune offsets are converted to byte offsets.
	heading := sess.HighlightLine(0, buf.Line(0))
	if len(heading) != 1 || heading[0].Start != 0 || heading[0].End != len("# 标题") {
		t.Fatalf("heading spans = %+v, want one span [0,%d)", heading, len("# 标题"))
	}
	if heading[0].FG != theme.Purple || heading[0].Attr != editor.AttrBold {
		t.Fatalf("heading span style = %+v, want purple bold", heading[0])
	}

	// Out-of-order spans are sorted; direct hex colors and single/list attrs work.
	todo := sess.HighlightLine(1, buf.Line(1))
	wantHex := editor.RGB(0xff, 0xb8, 0x6c)
	if len(todo) != 2 ||
		todo[0].Start != 0 || todo[0].End != 4 || todo[0].FG != wantHex || todo[0].Attr != editor.AttrBold ||
		todo[1].Start != 4 || todo[1].End != 5 || todo[1].FG != theme.Yellow || todo[1].Attr != editor.AttrNone {
		t.Fatalf("TODO spans = %+v, want [(0,4,#ffb86c,bold) (4,5,string)]", todo)
	}
	comment := sess.HighlightLine(2, buf.Line(2))
	if len(comment) != 1 || comment[0].Start != 0 || comment[0].End != len("; comment") ||
		comment[0].FG != theme.Comment || comment[0].Attr != editor.AttrItalic {
		t.Fatalf("comment spans = %+v", comment)
	}
	plain := sess.HighlightLine(3, buf.Line(3))
	if len(plain) != 0 {
		t.Fatalf("expected no spans for plain line, got %+v", plain)
	}
	mid := sess.HighlightLine(4, buf.Line(4))
	if len(mid) != 1 || mid[0].Start != 1 || mid[0].End != len("x中") {
		t.Fatalf("unicode span = %+v, want byte range [1,%d)", mid, len("x中"))
	}

	// Cached by line text: repeated renders do not re-enter Scheme.
	sess.HighlightLine(0, buf.Line(0))
	sess.HighlightLine(1, buf.Line(1))
	if got := scheme.Print(evalIntrospectSource(t, app, "hl-calls", "highlight-calls")); got != "5" {
		t.Fatalf("highlight-calls = %s, want 5 (one call per unique line text)", got)
	}

	// Render end-to-end and confirm the custom hex color reaches ANSI output.
	var ansi bytes.Buffer
	if _, err := sess.RenderTo(&ansi); err != nil {
		t.Fatalf("RenderTo failed: %v", err)
	}
	if !strings.Contains(ansi.String(), "38;2;255;184;108") {
		t.Fatalf("expected custom #ffb86c ANSI color in rendered output")
	}

	// Re-registering replaces the function and invalidates cached spans.
	evalIntrospectSource(t, app, "replace-notes-highlighter", `
(begin
  (editor-register-highlighter! 'notes-mode
    (lambda (line)
      (if (> (string-length line) 0)
          (list (list 0 (string-length line) 'warning))
          '())))
  'ok)`)
	replaced := sess.HighlightLine(0, buf.Line(0))
	if len(replaced) != 1 || replaced[0].FG != editor.DraculaOrange || replaced[0].Attr != editor.AttrNone {
		t.Fatalf("replacement spans = %+v, want warning orange", replaced)
	}

	// Removing the Scheme highlighter falls back (custom mode has no built-in spans).
	evalIntrospectSource(t, app, "remove-notes-highlighter", `(editor-register-highlighter! 'notes-mode #f)`)
	if spans := sess.HighlightLine(0, buf.Line(0)); len(spans) != 0 {
		t.Fatalf("expected no spans after unregistering notes-mode highlighter, got %+v", spans)
	}

	// A Scheme highlighter can override a built-in mode, and removing restores it.
	scratch := newTestEditorApp(t, "*scratch*", "(define x 1)\n")
	scratchSess := scratch.Session()
	evalIntrospectSource(t, scratch, "override-scheme-highlighter", `
(editor-register-highlighter! 'scheme-mode
  (lambda (line) (list (list 0 1 'error))))`)
	overrideSpans := scratchSess.HighlightLine(0, "(define x 1)")
	if len(overrideSpans) != 1 || overrideSpans[0].Start != 0 || overrideSpans[0].End != 1 ||
		overrideSpans[0].FG != theme.Red {
		t.Fatalf("scheme-mode override spans = %+v", overrideSpans)
	}
	evalIntrospectSource(t, scratch, "restore-scheme-highlighter", `(editor-register-highlighter! 'scheme-mode #f)`)
	restored := scratchSess.HighlightLine(0, "(define x 1)")
	if len(restored) == 0 || restored[0].FG != theme.Pink {
		t.Fatalf("restored built-in scheme spans = %+v, want pink keyword", restored)
	}

	// Malformed highlighter output is reported once instead of crashing rendering.
	evalIntrospectSource(t, app, "bad-notes-highlighter", `
(begin
  (editor-register-highlighter! 'notes-mode (lambda (line) '("not-a-span")))
  'ok)`)
	if spans := sess.HighlightLine(0, buf.Line(0)); len(spans) != 0 {
		t.Fatalf("expected nil spans on malformed highlighter, got %+v", spans)
	}
	if !strings.Contains(sess.Message(), "Syntax highlighter error") {
		t.Fatalf("expected highlighter error message, got %q", sess.Message())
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

	text, err := scheme.Render(res, true)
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
	text2, err := scheme.Render(res2, true)
	if err != nil {
		t.Fatal(err)
	}
	want2 := `(ok "(listof abc killed (listof #t Prompt:  init) updated #f)")`
	if text2 != want2 {
		t.Fatalf("primitives smoke 2 = %s, want %s", text2, want2)
	}
}

func TestEditorKittyScrollbackPagerAndOSC52(t *testing.T) {
	// 1. Verify CLI flag parser for --edit flags.
	parsed, err := parseEditorCLIArgs([]string{
		"--input-line", "15",
		"--cursor-line=4",
		"--cursor-column", "5",
		"--clipboard", "2",
		"--mouse=2",
		"-q",
		"+42:7",
		"demo.scm",
	})
	if err != nil {
		t.Fatalf("parseEditorCLIArgs failed: %v", err)
	}
	if parsed.InputLine != 15 || parsed.CursorLine != 4 || parsed.CursorColumn != 5 ||
		parsed.ClipboardMode != editor.OSC52ST || parsed.MouseMode != editor.MouseModeAllMotion ||
		!parsed.NoInitFile || parsed.GotoLine != 42 || parsed.GotoCol != 7 || parsed.Path != "demo.scm" {
		t.Fatalf("unexpected parsed options: %+v", parsed)
	}

	// 2. Build colored ANSI scrollback (40 lines) with 24-bit TrueColor + 16-color SGR.
	var raw strings.Builder
	for i := 1; i <= 40; i++ {
		if i == 18 {
			raw.WriteString("\x1b[38;2;80;250;123mhello kitty scrollback target\x1b[0m\n")
		} else {
			raw.WriteString("\x1b[31mline-")
			raw.WriteString(strings.Repeat("x", i%5+1))
			raw.WriteString("\x1b[0m\n")
		}
	}

	pagerBuf := NewPagerBuffer([]byte(raw.String()))
	if pagerBuf.Name() != "*scrollback*" || !pagerBuf.ReadOnly() {
		t.Fatalf("pagerBuf name=%q ro=%v, want *scrollback* true", pagerBuf.Name(), pagerBuf.ReadOnly())
	}

	var clipBuf bytes.Buffer
	opts := DefaultEditorOptions()
	opts.PagerMode = true
	opts.NoInitFile = true
	opts.InputLine = 15
	opts.CursorLine = 4
	opts.CursorColumn = 5
	opts.ClipboardMode = editor.OSC52BEL
	opts.ClipboardWriter = &clipBuf

	app, err := NewEditorAppWithOptions(80, 24, pagerBuf, opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions pager failed: %v", err)
	}
	app.ApplyInitialPosition(opts)
	sess := app.Session()
	buf := sess.ActiveBuffer()

	// Verify Kitty cursor/viewport alignment:
	// InputLine=15 (0-based top=14), CursorLine=4 (0-based line=17), CursorColumn=5 (0-based col=4).
	line, col := buf.OffsetToLineCol(buf.Point())
	if line != 17 || col != 4 {
		t.Fatalf("aligned cursor = (line %d, col %d), want (17, 4)", line, col)
	}
	if sess.ActiveWindow().ScrollTop != 14 {
		t.Fatalf("aligned ScrollTop = %d, want 14", sess.ActiveWindow().ScrollTop)
	}

	// Render ANSI and verify preserved ANSI color (80;250;123), transparent bg (\x1b[49m), and SCROLL MODE badge.
	var ansi bytes.Buffer
	if _, err := sess.RenderTo(&ansi); err != nil {
		t.Fatalf("RenderTo failed: %v", err)
	}
	out := ansi.String()
	if !strings.Contains(out, "38;2;80;250;123") {
		t.Fatalf("expected preserved ANSI truecolor in pager render")
	}
	if !strings.Contains(out, "\x1b[49m") {
		t.Fatalf("expected transparent background SGR 49 in pager render")
	}
	// Check SCROLL MODE badge appears on bottom-right of screen.
	var badgeRow strings.Builder
	for x := 0; x < 80; x++ {
		badgeRow.WriteRune(sess.Screen().CellAt(x, 23).Rune)
	}
	if !strings.Contains(badgeRow.String(), "SCROLL MODE") {
		t.Fatalf("expected SCROLL MODE badge on bottom row, got %q", badgeRow.String())
	}

	// Verify read-only prevents typing mutation.
	origText := buf.Text()
	sendText(app, "z")
	if buf.Text() != origText {
		t.Fatal("expected read-only pager buffer to reject text insertion")
	}

	// Select "kitty" with C-a, C-f x6, C-SPC, C-f x5, and copy with M-w -> emits OSC 52!
	sendKeys(app, "C-a")
	for i := 0; i < 6; i++ {
		sendKeys(app, "C-f")
	}
	sendKeys(app, "C-SPC")
	for i := 0; i < 5; i++ {
		sendKeys(app, "C-f")
	}
	sendKeys(app, "M-w")
	if app.LastClipboard() != "kitty" {
		t.Fatalf("LastClipboard = %q, want %q", app.LastClipboard(), "kitty")
	}
	wantOSC52 := editor.OSC52Sequence("kitty", editor.OSC52BEL)
	if clipBuf.String() != wantOSC52 {
		t.Fatalf("OSC 52 output = %q, want %q", clipBuf.String(), wantOSC52)
	}

	// Verify 'q' exits read-only pager mode cleanly.
	if !sess.Running() {
		t.Fatal("expected pager running before q")
	}
	sendKeys(app, "q")
	if sess.Running() {
		t.Fatal("expected q to quit read-only pager mode")
	}
}

func TestEditorIsearchAndFlashJump(t *testing.T) {
	content := "alpha apple apricot arena\nBeta alpha ALPHA\nend line\n"
	app := newTestEditorApp(t, "search.txt", content)
	sess := app.Session()
	buf := sess.ActiveBuffer()

	// Basic C-s forward search, repeat C-s, backward C-r, and C-g restore origin.
	buf.SetPoint(0)
	sendKeys(app, "C-s")
	sendText(app, "alpha")
	if !sess.Minibuffer().Active {
		t.Fatal("expected minibuffer active during isearch")
	}
	if buf.Point() != len("alpha") {
		t.Fatalf("after C-s alpha point = %d, want %d", buf.Point(), len("alpha"))
	}
	// Repeat C-s finds second "alpha" on line 1.
	sendKeys(app, "C-s")
	line, _ := buf.OffsetToLineCol(buf.Point())
	if line != 1 {
		t.Fatalf("after second C-s line = %d, want 1", line)
	}
	// Toggle case-sensitive (M-c) and search next -> should skip "ALPHA" and wrap to line 0 "alpha".
	sendKeys(app, "M-c", "C-s")
	if !strings.Contains(sess.Minibuffer().Prompt, "[Case]") {
		t.Fatalf("expected [Case] in prompt after M-c, got %q", sess.Minibuffer().Prompt)
	}
	// C-g aborts and restores origin point 0 and clears overlays.
	sendKeys(app, "C-g")
	if buf.Point() != 0 {
		t.Fatalf("after C-g point = %d, want 0 (origin restored)", buf.Point())
	}
	if len(sess.SearchSpans()) != 0 || len(sess.Overlays()) != 0 {
		t.Fatal("expected overlays and search spans cleared after C-g")
	}

	// Regexp isearch (M-r): match "ap[a-z]+".
	sendKeys(app, "C-s", "M-r")
	sendText(app, "ap[a-z]+")
	if !strings.Contains(sess.Minibuffer().Prompt, "[Regex]") {
		t.Fatalf("expected [Regex] in prompt, got %q", sess.Minibuffer().Prompt)
	}
	sendKeys(app, "RET")
	if buf.Point() != strings.Index(content, "apple")+len("apple") {
		t.Fatalf("regexp isearch point = %d, want %d", buf.Point(), strings.Index(content, "apple")+len("apple"))
	}

	// Flash jump (M-j): search "a" on line 0 ("alpha apple apricot arena").
	// Turn off regex and back on case-fold via fresh search; start at 0.
	buf.SetPoint(0)
	sendKeys(app, "C-s", "M-r", "M-c") // restore literal + case-fold
	sendText(app, "ap")
	// Matches of "ap" on line 0: "apple" (succ 'p'), "apricot" (succ 'r').
	sendKeys(app, "M-j")
	if !strings.Contains(sess.Minibuffer().Prompt, "[Flash]") {
		t.Fatalf("expected [Flash] in prompt after M-j, got %q", sess.Minibuffer().Prompt)
	}
	overlays := sess.Overlays()
	if len(overlays) < 2 {
		t.Fatalf("expected >= 2 Flash overlays for 'ap', got %d", len(overlays))
	}
	// Verify successor-character avoidance: neither 'p' nor 'r' may be assigned as a Flash label!
	apricotOff := strings.Index(content, "apricot")
	apricotCol := apricotOff // label placed at start of match ("apricot")
	var apricotLabel rune
	for _, ov := range overlays {
		if ov.Rune == 'p' || ov.Rune == 'r' {
			t.Fatalf("Flash label %q collided with successor char of 'ap'!", ov.Rune)
		}
		if ov.BG != editor.DraculaTheme.Red {
			t.Fatalf("expected Dracula red BG on Flash overlay, got %+v", ov.BG)
		}
		if ov.Line == 0 && ov.Col == apricotCol {
			apricotLabel = ov.Rune
		}
	}
	if apricotLabel == 0 {
		t.Fatalf("could not locate Flash overlay for 'apricot' at col %d in %+v", apricotCol, overlays)
	}

	// Verify red overlay background renders into ANSI output.
	var ansi bytes.Buffer
	if _, err := sess.RenderTo(&ansi); err != nil {
		t.Fatalf("RenderTo with Flash overlays failed: %v", err)
	}
	if !strings.Contains(ansi.String(), "48;2;255;85;85") {
		t.Fatalf("expected red Flash label background (48;2;255;85;85) in ANSI output")
	}

	// Press the Flash label key -> must jump straight to "apricot" and exit isearch!
	sendKeys(app, string(apricotLabel))
	if buf.Point() != apricotOff {
		t.Fatalf("after Flash jump point = %d, want %d (start of apricot)", buf.Point(), apricotOff)
	}
	if sess.Minibuffer().Active {
		t.Fatal("expected isearch exited after Flash jump")
	}
	if len(sess.Overlays()) != 0 || len(sess.SearchSpans()) != 0 {
		t.Fatal("expected overlays and search spans cleared after Flash jump")
	}

	// Direct C-o (isearch-jchar): immediately starts isearch with [Flash] active (no M-j needed!).
	buf.SetPoint(0)
	sendKeys(app, "C-o")
	if !sess.Minibuffer().Active || !strings.Contains(sess.Minibuffer().Prompt, "[Flash]") {
		t.Fatalf("expected C-o to start isearch with [Flash] prompt immediately, got active=%v prompt=%q",
			sess.Minibuffer().Active, sess.Minibuffer().Prompt)
	}
	sendText(app, "ap")
	directOverlays := sess.Overlays()
	if len(directOverlays) < 2 {
		t.Fatalf("expected C-o + 'ap' to populate Flash overlays immediately, got %d", len(directOverlays))
	}
	var directLabel rune
	for _, ov := range directOverlays {
		if ov.Line == 0 && ov.Col == apricotCol {
			directLabel = ov.Rune
		}
	}
	if directLabel == 0 {
		t.Fatalf("could not locate C-o Flash overlay for 'apricot' at col %d", apricotCol)
	}
	sendKeys(app, string(directLabel))
	if buf.Point() != apricotOff || sess.Minibuffer().Active {
		t.Fatalf("after C-o Flash jump point=%d (want %d), minibuffer=%v", buf.Point(), apricotOff, sess.Minibuffer().Active)
	}
}

func TestEditorFlashViewportAndFarthestPriority(t *testing.T) {
	// 80x24 window -> 22 visible buffer rows (lines 0..21).
	// Put target "hit" on line 0 (near cursor), line 2 (horizontally off-screen at col 100),
	// line 20 (farthest visible), and line 50 (vertically off-screen), plus an off-screen-only word "faraway" on line 50.
	var lines []string
	for i := 0; i < 60; i++ {
		switch i {
		case 0:
			lines = append(lines, "hit near cursor")
		case 2:
			lines = append(lines, strings.Repeat("x", 100)+"hit_hidden")
		case 20:
			lines = append(lines, "bottom visible hit target")
		case 50:
			lines = append(lines, "offscreen hit and faraway")
		default:
			lines = append(lines, "plain line content")
		}
	}
	app := newTestEditorApp(t, "viewport.txt", strings.Join(lines, "\n"))
	sess := app.Session()
	buf := sess.ActiveBuffer()
	buf.SetPoint(0)

	// 1. Typing a query that exists ONLY off-screen (line 50) in C-o Flash mode must NOT scroll!
	sendKeys(app, "C-o")
	sendText(app, "faraway")
	if sess.ActiveWindow().ScrollTop != 0 || buf.Point() != 0 {
		t.Fatalf("C-o Flash scrolled off-screen: ScrollTop=%d Point=%d", sess.ActiveWindow().ScrollTop, buf.Point())
	}
	if !strings.Contains(sess.Minibuffer().Prompt, "Failing") {
		t.Fatalf("expected Failing in prompt for off-screen-only query, got %q", sess.Minibuffer().Prompt)
	}
	if len(sess.Overlays()) != 0 {
		t.Fatalf("expected 0 overlays for off-screen-only query, got %+v", sess.Overlays())
	}
	sendKeys(app, "C-g")

	// 2. Typing "hit" in C-o Flash mode with horizontal truncation enabled:
	// - Off-screen line 50 and horizontally off-screen col 100 (line 2) must NOT get overlays.
	// - Farthest visible match (line 20) MUST get the first Flash alphabet rune ('a') before line 0!
	sess.SetTruncateLines(true)
	sendKeys(app, "C-o")
	sendText(app, "hit")
	if sess.ActiveWindow().ScrollTop != 0 || buf.Point() != 0 {
		t.Fatalf("C-o Flash moved viewport/point: ScrollTop=%d Point=%d", sess.ActiveWindow().ScrollTop, buf.Point())
	}
	ovs := sess.Overlays()
	if len(ovs) != 2 {
		t.Fatalf("expected exactly 2 visible Flash overlays (line 0 and line 20), got %d: %+v", len(ovs), ovs)
	}
	var line0Lbl, line20Lbl rune
	for _, ov := range ovs {
		if ov.Line == 2 || ov.Line == 50 {
			t.Fatalf("off-screen match got Flash overlay: %+v", ov)
		}
		if ov.Line == 0 {
			line0Lbl = ov.Rune
		}
		if ov.Line == 20 {
			line20Lbl = ov.Rune
		}
	}
	if line20Lbl != 'a' {
		t.Fatalf("expected farthest visible match (line 20) to get first Flash label 'a', got %q (line0=%q)", line20Lbl, line0Lbl)
	}
	// Jumping with 'a' lands on line 20's "hit"!
	sendKeys(app, string(line20Lbl))
	gotLine, _ := buf.OffsetToLineCol(buf.Point())
	if gotLine != 20 {
		t.Fatalf("after jumping with %q expected line 20, got line %d", line20Lbl, gotLine)
	}
}

func TestEditorQueryReplaceAndOccur(t *testing.T) {
	// 1. Query replace (M-%): y (replace), n (skip), ! (replace all remaining).
	app := newTestEditorApp(t, "qr.txt", "cat dog cat bird cat fish cat\n")
	sess := app.Session()
	buf := sess.ActiveBuffer()
	buf.SetPoint(0)

	sendKeys(app, "M-%")
	sendText(app, "cat\r")
	sendText(app, "FOX\r")
	sendKeys(app, "y", "n", "!")
	want := "FOX dog cat bird FOX fish FOX\n"
	if got := buf.Text(); got != want {
		t.Fatalf("after query-replace y/n/! text = %q, want %q", got, want)
	}
	if !strings.Contains(sess.Message(), "Replaced 3") {
		t.Fatalf("query-replace message = %q, want Replaced 3", sess.Message())
	}

	// 2. Occur: creates *Occur* in split window and RET jumps to exact source line!
	src := "line 0\nline 1\nTODO first task\nline 3\nline 4\nTODO second task\nline 6\n"
	occApp := newTestEditorApp(t, "tasks.txt", src)
	occSess := occApp.Session()
	sendKeys(occApp, "M-x")
	sendText(occApp, "occur\r")
	sendText(occApp, "TODO\r")

	if len(occSess.Windows()) != 2 {
		t.Fatalf("expected 2 split windows after occur, got %d", len(occSess.Windows()))
	}
	if occSess.ActiveBuffer().Name() != "*Occur*" || !occSess.ActiveBuffer().ReadOnly() {
		t.Fatalf("expected active read-only *Occur* buffer, got %q ro=%v", occSess.ActiveBuffer().Name(), occSess.ActiveBuffer().ReadOnly())
	}
	// Move down to 2nd occur entry ("TODO second task", 0-based line 5) and press RET.
	sendKeys(occApp, "C-n", "RET")
	if occSess.ActiveBuffer().Name() != "tasks.txt" {
		t.Fatalf("after RET in *Occur* active buffer = %q, want tasks.txt", occSess.ActiveBuffer().Name())
	}
	jumpedLine, _ := occSess.ActiveBuffer().OffsetToLineCol(occSess.ActiveBuffer().Point())
	if jumpedLine != 5 {
		t.Fatalf("after RET in *Occur* line = %d, want 5", jumpedLine)
	}

	// 3. delete-matching-lines (flush-lines)
	sendKeys(occApp, "M-x")
	sendText(occApp, "delete-matching-lines\r")
	sendText(occApp, "TODO\r")
	if strings.Contains(occSess.ActiveBuffer().Text(), "TODO") {
		t.Fatalf("expected all TODO lines deleted, got %q", occSess.ActiveBuffer().Text())
	}
}

func TestEditorIdoModeEndToEnd(t *testing.T) {
	// --- Part A: M-x ido-mode (inline candidates, C-s/C-r cycling, execution, MRU boost) ---
	app := newTestEditorApp(t, "ido.txt", "hello world\nsecond line\n")
	sess := app.Session()
	buf := sess.ActiveBuffer()

	sendKeys(app, "M-x")
	sendText(app, "of-line")
	mb := sess.Minibuffer()
	if len(mb.Candidates) < 2 {
		t.Fatalf("expected >= 2 M-x candidates for 'of-line', got %v", mb.Candidates)
	}
	// Verify rendered minibuffer displays "{cand1 | cand2}" inline.
	sess.Render()
	var mbRow strings.Builder
	for x := 0; x < 80; x++ {
		mbRow.WriteRune(sess.Screen().CellAt(x, 23).Rune)
	}
	if !strings.Contains(mbRow.String(), "{") || !strings.Contains(mbRow.String(), "|") {
		t.Fatalf("expected inline ido candidates '{... | ...}' on bottom row, got %q", mbRow.String())
	}

	// Cycle forward with C-s, backward with C-r, then forward to select candidate[1] ("end-of-line").
	first := mb.Candidates[0]
	second := mb.Candidates[1]
	sendKeys(app, "C-s")
	if mb.ActiveCandidate != 1 {
		t.Fatalf("after C-s ActiveCandidate = %d, want 1", mb.ActiveCandidate)
	}
	sendKeys(app, "C-r")
	if mb.ActiveCandidate != 0 {
		t.Fatalf("after C-r ActiveCandidate = %d, want 0", mb.ActiveCandidate)
	}
	sendKeys(app, "C-s", "RET") // runs second candidate ("end-of-line")
	if second == "end-of-line" && buf.Point() != len("hello world") {
		t.Fatalf("expected cycled end-of-line to move point to %d, got %d", len("hello world"), buf.Point())
	}
	_ = first

	// Open M-x again with "of-line" -> MRU must now rank the recently executed command FIRST!
	sendKeys(app, "M-x")
	sendText(app, "of-line")
	if len(mb.Candidates) == 0 || mb.Candidates[0] != second {
		t.Fatalf("expected MRU-boosted %q first in M-x candidates, got %v", second, mb.Candidates)
	}
	sendKeys(app, "C-g")

	// --- Part B: C-x C-f ido-find-file (subdirs, RET descend, DEL ascend, TAB LCP, C-j create new) ---
	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "nested.txt"), []byte("inside sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "alpha.txt"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "alphanumeric.txt"), []byte("alphanum\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "beta.txt"), []byte("beta\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Start with alpha.txt open so C-x C-f begins in dir.
	if err := app.OpenInitialFile(filepath.Join(dir, "alpha.txt")); err != nil {
		t.Fatal(err)
	}
	sendKeys(app, "C-x", "C-f")
	if !strings.Contains(sess.Minibuffer().Prompt, dir) {
		t.Fatalf("expected ido-find-file prompt to show dir %q, got %q", dir, sess.Minibuffer().Prompt)
	}
	// Filter "sub" -> RET descends into sub/ and stays in minibuffer!
	sendText(app, "sub")
	sendKeys(app, "RET")
	if !sess.Minibuffer().Active || !strings.Contains(sess.Minibuffer().Prompt, "sub/") {
		t.Fatalf("expected RET on dir to descend into sub/, active=%v prompt=%q", sess.Minibuffer().Active, sess.Minibuffer().Prompt)
	}
	// DEL on empty query ascends back to parent dir!
	sendKeys(app, "DEL")
	if strings.Contains(sess.Minibuffer().Prompt, "sub/") {
		t.Fatalf("expected DEL on empty query to ascend to parent dir, prompt=%q", sess.Minibuffer().Prompt)
	}
	// TAB completes longest common prefix "alpha" for "alpha.txt" and "alphanumeric.txt".
	sendText(app, "al")
	sendKeys(app, "TAB")
	if sess.Minibuffer().Input != "alpha" {
		t.Fatalf("after TAB LCP input = %q, want %q", sess.Minibuffer().Input, "alpha")
	}
	// C-j creates/opens exact typed file "alpha" bypassing "alpha.txt" match!
	sendKeys(app, "C-j")
	if sess.ActiveBuffer().Name() != "alpha" {
		t.Fatalf("after C-j active buffer = %q, want exact new file 'alpha'", sess.ActiveBuffer().Name())
	}

	// Open nested.txt by descending into sub/ and accepting.
	sendKeys(app, "C-x", "C-f")
	sendText(app, "sub")
	sendKeys(app, "RET")
	sendText(app, "nes")
	sendKeys(app, "RET")
	if sess.ActiveBuffer().Name() != "nested.txt" || sess.ActiveBuffer().Text() != "inside sub\n" {
		t.Fatalf("expected nested.txt opened, got name=%q text=%q", sess.ActiveBuffer().Name(), sess.ActiveBuffer().Text())
	}

	// --- Part C: C-x b (MRU switch-buffer) & C-x k (kill-buffer) ---
	// Current buffer is nested.txt; previous MRU buffer is alpha.
	sendKeys(app, "C-x", "b", "RET")
	if sess.ActiveBuffer().Name() != "alpha" {
		t.Fatalf("after C-x b RET active buffer = %q, want MRU previous 'alpha'", sess.ActiveBuffer().Name())
	}
	// Kill current buffer ("alpha") with C-x k RET.
	sendKeys(app, "C-x", "k", "RET")
	if sess.FindBuffer("alpha") != nil {
		t.Fatal("expected C-x k RET to kill current buffer 'alpha'")
	}
}

func TestEditorMultiWindowAndSGRMouse(t *testing.T) {
	app := newTestEditorApp(t, "left.txt", "hello mouse world\nline two\n")
	sess := app.Session()

	// Split below (C-x 2), split right (C-x 3) -> 3 windows.
	sendKeys(app, "C-x", "2")
	if len(sess.Windows()) != 2 {
		t.Fatalf("after C-x 2 window count = %d, want 2", len(sess.Windows()))
	}
	sendKeys(app, "C-x", "3")
	if len(sess.Windows()) != 3 {
		t.Fatalf("after C-x 3 window count = %d, want 3", len(sess.Windows()))
	}
	// Delete active window (C-x 0) -> 2 windows.
	sendKeys(app, "C-x", "0")
	if len(sess.Windows()) != 2 {
		t.Fatalf("after C-x 0 window count = %d, want 2", len(sess.Windows()))
	}
	// Delete other windows (C-x 1) -> 1 window.
	sendKeys(app, "C-x", "1")
	if len(sess.Windows()) != 1 {
		t.Fatalf("after C-x 1 window count = %d, want 1", len(sess.Windows()))
	}

	// Side-by-side split (C-x 3), open second buffer in right pane, swap (C-x /), click via SGR mouse.
	sendKeys(app, "C-x", "3", "C-x", "o")
	sendKeys(app, "M-:")
	sendText(app, `(editor-new-buffer! "right.txt" "right side text\n")`+"\r")
	if sess.ActiveBuffer().Name() != "right.txt" {
		t.Fatalf("expected right.txt in right pane, got %q", sess.ActiveBuffer().Name())
	}
	sendKeys(app, "C-x", "/")
	// After swap, active right window now holds left.txt and left window holds right.txt.
	if sess.ActiveBuffer().Name() != "left.txt" {
		t.Fatalf("after C-x / active buffer = %q, want left.txt", sess.ActiveBuffer().Name())
	}

	// Render so window layout coordinates are settled.
	sess.Render()
	wins := sess.Windows()
	leftWin := wins[0]
	rightWin := wins[1]

	// SGR mouse click on left window (1-based coords: x = leftWin.X + gw + 1, y = 1).
	gw := leftWin.GutterWidth(false)
	clickX := leftWin.X + gw + 1
	sess.HandleBytes([]byte("\x1b[<0;" + itoa(clickX) + ";1M\x1b[<0;" + itoa(clickX) + ";1m"))
	if sess.ActiveWindow() != leftWin || sess.ActiveBuffer().Name() != "right.txt" {
		t.Fatalf("expected SGR click to focus left window (right.txt), got %q", sess.ActiveBuffer().Name())
	}

	// SGR mouse drag on right window from col 0 to col 5 selects "hello" and emits OSC 52 on release!
	var clip bytes.Buffer
	app.SetClipboardWriter(&clip)
	rgw := rightWin.GutterWidth(false)
	startX := rightWin.X + rgw + 1
	endX := startX + 5
	sess.HandleBytes([]byte(
		"\x1b[<0;" + itoa(startX) + ";1M" +
			"\x1b[<32;" + itoa(endX) + ";1M" +
			"\x1b[<0;" + itoa(endX) + ";1m",
	))
	if sess.ActiveWindow() != rightWin {
		t.Fatal("expected SGR drag to focus right window")
	}
	if app.LastClipboard() != "hello" {
		t.Fatalf("after SGR mouse drag LastClipboard = %q, want %q", app.LastClipboard(), "hello")
	}
	if !strings.HasPrefix(clip.String(), "\x1b]52;c;") {
		t.Fatalf("expected OSC 52 written on mouse drag release, got %q", clip.String())
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestEditorUniversalArgKbdMacroCaseHelpDisplayAndInitFile(t *testing.T) {
	// 1. Universal argument: C-u 5 a -> "aaaaa", C-u 3 C-n -> moves 3 lines.
	app := newTestEditorApp(t, "uarg.txt", "\nL1\nL2\nL3\nL4\n")
	sess := app.Session()
	buf := sess.ActiveBuffer()

	sendKeys(app, "C-u", "5", "a")
	if got := buf.Line(0); got != "aaaaa" {
		t.Fatalf("after C-u 5 a line 0 = %q, want aaaaa", got)
	}
	sendKeys(app, "C-u", "3", "C-n")
	line, _ := buf.OffsetToLineCol(buf.Point())
	if line != 3 {
		t.Fatalf("after C-u 3 C-n line = %d, want 3", line)
	}

	// 2. Keyboard macro: C-x ( "X" C-e "!" C-n C-a C-x ) then C-u 2 C-x e.
	macApp := newTestEditorApp(t, "mac.txt", "one\ntwo\nthree\n")
	macBuf := macApp.Session().ActiveBuffer()
	sendKeys(macApp, "C-x", "(", "[", "C-e", "]", "C-n", "C-a", "C-x", ")")
	sendKeys(macApp, "C-u", "2", "C-x", "e")
	wantMac := "[one]\n[two]\n[three]\n"
	if got := macBuf.Text(); got != wantMac {
		t.Fatalf("after kbd macro text = %q, want %q", got, wantMac)
	}

	// 3. Word, case, region, kill-ring, yank-pop (M-y).
	wApp := newTestEditorApp(t, "words.txt", "  hello world foo bar\n")
	wSess := wApp.Session()
	wBuf := wSess.ActiveBuffer()

	sendKeys(wApp, "M-m") // back-to-indentation -> col 2
	if wBuf.Point() != 2 {
		t.Fatalf("after M-m point = %d, want 2", wBuf.Point())
	}
	sendKeys(wApp, "M-u") // upcase "hello" -> "HELLO"
	sendKeys(wApp, "M-c") // capitalize "world" -> "World"
	if got := wBuf.Line(0); got != "  HELLO World foo bar" {
		t.Fatalf("after M-u M-c line = %q, want %q", got, "  HELLO World foo bar")
	}

	// Kill "foo" (M-d) -> kill ring [" foo"], then kill " bar" (M-d) -> kill ring [" foo", " bar"].
	sendKeys(wApp, "M-d")
	sendKeys(wApp, "M-d")
	// Yank top (" bar"), then M-y (yank-pop) cycles to " foo"!
	sendKeys(wApp, "C-y")
	if !strings.HasSuffix(wBuf.Line(0), " bar") {
		t.Fatalf("after C-y line = %q", wBuf.Line(0))
	}
	sendKeys(wApp, "M-y")
	if !strings.HasSuffix(wBuf.Line(0), " foo") {
		t.Fatalf("after M-y yank-pop line = %q, want suffix ' foo'", wBuf.Line(0))
	}

	// 4. Help: C-h k describe-key + F1 *Help*.
	sendKeys(wApp, "C-h", "k", "C-x", "C-f")
	if !strings.Contains(wSess.Message(), "ido-find-file") {
		t.Fatalf("after C-h k C-x C-f message = %q, want ido-find-file", wSess.Message())
	}
	sendKeys(wApp, "F1")
	if wSess.ActiveBuffer().Name() != "*Help*" || !wSess.ActiveBuffer().ReadOnly() {
		t.Fatalf("after F1 expected read-only *Help*, got %q ro=%v", wSess.ActiveBuffer().Name(), wSess.ActiveBuffer().ReadOnly())
	}

	// 5. Display toggles: C-c m, C-c l, C-c t, C-c w.
	sendKeys(wApp, "C-c", "m")
	if wSess.ShowModeLine {
		t.Fatal("expected C-c m to toggle ShowModeLine off")
	}
	sendKeys(wApp, "C-c", "l")
	if wSess.ShowLineNumbers {
		t.Fatal("expected C-c l to toggle ShowLineNumbers off")
	}
	sendKeys(wApp, "C-c", "t")
	if !wSess.TruncateLines {
		t.Fatal("expected C-c t to toggle TruncateLines on from default auto-wrap")
	}
	sendKeys(wApp, "C-c", "t")
	if wSess.TruncateLines {
		t.Fatal("expected second C-c t to toggle TruncateLines back off")
	}
	sendKeys(wApp, "C-c", "W")
	if wSess.WordWrap {
		t.Fatal("expected C-c W to toggle WordWrap off from default word-wrap")
	}

	// 6. User init file (~/.calc-emacs.scm) auto-load + -q skip!
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))
	initSrc := `(define-command 'my-custom-greeting "Insert custom greeting." (lambda () (editor-insert! "HELLO-FROM-INIT")))`
	if err := os.WriteFile(filepath.Join(fakeHome, ".calc-emacs.scm"), []byte(initSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	// Auto-loaded when NoInitFile == false.
	initApp, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("init.txt", ""), DefaultEditorOptions())
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions with init file failed: %v", err)
	}
	sendKeys(initApp, "M-x")
	sendText(initApp, "my-custom-greeting\r")
	if initApp.Session().ActiveBuffer().Text() != "HELLO-FROM-INIT" {
		t.Fatalf("custom command from ~/.calc-emacs.scm did not run: %q", initApp.Session().ActiveBuffer().Text())
	}

	// Skipped when NoInitFile == true (-q).
	noInitOpts := DefaultEditorOptions()
	noInitOpts.NoInitFile = true
	skipApp, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("skip.txt", ""), noInitOpts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions -q failed: %v", err)
	}
	sendKeys(skipApp, "M-x")
	sendText(skipApp, "my-custom-greeting\r")
	if skipApp.Session().ActiveBuffer().Text() != "" {
		t.Fatalf("expected -q to skip ~/.calc-emacs.scm, got text=%q", skipApp.Session().ActiveBuffer().Text())
	}
	// M-x load-init-file hot-reloads ~/.calc-emacs.scm on demand!
	sendKeys(skipApp, "M-x")
	sendText(skipApp, "load-init-file\r")
	sendKeys(skipApp, "M-x")
	sendText(skipApp, "my-custom-greeting\r")
	if skipApp.Session().ActiveBuffer().Text() != "HELLO-FROM-INIT" {
		t.Fatalf("after M-x load-init-file custom command did not run: %q", skipApp.Session().ActiveBuffer().Text())
	}
}

func TestEditorFastStartupNoCompilerBootstrap(t *testing.T) {
	app := newTestEditorApp(t, "test.scm", "(: inc (-> Integer Integer))\n(define (inc x) (+ x 1))\n(inc 41)")
	if scheme.FindCompilerEnv(app.Env()) == nil {
		t.Fatal("missing schemeCompiler")
	}
	if app.Env().CompilerBootstrapped() {
		t.Fatal("expected stdlib/compiler.scm NOT to bootstrap during editor startup")
	}
	if app.Env().TypesLoaded() {
		t.Fatal("expected stdlib/types/*.scm NOT to load eagerly during editor startup")
	}

	// Triggering C-c C-t lazily loads the type checker and works cleanly.
	sendKeys(app, "C-c", "C-t")
	if !app.Env().TypesLoaded() {
		t.Fatal("expected C-c C-t to lazily load the type library")
	}
	if !strings.Contains(app.Session().Message(), "Integer") {
		t.Fatalf("expected inferred type Integer after C-c C-t, got %q", app.Session().Message())
	}
}

func TestEditorCompileGrepShellAndDiff(t *testing.T) {
	dir := t.TempDir()
	srcFile := filepath.Join(dir, "broken.go")
	origSrc := "package main\n\nfunc main() {\n\tprintln(\"hello\")\n}\n"
	if err := os.WriteFile(srcFile, []byte(origSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	app := newTestEditorApp(t, "*scratch*", "")
	if err := app.OpenInitialFile(srcFile); err != nil {
		t.Fatal(err)
	}
	sess := app.Session()

	// 1. C-x c async compile emitting GNU/Go file:line:col diagnostic.
	sendKeys(app, "C-x", "c")
	if !sess.Minibuffer().Active {
		t.Fatal("expected minibuffer active for C-x c")
	}
	sendKeys(app, "C-k")
	sendText(app, `printf "broken.go:4:2: undefined: foo\nbroken.go:3:1: unused func\n"`+"\r")
	if sess.ActiveBuffer().Name() != "*compilation*" {
		t.Fatalf("expected active buffer *compilation*, got %q", sess.ActiveBuffer().Name())
	}
	if len(sess.Windows()) != 2 {
		t.Fatalf("expected 2 split windows after compile, got %d", len(sess.Windows()))
	}

	// Wait for compile to finish and drain async UI events.
	app.evalVMSource("(editor-compile-wait!)", DefaultEditorStepBudget)
	compText := sess.ActiveBuffer().Text()
	if !strings.Contains(compText, "broken.go:4:2: undefined: foo") {
		t.Fatalf("missing compile output in *compilation*: %q", compText)
	}

	// 2. M-g n jumps to exact file:line:col (4:2 -> 0-based line 3, col 1)!
	sendKeys(app, "M-g", "n")
	if sess.ActiveBuffer().Name() != "broken.go" {
		t.Fatalf("after M-g n active buffer = %q, want broken.go", sess.ActiveBuffer().Name())
	}
	line, col := sess.ActiveBuffer().OffsetToLineCol(sess.ActiveBuffer().Point())
	if line != 3 || col != 1 {
		t.Fatalf("after M-g n cursor = (%d,%d), want (3,1)", line, col)
	}

	// Switch back to *compilation*, move to second error line, press RET -> jumps to line 3 col 1 (0-based 2,0).
	sendKeys(app, "C-x", "o")
	if sess.ActiveBuffer().Name() != "*compilation*" {
		t.Fatalf("expected *compilation* in other window, got %q", sess.ActiveBuffer().Name())
	}
	compBuf := sess.ActiveBuffer()
	errLineIdx := -1
	for i := 0; i < compBuf.LineCount(); i++ {
		if strings.HasPrefix(compBuf.Line(i), "broken.go:3:1:") {
			errLineIdx = i
			break
		}
	}
	if errLineIdx < 0 {
		t.Fatalf("could not find second error line in *compilation*: %q", compBuf.Text())
	}
	compBuf.SetPoint(compBuf.LineColToOffset(errLineIdx, 0))
	sendKeys(app, "RET")
	if sess.ActiveBuffer().Name() != "broken.go" {
		t.Fatalf("after RET in *compilation* buffer = %q, want broken.go", sess.ActiveBuffer().Name())
	}
	line2, col2 := sess.ActiveBuffer().OffsetToLineCol(sess.ActiveBuffer().Point())
	if line2 != 2 || col2 != 0 {
		t.Fatalf("after RET on error line cursor = (%d,%d), want (2,0)", line2, col2)
	}

	// 3. g recompiles in *compilation*.
	sendKeys(app, "C-x", "o", "g")
	app.evalVMSource("(editor-compile-wait!)", DefaultEditorStepBudget)
	if !strings.Contains(sess.ActiveBuffer().Text(), "Compilation finished") {
		t.Fatalf("expected recompile finished, got %q", sess.ActiveBuffer().Text())
	}

	// 4. C-c C-k kills a long-running compile (sleep 10).
	sendKeys(app, "C-x", "c", "C-k")
	sendText(app, "sleep 10\r")
	sendKeys(app, "C-c", "C-k")
	app.evalVMSource("(editor-compile-wait!)", DefaultEditorStepBudget)
	if strings.Contains(sess.Message(), "No running") {
		t.Fatalf("expected C-c C-k to kill running compile, got message %q", sess.Message())
	}

	// 5. M-x grep searches temp dir into *grep*.
	sendKeys(app, "C-x", "1")
	sendKeys(app, "C-x", "b")
	sendText(app, "broken.go\r")
	sendKeys(app, "M-x")
	sendText(app, "grep\r")
	sendKeys(app, "C-k")
	sendText(app, "grep -rn hello .\r")
	app.evalVMSource("(editor-compile-wait!)", DefaultEditorStepBudget)
	if sess.ActiveBuffer().Name() != "*grep*" || !strings.Contains(sess.ActiveBuffer().Text(), "broken.go") {
		t.Fatalf("expected *grep* buffer with broken.go match, got name=%q text=%q", sess.ActiveBuffer().Name(), sess.ActiveBuffer().Text())
	}

	// 6. M-! shell-command runs synchronous command.
	sendKeys(app, "M-!")
	sendText(app, "echo shell-cmd-ok\r")
	if !strings.Contains(sess.Message(), "shell-cmd-ok") {
		t.Fatalf("after M-! message = %q, want shell-cmd-ok", sess.Message())
	}

	// 7. C-c = diff-buffer-with-file opens *Diff* in diff-mode.
	sendKeys(app, "C-x", "1")
	sendKeys(app, "C-x", "b")
	sendText(app, "broken.go\r")
	sess.ActiveBuffer().SetPoint(0)
	sendText(app, "// edited header\n")
	sendKeys(app, "C-c", "=")
	if sess.ActiveBuffer().Name() != "*Diff*" {
		t.Fatalf("after C-c = active buffer = %q, want *Diff*", sess.ActiveBuffer().Name())
	}
	if sess.ModeName() != "Diff" {
		t.Fatalf("expected Diff mode on *Diff*, got %q", sess.ModeName())
	}
	if !strings.Contains(sess.ActiveBuffer().Text(), "+// edited header") {
		t.Fatalf("expected unified diff hunk in *Diff*, got %q", sess.ActiveBuffer().Text())
	}
}

func TestEditorEshellNavigationAndExecution(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "nested")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "sample.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	anchorFile := filepath.Join(dir, "anchor.txt")
	if err := os.WriteFile(anchorFile, []byte("anchor"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := newTestEditorApp(t, "*scratch*", "")
	if err := app.OpenInitialFile(anchorFile); err != nil {
		t.Fatal(err)
	}
	sess := app.Session()

	// Open *eshell* via C-c e.
	sendKeys(app, "C-c", "e")
	if sess.ActiveBuffer().Name() != "*eshell*" || sess.ModeName() != "Eshell" {
		t.Fatalf("expected *eshell* in Eshell mode, got name=%q mode=%q", sess.ActiveBuffer().Name(), sess.ModeName())
	}
	buf := sess.ActiveBuffer()
	if !strings.Contains(buf.Text(), " $ ") {
		t.Fatalf("expected initial eshell prompt, got %q", buf.Text())
	}

	// Built-in pwd.
	sendText(app, "pwd\r")
	if !strings.Contains(buf.Text(), dir) {
		t.Fatalf("expected pwd output %q in eshell buffer: %q", dir, buf.Text())
	}

	// Built-in cd nested.
	sendText(app, "cd nested\r")
	if !strings.Contains(buf.Text(), subDir+" $ ") {
		t.Fatalf("expected prompt updated to %q, got %q", subDir, buf.Text())
	}

	// External command echo hello-eshell (async stream + wait/drain).
	sendText(app, "echo hello-eshell\r")
	app.evalVMSource("(eshell-wait!)", DefaultEditorStepBudget)
	if !strings.Contains(buf.Text(), "hello-eshell") {
		t.Fatalf("expected external echo output in eshell: %q", buf.Text())
	}

	// Inline Scheme expression (+ 20 22) -> evaluates directly on Bytecode scheme.VM!
	sendText(app, "(+ 20 22)\r")
	if !strings.Contains(buf.Text(), "\n42\n") {
		t.Fatalf("expected inline Scheme result 42 in eshell: %q", buf.Text())
	}

	// CRITICAL: C-p / C-n move cursor up/down through command output (normal Emacs navigation!).
	// Ensure window is wide enough that macOS TempDir prompt paths do not wrap during line-count check.
	sess.Resize(200, 24)
	bottomLine, _ := buf.OffsetToLineCol(buf.Point())
	sendKeys(app, "C-p", "C-p")
	upLine, _ := buf.OffsetToLineCol(buf.Point())
	if upLine != bottomLine-2 {
		t.Fatalf("expected C-p x2 to move cursor up 2 lines (from %d to %d), got %d", bottomLine, bottomLine-2, upLine)
	}
	sendKeys(app, "C-n", "C-n")
	backLine, _ := buf.OffsetToLineCol(buf.Point())
	if backLine != bottomLine {
		t.Fatalf("expected C-n x2 to return to bottom line %d, got %d", bottomLine, backLine)
	}

	// M-p / M-n cycle command history without touching C-p/C-n!
	sendKeys(app, "M-p")
	if !strings.HasSuffix(buf.Line(bottomLine), "(+ 20 22)") {
		t.Fatalf("after M-p expected '(+ 20 22)' at prompt, got line %q", buf.Line(bottomLine))
	}
	sendKeys(app, "M-p")
	if !strings.HasSuffix(buf.Line(bottomLine), "echo hello-eshell") {
		t.Fatalf("after second M-p expected 'echo hello-eshell', got line %q", buf.Line(bottomLine))
	}
	sendKeys(app, "M-n")
	if !strings.HasSuffix(buf.Line(bottomLine), "(+ 20 22)") {
		t.Fatalf("after M-n expected '(+ 20 22)', got line %q", buf.Line(bottomLine))
	}
	sendKeys(app, "M-n") // restores empty input

	// C-a stops at prompt offset; second C-a jumps to col 0!
	sendText(app, "abc")
	resPoff := app.evalVMSource("(eshell-prompt-offset)", DefaultEditorStepBudget)
	_ = resPoff
	lineStart, _ := buf.LineBounds(bottomLine)
	promptLen := len(buf.Line(bottomLine)) - 3
	sendKeys(app, "C-a")
	if buf.Point() != lineStart+promptLen {
		t.Fatalf("first C-a point = %d, want prompt offset %d", buf.Point(), lineStart+promptLen)
	}
	sendKeys(app, "C-a")
	if buf.Point() != lineStart {
		t.Fatalf("second C-a point = %d, want lineStart %d", buf.Point(), lineStart)
	}

	// DEL respects prompt boundary (cannot delete into prompt prefix!).
	sendKeys(app, "C-e", "DEL", "DEL", "DEL", "DEL", "DEL")
	if !strings.HasSuffix(buf.Line(bottomLine), " $ ") {
		t.Fatalf("DEL deleted into prompt prefix! line=%q", buf.Line(bottomLine))
	}

	// C-c C-c interrupts long-running async command (sleep 10).
	sendText(app, "sleep 10\r")
	sendKeys(app, "C-c", "C-c")
	app.evalVMSource("(eshell-wait!)", DefaultEditorStepBudget)
	if !strings.HasSuffix(buf.Text(), " $ ") {
		t.Fatalf("expected prompt re-emitted after C-c C-c interrupt, got %q", buf.Text())
	}
}

func TestEditorMultiLangHighlightParenAutoPairAndIndent(t *testing.T) {
	// 1. Multi-language auto-detection + Dracula spans (Go, C, Python, Org, Diff) + (set-style!).
	goSrc := "package main\n\nfunc add(a int) int {\n\treturn a + 1\n}\n"
	app := newTestEditorApp(t, "main.go", goSrc)
	sess := app.Session()
	if sess.ModeName() != "Go" || sess.HighlightLine == nil {
		t.Fatalf("expected Go mode + highlighter for main.go, got mode=%q hl=%v", sess.ModeName(), sess.HighlightLine != nil)
	}
	goSpans := sess.HighlightLine(2, "func add(a int) int {")
	if len(goSpans) == 0 || goSpans[0].FG != editor.DraculaTheme.Pink {
		t.Fatalf("expected Dracula Pink on 'func' keyword in Go, got spans=%+v", goSpans)
	}

	// Live (set-style! 'keyword "#00ff00") updates StyleTable immediately.
	sendKeys(app, "M-:")
	sendText(app, `(set-style! 'keyword "#00ff00")`+"\r")
	goSpans2 := sess.HighlightLine(2, "func add(a int) int {")
	wantGreen := editor.RGB(0x00, 0xff, 0x00)
	if len(goSpans2) == 0 || goSpans2[0].FG != wantGreen {
		t.Fatalf("expected updated #00ff00 keyword color after set-style!, got %+v", goSpans2)
	}

	// Check C, Python, Org, Diff auto-detection & highlighting.
	modeCases := []struct {
		name     string
		content  string
		wantMode string
		lineIdx  int
	}{
		{"util.c", "#include <stdio.h>\nint main() { return 0; }\n", "C", 1},
		{"script.py", "def greet(x):\n    return \"hi\"\n", "Python", 0},
		{"notes.org", "* TODO Plan\nBody\n", "Org", 0},
		{"patch.diff", "--- a/x\n+++ b/x\n@@ -1 +1 @@\n+added\n", "Diff", 3},
	}
	for _, tc := range modeCases {
		mApp := newTestEditorApp(t, tc.name, tc.content)
		mSess := mApp.Session()
		if mSess.ModeName() != tc.wantMode || mSess.HighlightLine == nil {
			t.Fatalf("%s: mode=%q (want %q), hl=%v", tc.name, mSess.ModeName(), tc.wantMode, mSess.HighlightLine != nil)
		}
		spans := mSess.HighlightLine(tc.lineIdx, mSess.ActiveBuffer().Line(tc.lineIdx))
		if len(spans) == 0 {
			t.Fatalf("%s: expected non-empty highlight spans on line %d", tc.name, tc.lineIdx)
		}
	}

	// 2. show-paren matching bracket highlight.
	parenApp := newTestEditorApp(t, "paren.scm", "(+ (* 2 3) 4)\n")
	pSess := parenApp.Session()
	pBuf := pSess.ActiveBuffer()
	pBuf.SetPoint(0)
	sendKeys(parenApp, "C-f", "C-b") // point back on '(' at offset 0
	pSpans := pSess.ParenSpans()
	if len(pSpans[0]) != 2 || pSpans[0][0].Start != 0 || pSpans[0][1].Start != 12 {
		t.Fatalf("expected show-paren spans at 0 and 12, got %+v", pSpans)
	}

	// 3. auto-pair insert, skip-over, and paired backspace in code mode.
	apApp := newTestEditorApp(t, "pair.go", "")
	apBuf := apApp.Session().ActiveBuffer()
	sendText(apApp, "(")
	if apBuf.Text() != "()" || apBuf.Point() != 1 {
		t.Fatalf("after auto-pair '(' got text=%q point=%d, want '()' at 1", apBuf.Text(), apBuf.Point())
	}
	sendKeys(apApp, "BACKSPACE")
	if apBuf.Text() != "" {
		t.Fatalf("after auto-pair BACKSPACE inside '()' got %q, want empty", apBuf.Text())
	}
	sendText(apApp, "(x)")
	if apBuf.Text() != "(x)" || apBuf.Point() != 3 {
		t.Fatalf("after typing '(x)' with auto-pair skip got text=%q point=%d", apBuf.Text(), apBuf.Point())
	}

	// 4. auto-indent on RET and C-c i indent-region in go-mode.
	indApp := newTestEditorApp(t, "ind.go", "func main() {")
	indBuf := indApp.Session().ActiveBuffer()
	indBuf.SetPoint(indBuf.Len())
	sendKeys(indApp, "RET")
	if indBuf.Line(1) != "\t" {
		t.Fatalf("after RET in go-mode line 1 = %q, want single tab", indBuf.Line(1))
	}

	regApp := newTestEditorApp(t, "reg.go", "func f() {\nx := 1\ny := 2\n}\n")
	regBuf := regApp.Session().ActiveBuffer()
	sendKeys(regApp, "C-x", "h", "C-c", "i") // mark-whole-buffer + indent-region
	if regBuf.Line(1) != "\tx := 1" || regBuf.Line(2) != "\ty := 2" {
		t.Fatalf("after C-c i indent-region got:\n%s", regBuf.Text())
	}
}

func TestEditorDiredAndInteractiveBufed(t *testing.T) {
	dir := t.TempDir()
	fAlpha := filepath.Join(dir, "alpha.txt")
	fBeta := filepath.Join(dir, "beta.txt")
	if err := os.WriteFile(fAlpha, []byte("hello alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fBeta, []byte("hello beta longer content\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := newTestEditorApp(t, "*scratch*", "")
	sess := app.Session()

	// 1. Open temp dir via C-x d.
	sendKeys(app, "C-x", "d", "C-k")
	sendText(app, dir+"\r")
	if sess.ActiveBuffer().Name() != "*dired*" || sess.ModeName() != "Dired" {
		t.Fatalf("expected *dired* in Dired mode, got name=%q mode=%q", sess.ActiveBuffer().Name(), sess.ModeName())
	}
	if !strings.Contains(sess.ActiveBuffer().Text(), "alpha.txt") || !strings.Contains(sess.ActiveBuffer().Text(), "beta.txt") {
		t.Fatalf("missing files in *dired*: %q", sess.ActiveBuffer().Text())
	}

	// Create subdirectory via '+'.
	sendKeys(app, "+")
	sendText(app, "mydir\r")
	if _, err := os.Stat(filepath.Join(dir, "mydir")); err != nil {
		t.Fatalf("expected '+' mkdir to create mydir: %v", err)
	}

	// Cycle sort mode with 's' (name -> time -> size -> name).
	sendKeys(app, "s")
	if !strings.Contains(sess.ActiveBuffer().Text(), "(sort: time)") {
		t.Fatalf("expected sort: time after 's', got %q", sess.ActiveBuffer().Line(0))
	}
	sendKeys(app, "s")
	if !strings.Contains(sess.ActiveBuffer().Text(), "(sort: size)") {
		t.Fatalf("expected sort: size after second 's', got %q", sess.ActiveBuffer().Line(0))
	}
	sendKeys(app, "s") // back to name

	// Navigate to beta.txt, flag 'd', execute 'x' -> deletes beta.txt from disk!
	findDiredLine := func(needle string) int {
		b := sess.ActiveBuffer()
		for i := 0; i < b.LineCount(); i++ {
			if strings.Contains(b.Line(i), needle) {
				return i
			}
		}
		return -1
	}
	betaLine := findDiredLine("beta.txt")
	if betaLine < 0 {
		t.Fatalf("could not find beta.txt in *dired*: %q", sess.ActiveBuffer().Text())
	}
	sess.ActiveBuffer().SetPoint(sess.ActiveBuffer().LineColToOffset(betaLine, 0))
	sendKeys(app, "d")
	if !strings.HasPrefix(sess.ActiveBuffer().Line(betaLine), "D ") {
		t.Fatalf("expected 'D' delete flag on beta.txt line, got %q", sess.ActiveBuffer().Line(betaLine))
	}
	sendKeys(app, "x")
	if _, err := os.Stat(fBeta); !os.IsNotExist(err) {
		t.Fatalf("expected beta.txt deleted after 'x', stat err=%v", err)
	}

	// Navigate to alpha.txt and press RET to open it!
	alphaLine := findDiredLine("alpha.txt")
	if alphaLine < 0 {
		t.Fatalf("could not find alpha.txt in *dired*")
	}
	sess.ActiveBuffer().SetPoint(sess.ActiveBuffer().LineColToOffset(alphaLine, 0))
	sendKeys(app, "RET")
	if sess.ActiveBuffer().Name() != "alpha.txt" || sess.ActiveBuffer().Text() != "hello alpha\n" {
		t.Fatalf("expected RET in dired to open alpha.txt, got name=%q text=%q", sess.ActiveBuffer().Name(), sess.ActiveBuffer().Text())
	}

	// 2. Interactive bufed-mode on C-x C-b (*Buffer List*).
	sendKeys(app, "M-:")
	sendText(app, `(editor-new-buffer! "temp-buf" "temporary")`+"\r")
	sendKeys(app, "C-x", "C-b")
	if sess.ActiveBuffer().Name() != "*Buffer List*" || sess.ModeName() != "Bufed" {
		t.Fatalf("expected *Buffer List* in Bufed mode, got name=%q mode=%q", sess.ActiveBuffer().Name(), sess.ModeName())
	}

	// Kill temp-buf from bufed using 'k'!
	tempLine := findDiredLine("temp-buf")
	if tempLine < 0 {
		t.Fatalf("could not find temp-buf in *Buffer List*: %q", sess.ActiveBuffer().Text())
	}
	sess.ActiveBuffer().SetPoint(sess.ActiveBuffer().LineColToOffset(tempLine, 0))
	sendKeys(app, "k")
	if sess.FindBuffer("temp-buf") != nil {
		t.Fatal("expected 'k' in bufed-mode to kill temp-buf")
	}

	// Switch to alpha.txt from bufed using RET!
	aBufLine := findDiredLine("alpha.txt")
	if aBufLine < 0 {
		t.Fatalf("could not find alpha.txt in *Buffer List*")
	}
	sess.ActiveBuffer().SetPoint(sess.ActiveBuffer().LineColToOffset(aBufLine, 0))
	sendKeys(app, "RET")
	if sess.ActiveBuffer().Name() != "alpha.txt" {
		t.Fatalf("expected RET in bufed to switch to alpha.txt, got %q", sess.ActiveBuffer().Name())
	}
}

func TestEditorPrefixTreeHooksIdoPopupAndOrg(t *testing.T) {
	dir := t.TempDir()
	existingPath := filepath.Join(dir, "report-old.txt")
	if err := os.WriteFile(existingPath, []byte("old report\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := newTestEditorApp(t, "*scratch*", "(define x 10)\n(+ x 32)\n")
	sess := app.Session()

	// 1. Arbitrary-depth prefix binding ("C-c w v" -> split-window-right) & C-x 4 0.
	sendKeys(app, "M-:")
	sendText(app, `(global-set-key! "C-c w v" 'split-window-right)`+"\r")
	sendKeys(app, "C-c", "w", "v")
	if len(sess.Windows()) != 2 {
		t.Fatalf("expected C-c w v to split window right (2 windows), got %d", len(sess.Windows()))
	}

	// Enlarge & shrink window via C-x ^ and M-x shrink-window.
	sess.Render()
	wBefore := sess.ActiveWindow().Width
	sendKeys(app, "C-x", "^")
	if sess.ActiveWindow().Width <= wBefore {
		t.Fatalf("expected C-x ^ to enlarge window: before=%d after=%d", wBefore, sess.ActiveWindow().Width)
	}
	wAfterEnlarge := sess.ActiveWindow().Width
	sendKeys(app, "M-x")
	sendText(app, "shrink-window\r")
	if sess.ActiveWindow().Width >= wAfterEnlarge {
		t.Fatalf("expected shrink-window to contract window: before=%d after=%d", wAfterEnlarge, sess.ActiveWindow().Width)
	}
	// C-x 4 0 kills buffer and window.
	sendKeys(app, "M-:")
	sendText(app, `(editor-new-buffer! "ephemeral.txt" "bye")`+"\r")
	sendKeys(app, "C-x", "4", "0")
	if len(sess.Windows()) != 1 || sess.FindBuffer("ephemeral.txt") != nil {
		t.Fatalf("expected C-x 4 0 to kill buffer and window, wins=%d found=%v", len(sess.Windows()), sess.FindBuffer("ephemeral.txt") != nil)
	}

	// 2. eval-buffer, eval-region, save-excursion, when-mode, before-save hook.
	sendKeys(app, "M-x")
	sendText(app, "eval-buffer\r")
	if sess.Message() != "=> 42" {
		t.Fatalf("eval-buffer message = %q, want '=> 42'", sess.Message())
	}

	// eval-region on line 1 "(+ x 32)".
	buf := sess.ActiveBuffer()
	buf.SetPoint(buf.LineColToOffset(1, 0))
	sendKeys(app, "C-SPC", "C-e", "M-x")
	sendText(app, "eval-region\r")
	if sess.Message() != "=> 42" {
		t.Fatalf("eval-region message = %q, want '=> 42'", sess.Message())
	}

	// save-excursion preserves point.
	buf.SetPoint(3)
	app.evalVMSource(`(save-excursion (lambda () (editor-buffer-end!) (editor-point)))`, DefaultEditorStepBudget)
	if buf.Point() != 3 {
		t.Fatalf("save-excursion failed to restore point 3, got %d", buf.Point())
	}

	// C-. duplicate-line.
	buf.SetPoint(0)
	sendKeys(app, "C-.")
	if buf.Line(0) != "(define x 10)" || buf.Line(1) != "(define x 10)" {
		t.Fatalf("after C-. duplicate-line lines 0..1 = %q, %q", buf.Line(0), buf.Line(1))
	}

	// Hooks: before-save + when-mode + C-x C-w write-file (literal default!) + revert-buffer.
	hookPath := filepath.Join(dir, "report.txt")
	if err := app.OpenInitialFile(existingPath); err != nil {
		t.Fatal(err)
	}
	sendKeys(app, "M-:")
	sendText(app, `(define hook-ran #f) (add-hook! 'before-save (lambda () (set! hook-ran #t)))`+"\r")
	sendKeys(app, "M-:")
	sendText(app, `(define go-hook-ran #f) (when-mode "go-mode" (lambda () (set! go-hook-ran #t)))`+"\r")

	// C-x C-w: type "report.txt" (which prefix-matches "report-old.txt" in dir!) and press RET.
	// Safe literal-default must write "report.txt", NOT overwrite "report-old.txt"!
	sendKeys(app, "C-x", "C-w")
	sendText(app, "report.txt\r")
	if _, err := os.Stat(hookPath); err != nil {
		t.Fatalf("expected C-x C-w literal-default to create report.txt: %v", err)
	}
	resHook := app.evalVMSource("hook-ran", DefaultEditorStepBudget)
	if txt, _ := scheme.Render(resHook, true); txt != `(ok "#t")` {
		t.Fatalf("expected before-save hook to run, got %s", txt)
	}

	// External modification + revert-buffer!
	if err := os.WriteFile(hookPath, []byte("externally modified!\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sendKeys(app, "M-x")
	sendText(app, "revert-buffer\r")
	if sess.ActiveBuffer().Text() != "externally modified!\n" {
		t.Fatalf("after revert-buffer text = %q, want 'externally modified!\\n'", sess.ActiveBuffer().Text())
	}

	// Trigger when-mode "go-mode" by opening a .go buffer.
	sendKeys(app, "M-:")
	sendText(app, `(editor-new-buffer! "check.go" "package p\n") (editor-init-mode!)`+"\r")
	resGoHook := app.evalVMSource("go-hook-ran", DefaultEditorStepBudget)
	if txt, _ := scheme.Render(resGoHook, true); txt != `(ok "#t")` {
		t.Fatalf("expected when-mode go-mode hook to run, got %s", txt)
	}

	// 3. ido C-o searchable popup + M-RET literal submit.
	sendKeys(app, "M-x")
	sendText(app, "of-line")
	sendKeys(app, "C-o")
	mb := sess.Minibuffer()
	if !mb.PopupOpen || len(mb.PopupItems) < 2 {
		t.Fatalf("expected C-o to open ido popup with >=2 items, open=%v items=%v", mb.PopupOpen, mb.PopupItems)
	}
	sendKeys(app, "C-n")
	if mb.PopupIndex != 1 {
		t.Fatalf("after C-n in popup PopupIndex = %d, want 1", mb.PopupIndex)
	}
	// First C-g closes popup ONLY (keeps minibuffer open!); second C-g aborts minibuffer.
	sendKeys(app, "C-g")
	if mb.PopupOpen || !mb.Active {
		t.Fatalf("after first C-g expected popup closed & minibuffer still active, open=%v active=%v", mb.PopupOpen, mb.Active)
	}
	sendKeys(app, "C-g")
	if mb.Active {
		t.Fatal("expected second C-g to abort minibuffer")
	}

	// M-RET literal submit in C-x b creates exact literal buffer even when matches exist.
	sendKeys(app, "C-x", "b")
	sendText(app, "rep")
	sendKeys(app, "M-RET")
	if sess.ActiveBuffer().Name() != "rep" {
		t.Fatalf("after C-x b 'rep' M-RET active buffer = %q, want literal 'rep'", sess.ActiveBuffer().Name())
	}

	// C-h b describe-bindings opens *Bindings*.
	sendKeys(app, "C-h", "b")
	if sess.ActiveBuffer().Name() != "*Bindings*" || !strings.Contains(sess.ActiveBuffer().Text(), "C-c w v") {
		t.Fatalf("expected *Bindings* containing C-c w v, name=%q", sess.ActiveBuffer().Name())
	}

	// 4. org-mode outline navigation, TODO cycle, promote/demote, insert-heading.
	orgApp := newTestEditorApp(t, "todo.org", "* First\nBody text\n** Second\n")
	oSess := orgApp.Session()
	oBuf := oSess.ActiveBuffer()
	if oSess.ModeName() != "Org" {
		t.Fatalf("expected Org mode for todo.org, got %q", oSess.ModeName())
	}
	oBuf.SetPoint(0)
	sendKeys(orgApp, "C-c", "C-t") // "" -> TODO
	if oBuf.Line(0) != "* TODO First" {
		t.Fatalf("after first C-c C-t line 0 = %q, want '* TODO First'", oBuf.Line(0))
	}
	sendKeys(orgApp, "C-c", "C-t") // TODO -> DONE
	if oBuf.Line(0) != "* DONE First" {
		t.Fatalf("after second C-c C-t line 0 = %q, want '* DONE First'", oBuf.Line(0))
	}
	sendKeys(orgApp, "C-c", "C-t") // DONE -> ""
	if oBuf.Line(0) != "* First" {
		t.Fatalf("after third C-c C-t line 0 = %q, want '* First'", oBuf.Line(0))
	}
	sendKeys(orgApp, "C-c", "C-n") // jump to "** Second" on line 2
	oLine, _ := oBuf.OffsetToLineCol(oBuf.Point())
	if oLine != 2 {
		t.Fatalf("after C-c C-n line = %d, want 2", oLine)
	}
	sendKeys(orgApp, "M-LEFT") // promote ** -> *
	if oBuf.Line(2) != "* Second" {
		t.Fatalf("after M-LEFT promote line 2 = %q, want '* Second'", oBuf.Line(2))
	}
	sendKeys(orgApp, "M-RIGHT") // demote * -> **
	if oBuf.Line(2) != "** Second" {
		t.Fatalf("after M-RIGHT demote line 2 = %q, want '** Second'", oBuf.Line(2))
	}
	sendKeys(orgApp, "M-RET") // insert new heading at same level (**)
	if !strings.HasPrefix(oBuf.Line(3), "** ") {
		t.Fatalf("after M-RET line 3 = %q, want prefix '** '", oBuf.Line(3))
	}
	sendKeys(orgApp, "C-c", "C-p") // jump back to "** Second" (line 2)
	oLine2, _ := oBuf.OffsetToLineCol(oBuf.Point())
	if oLine2 != 2 {
		t.Fatalf("after C-c C-p line = %d, want 2", oLine2)
	}
}

func TestEditorMultiWindowIndependentHighlighting(t *testing.T) {
	goSrc := "package main\nfunc main() {\n\treturn\n}\n"
	app := newTestEditorApp(t, "main.go", goSrc)
	sess := app.Session()

	// Split right and open a text-mode buffer containing an unclosed "/*" in the right pane.
	sendKeys(app, "C-x", "3", "C-x", "o")
	sendKeys(app, "M-:")
	sendText(app, `(editor-new-buffer! "notes.txt" "/* unclosed comment marker\nsecond line\n") (editor-init-mode!)`+"\r")
	if sess.ActiveBuffer().Name() != "notes.txt" || sess.ModeName() != "Text" {
		t.Fatalf("expected active notes.txt in Text mode, got name=%q mode=%q", sess.ActiveBuffer().Name(), sess.ModeName())
	}

	// Render while notes.txt (text-mode) is active: left pane (main.go) MUST keep Go highlighting!
	sess.Render()
	wins := sess.Windows()
	if len(wins) != 2 {
		t.Fatalf("expected 2 split windows, got %d", len(wins))
	}
	leftWin, rightWin := wins[0], wins[1]
	leftGW := leftWin.GutterWidth(false)
	rightGW := rightWin.GutterWidth(false)

	// Check 'f' of "func" on row 1 in left pane (main.go): must be Dracula Pink + Bold.
	funcCell := sess.Screen().CellAt(leftWin.X+leftGW, 1)
	if funcCell.Rune != 'f' || funcCell.FG != editor.DraculaTheme.Pink || funcCell.Attr != editor.AttrBold {
		t.Fatalf("left Go pane lost syntax highlight when Text pane active: got %+v", funcCell)
	}
	// Check '/' of "/*" on row 0 in right pane (notes.txt): must be plain default FG, NOT comment italic.
	txtCell := sess.Screen().CellAt(rightWin.X+rightGW, 0)
	if txtCell.Rune != '/' || txtCell.FG != editor.DraculaTheme.FG || txtCell.Attr != editor.AttrNone {
		t.Fatalf("right Text pane got unexpected highlight: got %+v", txtCell)
	}

	// Now switch focus back to left pane (main.go) and render:
	// notes.txt's "/*" must NOT corrupt main.go's stateful SyntaxHighlighter!
	sendKeys(app, "C-x", "o")
	if sess.ActiveBuffer().Name() != "main.go" || sess.ModeName() != "Go" {
		t.Fatalf("expected active main.go in Go mode, got name=%q mode=%q", sess.ActiveBuffer().Name(), sess.ModeName())
	}
	sess.Render()
	funcCell2 := sess.Screen().CellAt(leftWin.X+leftGW, 1)
	if funcCell2.Rune != 'f' || funcCell2.FG != editor.DraculaTheme.Pink || funcCell2.Attr != editor.AttrBold {
		t.Fatalf("left Go pane corrupted by inactive pane's '/*': got %+v", funcCell2)
	}
	txtCell2 := sess.Screen().CellAt(rightWin.X+rightGW, 0)
	if txtCell2.Rune != '/' || txtCell2.FG != editor.DraculaTheme.FG || txtCell2.Attr != editor.AttrNone {
		t.Fatalf("right Text pane highlighted with Go mode when Go pane active: got %+v", txtCell2)
	}

	// Verify killing a buffer cleans up its highlighter, fileStamp, and eshell session state.
	notesBuf := sess.FindBuffer("notes.txt")
	if notesBuf == nil {
		t.Fatal("expected notes.txt buffer to exist")
	}
	sendKeys(app, "M-:")
	sendText(app, `(editor-kill-buffer! "notes.txt")`+"\r")
	if _, ok := app.highlighters[notesBuf]; ok {
		t.Fatal("expected killed buffer removed from app.highlighters")
	}
	if _, ok := app.fileStamps[notesBuf]; ok {
		t.Fatal("expected killed buffer removed from app.fileStamps")
	}
}

func TestEditorMarkWordRepeatExtend(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "alpha beta gamma delta")
	sess := app.Session()
	buf := sess.ActiveBuffer()
	buf.SetPoint(0)

	sendKeys(app, "M-e")
	if buf.Point() != 0 || buf.RegionText() != "alpha" {
		t.Fatalf("after 1st M-e: point=%d region=%q, want 0 %q", buf.Point(), buf.RegionText(), "alpha")
	}
	sendKeys(app, "M-e")
	if buf.Point() != 0 || buf.RegionText() != "alpha beta" {
		t.Fatalf("after 2nd M-e: point=%d region=%q, want 0 %q", buf.Point(), buf.RegionText(), "alpha beta")
	}
	sendKeys(app, "M-e")
	if buf.Point() != 0 || buf.RegionText() != "alpha beta gamma" {
		t.Fatalf("after 3rd M-e: point=%d region=%q, want 0 %q", buf.Point(), buf.RegionText(), "alpha beta gamma")
	}

	// M-- M-e shrinks back one word from the active mark.
	sendKeys(app, "M--", "M-e")
	if buf.Point() != 0 || buf.RegionText() != "alpha beta " {
		t.Fatalf("after M-- M-e: point=%d region=%q, want 0 %q", buf.Point(), buf.RegionText(), "alpha beta ")
	}

	// C-u 2 M-e extends two more words forward from the active mark.
	sendKeys(app, "C-u", "2", "M-e")
	if buf.Point() != 0 || buf.RegionText() != "alpha beta gamma delta" {
		t.Fatalf("after C-u 2 M-e: point=%d region=%q, want 0 %q", buf.Point(), buf.RegionText(), "alpha beta gamma delta")
	}

	// M-w copies the extended region to the kill ring.
	sendKeys(app, "M-w")
	if len(app.killRing) == 0 || app.killRing[len(app.killRing)-1] != "alpha beta gamma delta" {
		t.Fatalf("kill ring top after M-w = %v, want %q", app.killRing, "alpha beta gamma delta")
	}
}

func TestEditorDefaultCCWWindowBindings(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "hello\nworld\n")
	sess := app.Session()

	if len(sess.Windows()) != 1 {
		t.Fatalf("initial window count = %d, want 1", len(sess.Windows()))
	}

	// Default C-c w v splits right (2 windows) without any manual global-set-key!.
	sendKeys(app, "C-c", "w", "v")
	if len(sess.Windows()) != 2 {
		t.Fatalf("after C-c w v window count = %d, want 2", len(sess.Windows()))
	}
	w0 := sess.ActiveWindow()
	w1Before := sess.Windows()[1].Width

	// C-c w t splits below (3 windows).
	sendKeys(app, "C-c", "w", "t")
	if len(sess.Windows()) != 3 {
		t.Fatalf("after C-c w t window count = %d, want 3", len(sess.Windows()))
	}

	// C-c w o switches active window.
	sendKeys(app, "C-c", "w", "o")
	if sess.ActiveWindow() == w0 {
		t.Fatal("expected C-c w o to switch to another window")
	}

	// C-c w + / C-c w - resize the split.
	sendKeys(app, "C-c", "w", "+")
	sendKeys(app, "C-c", "w", "-")
	_ = w1Before

	// C-c w x deletes active window (back to 2).
	sendKeys(app, "C-c", "w", "x")
	if len(sess.Windows()) != 2 {
		t.Fatalf("after C-c w x window count = %d, want 2", len(sess.Windows()))
	}

	// C-c w f deletes other windows (back to 1).
	sendKeys(app, "C-c", "w", "f")
	if len(sess.Windows()) != 1 {
		t.Fatalf("after C-c w f window count = %d, want 1", len(sess.Windows()))
	}
}

func TestMinibufferCursorNavigationAndEditing(t *testing.T) {
	app, err := NewEditorApp(100, 30, editor.NewBuffer("*scratch*", ""))
	if err != nil {
		t.Fatalf("NewEditorApp failed: %v", err)
	}
	sess := app.Session()

	// 1. Simple minibuffer (C-x c starts with "go test ./...").
	sendKeys(app, "C-x", "c")
	mb := sess.Minibuffer()
	if !mb.Active || mb.Input != "go test ./..." || mb.Cursor != len(mb.Input) {
		t.Fatalf("unexpected initial compile minibuffer: active=%v input=%q cursor=%d", mb.Active, mb.Input, mb.Cursor)
	}

	// C-a / HOME moves to 0; C-e / END moves to end.
	sendKeys(app, "C-a")
	if mb.Cursor != 0 {
		t.Fatalf("after C-a cursor=%d, want 0", mb.Cursor)
	}
	sendKeys(app, "END")
	if mb.Cursor != len(mb.Input) {
		t.Fatalf("after END cursor=%d, want %d", mb.Cursor, len(mb.Input))
	}
	sendKeys(app, "HOME")
	if mb.Cursor != 0 {
		t.Fatalf("after HOME cursor=%d, want 0", mb.Cursor)
	}

	// C-f / RIGHT / C-b / LEFT move by character and insert happens at cursor.
	sendKeys(app, "C-f", "C-f", "RIGHT", "C-b")
	if mb.Cursor != 2 {
		t.Fatalf("after C-f C-f RIGHT C-b cursor=%d, want 2", mb.Cursor)
	}
	sendText(app, " -v")
	if mb.Input != "go -v test ./..." {
		t.Fatalf("after mid-line insert input=%q, want %q", mb.Input, "go -v test ./...")
	}

	// Word navigation: M-b / M-f / C-LEFT / C-RIGHT / M-LEFT / M-RIGHT.
	sendKeys(app, "C-a", "M-f", "M-f")
	if mb.Input[:mb.Cursor] != "go -v" {
		t.Fatalf("after M-f x2 before=%q, want %q", mb.Input[:mb.Cursor], "go -v")
	}
	sendKeys(app, "C-RIGHT")
	if mb.Input[:mb.Cursor] != "go -v test" {
		t.Fatalf("after C-RIGHT before=%q, want %q", mb.Input[:mb.Cursor], "go -v test")
	}
	sendKeys(app, "M-LEFT")
	if mb.Input[:mb.Cursor] != "go -v " {
		t.Fatalf("after M-LEFT before=%q, want %q", mb.Input[:mb.Cursor], "go -v ")
	}
	sendKeys(app, "M-b")
	if mb.Input[:mb.Cursor] != "go -" {
		t.Fatalf("after M-b before=%q, want %q", mb.Input[:mb.Cursor], "go -")
	}

	// Forward delete (C-d, DELETE, DC) and backward delete (DEL).
	sendKeys(app, "C-d", "DELETE")
	if mb.Input != "go -test ./..." {
		t.Fatalf("after C-d DELETE input=%q, want %q", mb.Input, "go -test ./...")
	}
	sendKeys(app, "DEL")
	if mb.Input != "go test ./..." {
		t.Fatalf("after DEL input=%q, want %q", mb.Input, "go test ./...")
	}
	sendText(app, "X")
	sendKeys(app, "C-b", "DC")
	if mb.Input != "go test ./..." {
		t.Fatalf("after C-b DC input=%q, want %q", mb.Input, "go test ./...")
	}

	// Kill-line in middle kills to end; kill-line at end clears entire input.
	sendKeys(app, "C-a", "M-f", "C-k")
	if mb.Input != "go" {
		t.Fatalf("after mid-line C-k input=%q, want %q", mb.Input, "go")
	}
	sendKeys(app, "C-k")
	if mb.Input != "" {
		t.Fatalf("after end-of-line C-k input=%q, want empty", mb.Input)
	}

	// M-DEL / M-d / C-u and UTF-8 rune-safe cursor motion.
	sendText(app, "alpha beta gamma")
	sendKeys(app, "M-DEL")
	if mb.Input != "alpha beta " {
		t.Fatalf("after M-DEL input=%q, want %q", mb.Input, "alpha beta ")
	}
	sendKeys(app, "C-a", "M-d")
	if mb.Input != " beta " {
		t.Fatalf("after M-d input=%q, want %q", mb.Input, " beta ")
	}
	sendKeys(app, "C-e", "C-b", "C-b", "C-u")
	if mb.Input != "a " {
		t.Fatalf("after C-u input=%q, want %q", mb.Input, "a ")
	}
	sendKeys(app, "C-k")
	sendText(app, "你a好")
	sendKeys(app, "LEFT", "LEFT")
	sendText(app, "X")
	if mb.Input != "你Xa好" {
		t.Fatalf("after UTF-8 LEFT/insert input=%q, want %q", mb.Input, "你Xa好")
	}
	sendKeys(app, "C-g")

	// 2. Ido minibuffer (M-x): inline cursor nav works while LEFT/RIGHT still cycle candidates.
	sendKeys(app, "M-x")
	sendText(app, "scheme-types")
	sendKeys(app, "M-b")
	if mb.Input[:mb.Cursor] != "scheme-" {
		t.Fatalf("ido after M-b before=%q, want %q", mb.Input[:mb.Cursor], "scheme-")
	}
	sendText(app, "check-")
	if mb.Input != "scheme-check-types" {
		t.Fatalf("ido after mid-line insert input=%q, want %q", mb.Input, "scheme-check-types")
	}
	sendKeys(app, "C-a", "C-f", "C-f")
	if mb.Cursor != 2 {
		t.Fatalf("ido after C-a C-f C-f cursor=%d, want 2", mb.Cursor)
	}
	sendKeys(app, "C-e", "C-b")
	if mb.Cursor != len(mb.Input)-1 {
		t.Fatalf("ido after C-e C-b cursor=%d, want %d", mb.Cursor, len(mb.Input)-1)
	}
	sendKeys(app, "C-d")
	if mb.Input != "scheme-check-type" {
		t.Fatalf("ido after C-d input=%q, want %q", mb.Input, "scheme-check-type")
	}
	sendKeys(app, "C-u")
	if mb.Input != "" {
		t.Fatalf("ido after C-u input=%q, want empty", mb.Input)
	}
	// Verify LEFT/RIGHT still cycle candidates in ido.
	if len(mb.Candidates) >= 2 {
		before := mb.ActiveCandidate
		sendKeys(app, "RIGHT")
		if mb.ActiveCandidate == before {
			t.Fatalf("expected RIGHT to advance ido candidate from %d", before)
		}
		sendKeys(app, "LEFT")
		if mb.ActiveCandidate != before {
			t.Fatalf("expected LEFT to return ido candidate to %d, got %d", before, mb.ActiveCandidate)
		}
	}
	sendKeys(app, "C-g")
}

func TestEditorBidirectionalClipboardSync(t *testing.T) {
	sysClip := "external-init"
	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	opts.OnClipboardSet = func(text string) { sysClip = text }
	opts.OnClipboardGet = func() (string, error) { return sysClip, nil }

	buf := editor.NewBuffer("clip.scm", "(define a 1)\n(define b 2)\n")
	app, err := NewEditorAppWithOptions(80, 24, buf, opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	defer app.Close()
	sess := app.Session()

	// 1. C-y (yank) imports external clipboard into kill-ring and inserts it.
	sendKeys(app, "C-y")
	if !strings.HasPrefix(buf.Text(), "external-init") {
		t.Fatalf("after initial C-y buf=%q", buf.Text())
	}

	// Repeating C-y when external clipboard hasn't changed does not duplicate kill-ring entries.
	sendKeys(app, "C-y")
	if len(app.killRing) != 1 || app.killRing[0] != "external-init" {
		t.Fatalf("unexpected killRing after repeated C-y: %+v", app.killRing)
	}

	// 2. Internal kill (C-k) pushes to kill-ring and updates system clipboard.
	sendKeys(app, "C-k")
	if sysClip != "(define a 1)" {
		t.Fatalf("sysClip after C-k = %q, want %q", sysClip, "(define a 1)")
	}

	// 3. External clipboard changes back to earlier text -> C-y detects change and imports it,
	//    and M-y (yank-pop) cycles back to the prior internal kill.
	sysClip = "external-init"
	sendKeys(app, "C-y")
	if !strings.Contains(buf.Text(), "external-initexternal-init") {
		t.Fatalf("after external C-y buf=%q", buf.Text())
	}
	sendKeys(app, "M-y")
	if !strings.Contains(buf.Text(), "(define a 1)") {
		t.Fatalf("after M-y buf=%q, want previous kill restored", buf.Text())
	}

	// 4. GUI RecordClipboardCopy (Cmd+C) updates both kill-ring and system clipboard.
	app.RecordClipboardCopy("gui-copied")
	if sysClip != "gui-copied" || app.killRing[len(app.killRing)-1] != "gui-copied" {
		t.Fatalf("RecordClipboardCopy did not sync both: sys=%q ring=%+v", sysClip, app.killRing)
	}

	// 5. Mouse drag selection (Session.OnClipboard) updates both EditorApp.killRing and system clipboard.
	sess.HandleKey(editor.KeyEvent{
		Key:   "MOUSE",
		Mouse: &editor.MouseEvent{Button: 0, Col: 0, Row: 1, Press: true},
	})
	sess.HandleKey(editor.KeyEvent{
		Key:   "MOUSE",
		Mouse: &editor.MouseEvent{Button: 0, Col: 7, Row: 1, Drag: true},
	})
	sess.HandleKey(editor.KeyEvent{
		Key:   "MOUSE",
		Mouse: &editor.MouseEvent{Button: 0, Col: 7, Row: 1, Release: true},
	})
	if sysClip == "gui-copied" || sysClip == "" || app.killRing[len(app.killRing)-1] != sysClip {
		t.Fatalf("mouse selection did not sync killRing and sysClip: sys=%q ring=%+v", sysClip, app.killRing)
	}

	// 6. PASTE event inserts verbatim without auto-pair / auto-indent corruption.
	buf.Delete(0, buf.Len())
	buf.SetPoint(0)
	if !sess.HandleKey(editor.KeyEvent{Key: "PASTE", Paste: "(let ((x 1))\r\n  x)"}) {
		t.Fatal("expected PASTE event to be handled")
	}
	if buf.Text() != "(let ((x 1))\n  x)" {
		t.Fatalf("PASTE corrupted text: %q", buf.Text())
	}

	// 7. C-y in simple minibuffer syncs from system clipboard and flattens newlines.
	sysClip = "goto\n42"
	sendKeys(app, "M-g", "M-g")
	sendKeys(app, "C-y")
	if got := sess.Minibuffer().Input; got != "goto 42" {
		t.Fatalf("minibuffer C-y input = %q, want %q", got, "goto 42")
	}
	sendKeys(app, "C-g")
}

func TestEshellToggleCenteredFloatWindow(t *testing.T) {
	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	mainBuf := editor.NewBuffer("work.scm", "(define x 10)\n")
	app, err := NewEditorAppWithOptions(100, 30, mainBuf, opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	defer app.Close()
	sess := app.Session()

	// C-c o opens *eshell* in a centered floating window without splitting tiled windows.
	sendKeys(app, "C-c", "o")
	if !sess.FloatBufferVisible() {
		t.Fatal("expected C-c o to open floating *eshell* window")
	}
	if sess.ActiveBuffer().Name() != "*eshell*" || sess.ModeName() != "Eshell" {
		t.Fatalf("active buffer=%q mode=%q, want *eshell* / Eshell", sess.ActiveBuffer().Name(), sess.ModeName())
	}
	if len(sess.Windows()) != 1 || sess.Windows()[0].Buffer != mainBuf {
		t.Fatalf("expected underlying tiled window to stay on work.scm")
	}

	x, y, w, h := sess.FloatBufferRect()
	if x <= 0 || y <= 0 || w < 40 || h < 10 {
		t.Fatalf("unexpected float rect: (%d,%d %dx%d)", x, y, w, h)
	}

	// Execute a command inside the floating eshell, then hide with C-c o.
	sendText(app, "(+ 1 2)\r")
	if !strings.Contains(sess.ActiveBuffer().Text(), "3") {
		t.Fatalf("expected Scheme eval output in floating eshell: %q", sess.ActiveBuffer().Text())
	}
	sendKeys(app, "C-c", "o")
	if sess.FloatBufferVisible() {
		t.Fatal("expected second C-c o to hide floating *eshell*")
	}
	if sess.ActiveBuffer() != mainBuf {
		t.Fatalf("after hide ActiveBuffer=%q, want work.scm", sess.ActiveBuffer().Name())
	}

	// Re-open with M-` and verify session output was preserved; hide with C-c C-q.
	sendKeys(app, "M-`")
	if !sess.FloatBufferVisible() || !strings.Contains(sess.ActiveBuffer().Text(), "3") {
		t.Fatalf("expected M-` to reopen preserved *eshell* float")
	}
	sendKeys(app, "C-c", "C-q")
	if sess.FloatBufferVisible() || sess.ActiveBuffer() != mainBuf {
		t.Fatalf("expected C-c C-q to hide float back to work.scm")
	}

	// Re-open and run exit -> kills *eshell* and closes float.
	sendKeys(app, "C-c", "o")
	sendText(app, "exit\r")
	if sess.FloatBufferVisible() || sess.FindBuffer("*eshell*") != nil || sess.ActiveBuffer() != mainBuf {
		t.Fatalf("expected exit to kill *eshell* and close float, visible=%v active=%q", sess.FloatBufferVisible(), sess.ActiveBuffer().Name())
	}
}

func TestConsultLine(t *testing.T) {
	app := newTestEditorApp(t, "notes.txt", "first line\n\nsecond target\nthird alpha\nfourth beta\n")
	defer app.Close()
	sess := app.Session()
	buf := sess.ActiveBuffer()

	sendKeys(app, "C-c", "s")
	if !sess.Minibuffer().Active || !sess.Minibuffer().PopupOpen {
		t.Fatalf("expected C-c s to open minibuffer with popup, active=%v popup=%v",
			sess.Minibuffer().Active, sess.Minibuffer().PopupOpen)
	}

	sendText(app, "alpha")
	sendKeys(app, "RET")

	if sess.Minibuffer().Active {
		t.Fatalf("expected RET to close minibuffer")
	}
	line, _ := buf.OffsetToLineCol(buf.Point())
	if line != 3 {
		t.Fatalf("expected jump to line 3 (0-based), got %d", line)
	}
}

func TestDiredSpaceFloatingPreview(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "alpha-dir")
	if err := os.Mkdir(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	scmPath := filepath.Join(dir, "demo.scm")
	if err := os.WriteFile(scmPath, []byte("(define (sq x) (* x x))\n(sq 7)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	binPath := filepath.Join(dir, "blob.bin")
	if err := os.WriteFile(binPath, []byte{0x00, 0x01, 0x02, 0x7f}, 0o644); err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(dir, "pic.png")
	if err := os.WriteFile(imgPath, []byte("not-decoded-here"), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(100, 30, editor.NewBuffer("*scratch*", ""), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	defer app.Close()
	sess := app.Session()

	// Open dired on dir.
	sendKeys(app, "C-x", "d")
	sendKeys(app, "C-a", "C-k")
	sendText(app, dir+"\r")
	if sess.ActiveBuffer().Name() != "*dired*" {
		t.Fatalf("expected *dired*, got %q", sess.ActiveBuffer().Name())
	}

	// Move down to alpha-dir (skipping "..") and press Space -> directory float preview.
	sendKeys(app, "n")
	sendKeys(app, " ")
	if !sess.FloatVisible() {
		t.Fatal("expected Space on directory to open float preview")
	}
	fw := sess.GetFloat()
	if fw.Anchor != editor.FloatAnchorCenter || !strings.Contains(fw.Title, "alpha-dir/") {
		t.Fatalf("unexpected dir float: anchor=%v title=%q", fw.Anchor, fw.Title)
	}

	// Live preview next entry: n moves to blob.bin -> binary preview.
	sendKeys(app, "n")
	fw = sess.GetFloat()
	if fw == nil || !strings.Contains(strings.Join(fw.Lines, "\n"), "[Binary file: blob.bin]") {
		t.Fatalf("expected binary preview for blob.bin, got %+v", fw)
	}

	// Live preview next entry: n moves to demo.scm -> text preview with syntax spans.
	sendKeys(app, "n")
	fw = sess.GetFloat()
	if fw == nil || len(fw.Lines) < 2 || len(fw.LineSpans) == 0 || len(fw.LineSpans[0]) == 0 {
		t.Fatalf("expected syntax-highlighted text preview for demo.scm, got %+v", fw)
	}
	if !strings.Contains(fw.Lines[0], "(define (sq x)") {
		t.Fatalf("unexpected demo.scm preview line 0: %q", fw.Lines[0])
	}

	// Live preview next entry: n moves to pic.png -> image float preview.
	sendKeys(app, "n")
	fw = sess.GetFloat()
	if fw == nil || fw.ImagePath != imgPath {
		t.Fatalf("expected image preview for %q, got %+v", imgPath, fw)
	}

	// Space again closes the preview without quitting *dired*.
	sendKeys(app, " ")
	if sess.FloatVisible() || sess.ActiveBuffer().Name() != "*dired*" {
		t.Fatalf("expected Space to close preview and stay in *dired*")
	}

	// Re-open on demo.scm and press RET -> closes preview and opens demo.scm.
	sendKeys(app, "p", " ")
	if !sess.FloatVisible() {
		t.Fatal("expected preview open on demo.scm")
	}
	sendKeys(app, "RET")
	if sess.FloatVisible() || sess.ActiveBuffer().Path() != scmPath {
		t.Fatalf("expected RET to close preview and open %q, visible=%v path=%q", scmPath, sess.FloatVisible(), sess.ActiveBuffer().Path())
	}

	// Verify C-x d uses ido directory completion (lists subdirs, fuzzy-matches subdir, RET opens).
	sendKeys(app, "C-x", "d", "C-k")
	sendText(app, dir+"/")
	mb := sess.Minibuffer()
	if !mb.Active || len(mb.Candidates) != 1 || mb.Candidates[0] != "alpha-dir/" {
		t.Fatalf("expected ido candidates to show only subdir alpha-dir/, active=%v cands=%v", mb.Active, mb.Candidates)
	}
	sendText(app, "alp\r")
	if sess.ActiveBuffer().Name() != "*dired*" || !strings.Contains(sess.ActiveBuffer().Text(), "alpha-dir") {
		t.Fatalf("expected ido dired to open alpha-dir, buf=%q text=%q", sess.ActiveBuffer().Name(), sess.ActiveBuffer().Text())
	}
}

func TestCursorTrailPrimitivesAndInitSaveHook(t *testing.T) {
	dir := t.TempDir()
	initPath := filepath.Join(dir, "init.scm")
	if err := os.WriteFile(initPath, []byte("(editor-set-tab-width! 8)\n(editor-set-cursor-trail-ms! 650)\n(editor-set-cursor-trail-threshold! 2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := newTestEditorApp(t, "", "")
	defer app.Close()
	if err := app.OpenFile(initPath); err != nil {
		t.Fatalf("OpenFile(%s): %v", initPath, err)
	}
	if err := app.LoadInitFile(initPath); err != nil {
		t.Fatalf("LoadInitFile(%s): %v", initPath, err)
	}

	sess := app.Session()
	if sess.TabWidth != 8 {
		t.Fatalf("expected TabWidth=8, got %d", sess.TabWidth)
	}
	if sess.CursorTrailMs != 650 || sess.CursorTrailThreshold != 2 {
		t.Fatalf("expected CursorTrailMs=650 Threshold=2, got (%d, %d)", sess.CursorTrailMs, sess.CursorTrailThreshold)
	}

	// Saving init.scm should NOT trigger Typed Scheme error on editor-* primitives.
	sendKeys(app, "C-x", "C-s")
	if strings.Contains(sess.Message(), "Type error") {
		t.Fatalf("saving init.scm should skip type-check, got message: %q", sess.Message())
	}
}

func TestEvalLastSexpLargeFileNoStepBudgetError(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 200; i++ {
		sb.WriteString(";; filler comment line for testing sexp extraction past 6000 bytes\n")
	}
	sb.WriteString("(+ 40 2)")
	app := newTestEditorApp(t, "large.scm", sb.String())
	defer app.Close()
	sess := app.Session()
	buf := sess.ActiveBuffer()
	buf.SetPoint(buf.Len())

	sendKeys(app, "C-x", "C-e")
	if sess.Message() != "=> 42" {
		t.Fatalf("expected C-x C-e in large scheme file to yield \"=> 42\", got %q", sess.Message())
	}
}

func TestBlankScratchAndMessagesBuffer(t *testing.T) {
	if !strings.HasPrefix(DefaultScratchContent, ";; *scratch*") || strings.Contains(DefaultScratchContent, "(define") {
		t.Fatalf("expected DefaultScratchContent to contain only header comments, got %q", DefaultScratchContent)
	}
	app := newTestEditorApp(t, "*scratch*", DefaultScratchContent)
	defer app.Close()
	sess := app.Session()

	sess.SetMessage("first diagnostic line")
	sess.SetMessage("C-x-") // incomplete prefix should not pollute *Messages*
	sess.SetMessage("Error: something went wrong")

	// C-h e opens *Messages* read-only in messages-mode with logged messages.
	sendKeys(app, "C-h", "e")
	buf := sess.ActiveBuffer()
	if buf.Name() != "*Messages*" {
		t.Fatalf("expected C-h e to open *Messages*, got %q", buf.Name())
	}
	if !buf.ReadOnly() || sess.ModeName() != "Messages" {
		t.Fatalf("expected read-only Messages mode, ro=%v mode=%q", buf.ReadOnly(), sess.ModeName())
	}
	text := buf.Text()
	if !strings.Contains(text, "first diagnostic line") || !strings.Contains(text, "Error: something went wrong") {
		t.Fatalf("expected logged messages in *Messages*, got %q", text)
	}
	if strings.Contains(text, "C-x-") {
		t.Fatalf("did not expect prefix echo C-x- in *Messages*, got %q", text)
	}

	// q in messages-mode returns to *scratch*.
	sendKeys(app, "q")
	if sess.ActiveBuffer().Name() != "*scratch*" {
		t.Fatalf("expected q in *Messages* to return to *scratch*, got %q", sess.ActiveBuffer().Name())
	}

	// C-x b includes *Messages* and opens it when selected.
	sendKeys(app, "C-x", "b")
	sendText(app, "*Messages*")
	sendKeys(app, "RET")
	if sess.ActiveBuffer().Name() != "*Messages*" {
		t.Fatalf("expected C-x b *Messages* to open *Messages*, got %q", sess.ActiveBuffer().Name())
	}
}

func TestMinibufferAutoPairGlobal(t *testing.T) {
	app := newTestEditorApp(t, "notes.txt", "")
	defer app.Close()
	sess := app.Session()

	// 1. Simple minibuffer (M-:): (), [], {}, "" auto-pair, skip over closing, and backspace empty pair.
	sendKeys(app, "M-:")
	sendText(app, "([{\"")
	mb := sess.Minibuffer()
	if mb.Input != `([{""}])` || mb.Cursor != 4 {
		t.Fatalf("expected nested auto-pair '([{\"\"'}])' cursor=4, got (%q, %d)", mb.Input, mb.Cursor)
	}
	sendKeys(app, "BACKSPACE")
	if mb.Input != `([{}])` || mb.Cursor != 3 {
		t.Fatalf("expected backspace on empty \"\" to delete pair -> '([{}])' cursor=3, got (%q, %d)", mb.Input, mb.Cursor)
	}
	sendText(app, "}])")
	if mb.Input != `([{}])` || mb.Cursor != 6 {
		t.Fatalf("expected closing delimiter skips -> '([{}])' cursor=6, got (%q, %d)", mb.Input, mb.Cursor)
	}
	sendKeys(app, "C-g")

	// 2. ido minibuffer (M-x): also auto-pairs and skips/backspaces consistently.
	sendKeys(app, "M-x")
	sendText(app, "(")
	if mb.Input != "()" || mb.Cursor != 1 {
		t.Fatalf("expected ido minibuffer auto-pair '()' cursor=1, got (%q, %d)", mb.Input, mb.Cursor)
	}
	sendKeys(app, "BACKSPACE")
	if mb.Input != "" || mb.Cursor != 0 {
		t.Fatalf("expected backspace in ido minibuffer to delete '()' -> '' cursor=0, got (%q, %d)", mb.Input, mb.Cursor)
	}
	sendKeys(app, "C-g")
}

func TestVisualLineNavigationAndVisualLineMode(t *testing.T) {
	app := newTestEditorApp(t, "wrap.txt", "alpha beta gamma delta\nend\n")
	defer app.Close()
	sess := app.Session()
	buf := sess.ActiveBuffer()
	sess.Resize(16, 10)
	sess.SetShowLineNumbers(false)

	// Move to col 2 ("p" in alpha) and press C-n -> moves to second visual row, NOT "end".
	buf.SetPoint(2)
	sendKeys(app, "C-n")
	line, _ := buf.OffsetToLineCol(buf.Point())
	if line != 0 || buf.Point() <= 10 {
		t.Fatalf("expected C-n to move within wrapped logical line 0, got line=%d point=%d", line, buf.Point())
	}

	// Default C-a goes to logical start (0); enabling visual-line-mode makes C-a stay on visual row start.
	sendKeys(app, "C-a")
	if buf.Point() != 0 {
		t.Fatalf("expected default C-a to jump to logical line start 0, got %d", buf.Point())
	}
	sendKeys(app, "C-n")
	visRowStart := func() int {
		sendKeys(app, "M-x")
		sendText(app, "visual-line-mode\r")
		sendKeys(app, "C-a")
		return buf.Point()
	}()
	if visRowStart == 0 {
		t.Fatalf("expected C-a in visual-line-mode to stay on visual row start > 0, got 0")
	}
}

func TestPopupShellDefaultBindingAndCJPrefixAlias(t *testing.T) {
	app := newTestEditorApp(t, "notes.txt", "alpha\nbeta\n")
	defer app.Close()

	// Verify C-c o resolves strictly to eshell-toggle (without conflicting core.scm binding).
	sendKeys(app, "M-:")
	sendText(app, `(eq? (lookup-key-sequence '("C-c" "o")) 'eshell-toggle)`+"\r")
	if app.Session().Message() != "=> #t" {
		t.Fatalf("expected C-c o to resolve to eshell-toggle, got %q", app.Session().Message())
	}

	// Alias C-j -> C-x prefix subtree via init.scm pattern and verify C-j 2 splits windows.
	dir := t.TempDir()
	initPath := filepath.Join(dir, "init.scm")
	src := "(cx-set-key! \"C-q\" 'quit-editor)\n" +
		"(let ((cx-map (alist-get editor-global-keymap \"C-x\")))\n" +
		"  (if cx-map (set! editor-global-keymap (alist-set! editor-global-keymap \"C-j\" cx-map)) #f))\n"
	if err := os.WriteFile(initPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.LoadInitFile(initPath); err != nil {
		t.Fatalf("LoadInitFile: %v", err)
	}
	sendKeys(app, "C-j", "2")
	if len(app.Session().Windows()) != 2 {
		t.Fatalf("expected C-j 2 alias to split window, got %d windows", len(app.Session().Windows()))
	}
}

func TestFontSizePrimitivesClampingAndCallback(t *testing.T) {
	app := newTestEditorApp(t, "notes.txt", "")
	defer app.Close()
	sess := app.Session()

	if sess.FontSize != 0 {
		t.Fatalf("expected unset FontSize=0 by default, got %d", sess.FontSize)
	}

	var gotCB []int
	sess.OnFontSize = func(pt int) {
		gotCB = append(gotCB, pt)
	}

	sendKeys(app, "M-:")
	sendText(app, `(editor-set-font-size! 32)`+"\r")
	if sess.FontSize != 32 {
		t.Fatalf("expected FontSize=32, got %d (msg=%q)", sess.FontSize, sess.Message())
	}

	// Clamping to [8, 42] and reset (<=0 -> 0)
	sendKeys(app, "M-:")
	sendText(app, `(editor-set-font-size! 3)`+"\r")
	if sess.FontSize != editor.MinFontSize {
		t.Fatalf("expected clamped MinFontSize=%d, got %d", editor.MinFontSize, sess.FontSize)
	}

	sendKeys(app, "M-:")
	sendText(app, `(editor-set-font-size! 99)`+"\r")
	if sess.FontSize != editor.MaxFontSize {
		t.Fatalf("expected clamped MaxFontSize=%d, got %d", editor.MaxFontSize, sess.FontSize)
	}

	sendKeys(app, "M-:")
	sendText(app, `(list (editor-font-size) (begin (editor-set-font-size! 0) (editor-font-size)))`+"\r")
	if sess.Message() != "=> (listof 42 0)" {
		t.Fatalf("expected (listof 42 0), got %q", sess.Message())
	}

	wantCB := []int{32, 8, 42, 0}
	if len(gotCB) != len(wantCB) {
		t.Fatalf("callback history=%v, want %v", gotCB, wantCB)
	}
	for i := range wantCB {
		if gotCB[i] != wantCB[i] {
			t.Fatalf("callback[%d]=%d, want %d (all=%v)", i, gotCB[i], wantCB[i], gotCB)
		}
	}
}

func TestCJPrefixEvalLastSexpSchemeEvalBufferGotoErrorAndMessagesCopy(t *testing.T) {
	app := newTestEditorApp(t, "work.scm", "(define x 40)\n(+ x 2)\n")
	defer app.Close()
	sess := app.Session()

	// Alias C-j -> C-x across global and mode keymaps.
	dir := t.TempDir()
	initPath := filepath.Join(dir, "init.scm")
	src := "(let ((cx-map (alist-get editor-global-keymap \"C-x\")))\n" +
		"  (if cx-map (set! editor-global-keymap (alist-set! editor-global-keymap \"C-j\" cx-map)) #f))\n" +
		"(let loop ((rest editor-mode-keymaps))\n" +
		"  (if (null? rest) #t\n" +
		"      (let* ((entry (car rest)) (km (cdr entry)) (mcx (alist-get km \"C-x\")))\n" +
		"        (if mcx (set-cdr! entry (alist-set! km \"C-j\" mcx)) #f)\n" +
		"        (loop (cdr rest)))))\n"
	if err := os.WriteFile(initPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.LoadInitFile(initPath); err != nil {
		t.Fatalf("LoadInitFile: %v", err)
	}

	// 1. C-j C-e evaluates sexp before point in scheme-mode.
	buf := sess.ActiveBuffer()
	buf.SetPoint(buf.LineColToOffset(0, len("(define x 40)")))
	sendKeys(app, "C-j", "C-e")
	buf.SetPoint(buf.LineColToOffset(1, len("(+ x 2)")))
	sendKeys(app, "C-j", "C-e")
	if sess.Message() != "=> 42" {
		t.Fatalf("C-j C-e message = %q, want '=> 42'", sess.Message())
	}

	// 2. C-c C-e runs eval-buffer in scheme-mode.
	buf.SetReadOnly(false)
	buf.Delete(0, buf.Len())
	buf.Insert(0, "(define y 10)\n(* y 5)\n")
	sendKeys(app, "C-c", "C-e")
	if sess.Message() != "=> 50" {
		t.Fatalf("C-c C-e message = %q, want '=> 50'", sess.Message())
	}

	// 3. C-c g and M-g e jump to Typed Scheme error (scheme-goto-error).
	buf.Delete(0, buf.Len())
	buf.Insert(0, "(define a 1)\n(ann 42 String)\n")
	buf.SetPoint(0)
	sendKeys(app, "C-c", "C-t")
	if !strings.Contains(sess.Message(), "L2:") {
		t.Fatalf("expected C-c C-t error on L2, got %q", sess.Message())
	}
	sendKeys(app, "C-c", "g")
	if line := buf.OffsetToLine(buf.Point()); line != 1 {
		t.Fatalf("after C-c g line = %d, want 1", line)
	}
	buf.SetPoint(0)
	sendKeys(app, "M-g", "e")
	if line := buf.OffsetToLine(buf.Point()); line != 1 {
		t.Fatalf("after M-g e line = %d, want 1", line)
	}

	// 4. *Messages* buffer copy flow: C-h e, M-<, C-SPC, C-e, M-w copies line 0 without cursor jump.
	sess.SetMessage("first-unique-log")
	for i := 0; i < 20; i++ {
		sess.SetMessage("filler-line")
	}
	sendKeys(app, "C-h", "e")
	mbuf := sess.ActiveBuffer()
	if mbuf.Name() != "*Messages*" {
		t.Fatalf("expected *Messages*, got %q", mbuf.Name())
	}
	sendKeys(app, "M-<")
	// Search forward to "first-unique-log" if earlier messages exist, or put cursor on that line.
	targetOff := strings.Index(mbuf.Text(), "first-unique-log")
	if targetOff < 0 {
		t.Fatal("missing first-unique-log in *Messages*")
	}
	mbuf.SetPoint(targetOff)
	sendKeys(app, "C-SPC") // triggers SetMessage("Mark set")
	if !mbuf.MarkActive() || mbuf.Point() != targetOff {
		t.Fatalf("expected mark & point preserved at %d after C-SPC, point=%d markActive=%v", targetOff, mbuf.Point(), mbuf.MarkActive())
	}
	sendKeys(app, "C-e")
	sendKeys(app, "M-w") // copies selection and triggers SetMessage("Copied ...")
	if len(app.killRing) == 0 || app.killRing[len(app.killRing)-1] != "first-unique-log" {
		t.Fatalf("killRing top after M-w in *Messages* = %v, want %q", app.killRing, "first-unique-log")
	}
	if mbuf.Point() != targetOff+len("first-unique-log") {
		t.Fatalf("Point jumped after M-w in *Messages*: got %d, want %d", mbuf.Point(), targetOff+len("first-unique-log"))
	}
}

func TestApplyStartupDirectivesModeFuncallEval(t *testing.T) {
	app := newTestEditorApp(t, "notes.txt", "first ")
	defer app.Close()
	sess := app.Session()

	opts := DefaultEditorOptions()
	opts.InitialMode = "scheme"
	opts.Funcalls = []string{"end-of-buffer"}
	opts.EvalExprs = []string{`(editor-insert! "(+ 1 2)")`}
	if err := app.ApplyStartupDirectives(opts); err != nil {
		t.Fatalf("ApplyStartupDirectives failed: %v", err)
	}
	if sess.ModeName() != "Scheme" {
		t.Fatalf("ModeName after --mode scheme = %q, want Scheme", sess.ModeName())
	}
	if got := sess.ActiveBuffer().Text(); got != "first (+ 1 2)" {
		t.Fatalf("buffer text = %q, want %q", got, "first (+ 1 2)")
	}
}

func TestEshellAutoPairParenHighlightHistoryPopupAndMultiSession(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "")
	defer app.Close()
	sess := app.Session()

	sendKeys(app, "C-c", "e")
	buf := sess.ActiveBuffer()
	if buf.Name() != "*eshell*" || sess.ModeName() != "Eshell" {
		t.Fatalf("expected *eshell* in Eshell mode, got %q / %q", buf.Name(), sess.ModeName())
	}

	// 1. Auto-pair in eshell-mode: typing '(' inserts '()', DEL deletes both, and bracket highlight engages.
	sendText(app, "(")
	if !strings.HasSuffix(buf.Text(), "()") {
		t.Fatalf("expected auto-pair '()' in *eshell*, got %q", buf.Text())
	}
	if len(sess.ParenSpans()) == 0 {
		t.Fatalf("expected active paren highlight spans inside *eshell*")
	}
	sendKeys(app, "DEL")
	if !strings.HasSuffix(buf.Text(), " $ ") {
		t.Fatalf("expected paired DEL to remove '()' leaving prompt, got %q", buf.Text())
	}

	// Execute Scheme + shell commands so history has multiple entries.
	sendText(app, "(+ 10 32)\r")
	sendText(app, "pwd\r")
	sendText(app, "(+ 1 2)\r")

	// 2. C-t opens fuzzy history search popup ordered newest-first and inserts selected command at prompt.
	sendKeys(app, "C-t")
	mb := sess.Minibuffer()
	if !mb.Active || !mb.PopupOpen || len(mb.Candidates) < 3 {
		t.Fatalf("expected C-t to open eshell history popup, active=%v popup=%v cands=%v", mb.Active, mb.PopupOpen, mb.Candidates)
	}
	if mb.Candidates[0] != "(+ 1 2)" {
		t.Fatalf("expected newest history entry first, got %v", mb.Candidates)
	}
	sendText(app, "pwd")
	sendKeys(app, "RET")
	bottomLine, _ := buf.OffsetToLineCol(buf.Point())
	if !strings.HasSuffix(buf.Line(bottomLine), " $ pwd") {
		t.Fatalf("after C-t RET expected 'pwd' at prompt, got %q", buf.Line(bottomLine))
	}

	// 3. C-c e while already in *eshell* spawns a numbered *eshell*<2> session (eshell.el behavior).
	sendKeys(app, "C-c", "e")
	if sess.ActiveBuffer().Name() != "*eshell*<2>" || sess.ModeName() != "Eshell" {
		t.Fatalf("expected C-c e in *eshell* to open *eshell*<2>, got %q / %q", sess.ActiveBuffer().Name(), sess.ModeName())
	}
}

func TestEshellColorOutputAndPreserveANSI(t *testing.T) {
	app := newTestEditorApp(t, "", "")
	defer app.Close()
	sess := app.Session()

	// Open *eshell* via C-c e.
	sendKeys(app, "C-c", "e")
	buf := sess.ActiveBuffer()
	if buf == nil || buf.Name() != "*eshell*" {
		t.Fatalf("expected *eshell*, got %v", buf)
	}

	// 1. Inline Scheme output should carry green ANSI style without polluting plain text.
	sendChars(app, "(+ 2 3)")
	sendKeys(app, "RET")
	styles := buf.ANSIStyles()
	foundSchemeGreen := false
	for i := 0; i < buf.LineCount(); i++ {
		if buf.Line(i) == "5" && i < len(styles) && len(styles[i]) == 1 && styles[i][0].FG == editor.DraculaTheme.Green {
			foundSchemeGreen = true
			break
		}
	}
	if !foundSchemeGreen {
		t.Fatalf("expected green ANSI style on Scheme output '5', text=%q styles=%#v", buf.Text(), styles)
	}

	// 2. Builtin pwd output should carry bold cyan ANSI style.
	es := app.getOrCreateEshell(buf, "")
	cwd := es.Cwd()
	sendChars(app, "pwd")
	sendKeys(app, "RET")
	styles = buf.ANSIStyles()
	foundPwdCyan := false
	for i := 0; i < buf.LineCount(); i++ {
		if buf.Line(i) == cwd && i < len(styles) && len(styles[i]) == 1 &&
			styles[i][0].FG == editor.DraculaTheme.Cyan && styles[i][0].Attr&editor.AttrBold != 0 {
			foundPwdCyan = true
			break
		}
	}
	if !foundPwdCyan {
		t.Fatalf("expected bold cyan ANSI style on pwd %q, text=%q styles=%#v", cwd, buf.Text(), styles)
	}

	// 3. Multicolor ANSI output line starting with "Error:" must NOT be flattened to a single red span
	//    by fallback highlightBufferLine heuristics.
	errLineIdx := buf.LineCount()
	editor.AppendANSIOutput(buf, []byte("\n\x1b[31mError:\x1b[0m \x1b[36mdetail\x1b[0m\n"))
	if gotHL := app.highlightBufferLine(buf, errLineIdx, buf.Line(errLineIdx)); gotHL != nil {
		t.Fatalf("expected highlightBufferLine to preserve multi-color ANSI line %q, got override spans %#v", buf.Line(errLineIdx), gotHL)
	}

	// 4. Builtin clear must clear stale ANSIStyles.
	es.SetPromptOffset(buf.Len())
	sendChars(app, "clear")
	sendKeys(app, "RET")
	if len(buf.ANSIStyles()) != 0 {
		t.Fatalf("expected clear to remove stale ANSIStyles, got %#v", buf.ANSIStyles())
	}
}

func TestCtrlBackspaceBackwardKillWord(t *testing.T) {
	app := newTestEditorApp(t, "test.txt", "alpha beta gamma")
	defer app.Close()
	sess := app.Session()
	buf := sess.ActiveBuffer()

	// Normal buffer: C-DEL and C-BACKSPACE kill previous word and record into kill-ring.
	sendKeys(app, "END", "C-DEL")
	if buf.Text() != "alpha beta " {
		t.Fatalf("after C-DEL text = %q, want %q", buf.Text(), "alpha beta ")
	}
	sendKeys(app, "C-BACKSPACE")
	if buf.Text() != "alpha " {
		t.Fatalf("after C-BACKSPACE text = %q, want %q", buf.Text(), "alpha ")
	}

	// Simple minibuffer (M-!): C-DEL kills backward word.
	sendKeys(app, "M-!")
	sendText(app, "echo one two")
	sendKeys(app, "C-DEL")
	if got := sess.Minibuffer().Input; got != "echo one " {
		t.Fatalf("after C-DEL in minibuffer input = %q, want %q", got, "echo one ")
	}
	sendKeys(app, "C-g")

	// Ido minibuffer (M-x): C-BACKSPACE kills backward word.
	sendKeys(app, "M-x")
	sendText(app, "forward-char")
	sendKeys(app, "C-BACKSPACE")
	if got := sess.Minibuffer().Input; got != "forward-" {
		t.Fatalf("after C-BACKSPACE in ido input = %q, want %q", got, "forward-")
	}
	sendKeys(app, "C-g")

	// Eshell buffer: C-DEL kills word inside input without crossing the prompt boundary.
	sendKeys(app, "C-c", "e")
	eshBuf := sess.ActiveBuffer()
	es := app.getOrCreateEshell(eshBuf, "")
	poff := es.PromptOffset()
	sendText(app, "git status")
	sendKeys(app, "C-DEL")
	if got := eshBuf.ReadAt(poff, eshBuf.Len()-poff); got != "git " {
		t.Fatalf("after first C-DEL in eshell input = %q, want %q", got, "git ")
	}
	sendKeys(app, "C-DEL", "C-BACKSPACE")
	if eshBuf.Len() != poff {
		t.Fatalf("expected eshell prompt boundary preserved at len=%d, got len=%d (%q)", poff, eshBuf.Len(), eshBuf.Text())
	}
}
