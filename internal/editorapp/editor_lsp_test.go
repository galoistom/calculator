package editorapp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"calculator/editor"
)

func waitForLSPDiagCount(app *EditorApp, path string, wantErr bool, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		app.Session().DrainEvents()
		diags := app.lsp.DiagnosticsForPath(path)
		hasErr := false
		for _, d := range diags {
			if d.Severity == 1 || d.Severity == 0 {
				hasErr = true
				break
			}
		}
		if hasErr == wantErr {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	app.Session().DrainEvents()
	return false
}

func TestEditorAppGoplsIntegration(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	dir := t.TempDir()
	goMod := "module example.com/edlsptest\n\ngo 1.24\n"
	helperSrc := "package main\n\nfunc Helper(name string) string {\n\treturn \"hi \" + name\n}\n"
	mainSrc := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(Helper(\"world\"))\n}\n"

	helperPath := filepath.Join(dir, "helper.go")
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helperPath, []byte(helperSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	opts.AutoStartLSP = true
	app, err := NewEditorAppWithOptions(120, 36, editor.NewBuffer("*scratch*", ""), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions failed: %v", err)
	}
	defer app.Close()

	if err := app.OpenInitialFile(mainPath); err != nil {
		t.Fatalf("OpenInitialFile failed: %v", err)
	}
	sess := app.Session()
	buf := sess.ActiveBuffer()

	// 1. Introduce an undefined symbol -> live diagnostic underline, mode-line count, C-c d n jump.
	broken := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(missingSym)\n}\n"
	buf.Delete(0, buf.Len())
	buf.Insert(0, broken)
	app.lspSyncBufferNow(buf)
	if !waitForLSPDiagCount(app, mainPath, true, 20*time.Second) {
		t.Fatalf("expected live gopls error diagnostic, got %+v\nlog:\n%s", app.lsp.DiagnosticsForPath(mainPath), app.lsp.LogText())
	}
	spans := app.highlightBufferLine(buf, 5, buf.Line(5))
	hasUnderlineRed := false
	for _, sp := range spans {
		if (sp.Attr&editor.AttrUnderline) != 0 && sp.FG == editor.DraculaTheme.Red {
			hasUnderlineRed = true
			break
		}
	}
	if !hasUnderlineRed {
		t.Fatalf("expected red underline diagnostic span on line 5, got %+v", spans)
	}
	left, _ := sess.FormatStatusLine()
	if !strings.Contains(left, "LSP") || !strings.Contains(left, "E") {
		t.Fatalf("expected mode line to show LSP error count, got %q", left)
	}
	sendKeys(app, "C-c", "d", "n")
	if !strings.Contains(sess.Message(), "missingSym") && !strings.Contains(sess.Message(), "undefined") {
		t.Fatalf("expected C-c d n message to describe diagnostic, got %q", sess.Message())
	}

	// Fix the error and confirm diagnostics clear.
	buf.Delete(0, buf.Len())
	buf.Insert(0, mainSrc)
	app.lspSyncBufferNow(buf)
	if !waitForLSPDiagCount(app, mainPath, false, 15*time.Second) {
		t.Fatalf("expected diagnostics cleared after fix, got %+v", app.lsp.DiagnosticsForPath(mainPath))
	}

	// 2. Goto definition (M-.) into helper.go and pop mark (M-,) back to main.go.
	helperCallOff := strings.Index(mainSrc, "Helper(")
	buf.SetPoint(helperCallOff)
	sendKeys(app, "M-.")
	if !app.WaitLSPIdle(10 * time.Second) {
		t.Fatal("WaitLSPIdle timed out on M-.")
	}
	if sess.ActiveBuffer().Name() != "helper.go" {
		t.Fatalf("after M-. expected helper.go, got %q (msg=%q)", sess.ActiveBuffer().Name(), sess.Message())
	}
	sendKeys(app, "M-,")
	if sess.ActiveBuffer().Name() != "main.go" {
		t.Fatalf("after M-, expected main.go, got %q", sess.ActiveBuffer().Name())
	}

	// 3. Hover (C-c d h).
	buf.SetPoint(helperCallOff)
	sendKeys(app, "C-c", "d", "h")
	if !app.WaitLSPIdle(10 * time.Second) {
		t.Fatal("WaitLSPIdle timed out on C-c d h")
	}
	if sess.ActiveBuffer().Name() == lspHoverBufName {
		if !strings.Contains(sess.ActiveBuffer().Text(), "Helper") {
			t.Fatalf("expected *LSP Hover* buffer mentioning Helper, got %q", sess.ActiveBuffer().Text())
		}
		sendKeys(app, "q")
		if sess.ActiveBuffer().Name() != "main.go" {
			t.Fatalf("expected q in *LSP Hover* to return to main.go, got %q", sess.ActiveBuffer().Name())
		}
	} else if !strings.Contains(sess.Message(), "Helper") {
		t.Fatalf("expected hover message mentioning Helper, got %q", sess.Message())
	}

	// 4. References (M-?) opens *LSP References* in split without bleeding mode names; RET jumps, C-x o keeps LSP-Info, q closes.
	sendKeys(app, "M-?")
	if !app.WaitLSPIdle(10 * time.Second) {
		t.Fatal("WaitLSPIdle timed out on M-?")
	}
	if sess.ActiveBuffer().Name() != lspRefsBufName {
		t.Fatalf("expected %s after M-?, got %q (msg=%q)", lspRefsBufName, sess.ActiveBuffer().Name(), sess.Message())
	}
	var wMain, wRefs *editor.Window
	for _, w := range sess.Windows() {
		if w.Buffer != nil && w.Buffer.Name() == "main.go" {
			wMain = w
		} else if w.Buffer != nil && w.Buffer.Name() == lspRefsBufName {
			wRefs = w
		}
	}
	if wMain == nil || wRefs == nil {
		t.Fatalf("expected split windows for main.go and %s, got %d windows", lspRefsBufName, len(sess.Windows()))
	}
	mainLeft, _ := sess.FormatWindowStatusLine(wMain)
	refsLeft, _ := sess.FormatWindowStatusLine(wRefs)
	if !strings.Contains(mainLeft, "(Go LSP)") {
		t.Fatalf("expected main.go mode line to keep (Go LSP) while %s is active, got %q", lspRefsBufName, mainLeft)
	}
	if !strings.Contains(refsLeft, "(LSP-Info)") {
		t.Fatalf("expected %s mode line to show (LSP-Info), got %q", lspRefsBufName, refsLeft)
	}
	sendKeys(app, "RET")
	if sess.ActiveBuffer().Name() != "main.go" && sess.ActiveBuffer().Name() != "helper.go" {
		t.Fatalf("expected RET in *LSP References* to jump to Go file, got %q", sess.ActiveBuffer().Name())
	}
	mainLeft, _ = sess.FormatWindowStatusLine(wMain)
	refsLeft, _ = sess.FormatWindowStatusLine(wRefs)
	if !strings.Contains(mainLeft, "(Go LSP)") {
		t.Fatalf("expected main.go mode line (Go LSP) after RET, got %q", mainLeft)
	}
	if !strings.Contains(refsLeft, "(LSP-Info)") {
		t.Fatalf("expected %s mode line to stay (LSP-Info) after RET, got %q", lspRefsBufName, refsLeft)
	}
	// Switching back via C-x o must preserve lsp-info-mode and q closes the split.
	sendKeys(app, "C-x", "o")
	if sess.ActiveBuffer().Name() != lspRefsBufName || sess.ModeName() != "LSP-Info" {
		t.Fatalf("expected C-x o to return to %s in LSP-Info mode, got buf=%q mode=%q", lspRefsBufName, sess.ActiveBuffer().Name(), sess.ModeName())
	}
	sendKeys(app, "q")
	if len(sess.Windows()) != 1 {
		t.Fatalf("expected q in %s to close split window, got %d windows", lspRefsBufName, len(sess.Windows()))
	}
	_, _ = app.findOrOpenBuffer(mainPath)
	buf = sess.ActiveBuffer()

	// 5. Completion (C-c d c) on fmt.Pr -> filter Println -> RET inserts it.
	compSrc := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Pr\n}\n"
	buf.Delete(0, buf.Len())
	buf.Insert(0, compSrc)
	buf.SetPoint(strings.Index(compSrc, "fmt.Pr") + len("fmt.Pr"))
	app.lspSyncBufferNow(buf)
	sendKeys(app, "C-c", "d", "c")
	if !app.WaitLSPIdle(10 * time.Second) {
		t.Fatal("WaitLSPIdle timed out on C-c d c")
	}
	if app.lspComp == nil || !app.lspComp.active {
		t.Fatalf("expected LSP completion popup active, msg=%q", sess.Message())
	}
	sendText(app, "ln")
	sendKeys(app, "RET")
	if !strings.Contains(buf.Text(), "fmt.Println") {
		t.Fatalf("expected completion to insert fmt.Println, got %q", buf.Text())
	}

	// 6. Format (C-c d f) formats buffer and undoes cleanly in a single step.
	unfmt := "package main\n\nimport \"fmt\"\n\nfunc main() {\nfmt.Println(  Helper(\"world\"))\n}\n"
	buf.Delete(0, buf.Len())
	buf.Insert(0, unfmt)
	app.lspSyncBufferNow(buf)
	sendKeys(app, "C-c", "d", "f")
	if !app.WaitLSPIdle(10 * time.Second) {
		t.Fatal("WaitLSPIdle timed out on C-c d f")
	}
	formatted := buf.Text()
	if formatted != mainSrc {
		t.Fatalf("expected formatted text:\n%q\ngot:\n%q\nmsg=%q", mainSrc, formatted, sess.Message())
	}
	sendKeys(app, "C-/")
	if buf.Text() != unfmt {
		t.Fatalf("expected single undo to restore unformatted text, got %q", buf.Text())
	}

	// 7. Cross-file rename (C-c d R) with helper.go CLOSED updates disk + notifies gopls with 0 errors.
	buf.Delete(0, buf.Len())
	buf.Insert(0, mainSrc)
	app.lspSyncBufferNow(buf)
	if !waitForLSPDiagCount(app, mainPath, false, 10*time.Second) {
		t.Fatalf("expected clean diagnostics before rename, got %+v", app.lsp.DiagnosticsForPath(mainPath))
	}
	if hb := sess.FindBuffer("helper.go"); hb != nil {
		app.lsp.DidClose("go-mode", helperPath)
		app.cleanupBufferState(hb)
		sess.KillBuffer("helper.go")
	}
	if sess.FindBuffer("helper.go") != nil {
		t.Fatal("expected helper.go to be closed before rename test")
	}
	buf.SetPoint(strings.Index(mainSrc, "Helper("))
	sendKeys(app, "C-c", "d", "R", "C-a", "C-k")
	sendText(app, "Greet")
	sendKeys(app, "RET")
	if !app.WaitLSPIdle(15 * time.Second) {
		t.Fatal("WaitLSPIdle timed out on C-c d R")
	}
	if !strings.Contains(buf.Text(), "Greet(\"world\")") {
		t.Fatalf("expected main.go buffer to contain Greet, got %q (msg=%q)", buf.Text(), sess.Message())
	}
	helperDisk, readErr := os.ReadFile(helperPath)
	if readErr != nil {
		t.Fatalf("failed reading helper.go after rename: %v", readErr)
	}
	if !strings.Contains(string(helperDisk), "func Greet(") {
		t.Fatalf("expected helper.go on disk to contain func Greet, got %q", string(helperDisk))
	}
	// Give gopls a window to re-diagnose after didChangeWatchedFiles + didChange and ensure 0 errors.
	time.Sleep(500 * time.Millisecond)
	if !waitForLSPDiagCount(app, mainPath, false, 10*time.Second) {
		t.Fatalf("expected 0 errors after closed-file rename, got %+v", app.lsp.DiagnosticsForPath(mainPath))
	}
	left, _ = sess.FormatStatusLine()
	if !strings.Contains(left, "(Go LSP)") {
		t.Fatalf("expected mode line (Go LSP) with 0 errors after closed-file rename, got %q", left)
	}

	// 8. LSP jumps recenter the active viewport instead of leaving the target line at the bottom edge.
	var longSB strings.Builder
	longSB.WriteString("package main\n\n")
	for i := 3; i < 120; i++ {
		if i == 80 {
			longSB.WriteString("func targetCentered() {}\n")
		} else {
			longSB.WriteString("// padding line\n")
		}
	}
	longPath := filepath.Join(dir, "long.go")
	if err := os.WriteFile(longPath, []byte(longSB.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := app.jumpToLSPLocation(editor.LSPLocation{
		URI: editor.PathToFileURI(longPath),
		Range: editor.LSPRange{
			Start: editor.LSPPosition{Line: 79, Character: 5},
			End:   editor.LSPPosition{Line: 79, Character: 19},
		},
	}, "utf-16"); err != nil {
		t.Fatalf("jumpToLSPLocation failed: %v", err)
	}
	wLong := sess.ActiveWindow()
	vh := app.activeViewportHeight()
	wantTop := 79 - vh/2
	if wLong.ScrollTop < wantTop-1 || wLong.ScrollTop > wantTop+1 {
		t.Fatalf("expected ScrollTop centered near %d (vh=%d), got %d", wantTop, vh, wLong.ScrollTop)
	}
}
