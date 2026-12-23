package scheme

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func evalBoth(t *testing.T, code string) (string, string) {
	t.Helper()
	// Tree-walker
	envTW, err := InitEnvironment()
	if err != nil {
		t.Fatalf("InitEnvironment(TW): %v", err)
	}
	resTW, errTW := NewSequenceMachine(parseSequence(t, code), envTW).Run()
	if errTW != nil {
		t.Fatalf("tree-walker error for %q: %v", code, errTW)
	}
	strTW, err := formatValue(resTW)
	if err != nil {
		t.Fatalf("formatValue(TW) for %q: %v", code, err)
	}

	// Bytecode VM
	envVM, err := InitEnvironment()
	if err != nil {
		t.Fatalf("InitEnvironment(VM): %v", err)
	}
	resVM, errVM := EvalVMSequence(parseSequence(t, code), envVM)
	if errVM != nil {
		t.Fatalf("VM error for %q: %v", code, errVM)
	}
	strVM, err := formatValue(resVM)
	if err != nil {
		t.Fatalf("formatValue(VM) for %q: %v", code, err)
	}
	return strTW, strVM
}

func mustEvalEquiv(t *testing.T, code, want string) {
	t.Helper()
	gotTW, gotVM := evalBoth(t, code)
	if gotTW != want {
		t.Errorf("tree-walker(%s) = %q, want %q", code, gotTW, want)
	}
	if gotVM != want {
		t.Errorf("bytecode-vm(%s) = %q, want %q", code, gotVM, want)
	}
	if gotTW != gotVM {
		t.Errorf("mismatch for %s: tree-walker=%q vs vm=%q", code, gotTW, gotVM)
	}
}

func mustVMError(t *testing.T, code, substr string) {
	t.Helper()
	env, err := InitEnvironment()
	if err != nil {
		t.Fatalf("InitEnvironment: %v", err)
	}
	_, err = EvalVMSequence(parseSequence(t, code), env)
	if err == nil {
		t.Fatalf("VM(%s): expected error containing %q, got nil", code, substr)
	}
	if !strings.Contains(err.Error(), substr) {
		t.Fatalf("VM(%s): error = %q, want substring %q", code, err.Error(), substr)
	}
}

func TestVMEquivalenceCore(t *testing.T) {
	cases := []struct {
		name string
		code string
		want string
	}{
		{"arithmetic basic", "(+ 1 2 3 (* 4 5) (- 10 3))", "33"},
		{"arithmetic unary", "(list (- 5) (/ 2) (+) (*))", "(listof -5 1/2 0 1)"},
		{"arithmetic rationals", "(+ 1/3 1/6)", "1/2"},
		{"arithmetic inexact", "(+ 1.5 2.25)", "3.75"},
		{"arithmetic big int", "(let loop ((n 70) (acc 1)) (if (= n 0) acc (loop (- n 1) (* acc 2))))", "1180591620717411303424"},
		{"comparisons", "(list (< 1 2) (<= 2 2) (> 3 2) (>= 2 3) (= 4 4) (= 4 5))", "(listof #t #t #t #f #t #f)"},
		{"string plus", `(+ "hello " "vm")`, "hello vm"},
		{"shadowed fast op let", "(let ((+ *)) (+ 6 7))", "42"},
		{"mutated fast op set!", "(define orig +) (set! + *) (define r (+ 6 7)) (set! + orig) r", "42"},
		{"shadowed keyword", "(let ((if +)) (if 40 2))", "42"},
		{"top-level shadow keyword", "(define x (if #t 40 0)) (define if +) (if x 2)", "42"},
		{"recursion fib", "(define (fib n) (if (< n 2) n (+ (fib (- n 1)) (fib (- n 2))))) (fib 15)", "610"},
		{"recursion fact", "(define (fact n) (if (= n 0) 1 (* n (fact (- n 1))))) (fact 12)", "479001600"},
		{"letrec mutual", `(letrec ((even? (lambda (n) (if (= n 0) #t (odd? (- n 1)))))
		                            (odd? (lambda (n) (if (= n 0) #f (even? (- n 1))))))
		                    (list (even? 100) (odd? 99) (even? 7)))`, "(listof #t #t #f)"},
		{"internal define mutual", `(define (check n)
		                              (define (my-even? k) (if (= k 0) #t (my-odd? (- k 1))))
		                              (define (my-odd? k) (if (= k 0) #f (my-even? (- k 1))))
		                              (my-even? n))
		                            (list (check 10) (check 11))`, "(listof #t #f)"},
		{"internal define sequential shadow", "(define x 10) ((lambda () (define y x) (define x 2) (list y x)))", "(listof 10 2)"},
		{"define inside top-level letrec", "(letrec ((x 1)) (define y 2) (+ x y))", "3"},
		{"mutual internal define inside top-level letrec", `(letrec ((base 10))
		                                                    (define (my-even? k) (if (= k 0) #t (my-odd? (- k 1))))
		                                                    (define (my-odd? k) (if (= k 0) #f (my-even? (- k 1))))
		                                                    (list base (my-even? 6) (my-odd? 5)))`, "(listof 10 #t #t)"},
		{"destructuring define inside top-level letrec", "(letrec ((z 2)) (define [a b] (values 18 22)) (+ a b z))", "42"},
		{"closures multi-level", "((((lambda (a) (lambda (b) (lambda (c) (+ a (* b c))))) 2) 5) 8)", "42"},
		{"closures shared mutable cell", `(define (make-pair)
		                                    (let ((n 0))
		                                      (list (lambda () (set! n (+ n 1)) n)
		                                            (lambda () n))))
		                                  (define p (make-pair))
		                                  (define q (make-pair))
		                                  ((car p))
		                                  ((car p))
		                                  ((car q))
		                                  (list ((cadr p)) ((cadr q)))`, "(listof 2 1)"},
		{"closure in loop captures per-iter", `(let loop ((n 4) (fns null))
		                                         (if (= n 0)
		                                             (map (lambda (f) (f)) fns)
		                                             (loop (- n 1) (cons (lambda () n) fns))))`, "(listof 1 2 3 4)"},
		{"rest params dotted", "(define (sum a . rest) (fold + a rest)) (sum 1 2 3 4)", "10"},
		{"rest params &rest", "((lambda (&rest xs) (length xs)) 10 20 30)", "3"},
		{"rest params zero extra", "((lambda (a . rest) (list a rest)) 42)", "(listof 42 (listof))"},
		{"apply prefix and list", "(apply + 1 2 '(3 4 5))", "15"},
		{"apply tuple", "(apply + 10 (values 12 20))", "42"},
		{"apply tail call", "(let loop ((n 2000) (acc 0)) (if (= n 0) acc (apply loop (list (- n 1) (+ acc 1)))))", "2000"},
		{"destructuring define set let", `(define (divmod a b) (values (quotient a b) (remainder a b)))
		                                  (define [q r] (divmod 17 5))
		                                  (set! [q r] (values r q))
		                                  (let (([x _] (values q 99))) (list x r))`, "(listof 2 3)"},
		{"destructuring lambda param", "((lambda ([a b] c) (+ (* a b) c)) (values 6 6) 6)", "42"},
		{"destructuring lambda captured", `(define (mk [a b])
		                                     (lambda (d) (set! a (+ a d)) (+ a b)))
		                                   (define f (mk (values 10 20)))
		                                   (list (f 5) (f 7))`, "(listof 35 42)"},
		{"destructuring internal define", "((lambda () (define [a b] (values 19 23)) (+ a b)))", "42"},
		{"call-with-values", "(call-with-values (lambda () (values 10 20 12)) +)", "42"},
		{"map filter fold", `(fold + 0 (map (lambda (x) (* x x)) (filter even? '(1 2 3 4 5 6))))`, "56"},
		{"map multi list", "(map + '(1 2 3) '(10 20 30))", "(listof 11 22 33)"},
		{"vector-map and for-each", "(define s 0) (vector-for-each (lambda (x) (set! s (+ s x))) (vector-map + #(1 2 3) #(4 5 6))) s", "21"},
		{"delay force memo", "(define n 0) (define p (delay (begin (set! n (+ n 1)) 42))) (list n (force p) (force p) n)", "(listof 0 42 42 1)"},
		{"streams fibs", "(define fibs (stream-cons 0 (stream-cons 1 (stream-map + fibs (stream-cdr fibs))))) (stream-take fibs 10)", "(listof 0 1 1 2 3 5 8 13 21 34)"},
		{"quasiquote", "(let ((x 2) (xs '(3 4))) `(1 ,x ,@xs . 5))", "(1 2 3 4 . 5)"},
		{"case and do macros", "(list (case 2 ((1) 'a) ((2 3) 'b) (else 'c)) (do ((i 0 (+ i 1)) (s 0 (+ s i))) ((= i 6) s)))", "(listof 'b 15)"},
		{"match and define-data", `(define-data (Tree A) [Leaf A] [Node (Tree A) (Tree A)])
		                           (define (tsum t) (match t [(Leaf x) x] [(Node l r) (+ (tsum l) (tsum r))]))
		                           (tsum (Node (Leaf 19) (Node (Leaf 20) (Leaf 3))))`, "42"},
		{"hygienic macro", "(define-syntax swap! (syntax-rules () ((_ a b) (let ((t a)) (set! a b) (set! b t))))) (define x 1) (define y 2) (swap! x y) (list x y)", "(listof 2 1)"},
		{"syntax object", "(syntax->datum #'(+ 1 2))", "(listof '+ 1 2)"},
		{"call/cc escape", "(+ 100 (call/cc (lambda (k) (* 2 (k 5)))))", "105"},
		{"call/cc in map", "(call/cc (lambda (k) (map (lambda (x) (if (= x 3) (k 42) x)) '(1 2 3 4))))", "42"},
		{"call/cc with set! local", `(let ((k #f) (n 0))
		                               (call/cc (lambda (c) (set! k c)))
		                               (set! n (+ n 1))
		                               (if (< n 5) (k #f) n))`, "5"},
		{"dynamic-wind normal", `(define log null)
		                         (define res (dynamic-wind
		                                       (lambda () (set! log (cons 'in log)))
		                                       (lambda () (set! log (cons 'body log)) 42)
		                                       (lambda () (set! log (cons 'out log)))))
		                         (list res (reverse log))`, "(listof 42 (listof 'in 'body 'out))"},
		{"dynamic-wind escape", `(define log null)
		                         (define res (call/cc (lambda (exit)
		                                                (dynamic-wind
		                                                  (lambda () (set! log (cons 'in log)))
		                                                  (lambda () (set! log (cons 'body log)) (exit 99))
		                                                  (lambda () (set! log (cons 'out log)))))))
		                         (list res (reverse log))`, "(listof 99 (listof 'in 'body 'out))"},
		{"dynamic-wind re-entry", `(define log null)
		                           (define k #f)
		                           (define n 0)
		                           (dynamic-wind
		                             (lambda () (set! log (cons 'in log)))
		                             (lambda () (call/cc (lambda (c) (set! k c))) (set! log (cons 'body log)))
		                             (lambda () (set! log (cons 'out log))))
		                           (set! n (+ n 1))
		                           (if (< n 2) (k #f) (reverse log))`, "(listof 'in 'body 'out 'in 'body 'out)"},
		{"nested dynamic-wind re-entry", `(define log null)
		                                  (define k #f)
		                                  (define n 0)
		                                  (dynamic-wind
		                                    (lambda () (set! log (cons 'in1 log)))
		                                    (lambda ()
		                                      (dynamic-wind
		                                        (lambda () (set! log (cons 'in2 log)))
		                                        (lambda () (call/cc (lambda (c) (set! k c))) (set! log (cons 'body log)))
		                                        (lambda () (set! log (cons 'out2 log)))))
		                                    (lambda () (set! log (cons 'out1 log))))
		                                  (set! n (+ n 1))
		                                  (if (< n 2) (k #f) (reverse log))`, "(listof 'in1 'in2 'body 'out2 'out1 'in1 'in2 'body 'out2 'out1)"},
		{"shared prefix dynamic-wind jump", `(define log null)
		                                     (define k #f)
		                                     (define jumped #f)
		                                     (dynamic-wind
		                                       (lambda () (set! log (cons 'in1 log)))
		                                       (lambda ()
		                                         (dynamic-wind
		                                           (lambda () (set! log (cons 'in2 log)))
		                                           (lambda () (call/cc (lambda (c) (set! k c))) (set! log (cons 'body2 log)))
		                                           (lambda () (set! log (cons 'out2 log))))
		                                         (if (not jumped)
		                                             (dynamic-wind
		                                               (lambda () (set! log (cons 'in3 log)))
		                                               (lambda () (set! jumped #t) (k #f))
		                                               (lambda () (set! log (cons 'out3 log))))
		                                             #f))
		                                       (lambda () (set! log (cons 'out1 log))))
		                                     (reverse log)`, "(listof 'in1 'in2 'body2 'out2 'in3 'out3 'in2 'body2 'out2 'out1)"},
		{"procedure? on vm closure", "(list (procedure? (lambda (x) x)) (procedure? +) (procedure? 42))", "(listof #t #t #f)"},
		{"stdlib fold-right with vm closure", "(fold-right (lambda (x acc) (cons (* x 2) acc)) null '(1 2 3))", "(listof 2 4 6)"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mustEvalEquiv(t, tc.code, tc.want)
		})
	}
}

func TestVMErrors(t *testing.T) {
	mustVMError(t, "(letrec ((x (+ y 1)) (y 41)) x)", "uninitialized variable")
	mustVMError(t, "(letrec ((x 1) (y x)) y)", "uninitialized variable")
	mustVMError(t, "(letrec ((x x)) x)", "uninitialized variable")
	mustVMError(t, "(letrec ((x 1) (x 2)) x)", "duplicate")
	mustVMError(t, "(begin (letrec ((x 1)) (define y 2) (+ x y)) y)", "unbound variable")
	mustVMError(t, "(set! missing (/ 1 0))", "unbound variable")
	mustVMError(t, "(set! [missing _] (/ 1 0))", "unbound variable")
	mustVMError(t, "((lambda (a b) a) 1)", "wrong number of arguments")
	mustVMError(t, "((lambda (a . rest) a))", "too few arguments")
	mustVMError(t, "((lambda ([a b]) a) 1)", "destructuring: expected 2 values")
	mustVMError(t, "(define p (delay (force p))) (force p)", "cyclic promise")
	mustVMError(t, "(/ 1 0)", "division by zero")

	// Direct CompileCore rejects non-core syntax.
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CompileCore(parseExpr(t, "(let ((x 1)) x)"), env); err == nil || !strings.Contains(err.Error(), "non-core syntax") {
		t.Fatalf("expected non-core syntax error, got %v", err)
	}
}

func TestVMTailLoopMillion(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	// Self tail-recursive loop: 1,000,000 iterations in constant stack.
	code := `(let loop ((n 1000000) (acc 0))
	           (if (= n 0) acc (loop (- n 1) (+ acc 1))))`
	chunk, err := CompileSource("<tail>", code, env)
	if err != nil {
		t.Fatal(err)
	}
	vm := NewVM(chunk, env)
	maxDepth := 0
	for !vm.RunSteps(100000) {
		if d := vm.Depth(); d > maxDepth {
			maxDepth = d
		}
	}
	res, err := vm.Result()
	if err != nil {
		t.Fatalf("VM tail loop error: %v", err)
	}
	if Print(res) != "1000000" {
		t.Fatalf("tail loop result = %s, want 1000000", Print(res))
	}
	if maxDepth > 8 {
		t.Fatalf("tail loop stack grew to %d frames, expected O(1) <= 8", maxDepth)
	}

	// Mutually recursive tail loop: 1,000,000 iterations in constant stack.
	mutual := `(letrec ((a (lambda (n) (if (= n 0) #t (b (- n 1)))))
	                    (b (lambda (n) (if (= n 0) #f (a (- n 1))))))
	             (a 1000000))`
	res2, err := EvalVM(parseExpr(t, mutual), env)
	if err != nil || Print(res2) != "#t" {
		t.Fatalf("mutual tail loop = %v (%v), want #t", res2, err)
	}
}

func TestVMStepBudgetAndCancel(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}

	// Incremental RunSteps resume with single side effect.
	chunk, err := CompileSource("<resume>", "(begin (define n 0) (let loop ((i 200)) (if (= i 0) n (begin (set! n (+ n 1)) (loop (- i 1))))))", env)
	if err != nil {
		t.Fatal(err)
	}
	vm := NewVM(chunk, env)
	if vm.RunSteps(0) || vm.Done() {
		t.Fatal("RunSteps(0) should not finish")
	}
	pauses := 0
	for !vm.RunSteps(17) {
		pauses++
	}
	if pauses < 10 {
		t.Fatalf("expected multiple pauses, got %d", pauses)
	}
	res, err := vm.Result()
	if err != nil || Print(res) != "200" {
		t.Fatalf("resumed result = %v (%v), want 200", res, err)
	}

	// Synchronous cancellation of runaway loop.
	infChunk, err := CompileSource("<inf>", "(let loop () (loop))", env)
	if err != nil {
		t.Fatal(err)
	}
	infVM := NewVM(infChunk, env)
	if infVM.RunSteps(5000) || infVM.Done() {
		t.Fatal("infinite loop unexpectedly completed")
	}
	infVM.Cancel()
	if !infVM.Done() {
		t.Fatal("VM not done after Cancel()")
	}
	if _, err := infVM.Result(); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// Cancellation of runaway callback inside native map.
	mapChunk, err := CompileSource("<map-inf>", "(map (lambda (x) (let loop () (loop))) '(1 2 3))", env)
	if err != nil {
		t.Fatal(err)
	}
	mapVM := NewVM(mapChunk, env)
	if mapVM.RunSteps(2000) || mapVM.Done() {
		t.Fatal("map infinite loop unexpectedly completed")
	}
	mapVM.Cancel()
	if _, err := mapVM.Result(); !errors.Is(err, context.Canceled) {
		t.Fatalf("map cancel error = %v, want context.Canceled", err)
	}

	// Cancellation of a promise resets its state so it can be retried later.
	env2, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EvalVMSequence(parseSequence(t, "(define stop #f) (define p (delay (if stop 42 (let loop () (loop)))))"), env2); err != nil {
		t.Fatal(err)
	}
	forceChunk, err := CompileSource("<force>", "(force p)", env2)
	if err != nil {
		t.Fatal(err)
	}
	fvm := NewVM(forceChunk, env2)
	if fvm.RunSteps(5000) || fvm.Done() {
		t.Fatal("force loop unexpectedly completed")
	}
	fvm.Cancel()
	if _, err := fvm.Result(); !errors.Is(err, context.Canceled) {
		t.Fatalf("force cancel error = %v", err)
	}
	env2.Define("stop", Boolean(true))
	retryRes, err := EvalVM(parseExpr(t, "(force p)"), env2)
	if err != nil || Print(retryRes) != "42" {
		t.Fatalf("promise retry after cancel = %v (%v), want 42", retryRes, err)
	}

	// Concurrent cancellation from another goroutine (checked under -race).
	concVM := NewVM(infChunk, env)
	doneCh := make(chan error, 1)
	go func() {
		_, runErr := concVM.Run()
		doneCh <- runErr
	}()
	time.Sleep(5 * time.Millisecond)
	concVM.Cancel()
	if runErr := <-doneCh; !errors.Is(runErr, context.Canceled) {
		t.Fatalf("concurrent cancel error = %v, want context.Canceled", runErr)
	}

	// Context timeout cancellation.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	ctxVM := NewVM(infChunk, env)
	if _, err := ctxVM.RunContext(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunContext timeout error = %v, want context.DeadlineExceeded", err)
	}
}

func TestVMCrossChunkAndTreeWalkerInterop(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	// Define a closure in VM chunk 1.
	if _, err := EvalVM(parseExpr(t, "(define (vm-square x) (* x x))"), env); err != nil {
		t.Fatal(err)
	}
	// Call it from VM chunk 2.
	v, err := EvalVM(parseExpr(t, "(vm-square 7)"), env)
	if err != nil || Print(v) != "49" {
		t.Fatalf("cross-chunk VM call = %v (%v), want 49", v, err)
	}
	// Call VM closure from tree-walker Eval!
	twVal, err := NewMachine(parseExpr(t, "(map vm-square '(2 3 4))"), env).Run()
	if err != nil || Print(twVal) != "(listof 4 9 16)" {
		t.Fatalf("tree-walker calling VM closure = %v (%v)", twVal, err)
	}
}

func TestVMExamples(t *testing.T) {
	for _, tc := range []struct {
		file string
		want string
	}{
		{"../../examples/tree.scm", "42"},
		{"../../examples/desugar.scm", "42"},
		{"../../examples/syntax-case.scm", "42"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			data, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatal(err)
			}
			env, err := InitEnvironment()
			if err != nil {
				t.Fatal(err)
			}
			chunk, err := CompileSource(tc.file, string(data), env)
			if err != nil {
				t.Fatalf("CompileSource(%s): %v", tc.file, err)
			}
			res, err := NewVM(chunk, env).Run()
			if err != nil {
				t.Fatalf("VM(%s): %v", tc.file, err)
			}
			if Print(res) != tc.want {
				t.Fatalf("VM(%s) = %s, want %s", tc.file, Print(res), tc.want)
			}
		})
	}
}

func TestVMDisassemble(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	chunk, err := CompileSource("<dis>", "(define (add1 x) (+ x 1)) (add1 41)", env)
	if err != nil {
		t.Fatal(err)
	}
	out := chunk.Disassemble()
	if !strings.Contains(out, "<main>") || !strings.Contains(out, "<lambda>") {
		t.Fatalf("unexpected disassemble output:\n%s", out)
	}
}

// ============================================================================
// Benchmarks: Tree-Walker vs Bytecode VM
// ============================================================================

const benchFibCode = `
(define (fib n)
  (if (< n 2)
      n
      (+ (fib (- n 1)) (fib (- n 2)))))
(fib 20)
`

const benchTailLoopCode = `
(let loop ((n 50000) (acc 0))
  (if (= n 0)
      acc
      (loop (- n 1) (+ acc 1))))
`

const benchMapFoldCode = `
(define xs
  (let build ((i 500) (acc null))
    (if (= i 0) acc (build (- i 1) (cons i acc)))))
(define (make-scale k) (lambda (x) (+ (* x k) 1)))
(define f (make-scale 3))
(fold + 0 (filter (lambda (x) (= (remainder x 2) 0)) (map f xs)))
`

const benchClosuresCode = `
(define (compose2 f g) (lambda (x) (f (g x))))
(define (addk k) (lambda (x) (+ x k)))
(let loop ((n 10000) (acc 0))
  (if (= n 0)
      acc
      (let ((fn (compose2 (addk 1) (addk 2))))
        (loop (- n 1) (+ acc (fn 0))))))
`

func benchTreeWalker(b *testing.B, code, want string) {
	b.Helper()
	lexer := Lexer{input: code, file: "<bench>"}
	parser := Parser{tokens: lexer.GetToken()}
	exprs, err := parser.ParseSequence()
	if err != nil {
		b.Fatal(err)
	}
	env, err := InitEnvironment()
	if err != nil {
		b.Fatal(err)
	}
	// Warm up / verify expected result once.
	res, err := NewSequenceMachine(exprs, NewEnvironment(env)).Run()
	if err != nil || Print(res) != want {
		b.Fatalf("warmup got %v (%v), want %s", res, err, want)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := NewSequenceMachine(exprs, NewEnvironment(env)).Run()
		if err != nil {
			b.Fatal(err)
		}
		_ = res
	}
}

func benchBytecodeVM(b *testing.B, code, want string) {
	b.Helper()
	env, err := InitEnvironment()
	if err != nil {
		b.Fatal(err)
	}
	chunk, err := CompileSource("<bench>", code, env)
	if err != nil {
		b.Fatal(err)
	}
	// Warm up / verify expected result once.
	res, err := NewVM(chunk, NewEnvironment(env)).Run()
	if err != nil || Print(res) != want {
		b.Fatalf("warmup got %v (%v), want %s", res, err, want)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := NewVM(chunk, NewEnvironment(env)).Run()
		if err != nil {
			b.Fatal(err)
		}
		_ = res
	}
}

func BenchmarkTreeWalkerFib(b *testing.B) {
	benchTreeWalker(b, benchFibCode, "6765")
}

func BenchmarkBytecodeVMFib(b *testing.B) {
	benchBytecodeVM(b, benchFibCode, "6765")
}

func BenchmarkTreeWalkerTailLoop(b *testing.B) {
	benchTreeWalker(b, benchTailLoopCode, "50000")
}

func BenchmarkBytecodeVMTailLoop(b *testing.B) {
	benchBytecodeVM(b, benchTailLoopCode, "50000")
}

func BenchmarkTreeWalkerMapFold(b *testing.B) {
	benchTreeWalker(b, benchMapFoldCode, "187750")
}

func BenchmarkBytecodeVMMapFold(b *testing.B) {
	benchBytecodeVM(b, benchMapFoldCode, "187750")
}

func BenchmarkTreeWalkerClosures(b *testing.B) {
	benchTreeWalker(b, benchClosuresCode, "30000")
}

func BenchmarkBytecodeVMClosures(b *testing.B) {
	benchBytecodeVM(b, benchClosuresCode, "30000")
}

func TestFastLowerEquivalence(t *testing.T) {
	cases := []struct {
		code string
		want string
	}{
		{`(let ((x 10) (y 32)) (+ x y))`, `42`},
		{`(let loop ((n 5) (acc 0)) (if (= n 0) acc (loop (- n 1) (+ acc n))))`, `15`},
		{`(let* ((x 10) (x (+ x 5)) (y (* x 2))) (+ x y))`, `45`},
		{`(letrec ((even (lambda (n) (if (= n 0) #t (odd (- n 1))))) (odd (lambda (n) (if (= n 0) #f (even (- n 1)))))) (list (even 6) (odd 6)))`, `(listof #t #f)`},
		{`(list (cond) (cond (#f 1) (#f 2)) (cond (#f 1) (else (define a 40) (+ a 2))) (cond ((+ 20 22))) (cond (21 => (lambda (x) (* x 2)))))`, `(listof #f #f 42 42 42)`},
		{`(list (and) (and 42) (and #t 10 42) (and #t #f (/ 1 0)) (or) (or 42) (or #f 42 (/ 1 0)) (or #f #f 7))`, `(listof #t 42 42 #f #f 42 42 7)`},
		{`(begin (define (sum a . rest) (fold + a rest)) (sum 10 20 12))`, `42`},
		{`(let (([a _ b] (values 10 99 32))) (+ a b))`, `42`},
		{`(let loop (([a b] (values 10 32))) (+ a b))`, `42`},
		{`(let* ((a 10) (b (+ a 32))) b)`, `42`},
		// Keyword shadowing in local and top-level scopes
		{`((lambda (let) (let 41)) (lambda (x) (+ x 1)))`, `42`},
		{`(begin (define (and x) (+ x 1)) (and 41))`, `42`},
		{`(let ((cond (lambda (x) (* x 2)))) (cond 21))`, `42`},
		// Macro fallback paths (match, stream-cons, define-syntax)
		{`(match (list 10 20 12) [(list a b c) (+ a b c)] [_ 0])`, `42`},
		{`(stream-take (stream-cons 1 (stream-cons 2 null)) 2)`, `(listof 1 2)`},
		{`(begin (define-syntax add1 (syntax-rules () ((_ x) (+ x 1)))) (add1 41))`, `42`},
	}
	for _, tc := range cases {
		mustEvalEquiv(t, tc.code, tc.want)
	}

	// Verify fastLowerToCore directly reports ok=true for pure surface code and ok=false for macros.
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	pureExprs := parseSequence(t, `(define (f x) (cond ((= x 0) 0) (else (let ((y (* x 2))) (and (> y 0) y)))))`)
	if _, ok := fastLowerToCore(pureExprs[0], env); !ok {
		t.Fatal("expected fastLowerToCore to handle pure define/cond/let/and")
	}
	macroExprs := parseSequence(t, `(match 1 [1 42])`)
	if _, ok := fastLowerToCore(macroExprs[0], env); ok {
		t.Fatal("expected fastLowerToCore to fall back for macro (match)")
	}

	// Malformed syntax must still fail cleanly via ExpandCore fallback.
	for _, bad := range []string{`(let ((x 1) (x 2)) x)`, `(cond (else 1) (#t 2))`, `(if 1 2)`, `(lambda (x x) x)`} {
		if _, err := CompileSource("<bad>", bad, env); err == nil {
			t.Errorf("expected error compiling malformed %s", bad)
		}
	}
}
