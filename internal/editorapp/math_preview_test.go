package editorapp

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"calculator/editor"
	"calculator/internal/scheme"
)

func TestScanMathFormulasInlineDollars(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{
			name: "cjk price and math",
			src:  "价格 $5 与 $x$ 的和",
			want: []string{"x"},
		},
		{
			name: "english price and math",
			src:  "price $5 and $x$ plus $y+1$",
			want: []string{"x", "y+1"},
		},
		{
			name: "escaped dollar before math",
			src:  `cost \$5 and $x$`,
			want: []string{"x"},
		},
		{
			name: "escaped dollar inside math",
			src:  `$\$5$ and $y$`,
			want: []string{`\$5`, "y"},
		},
		{
			name: "even backslashes unescaped dollar",
			src:  `foo \\$x$ bar`,
			want: []string{"x"},
		},
		{
			name: "reject leading or trailing whitespace",
			src:  "$ a$ and $b $ and $ $ and $ok$",
			want: []string{"ok"},
		},
		{
			name: "reject cross-line single dollar",
			src:  "line one $a + \nb$ line two\n$c$",
			want: []string{"c"},
		},
		{
			name: "multiple inline formulas same line",
			src:  "Let $a=1$, $b = 2$, and $c~d$.",
			want: []string{"a=1", "b = 2", "c~d"},
		},
		{
			name: "inline matrix in dollar",
			src:  `Matrix $\begin{pmatrix} 1 & 2 \end{pmatrix}$ here`,
			want: []string{`\begin{pmatrix} 1 & 2 \end{pmatrix}`},
		},
		{
			name: "trailing double backslash in dollar",
			src:  "$a\\\\$ and \\`$k$\\`",
			want: []string{`a\\`, `k`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spans := ScanMathFormulas(tc.src)
			var got []string
			for _, sp := range spans {
				got = append(got, sp.Formula)
				if !sp.Inline || sp.Centered {
					t.Fatalf("expected Inline=true Centered=false for %+v", sp)
				}
				if tc.src[sp.Start:sp.End] != sp.Raw {
					t.Fatalf("raw mismatch: src[%d:%d]=%q vs %q", sp.Start, sp.End, tc.src[sp.Start:sp.End], sp.Raw)
				}
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %q (%+v), want %q", got, spans, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("formula[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestScanMathFormulasDisplayAndCentering(t *testing.T) {
	src := strings.Join([]string{
		`Inline \(a+b\) and inline $$c+d$$ here.`,
		`$$e = mc^2$$`,
		`  \[`,
		`  \int_0^1 x^2\,dx`,
		`  \]  `,
		`\begin{equation}`,
		`\begin{pmatrix} 1 & 0 \\ 0 & 1 \end{pmatrix}`,
		`\end{equation}`,
		`Prefix \begin{align} x &= 1 \end{align}`,
		`\begin{document} ignored wrapper $z$ \end{document}`,
		`$$\text{price } $5 \text{ ok}$$`,
	}, "\n")

	spans := ScanMathFormulas(src)
	type expect struct {
		kind     MathFormulaKind
		formula  string
		inline   bool
		centered bool
	}
	want := []expect{
		{MathKindParen, `a+b`, true, false},
		{MathKindDoubleDollar, `c+d`, false, false},
		{MathKindDoubleDollar, `e = mc^2`, false, true},
		{MathKindBracket, "\n  \\int_0^1 x^2\\,dx\n  ", false, true},
		{MathKindEnv, "\\begin{equation}\n\\begin{pmatrix} 1 & 0 \\\\ 0 & 1 \\end{pmatrix}\n\\end{equation}", false, true},
		{MathKindEnv, `\begin{align} x &= 1 \end{align}`, false, false},
		{MathKindDollar, `z`, true, false},
		{MathKindDoubleDollar, `\text{price } $5 \text{ ok}`, false, true},
	}

	if len(spans) != len(want) {
		t.Fatalf("len(spans) = %d, want %d\nspans: %+v", len(spans), len(want), spans)
	}
	for i, w := range want {
		g := spans[i]
		if g.Kind != w.kind || g.Formula != w.formula || g.Inline != w.inline || g.Centered != w.centered {
			t.Fatalf("span[%d] = %+v, want %+v", i, g, w)
		}
	}
}

func TestScanMathFormulasIgnoresCodeBlocksAndInlineCode(t *testing.T) {
	src := strings.Join([]string{
		"```latex",
		"$in_md_fence$",
		"$$display_fence$$",
		"```",
		"",
		"~~~",
		`\(tilde_fence\)`,
		"~~~",
		"",
		"#+begin_src emacs-lisp",
		"(message \"$in_org_src$\")",
		"#+END_SRC",
		"",
		"Inline ``$backtick2$`` and `$backtick1$` and ~$org_tilde$~ and =$org_eq$= and 公式=$cjk_eq$=后.",
		"Valid $a = 1$ and $b=2$ plus $real$.",
	}, "\n")

	spans := ScanMathFormulas(src)
	want := []string{"a = 1", "b=2", "real"}
	if len(spans) != len(want) {
		t.Fatalf("got %d spans %+v, want %v", len(spans), spans, want)
	}
	for i, w := range want {
		if spans[i].Formula != w {
			t.Fatalf("span[%d] = %q, want %q", i, spans[i].Formula, w)
		}
	}

	// ScanMathFormulasInRange inside a fenced code block must still ignore it.
	fenceInnerStart := strings.Index(src, "$in_md_fence$")
	fenceInnerEnd := fenceInnerStart + len("$in_md_fence$")
	if inside := ScanMathFormulasInRange(src, fenceInnerStart, fenceInnerEnd); len(inside) != 0 {
		t.Fatalf("expected 0 formulas inside fenced block range, got %+v", inside)
	}

	// Range containing $b=2$ only.
	bStart := strings.Index(src, "$b=2$")
	bEnd := bStart + len("$b=2$")
	ranged := ScanMathFormulasInRange(src, bStart, bEnd)
	if len(ranged) != 1 || ranged[0].Formula != "b=2" || ranged[0].Start != bStart || ranged[0].End != bEnd {
		t.Fatalf("ranged = %+v, want b=2 at [%d,%d)", ranged, bStart, bEnd)
	}

	// FindMathFormulaAt
	if sp, ok := FindMathFormulaAt(src, bStart+2); !ok || sp.Formula != "b=2" {
		t.Fatalf("FindMathFormulaAt inside = %+v, %v", sp, ok)
	}
	if _, ok := FindMathFormulaAt(src, fenceInnerStart+2); ok {
		t.Fatalf("expected no formula at code-block offset")
	}
}

func TestMathCacheKeyDeterminismAndSensitivity(t *testing.T) {
	base := MathCacheKey("x^2", true, 1.0, "#f8f8f2", 16, 8, 9, 19)
	if len(base) != 64 {
		t.Fatalf("expected 64-char sha256 hex, got %d (%q)", len(base), base)
	}
	if again := MathCacheKey("x^2", true, 1.0, "#F8F8F2", 16, 8, 9, 19); again != base {
		t.Fatalf("expected case-insensitive fgHex match: %q vs %q", again, base)
	}
	variants := []string{
		MathCacheKey("x^3", true, 1.0, "#f8f8f2", 16, 8, 9, 19),
		MathCacheKey("x^2", false, 1.0, "#f8f8f2", 16, 8, 9, 19),
		MathCacheKey("x^2", true, 1.5, "#f8f8f2", 16, 8, 9, 19),
		MathCacheKey("x^2", true, 1.0, "#ffffff", 16, 8, 9, 19),
		MathCacheKey("x^2", true, 1.0, "#f8f8f2", 18, 8, 9, 19),
		MathCacheKey("x^2", true, 1.0, "#f8f8f2", 16, 9, 9, 19),
		MathCacheKey("x^2", true, 1.0, "#f8f8f2", 16, 8, 10, 19),
		MathCacheKey("x^2", true, 1.0, "#f8f8f2", 16, 8, 9, 20),
	}
	for i, v := range variants {
		if v == base {
			t.Fatalf("variant %d collided with base cache key", i)
		}
	}
}

func TestMathPreviewDaemonMockProtocolAndAutoRestart(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock test")
	}
	dir := t.TempDir()
	countFile := filepath.Join(dir, "count")
	scriptPath := filepath.Join(dir, "mock-math-preview.sh")
	script := `#!/bin/sh
echo "stderr noise should be ignored" >&2
count=0
if [ -f "` + countFile + `" ]; then
  count=$(cat "` + countFile + `")
fi
count=$((count + 1))
echo "$count" > "` + countFile + `"

while IFS= read -r line; do
  id=$(printf '%s\n' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  payload=$(printf '%s\n' "$line" | sed -n 's/.*"payload":"\([^"]*\)".*/\1/p')
  case "$payload" in
    crash)
      exit 1
      ;;
    badtex)
      printf '{"id":%s,"type":"error","payload":"Undefined control sequence"}\n' "$id"
      ;;
    *)
      printf '{"id":%s,"type":"svg","payload":"<svg data-id=\\"%s\\">%s</svg>"}\n' "$id" "$id" "$payload"
      ;;
  esac
done
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	d := NewMathPreviewDaemon(MathPreviewDaemonConfig{Command: scriptPath})
	defer d.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Normal inline render
	svg1, err := d.RenderSVG(ctx, MathPreviewRequest{Payload: "x^2", Inline: true})
	if err != nil {
		t.Fatalf("RenderSVG 1 failed: %v", err)
	}
	if !strings.Contains(svg1, "<svg") || !strings.Contains(svg1, "x^2") {
		t.Fatalf("unexpected svg1: %q", svg1)
	}

	// 2. Error response
	if _, err := d.RenderSVG(ctx, MathPreviewRequest{Payload: "badtex", Inline: false}); err == nil || !strings.Contains(err.Error(), "Undefined control sequence") {
		t.Fatalf("expected math-preview error, got %v", err)
	}

	// 3. Crash triggers automatic restart and subsequent request succeeds
	if _, err := d.RenderSVG(ctx, MathPreviewRequest{Payload: "crash", Inline: true}); err == nil {
		t.Fatalf("expected error on crash payload")
	}
	svg2, err := d.RenderSVG(ctx, MathPreviewRequest{Payload: "y^2", Inline: true})
	if err != nil {
		t.Fatalf("RenderSVG after crash failed: %v", err)
	}
	if !strings.Contains(svg2, "y^2") {
		t.Fatalf("unexpected svg2 after restart: %q", svg2)
	}
	if d.Restarts() < 1 {
		t.Fatalf("expected Restarts() >= 1, got %d", d.Restarts())
	}

	// 4. Close shuts down cleanly and rejects new requests
	if err := d.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if d.Alive() {
		t.Fatalf("expected Alive() false after Close")
	}
	if _, err := d.RenderSVG(ctx, MathPreviewRequest{Payload: "z"}); err != ErrMathPreviewClosed {
		t.Fatalf("expected ErrMathPreviewClosed after Close, got %v", err)
	}
}

func TestMathPreviewDaemonRealBinaryIfPresent(t *testing.T) {
	bin := ResolveMathPreviewBinary()
	if bin == "" {
		t.Skip("math-preview binary not accessible in current environment")
	}
	d := NewMathPreviewDaemon(MathPreviewDaemonConfig{Command: bin})
	defer d.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	svg, err := d.RenderSVG(ctx, MathPreviewRequest{
		Payload: `E = mc^2`,
		Inline:  true,
		Scale:   1.0,
	})
	if err != nil {
		t.Fatalf("real math-preview RenderSVG failed: %v", err)
	}
	if !strings.Contains(svg, "<svg") {
		t.Fatalf("expected SVG markup, got %q", svg)
	}
}

func TestMathPreviewDebounceRevisionGuardAndAfterChangeHook(t *testing.T) {
	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("notes.org", "$x$"), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	defer app.closeMathPreviewState()

	buf := app.Session().ActiveBuffer()
	app.setMathPreviewDebounceDelay(20 * time.Millisecond)
	app.setMathPreviewEnabled(buf, true)

	var mu sync.Mutex
	var appliedRevs []uint64

	// Schedule debounce at rev 0, then mutate buffer before timer fires -> rev 0 MUST be discarded.
	app.scheduleMathPreviewDebounce(buf, func(rev uint64) {
		mu.Lock()
		appliedRevs = append(appliedRevs, rev)
		mu.Unlock()
	})
	buf.Insert(buf.Len(), " + $y$")
	rev1 := buf.Revision()
	app.scheduleMathPreviewDebounce(buf, func(rev uint64) {
		mu.Lock()
		appliedRevs = append(appliedRevs, rev)
		mu.Unlock()
	})

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		app.Session().DrainEvents()
		mu.Lock()
		n := len(appliedRevs)
		mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(35 * time.Millisecond)
	app.Session().DrainEvents()

	mu.Lock()
	defer mu.Unlock()
	if len(appliedRevs) != 1 || appliedRevs[0] != rev1 {
		t.Fatalf("appliedRevs = %v, want [%d]", appliedRevs, rev1)
	}

	// Verify notifyBufferAfterChange fires 'after-change only when revision changes.
	chunk, err := scheme.CompileSource("test.scm", `
		(define ac-count 0)
		(add-hook! 'after-change (lambda () (set! ac-count (+ ac-count 1))))
	`, app.env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runVMWithBudget(scheme.NewVM(chunk, app.env), app.stepBudget); err != nil {
		t.Fatal(err)
	}

	// First notify at rev1 (> 0) runs hook once; repeating at same rev1 does not re-fire.
	app.notifyBufferAfterChange(buf)
	app.notifyBufferAfterChange(buf)
	buf.Insert(buf.Len(), "!")
	app.notifyBufferAfterChange(buf)

	gotChunk, _ := scheme.CompileSource("test.scm", `ac-count`, app.env)
	gotVal, err := runVMWithBudget(scheme.NewVM(gotChunk, app.env), app.stepBudget)
	if err != nil {
		t.Fatal(err)
	}
	if !editorExprEqual(gotVal, scheme.Integer(2)) {
		t.Fatalf("ac-count = %v, want 2", gotVal)
	}
	_ = fmt.Sprintf("verified")
}

func TestMathPreviewSchemePrimitivesEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock test")
	}
	dir := t.TempDir()
	scriptPath := filepath.Join(dir, "mock-math-preview.sh")
	script := `#!/bin/sh
echo "math-preview.js version 5" >&2
while IFS= read -r line; do
  id=$(printf '%s\n' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  payload=$(printf '%s\n' "$line" | sed -n 's/.*"payload":"\([^"]*\)".*/\1/p')
  printf '{"id":%s,"type":"svg","payload":"<svg>%s</svg>"}\n' "$id" "$payload"
done
`
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	doc := "价格 $5 与 $x$ 的和\n\n$$\ny = x^2\n$$\n"
	app, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("math.org", doc), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	app.registerSchemeProcPrimitives()
	app.registerMathPreviewPrimitives()
	t.Cleanup(func() {
		app.closeMathPreviewState()
		app.closeSchemeTimers()
		app.closeSchemeProcs()
	})

	// 1. Utility primitives
	if got := evalProcExpr(t, app, `(editor-sha256 "abc")`); got.Print() != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("sha256(abc) = %q", got.Print())
	}
	if got := evalProcExpr(t, app, `(editor-style-hex 'fg)`); got.Print() != "#f8f8f2" {
		t.Fatalf("style-hex fg = %q, want #f8f8f2", got.Print())
	}
	if got := evalProcExpr(t, app, `(editor-style-hex "keyword")`); got.Print() != "#ff79c6" {
		t.Fatalf("style-hex keyword = %q, want #ff79c6", got.Print())
	}
	if got := evalProcExpr(t, app, `(editor-which "`+filepath.ToSlash(scriptPath)+`")`); got.Print() != scriptPath {
		t.Fatalf("editor-which script = %v, want %q", got, scriptPath)
	}
	if got := evalProcExpr(t, app, `(editor-which "definitely-nonexistent-binary-xyz-123")`); got != scheme.Boolean(false) {
		t.Fatalf("editor-which missing = %v, want #f", got)
	}
	subDir := filepath.Join(dir, "cache", "math-preview")
	if got := evalProcExpr(t, app, `(editor-mkdir-p "`+filepath.ToSlash(subDir)+`")`); got != scheme.Boolean(true) {
		t.Fatalf("editor-mkdir-p = %v, want #t", got)
	}
	if got := evalProcExpr(t, app, `(editor-file-exists? "`+filepath.ToSlash(subDir)+`")`); got != scheme.Boolean(true) {
		t.Fatalf("editor-file-exists? = %v, want #t", got)
	}
	if got := evalProcExpr(t, app, `(string-length (editor-cache-dir))`); !scheme.IsTrue(got) {
		t.Fatalf("editor-cache-dir empty")
	}
	cachedSVG := filepath.Join(subDir, "test.svg")
	if got := evalProcExpr(t, app, `(editor-write-file-string! "`+filepath.ToSlash(cachedSVG)+`" "<svg/>")`); got != scheme.Boolean(true) {
		t.Fatalf("editor-write-file-string! = %v, want #t", got)
	}
	if got := evalProcExpr(t, app, `(editor-read-file-string "`+filepath.ToSlash(cachedSVG)+`")`); got.Print() != "<svg/>" {
		t.Fatalf("editor-read-file-string = %q, want <svg/>", got.Print())
	}
	cachedPNG := writeTestPNG(t, subDir, "cached.png", 44, 21)
	if got := evalProcExpr(t, app, `(editor-image-dimensions "`+filepath.ToSlash(cachedPNG)+`")`); !editorExprEqual(got, scheme.MakeList(scheme.Integer(44), scheme.Integer(21))) {
		t.Fatalf("editor-image-dimensions = %v, want (44 21)", got)
	}

	// 2. Buffer revision & enable toggle & scanner primitives
	if got := evalProcExpr(t, app, `(editor-buffer-revision)`); !editorExprEqual(got, scheme.Integer(0)) {
		t.Fatalf("initial revision = %v, want 0", got)
	}
	evalProcExpr(t, app, `(editor-math-preview-enable! #t)`)
	if got := evalProcExpr(t, app, `(editor-math-preview-enabled?)`); got != scheme.Boolean(true) {
		t.Fatalf("expected enabled #t")
	}
	if got := evalProcExpr(t, app, `(length (editor-math-scan))`); !editorExprEqual(got, scheme.Integer(2)) {
		t.Fatalf("scan count = %v, want 2", got)
	}
	if got := evalProcExpr(t, app, `(alist-get (car (editor-math-scan)) 'formula)`); got.Print() != "x" {
		t.Fatalf("first formula = %q, want x", got.Print())
	}
	if got := evalProcExpr(t, app, `(alist-get (cadr (editor-math-scan)) 'centered)`); got != scheme.Boolean(true) {
		t.Fatalf("second formula centered = %v, want #t", got)
	}
	xStart := strings.Index(doc, "$x$")
	if got := evalProcExpr(t, app, fmt.Sprintf(`(alist-get (editor-math-formula-at %d) 'formula)`, xStart+1)); got.Print() != "x" {
		t.Fatalf("formula-at = %v, want x", got)
	}
	if got := evalProcExpr(t, app, `(editor-math-formula-at 0)`); got != scheme.Boolean(false) {
		t.Fatalf("formula-at(0) = %v, want #f", got)
	}
	if got := evalProcExpr(t, app, `(string-length (editor-math-cache-key "x" #t 1.0 "#f8f8f2" 16 8 9 19))`); !editorExprEqual(got, scheme.Integer(64)) {
		t.Fatalf("cache-key len = %v, want 64", got)
	}

	// 3. Full Scheme-driven pipeline: scan -> JSON v5 request -> persistent daemon -> JSON response
	evalProcExpr(t, app, `(define mp-results null)`)
	evalProcExpr(t, app, fmt.Sprintf(`
		(let* ((formulas (editor-math-scan))
		       (pid (editor-process-start
		              "math-preview"
		              ""
		              "%s"
		              (lambda (line)
		                (let ((msg (editor-json-decode line #f)))
		                  (if msg
		                      (set! mp-results (append mp-results (list msg)))
		                      #f)))
		              #f)))
		  (let loop ((fs formulas) (id 1))
		    (if (null? fs)
		        #t
		        (let* ((f (car fs))
		               (req (list (cons 'version 5)
		                          (cons 'id id)
		                          (cons 'em 16)
		                          (cons 'ex 8)
		                          (cons 'scale 1.0)
		                          (cons 'inline (alist-get f 'inline))
		                          (cons 'containerWidth 800)
		                          (cons 'lineWidth 80)
		                          (cons 'payload (alist-get f 'formula))
		                          (cons 'from "tex")
		                          (cons 'to "svg"))))
		          (editor-process-send! pid (string-append (editor-json-encode req) "\n"))
		          (loop (cdr fs) (+ id 1))))))
	`, filepath.ToSlash(scriptPath)))

	if !waitUntilCondition(t, app, 3*time.Second, `(= (length mp-results) 2)`) {
		t.Fatalf("timed out waiting for Scheme daemon responses, got %v", evalProcExpr(t, app, `mp-results`))
	}
	if got := evalProcExpr(t, app, `(alist-get (car mp-results) 'payload)`); got.Print() != "<svg>x</svg>" {
		t.Fatalf("resp 0 payload = %q, want <svg>x</svg>", got.Print())
	}
	if got := evalProcExpr(t, app, `(alist-get (cadr mp-results) 'type)`); got.Print() != "svg" {
		t.Fatalf("resp 1 type = %q, want svg", got.Print())
	}
}

func TestMathOverlayCellPixelRevealAndSVGRasterizePrimitives(t *testing.T) {
	dir := t.TempDir()
	doc := "Before $x$ and $y$ after\n\n$$\nz = 1\n$$\n"
	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("math.org", doc), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	app.registerSchemeProcPrimitives()
	app.registerMathPreviewPrimitives()
	t.Cleanup(func() {
		app.closeMathPreviewState()
		app.closeSchemeTimers()
		app.closeSchemeProcs()
	})

	// 1. editor-cell-pixel-size defaults and updates.
	if got := evalProcExpr(t, app, `(editor-cell-pixel-size)`); !editorExprEqual(got, scheme.MakeList(scheme.Integer(editor.DefaultCellPixelW), scheme.Integer(editor.DefaultCellPixelH))) {
		t.Fatalf("default cell-pixel-size = %v", got)
	}
	app.Session().SetCellPixelSize(11, 23)
	if got := evalProcExpr(t, app, `(editor-cell-pixel-size)`); !editorExprEqual(got, scheme.MakeList(scheme.Integer(11), scheme.Integer(23))) {
		t.Fatalf("updated cell-pixel-size = %v, want (11 23)", got)
	}

	// 2. editor-math-overlay-set! (positional and alist) + query/remove/clear/replace + render integration.
	png1 := writeTestPNG(t, dir, "f1.png", 22, 16)
	png2 := writeTestPNG(t, dir, "f2.png", 33, 19)
	png3 := writeTestPNG(t, dir, "f3.png", 120, 46)

	xStart := strings.Index(doc, "$x$")
	xEnd := xStart + len("$x$")
	yStart := strings.Index(doc, "$y$")
	yEnd := yStart + len("$y$")
	blkStart := strings.Index(doc, "$$")
	blkEnd := strings.LastIndex(doc, "$$") + 2

	evalProcExpr(t, app, fmt.Sprintf(`
		(begin
		  (editor-math-overlay-set! "ov-x" %d %d "%s" 22 16 #t #f "x")
		  (editor-math-overlay-set!
		    (list (cons 'id "ov-y")
		          (cons 'start %d)
		          (cons 'end %d)
		          (cons 'path "%s")
		          (cons 'img-w 33)
		          (cons 'img-h 19)
		          (cons 'inline #t)
		          (cons 'centered #f)
		          (cons 'formula "y")
		          (cons 'offset-y 1)
		          (cons 'baseline 0.75)))
		  (editor-math-overlay-set! "ov-blk" %d %d "%s" 120 46 #f #t "z = 1" '((offset-y . 2))))
	`, xStart, xEnd, filepath.ToSlash(png1), yStart, yEnd, filepath.ToSlash(png2), blkStart, blkEnd, filepath.ToSlash(png3)))

	if got := evalProcExpr(t, app, `(length (editor-math-overlays))`); !editorExprEqual(got, scheme.Integer(3)) {
		t.Fatalf("overlays count = %v, want 3", got)
	}
	if got := evalProcExpr(t, app, fmt.Sprintf(`(alist-get (editor-math-overlay-at %d) 'id)`, yStart+1)); got.Print() != "ov-y" {
		t.Fatalf("overlay-at(y) id = %v, want ov-y", got)
	}
	if got := evalProcExpr(t, app, fmt.Sprintf(`(alist-get (editor-math-overlay-at %d) 'offset-y)`, blkStart)); !editorExprEqual(got, scheme.Integer(2)) {
		t.Fatalf("overlay-at(blk) offset-y = %v, want 2", got)
	}

	// Render session and verify conceal placements exist for all 3 overlays.
	app.Session().Render()
	imgs := app.Session().Images()
	if len(imgs) != 3 {
		t.Fatalf("expected 3 rendered ImagePlacements, got %d (%+v)", len(imgs), imgs)
	}
	if !imgs[2].Centered || imgs[2].PixelW != 120 || imgs[2].PixelH != 46 {
		t.Fatalf("expected centered block ImagePlacement, got %+v", imgs[2])
	}

	// 3. editor-math-reveal-at-point! toggle + explicit set + per-overlay reveal.
	if got := evalProcExpr(t, app, `(editor-math-reveal-at-point?)`); got != scheme.Boolean(false) {
		t.Fatalf("initial reveal-at-point? = %v, want #f", got)
	}
	if got := evalProcExpr(t, app, `(editor-math-reveal-at-point!)`); got != scheme.Boolean(true) {
		t.Fatalf("toggle reveal-at-point! = %v, want #t", got)
	}
	app.Session().ActiveBuffer().SetPoint(xStart + 1)
	app.Session().Render()
	if gotImgs := app.Session().Images(); len(gotImgs) != 2 {
		t.Fatalf("expected 2 images when ov-x revealed at point, got %d", len(gotImgs))
	}
	if got := evalProcExpr(t, app, `(editor-math-reveal-at-point! #f)`); got != scheme.Boolean(false) {
		t.Fatalf("explicit reveal-at-point! #f = %v, want #f", got)
	}
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-math-overlay-set-revealed! %d #t)`, yStart+1)); got != scheme.Boolean(true) {
		t.Fatalf("set-revealed! = %v, want #t", got)
	}
	app.Session().Render()
	if gotImgs := app.Session().Images(); len(gotImgs) != 2 {
		t.Fatalf("expected 2 images when ov-y individually revealed, got %d", len(gotImgs))
	}

	// 4. Remove by ID, remove by offset, clear-range!, clear!, replace!
	if got := evalProcExpr(t, app, `(editor-math-overlay-remove! "ov-y")`); got != scheme.Boolean(true) {
		t.Fatalf("remove by ID = %v, want #t", got)
	}
	if got := evalProcExpr(t, app, `(editor-math-overlay-remove! "missing-id")`); got != scheme.Boolean(false) {
		t.Fatalf("remove missing ID = %v, want #f", got)
	}
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-math-overlay-remove! %d)`, xStart)); got != scheme.Boolean(true) {
		t.Fatalf("remove by offset = %v, want #t", got)
	}
	if got := evalProcExpr(t, app, `(length (editor-math-overlays))`); !editorExprEqual(got, scheme.Integer(1)) {
		t.Fatalf("remaining overlays = %v, want 1", got)
	}
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-math-overlay-clear-range! %d %d)`, blkStart, blkEnd)); !editorExprEqual(got, scheme.Integer(1)) {
		t.Fatalf("clear-range! count = %v, want 1", got)
	}
	evalProcExpr(t, app, fmt.Sprintf(`
		(editor-math-overlays-replace!
		  (list (list (cons 'id "r1") (cons 'start %d) (cons 'end %d) (cons 'path "%s") (cons 'img-w 20) (cons 'img-h 14) (cons 'inline #t) (cons 'formula "x"))))
	`, xStart, xEnd, filepath.ToSlash(png1)))
	if got := evalProcExpr(t, app, `(length (editor-math-overlays))`); !editorExprEqual(got, scheme.Integer(1)) {
		t.Fatalf("after replace!, count = %v, want 1", got)
	}
	if got := evalProcExpr(t, app, `(editor-math-overlay-clear!)`); got != scheme.Boolean(true) {
		t.Fatalf("clear! = %v, want #t", got)
	}
	if got := evalProcExpr(t, app, `(length (editor-math-overlays))`); !editorExprEqual(got, scheme.Integer(0)) {
		t.Fatalf("after clear!, count = %v, want 0", got)
	}

	// 5. editor-image-dimensions on SVG + editor-svg-rasterize-bytes (when rsvg-convert or magick is present).
	svgMarkup := `<svg xmlns="http://www.w3.org/2000/svg" width="40px" height="20px" viewBox="0 0 40 20"><rect width="40" height="20" fill="currentColor"/></svg>`
	svgFile := filepath.Join(dir, "sample.svg")
	if err := os.WriteFile(svgFile, []byte(svgMarkup), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := evalProcExpr(t, app, `(editor-image-dimensions "`+filepath.ToSlash(svgFile)+`")`); !editorExprEqual(got, scheme.MakeList(scheme.Integer(40), scheme.Integer(20))) {
		t.Fatalf("editor-image-dimensions(svg) = %v, want (40 20)", got)
	}

	_, rsvgErr := exec.LookPath("rsvg-convert")
	_, magickErr := exec.LookPath("magick")
	if rsvgErr != nil && magickErr != nil {
		t.Log("rsvg-convert and magick not found in PATH; skipping live rasterization assertion")
		return
	}
	outPNG := filepath.Join(dir, "out", "formula.png")
	res := evalProcExpr(t, app, fmt.Sprintf(`(editor-svg-rasterize-bytes "%s" "%s" 0 0 "#f8f8f2")`, strings.ReplaceAll(svgMarkup, `"`, `\"`), filepath.ToSlash(outPNG)))
	if !editorExprEqual(res, scheme.MakeList(scheme.Integer(40), scheme.Integer(20))) {
		t.Fatalf("editor-svg-rasterize-bytes = %v, want (40 20)", res)
	}
	if got := evalProcExpr(t, app, `(editor-file-exists? "`+filepath.ToSlash(outPNG)+`")`); got != scheme.Boolean(true) {
		t.Fatalf("expected rasterized PNG at %q", outPNG)
	}
}
