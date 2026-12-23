package scheme

import (
	"bytes"
	"encoding/binary"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func compileSBCSource(t *testing.T, source string) (*VMChunk, *Environment) {
	t.Helper()
	env, err := InitEnvironment()
	if err != nil {
		t.Fatalf("InitEnvironment: %v", err)
	}
	exprs := parseSequence(t, source)
	chunk, err := CompileSequence(exprs, env)
	if err != nil {
		t.Fatalf("CompileSequence(%s): %v", source, err)
	}
	return chunk, env
}

func runSBCChunk(t *testing.T, chunk *VMChunk, env *Environment) string {
	t.Helper()
	res, err := NewVM(chunk, env).Run()
	if err != nil {
		t.Fatalf("VM.Run: %v", err)
	}
	out, err := formatValue(res)
	if err != nil {
		t.Fatalf("formatValue: %v", err)
	}
	return out
}

func TestSBCRoundTripExecution(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{
			name:   "nil and booleans",
			source: `(list '() #t #f)`,
			want:   `(listof (listof) #t #f)`,
		},
		{
			name:   "numbers exact and inexact",
			source: `(list 42 -17 1/3 123456789012345678901234567890 3.5 1+2i)`,
			want:   `(listof 42 -17 1/3 123456789012345678901234567890 3.5 1+2i)`,
		},
		{
			name:   "strings and CJK",
			source: `(list "hello" "こんにちは世界" (string-append "日本語" "テスト"))`,
			want:   `(listof hello こんにちは世界 日本語テスト)`,
		},
		{
			name:   "characters",
			source: `(list #\a #\space #\newline #\あ)`,
			want:   `(listof #\a #\space #\newline #\あ)`,
		},
		{
			name:   "symbols pairs lists vectors",
			source: `(list 'foo '(1 . 2) '(a (b c)) #(10 "二" #t ()))`,
			want:   `(listof 'foo (1 . 2) (listof 'a (listof 'b 'c)) #(10 二 #t (listof)))`,
		},
		{
			name: "closures and mutable upvalues",
			source: `
(define make-counter
  (lambda (start)
    (let ((n start))
      (lambda (step)
        (set! n (+ n step))
        n))))
(define c (make-counter 10))
(list (c 2) (c 5) (c -3))`,
			want: `(listof 12 17 14)`,
		},
		{
			name: "tail recursion",
			source: `
(define sum
  (lambda (n acc)
    (if (= n 0)
        acc
        (sum (- n 1) (+ acc n)))))
(sum 10000 0)`,
			want: `50005000`,
		},
		{
			name: "letrec mutual recursion",
			source: `
(letrec ((even? (lambda (n) (if (= n 0) #t (odd? (- n 1)))))
         (odd?  (lambda (n) (if (= n 0) #f (even? (- n 1))))))
  (list (even? 10) (odd? 10) (even? 7) (odd? 7)))`,
			want: `(listof #t #f #f #t)`,
		},
		{
			name: "rest parameters",
			source: `
(define collect (lambda (a b . rest) (list a b rest)))
(collect 1 2 3 4 5)`,
			want: `(listof 1 2 (listof 3 4 5))`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chunk, _ := compileSBCSource(t, tc.source)
			h := HashSBCSource(tc.source)

			data1, err := EncodeVMChunk(chunk, h)
			if err != nil {
				t.Fatalf("EncodeVMChunk: %v", err)
			}
			// Verify determinism
			data2, err := EncodeVMChunk(chunk, h)
			if err != nil {
				t.Fatalf("EncodeVMChunk (2nd): %v", err)
			}
			if !bytes.Equal(data1, data2) {
				t.Fatalf("EncodeVMChunk output is not deterministic")
			}

			decoded, err := DecodeVMChunk(data1, h)
			if err != nil {
				t.Fatalf("DecodeVMChunk: %v", err)
			}
			if decoded.main.chunk != decoded {
				t.Fatalf("decoded main proto chunk back-pointer mismatch")
			}
			for i, sub := range decoded.main.protos {
				if sub.chunk != decoded {
					t.Fatalf("decoded sub-proto[%d] chunk back-pointer mismatch", i)
				}
			}

			freshEnv, err := InitEnvironment()
			if err != nil {
				t.Fatalf("InitEnvironment(fresh): %v", err)
			}
			got := runSBCChunk(t, decoded, freshEnv)
			if got != tc.want {
				t.Fatalf("got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestSBCSyntaxConstRoundTrip(t *testing.T) {
	origin := &Origin{
		Span:   SourceSpan{File: "test.scm", Line: 3, Column: 5, Offset: 10, Length: 14},
		Macros: []string{"my-macro"},
		children: []*Origin{
			{Span: SourceSpan{File: "test.scm", Line: 3, Column: 6, Offset: 11, Length: 5}},
		},
	}
	sc := &vmSyntaxConst{
		datum:  makeList(Symbol{content: "hello"}, Symbol{content: "world"}),
		origin: origin,
	}
	chunk := &VMChunk{
		main: &VMProto{
			name:   "<main>",
			consts: []Expr{sc},
			code:   []uint32{encodeInst(opQuoteSyntax, 0), encodeInst(opReturn, 0)},
		},
	}
	data, err := EncodeVMChunk(chunk, 42)
	if err != nil {
		t.Fatalf("EncodeVMChunk: %v", err)
	}
	decoded, err := DecodeVMChunk(data, 42)
	if err != nil {
		t.Fatalf("DecodeVMChunk: %v", err)
	}
	gotSC, ok := decoded.main.consts[0].(*vmSyntaxConst)
	if !ok {
		t.Fatalf("expected *vmSyntaxConst, got %T", decoded.main.consts[0])
	}
	if gotSC.origin == nil || gotSC.origin.Span != origin.Span || len(gotSC.origin.Macros) != 1 || gotSC.origin.Macros[0] != "my-macro" || len(gotSC.origin.children) != 1 {
		t.Fatalf("origin mismatch: got %+v, want %+v", gotSC.origin, origin)
	}
	if got := Print(gotSC.datum); got != "(listof 'hello 'world)" {
		t.Fatalf("datum mismatch: got %s, want (listof 'hello 'world)", got)
	}
}

func TestSBCDecodeErrors(t *testing.T) {
	source := `(let ((x 42)) (+ x 1))`
	chunk, _ := compileSBCSource(t, source)
	h := HashSBCSource(source)
	valid, err := EncodeVMChunk(chunk, h)
	if err != nil {
		t.Fatalf("EncodeVMChunk: %v", err)
	}

	// Valid with expectedSourceHash == 0 skips hash check.
	if _, err := DecodeVMChunk(valid, 0); err != nil {
		t.Fatalf("DecodeVMChunk with hash 0 failed: %v", err)
	}

	// Wrong magic
	badMagic := append([]byte(nil), valid...)
	copy(badMagic[:4], "NOPE")
	if _, err := DecodeVMChunk(badMagic, h); err == nil || !strings.Contains(err.Error(), "magic") {
		t.Fatalf("expected magic error, got %v", err)
	}

	// Wrong version
	badVer := append([]byte(nil), valid...)
	binary.LittleEndian.PutUint32(badVer[4:8], 99)
	if _, err := DecodeVMChunk(badVer, h); err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("expected version error, got %v", err)
	}

	// Wrong source hash
	if _, err := DecodeVMChunk(valid, h^1); err == nil || !strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("expected hash mismatch error, got %v", err)
	}

	// Truncation at multiple offsets (including header and body)
	for _, cut := range []int{0, 3, 15, 16, len(valid) / 2, len(valid) - 1} {
		if _, err := DecodeVMChunk(valid[:cut], h); err == nil {
			t.Fatalf("expected error for truncated slice of length %d", cut)
		}
	}

	// Trailing garbage
	trailing := append(append([]byte(nil), valid...), 0xDE, 0xAD)
	if _, err := DecodeVMChunk(trailing, h); err == nil || !strings.Contains(err.Error(), "trailing") {
		t.Fatalf("expected trailing bytes error, got %v", err)
	}
}

func TestSBCEncodeErrors(t *testing.T) {
	if _, err := EncodeVMChunk(nil, 0); err == nil {
		t.Fatalf("expected error for nil VMChunk")
	}
	if _, err := EncodeVMChunk(&VMChunk{}, 0); err == nil {
		t.Fatalf("expected error for nil main proto")
	}

	// Unsupported constant type
	badConst := &VMChunk{
		main: &VMProto{
			name:   "<main>",
			consts: []Expr{Action{name: "oops"}},
		},
	}
	if _, err := EncodeVMChunk(badConst, 0); err == nil || !strings.Contains(err.Error(), "unsupported constant type") {
		t.Fatalf("expected unsupported constant type error, got %v", err)
	}

	// Marked symbol
	marked := &VMChunk{
		globals: []Symbol{{content: "x", mark: &syntaxMark{prefix: "m1:"}}},
		main:    &VMProto{name: "<main>"},
	}
	if _, err := EncodeVMChunk(marked, 0); err == nil || !strings.Contains(err.Error(), "marked symbol") {
		t.Fatalf("expected marked symbol error, got %v", err)
	}

	// Big negative rational & inexact complex round-trip sanity check
	neg := new(big.Rat).SetFrac(new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 200)), big.NewInt(7))
	numChunk := &VMChunk{
		main: &VMProto{
			name:   "<main>",
			consts: []Expr{rational(neg), Number{z: complex(-2.5, 4.25)}},
			code:   []uint32{encodeInst(opConst, 0), encodeInst(opReturn, 0)},
		},
	}
	raw, err := EncodeVMChunk(numChunk, 123)
	if err != nil {
		t.Fatalf("EncodeVMChunk(numChunk): %v", err)
	}
	dec, err := DecodeVMChunk(raw, 123)
	if err != nil {
		t.Fatalf("DecodeVMChunk(numChunk): %v", err)
	}
	gotRat := dec.main.consts[0].(Number)
	if !gotRat.exact() || gotRat.re.Cmp(neg) != 0 {
		t.Fatalf("exact rational mismatch: got %v, want %v", gotRat.re, neg)
	}
	gotC := dec.main.consts[1].(Number)
	if gotC.exact() || gotC.z != complex(-2.5, 4.25) {
		t.Fatalf("inexact complex mismatch: got %v", gotC.z)
	}
}

func TestSBCCacheSaveLoadAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	cachePath := filepath.Join(dir, "nested", "prog.sbc")
	source := `(define f (lambda (x) (* x x))) (f 9)`

	// Missing cache file
	if got, ok := LoadSBCCache(cachePath, source); ok || got != nil {
		t.Fatalf("expected miss for nonexistent cache file")
	}

	chunk, _ := compileSBCSource(t, source)
	if err := SaveSBCCache(cachePath, source, chunk); err != nil {
		t.Fatalf("SaveSBCCache: %v", err)
	}

	// Ensure no temp files left behind
	entries, err := os.ReadDir(filepath.Dir(cachePath))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != "prog.sbc" {
		t.Fatalf("unexpected files in cache dir: %v", entries)
	}

	// Load with matching source
	loaded, ok := LoadSBCCache(cachePath, source)
	if !ok || loaded == nil {
		t.Fatalf("LoadSBCCache failed for matching source")
	}
	freshEnv, err := InitEnvironment()
	if err != nil {
		t.Fatalf("InitEnvironment: %v", err)
	}
	if got := runSBCChunk(t, loaded, freshEnv); got != "81" {
		t.Fatalf("got %s, want 81", got)
	}

	// Invalidate on modified source
	if got, ok := LoadSBCCache(cachePath, source+" "); ok || got != nil {
		t.Fatalf("expected miss when source changes")
	}

	// Corrupt file returns (nil, false)
	if err := os.WriteFile(cachePath, []byte("corrupt"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if got, ok := LoadSBCCache(cachePath, source); ok || got != nil {
		t.Fatalf("expected miss for corrupt cache file")
	}
}
