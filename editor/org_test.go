package editor

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOrgHeadingInfo(t *testing.T) {
	tests := []struct {
		line      string
		wantLevel int
		wantTodo  string
		wantTitle string
		wantOK    bool
	}{
		{"* Heading", 1, "", "Heading", true},
		{"** TODO Write tests", 2, "TODO", "Write tests", true},
		{"*** DONE Ship feature", 3, "DONE", "Ship feature", true},
		{"* ", 1, "", "", true},
		{"* TODO", 1, "TODO", "", true},
		{"** DONE ", 2, "DONE", "", true},
		{"* TODOIST app", 1, "", "TODOIST app", true},
		{"* DONEZO", 1, "", "DONEZO", true},
		{"** TODO 中文标题", 2, "TODO", "中文标题", true},
		{"*NoSpace", 0, "", "", false},
		{"  * Indented", 0, "", "", false},
		{"***", 0, "", "", false},
		{"", 0, "", "", false},
		{"plain text", 0, "", "", false},
	}

	for _, tc := range tests {
		lv, todo, title, ok := OrgHeadingInfo(tc.line)
		if lv != tc.wantLevel || todo != tc.wantTodo || title != tc.wantTitle || ok != tc.wantOK {
			t.Errorf("OrgHeadingInfo(%q) = (%d, %q, %q, %v), want (%d, %q, %q, %v)",
				tc.line, lv, todo, title, ok, tc.wantLevel, tc.wantTodo, tc.wantTitle, tc.wantOK)
		}
	}
}

func TestOrgNextPrevHeading(t *testing.T) {
	buf := NewBuffer("notes.org", "intro\n* First\nbody 1\n** Second\nbody 2\n*** Third")

	if line, ok := OrgNextHeading(buf, 0); !ok || line != 1 {
		t.Errorf("OrgNextHeading(0) = (%d, %v), want (1, true)", line, ok)
	}
	if line, ok := OrgNextHeading(buf, 1); !ok || line != 3 {
		t.Errorf("OrgNextHeading(1) = (%d, %v), want (3, true)", line, ok)
	}
	if line, ok := OrgNextHeading(buf, 3); !ok || line != 5 {
		t.Errorf("OrgNextHeading(3) = (%d, %v), want (5, true)", line, ok)
	}
	if _, ok := OrgNextHeading(buf, 5); ok {
		t.Error("OrgNextHeading(5) should return false at last heading")
	}

	if line, ok := OrgPrevHeading(buf, 5); !ok || line != 3 {
		t.Errorf("OrgPrevHeading(5) = (%d, %v), want (3, true)", line, ok)
	}
	if line, ok := OrgPrevHeading(buf, 3); !ok || line != 1 {
		t.Errorf("OrgPrevHeading(3) = (%d, %v), want (1, true)", line, ok)
	}
	if _, ok := OrgPrevHeading(buf, 1); ok {
		t.Error("OrgPrevHeading(1) should return false before first heading")
	}
	if _, ok := OrgNextHeading(nil, 0); ok {
		t.Error("OrgNextHeading(nil) should return false")
	}
	if _, ok := OrgPrevHeading(nil, 0); ok {
		t.Error("OrgPrevHeading(nil) should return false")
	}
}

func TestOrgCycleTodo(t *testing.T) {
	buf := NewBuffer("todo.org", "* Task 任务\nplain line\n** ")

	// Non-heading returns false.
	if st, ok := OrgCycleTodo(buf, 1); ok || st != "" {
		t.Fatalf("OrgCycleTodo on plain line = (%q, %v), want ('', false)", st, ok)
	}

	// Cycle "" -> "TODO" -> "DONE" -> "" with single-step Undo verification.
	buf.SetPoint(4) // inside "Task"
	st, ok := OrgCycleTodo(buf, 0)
	if !ok || st != "TODO" || buf.Line(0) != "* TODO Task 任务" {
		t.Fatalf("cycle 1: state=%q ok=%v line=%q", st, ok, buf.Line(0))
	}

	st, ok = OrgCycleTodo(buf, 0)
	if !ok || st != "DONE" || buf.Line(0) != "* DONE Task 任务" {
		t.Fatalf("cycle 2: state=%q ok=%v line=%q", st, ok, buf.Line(0))
	}

	st, ok = OrgCycleTodo(buf, 0)
	if !ok || st != "" || buf.Line(0) != "* Task 任务" {
		t.Fatalf("cycle 3: state=%q ok=%v line=%q", st, ok, buf.Line(0))
	}

	// Each cycle must revert in a single Undo call.
	if !buf.Undo() || buf.Line(0) != "* DONE Task 任务" {
		t.Fatalf("undo 1 got %q, want '* DONE Task 任务'", buf.Line(0))
	}
	if !buf.Undo() || buf.Line(0) != "* TODO Task 任务" {
		t.Fatalf("undo 2 got %q, want '* TODO Task 任务'", buf.Line(0))
	}
	if !buf.Undo() || buf.Line(0) != "* Task 任务" {
		t.Fatalf("undo 3 got %q, want '* Task 任务'", buf.Line(0))
	}
	if buf.Point() != 4 {
		t.Errorf("undo restored point=%d, want 4", buf.Point())
	}

	// Empty-title heading cycles cleanly too.
	if st, ok := OrgCycleTodo(buf, 2); !ok || st != "TODO" || buf.Line(2) != "** TODO" {
		t.Fatalf("empty-title cycle 1: state=%q ok=%v line=%q", st, ok, buf.Line(2))
	}
	if st, ok := OrgCycleTodo(buf, 2); !ok || st != "DONE" || buf.Line(2) != "** DONE" {
		t.Fatalf("empty-title cycle 2: state=%q ok=%v line=%q", st, ok, buf.Line(2))
	}
	if st, ok := OrgCycleTodo(buf, 2); !ok || st != "" || buf.Line(2) != "** " {
		t.Fatalf("empty-title cycle 3: state=%q ok=%v line=%q", st, ok, buf.Line(2))
	}

	// Read-only buffer rejects mutation.
	buf.SetReadOnly(true)
	if _, ok := OrgCycleTodo(buf, 0); ok {
		t.Error("OrgCycleTodo should fail on read-only buffer")
	}
}

func TestOrgPromoteDemoteHeading(t *testing.T) {
	buf := NewBuffer("outline.org", "* Top\nbody")

	if OrgPromoteHeading(buf, 0) {
		t.Error("OrgPromoteHeading should return false for level-1 heading")
	}
	if OrgDemoteHeading(buf, 1) {
		t.Error("OrgDemoteHeading should return false for non-heading")
	}

	if !OrgDemoteHeading(buf, 0) || buf.Line(0) != "** Top" {
		t.Fatalf("demote 1 failed: %q", buf.Line(0))
	}
	if !OrgDemoteHeading(buf, 0) || buf.Line(0) != "*** Top" {
		t.Fatalf("demote 2 failed: %q", buf.Line(0))
	}
	if !OrgPromoteHeading(buf, 0) || buf.Line(0) != "** Top" {
		t.Fatalf("promote 1 failed: %q", buf.Line(0))
	}
	if !OrgPromoteHeading(buf, 0) || buf.Line(0) != "* Top" {
		t.Fatalf("promote 2 failed: %q", buf.Line(0))
	}
	if !buf.Undo() || buf.Line(0) != "** Top" {
		t.Fatalf("undo promote failed: %q", buf.Line(0))
	}
}

func TestOrgInsertHeading(t *testing.T) {
	// Inherits nearest heading at/above line.
	buf := NewBuffer("notes.org", "* Root\n** Child\nsome details\n* Next")
	pt := OrgInsertHeading(buf, 2)
	want := "* Root\n** Child\nsome details\n** \n* Next"
	if buf.Text() != want {
		t.Fatalf("after insert got:\n%q\nwant:\n%q", buf.Text(), want)
	}
	if buf.Point() != pt || buf.Line(3) != "** " {
		t.Errorf("point=%d (returned %d), line 3=%q", buf.Point(), pt, buf.Line(3))
	}
	if line, col := buf.OffsetToLineCol(pt); line != 3 || col != 3 {
		t.Errorf("new point at (%d,%d), want (3,3)", line, col)
	}
	// Single undo reverts cleanly.
	if !buf.Undo() || buf.Text() != "* Root\n** Child\nsome details\n* Next" {
		t.Fatalf("undo insert heading failed: %q", buf.Text())
	}

	// Defaults to "* " when no heading exists at or above line.
	plain := NewBuffer("plain.org", "just a note")
	pt = OrgInsertHeading(plain, 0)
	if plain.Text() != "just a note\n* " {
		t.Fatalf("default insert got %q, want %q", plain.Text(), "just a note\n* ")
	}
	if pt != plain.Len() {
		t.Errorf("pt=%d, want %d", pt, plain.Len())
	}
}

func TestAutoIndentSchemeMode(t *testing.T) {
	tests := []struct {
		name string
		src  string
		line int
		want string
	}{
		{
			name: "special form define",
			src:  "(define (square x)\n",
			line: 1,
			want: "  ",
		},
		{
			name: "nested special form if",
			src:  "(define (abs x)\n  (if (< x 0)\n",
			line: 2,
			want: "    ",
		},
		{
			name: "special form define-command",
			src:  "  (define-command 'my-cmd\n",
			line: 1,
			want: "    ",
		},
		{
			name: "special form define-syntax",
			src:  "(define-syntax when\n",
			line: 1,
			want: "  ",
		},
		{
			name: "function call aligns to first arg on same line",
			src:  "(foo bar\n",
			line: 1,
			want: "     ",
		},
		{
			name: "function call without arg indents parenCol+2",
			src:  "  (foo\n",
			line: 1,
			want: "    ",
		},
		{
			name: "let bindings align under first binding",
			src:  "(let ((x 1)\n",
			line: 1,
			want: "      ",
		},
		{
			name: "let body after closed bindings indents parenCol+2",
			src:  "(let ((x 1)\n      (y 2))\n",
			line: 2,
			want: "  ",
		},
		{
			name: "ignores parens in strings comments and char literals",
			src:  "(define s \"(((\") ; (((\n#| ((( |#\n(define ch #\\()\n",
			line: 3,
			want: "",
		},
		{
			name: "balanced expression returns empty indent",
			src:  "(+ 1 2)\n",
			line: 1,
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			buf := NewBuffer("test.scm", tc.src)
			got := ComputeAutoIndent(buf, "scheme-mode", tc.line, 2, false)
			if got != tc.want {
				t.Errorf("ComputeAutoIndent(scheme-mode) = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAutoIndentOtherModes(t *testing.T) {
	// go-mode with tabs.
	goBuf := NewBuffer("main.go", "func main() {\n\tif ok { // open\n\t\treturn\n\t}\n}")
	if got := ComputeAutoIndent(goBuf, "go-mode", 1, 4, true); got != "\t" {
		t.Errorf("go-mode line 1 = %q, want \"\\t\"", got)
	}
	if got := ComputeAutoIndent(goBuf, "go-mode", 2, 4, true); got != "\t\t" {
		t.Errorf("go-mode line 2 = %q, want \"\\t\\t\"", got)
	}
	if got := ComputeAutoIndent(goBuf, "go-mode", 3, 4, true); got != "\t" {
		t.Errorf("go-mode line 3 (closing brace) = %q, want \"\\t\"", got)
	}
	if got := ComputeAutoIndent(goBuf, "go-mode", 4, 4, true); got != "" {
		t.Errorf("go-mode line 4 (top closing brace) = %q, want \"\"", got)
	}

	// rust-mode with lifetime 'a and trailing comment.
	rustBuf := NewBuffer("lib.rs", "fn parse<'a>(s: &'a str) { // start\n")
	if got := ComputeAutoIndent(rustBuf, "rust-mode", 1, 4, false); got != "    " {
		t.Errorf("rust-mode line 1 = %q, want 4 spaces", got)
	}

	// c-mode / js-mode / ts-mode / cpp-mode closing paren/bracket dedent and switch case ':'.
	cBuf := NewBuffer("a.c", "    switch (x) {\n        case 1:\n        break;\n    }")
	if got := ComputeAutoIndent(cBuf, "c-mode", 2, 4, false); got != "            " {
		t.Errorf("c-mode after case: got %q, want 12 spaces", got)
	}
	if got := ComputeAutoIndent(cBuf, "cpp-mode", 3, 4, false); got != "    " {
		t.Errorf("cpp-mode closing brace got %q, want 4 spaces", got)
	}
	jsBuf := NewBuffer("a.js", "  const arr = (\n  )")
	if got := ComputeAutoIndent(jsBuf, "js-mode", 1, 2, false); got != "  " {
		t.Errorf("js-mode closing ')' after '(' got %q, want 2 spaces", got)
	}
	tsBuf := NewBuffer("a.ts", "  call(\n")
	if got := ComputeAutoIndent(tsBuf, "ts-mode", 1, 2, false); got != "    " {
		t.Errorf("ts-mode after '(' got %q, want 4 spaces", got)
	}

	// python-mode.
	pyBuf := NewBuffer("app.py", "def fib(n): # comment\n    if n < 2:\n        return n\n")
	if got := ComputeAutoIndent(pyBuf, "python-mode", 1, 4, false); got != "    " {
		t.Errorf("python-mode after def: got %q, want 4 spaces", got)
	}
	if got := ComputeAutoIndent(pyBuf, "python-mode", 2, 4, false); got != "        " {
		t.Errorf("python-mode after if: got %q, want 8 spaces", got)
	}
	if got := ComputeAutoIndent(pyBuf, "python-mode", 3, 4, false); got != "        " {
		t.Errorf("python-mode inherit got %q, want 8 spaces", got)
	}

	// text-mode inherits previous non-empty line whitespace.
	txtBuf := NewBuffer("note.txt", "    indented paragraph\n\nnext")
	if got := ComputeAutoIndent(txtBuf, "text-mode", 2, 4, false); got != "    " {
		t.Errorf("text-mode inherit got %q, want 4 spaces", got)
	}
}

func TestIndentRegionAndIndentLine(t *testing.T) {
	// Scheme IndentRegion inside a single undo group.
	rawScheme := "(define (f x)\n(if (< x 0)\n(- x)\n\n(+ x 1)))"
	buf := NewBuffer("f.scm", rawScheme)

	count := IndentRegion(buf, "scheme-mode", 0, buf.Len(), 2, false)
	wantScheme := "(define (f x)\n  (if (< x 0)\n    (- x)\n\n    (+ x 1)))"
	if buf.Text() != wantScheme {
		t.Fatalf("IndentRegion(scheme-mode) got:\n%s\nwant:\n%s", buf.Text(), wantScheme)
	}
	if count != 4 {
		t.Errorf("IndentRegion count = %d, want 4 non-empty lines", count)
	}

	// Entire IndentRegion must undo in a single step.
	if !buf.Undo() || buf.Text() != rawScheme {
		t.Fatalf("single Undo after IndentRegion failed:\n%s", buf.Text())
	}

	// Go IndentRegion with reversed bounds and trailing newline exclusion.
	rawGo := "func add(a, b int) int {\nsum := a + b\nreturn sum\n}\nuntouched"
	goBuf := NewBuffer("add.go", rawGo)
	endOfFunc := goBuf.LineStartOffset(4) // right after "}\n"
	n := IndentRegion(goBuf, "go-mode", endOfFunc, 0, 4, true)
	wantGo := "func add(a, b int) int {\n\tsum := a + b\n\treturn sum\n}\nuntouched"
	if goBuf.Text() != wantGo {
		t.Fatalf("IndentRegion(go-mode) got:\n%q\nwant:\n%q", goBuf.Text(), wantGo)
	}
	if n != 4 {
		t.Errorf("go IndentRegion count = %d, want 4", n)
	}

	// IndentLine returns byte offset of first non-whitespace char.
	single := NewBuffer("t.py", "def f():\nreturn 1")
	off := IndentLine(single, "python-mode", 1, 4, false)
	if single.Text() != "def f():\n    return 1" {
		t.Fatalf("IndentLine got %q", single.Text())
	}
	wantOff := single.LineStartOffset(1) + 4
	if off != wantOff {
		t.Errorf("IndentLine returned %d, want %d", off, wantOff)
	}
}

func TestAutoPairInsertAndBackspace(t *testing.T) {
	buf := NewBuffer("pair.scm", "")

	// Open parens/brackets/braces insert matching pairs and position point in between.
	for _, tc := range []struct {
		open rune
		want string
	}{
		{'(', "()"},
		{'[', "[]"},
		{'{', "{}"},
	} {
		b := NewBuffer("t", "")
		if !AutoPairInsert(b, tc.open) {
			t.Fatalf("AutoPairInsert(%q) returned false", tc.open)
		}
		if b.Text() != tc.want || b.Point() != 1 {
			t.Errorf("after %q: text=%q point=%d, want %q point=1", tc.open, b.Text(), b.Point(), tc.want)
		}
		// Skip over closing delimiter.
		closeR := rune(tc.want[1])
		if !AutoPairInsert(b, closeR) {
			t.Fatalf("AutoPairInsert skip(%q) returned false", closeR)
		}
		if b.Text() != tc.want || b.Point() != 2 {
			t.Errorf("after skip %q: text=%q point=%d, want %q point=2", closeR, b.Text(), b.Point(), tc.want)
		}
	}

	// Do not auto-pair opening delimiter immediately before an alphanumeric rune.
	wordBuf := NewBuffer("w", "hello")
	wordBuf.SetPoint(0)
	if AutoPairInsert(wordBuf, '(') {
		t.Error("AutoPairInsert('(') before alphanumeric should return false")
	}

	// Closing delimiter does not skip if next rune does not match.
	if AutoPairInsert(wordBuf, ')') {
		t.Error("AutoPairInsert(')') before 'h' should return false")
	}

	// Double quotes: pair, skip, backslash escape, word prefix.
	if !AutoPairInsert(buf, '"') || buf.Text() != `""` || buf.Point() != 1 {
		t.Fatalf("quote pair: text=%q point=%d", buf.Text(), buf.Point())
	}
	// Typing quote after odd backslash should NOT skip closing quote.
	buf.InsertChar('\\')
	if AutoPairInsert(buf, '"') {
		t.Error("quote after odd backslash should return false")
	}
	// Typing second backslash (even backslashes) allows skipping closing quote.
	buf.InsertChar('\\')
	if !AutoPairInsert(buf, '"') || buf.Point() != buf.Len() {
		t.Fatalf("quote after even backslashes should skip closing quote: text=%q point=%d", buf.Text(), buf.Point())
	}
	// Quote immediately after alphanumeric should NOT auto-pair.
	alphaBuf := NewBuffer("a", "abc")
	alphaBuf.SetPoint(3)
	if AutoPairInsert(alphaBuf, '"') {
		t.Error("quote immediately after alphanumeric should return false")
	}

	// AutoPairBackspace deletes both delimiters in a single undo group.
	for _, pair := range []string{"()", "[]", "{}", `""`} {
		b := NewBuffer("bs", "中"+pair+"文")
		mid := len("中") + 1
		b.SetPoint(mid)
		if !AutoPairBackspace(b) {
			t.Fatalf("AutoPairBackspace(%q) returned false", pair)
		}
		if b.Text() != "中文" || b.Point() != len("中") {
			t.Errorf("after backspace %q: text=%q point=%d", pair, b.Text(), b.Point())
		}
		if !b.Undo() || b.Text() != "中"+pair+"文" || b.Point() != mid {
			t.Errorf("undo after backspace %q: text=%q point=%d, want %q point=%d",
				pair, b.Text(), b.Point(), "中"+pair+"文", mid)
		}
	}

	// Non-matching or non-empty pair is not handled by AutoPairBackspace.
	nonEmpty := NewBuffer("ne", "(x)")
	nonEmpty.SetPoint(1)
	if AutoPairBackspace(nonEmpty) {
		t.Error("AutoPairBackspace should return false for '(x)'")
	}
	mismatch := NewBuffer("mm", "(]")
	mismatch.SetPoint(1)
	if AutoPairBackspace(mismatch) {
		t.Error("AutoPairBackspace should return false for '(]'")
	}
}

func TestAutoPairString(t *testing.T) {
	s, cur, ok := AutoPairInsertString("", 0, '(')
	if !ok || s != "()" || cur != 1 {
		t.Fatalf("AutoPairInsertString('(') got (%q, %d, %v)", s, cur, ok)
	}
	s, cur, ok = AutoPairInsertString(s, cur, ')')
	if !ok || s != "()" || cur != 2 {
		t.Fatalf("AutoPairInsertString(')') skip got (%q, %d, %v)", s, cur, ok)
	}
	s, cur, ok = AutoPairInsertString("中[]文", len("中["), ']')
	if !ok || s != "中[]文" || cur != len("中[]") {
		t.Fatalf("UTF-8 skip got (%q, %d, %v)", s, cur, ok)
	}
	s, cur, ok = AutoPairBackspaceString("中\"\"文", len("中\""))
	if !ok || s != "中文" || cur != len("中") {
		t.Fatalf("AutoPairBackspaceString('\"\"') got (%q, %d, %v)", s, cur, ok)
	}
	// Backspace before word-adj quote/non-empty pair does not trigger.
	if _, _, ok := AutoPairInsertString("foo", 3, '"'); ok {
		t.Fatalf("AutoPairInsertString('\"') after word rune should return false")
	}
}

func TestFileStamp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.txt")

	// Missing and empty paths return Valid=false.
	if st := StatFileStamp(""); st.Valid {
		t.Error("StatFileStamp('') should be invalid")
	}
	if st := StatFileStamp(path); st.Valid {
		t.Error("StatFileStamp on missing file should be invalid")
	}
	if HasFileChangedOnDisk(path, FileStamp{}) {
		t.Error("HasFileChangedOnDisk with invalid prev stamp should be false")
	}

	if err := os.WriteFile(path, []byte("v1"), 0o644); err != nil {
		t.Fatalf("write sample: %v", err)
	}
	stamp1 := StatFileStamp(path)
	if !stamp1.Valid || stamp1.Size != 2 {
		t.Fatalf("stamp1 = %+v, want Valid=true Size=2", stamp1)
	}
	if HasFileChangedOnDisk(path, stamp1) {
		t.Error("unchanged file reported as changed")
	}

	// Size change triggers detection.
	if err := os.WriteFile(path, []byte("version-2"), 0o644); err != nil {
		t.Fatalf("rewrite sample: %v", err)
	}
	if !HasFileChangedOnDisk(path, stamp1) {
		t.Error("size-changed file not detected")
	}

	// Mtime-only change (same size) triggers detection.
	stamp2 := StatFileStamp(path)
	later := stamp2.ModTime.Add(5 * time.Second)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatalf("chtimes: %v", err)
	}
	if !HasFileChangedOnDisk(path, stamp2) {
		t.Error("mtime-changed file not detected")
	}

	// Deleted file triggers detection.
	stamp3 := StatFileStamp(path)
	if err := os.Remove(path); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if !HasFileChangedOnDisk(path, stamp3) {
		t.Error("deleted file not detected as changed")
	}
}
