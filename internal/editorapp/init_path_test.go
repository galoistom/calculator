package editorapp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultInitFilePathPrefersParenPointAndFallsBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	xdg := filepath.Join(home, ".config")
	t.Setenv("XDG_CONFIG_HOME", xdg)

	if got := defaultInitFilePath(); got != "" {
		t.Fatalf("defaultInitFilePath() with no files = %q, want empty", got)
	}

	legacyHome := filepath.Join(home, ".calc-emacs.scm")
	if err := os.WriteFile(legacyHome, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := defaultInitFilePath(); got != legacyHome {
		t.Fatalf("defaultInitFilePath() legacy home = %q, want %q", got, legacyHome)
	}

	newHome := filepath.Join(home, ".parenpoint.scm")
	if err := os.WriteFile(newHome, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := defaultInitFilePath(); got != newHome {
		t.Fatalf("defaultInitFilePath() new home = %q, want %q", got, newHome)
	}

	// XDG paths apply when no home-dir init file exists.
	for _, p := range []string{newHome, legacyHome} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	legacyXDG := filepath.Join(xdg, "calculator", "init.scm")
	if err := os.MkdirAll(filepath.Dir(legacyXDG), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyXDG, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := defaultInitFilePath(); got != legacyXDG {
		t.Fatalf("defaultInitFilePath() legacy XDG = %q, want %q", got, legacyXDG)
	}

	newXDG := filepath.Join(xdg, "parenpoint", "init.scm")
	if err := os.MkdirAll(filepath.Dir(newXDG), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(newXDG, []byte(""), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := defaultInitFilePath(); got != newXDG {
		t.Fatalf("defaultInitFilePath() new XDG = %q, want %q", got, newXDG)
	}
}
