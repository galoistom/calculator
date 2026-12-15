//go:build !js || !wasm

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTypedCLI(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	var out, diagnostics strings.Builder
	runCLI := func(input string, args ...string) error {
		out.Reset()
		diagnostics.Reset()
		return typedCLI(args, env, strings.NewReader(input), &out, &diagnostics)
	}
	path := filepath.Join(t.TempDir(), "example.scm")
	if err := os.WriteFile(path, []byte("(: n Integer)\n(define n 42)\n(+ n 1)"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runCLI("", "--check", path); err != nil || out.String() != "Integer\n" {
		t.Fatalf("check file: %s %v", out.String(), err)
	}
	if _, err := env.Lookup("n"); err == nil {
		t.Fatal("check executed definitions")
	}
	if err := runCLI("", "--typed", "-f", path); err != nil || out.String() != "43\n" {
		t.Fatalf("typed file: %s %v", out.String(), err)
	}
	if err := runCLI("", "--check", "-e", "\n  (ann 42 String)"); err == nil || !strings.Contains(err.Error(), "<input>:2:3") {
		t.Fatalf("missing diagnostic: %v", err)
	}
	input := "(: inc (-> Integer _))\n(define (inc x)\n (+ x 1))\n(define bad (inc #f))\n(inc 41)\n'exit\n"
	if err := runCLI(input, "--typed", "-r"); err != nil || !strings.HasSuffix(out.String(), "42\n") || !strings.Contains(diagnostics.String(), "expected Integer, got Boolean") {
		t.Fatalf("repl: %s %s %v", out.String(), diagnostics.String(), err)
	}
}
