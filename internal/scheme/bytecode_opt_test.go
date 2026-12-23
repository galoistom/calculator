package scheme

import (
	"math/big"
	"testing"
)

func testNum(v int64) Expr {
	return Number{re: big.NewRat(v, 1), im: zeroRat}
}

func totalInstCount(p *VMProto) int {
	if p == nil {
		return 0
	}
	n := len(p.code)
	for _, sub := range p.protos {
		n += totalInstCount(sub)
	}
	return n
}

func cloneProto(p *VMProto) *VMProto {
	if p == nil {
		return nil
	}
	cp := *p
	cp.code = append([]uint32(nil), p.code...)
	cp.consts = append([]Expr(nil), p.consts...)
	if len(p.protos) > 0 {
		cp.protos = make([]*VMProto, len(p.protos))
		for i, sub := range p.protos {
			cp.protos[i] = cloneProto(sub)
		}
	}
	return &cp
}

func cloneChunk(c *VMChunk) *VMChunk {
	if c == nil {
		return nil
	}
	cp := *c
	cp.main = cloneProto(c.main)
	return &cp
}

func attachChunk(p *VMProto, c *VMChunk) {
	if p == nil {
		return
	}
	p.chunk = c
	for _, sub := range p.protos {
		attachChunk(sub, c)
	}
}

func runChunkForTest(t *testing.T, chunk *VMChunk, env *Environment) string {
	t.Helper()
	if chunk != nil {
		attachChunk(chunk.main, chunk)
	}
	val, err := NewVM(chunk, env).Run()
	if err != nil {
		t.Fatalf("VM Run error: %v", err)
	}
	s, err := formatValue(val)
	if err != nil {
		t.Fatalf("formatValue error: %v", err)
	}
	return s
}

func TestBytecodeOptNilSafety(t *testing.T) {
	optimizeVMChunk(nil)
	optimizeVMChunk(&VMChunk{})
	optimizeVMProto(nil)
	optimizeVMProto(&VMProto{})
}

func TestBytecodeOptJumpThreading(t *testing.T) {
	// 0: opJump -> 2 (trampoline)
	// 1: opConst 0 (unreachable, value 99)
	// 2: opJump -> 4 (target)
	// 3: opConst 1 (unreachable, value 88)
	// 4: opConst 2 (value 42)
	// 5: opReturn
	code := []uint32{
		encodeSignedInst(opJump, 1), // target = 2
		encodeInst(opConst, 0),
		encodeSignedInst(opJump, 1), // target = 4
		encodeInst(opConst, 1),
		encodeInst(opConst, 2),
		encodeInst(opReturn, 0),
	}
	chunk := &VMChunk{
		main: &VMProto{
			name:   "<test-jump-thread>",
			code:   code,
			consts: []Expr{testNum(99), testNum(88), testNum(42)},
		},
	}

	unopt := cloneChunk(chunk)
	before := totalInstCount(chunk.main)
	want := runChunkForTest(t, unopt, nil)

	optimizeVMChunk(chunk)
	after := totalInstCount(chunk.main)
	got := runChunkForTest(t, chunk, nil)

	if got != want || got != "42" {
		t.Fatalf("got %q, want %q (expected 42)", got, want)
	}
	if after >= before {
		t.Fatalf("expected instruction count to shrink: before=%d after=%d", before, after)
	}

	// Test opJumpIfFalse -> opJump -> target for both true and false conditions.
	for _, cond := range []struct {
		op   vmOp
		want string
	}{
		{opTrue, "10"},
		{opFalse, "20"},
	} {
		c := &VMChunk{
			main: &VMProto{
				name: "<test-cond-thread>",
				code: []uint32{
					encodeInst(cond.op, 0),
					encodeSignedInst(opJumpIfFalse, 2), // target = 4 (trampoline)
					encodeInst(opConst, 0),             // 10
					encodeSignedInst(opJump, 2),        // target = 6
					encodeSignedInst(opJump, 0),        // 4: trampoline -> 5
					encodeInst(opConst, 1),             // 5: 20
					encodeInst(opReturn, 0),            // 6
				},
				consts: []Expr{testNum(10), testNum(20)},
			},
		}
		if res := runChunkForTest(t, cloneChunk(c), nil); res != cond.want {
			t.Fatalf("unopt cond %v: got %q, want %q", cond.op, res, cond.want)
		}
		optimizeVMChunk(c)
		if res := runChunkForTest(t, c, nil); res != cond.want {
			t.Fatalf("opt cond %v: got %q, want %q", cond.op, res, cond.want)
		}
	}
}

func TestBytecodeOptSelfLoopAndCycleSafety(t *testing.T) {
	// Self-loop: 0: opJump -> 0
	selfLoop := &VMChunk{
		main: &VMProto{
			name: "<self-loop>",
			code: []uint32{
				encodeSignedInst(opJump, -1),
			},
		},
	}
	optimizeVMChunk(selfLoop)
	if len(selfLoop.main.code) != 1 {
		t.Fatalf("expected self-loop length 1, got %d", len(selfLoop.main.code))
	}
	if vmOp(selfLoop.main.code[0]&0xff) != opJump || int(int32(selfLoop.main.code[0])>>8) != -1 {
		t.Fatalf("self-loop corrupted: %#x", selfLoop.main.code[0])
	}

	// 2-node cycle: 0: opJump -> 1, 1: opJump -> 2, 2: opJump -> 1
	cycle := &VMChunk{
		main: &VMProto{
			name: "<cycle>",
			code: []uint32{
				encodeSignedInst(opJump, 0),  // 0 -> 1
				encodeSignedInst(opJump, 0),  // 1 -> 2
				encodeSignedInst(opJump, -2), // 2 -> 1
			},
		},
	}
	optimizeVMChunk(cycle)
	if len(cycle.main.code) == 0 {
		t.Fatal("cycle was unexpectedly emptied")
	}
}

func TestBytecodeOptConstantBranchFolding(t *testing.T) {
	// Case 1: opTrue + opJumpIfFalse -> both eliminated.
	cTrue := &VMChunk{
		main: &VMProto{
			name: "<fold-true>",
			code: []uint32{
				encodeInst(opTrue, 0),
				encodeSignedInst(opJumpIfFalse, 2), // target = 4
				encodeInst(opConst, 0),             // 7
				encodeInst(opReturn, 0),
				encodeInst(opConst, 1), // 99
				encodeInst(opReturn, 0),
			},
			consts: []Expr{testNum(7), testNum(99)},
		},
	}
	before := totalInstCount(cTrue.main)
	want := runChunkForTest(t, cloneChunk(cTrue), nil)
	optimizeVMChunk(cTrue)
	if got := runChunkForTest(t, cTrue, nil); got != want || got != "7" {
		t.Fatalf("fold-true: got %q, want %q", got, want)
	}
	if after := totalInstCount(cTrue.main); after >= before {
		t.Fatalf("fold-true did not shrink: before=%d after=%d", before, after)
	}

	// Case 2: opFalse + opJumpIfFalse -> opJump, dead then-branch eliminated.
	cFalse := &VMChunk{
		main: &VMProto{
			name: "<fold-false>",
			code: []uint32{
				encodeInst(opFalse, 0),
				encodeSignedInst(opJumpIfFalse, 2), // target = 4
				encodeInst(opConst, 0),             // 7 (dead)
				encodeInst(opReturn, 0),            // (dead)
				encodeInst(opConst, 1),             // 99
				encodeInst(opReturn, 0),
			},
			consts: []Expr{testNum(7), testNum(99)},
		},
	}
	before = totalInstCount(cFalse.main)
	want = runChunkForTest(t, cloneChunk(cFalse), nil)
	optimizeVMChunk(cFalse)
	if got := runChunkForTest(t, cFalse, nil); got != want || got != "99" {
		t.Fatalf("fold-false: got %q, want %q", got, want)
	}
	if after := totalInstCount(cFalse.main); after >= before {
		t.Fatalf("fold-false did not shrink: before=%d after=%d", before, after)
	}

	// Case 3: opTrue followed by opJumpIfFalse that IS a jump target must NOT be folded.
	cTarget := &VMChunk{
		main: &VMProto{
			name: "<fold-target-guard>",
			code: []uint32{
				encodeInst(opFalse, 0),             // 0: push #f (to be popped at 3)
				encodeSignedInst(opJump, 1),        // 1: jump to 3 (opJumpIfFalse)
				encodeInst(opTrue, 0),              // 2: opTrue (preceding 3, unreachable)
				encodeSignedInst(opJumpIfFalse, 2), // 3: target! pops #f -> jumps to 6
				encodeInst(opConst, 0),             // 4: 111
				encodeInst(opReturn, 0),            // 5
				encodeInst(opConst, 1),             // 6: 222
				encodeInst(opReturn, 0),            // 7
			},
			consts: []Expr{testNum(111), testNum(222)},
		},
	}
	want = runChunkForTest(t, cloneChunk(cTarget), nil)
	optimizeVMChunk(cTarget)
	if got := runChunkForTest(t, cTarget, nil); got != want || got != "222" {
		t.Fatalf("fold-target-guard: got %q, want %q", got, want)
	}
}

func TestBytecodeOptDeadPushPopElimination(t *testing.T) {
	pushOps := []vmOp{opConst, opNil, opTrue, opFalse, opDup}
	for _, push := range pushOps {
		code := []uint32{
			encodeInst(opConst, 0), // base value 55 (needed for opDup)
			encodeInst(push, 0),
			encodeInst(opPop, 0),
			encodeInst(opReturn, 0),
		}
		chunk := &VMChunk{
			main: &VMProto{
				name:   "<dead-pair>",
				code:   code,
				consts: []Expr{testNum(55)},
			},
		}
		before := totalInstCount(chunk.main)
		want := runChunkForTest(t, cloneChunk(chunk), nil)
		optimizeVMChunk(chunk)
		after := totalInstCount(chunk.main)
		got := runChunkForTest(t, chunk, nil)
		if got != want || got != "55" {
			t.Fatalf("push=%v: got %q, want %q", push, got, want)
		}
		if after != before-2 {
			t.Fatalf("push=%v: expected len %d, got %d", push, before-2, after)
		}
	}

	// Chained dead pairs across multiple passes: opConst 1, opConst 2, opPop, opPop.
	chained := &VMChunk{
		main: &VMProto{
			name: "<chained-dead-pairs>",
			code: []uint32{
				encodeInst(opConst, 0), // 1
				encodeInst(opConst, 1), // 2
				encodeInst(opPop, 0),
				encodeInst(opPop, 0),
				encodeInst(opConst, 2), // 3
				encodeInst(opReturn, 0),
			},
			consts: []Expr{testNum(1), testNum(2), testNum(3)},
		},
	}
	before := totalInstCount(chained.main)
	want := runChunkForTest(t, cloneChunk(chained), nil)
	optimizeVMChunk(chained)
	if got := runChunkForTest(t, chained, nil); got != want || got != "3" {
		t.Fatalf("chained: got %q, want %q", got, want)
	}
	if after := totalInstCount(chained.main); after != before-4 {
		t.Fatalf("chained: expected len %d, got %d", before-4, after)
	}
}

func TestBytecodeOptJumpTargetPreservation(t *testing.T) {
	// opPop at PC 7 IS a live conditional jump target from PC 5,
	// so (opConst 2, opPop) at PC 6-7 must NOT be eliminated.
	for _, tc := range []struct {
		name string
		cond vmOp
		want string
	}{
		{"cond_true", opTrue, "20"},
		{"cond_false", opFalse, "10"},
	} {
		chunk := &VMChunk{
			main: &VMProto{
				name:      "<pop-target-" + tc.name + ">",
				numLocals: 1,
				code: []uint32{
					encodeInst(tc.cond, 0),             // 0: push cond
					encodeInst(opSetLocal, 0),          // 1: local[0] = cond
					encodeInst(opConst, 0),             // 2: push 10
					encodeInst(opConst, 1),             // 3: push 20
					encodeInst(opGetLocal, 0),          // 4: push local[0]
					encodeSignedInst(opJumpIfFalse, 1), // 5: jump to 7 (opPop!)
					encodeInst(opConst, 2),             // 6: push 30
					encodeInst(opPop, 0),               // 7: jump target! MUST be preserved
					encodeInst(opReturn, 0),            // 8: return top
				},
				consts: []Expr{testNum(10), testNum(20), testNum(30)},
			},
		}
		want := runChunkForTest(t, cloneChunk(chunk), nil)
		optimizeVMChunk(chunk)
		got := runChunkForTest(t, chunk, nil)
		if got != want || got != tc.want {
			t.Fatalf("%s: got %q, want %q (expected %q)", tc.name, got, want, tc.want)
		}
		hasPop := false
		for _, ins := range chunk.main.code {
			if vmOp(ins&0xff) == opPop {
				hasPop = true
			}
		}
		if !hasPop {
			t.Fatalf("%s: expected opPop jump target to be preserved, code=%v", tc.name, chunk.main.code)
		}
	}
}

func TestBytecodeOptZeroOffsetJumpElimination(t *testing.T) {
	chunk := &VMChunk{
		main: &VMProto{
			name: "<zero-jump>",
			code: []uint32{
				encodeInst(opConst, 0),      // 123
				encodeSignedInst(opJump, 0), // sarg == 0 -> fallthrough
				encodeInst(opReturn, 0),
			},
			consts: []Expr{testNum(123)},
		},
	}
	before := totalInstCount(chunk.main)
	want := runChunkForTest(t, cloneChunk(chunk), nil)
	optimizeVMChunk(chunk)
	after := totalInstCount(chunk.main)
	got := runChunkForTest(t, chunk, nil)
	if got != want || got != "123" {
		t.Fatalf("zero-jump: got %q, want %q", got, want)
	}
	if after != before-1 {
		t.Fatalf("zero-jump: expected len %d, got %d", before-1, after)
	}
}

func TestBytecodeOptUnreachableCodeElimination(t *testing.T) {
	for _, term := range []struct {
		name string
		ins  uint32
	}{
		{"return", encodeInst(opReturn, 0)},
		{"tailcall", encodeInst(opTailCall, 0)},
		{"jump", encodeSignedInst(opJump, 2)},
	} {
		chunk := &VMChunk{
			main: &VMProto{
				name: "<dce-" + term.name + ">",
				code: []uint32{
					encodeInst(opConst, 0),
					term.ins,
					encodeInst(opConst, 1), // dead
					encodeInst(opConst, 2), // dead
					encodeInst(opConst, 0), // alive if jump target
					encodeInst(opReturn, 0),
				},
				consts: []Expr{testNum(5), testNum(6), testNum(7)},
			},
		}
		before := len(chunk.main.code)
		optimizeVMChunk(chunk)
		after := len(chunk.main.code)
		if after >= before {
			t.Fatalf("dce-%s: expected code to shrink, before=%d after=%d", term.name, before, after)
		}
		if term.name == "jump" {
			got := runChunkForTest(t, chunk, nil)
			if got != "5" {
				t.Fatalf("dce-jump: got %q, want 5", got)
			}
		}
	}
}

func TestBytecodeOptNestedProtoRecursion(t *testing.T) {
	sub := &VMProto{
		name: "<sub-lambda>",
		code: []uint32{
			encodeInst(opConst, 0),
			encodeInst(opPop, 0),
			encodeInst(opTrue, 0),
			encodeSignedInst(opJumpIfFalse, 1),
			encodeInst(opConst, 1), // 9
			encodeInst(opReturn, 0),
			encodeInst(opConst, 2), // 10
			encodeInst(opReturn, 0),
		},
		consts: []Expr{testNum(0), testNum(9), testNum(10)},
	}
	main := &VMProto{
		name: "<main>",
		code: []uint32{
			encodeInst(opClosure, 0),
			encodeInst(opCall, 0),
			encodeInst(opReturn, 0),
		},
		protos: []*VMProto{sub},
	}
	chunk := &VMChunk{main: main}
	beforeSub := len(sub.code)
	want := runChunkForTest(t, cloneChunk(chunk), nil)
	optimizeVMChunk(chunk)
	afterSub := len(chunk.main.protos[0].code)
	got := runChunkForTest(t, chunk, nil)
	if got != want || got != "9" {
		t.Fatalf("nested proto: got %q, want %q", got, want)
	}
	if afterSub >= beforeSub {
		t.Fatalf("nested proto did not shrink: before=%d after=%d", beforeSub, afterSub)
	}
}

func TestBytecodeOptSchemePrograms(t *testing.T) {
	cases := []struct {
		name       string
		code       string
		want       string
		mustShrink bool
	}{
		{
			name:       "if_true",
			code:       `(if #t 42 99)`,
			want:       "42",
			mustShrink: true,
		},
		{
			name:       "if_false",
			code:       `(if #f 42 99)`,
			want:       "99",
			mustShrink: true,
		},
		{
			name:       "nested_begin_dead_consts",
			code:       `(begin 1 2 (begin 'a #t #f) (+ 3 4))`,
			want:       "7",
			mustShrink: true,
		},
		{
			name:       "cond_constant",
			code:       `(cond (#f 1) (#f 2) (#t 3) (else 4))`,
			want:       "3",
			mustShrink: true,
		},
		{
			name:       "loop_sum",
			code:       `(let loop ((i 10) (acc 0)) (if (= i 0) acc (loop (- i 1) (+ acc i))))`,
			want:       "55",
			mustShrink: false,
		},
		{
			name:       "nested_lambda_dead_code",
			code:       `((lambda (x) (begin 1 2 (if #t (+ x 10) 999))) 5)`,
			want:       "15",
			mustShrink: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, err := InitEnvironment()
			if err != nil {
				t.Fatalf("InitEnvironment: %v", err)
			}
			seq := parseSequence(t, tc.code)
			if len(seq) != 1 {
				t.Fatalf("expected 1 expr, got %d", len(seq))
			}
			chunk, err := CompileExpr(seq[0], env)
			if err != nil {
				t.Fatalf("CompileExpr(%q): %v", tc.code, err)
			}

			before := totalInstCount(chunk.main)
			envUnopt, err := InitEnvironment()
			if err != nil {
				t.Fatalf("InitEnvironment(unopt): %v", err)
			}
			want := runChunkForTest(t, cloneChunk(chunk), envUnopt)

			optimizeVMChunk(chunk)
			after := totalInstCount(chunk.main)
			envOpt, err := InitEnvironment()
			if err != nil {
				t.Fatalf("InitEnvironment(opt): %v", err)
			}
			got := runChunkForTest(t, chunk, envOpt)

			if want != tc.want {
				t.Fatalf("unopt got %q, want %q", want, tc.want)
			}
			if got != want {
				t.Fatalf("opt got %q, unopt got %q", got, want)
			}
			if after != before {
				t.Fatalf("expected optimizeVMChunk to be idempotent after CompileCore: before=%d after=%d", before, after)
			}
		})
	}
}
