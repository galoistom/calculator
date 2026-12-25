package editor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAsyncProcessStreamingAndWait(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("native process execution test")
	}

	dir := t.TempDir()
	var mu sync.Mutex
	var got bytes.Buffer
	var doneEvent ProcessEvent
	doneCount := 0

	cmd := `printf 'out1\n'; printf 'err1\n' >&2; sleep 0.05; printf 'out2\n'`
	proc, err := StartProcess(7, dir, cmd, func(ev ProcessEvent) {
		mu.Lock()
		defer mu.Unlock()
		if ev.ID != 7 {
			t.Errorf("event ID = %d, want 7", ev.ID)
		}
		if ev.Done {
			doneEvent = ev
			doneCount++
		} else {
			got.Write(ev.Chunk)
		}
	})
	if err != nil {
		t.Fatalf("StartProcess failed: %v", err)
	}
	if proc.ID() != 7 {
		t.Fatalf("ID() = %d, want 7", proc.ID())
	}
	if proc.Command() != cmd {
		t.Fatalf("Command() = %q, want %q", proc.Command(), cmd)
	}
	if proc.Dir() != dir {
		t.Fatalf("Dir() = %q, want %q", proc.Dir(), dir)
	}

	code, waitErr := proc.Wait()
	if waitErr != nil || code != 0 {
		t.Fatalf("Wait() = (%d, %v), want (0, nil)", code, waitErr)
	}
	if proc.Running() {
		t.Fatalf("Running() = true after Wait()")
	}

	mu.Lock()
	text := got.String()
	dc := doneCount
	de := doneEvent
	mu.Unlock()

	if dc != 1 {
		t.Fatalf("doneCount = %d, want 1", dc)
	}
	if de.ExitCode != 0 || de.Err != nil || de.Duration <= 0 {
		t.Fatalf("doneEvent = %+v", de)
	}
	if !strings.Contains(text, "out1\n") || !strings.Contains(text, "err1\n") || !strings.Contains(text, "out2\n") {
		t.Fatalf("merged output = %q, missing expected stdout/stderr lines", text)
	}

	// Non-zero exit code & Events() channel streaming with nil callback.
	proc2, err := StartProcess(9, dir, `printf 'fail-msg'; exit 42`, nil)
	if err != nil {
		t.Fatalf("StartProcess(2) failed: %v", err)
	}
	var chanOut bytes.Buffer
	var chanDone ProcessEvent
	for ev := range proc2.Events() {
		if ev.Done {
			chanDone = ev
		} else {
			chanOut.Write(ev.Chunk)
		}
	}
	code2, err2 := proc2.Wait()
	if code2 != 42 || err2 == nil {
		t.Fatalf("Wait(2) = (%d, %v), want (42, non-nil)", code2, err2)
	}
	if chanDone.ExitCode != 42 || !chanDone.Done {
		t.Fatalf("chanDone = %+v, want ExitCode=42 Done=true", chanDone)
	}
	if chanOut.String() != "fail-msg" {
		t.Fatalf("chanOut = %q, want %q", chanOut.String(), "fail-msg")
	}
}

func TestAsyncProcessDefaultTermEnv(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("native process execution test")
	}

	t.Setenv("TERM", "")
	out, code, err := RunShellCommand("", `printf '%s' "$TERM"`, 5*time.Second)
	if err != nil || code != 0 {
		t.Fatalf("RunShellCommand TERM check failed: (%q, %d, %v)", out, code, err)
	}
	if out != "xterm-256color" {
		t.Fatalf("default TERM = %q, want %q", out, "xterm-256color")
	}

	// Preserve existing non-empty TERM.
	t.Setenv("TERM", "xterm-kitty")
	out2, code2, err2 := RunShellCommand("", `printf '%s' "$TERM"`, 5*time.Second)
	if err2 != nil || code2 != 0 {
		t.Fatalf("RunShellCommand preserved TERM failed: (%q, %d, %v)", out2, code2, err2)
	}
	if out2 != "xterm-kitty" {
		t.Fatalf("preserved TERM = %q, want %q", out2, "xterm-kitty")
	}
}

func TestAsyncProcessKillPipeline(t *testing.T) {
	if runtime.GOOS == "js" || runtime.GOOS == "windows" {
		t.Skip("unix process group pipeline kill test")
	}

	readyFile := filepath.Join(t.TempDir(), "ready")
	// Spawn a multi-process pipeline that would hang for 30s if the process group isn't killed.
	cmd := fmt.Sprintf(`(touch %q; sleep 30) | cat`, readyFile)
	proc, err := StartProcess(11, "", cmd, nil)
	if err != nil {
		t.Fatalf("StartProcess failed: %v", err)
	}

	// Wait briefly until pipeline child has started.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, statErr := os.Stat(readyFile); statErr == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !proc.Running() {
		t.Fatalf("expected process to still be running before Kill()")
	}

	startKill := time.Now()
	proc.Kill()
	proc.Kill() // idempotent

	code, waitErr := proc.Wait()
	elapsed := time.Since(startKill)
	if elapsed > 2*time.Second {
		t.Fatalf("Kill()+Wait() took %v, child pipeline hung", elapsed)
	}
	if waitErr == nil || !errors.Is(waitErr, context.Canceled) {
		t.Fatalf("Wait() after Kill() = (%d, %v), want context.Canceled", code, waitErr)
	}
	if proc.Running() {
		t.Fatalf("Running() = true after Kill()+Wait()")
	}

	// Regression: shell exits immediately while background child holds stdout/stderr open.
	// Kill() after cmd.Wait() must still unblock readDone and Wait() promptly.
	bgProc, err := StartProcess(12, "", `sleep 5 &`, nil)
	if err != nil {
		t.Fatalf("StartProcess(bg) failed: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	bgStart := time.Now()
	bgProc.Kill()
	_, bgErr := bgProc.Wait()
	if time.Since(bgStart) > 2*time.Second {
		t.Fatalf("Kill()+Wait() on background-child shell hung for %v", time.Since(bgStart))
	}
	if !errors.Is(bgErr, context.Canceled) {
		t.Fatalf("bgProc Wait() err = %v, want context.Canceled", bgErr)
	}
}

func TestAsyncProcessRunShellCommandTimeout(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("native process execution test")
	}

	dir := t.TempDir()
	out, code, err := RunShellCommand(dir, `pwd; printf 'err\n' >&2`, 5*time.Second)
	if err != nil || code != 0 {
		t.Fatalf("RunShellCommand = (%q, %d, %v), want exit 0", out, code, err)
	}
	if !strings.Contains(out, "err\n") {
		t.Fatalf("expected stderr in output, got %q", out)
	}

	// Timeout on a pipeline must terminate cleanly without hanging.
	start := time.Now()
	_, _, tErr := RunShellCommand(dir, `sleep 30 | cat`, 120*time.Millisecond)
	elapsed := time.Since(start)
	if !errors.Is(tErr, context.DeadlineExceeded) {
		t.Fatalf("timeout err = %v, want context.DeadlineExceeded", tErr)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timed-out pipeline took %v, expected prompt termination", elapsed)
	}

	// Regression: shell exits immediately while background child holds stdout/stderr open.
	if runtime.GOOS != "windows" {
		bgStart := time.Now()
		_, _, bgErr := RunShellCommand(dir, `sleep 5 &`, 120*time.Millisecond)
		if !errors.Is(bgErr, context.DeadlineExceeded) {
			t.Fatalf("bg timeout err = %v, want context.DeadlineExceeded", bgErr)
		}
		if time.Since(bgStart) > 2*time.Second {
			t.Fatalf("timed-out background-child shell took %v", time.Since(bgStart))
		}
	}
}

func TestAppendANSIOutput(t *testing.T) {
	// 1. Start with plain prefix line (no ANSIStyles attached yet) and stream partial chunks.
	buf := NewBuffer("*compilation*", "$ go test\n")
	buf.SetReadOnly(true) // AppendANSIOutput must work on read-only compilation buffers.

	// Chunk 1: partial styled line without trailing newline.
	AppendANSIOutput(buf, []byte("\x1b[31mFAIL"))
	if !buf.ReadOnly() {
		t.Fatalf("ReadOnly flag was not restored")
	}
	if buf.Text() != "$ go test\nFAIL" {
		t.Fatalf("after chunk 1: Text() = %q", buf.Text())
	}
	styles := buf.ANSIStyles()
	if len(styles) != 2 || len(styles[0]) != 0 || len(styles[1]) != 1 {
		t.Fatalf("after chunk 1: styles = %#v", styles)
	}
	if styles[1][0] != (Span{Start: 0, End: 4, FG: DraculaTheme.Red}) {
		t.Fatalf("chunk 1 span = %+v", styles[1][0])
	}

	// Chunk 2: continues the SAME line with same Red style (should merge!) then Green then newline + next line.
	AppendANSIOutput(buf, []byte("\x1b[31mED\x1b[32m ok\r\n\x1b[1;36mnext"))
	if buf.Text() != "$ go test\nFAILED ok\nnext" {
		t.Fatalf("after chunk 2: Text() = %q", buf.Text())
	}
	styles = buf.ANSIStyles()
	if len(styles) != 3 {
		t.Fatalf("after chunk 2: len(styles) = %d, want 3", len(styles))
	}
	// Line 1: "FAILED ok" -> [0,6) Red (merged!), [6,9) Green
	if len(styles[1]) != 2 {
		t.Fatalf("line 1 spans = %+v, want 2 merged spans", styles[1])
	}
	if styles[1][0] != (Span{Start: 0, End: 6, FG: DraculaTheme.Red}) {
		t.Fatalf("line 1 span[0] = %+v", styles[1][0])
	}
	if styles[1][1] != (Span{Start: 6, End: 9, FG: DraculaTheme.Green}) {
		t.Fatalf("line 1 span[1] = %+v", styles[1][1])
	}
	// Line 2: "next" -> [0,4) Cyan Bold
	if len(styles[2]) != 1 || styles[2][0] != (Span{Start: 0, End: 4, FG: DraculaTheme.Cyan, Attr: AttrBold}) {
		t.Fatalf("line 2 spans = %+v", styles[2])
	}

	// Chunk 3: plain suffix on partial line + trailing newline.
	AppendANSIOutput(buf, []byte(" line\n"))
	if buf.Text() != "$ go test\nFAILED ok\nnext line\n" {
		t.Fatalf("after chunk 3: Text() = %q", buf.Text())
	}
	assertValidLineSpans(t, buf.Text(), buf.ANSIStyles())

	// Empty and escape-only chunks are safe no-ops.
	AppendANSIOutput(buf, nil)
	AppendANSIOutput(buf, []byte("\x1b[0m"))
	AppendANSIOutput(nil, []byte("ignored"))
	if buf.Text() != "$ go test\nFAILED ok\nnext line\n" {
		t.Fatalf("no-op chunks mutated buffer: %q", buf.Text())
	}
}

func TestParseErrorLocations(t *testing.T) {
	baseDir := t.TempDir()
	// Create a real file so resolution against existing files is exercised too.
	realFile := filepath.Join(baseDir, "editor", "process.go")
	if err := os.MkdirAll(filepath.Dir(realFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(realFile, []byte("package editor\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		line    string
		wantOK  bool
		wantLoc ErrorLoc
	}{
		{
			name:   "go file:line:col: message",
			line:   "./editor/process.go:42:15: undefined: foo",
			wantOK: true,
			wantLoc: ErrorLoc{
				CompileLine: 1,
				File:        realFile,
				Line:        42,
				Col:         15,
				Message:     "undefined: foo",
			},
		},
		{
			name:   "gnu/grep file:line: message",
			line:   "src/eval.go:128: syntax error near ')'",
			wantOK: true,
			wantLoc: ErrorLoc{
				CompileLine: 2,
				File:        filepath.Join(baseDir, "src", "eval.go"),
				Line:        128,
				Col:         1,
				Message:     "syntax error near ')'",
			},
		},
		{
			name:   "indented go test failure",
			line:   "\tcalculator_test.go:99: got 1, want 2",
			wantOK: true,
			wantLoc: ErrorLoc{
				CompileLine: 3,
				File:        filepath.Join(baseDir, "calculator_test.go"),
				Line:        99,
				Col:         1,
				Message:     "got 1, want 2",
			},
		},
		{
			name:   "rust diagnostic arrow",
			line:   "   --> src/main.rs:12:5",
			wantOK: true,
			wantLoc: ErrorLoc{
				CompileLine: 4,
				File:        filepath.Join(baseDir, "src", "main.rs"),
				Line:        12,
				Col:         5,
				Message:     "",
			},
		},
		{
			name:   "windows drive letter with col",
			line:   `C:\foo\bar.go:10:2: expected ';', found '}'`,
			wantOK: true,
			wantLoc: ErrorLoc{
				CompileLine: 5,
				File:        `C:\foo\bar.go`,
				Line:        10,
				Col:         2,
				Message:     "expected ';', found '}'",
			},
		},
		{
			name:   "windows forward slash drive letter",
			line:   `D:/work/app.c:77: warning: unused variable`,
			wantOK: true,
			wantLoc: ErrorLoc{
				CompileLine: 6,
				File:        `D:/work/app.c`,
				Line:        77,
				Col:         1,
				Message:     "warning: unused variable",
			},
		},
		{
			name:   "python traceback with func",
			line:   `  File "/path/file.py", line 42, in run_main`,
			wantOK: true,
			wantLoc: ErrorLoc{
				CompileLine: 7,
				File:        "/path/file.py",
				Line:        42,
				Col:         1,
				Message:     "in run_main",
			},
		},
		{
			name:   "python traceback relative without func",
			line:   `  File "./scripts/check.py", line 9`,
			wantOK: true,
			wantLoc: ErrorLoc{
				CompileLine: 8,
				File:        filepath.Join(baseDir, "scripts", "check.py"),
				Line:        9,
				Col:         1,
				Message:     "",
			},
		},
		{
			name:   "grep line starting with digits after line number",
			line:   `notes.txt:10:2026 release plan`,
			wantOK: true,
			wantLoc: ErrorLoc{
				CompileLine: 9,
				File:        filepath.Join(baseDir, "notes.txt"),
				Line:        10,
				Col:         1,
				Message:     "2026 release plan",
			},
		},
		{
			name:   "extensionless Makefile",
			line:   `Makefile:14: *** missing separator.  Stop.`,
			wantOK: true,
			wantLoc: ErrorLoc{
				CompileLine: 10,
				File:        filepath.Join(baseDir, "Makefile"),
				Line:        14,
				Col:         1,
				Message:     "*** missing separator.  Stop.",
			},
		},
		{
			name:   "reject timestamp",
			line:   "12:34:56 INFO server listening",
			wantOK: false,
		},
		{
			name:   "reject ISO timestamp",
			line:   "2026-12-21T14:29:26Z ok",
			wantOK: false,
		},
		{
			name:   "reject URL",
			line:   "https://example.com:8080/api:12: ok",
			wantOK: false,
		},
		{
			name:   "reject zero line number",
			line:   "foo.go:0:1: invalid",
			wantOK: false,
		},
		{
			name:   "reject plain status line",
			line:   "FAIL\tcalculator/editor\t0.123s",
			wantOK: false,
		},
		{
			name:   "reject empty resolved dot-slash path",
			line:   "./:10: msg",
			wantOK: false,
		},
		{
			name:   "reject python traceback empty resolved path",
			line:   `  File "./", line 10, in f`,
			wantOK: false,
		},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := ParseErrorLine(i+1, tc.line, baseDir)
			if ok != tc.wantOK {
				t.Fatalf("ParseErrorLine(%q) ok = %v, want %v (got=%+v)", tc.line, ok, tc.wantOK, got)
			}
			if ok {
				tc.wantLoc.CompileLine = i + 1
				if got != tc.wantLoc {
					t.Fatalf("got %+v, want %+v", got, tc.wantLoc)
				}
			}
		})
	}

	// Test ParseErrorLocations + NextError / PrevError / ErrorAtLine.
	bufContent := strings.Join([]string{
		"# calculator/editor",
		"./editor/process.go:10:2: first error",
		"some context line",
		"   --> src/lib.rs:25:8",
		`  File "/tmp/a.py", line 7, in f`,
	}, "\n")
	buf := NewBuffer("*compilation*", bufContent)
	locs := ParseErrorLocations(buf, baseDir)
	if len(locs) != 3 {
		t.Fatalf("len(locs) = %d, want 3: %+v", len(locs), locs)
	}

	loc, idx, ok := NextError(locs, -1)
	if !ok || idx != 0 || loc.CompileLine != 1 {
		t.Fatalf("NextError(-1) = (%+v, %d, %v)", loc, idx, ok)
	}
	loc, idx, ok = NextError(locs, idx)
	if !ok || idx != 1 || loc.CompileLine != 3 {
		t.Fatalf("NextError(0) = (%+v, %d, %v)", loc, idx, ok)
	}
	loc, idx, ok = NextError(locs, idx)
	if !ok || idx != 2 || loc.CompileLine != 4 {
		t.Fatalf("NextError(1) = (%+v, %d, %v)", loc, idx, ok)
	}
	if _, _, ok = NextError(locs, idx); ok {
		t.Fatalf("NextError(last) should return false")
	}

	loc, idx, ok = PrevError(locs, 2)
	if !ok || idx != 1 || loc.CompileLine != 3 {
		t.Fatalf("PrevError(2) = (%+v, %d, %v)", loc, idx, ok)
	}
	if _, _, ok = PrevError(locs, 0); ok {
		t.Fatalf("PrevError(0) should return false")
	}

	loc, idx, ok = ErrorAtLine(locs, 3)
	if !ok || idx != 1 || loc.Line != 25 || loc.Col != 8 {
		t.Fatalf("ErrorAtLine(3) = (%+v, %d, %v)", loc, idx, ok)
	}
	if _, _, ok = ErrorAtLine(locs, 2); ok {
		t.Fatalf("ErrorAtLine(2) should return false")
	}
}

// applyUnifiedDiff applies a unified diff produced by UnifiedDiff to origText so tests
// can verify exact round-trip reconstruction of curText.
func applyUnifiedDiff(t *testing.T, origText, diffText string) string {
	t.Helper()
	if diffText == "" {
		return origText
	}
	origLines, origNL := splitDiffLines(origText)
	type fileLine struct {
		text  string
		hasNL bool
	}
	orig := make([]fileLine, len(origLines))
	for i, l := range origLines {
		orig[i] = fileLine{text: l, hasNL: i < len(origLines)-1 || origNL}
	}

	dLines := strings.Split(strings.TrimSuffix(diffText, "\n"), "\n")
	if len(dLines) < 3 || !strings.HasPrefix(dLines[0], "--- ") || !strings.HasPrefix(dLines[1], "+++ ") {
		t.Fatalf("invalid unified diff headers:\n%s", diffText)
	}

	var out []fileLine
	origCursor := 0 // 0-based index in orig
	i := 2
	for i < len(dLines) {
		hdr := dLines[i]
		if !strings.HasPrefix(hdr, "@@ -") || !strings.HasSuffix(hdr, " @@") {
			t.Fatalf("expected hunk header at line %d, got %q", i, hdr)
		}
		parts := strings.Fields(hdr)
		if len(parts) < 3 {
			t.Fatalf("malformed hunk header %q", hdr)
		}
		aSpec := strings.TrimPrefix(parts[1], "-")
		bSpec := strings.TrimPrefix(parts[2], "+")
		parseSpec := func(spec string) (int, int) {
			a, b, hasComma := strings.Cut(spec, ",")
			start, err1 := strconv.Atoi(a)
			if err1 != nil {
				t.Fatalf("bad hunk start %q: %v", spec, err1)
			}
			count := 1
			if hasComma {
				c, err2 := strconv.Atoi(b)
				if err2 != nil {
					t.Fatalf("bad hunk count %q: %v", spec, err2)
				}
				count = c
			}
			return start, count
		}
		aStart, aCount := parseSpec(aSpec)
		_, bCount := parseSpec(bSpec)

		targetOrigIdx := aStart - 1
		if aCount == 0 {
			targetOrigIdx = aStart
		}
		if targetOrigIdx < origCursor || targetOrigIdx > len(orig) {
			t.Fatalf("hunk orig start out of range: target=%d cursor=%d len=%d (hdr=%q)", targetOrigIdx, origCursor, len(orig), hdr)
		}
		out = append(out, orig[origCursor:targetOrigIdx]...)
		origCursor = targetOrigIdx

		i++
		seenA, seenB := 0, 0
		for i < len(dLines) && !strings.HasPrefix(dLines[i], "@@ ") {
			dl := dLines[i]
			if len(dl) == 0 {
				t.Fatalf("unexpected empty diff body line at %d", i)
			}
			prefix := dl[0]
			body := dl[1:]
			noNL := false
			if i+1 < len(dLines) && dLines[i+1] == `\ No newline at end of file` {
				noNL = true
				i++
			}
			switch prefix {
			case ' ':
				if origCursor >= len(orig) || orig[origCursor].text != body || orig[origCursor].hasNL != !noNL {
					t.Fatalf("context mismatch at orig[%d]: got %+v, diff expects (%q, hasNL=%v)", origCursor, orig[origCursor], body, !noNL)
				}
				out = append(out, orig[origCursor])
				origCursor++
				seenA++
				seenB++
			case '-':
				if origCursor >= len(orig) || orig[origCursor].text != body || orig[origCursor].hasNL != !noNL {
					t.Fatalf("delete mismatch at orig[%d]: got %+v, diff expects (%q, hasNL=%v)", origCursor, orig[origCursor], body, !noNL)
				}
				origCursor++
				seenA++
			case '+':
				out = append(out, fileLine{text: body, hasNL: !noNL})
				seenB++
			default:
				t.Fatalf("unknown diff op %q", dl)
			}
			i++
		}
		if seenA != aCount || seenB != bCount {
			t.Fatalf("hunk counts mismatch for %q: got (-%d, +%d), want (-%d, +%d)", hdr, seenA, seenB, aCount, bCount)
		}
	}
	out = append(out, orig[origCursor:]...)

	var sb strings.Builder
	for _, fl := range out {
		sb.WriteString(fl.text)
		if fl.hasNL {
			sb.WriteByte('\n')
		}
	}
	return sb.String()
}

func TestUnifiedDiff(t *testing.T) {
	if got := UnifiedDiff("a.txt", "same\ntext\n", "b.txt", "same\ntext\n", 3); got != "" {
		t.Fatalf("identical inputs should return empty diff, got:\n%s", got)
	}

	cases := []struct {
		name    string
		orig    string
		cur     string
		context int
	}{
		{
			name:    "empty to non-empty",
			orig:    "",
			cur:     "alpha\nbeta\n",
			context: 3,
		},
		{
			name:    "non-empty to empty",
			orig:    "alpha\nbeta\n",
			cur:     "",
			context: 3,
		},
		{
			name:    "single line replacement",
			orig:    "a\nb\nc\nd\ne\n",
			cur:     "a\nb\nX\nd\ne\n",
			context: 2,
		},
		{
			name:    "multiple disjoint hunks",
			orig:    "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n",
			cur:     "1\nTWO\n3\n4\n5\n6\n7\n8\n9\n10\nELEVEN\n12\n",
			context: 2,
		},
		{
			name:    "zero context pure insertion",
			orig:    "a\nb\nc\n",
			cur:     "a\nINS\nb\nc\n",
			context: 0,
		},
		{
			name:    "trailing newline removed",
			orig:    "hello\n",
			cur:     "hello",
			context: 3,
		},
		{
			name:    "trailing newline added with shift",
			orig:    "x\na",
			cur:     "a\nb",
			context: 3,
		},
		{
			name:    "negative context defaults to 3",
			orig:    "1\n2\n3\n4\n5\n6\n",
			cur:     "1\n2\n3\nFOUR\n5\n6\n",
			context: -1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			diff := UnifiedDiff("orig.txt", tc.orig, "cur.txt", tc.cur, tc.context)
			if diff == "" {
				t.Fatalf("expected non-empty diff")
			}
			if !strings.HasPrefix(diff, "--- orig.txt\n+++ cur.txt\n@@ ") {
				t.Fatalf("unexpected diff header:\n%s", diff)
			}
			reconstructed := applyUnifiedDiff(t, tc.orig, diff)
			if reconstructed != tc.cur {
				t.Fatalf("round-trip mismatch:\ndiff:\n%s\ngot:  %q\nwant: %q", diff, reconstructed, tc.cur)
			}
		})
	}

	// Verify disjoint hunks actually produce 2 separate @@ headers.
	disjoint := UnifiedDiff("a", "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n", "b", "1\nTWO\n3\n4\n5\n6\n7\n8\n9\n10\nELEVEN\n12\n", 2)
	if strings.Count(disjoint, "@@ ") != 2 {
		t.Fatalf("expected 2 hunks, got:\n%s", disjoint)
	}

	// Large file with localized edit (tests common prefix/suffix fast path).
	var bigA, bigB strings.Builder
	for i := 0; i < 5000; i++ {
		line := fmt.Sprintf("line-%05d\n", i)
		bigA.WriteString(line)
		if i == 2500 {
			bigB.WriteString("line-02500-EDITED\n")
		} else {
			bigB.WriteString(line)
		}
	}
	bigDiff := UnifiedDiff("big.a", bigA.String(), "big.b", bigB.String(), 3)
	if got := applyUnifiedDiff(t, bigA.String(), bigDiff); got != bigB.String() {
		t.Fatalf("large localized diff round-trip failed")
	}

	// Huge completely divergent files (exceeds maxMyersEditDistance -> triggers bounded fallback).
	var divA, divB strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&divA, "old-%d\n", i)
		fmt.Fprintf(&divB, "new-%d\n", i)
	}
	divDiff := UnifiedDiff("div.a", divA.String(), "div.b", divB.String(), 3)
	if got := applyUnifiedDiff(t, divA.String(), divDiff); got != divB.String() {
		t.Fatalf("divergent fallback diff round-trip failed")
	}
}

func TestEshellSession(t *testing.T) {
	tmpRoot := t.TempDir()
	homeDir := filepath.Join(tmpRoot, "home", "alice")
	otherHomePrefix := filepath.Join(tmpRoot, "home", "alice2")
	projDir := filepath.Join(homeDir, "Projects", "calc")
	subDir := filepath.Join(projDir, "sub")
	for _, d := range []string{projDir, subDir, otherHomePrefix} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		filepath.Join(projDir, "alpha.txt"),
		filepath.Join(projDir, "clean.go"),
		filepath.Join(projDir, ".secret"),
		filepath.Join(subDir, "beta.go"),
	} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Set HOME so Prompt() abbreviation and cd ~ are deterministic.
	t.Setenv("HOME", homeDir)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", homeDir)
	}

	sess := NewEshellSession(projDir)
	if sess.Cwd() != projDir {
		t.Fatalf("Cwd() = %q, want %q", sess.Cwd(), projDir)
	}
	wantPrompt := filepath.Join("~", "Projects", "calc") + " $ "
	if got := sess.Prompt(); got != wantPrompt {
		t.Fatalf("Prompt() = %q, want %q", got, wantPrompt)
	}

	// PromptOffset tracking.
	sess.SetPromptOffset(42)
	if sess.PromptOffset() != 42 {
		t.Fatalf("PromptOffset() = %d, want 42", sess.PromptOffset())
	}
	sess.SetPromptOffset(-5)
	if sess.PromptOffset() != 0 {
		t.Fatalf("PromptOffset() clamp failed: %d", sess.PromptOffset())
	}

	// Ensure /home/alice2 is NOT abbreviated to ~2.
	if err := sess.SetCwd(otherHomePrefix); err != nil {
		t.Fatalf("SetCwd(alice2) failed: %v", err)
	}
	if got := sess.Prompt(); got != otherHomePrefix+" $ " {
		t.Fatalf("Prompt() for sibling prefix = %q, want %q", got, otherHomePrefix+" $ ")
	}
	if err := sess.SetCwd(projDir); err != nil {
		t.Fatalf("SetCwd(projDir) failed: %v", err)
	}
	// Invalid directory and file path errors.
	if err := sess.SetCwd(filepath.Join(projDir, "does-not-exist")); err == nil {
		t.Fatalf("expected error for missing dir")
	}
	if err := sess.SetCwd(filepath.Join(projDir, "alpha.txt")); err == nil {
		t.Fatalf("expected error for non-directory file")
	}
	if sess.Cwd() != projDir {
		t.Fatalf("Cwd mutated after failed SetCwd: %q", sess.Cwd())
	}

	// History navigation with draft preservation and dedupe.
	sess.AddHistory("  ")
	sess.AddHistory("ls")
	sess.AddHistory("ls") // consecutive duplicate ignored
	sess.AddHistory("pwd")
	sess.AddHistory("go test")
	hist := sess.History()
	if len(hist) != 3 || hist[0] != "ls" || hist[1] != "pwd" || hist[2] != "go test" {
		t.Fatalf("History() = %#v", hist)
	}
	if got, ok := sess.HistoryPrev("draft-cmd"); !ok || got != "go test" {
		t.Fatalf("HistoryPrev(1) = (%q, %v)", got, ok)
	}
	if got, ok := sess.HistoryPrev("ignored"); !ok || got != "pwd" {
		t.Fatalf("HistoryPrev(2) = (%q, %v)", got, ok)
	}
	if got, ok := sess.HistoryPrev("ignored"); !ok || got != "ls" {
		t.Fatalf("HistoryPrev(3) = (%q, %v)", got, ok)
	}
	if _, ok := sess.HistoryPrev("ignored"); ok {
		t.Fatalf("HistoryPrev at oldest entry should return false")
	}
	if got, ok := sess.HistoryNext(); !ok || got != "pwd" {
		t.Fatalf("HistoryNext(1) = (%q, %v)", got, ok)
	}
	if got, ok := sess.HistoryNext(); !ok || got != "go test" {
		t.Fatalf("HistoryNext(2) = (%q, %v)", got, ok)
	}
	if got, ok := sess.HistoryNext(); !ok || got != "draft-cmd" {
		t.Fatalf("HistoryNext(draft) = (%q, %v), want draft-cmd", got, ok)
	}
	if _, ok := sess.HistoryNext(); ok {
		t.Fatalf("HistoryNext past end should return false")
	}
	sess.HistoryPrev("temp")
	sess.ResetHistoryCursor()
	if _, ok := sess.HistoryNext(); ok {
		t.Fatalf("HistoryNext after ResetHistoryCursor should return false")
	}

	// Builtins: IsBuiltin & RunBuiltin.
	if !sess.IsBuiltin("cd sub") || !sess.IsBuiltin("pwd") || !sess.IsBuiltin("clear") || !sess.IsBuiltin("exit") {
		t.Fatalf("expected builtins to be recognized")
	}
	if sess.IsBuiltin("pwd | cat") || sess.IsBuiltin("cd sub && ls") || sess.IsBuiltin("echo hi") {
		t.Fatalf("compound commands or non-builtins should not be IsBuiltin")
	}

	handled, out, clearBuf, quitBuf, err := sess.RunBuiltin("pwd")
	if !handled || err != nil || clearBuf || quitBuf || out != projDir+"\n" {
		t.Fatalf("RunBuiltin(pwd) = (%v, %q, %v, %v, %v)", handled, out, clearBuf, quitBuf, err)
	}

	handled, out, clearBuf, quitBuf, err = sess.RunBuiltin("cd sub")
	if !handled || err != nil || clearBuf || quitBuf || out != "" || sess.Cwd() != subDir {
		t.Fatalf("RunBuiltin(cd sub) failed: (%v, %q, %v) cwd=%q", handled, out, err, sess.Cwd())
	}

	handled, out, _, _, err = sess.RunBuiltin("cd -")
	if !handled || err != nil || sess.Cwd() != projDir || out != projDir+"\n" {
		t.Fatalf("RunBuiltin(cd -) failed: (%v, %q, %v) cwd=%q", handled, out, err, sess.Cwd())
	}

	handled, _, _, _, err = sess.RunBuiltin("cd ~")
	if !handled || err != nil || sess.Cwd() != homeDir || sess.Prompt() != "~ $ " {
		t.Fatalf("RunBuiltin(cd ~) failed: cwd=%q prompt=%q err=%v", sess.Cwd(), sess.Prompt(), err)
	}

	handled, _, _, _, err = sess.RunBuiltin("cd")
	if !handled || err != nil || sess.Cwd() != homeDir {
		t.Fatalf("RunBuiltin(cd) failed: cwd=%q err=%v", sess.Cwd(), err)
	}

	handled, _, clearBuf, quitBuf, err = sess.RunBuiltin("clear")
	if !handled || err != nil || !clearBuf || quitBuf {
		t.Fatalf("RunBuiltin(clear) = (%v, clear=%v, quit=%v, err=%v)", handled, clearBuf, quitBuf, err)
	}

	handled, _, clearBuf, quitBuf, err = sess.RunBuiltin("exit")
	if !handled || err != nil || clearBuf || !quitBuf {
		t.Fatalf("RunBuiltin(exit) = (%v, clear=%v, quit=%v, err=%v)", handled, clearBuf, quitBuf, err)
	}

	handled, _, _, _, err = sess.RunBuiltin("echo hello")
	if handled || err != nil {
		t.Fatalf("RunBuiltin(echo) should not be handled")
	}

	// Reset cwd to projDir for completion tests.
	if err := sess.SetCwd(projDir); err != nil {
		t.Fatal(err)
	}

	// First token: completes both builtins ("cd", "clear") and matching files ("clean.go").
	pfx, cands := sess.CompleteToken("c")
	if pfx != "c" {
		t.Fatalf("CompleteToken('c') prefix = %q", pfx)
	}
	wantFirst := []string{"cd", "clean.go", "clear"}
	if strings.Join(cands, ",") != strings.Join(wantFirst, ",") {
		t.Fatalf("CompleteToken('c') = %#v, want %#v", cands, wantFirst)
	}

	// Second token: completes files/dirs only (NOT builtins).
	pfx, cands = sess.CompleteToken("ls c")
	if pfx != "c" || len(cands) != 1 || cands[0] != "clean.go" {
		t.Fatalf("CompleteToken('ls c') = (%q, %#v), want ('c', ['clean.go'])", pfx, cands)
	}

	// Subdirectory path completion.
	pfx, cands = sess.CompleteToken("cat sub/b")
	if pfx != "sub/b" || len(cands) != 1 || cands[0] != "sub/beta.go" {
		t.Fatalf("CompleteToken('cat sub/b') = (%q, %#v)", pfx, cands)
	}

	// Trailing space lists non-hidden entries (excludes .secret).
	pfx, cands = sess.CompleteToken("ls ")
	if pfx != "" {
		t.Fatalf("CompleteToken('ls ') prefix = %q", pfx)
	}
	for _, c := range cands {
		if c == ".secret" {
			t.Fatalf("unexpected hidden file %q in non-dot completion", c)
		}
	}
	// Dot prefix includes hidden entries.
	pfx, cands = sess.CompleteToken("ls .")
	if pfx != "." || len(cands) != 1 || cands[0] != ".secret" {
		t.Fatalf("CompleteToken('ls .') = (%q, %#v), want ('.', ['.secret'])", pfx, cands)
	}

	// Tilde path completion.
	pfx, cands = sess.CompleteToken("cd ~/Proj")
	if pfx != "~/Proj" || len(cands) != 1 || cands[0] != "~/Projects/" {
		t.Fatalf("CompleteToken('cd ~/Proj') = (%q, %#v)", pfx, cands)
	}

	// ActiveProcess & Interrupt.
	if sess.ActiveProcess() != nil || sess.Interrupt() {
		t.Fatalf("expected no active process initially")
	}
	if runtime.GOOS != "js" && runtime.GOOS != "windows" {
		proc, err := StartProcess(55, projDir, "sleep 30", nil)
		if err != nil {
			t.Fatalf("StartProcess failed: %v", err)
		}
		sess.SetActiveProcess(proc)
		if sess.ActiveProcess() != proc {
			t.Fatalf("ActiveProcess() mismatch")
		}
		if !sess.Interrupt() {
			t.Fatalf("Interrupt() = false for running process")
		}
		_, _ = proc.Wait()
		if sess.Interrupt() {
			t.Fatalf("Interrupt() = true after process already exited")
		}
	}
}

func TestProcessDetachesFromControllingTTY(t *testing.T) {
	if runtime.GOOS == "js" || runtime.GOOS == "windows" {
		t.Skip("POSIX session semantics only apply on Unix")
	}
	out, code, err := RunShellCommand("", `ps -o pid=,pgid=,sid= -p $$`, 5*time.Second)
	if err != nil || code != 0 {
		t.Fatalf("RunShellCommand ps failed: code=%d err=%v out=%q", code, err, out)
	}
	fields := strings.Fields(out)
	if len(fields) != 3 {
		t.Fatalf("unexpected ps output: %q", out)
	}
	pid, pgid, sid := fields[0], fields[1], fields[2]
	if pid != pgid || pid != sid {
		t.Fatalf("expected child to lead its own session/pgrp (pid=%s pgid=%s sid=%s)", pid, pgid, sid)
	}
	// Because the child has no controlling terminal, opening /dev/tty must fail.
	_, ttyCode, _ := RunShellCommand("", `: < /dev/tty`, 5*time.Second)
	if ttyCode == 0 {
		t.Fatalf("expected /dev/tty open to fail in detached session, got exit 0")
	}
}

func TestEshellHistoryIgnoredupsCapAndPersistence(t *testing.T) {
	dir := t.TempDir()
	histPath := filepath.Join(dir, "eshell_history")

	sess := NewEshellSession(dir)
	sess.SetHistoryFile(histPath)

	// Non-consecutive duplicates should move to the most recent slot (ignoredups).
	sess.AddHistory("pwd")
	sess.AddHistory("ls")
	sess.AddHistory("pwd")
	newest := sess.HistoryNewestFirst()
	if len(newest) != 2 || newest[0] != "pwd" || newest[1] != "ls" {
		t.Fatalf("HistoryNewestFirst with ignoredups = %v, want [pwd ls]", newest)
	}

	// Verify 1024-entry history cap matching EshellMaxHistorySize.
	for i := 0; i < EshellMaxHistorySize+25; i++ {
		sess.AddHistory(fmt.Sprintf("cmd-%04d", i))
	}
	if got := len(sess.History()); got != EshellMaxHistorySize {
		t.Fatalf("History len = %d, want %d", got, EshellMaxHistorySize)
	}
	newest = sess.HistoryNewestFirst()
	wantLatest := fmt.Sprintf("cmd-%04d", EshellMaxHistorySize+24)
	if newest[0] != wantLatest {
		t.Fatalf("newest entry = %q, want %q", newest[0], wantLatest)
	}

	// Reload into a fresh EshellSession from histPath and verify persistence.
	sess2 := NewEshellSession(dir)
	sess2.SetHistoryFile(histPath)
	reloaded := sess2.HistoryNewestFirst()
	if len(reloaded) != EshellMaxHistorySize || reloaded[0] != wantLatest {
		t.Fatalf("reloaded history mismatch: len=%d first=%q", len(reloaded), reloaded[0])
	}
}

func TestEshellCompleteTokenRich(t *testing.T) {
	if runtime.GOOS == "js" || runtime.GOOS == "windows" {
		t.Skip("requires POSIX PATH scanning and execute bits")
	}
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exePath := filepath.Join(binDir, "calc-eshell-fakebin")
	if err := os.WriteFile(exePath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)
	t.Setenv("CALC_TEST_ESHELL_ENV", "1")

	sess := NewEshellSession(dir)

	// Command position finds cached $PATH executables with detail "$PATH".
	pfx, items := sess.CompleteTokenRich("calc-eshell-")
	if pfx != "calc-eshell-" {
		t.Fatalf("CompleteTokenRich command prefix = %q", pfx)
	}
	foundBin := false
	for _, it := range items {
		if it.Label == "calc-eshell-fakebin" && it.Detail == "$PATH" {
			foundBin = true
		}
	}
	if !foundBin {
		t.Fatalf("expected calc-eshell-fakebin in rich completions, got %#v", items)
	}

	// Piped/chained second command enters command position too.
	pfx, items = sess.CompleteTokenRich("echo hi && calc-eshell-")
	if pfx != "calc-eshell-" || len(items) == 0 || items[0].Label != "calc-eshell-fakebin" {
		t.Fatalf("expected chained command completion for calc-eshell-fakebin, got pfx=%q items=%#v", pfx, items)
	}

	// Environment variable completion.
	pfx, items = sess.CompleteTokenRich("echo $CALC_TEST_ESH")
	if pfx != "$CALC_TEST_ESH" {
		t.Fatalf("env completion prefix = %q", pfx)
	}
	foundEnv := false
	for _, it := range items {
		if it.Label == "$CALC_TEST_ESHELL_ENV" && it.Detail == "env" {
			foundEnv = true
		}
	}
	if !foundEnv {
		t.Fatalf("expected $CALC_TEST_ESHELL_ENV in env completions, got %#v", items)
	}

	// Path completion still distinguishes dirs vs files cleanly.
	pfx, items = sess.CompleteTokenRich("ls not")
	if pfx != "not" || len(items) != 1 || items[0].Label != "notes.txt" || items[0].Detail != "file" {
		t.Fatalf("expected notes.txt file item, got pfx=%q items=%#v", pfx, items)
	}
}

func TestEshellColorEnvAndCommandPrep(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("native process execution test")
	}

	// Verify processEnvWithColors sets default color env without clobbering existing values,
	// and respects NO_COLOR.
	out, code, err := RunShellCommand("", `printf '%s|%s|%s' "$COLORTERM" "$CLICOLOR_FORCE" "$FORCE_COLOR"`, 5*time.Second)
	if err != nil || code != 0 || out != "truecolor|1|1" {
		t.Fatalf("color env = (%q, %d, %v), want truecolor|1|1", out, code, err)
	}

	t.Setenv("NO_COLOR", "1")
	noColorEnv := processEnvWithColors([]string{"TERM=xterm-256color", "NO_COLOR=1"})
	for _, kv := range noColorEnv {
		if strings.HasPrefix(kv, "CLICOLOR_FORCE=") || strings.HasPrefix(kv, "FORCE_COLOR=") {
			t.Fatalf("expected NO_COLOR=1 to suppress force color vars, got %#v", noColorEnv)
		}
	}
	t.Setenv("NO_COLOR", "")

	// Redirected/piped upstream commands and explicit color flags must remain unaltered.
	if got := PrepareEshellCommand("ls -la | wc -l"); got != "ls -la | wc -l" {
		t.Fatalf("piped upstream ls rewritten unexpectedly: %q", got)
	}
	if got := PrepareEshellCommand("ls > out.txt"); got != "ls > out.txt" {
		t.Fatalf("redirected ls rewritten unexpectedly: %q", got)
	}
	if got := PrepareEshellCommand("ls --color=never -la"); got != "ls --color=never -la" {
		t.Fatalf("explicit --color=never overridden: %q", got)
	}

	// Verify StartEshellProcess captures real ANSI escapes from shell commands.
	dir := t.TempDir()
	proc, err := StartEshellProcess(88, dir, `printf '\033[32mgreen\033[0m\n'`, nil)
	if err != nil {
		t.Fatalf("StartEshellProcess failed: %v", err)
	}
	var raw bytes.Buffer
	var done ProcessEvent
	for ev := range proc.Events() {
		if len(ev.Chunk) > 0 {
			raw.Write(ev.Chunk)
		}
		if ev.Done {
			done = ev
		}
	}
	if done.ExitCode != 0 || done.Err != nil {
		t.Fatalf("StartEshellProcess done = %+v", done)
	}
	plain, styles := ParseANSI(raw.Bytes())
	if plain != "green\n" || len(styles) < 1 || len(styles[0]) != 1 || styles[0][0].FG != ansi16Palette[2] {
		t.Fatalf("StartEshellProcess ANSI parsed = plain=%q styles=%#v", plain, styles)
	}
}

func TestEshellPTYColorsAndFastfetchIP(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("PTY test requires Linux/macOS")
	}

	dir := t.TempDir()
	// 1. Verify eshell runs on a real TTY (isatty(0/1) == true) and DSR probes resolve cleanly.
	proc, err := StartEshellProcessWithSize(89, 100, 30, dir, `test -t 1 && printf '\033[6n\033[36mtty-ok\033[0m\n'`, nil)
	if err != nil {
		t.Fatalf("StartEshellProcessWithSize failed: %v", err)
	}
	var raw bytes.Buffer
	var done ProcessEvent
	for ev := range proc.Events() {
		if len(ev.Chunk) > 0 {
			raw.Write(ev.Chunk)
		}
		if ev.Done {
			done = ev
		}
	}
	if done.ExitCode != 0 || done.Err != nil {
		t.Fatalf("eshell PTY tty/DSR test failed: %+v raw=%q", done, raw.String())
	}
	plain, styles := ParseANSI(raw.Bytes())
	if !strings.Contains(plain, "tty-ok") || len(styles) == 0 || len(styles[0]) == 0 {
		t.Fatalf("expected styled tty-ok output, plain=%q styles=%#v", plain, styles)
	}

	// 2. Verify ip a / fastfetch emit genuine ANSI colors when available on host.
	for _, tc := range []struct {
		bin string
		cmd string
	}{
		{"ip", "ip a"},
		{"fastfetch", "fastfetch"},
	} {
		path := eshellCommandExists(tc.bin)
		if !path {
			continue
		}
		p, err := StartEshellProcess(90, dir, tc.cmd, nil)
		if err != nil {
			t.Fatalf("StartEshellProcess(%q) failed: %v", tc.cmd, err)
		}
		var out bytes.Buffer
		var evDone ProcessEvent
		for ev := range p.Events() {
			if len(ev.Chunk) > 0 {
				out.Write(ev.Chunk)
			}
			if ev.Done {
				evDone = ev
			}
		}
		if evDone.ExitCode != 0 {
			t.Fatalf("%q exit=%d err=%v out=%q", tc.cmd, evDone.ExitCode, evDone.Err, out.String())
		}
		if !bytes.ContainsRune(out.Bytes(), 0x1b) {
			t.Fatalf("expected %q on eshell PTY to emit ANSI escape codes, got plain %q", tc.cmd, out.String())
		}
	}
}
