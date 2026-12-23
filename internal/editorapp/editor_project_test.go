package editorapp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"calculator/editor"
	"calculator/internal/scheme"
)

func newTestProjectApp(t *testing.T) (*EditorApp, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.com/projtest\n\ngo 1.24\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("*.ignored\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	mainPath := filepath.Join(root, "main.go")
	if err := os.WriteFile(mainPath, []byte("package main\n\nfunc main() {\n\t// hello-target\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pkg", "util.go"), []byte("package pkg\n\nfunc Helper() string {\n\treturn \"hello-target\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "skip.ignored"), []byte("hello-target\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(100, 30, editor.NewBuffer("*scratch*", ""), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions failed: %v", err)
	}
	t.Cleanup(func() { app.Close() })

	// Explicitly register primitives and load project.scm (mirrors coordinator wiring).
	app.registerProjectPrimitives()
	scm, err := os.ReadFile(filepath.Join("..", "..", "stdlib", "editor", "project.scm"))
	if err != nil {
		t.Fatalf("read stdlib/editor/project.scm failed: %v", err)
	}
	if err := scheme.LoadForms(app.Env(), "stdlib/editor/project.scm", string(scm)); err != nil {
		t.Fatalf("load stdlib/editor/project.scm failed: %v", err)
	}

	if err := app.OpenInitialFile(mainPath); err != nil {
		t.Fatalf("OpenInitialFile failed: %v", err)
	}
	return app, root
}

func evalProjectScheme(t *testing.T, app *EditorApp, src string) scheme.Expr {
	t.Helper()
	forms, err := scheme.ParseAll("project_test.scm", src)
	if err != nil || len(forms) == 0 {
		t.Fatalf("parse %q failed: %v", src, err)
	}
	res, err := scheme.EvalForm(forms[0], app.Env())
	if err != nil {
		t.Fatalf("eval %q failed: %v", src, err)
	}
	return res
}

func TestProjectPrimitivesAndCommands(t *testing.T) {
	app, root := newTestProjectApp(t)
	canonRoot := editor.CanonicalLSPPath(root)

	// (project-root)
	gotRoot := evalProjectScheme(t, app, "(project-root)")
	if s, ok := gotRoot.(*scheme.String); !ok || s.Print() != canonRoot {
		t.Fatalf("(project-root) = %v, want %q", gotRoot, canonRoot)
	}

	// (project-files) excludes *.ignored
	gotFiles := evalProjectScheme(t, app, "(project-files)")
	files, err := exprToStringList("test", gotFiles)
	if err != nil {
		t.Fatalf("exprToStringList failed: %v", err)
	}
	joined := strings.Join(files, ",")
	if !strings.Contains(joined, "main.go") || !strings.Contains(joined, "pkg/util.go") {
		t.Fatalf("expected main.go and pkg/util.go in %v", files)
	}
	if strings.Contains(joined, "skip.ignored") {
		t.Fatalf("expected skip.ignored to be excluded, got %v", files)
	}

	// (project-file-preview "pkg/util.go" 2)
	gotPreview := evalProjectScheme(t, app, `(project-file-preview "pkg/util.go" 2)`)
	if s, ok := gotPreview.(*scheme.String); !ok || s.Print() != "package pkg\n" {
		t.Fatalf("unexpected preview: %q", s)
	}

	// (project-grep! "hello-target") opens *grep* in compilation-mode with 2 matches
	gotCount := evalProjectScheme(t, app, `(project-grep! "hello-target")`)
	if n, err := expectInt("test", gotCount); err != nil || n != 2 {
		t.Fatalf("(project-grep!) = %v (err=%v), want 2", gotCount, err)
	}
	grepBuf := app.Session().ActiveBuffer()
	if grepBuf == nil || grepBuf.Name() != "*grep*" {
		t.Fatalf("expected active buffer *grep*, got %v", grepBuf)
	}
	if mode := app.detectBufferMode(grepBuf); mode != "compilation-mode" {
		t.Fatalf("expected compilation-mode, got %q", mode)
	}
	if !strings.Contains(grepBuf.Text(), "pkg/util.go:4:") {
		t.Fatalf("expected pkg/util.go:4: in *grep*:\n%s", grepBuf.Text())
	}

	// (project-open-file! "pkg/util.go") from a buffer inside the project root.
	app.Session().SwitchBuffer("main.go")
	evalProjectScheme(t, app, `(project-open-file! "pkg/util.go")`)
	if app.Session().ActiveBuffer().Name() != "util.go" {
		t.Fatalf("expected util.go active, got %q", app.Session().ActiveBuffer().Name())
	}

	// Keybinding check: C-x p g runs project-grep and opens minibuffer.
	sendKeys(app, "C-x", "p", "g")
	if !app.Session().Minibuffer().Active {
		t.Fatalf("expected minibuffer active after C-x p g, msg=%q", app.Session().Message())
	}
}
