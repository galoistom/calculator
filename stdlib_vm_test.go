package main

import (
	"testing"
)

func TestStdlibVM(t *testing.T) {
	builtins := primitiveEnvironment(newPorts())

	env, err := loadLibraryWithTypes(builtins, false)
	if err != nil {
		t.Fatalf("loadLibraryWithTypes: %v", err)
	}

	// Verify core stdlib functions are compiled to bytecode *VMClosure values.
	wantVMClosures := []string{
		// stdlib/base.scm
		"boolean?", "identity",
		// stdlib/list.scm
		"reverse", "append", "search-list",
		"memq", "memv", "member",
		"assq", "assv", "assoc",
		"make-list",
		// stdlib/functional.scm
		"fold-right", "reduce", "compose", "curry", "flip", "partial",
		// stdlib/number.scm
		"zero?", "negative?", "positive?", "even?", "odd?", "gcd", "lcm",
	}
	for _, name := range wantVMClosures {
		val, err := env.Lookup(name)
		if err != nil {
			t.Errorf("Lookup(%q): %v", name, err)
			continue
		}
		if _, ok := val.(*VMClosure); !ok {
			t.Errorf("stdlib binding %q is %T, want *VMClosure", name, val)
		}
	}

	// Verify semantics match standard Scheme behavior.
	cases := []struct {
		expr string
		want string
	}{
		{"(boolean? #t)", "#t"},
		{"(boolean? 1)", "#f"},
		{"(identity 42)", "42"},
		{"(reverse '(1 2 3))", "(listof 3 2 1)"},
		{"(append '(1 2) '(3 4))", "(listof 1 2 3 4)"},
		{"(append)", "(listof)"},
		{"(assoc 'b '((a 1) (b 2) (c 3)))", "(listof 'b 2)"},
		{"(assoc 'z '((a 1) (b 2)))", "#f"},
		{"(member 2 '(1 2 3))", "(listof 2 3)"},
		{"(memq 'b '(a b c))", "(listof 'b 'c)"},
		{"(make-list 3 'x)", "(listof 'x 'x 'x)"},
		{"(fold-right cons '() '(1 2 3))", "(listof 1 2 3)"},
		{"(reduce + '(1 2 3 4))", "10"},
		{"((compose (lambda (x) (* x 2)) (lambda (x) (+ x 1))) 5)", "12"},
		{"(((curry +) 10) 32)", "42"},
		{"((flip -) 3 10)", "7"},
		{"((partial + 10) 5 7)", "22"},
		{"(list (zero? 0) (negative? -1) (positive? 1) (even? 4) (odd? 5))", "(listof #t #t #t #t #t)"},
		{"(gcd 12 18)", "6"},
		{"(lcm 4 6)", "12"},
	}
	for _, tc := range cases {
		mustEval(t, tc.expr, tc.want)
	}

	// Measure how many forms in each stdlib/*.scm compile to bytecode vs fall back.
	stdlibFiles := []string{
		"stdlib/base.scm",
		"stdlib/list.scm",
		"stdlib/functional.scm",
		"stdlib/number.scm",
		"stdlib/control.scm",
		"stdlib/match.scm",
		"stdlib/stream.scm",
	}
	measureEnv := NewEnvironment(builtins)
	totalCompiled, totalFallback := 0, 0
	for _, path := range stdlibFiles {
		data, err := library.ReadFile(path)
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", path, err)
		}
		lexer := Lexer{input: string(data), file: path}
		parser := Parser{tokens: lexer.GetToken()}
		compiled, fallback := 0, 0
		for i := 1; parser.position < len(parser.tokens); i++ {
			form, err := parser.Parse()
			if err != nil {
				t.Fatalf("%s form %d parse: %v", path, i, err)
			}
			if form == nil {
				continue
			}
			if core, ok := fastLowerToCore(form, measureEnv); ok {
				if chunk, cerr := CompileCore(core, measureEnv); cerr == nil {
					if _, err := NewVM(chunk, measureEnv).Run(); err != nil {
						t.Fatalf("%s form %d vm: %v", path, i, err)
					}
					compiled++
					continue
				}
			}
			if _, err := actualValue(form, measureEnv); err != nil {
				t.Fatalf("%s form %d fallback: %v", path, i, err)
			}
			fallback++
		}
		totalCompiled += compiled
		totalFallback += fallback
		t.Logf("%s: %d compiled, %d fallback", path, compiled, fallback)
	}
	t.Logf("TOTAL stdlib: %d compiled, %d fallback", totalCompiled, totalFallback)
	if totalCompiled == 0 {
		t.Fatal("expected at least one stdlib form to compile to bytecode")
	}
}
