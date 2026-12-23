package scheme

import (
	"math"
	"math/big"
	"strings"
	"testing"
)

func compileTestChunk(t *testing.T, code string) *VMChunk {
	t.Helper()
	env, err := InitEnvironment()
	if err != nil {
		t.Fatalf("InitEnvironment: %v", err)
	}
	exprs := parseSequence(t, code)
	if len(exprs) != 1 {
		t.Fatalf("expected 1 expression, got %d for %q", len(exprs), code)
	}
	chunk, err := CompileExpr(exprs[0], env)
	if err != nil {
		t.Fatalf("CompileExpr(%q): %v", code, err)
	}
	return chunk
}

func collectAllTypedOps(chunk *VMChunk) []typedOpKind {
	var all []typedOpKind
	for _, ops := range analyzeChunkTypedOps(chunk) {
		for _, k := range ops {
			if k != typedNone {
				all = append(all, k)
			}
		}
	}
	return all
}

func hasTypedOp(ops []typedOpKind, want typedOpKind) bool {
	for _, k := range ops {
		if k == want {
			return true
		}
	}
	return false
}

func TestBytecodeTyped_IntLetAndComparisons(t *testing.T) {
	cases := []struct {
		code string
		want typedOpKind
	}{
		{"(let ((x 10)) (+ x 1))", typedAddInt},
		{"(let ((x 10) (y 3)) (- x y))", typedSubInt},
		{"(let ((x 10)) (* x 2))", typedMulInt},
		{"(let ((i 0) (n 10)) (< i n))", typedLtInt},
		{"(let ((i 0) (n 10)) (<= i n))", typedLeInt},
		{"(let ((i 10) (n 0)) (> i n))", typedGtInt},
		{"(let ((i 10) (n 0)) (>= i n))", typedGeInt},
		{"(let ((i 0)) (= i 0))", typedEqInt},
	}

	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			chunk := compileTestChunk(t, tc.code)
			ops := collectAllTypedOps(chunk)
			if !hasTypedOp(ops, tc.want) {
				t.Fatalf("code %q: got typed ops %v, want %v\n%s", tc.code, ops, tc.want, chunk.Disassemble())
			}
			if got := countTypedFastOps(chunk); got != len(ops) {
				t.Fatalf("countTypedFastOps = %d, want %d", got, len(ops))
			}
		})
	}
}

func TestBytecodeTyped_ChainedArithmetic(t *testing.T) {
	code := "(let ((x 5) (y 7)) (< (+ (* x 2) (- y 1)) 20))"
	chunk := compileTestChunk(t, code)
	ops := collectAllTypedOps(chunk)
	for _, want := range []typedOpKind{typedMulInt, typedSubInt, typedAddInt, typedLtInt} {
		if !hasTypedOp(ops, want) {
			t.Errorf("missing expected typed op %v in %v", want, ops)
		}
	}
	summary := formatTypedOpSummary(chunk)
	if !strings.HasPrefix(summary, "typed-ops: 4 (") {
		t.Errorf("unexpected summary: %q", summary)
	}
}

func TestBytecodeTyped_FloatArithmetic(t *testing.T) {
	cases := []struct {
		code string
		want typedOpKind
	}{
		{"(let ((a 1.5) (b 2.5)) (+ a b))", typedAddFloat},
		{"(let ((a 5.0) (b 2.0)) (- a b))", typedSubFloat},
		{"(let ((a 2.0) (b 3.5)) (* a b))", typedMulFloat},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			chunk := compileTestChunk(t, tc.code)
			ops := collectAllTypedOps(chunk)
			if !hasTypedOp(ops, tc.want) {
				t.Fatalf("code %q: got typed ops %v, want %v", tc.code, ops, tc.want)
			}
		})
	}
}

func TestBytecodeTyped_ConservativeFallbacks(t *testing.T) {
	cases := []struct {
		name string
		code string
	}{
		{
			name: "unknown lambda parameter",
			code: "(lambda (x) (+ x 1))",
		},
		{
			name: "unknown lambda comparison",
			code: "(lambda (i n) (< i n))",
		},
		{
			name: "mutated local via set!",
			code: "(let ((x 1)) (set! x 2) (+ x 3))",
		},
		{
			name: "captured local boxed in closure",
			code: "(let ((x 1)) (let ((f (lambda () x))) (+ x 1)))",
		},
		{
			name: "mixed int and float stays typedNone",
			code: "(let ((x 1) (y 2.5)) (+ x y))",
		},
		{
			name: "mixed float and int sub stays typedNone",
			code: "(+ 1.0 2)",
		},
		{
			name: "exact rational is not bcTypeInt",
			code: "(+ 1/2 1)",
		},
		{
			name: "string append is not typedAddInt",
			code: `(+ "a" "b")`,
		},
		{
			name: "conflicting join point types",
			code: "(lambda (flag) (+ (if flag 1 2.0) 3))",
		},
		{
			name: "conflicting int and string join",
			code: `(lambda (flag) (+ (if flag 1 "x") 1))`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunk := compileTestChunk(t, tc.code)
			ops := collectAllTypedOps(chunk)
			if len(ops) != 0 {
				t.Fatalf("%s (%q): expected no typed ops, got %v", tc.name, tc.code, ops)
			}
			if got := countTypedFastOps(chunk); got != 0 {
				t.Fatalf("%s: countTypedFastOps = %d, want 0", tc.name, got)
			}
		})
	}
}

func TestBytecodeTyped_InferProtoLocalTypes(t *testing.T) {
	// Test direct synthetic proto covering all lattice kinds, boxed local, and parameter.
	p := &VMProto{
		name:      "synthetic",
		arity:     1,
		numLocals: 8,
		consts: []Expr{
			fastIntExpr(42),
			Number{z: complex(3.5, 0)},
			newString("hi"),
		},
		code: []uint32{
			// slot 0 is param -> always unknown
			encodeInst(opConst, 0),
			encodeInst(opSetLocal, 1), // int
			encodeInst(opConst, 1),
			encodeInst(opSetLocal, 2), // float
			encodeInst(opTrue, 0),
			encodeInst(opSetLocal, 3), // bool
			encodeInst(opConst, 2),
			encodeInst(opSetLocal, 4), // string
			encodeInst(opNil, 0),
			encodeInst(opSetLocal, 5), // nil
			encodeInst(opAllocCell, 6),
			encodeInst(opConst, 0),
			encodeInst(opSetLocal, 6), // boxed -> unknown
			encodeInst(opConst, 0),
			encodeInst(opSetLocal, 7), // int then float -> unknown
			encodeInst(opConst, 1),
			encodeInst(opSetLocal, 7),
			encodeInst(opGetLocal, 1),
			encodeInst(opReturn, 0),
		},
	}

	got := inferProtoLocalTypes(p, p.consts, nil, nil)
	want := []bcType{
		bcTypeUnknown, // 0: param
		bcTypeInt,     // 1: int
		bcTypeFloat,   // 2: float
		bcTypeBool,    // 3: bool
		bcTypeString,  // 4: string
		bcTypeNil,     // 5: nil
		bcTypeUnknown, // 6: boxed
		bcTypeUnknown, // 7: conflicting int & float
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("local[%d] = %v, want %v", i, got[i], want[i])
		}
	}
}

func TestBytecodeTyped_ApplyTypedBinaryOp(t *testing.T) {
	intExpr := func(v int64) Expr { return Number{re: big.NewRat(v, 1), im: zeroRat} }
	fltExpr := func(v float64) Expr { return Number{z: complex(v, 0)} }

	bigInt := new(big.Int).Lsh(big.NewInt(1), 100)
	bigExpr := Number{re: new(big.Rat).SetInt(bigInt), im: zeroRat}

	// Normal int ops must succeed and match execFastBinary.
	intCases := []struct {
		op   typedOpKind
		fk   fastOpKind
		a, b Expr
	}{
		{typedAddInt, fastAdd, intExpr(10), intExpr(25)},
		{typedAddInt, fastAdd, intExpr(-5), intExpr(5)},
		{typedSubInt, fastSub, intExpr(25), intExpr(10)},
		{typedSubInt, fastSub, intExpr(0), intExpr(10000)},
		{typedMulInt, fastMul, intExpr(6), intExpr(7)},
		{typedMulInt, fastMul, intExpr(0), intExpr(math.MaxInt64)},
		{typedMulInt, fastMul, intExpr(1_000_000_000), intExpr(1_000_000_000)},
		{typedLtInt, fastLt, intExpr(1), intExpr(2)},
		{typedLtInt, fastLt, intExpr(2), intExpr(2)},
		{typedLeInt, fastLe, intExpr(2), intExpr(2)},
		{typedLeInt, fastLe, intExpr(3), intExpr(2)},
		{typedGtInt, fastGt, intExpr(3), intExpr(2)},
		{typedGtInt, fastGt, intExpr(2), intExpr(3)},
		{typedGeInt, fastGe, intExpr(2), intExpr(2)},
		{typedGeInt, fastGe, intExpr(1), intExpr(2)},
		{typedEqInt, fastEqNum, intExpr(42), intExpr(42)},
		{typedEqInt, fastEqNum, intExpr(42), intExpr(43)},
	}
	for _, tc := range intCases {
		got, ok := applyTypedBinaryOp(tc.op, tc.a, tc.b)
		if !ok {
			t.Fatalf("applyTypedBinaryOp(%v, %s, %s) returned ok=false", tc.op, Print(tc.a), Print(tc.b))
		}
		want, err := execFastBinary(tc.fk, tc.a, tc.b)
		if err != nil {
			t.Fatalf("execFastBinary(%v) unexpected error: %v", tc.fk, err)
		}
		if Print(got) != Print(want) {
			t.Errorf("applyTypedBinaryOp(%v, %s, %s) = %s, want %s", tc.op, Print(tc.a), Print(tc.b), Print(got), Print(want))
		}
	}

	// Normal float ops must succeed and match execFastBinary.
	fltCases := []struct {
		op   typedOpKind
		fk   fastOpKind
		a, b Expr
	}{
		{typedAddFloat, fastAdd, fltExpr(1.5), fltExpr(2.25)},
		{typedSubFloat, fastSub, fltExpr(5.5), fltExpr(2.0)},
		{typedMulFloat, fastMul, fltExpr(3.0), fltExpr(4.5)},
	}
	for _, tc := range fltCases {
		got, ok := applyTypedBinaryOp(tc.op, tc.a, tc.b)
		if !ok {
			t.Fatalf("applyTypedBinaryOp(%v) returned ok=false", tc.op)
		}
		want, err := execFastBinary(tc.fk, tc.a, tc.b)
		if err != nil {
			t.Fatalf("execFastBinary(%v) unexpected error: %v", tc.fk, err)
		}
		if Print(got) != Print(want) {
			t.Errorf("applyTypedBinaryOp(%v) = %s, want %s", tc.op, Print(got), Print(want))
		}
	}

	// Overflow, bignum, mismatch, and non-finite float cases must return ok=false.
	fallbackCases := []struct {
		name string
		op   typedOpKind
		a, b Expr
	}{
		{"add overflow +", typedAddInt, intExpr(math.MaxInt64), intExpr(1)},
		{"add overflow -", typedAddInt, intExpr(math.MinInt64), intExpr(-1)},
		{"sub overflow +", typedSubInt, intExpr(math.MaxInt64), intExpr(-1)},
		{"sub overflow -", typedSubInt, intExpr(math.MinInt64), intExpr(1)},
		{"mul overflow Max*2", typedMulInt, intExpr(math.MaxInt64), intExpr(2)},
		{"mul overflow Min*-1", typedMulInt, intExpr(math.MinInt64), intExpr(-1)},
		{"bignum operand", typedAddInt, bigExpr, intExpr(1)},
		{"float in int op", typedAddInt, fltExpr(1.0), intExpr(1)},
		{"int in float op", typedAddFloat, intExpr(1), fltExpr(1.0)},
		{"complex in float op", typedAddFloat, Number{z: complex(1, 2)}, fltExpr(1.0)},
		{"string in int op", typedAddInt, newString("a"), newString("b")},
		{"float overflow to +Inf", typedMulFloat, fltExpr(1e308), fltExpr(10.0)},
		{"typedNone", typedNone, intExpr(1), intExpr(2)},
	}
	for _, tc := range fallbackCases {
		t.Run(tc.name, func(t *testing.T) {
			if got, ok := applyTypedBinaryOp(tc.op, tc.a, tc.b); ok {
				t.Fatalf("%s: expected ok=false, got (%s, true)", tc.name, Print(got))
			}
		})
	}
}

func TestBytecodeTyped_SummaryAndNilChunk(t *testing.T) {
	if got := countTypedFastOps(nil); got != 0 {
		t.Fatalf("countTypedFastOps(nil) = %d, want 0", got)
	}
	if got := formatTypedOpSummary(nil); got != "typed-ops: 0" {
		t.Fatalf("formatTypedOpSummary(nil) = %q, want %q", got, "typed-ops: 0")
	}
}
