package editorapp

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"calculator/editor"
	"calculator/internal/scheme"
)

func sendChars(app *EditorApp, s string) {
	for _, r := range s {
		app.dispatchKey(string(r))
	}
}

func popupLabels(app *EditorApp) []string {
	if app.autoComp == nil || !app.autoComp.active {
		return nil
	}
	labels := make([]string, len(app.autoComp.items))
	for i, it := range app.autoComp.items {
		labels[i] = it.Label
	}
	return labels
}

func currentEshellLine(app *EditorApp) string {
	buf := app.session.ActiveBuffer()
	if buf == nil {
		return ""
	}
	es := app.getOrCreateEshell(buf, "")
	if es == nil {
		return ""
	}
	off := es.PromptOffset()
	if off < 0 || off > buf.Len() {
		return ""
	}
	return buf.ReadAt(off, buf.Len()-off)
}

func TestFloatingEshellPopupCompletion(t *testing.T) {
	if runtime.GOOS == "js" || runtime.GOOS == "windows" {
		t.Skip("requires POSIX PATH scanning and execute bits")
	}

	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mytool-alpha", "mytool-beta"} {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(subDir, "alpha.txt"), []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("CALC_FLOAT_ESH_VAR", "val")

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	opts.AutoStartLSP = false
	opts.ClipboardMode = 0
	opts.MouseMode = 0

	initBuf := editor.NewBuffer("main.scm", "(define hello 1)\n")
	initBuf.SetPath(filepath.Join(dir, "main.scm"))
	app, err := NewEditorAppWithOptions(100, 30, initBuf, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// Open floating *eshell* via C-c o.
	sendKeys(app, "C-c", "o")
	if !app.session.FloatBufferVisible() {
		t.Fatalf("expected C-c o to open floating *eshell*")
	}
	if got := app.session.ActiveBuffer().Name(); got != "*eshell*" {
		t.Fatalf("expected active buffer *eshell*, got %q", got)
	}
	if es := app.getOrCreateEshell(app.session.ActiveBuffer(), ""); es == nil || es.Cwd() != dir {
		t.Fatalf("expected floating *eshell* cwd %q, got %q", dir, es.Cwd())
	}

	// Live popup completion inside floating *eshell* for $PATH executables.
	sendChars(app, "my")
	if app.session.Float == nil || app.autoComp == nil || !app.autoComp.active {
		t.Fatalf("expected live completion popup in floating *eshell*, float=%v autoComp=%v", app.session.Float, app.autoComp)
	}
	labels := popupLabels(app)
	if !slices.Contains(labels, "mytool-alpha") || !slices.Contains(labels, "mytool-beta") {
		t.Fatalf("expected mytool-* $PATH candidates in popup, got %v", labels)
	}

	// Select second item with C-n and accept with TAB.
	sendKeys(app, "C-n", "TAB")
	if app.autoComp != nil && app.autoComp.active {
		t.Fatalf("expected popup closed after TAB accept")
	}
	if got := currentEshellLine(app); got != "mytool-beta" {
		t.Fatalf("expected floating *eshell* input 'mytool-beta', got %q", got)
	}

	// Clear input back to prompt via eshell-bol + C-k.
	sendKeys(app, "C-a", "C-k")
	if got := currentEshellLine(app); got != "" {
		t.Fatalf("expected empty eshell input after C-a C-k, got %q", got)
	}

	// Live $ENV popup completion inside floating *eshell*.
	sendChars(app, "echo $CALC_FLOAT_")
	if app.session.Float == nil || !slices.Contains(popupLabels(app), "$CALC_FLOAT_ESH_VAR") {
		t.Fatalf("expected $CALC_FLOAT_ESH_VAR live popup, float=%v labels=%v", app.session.Float, popupLabels(app))
	}
	sendKeys(app, "TAB")
	if got := currentEshellLine(app); got != "echo $CALC_FLOAT_ESH_VAR" {
		t.Fatalf("expected env var completion in float, got %q", got)
	}

	// Clear and test directory + file TAB completion in floating *eshell*.
	sendKeys(app, "C-a", "C-k")
	sendChars(app, "ls sub/a")
	sendKeys(app, "TAB")
	if got := currentEshellLine(app); got != "ls sub/alpha.txt" {
		t.Fatalf("expected single path TAB completion 'ls sub/alpha.txt', got %q", got)
	}

	// Clear and test inline Scheme completion inside floating *eshell*.
	sendKeys(app, "C-a", "C-k")
	sendChars(app, "(string-ap")
	sendKeys(app, "TAB")
	if got := currentEshellLine(app); !strings.HasPrefix(got, "(string-append") {
		t.Fatalf("expected inline Scheme completion to string-append, got %q", got)
	}
}

func TestCompileMinibufferCompletionAndCompilationNavigation(t *testing.T) {
	dir := t.TempDir()
	subDir := filepath.Join(dir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/test\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	makefile := "build:\n\techo building\ntest:\n\techo testing\n"
	if err := os.WriteFile(filepath.Join(dir, "Makefile"), []byte(makefile), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"scripts":{"lint":"eslint ."}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mainGo := "package main\nfunc main() {\n\tveryUniqueGoSymbolInMainBuffer := 1\n\t_ = veryUniqueGoSymbolInMainBuffer\n}\n"
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, []byte(mainGo), 0o644); err != nil {
		t.Fatal(err)
	}
	helperPath := filepath.Join(subDir, "helper.go")
	if err := os.WriteFile(helperPath, []byte("package sub\nfunc Helper() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	opts.AutoStartLSP = false
	opts.ClipboardMode = 0
	opts.MouseMode = 0

	initBuf, err := editor.LoadFile(mainPath)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewEditorAppWithOptions(100, 30, initBuf, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// Seed compile history so history prioritization is also exercised.
	if _, err := app.callSchemeFunc("minibuffer-history-push!", []scheme.Expr{
		scheme.NewSymbol("compile"),
		scheme.NewString("go test -count=1 ./..."),
	}, app.stepBudget); err != nil {
		t.Fatal(err)
	}

	// Start M-x compile via C-x c; smart default in go.mod workspace is "go test ./...".
	sendKeys(app, "C-x", "c")
	mb := app.session.Minibuffer()
	if !mb.Active || mb.Input != "go test ./..." {
		t.Fatalf("expected active compile minibuffer with 'go test ./...', got active=%v input=%q", mb.Active, mb.Input)
	}

	// Test Makefile target completion after "make -k " without leaking Go buffer symbols.
	mb.Input = "make -k "
	mb.Cursor = len(mb.Input)
	sendKeys(app, "TAB")
	if !mb.PopupOpen || app.autoComp == nil || !app.autoComp.active {
		t.Fatalf("expected compile completion popup after TAB, popupOpen=%v autoComp=%v", mb.PopupOpen, app.autoComp)
	}
	labels := popupLabels(app)
	if !slices.Contains(labels, "build") || !slices.Contains(labels, "test") {
		t.Fatalf("expected Makefile targets in compile popup, got %v", labels)
	}
	if slices.Contains(labels, "veryUniqueGoSymbolInMainBuffer") {
		t.Fatalf("did not expect source buffer identifier in compile completion: %v", labels)
	}

	// Narrow with "t" and accept with TAB -> "make -k test".
	sendChars(app, "t")
	sendKeys(app, "TAB")
	if mb.Input != "make -k test" {
		t.Fatalf("expected 'make -k test' after completion, got %q", mb.Input)
	}

	// Clear minibuffer to test command-position live presets & history ("go...").
	mb.Input = ""
	mb.Cursor = 0
	sendChars(app, "go")
	if !mb.PopupOpen || app.autoComp == nil || !app.autoComp.active {
		t.Fatalf("expected live compile popup after typing 'go'")
	}
	labels = popupLabels(app)
	if len(labels) == 0 || labels[0] != "go test -count=1 ./..." {
		t.Fatalf("expected seeded compile history first, got %v", labels)
	}
	if !slices.Contains(labels, "go test ./...") || !slices.Contains(labels, "go build ./...") {
		t.Fatalf("expected Go project compile presets, got %v", labels)
	}
	sendKeys(app, "TAB")
	if mb.Input != "go test -count=1 ./..." {
		t.Fatalf("expected TAB to accept first compile completion 'go test -count=1 ./...', got %q", mb.Input)
	}

	// Test directory/file completion after "go test ".
	sendKeys(app, "C-g")
	sendKeys(app, "C-x", "c")
	mb = app.session.Minibuffer()
	mb.Input = "go test sub/h"
	mb.Cursor = len(mb.Input)
	sendKeys(app, "TAB")
	if mb.Input != "go test sub/helper.go" {
		t.Fatalf("expected path completion in compile minibuffer, got %q", mb.Input)
	}
	sendKeys(app, "C-g")

	// Test shell-command (M-!) category uses command/path completion rather than Go source identifiers.
	sendKeys(app, "M-!")
	mb = app.session.Minibuffer()
	if !mb.Active {
		t.Fatalf("expected M-! shell-command minibuffer active")
	}
	sendChars(app, "sub/h")
	sendKeys(app, "TAB")
	if mb.Input != "sub/helper.go" {
		t.Fatalf("expected M-! path completion 'sub/helper.go', got %q", mb.Input)
	}
	sendKeys(app, "C-g")

	// Test *compilation* TAB / M-TAB error navigation and 'c' re-open compile prompt.
	compContent := fmt.Sprintf("-*- mode: compilation; default-directory: %q -*-\nmain.go:2:1: first error\nsub/helper.go:2:1: second error\n", dir)
	compBuf := editor.NewBuffer("*compilation*", compContent)
	compBuf.SetReadOnly(true)
	app.session.AddBuffer(compBuf)
	app.session.SwitchBuffer("*compilation*")
	app.compileMu.Lock()
	app.compileDir = dir
	app.compileBufName = "*compilation*"
	app.compileErrIdx = -1
	app.compileMu.Unlock()
	if _, err := app.callSchemeFunc("editor-init-mode!", nil, app.stepBudget); err != nil {
		t.Fatal(err)
	}
	compBuf.SetPoint(0)
	if w := app.session.ActiveWindow(); w != nil {
		w.Point = 0
	}

	switchTo := func(name string) {
		t.Helper()
		if !app.session.SwitchBuffer(name) {
			t.Fatalf("failed to switch to %s", name)
		}
		if _, err := app.callSchemeFunc("editor-init-mode!", nil, app.stepBudget); err != nil {
			t.Fatal(err)
		}
	}

	sendKeys(app, "TAB")
	if app.session.ActiveBuffer().Path() != mainPath {
		t.Fatalf("expected TAB in compilation-mode to jump to %q, got %q", mainPath, app.session.ActiveBuffer().Path())
	}
	switchTo("*compilation*")
	sendKeys(app, "TAB")
	if app.session.ActiveBuffer().Path() != helperPath {
		t.Fatalf("expected second TAB in compilation-mode to jump to %q, got %q", helperPath, app.session.ActiveBuffer().Path())
	}
	switchTo("*compilation*")
	sendKeys(app, "M-TAB")
	if app.session.ActiveBuffer().Path() != mainPath {
		t.Fatalf("expected M-TAB in compilation-mode to jump back to %q, got %q", mainPath, app.session.ActiveBuffer().Path())
	}
	switchTo("*compilation*")
	sendKeys(app, "c")
	if !app.session.Minibuffer().Active {
		t.Fatalf("expected 'c' in compilation-mode to open compile prompt")
	}
}
