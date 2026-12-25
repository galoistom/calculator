package editorapp

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"calculator/editor"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return string(out)
}

func TestMagitStatusWorkflow(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary unavailable")
	}

	repo := t.TempDir()
	runTestGit(t, repo, "init", "-b", "main")
	runTestGit(t, repo, "config", "user.name", "Test User")
	runTestGit(t, repo, "config", "user.email", "test@example.com")

	fileA := filepath.Join(repo, "a.scm")
	if err := os.WriteFile(fileA, []byte("(+ 1 2)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runTestGit(t, repo, "add", "a.scm")
	runTestGit(t, repo, "commit", "-m", "initial commit")

	// Modify a.scm and add untracked b.scm.
	if err := os.WriteFile(fileA, []byte("(+ 1 2 3)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileB := filepath.Join(repo, "b.scm")
	if err := os.WriteFile(fileB, []byte("(* 2 3)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(100, 30, editor.NewBuffer("*scratch*", ""), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	defer app.Close()
	if err := app.OpenFile(fileA); err != nil {
		t.Fatal(err)
	}
	sess := app.Session()

	// 1. C-x g opens *magit: <repo>* in git-status-mode.
	sendKeys(app, "C-x", "g")
	if !strings.HasPrefix(sess.ActiveBuffer().Name(), "*magit:") || sess.ModeName() != "Magit" {
		t.Fatalf("expected *magit: ...* in Magit mode, got name=%q mode=%q", sess.ActiveBuffer().Name(), sess.ModeName())
	}
	txt := sess.ActiveBuffer().Text()
	if !strings.Contains(txt, "Untracked files") || !strings.Contains(txt, "b.scm") ||
		!strings.Contains(txt, "Unstaged changes") || !strings.Contains(txt, "a.scm") {
		t.Fatalf("unexpected magit status text:\n%s", txt)
	}

	// 2. Stage untracked b.scm with 's', then unstage with 'u'.
	sendKeys(app, "s")
	if !strings.Contains(sess.ActiveBuffer().Text(), "Staged changes (1)") {
		t.Fatalf("expected b.scm staged:\n%s", sess.ActiveBuffer().Text())
	}
	sendKeys(app, "n", "u")
	if strings.Contains(sess.ActiveBuffer().Text(), "Staged changes") {
		t.Fatalf("expected b.scm unstaged:\n%s", sess.ActiveBuffer().Text())
	}

	// 3. Stage all with 'S' and commit with 'c'.
	sendKeys(app, "S")
	if !strings.Contains(sess.ActiveBuffer().Text(), "Staged changes (2)") {
		t.Fatalf("expected 2 staged files after S:\n%s", sess.ActiveBuffer().Text())
	}
	sendKeys(app, "c")
	sendText(app, "add b and update a\r")
	if !strings.Contains(sess.ActiveBuffer().Text(), "Working tree clean") ||
		!strings.Contains(sess.ActiveBuffer().Text(), "add b and update a") {
		t.Fatalf("expected clean tree and new commit:\n%s", sess.ActiveBuffer().Text())
	}

	// 4. Modify a.scm again, refresh with 'g', toggle inline diff with TAB, view *Git Diff* with 'd', discard with 'k'.
	if err := os.WriteFile(fileA, []byte("(+ 10 20)\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sendKeys(app, "g")
	sendKeys(app, "TAB")
	if !strings.Contains(sess.ActiveBuffer().Text(), "+(+ 10 20)") {
		t.Fatalf("expected inline diff after TAB:\n%s", sess.ActiveBuffer().Text())
	}
	sendKeys(app, "d")
	if sess.ActiveBuffer().Name() != "*Git Diff*" || sess.ModeName() != "Diff" {
		t.Fatalf("expected *Git Diff* in Diff mode, got name=%q mode=%q", sess.ActiveBuffer().Name(), sess.ModeName())
	}
	sendKeys(app, "q")
	if !strings.HasPrefix(sess.ActiveBuffer().Name(), "*magit:") {
		t.Fatalf("expected q from *Git Diff* to return to *magit*, got %q", sess.ActiveBuffer().Name())
	}
	sendKeys(app, "k")
	sendText(app, "yes\r")
	if !strings.Contains(sess.ActiveBuffer().Text(), "Working tree clean") {
		t.Fatalf("expected discard to restore clean tree:\n%s", sess.ActiveBuffer().Text())
	}

	// 5. Create/switch branch with 'b', view log with 'l', show commit with RET, quit with 'q'.
	sendKeys(app, "b")
	sendText(app, "feature-x\r")
	if !strings.Contains(sess.ActiveBuffer().Text(), "Head:     feature-x") {
		t.Fatalf("expected branch switched to feature-x:\n%s", sess.ActiveBuffer().Text())
	}
	sendKeys(app, "l")
	if sess.ActiveBuffer().Name() != "*Git Log*" || !strings.Contains(sess.ActiveBuffer().Text(), "add b and update a") {
		t.Fatalf("expected *Git Log* with commits, got %q:\n%s", sess.ActiveBuffer().Name(), sess.ActiveBuffer().Text())
	}
	sendKeys(app, "RET")
	if sess.ActiveBuffer().Name() != "*Git Show*" || !strings.Contains(sess.ActiveBuffer().Text(), "add b and update a") {
		t.Fatalf("expected *Git Show* for commit, got %q", sess.ActiveBuffer().Name())
	}
	sendKeys(app, "q", "q", "q")
	if sess.ActiveBuffer().Path() != fileA {
		t.Fatalf("expected q to return to %q, got %q", fileA, sess.ActiveBuffer().Path())
	}
}
