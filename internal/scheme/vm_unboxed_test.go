package scheme

import (
	"math"
	"math/big"
	"testing"
	"time"
)

func TestVMUnboxedValRoundTrip(t *testing.T) {
	// int64 -> unboxed vmValInt (no ref pointer)
	v := vmValFromExpr(integer(42))
	if v.tag != vmValInt || v.ref != nil || int64(v.num) != 42 {
		t.Fatalf("expected unboxed int 42, got %+v", v)
	}
	if Print(v.toExpr()) != "42" {
		t.Fatalf("round-trip int got %s, want 42", Print(v.toExpr()))
	}

	// float64 -> unboxed vmValFloat (no ref pointer)
	f := vmValFromExpr(Number{z: complex(3.5, 0)})
	if f.tag != vmValFloat || f.ref != nil || math.Float64frombits(f.num) != 3.5 {
		t.Fatalf("expected unboxed float 3.5, got %+v", f)
	}
	if Print(f.toExpr()) != "3.5" {
		t.Fatalf("round-trip float got %s, want 3.5", Print(f.toExpr()))
	}

	// bool -> unboxed vmValBool (no ref pointer)
	bt := vmValFromExpr(Boolean(true))
	bf := vmValFromExpr(Boolean(false))
	if bt.tag != vmValBool || bt.ref != nil || bt.isFalse() {
		t.Fatalf("expected unboxed #t, got %+v", bt)
	}
	if bf.tag != vmValBool || bf.ref != nil || !bf.isFalse() {
		t.Fatalf("expected unboxed #f, got %+v", bf)
	}

	// Bignum stays boxed vmValExpr.
	bigN := new(big.Int).Lsh(big.NewInt(1), 100)
	bn := vmValFromExpr(rational(new(big.Rat).SetInt(bigN)))
	if bn.tag != vmValExpr {
		t.Fatalf("expected bignum to stay boxed, got tag=%d", bn.tag)
	}

	// Rational stays boxed vmValExpr.
	rn := vmValFromExpr(rational(big.NewRat(1, 3)))
	if rn.tag != vmValExpr {
		t.Fatalf("expected rational 1/3 to stay boxed, got tag=%d", rn.tag)
	}

	// Complex stays boxed vmValExpr.
	cn := vmValFromExpr(Number{z: complex(1, 2)})
	if cn.tag != vmValExpr {
		t.Fatalf("expected complex to stay boxed, got tag=%d", cn.tag)
	}
}

func TestVMUnboxedOverflowAndNonFiniteFallback(t *testing.T) {
	maxI := vmValFromInt(math.MaxInt64)
	minI := vmValFromInt(math.MinInt64)
	one := vmValFromInt(1)
	two := vmValFromInt(2)
	negOne := vmValFromInt(-1)

	if _, ok := execUnboxedBinary(fastAdd, maxI, one); ok {
		t.Fatal("MaxInt64 + 1 must fall back to big.Rat")
	}
	if _, ok := execUnboxedBinary(fastSub, minI, one); ok {
		t.Fatal("MinInt64 - 1 must fall back to big.Rat")
	}
	if _, ok := execUnboxedBinary(fastMul, maxI, two); ok {
		t.Fatal("MaxInt64 * 2 must fall back to big.Rat")
	}
	if _, ok := execUnboxedBinary(fastMul, minI, negOne); ok {
		t.Fatal("MinInt64 * -1 must fall back to big.Rat")
	}
	if _, ok := execUnboxedTypedBinary(typedAddFloat, vmValFromFloat(math.MaxFloat64), vmValFromFloat(math.MaxFloat64)); ok {
		t.Fatal("float overflow to +Inf must fall back")
	}
}

func TestVMUnboxedNumericProgramsAndBench(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "sum_loop_200k",
			src:  `(begin (define (sum i acc) (if (= i 0) acc (sum (- i 1) (+ acc i)))) (sum 200000 0))`,
			want: "20000100000",
		},
		{
			name: "fib_26",
			src:  `(begin (define (fib n) (if (< n 2) n (+ (fib (- n 1)) (fib (- n 2))))) (fib 26))`,
			want: "121393",
		},
		{
			name: "float_loop_200k",
			src:  `(begin (define (fsum i acc) (if (= i 0) acc (fsum (- i 1) (+ acc 1.5)))) (fsum 200000 0.0))`,
			want: "300000.0",
		},
		{
			name: "int_overflow_exact",
			src:  `(+ 9223372036854775807 1)`,
			want: "9223372036854775808",
		},
		{
			name: "callcc_unboxed_int",
			src:  `(+ 10 (call/cc (lambda (k) (+ 1 (k 32)))))`,
			want: "42",
		},
		{
			name: "map_fold_unboxed",
			src:  `(fold + 0 (map (lambda (x) (* x x)) '(1 2 3 4 5)))`,
			want: "55",
		},
	}
	for _, tc := range cases {
		env, err := InitEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		chunk, err := CompileSource(tc.name, tc.src, env)
		if err != nil {
			t.Fatal(err)
		}
		// Warmup
		res, err := NewVM(chunk, env).Run()
		if err != nil {
			t.Fatalf("%s warmup: %v", tc.name, err)
		}
		start := time.Now()
		res, err = NewVM(chunk, env).Run()
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		got := Print(res)
		if got != tc.want {
			t.Fatalf("%s = %s, want %s", tc.name, got, tc.want)
		}
		t.Logf("  %-20s %8.2f ms  result=%s", tc.name, float64(elapsed.Microseconds())/1000, got)
	}
}

func TestFlatClosuresPreserveMutatedAndReadOnlySemantics(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "multi_flat_upvalues_over_inline_cap",
			src: `
(define (make4 a b c d)
  (lambda (x) (+ a (+ b (+ c (+ d x))))))
((make4 1 2 3 4) 32)`,
			want: "42",
		},
		{
			name: "nested_readonly_and_mutated_mixed",
			src: `
(define (mk x y)
  (let ((acc 0))
    (list
      (lambda (d) (set! acc (+ acc (+ x d))) acc)
      (lambda () (lambda () (+ y acc))))))
(let* ((pair (mk 10 2))
       (inc (car pair))
       (read (car (cdr pair))))
  (inc 5)
  ((read)))`,
			want: "17",
		},
		{
			name: "let_loop_capture_fresh_per_iteration",
			src: `
(let loop ((i 3) (fns null))
  (if (= i 0)
      (map (lambda (f) (f)) fns)
      (loop (- i 1) (cons (lambda () (* i 10)) fns))))`,
			want: "(listof 10 20 30)",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := InitEnvironment()
			if err != nil {
				t.Fatal(err)
			}
			chunk, err := CompileSource(tc.name, tc.src, env)
			if err != nil {
				t.Fatal(err)
			}
			res, err := NewVM(chunk, env).Run()
			if err != nil {
				t.Fatalf("run failed: %v", err)
			}
			if got := Print(res); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestSelfTailLoopLoweringAndCancel(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	// Swap parameters (a -> b, b -> (+ a b)) across self-tail loop iterations.
	src := `
(let loop ((n 12) (a 0) (b 1))
  (if (= n 0)
      a
      (loop (- n 1) b (+ a b))))`
	chunk, err := CompileSource("self_loop", src, env)
	if err != nil {
		t.Fatal(err)
	}
	res, err := NewVM(chunk, env).Run()
	if err != nil {
		t.Fatalf("self loop run failed: %v", err)
	}
	if got := Print(res); got != "144" {
		t.Fatalf("fib(12) via self loop = %s, want 144", got)
	}

	// Verify infinite self-tail loop remains interruptible via RunSteps budget + Cancel.
	infChunk, err := CompileSource("inf_loop", `(let loop ((n 0)) (loop (+ n 1)))`, env)
	if err != nil {
		t.Fatal(err)
	}
	vm := NewVM(infChunk, env)
	if vm.RunSteps(500) {
		t.Fatal("expected infinite self loop not to finish in 500 steps")
	}
	vm.Cancel()
	if !vm.Done() {
		t.Fatal("expected Cancel to mark VM done")
	}
}

func TestExtendedFastPrimitivesAndDeopt(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "unary_fast_ops",
			src:  `(list (length '(a b c d)) (string-length "hello") (vector-length #(1 2 3)) (abs -42) (abs -2.5))`,
			want: `(listof 4 5 3 42 2.5)`,
		},
		{
			name: "binary_int_and_div_exact_rational",
			src:  `(list (quotient -17 5) (remainder -17 5) (modulo -17 5) (/ 84 2) (/ 1 3) (/ 5.0 2.0) (eqv? 42 42))`,
			want: `(listof -3 -2 3 42 1/3 2.5 #t)`,
		},
		{
			name: "vector_string_ref",
			src:  `(list (string-ref "abc" 1) (vector-ref #(10 20 30) 2))`,
			want: `(listof #\b 30)`,
		},
		{
			name: "redefine_fast_op_deopt",
			src: `
(begin
  (define (calc a b) (remainder a b))
  (define first (calc 10 3))
  (define remainder +)
  (define second (calc 10 3))
  (list first second))`,
			want: `(listof 1 13)`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := InitEnvironment()
			if err != nil {
				t.Fatal(err)
			}
			chunk, err := CompileSource(tc.name, tc.src, env)
			if err != nil {
				t.Fatal(err)
			}
			res, err := NewVM(chunk, env).Run()
			if err != nil {
				t.Fatalf("run failed: %v", err)
			}
			if got := Print(res); got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}
