//go:build !js || !wasm

package main

import (
	"os"
	"path/filepath"
	"testing"

	"calculator/internal/editorapp"
)

func TestParseStandaloneArgs(t *testing.T) {
	// Default: no args enters editor with uiAuto.
	cfg, err := parseStandaloneArgs(nil)
	if err != nil {
		t.Fatalf("parse nil failed: %v", err)
	}
	if cfg.action != actionEditor || cfg.ui != uiAuto {
		t.Fatalf("default cfg = (action=%v ui=%v), want (editor auto)", cfg.action, cfg.ui)
	}

	// Trailing -nw after filename and Emacs-style directives.
	cfg, err = parseStandaloneArgs([]string{
		"foo.go", "-nw", "+12:4", "-q", "--no-lsp",
		"--mode=go", "--eval", "(goto-line 5)", "--funcall", "magit-status",
	})
	if err != nil {
		t.Fatalf("parse editor directives failed: %v", err)
	}
	if cfg.action != actionEditor || cfg.ui != uiTUI {
		t.Fatalf("ui = %v action = %v, want (TUI, editor)", cfg.ui, cfg.action)
	}
	o := cfg.editorOpts
	if o.Path != "foo.go" || o.GotoLine != 12 || o.GotoCol != 4 || !o.NoInitFile || o.AutoStartLSP ||
		o.InitialMode != "go" || len(o.EvalExprs) != 1 || o.EvalExprs[0] != "(goto-line 5)" ||
		len(o.Funcalls) != 1 || o.Funcalls[0] != "magit-status" {
		t.Fatalf("unexpected editorOpts: %+v", o)
	}

	// Multiple files & --gui flag.
	cfg, err = parseStandaloneArgs([]string{"a.scm", "b.scm", "--gui", "--font-size=20"})
	if err != nil {
		t.Fatalf("parse multi-file failed: %v", err)
	}
	if cfg.ui != uiGUI || cfg.editorOpts.Path != "a.scm" || len(cfg.editorOpts.ExtraPaths) != 1 || cfg.editorOpts.ExtraPaths[0] != "b.scm" || cfg.editorOpts.FontSize != 20 {
		t.Fatalf("unexpected multi-file cfg: %+v", cfg)
	}

	// Batch/check/typed/repl modes.
	chk, err := parseStandaloneArgs([]string{"--check", "demo.scm"})
	if err != nil || chk.action != actionBatch || !chk.batchCheck || chk.batchFile != "demo.scm" {
		t.Fatalf("unexpected --check cfg: %+v err=%v", chk, err)
	}
	typ, err := parseStandaloneArgs([]string{"--typed", "--opt", "-f", "demo.scm"})
	if err != nil || typ.action != actionBatch || !typ.batchTyped || !typ.editorOpts.Opt || typ.batchFile != "demo.scm" {
		t.Fatalf("unexpected --typed cfg: %+v err=%v", typ, err)
	}
	bat, err := parseStandaloneArgs([]string{"--batch", "-e", "(+ 2 3)"})
	if err != nil || bat.action != actionBatch || len(bat.batchEval) != 1 || bat.batchEval[0] != "(+ 2 3)" {
		t.Fatalf("unexpected --batch cfg: %+v err=%v", bat, err)
	}
	replCfg, err := parseStandaloneArgs([]string{"-r"})
	if err != nil || replCfg.action != actionBatch || !replCfg.batchREPL {
		t.Fatalf("unexpected -r cfg: %+v err=%v", replCfg, err)
	}

	// Unknown flag returns error cleanly.
	if _, err := parseStandaloneArgs([]string{"--does-not-exist"}); err == nil {
		t.Fatal("expected unknown flag error")
	}
}

func TestShouldUseGUI(t *testing.T) {
	noEnv := func(string) string { return "" }
	x11Env := func(k string) string {
		if k == "DISPLAY" {
			return ":0"
		}
		return ""
	}

	// Slim build (hasGUI=false): auto -> TUI, -nw -> TUI, --gui -> error.
	if useGUI, err := shouldUseGUI(standaloneConfig{ui: uiAuto}, false, false, "linux", x11Env); err != nil || useGUI {
		t.Fatalf("slim auto = (%v,%v), want (false,nil)", useGUI, err)
	}
	if useGUI, err := shouldUseGUI(standaloneConfig{ui: uiTUI}, false, false, "darwin", noEnv); err != nil || useGUI {
		t.Fatalf("slim -nw = (%v,%v), want (false,nil)", useGUI, err)
	}
	if _, err := shouldUseGUI(standaloneConfig{ui: uiGUI}, false, false, "linux", x11Env); err == nil {
		t.Fatal("slim --gui should fail with informative error")
	}

	// Full build (hasGUI=true): defaults to GUI when display exists or on macOS; -nw forces TUI.
	if useGUI, err := shouldUseGUI(standaloneConfig{ui: uiAuto}, true, false, "linux", x11Env); err != nil || !useGUI {
		t.Fatalf("full X11 auto = (%v,%v), want (true,nil)", useGUI, err)
	}
	if useGUI, err := shouldUseGUI(standaloneConfig{ui: uiTUI}, true, false, "linux", x11Env); err != nil || useGUI {
		t.Fatalf("full -nw = (%v,%v), want (false,nil)", useGUI, err)
	}
	if useGUI, err := shouldUseGUI(standaloneConfig{ui: uiAuto}, true, false, "linux", noEnv); err != nil || useGUI {
		t.Fatalf("full headless linux auto = (%v,%v), want (false,nil)", useGUI, err)
	}
	if useGUI, err := shouldUseGUI(standaloneConfig{ui: uiGUI}, true, false, "linux", noEnv); err != nil || !useGUI {
		t.Fatalf("full headless explicit --gui = (%v,%v), want (true,nil)", useGUI, err)
	}
	if useGUI, err := shouldUseGUI(standaloneConfig{ui: uiAuto}, true, false, "darwin", noEnv); err != nil || !useGUI {
		t.Fatalf("full darwin auto = (%v,%v), want (true,nil)", useGUI, err)
	}
	if useGUI, err := shouldUseGUI(standaloneConfig{ui: uiAuto}, true, true, "darwin", noEnv); err != nil || useGUI {
		t.Fatalf("full piped stdin auto = (%v,%v), want (false,nil)", useGUI, err)
	}
}

func TestBatchCheckAndEvalExecution(t *testing.T) {
	if err := run([]string{"--batch", "-e", "(+ 2 3)"}); err != nil {
		t.Fatalf("batch eval failed: %v", err)
	}
	if err := run([]string{"--check", "-e", "(ann 42 Integer)"}); err != nil {
		t.Fatalf("check eval failed: %v", err)
	}
	if got := buildEditionLabel(editorapp.HasGUI); got == "" {
		t.Fatal("empty buildEditionLabel")
	}
}

func TestHasPipedStdin(t *testing.T) {
	// nil or /dev/null character device must not count as piped stdin.
	if editorapp.HasPipedStdin(nil) {
		t.Fatal("HasPipedStdin(nil) = true")
	}
	devNull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	if editorapp.HasPipedStdin(devNull) {
		t.Fatal("HasPipedStdin(/dev/null) = true, want false so WM/niri launchers open GUI")
	}

	// Regular empty file -> false; non-empty redirected file -> true.
	dir := t.TempDir()
	emptyPath := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ef, err := os.Open(emptyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ef.Close()
	if editorapp.HasPipedStdin(ef) {
		t.Fatal("HasPipedStdin(empty regular file) = true, want false")
	}

	nonEmptyPath := filepath.Join(dir, "data.txt")
	if err := os.WriteFile(nonEmptyPath, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	nf, err := os.Open(nonEmptyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer nf.Close()
	if !editorapp.HasPipedStdin(nf) {
		t.Fatal("HasPipedStdin(non-empty regular file) = false, want true")
	}

	// Closed empty pipe -> false; live non-empty pipe -> true.
	cr, cw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = cw.Close()
	defer cr.Close()
	if editorapp.HasPipedStdin(cr) {
		t.Fatal("HasPipedStdin(closed empty pipe) = true, want false")
	}

	lr, lw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer lr.Close()
	if _, err := lw.WriteString("piped"); err != nil {
		t.Fatal(err)
	}
	_ = lw.Close()
	if !editorapp.HasPipedStdin(lr) {
		t.Fatal("HasPipedStdin(pipe with data) = false, want true")
	}
}
