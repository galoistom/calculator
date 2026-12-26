package editorapp

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"calculator/editor"
	"calculator/internal/scheme"
)

func newTestSchemeProcApp(t *testing.T) *EditorApp {
	t.Helper()
	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("*scratch*", ""), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	app.registerSchemeProcPrimitives()
	t.Cleanup(func() {
		app.closeSchemeTimers()
		app.closeSchemeProcs()
	})
	return app
}

func evalProcExpr(t *testing.T, app *EditorApp, src string) scheme.Expr {
	t.Helper()
	chunk, err := scheme.CompileSource("editor_scheme_proc_test.scm", src, app.env)
	if err != nil {
		t.Fatalf("compile %q: %v", src, err)
	}
	val, err := runVMWithBudget(scheme.NewVM(chunk, app.env), app.stepBudget)
	if err != nil {
		t.Fatalf("eval %q: %v", src, err)
	}
	return val
}

func evalProcExpectErr(t *testing.T, app *EditorApp, src string) {
	t.Helper()
	chunk, err := scheme.CompileSource("editor_scheme_proc_test.scm", src, app.env)
	if err != nil {
		t.Fatalf("compile %q unexpectedly failed: %v", src, err)
	}
	if _, err := runVMWithBudget(scheme.NewVM(chunk, app.env), app.stepBudget); err == nil {
		t.Fatalf("eval %q succeeded, expected error", src)
	}
}

func waitUntilCondition(t *testing.T, app *EditorApp, timeout time.Duration, predExpr string) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		app.Session().DrainEvents()
		if scheme.IsTrue(evalProcExpr(t, app, predExpr)) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	app.Session().DrainEvents()
	return scheme.IsTrue(evalProcExpr(t, app, predExpr))
}

func TestSchemeProcessPersistentEchoEOFAndExit(t *testing.T) {
	app := newTestSchemeProcApp(t)

	evalProcExpr(t, app, `(define proc-lines null)`)
	evalProcExpr(t, app, `(define proc-exit #f)`)
	pidVal := evalProcExpr(t, app, `
		(editor-process-start
		  "echo-cat"
		  ""
		  "cat"
		  (lambda (line) (set! proc-lines (append proc-lines (list line))))
		  (lambda (code) (set! proc-exit code)))
	`)
	if !scheme.IsTrue(pidVal) {
		t.Fatalf("expected valid proc id, got %v", pidVal)
	}
	pid, ok := scheme.AsInt64(pidVal)
	if !ok || pid <= 0 {
		t.Fatalf("expected positive integer proc id, got %v", pidVal)
	}

	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-process-alive? %d)`, pid)); got != scheme.Boolean(true) {
		t.Fatalf("expected alive? #t, got %v", got)
	}

	// Send two lines (including UTF-8 + JSON) and verify stdout lines arrive via PostEvent.
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-process-send! %d "hello world\n")`, pid)); got != scheme.Boolean(true) {
		t.Fatalf("send 1 failed: %v", got)
	}
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-process-send! %d "{\"k\":\"价格\"}\n")`, pid)); got != scheme.Boolean(true) {
		t.Fatalf("send 2 failed: %v", got)
	}

	if !waitUntilCondition(t, app, 3*time.Second, `(= (length proc-lines) 2)`) {
		t.Fatalf("timed out waiting for 2 lines, got %v", evalProcExpr(t, app, `proc-lines`))
	}
	if got := evalProcExpr(t, app, `(car proc-lines)`); got.Print() != "hello world" {
		t.Fatalf("line 0 = %q, want %q", got.Print(), "hello world")
	}
	if got := evalProcExpr(t, app, `(cadr proc-lines)`); got.Print() != `{"k":"价格"}` {
		t.Fatalf("line 1 = %q, want %q", got.Print(), `{"k":"价格"}`)
	}

	// Send EOF and confirm clean exit 0 callback + alive? #f.
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-process-eof! %d)`, pid)); got != scheme.Boolean(true) {
		t.Fatalf("eof! = %v, want #t", got)
	}
	if !waitUntilCondition(t, app, 3*time.Second, `(number? proc-exit)`) {
		t.Fatalf("timed out waiting for exit callback")
	}
	if got := evalProcExpr(t, app, `proc-exit`); !editorExprEqual(got, scheme.Integer(0)) {
		t.Fatalf("proc-exit = %v, want 0", got)
	}
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-process-alive? %d)`, pid)); got != scheme.Boolean(false) {
		t.Fatalf("expected alive? #f after EOF exit, got %v", got)
	}
	// Sending after EOF/exit must return #f cleanly.
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-process-send! %d "after\n")`, pid)); got != scheme.Boolean(false) {
		t.Fatalf("send after exit = %v, want #f", got)
	}
}

func TestSchemeProcessLargeLineRestartAndKill(t *testing.T) {
	app := newTestSchemeProcApp(t)

	// 1. Verify large stdout lines (> 256KB, simulating big MathJax SVGs) arrive intact without truncation.
	bigPayload := strings.Repeat("A", 300*1024)
	evalProcExpr(t, app, `(define big-lines null)`)
	evalProcExpr(t, app, `(define big-exit #f)`)
	pid1 := evalProcExpr(t, app, `
		(editor-process-start
		  "big-cat"
		  ""
		  "cat"
		  (lambda (line) (set! big-lines (cons line big-lines)))
		  (lambda (code) (set! big-exit code)))
	`)
	id1, _ := scheme.AsInt64(pid1)
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-process-send! %d "%s\n")`, id1, bigPayload)); got != scheme.Boolean(true) {
		t.Fatalf("send big line failed: %v", got)
	}
	if !waitUntilCondition(t, app, 3*time.Second, `(= (length big-lines) 1)`) {
		t.Fatalf("timed out waiting for large stdout line")
	}
	gotLen := evalProcExpr(t, app, `(string-length (car big-lines))`)
	if !editorExprEqual(gotLen, scheme.Integer(len(bigPayload))) {
		t.Fatalf("large line len = %v, want %d", gotLen, len(bigPayload))
	}

	// 2. Kill running process (cat blocking on stdin) and auto-restart inside exit callback.
	evalProcExpr(t, app, `(define restart-count 0)`)
	evalProcExpr(t, app, `(define restarted-pid #f)`)
	evalProcExpr(t, app, `(define restarted-lines null)`)
	evalProcExpr(t, app, fmt.Sprintf(`
		(begin
		  (editor-process-kill! %d)
		  (letrec ((spawn (lambda ()
		    (editor-process-start
		      "worker"
		      ""
		      "cat"
		      (lambda (line) (set! restarted-lines (append restarted-lines (list line))))
		      (lambda (_code)
		        (if (= restart-count 0)
		            (begin
		              (set! restart-count (+ restart-count 1))
		              (set! restarted-pid (spawn)))
		            #f))))))
		    (set! restarted-pid (spawn))))
	`, id1))

	if !waitUntilCondition(t, app, 3*time.Second, `(integer? restarted-pid)`) {
		t.Fatal("initial worker did not start")
	}
	firstWorkerID, _ := scheme.AsInt64(evalProcExpr(t, app, `restarted-pid`))
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-process-kill! %d)`, firstWorkerID)); got != scheme.Boolean(true) {
		t.Fatalf("kill worker = %v, want #t", got)
	}
	if !waitUntilCondition(t, app, 3*time.Second, `(and (= restart-count 1) (not (= restarted-pid `+fmt.Sprintf("%d", firstWorkerID)+`)))`) {
		t.Fatalf("auto-restart failed: count=%v pid=%v", evalProcExpr(t, app, `restart-count`), evalProcExpr(t, app, `restarted-pid`))
	}
	secondWorkerID, _ := scheme.AsInt64(evalProcExpr(t, app, `restarted-pid`))
	evalProcExpr(t, app, fmt.Sprintf(`(editor-process-send! %d "alive-again\n")`, secondWorkerID))
	if !waitUntilCondition(t, app, 3*time.Second, `(= (length restarted-lines) 1)`) {
		t.Fatalf("restarted worker did not echo line")
	}
	if got := evalProcExpr(t, app, `(car restarted-lines)`); got.Print() != "alive-again" {
		t.Fatalf("restarted line = %q, want alive-again", got.Print())
	}

	// Verify stderr is ignored/drained and does not leak into on-line-cb, and non-zero exit code propagates.
	evalProcExpr(t, app, `(define stderr-test-lines null)`)
	evalProcExpr(t, app, `(define stderr-test-done #f)`)
	evalProcExpr(t, app, `
		(editor-process-start
		  "stderr-split"
		  ""
		  "echo noisy-err >&2; echo clean-out; exit 7"
		  (lambda (line) (set! stderr-test-lines (append stderr-test-lines (list line))))
		  (lambda (code) (set! stderr-test-done code)))
	`)
	if !waitUntilCondition(t, app, 3*time.Second, `(number? stderr-test-done)`) {
		t.Fatal("stderr-split timed out")
	}
	if got := evalProcExpr(t, app, `stderr-test-lines`); !editorExprEqual(got, scheme.MakeList(scheme.NewString("clean-out"))) {
		t.Fatalf("stderr leaked into stdout callback: %v", got)
	}
	if got := evalProcExpr(t, app, `stderr-test-done`); !editorExprEqual(got, scheme.Integer(7)) {
		t.Fatalf("exit code = %v, want 7", got)
	}

	// Non-existent dir must return #f cleanly without leaking resources.
	if got := evalProcExpr(t, app, `(editor-process-start "bad-dir" "/nonexistent-dir-xyz-999" "echo hi" (lambda (l) #f))`); got != scheme.Boolean(false) {
		t.Fatalf("bad dir start = %v, want #f", got)
	}

	// Verify closeSchemeProcs kills active background processes cleanly.
	evalProcExpr(t, app, fmt.Sprintf(`(editor-process-alive? %d)`, secondWorkerID))
	app.closeSchemeProcs()
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-process-alive? %d)`, secondWorkerID)); got != scheme.Boolean(false) {
		t.Fatalf("expected process dead after closeSchemeProcs, got %v", got)
	}
}

func TestSchemeTimersAndDebounceCancel(t *testing.T) {
	app := newTestSchemeProcApp(t)

	evalProcExpr(t, app, `(define timer-log null)`)
	t1 := evalProcExpr(t, app, `(editor-run-after 30 (lambda () (set! timer-log (append timer-log (list 't1)))))`)
	id1, ok := scheme.AsInt64(t1)
	if !ok || id1 <= 0 {
		t.Fatalf("expected positive timer id, got %v", t1)
	}
	// Cancel t1 before it fires.
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-cancel-timer! %d)`, id1)); got != scheme.Boolean(true) {
		t.Fatalf("cancel t1 = %v, want #t", got)
	}
	// Second cancel returns #f.
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-cancel-timer! %d)`, id1)); got != scheme.Boolean(false) {
		t.Fatalf("second cancel t1 = %v, want #f", got)
	}

	// Schedule t2, wait for it to fire, verify t1 never fired.
	evalProcExpr(t, app, `(editor-run-after 15 (lambda () (set! timer-log (append timer-log (list 't2)))))`)
	if !waitUntilCondition(t, app, 2*time.Second, `(= (length timer-log) 1)`) {
		t.Fatalf("t2 did not fire, log=%v", evalProcExpr(t, app, `timer-log`))
	}
	time.Sleep(40 * time.Millisecond)
	app.Session().DrainEvents()
	if got := evalProcExpr(t, app, `timer-log`); !editorExprEqual(got, scheme.MakeList(scheme.NewSymbol("t2"))) {
		t.Fatalf("timer-log = %v, want (t2)", got)
	}

	// Even if a timer's time.AfterFunc fires before DrainEvents, cancelling before DrainEvents suppresses it!
	evalProcExpr(t, app, `(define stale-fired #f)`)
	t3 := evalProcExpr(t, app, `(editor-run-after 1 (lambda () (set! stale-fired #t)))`)
	id3, _ := scheme.AsInt64(t3)
	time.Sleep(20 * time.Millisecond) // AfterFunc has fired and posted event, DrainEvents NOT called yet!
	if got := evalProcExpr(t, app, fmt.Sprintf(`(editor-cancel-timer! %d)`, id3)); got != scheme.Boolean(true) {
		t.Fatalf("late cancel before DrainEvents = %v, want #t", got)
	}
	app.Session().DrainEvents()
	if got := evalProcExpr(t, app, `stale-fired`); got != scheme.Boolean(false) {
		t.Fatalf("cancelled timer ran stale callback!")
	}
}

func TestSchemeJSONRoundTrip(t *testing.T) {
	app := newTestSchemeProcApp(t)

	// Encode math-preview JSON v5 request object with alist (both symbol & string keys, bools, int, float, UTF-8, array).
	encoded := evalProcExpr(t, app, `
		(editor-json-encode
		  (list (cons 'version 5)
		        (cons 'id 42)
		        (cons 'em 16)
		        (cons 'ex 8)
		        (cons 'scale 1.25)
		        (cons 'inline #t)
		        (cons "payload" "价格 $x < y$ & z")
		        (cons 'tags '("a" "b"))
		        (cons 'empty '())
		        (cons 'vec #(1 #f null))
		        (cons 'nil-val 'null)))
	`)
	jsonStr := encoded.Print()
	if !strings.Contains(jsonStr, `"version":5`) ||
		!strings.Contains(jsonStr, `"inline":true`) ||
		!strings.Contains(jsonStr, `"payload":"价格 $x < y$ & z"`) ||
		!strings.Contains(jsonStr, `"vec":[1,false,null]`) {
		t.Fatalf("unexpected encoded JSON: %s", jsonStr)
	}

	// Alist shadowing: earlier key wins (matches alist-get / assoc semantics).
	shadowed := evalProcExpr(t, app, `(editor-json-encode (cons (cons 'id 99) '((id . 1) (ok . #t))))`)
	if shadowed.Print() != `{"id":99,"ok":true}` {
		t.Fatalf("shadowed alist encoded = %s, want {\"id\":99,\"ok\":true}", shadowed.Print())
	}

	// Decode back and verify types & alist-get compatibility.
	evalProcExpr(t, app, `(define dec (editor-json-decode "`+strings.ReplaceAll(strings.ReplaceAll(jsonStr, `\`, `\\`), `"`, `\"`)+`"))`)
	if got := evalProcExpr(t, app, `(and (integer? (alist-get dec 'id)) (= (alist-get dec 'id) 42))`); got != scheme.Boolean(true) {
		t.Fatalf("expected integer id 42, got %v", evalProcExpr(t, app, `(alist-get dec 'id)`))
	}
	if got := evalProcExpr(t, app, `(alist-get dec 'inline)`); got != scheme.Boolean(true) {
		t.Fatalf("inline = %v, want #t", got)
	}
	if got := evalProcExpr(t, app, `(alist-get dec 'payload)`); got.Print() != "价格 $x < y$ & z" {
		t.Fatalf("payload = %q", got.Print())
	}
	if got := evalProcExpr(t, app, `(alist-get dec 'tags)`); !editorExprEqual(got, scheme.MakeList(scheme.NewString("a"), scheme.NewString("b"))) {
		t.Fatalf("tags = %v", got)
	}
	if got := evalProcExpr(t, app, `(alist-get dec 'empty)`); !isNull(got) {
		t.Fatalf("empty = %v, want null", got)
	}
	if got := evalProcExpr(t, app, `(alist-get dec 'nil-val)`); got != scheme.NewSymbol("null") {
		t.Fatalf("nil-val = %v, want 'null", got)
	}
	if got := evalProcExpr(t, app, `(editor-json-decode "null")`); got != scheme.NewSymbol("null") {
		t.Fatalf("decode null = %v, want 'null", got)
	}
	if got := evalProcExpr(t, app, `(editor-json-decode "false")`); got != scheme.Boolean(false) {
		t.Fatalf("decode false = %v, want #f", got)
	}
	if got := evalProcExpr(t, app, `(editor-json-decode "[1, 2.5, \"x\"]")`); got == nil {
		t.Fatal("decode array failed")
	}

	// Error and fallback default on malformed JSON.
	evalProcExpectErr(t, app, `(editor-json-decode "{bad json")`)
	evalProcExpectErr(t, app, `(editor-json-decode "123 trailing")`)
	if got := evalProcExpr(t, app, `(editor-json-decode "{bad" 'invalid)`); got != scheme.NewSymbol("invalid") {
		t.Fatalf("decode with default = %v, want 'invalid", got)
	}
}
