package editor

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assertAVLInvariants(t *testing.T, b *Buffer) {
	t.Helper()
	var check func(n *pieceNode) (height, totalBytes, totalLFs int)
	check = func(n *pieceNode) (int, int, int) {
		if n == nil {
			return 0, 0, 0
		}
		if n.length <= 0 {
			t.Fatalf("invalid piece with non-positive length %d", n.length)
		}
		lh, lb, llf := check(n.left)
		rh, rb, rlf := check(n.right)
		bf := lh - rh
		if bf < -1 || bf > 1 {
			t.Fatalf("AVL balance factor out of range: %d (lh=%d rh=%d)", bf, lh, rh)
		}
		expectedH := lh + 1
		if rh > lh {
			expectedH = rh + 1
		}
		if n.height != expectedH {
			t.Fatalf("height mismatch: got %d, want %d", n.height, expectedH)
		}
		expectedBytes := lb + n.length + rb
		if n.subtreeBytes != expectedBytes {
			t.Fatalf("subtreeBytes mismatch: got %d, want %d", n.subtreeBytes, expectedBytes)
		}
		expectedLFs := llf + n.lfCount + rlf
		if n.subtreeLFs != expectedLFs {
			t.Fatalf("subtreeLFs mismatch: got %d, want %d", n.subtreeLFs, expectedLFs)
		}
		backing := b.backing(n.source)
		actualLFs := bytes.Count(backing[n.offset:n.offset+n.length], []byte{'\n'})
		if n.lfCount != actualLFs {
			t.Fatalf("piece lfCount mismatch: got %d, want %d", n.lfCount, actualLFs)
		}
		return expectedH, expectedBytes, expectedLFs
	}
	check(b.root)
}

func TestBufferBasicAndLines(t *testing.T) {
	b := NewBuffer("test.scm", "alpha\nbeta\ngamma")
	if b.Name() != "test.scm" {
		t.Fatalf("Name() = %q, want test.scm", b.Name())
	}
	if b.Dirty() {
		t.Fatalf("new buffer should not be dirty")
	}
	if b.Len() != len("alpha\nbeta\ngamma") {
		t.Fatalf("Len() = %d, want %d", b.Len(), len("alpha\nbeta\ngamma"))
	}
	if b.LineCount() != 3 {
		t.Fatalf("LineCount() = %d, want 3", b.LineCount())
	}
	wantLines := []string{"alpha", "beta", "gamma"}
	for i, want := range wantLines {
		if got := b.Line(i); got != want {
			t.Fatalf("Line(%d) = %q, want %q", i, got, want)
		}
	}
	if got := b.Line(-1); got != "" {
		t.Fatalf("Line(-1) = %q, want empty", got)
	}
	if got := b.Line(3); got != "" {
		t.Fatalf("Line(3) = %q, want empty", got)
	}
	gotRange := b.LineRange(0, 3)
	if strings.Join(gotRange, "\n") != "alpha\nbeta\ngamma" {
		t.Fatalf("LineRange(0,3) = %#v", gotRange)
	}
	gotMid := b.LineRange(1, 2)
	if len(gotMid) != 1 || gotMid[0] != "beta" {
		t.Fatalf("LineRange(1,2) = %#v, want [beta]", gotMid)
	}

	b.Insert(6, "SUPER ")
	if !b.Dirty() {
		t.Fatalf("buffer should be dirty after insert")
	}
	if got := b.Text(); got != "alpha\nSUPER beta\ngamma" {
		t.Fatalf("Text() = %q", got)
	}
	if got := b.Line(1); got != "SUPER beta" {
		t.Fatalf("Line(1) = %q", got)
	}
	assertAVLInvariants(t, b)

	b.Delete(5, 7) // remove "\nSUPER "
	if got := b.Text(); got != "alphabeta\ngamma" {
		t.Fatalf("Text() after delete = %q", got)
	}
	if b.LineCount() != 2 {
		t.Fatalf("LineCount() = %d, want 2", b.LineCount())
	}
	assertAVLInvariants(t, b)
}

func TestBufferLoadAndSaveFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.scm")
	initial := "(define (fact n)\n  (if (= n 0) 1 (* n (fact (- n 1)))))\n"
	if err := os.WriteFile(p, []byte(initial), 0o644); err != nil {
		t.Fatal(err)
	}

	b, err := LoadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if b.Name() != "sample.scm" || b.Path() != p {
		t.Fatalf("unexpected name/path: %q / %q", b.Name(), b.Path())
	}
	if b.Dirty() || b.Text() != initial {
		t.Fatalf("loaded buffer mismatch: dirty=%v text=%q", b.Dirty(), b.Text())
	}

	b.Insert(0, "; factorial\n")
	if !b.Dirty() {
		t.Fatal("expected dirty after edit")
	}

	outPath := filepath.Join(dir, "saved.scm")
	if err := b.SaveFile(outPath); err != nil {
		t.Fatal(err)
	}
	if b.Dirty() {
		t.Fatal("expected clean after SaveFile")
	}
	disk, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(disk) != "; factorial\n"+initial {
		t.Fatalf("saved disk content mismatch: %q", string(disk))
	}

	// Undo past saved state marks dirty; redo restores clean; undo + divergent edit stays dirty.
	if !b.Undo() {
		t.Fatal("expected Undo to succeed")
	}
	if !b.Dirty() {
		t.Fatal("expected dirty after undoing saved edit")
	}
	if !b.Redo() {
		t.Fatal("expected Redo to succeed")
	}
	if b.Dirty() {
		t.Fatal("expected clean after redoing back to saved state")
	}
	if !b.Undo() {
		t.Fatal("expected second Undo to succeed")
	}
	b.Insert(0, "; other\n")
	if !b.Dirty() {
		t.Fatal("divergent edit must remain dirty (must not collide with saved revision)")
	}
}

func TestBufferUTF8AndCJK(t *testing.T) {
	text := "你好世界\nαβγ😀z\nplain"
	b := NewBuffer("utf8", text)

	// Force piece splits inside multi-byte text to verify chunk-boundary UTF-8 decoding.
	b.Insert(len("你好"), "中")
	b.Delete(len("你好"), len("中"))
	if b.Text() != text {
		t.Fatalf("roundtrip mismatch: %q", b.Text())
	}
	assertAVLInvariants(t, b)

	cases := []struct {
		offset int
		line   int
		col    int
	}{
		{0, 0, 0},
		{len("你"), 0, 1},
		{len("你好世界"), 0, 4},
		{len("你好世界\n"), 1, 0},
		{len("你好世界\nα"), 1, 1},
		{len("你好世界\nαβγ"), 1, 3},
		{len("你好世界\nαβγ😀"), 1, 4},
		{len("你好世界\nαβγ😀z"), 1, 5},
		{len("你好世界\nαβγ😀z\n"), 2, 0},
		{len(text), 2, 5},
	}
	for _, tc := range cases {
		gl, gc := b.OffsetToLineCol(tc.offset)
		if gl != tc.line || gc != tc.col {
			t.Errorf("OffsetToLineCol(%d) = (%d,%d), want (%d,%d)", tc.offset, gl, gc, tc.line, tc.col)
		}
		goff := b.LineColToOffset(tc.line, tc.col)
		if goff != tc.offset {
			t.Errorf("LineColToOffset(%d,%d) = %d, want %d", tc.line, tc.col, goff, tc.offset)
		}
	}

	// Column clamping beyond line end.
	if got := b.LineColToOffset(0, 999); got != len("你好世界") {
		t.Errorf("LineColToOffset(0,999) = %d, want %d", got, len("你好世界"))
	}

	// MoveChar across multi-byte runes and newlines.
	b.SetPoint(0)
	b.MoveChar(2)
	if b.Point() != len("你好") {
		t.Fatalf("after MoveChar(2): Point=%d, want %d", b.Point(), len("你好"))
	}
	b.MoveChar(-1)
	if b.Point() != len("你") {
		t.Fatalf("after MoveChar(-1): Point=%d, want %d", b.Point(), len("你"))
	}

	// MoveLine sticky goal column across shorter/longer UTF-8 lines.
	b.SetPoint(b.LineColToOffset(1, 4)) // after 😀 on line 1
	b.MoveLine(-1)                      // line 0 has 4 runes => col 4
	if l, c := b.OffsetToLineCol(b.Point()); l != 0 || c != 4 {
		t.Fatalf("MoveLine(-1) got (%d,%d), want (0,4)", l, c)
	}
	b.MoveLine(2) // line 2 has 5 runes => sticky col 4
	if l, c := b.OffsetToLineCol(b.Point()); l != 2 || c != 4 {
		t.Fatalf("MoveLine(2) got (%d,%d), want (2,4)", l, c)
	}
}

func TestBufferPointMarkAndKillLine(t *testing.T) {
	b := NewBuffer("edit", "first line\nsecond line\nthird")
	b.SetPoint(6) // "first |line"
	b.SetMark(0)
	if start, end, ok := b.Region(); !ok || start != 0 || end != 6 {
		t.Fatalf("Region() = (%d,%d,%v), want (0,6,true)", start, end, ok)
	}
	if b.RegionText() != "first " {
		t.Fatalf("RegionText() = %q", b.RegionText())
	}

	// Insert before point & after mark keeps both valid.
	b.Insert(3, "XX")
	if b.Point() != 8 {
		t.Fatalf("Point after insert before point = %d, want 8", b.Point())
	}
	if m, ok := b.Mark(); !ok || m != 0 {
		t.Fatalf("Mark = (%d,%v), want (0,true)", m, ok)
	}

	// Delete overlapping point clamps point safely.
	b.Delete(0, 10)
	if b.Point() != 0 {
		t.Fatalf("Point after overlapping delete = %d, want 0", b.Point())
	}
	b.ClearMark()
	if _, ok := b.Mark(); ok {
		t.Fatal("expected mark cleared")
	}

	// LineStart / LineEnd / KillLine.
	b2 := NewBuffer("kill", "abc def\nxyz")
	b2.SetPoint(4) // "abc |def\nxyz"
	if got := b2.LineStart(); got != 0 {
		t.Fatalf("LineStart = %d, want 0", got)
	}
	if got := b2.LineEnd(); got != 7 {
		t.Fatalf("LineEnd = %d, want 7", got)
	}
	b2.SetPoint(4)
	if killed := b2.KillLine(); killed != "def" {
		t.Fatalf("KillLine() = %q, want def", killed)
	}
	if b2.Text() != "abc \nxyz" {
		t.Fatalf("Text after first KillLine = %q", b2.Text())
	}
	// Second KillLine at EOL kills the newline.
	if killed := b2.KillLine(); killed != "\n" {
		t.Fatalf("second KillLine() = %q, want newline", killed)
	}
	if b2.Text() != "abc xyz" {
		t.Fatalf("Text after second KillLine = %q", b2.Text())
	}
}

func TestBufferUndoRedoCoalescingAndGroups(t *testing.T) {
	b := NewBuffer("undo", "")
	// Sequential single-rune typing coalesces into one undo step.
	for _, r := range "hello" {
		b.Insert(b.Point(), string(r))
	}
	if b.Text() != "hello" {
		t.Fatalf("Text = %q", b.Text())
	}
	if !b.Undo() {
		t.Fatal("expected Undo to revert coalesced typing")
	}
	if b.Text() != "" {
		t.Fatalf("after single Undo of coalesced word, Text = %q, want empty", b.Text())
	}
	if b.Dirty() {
		t.Fatal("expected clean after undoing back to initial empty buffer")
	}
	if !b.Redo() || b.Text() != "hello" {
		t.Fatalf("Redo failed: Text = %q", b.Text())
	}

	// Cursor movement breaks coalescing.
	b.SetPoint(5)
	b.Insert(b.Point(), "!")
	if !b.Undo() || b.Text() != "hello" {
		t.Fatalf("expected only '!' undone, got %q", b.Text())
	}

	// Explicit nested undo group.
	b.BeginUndoGroup()
	b.Insert(0, "(")
	b.BeginUndoGroup()
	b.Insert(b.Len(), ")")
	b.EndUndoGroup()
	b.EndUndoGroup()
	if b.Text() != "(hello)" {
		t.Fatalf("grouped text = %q", b.Text())
	}
	if !b.Undo() || b.Text() != "hello" {
		t.Fatalf("undoing explicit group failed: got %q", b.Text())
	}
	if !b.Redo() || b.Text() != "(hello)" {
		t.Fatalf("redoing explicit group failed: got %q", b.Text())
	}
	assertAVLInvariants(t, b)
}

func TestBufferEdgeCases(t *testing.T) {
	b := NewBuffer("empty", "")
	if b.LineCount() != 1 || b.Line(0) != "" || b.Len() != 0 {
		t.Fatalf("empty buffer state wrong: len=%d lines=%d line0=%q", b.Len(), b.LineCount(), b.Line(0))
	}
	b.Delete(0, 10)
	b.Insert(-5, "a")
	b.Insert(999, "\n")
	if b.Text() != "a\n" || b.LineCount() != 2 || b.Line(0) != "a" || b.Line(1) != "" {
		t.Fatalf("trailing newline state wrong: text=%q lines=%d", b.Text(), b.LineCount())
	}
	b.Delete(0, b.Len())
	if b.Len() != 0 || b.LineCount() != 1 || b.Text() != "" {
		t.Fatalf("after delete all: len=%d lines=%d text=%q", b.Len(), b.LineCount(), b.Text())
	}
	assertAVLInvariants(t, b)
}

func TestBufferDifferentialRandomized(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	b := NewBuffer("rand", "initial\nline two\n你好\n")
	ref := "initial\nline two\n你好\n"
	history := []string{ref}
	histIdx := 0

	tokens := []string{"a", "b", "x\ny", "\n", "你好", "😀", "  ", "(define x 1)\n"}

	for step := 0; step < 300; step++ {
		op := rng.Intn(10)
		switch {
		case op < 5: // insert
			pos := 0
			if len(ref) > 0 {
				pos = rng.Intn(len(ref) + 1)
			}
			tok := tokens[rng.Intn(len(tokens))]
			b.BreakUndoBoundary()
			b.Insert(pos, tok)
			ref = ref[:pos] + tok + ref[pos:]
			history = append(history[:histIdx+1], ref)
			histIdx++
		case op < 8 && len(ref) > 0: // delete
			pos := rng.Intn(len(ref))
			delLen := 1 + rng.Intn(min(12, len(ref)-pos))
			b.BreakUndoBoundary()
			b.Delete(pos, delLen)
			ref = ref[:pos] + ref[pos+delLen:]
			history = append(history[:histIdx+1], ref)
			histIdx++
		case op == 8 && histIdx > 0: // undo
			if !b.Undo() {
				t.Fatalf("step %d: expected Undo to succeed", step)
			}
			histIdx--
			ref = history[histIdx]
		case op == 9 && histIdx+1 < len(history): // redo
			if !b.Redo() {
				t.Fatalf("step %d: expected Redo to succeed", step)
			}
			histIdx++
			ref = history[histIdx]
		}

		if got := b.Text(); got != ref {
			t.Fatalf("step %d: Text mismatch:\ngot:  %q\nwant: %q", step, got, ref)
		}
		refLines := strings.Split(ref, "\n")
		if b.LineCount() != len(refLines) {
			t.Fatalf("step %d: LineCount=%d, want %d", step, b.LineCount(), len(refLines))
		}
		if step%25 == 0 {
			assertAVLInvariants(t, b)
			gotLines := b.LineRange(0, b.LineCount())
			if len(gotLines) != len(refLines) {
				t.Fatalf("step %d: LineRange len=%d want %d", step, len(gotLines), len(refLines))
			}
			for i := range refLines {
				if gotLines[i] != refLines[i] {
					t.Fatalf("step %d line %d: got %q want %q", step, i, gotLines[i], refLines[i])
				}
			}
		}
	}
	assertAVLInvariants(t, b)
}

func BenchmarkBuffer50MB(b *testing.B) {
	const targetSize = 50 * 1024 * 1024 // 50 MB
	line := "(define (fibonacci n) (if (< n 2) n (+ (fibonacci (- n 1)) (fibonacci (- n 2)))))\n"
	repeats := targetSize / len(line)
	payload := bytes.Repeat([]byte(line), repeats)

	tmpDir := b.TempDir()
	filePath := filepath.Join(tmpDir, "huge50mb.scm")
	if err := os.WriteFile(filePath, payload, 0o644); err != nil {
		b.Fatal(err)
	}

	b.Run("Open50MB", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			buf, err := LoadFile(filePath)
			if err != nil {
				b.Fatal(err)
			}
			if buf.Len() != len(payload) {
				b.Fatalf("unexpected len %d", buf.Len())
			}
		}
	})

	buf, err := LoadFile(filePath)
	if err != nil {
		b.Fatal(err)
	}
	midLine := buf.LineCount() / 2
	midOffset := buf.LineStartOffset(midLine)

	b.Run("EditMiddle50MB", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			buf.BreakUndoBoundary()
			buf.Insert(midOffset, "; edited\n")
			buf.Undo()
		}
	})

	b.Run("ViewportRead40Lines50MB", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			lines := buf.LineRange(midLine, midLine+40)
			if len(lines) != 40 {
				b.Fatalf("got %d lines", len(lines))
			}
		}
	})
}

func TestBufferWordOperations(t *testing.T) {
	b := NewBuffer("words", "  hello_world123, 你好世界! café-42")
	b.SetPoint(0)

	// ForwardWord across ASCII, punctuation, CJK, and accented Unicode.
	p1 := b.ForwardWord()
	if got := b.ReadAt(0, p1); got != "  hello" {
		t.Fatalf("ForwardWord #1 = %q, want %q", got, "  hello")
	}
	p2 := b.ForwardWord()
	if got := b.ReadAt(p1, p2-p1); got != "_world123" {
		t.Fatalf("ForwardWord #2 = %q, want %q", got, "_world123")
	}
	p3 := b.ForwardWord()
	if got := b.ReadAt(p2, p3-p2); got != ", 你好世界" {
		t.Fatalf("ForwardWord #3 = %q, want %q", got, ", 你好世界")
	}
	p4 := b.ForwardWord()
	if got := b.ReadAt(p3, p4-p3); got != "! café" {
		t.Fatalf("ForwardWord #4 = %q, want %q", got, "! café")
	}
	p5 := b.ForwardWord()
	if got := b.ReadAt(p4, p5-p4); got != "-42" {
		t.Fatalf("ForwardWord #5 = %q, want %q", got, "-42")
	}
	if p5 != b.Len() {
		t.Fatalf("expected EOF, got %d vs %d", p5, b.Len())
	}

	// BackwardWord reverses cleanly.
	bp1 := b.BackwardWord()
	if got := b.ReadAt(bp1, b.Len()-bp1); got != "42" {
		t.Fatalf("BackwardWord #1 suffix = %q, want %q", got, "42")
	}
	bp2 := b.BackwardWord()
	if got := b.ReadAt(bp2, bp1-bp2); got != "café-" {
		t.Fatalf("BackwardWord #2 slice = %q, want %q", got, "café-")
	}

	// MarkWord sets mark at end of next word without moving point, and repeats extend.
	b.SetPoint(0)
	ms, me := b.MarkWord()
	if ms != 0 || b.Point() != 0 || b.ReadAt(ms, me-ms) != "  hello" {
		t.Fatalf("MarkWord #1 = (%d,%d) text=%q point=%d", ms, me, b.ReadAt(ms, me-ms), b.Point())
	}
	if b.RegionText() != "  hello" {
		t.Fatalf("RegionText after MarkWord #1 = %q", b.RegionText())
	}
	ms2, me2 := b.MarkWord()
	if ms2 != 0 || b.Point() != 0 || b.RegionText() != "  hello_world123" || b.ReadAt(ms2, me2-ms2) != "  hello_world123" {
		t.Fatalf("MarkWord #2 = (%d,%d) region=%q point=%d", ms2, me2, b.RegionText(), b.Point())
	}
	ms3, me3 := b.MarkWord()
	if ms3 != 0 || b.Point() != 0 || b.RegionText() != "  hello_world123, 你好世界" || b.ReadAt(ms3, me3-ms3) != "  hello_world123, 你好世界" {
		t.Fatalf("MarkWord #3 = (%d,%d) region=%q point=%d", ms3, me3, b.RegionText(), b.Point())
	}
	// MarkWordN(-1, true) shrinks back one word from the active mark.
	if _, _ = b.MarkWordN(-1, true); b.Point() != 0 || b.RegionText() != "  hello_world123, " {
		t.Fatalf("RegionText after MarkWordN(-1, true) = %q, point=%d", b.RegionText(), b.Point())
	}
	// After ClearMark, MarkWord starts fresh from point.
	b.ClearMark()
	if ms, me := b.MarkWord(); ms != 0 || b.ReadAt(ms, me-ms) != "  hello" || b.RegionText() != "  hello" {
		t.Fatalf("MarkWord after ClearMark = (%d,%d) region=%q", ms, me, b.RegionText())
	}

	// KillWord and BackwardKillWord.
	b2 := NewBuffer("kw", "alpha beta gamma")
	b2.SetPoint(0)
	if killed := b2.KillWord(); killed != "alpha" {
		t.Fatalf("KillWord = %q, want alpha", killed)
	}
	if b2.Text() != " beta gamma" {
		t.Fatalf("Text after KillWord = %q", b2.Text())
	}
	b2.BufferEnd()
	if killed := b2.BackwardKillWord(); killed != "gamma" {
		t.Fatalf("BackwardKillWord = %q, want gamma", killed)
	}
	if b2.Text() != " beta " {
		t.Fatalf("Text after BackwardKillWord = %q", b2.Text())
	}
	if !b2.Undo() || b2.Text() != " beta gamma" {
		t.Fatalf("Undo BackwardKillWord failed: %q", b2.Text())
	}
	assertAVLInvariants(t, b2)
}

func TestBufferLineAndBufferOps(t *testing.T) {
	b := NewBuffer("lines", "  \t indented\nsecond\n\nlast")
	b.SetPoint(1)
	if pos := b.BackToIndentation(); pos != 4 || b.ReadAt(pos, 8) != "indented" {
		t.Fatalf("BackToIndentation = %d (%q)", pos, b.ReadAt(pos, 8))
	}

	if got := b.BufferEnd(); got != b.Len() {
		t.Fatalf("BufferEnd = %d, want %d", got, b.Len())
	}
	if got := b.BufferStart(); got != 0 {
		t.Fatalf("BufferStart = %d, want 0", got)
	}

	// CountLinesInRange
	b3 := NewBuffer("cnt", "a\nb\nc")
	cases := [][3]int{
		{0, 0, 0},
		{0, 1, 1}, // "a"
		{0, 2, 1}, // "a\n"
		{0, 3, 2}, // "a\nb"
		{0, 4, 2}, // "a\nb\n"
		{0, 5, 3}, // "a\nb\nc"
		{5, 0, 3}, // reversed range
		{2, 4, 1}, // "b\n"
	}
	for _, tc := range cases {
		if got := b3.CountLinesInRange(tc[0], tc[1]); got != tc[2] {
			t.Errorf("CountLinesInRange(%d,%d) = %d, want %d", tc[0], tc[1], got, tc[2])
		}
	}

	// KillWholeLine on middle line, empty line, and last line.
	b.SetPoint(len("  \t indented\n") + 2) // inside "second"
	if killed := b.KillWholeLine(); killed != "second\n" {
		t.Fatalf("KillWholeLine middle = %q, want %q", killed, "second\n")
	}
	if b.Text() != "  \t indented\n\nlast" {
		t.Fatalf("after middle KillWholeLine: %q", b.Text())
	}
	// Empty line
	if killed := b.KillWholeLine(); killed != "\n" {
		t.Fatalf("KillWholeLine empty = %q, want newline", killed)
	}
	if b.Text() != "  \t indented\nlast" {
		t.Fatalf("after empty KillWholeLine: %q", b.Text())
	}
	// Last line without trailing newline
	if killed := b.KillWholeLine(); killed != "last" {
		t.Fatalf("KillWholeLine last = %q, want last", killed)
	}
	if b.Text() != "  \t indented\n" {
		t.Fatalf("after last KillWholeLine: %q", b.Text())
	}
	assertAVLInvariants(t, b)
}

func TestBufferCaseTransformsSingleUndo(t *testing.T) {
	b := NewBuffer("case", "hello world café")
	if !b.UpcaseRange(0, b.Len()) {
		t.Fatal("UpcaseRange expected true")
	}
	if b.Text() != "HELLO WORLD CAFÉ" {
		t.Fatalf("UpcaseRange = %q", b.Text())
	}
	// Idempotent call returns false.
	if b.UpcaseRange(0, b.Len()) {
		t.Fatal("UpcaseRange on already uppercase should return false")
	}
	// Single undo restores original.
	if !b.Undo() || b.Text() != "hello world café" {
		t.Fatalf("single Undo of UpcaseRange failed: %q", b.Text())
	}

	if !b.CapitalizeRange(0, b.Len()) {
		t.Fatal("CapitalizeRange expected true")
	}
	if b.Text() != "Hello World Café" {
		t.Fatalf("CapitalizeRange = %q", b.Text())
	}
	if !b.DowncaseRange(0, 5) {
		t.Fatal("DowncaseRange expected true")
	}
	if b.Text() != "hello World Café" {
		t.Fatalf("DowncaseRange = %q", b.Text())
	}
	if !b.Undo() || b.Text() != "Hello World Café" {
		t.Fatalf("single Undo of DowncaseRange failed: %q", b.Text())
	}
	if !b.Undo() || b.Text() != "hello world café" {
		t.Fatalf("single Undo of CapitalizeRange failed: %q", b.Text())
	}
	assertAVLInvariants(t, b)
}

func TestBufferReadOnlyOverwriteAndANSIStyles(t *testing.T) {
	b := NewBuffer("ro", "abc\ndef")
	b.SetPoint(1)
	b.SetReadOnly(true)
	if !b.ReadOnly() || !b.IsReadOnly() {
		t.Fatal("expected ReadOnly() and IsReadOnly() true")
	}
	b.Insert(0, "X")
	b.Delete(0, 2)
	b.InsertChar('Z')
	if b.KillLine() != "" || b.KillWholeLine() != "" || b.KillWord() != "" ||
		b.BackwardKillWord() != "" || b.DeleteForwardChar() != "" || b.DeleteBackwardChar() != "" {
		t.Fatal("read-only buffer must return empty on kill/delete helpers")
	}
	if b.UpcaseRange(0, 3) || b.DowncaseRange(0, 3) || b.CapitalizeRange(0, 3) {
		t.Fatal("read-only buffer must reject case transforms")
	}
	if b.Text() != "abc\ndef" || b.Dirty() {
		t.Fatalf("read-only buffer was mutated: %q dirty=%v", b.Text(), b.Dirty())
	}

	// Overwrite mode: replaces next rune on same line, inserts at EOL / newline.
	b.SetReadOnly(false)
	b.SetOverwriteMode(true)
	if !b.OverwriteMode() {
		t.Fatal("expected OverwriteMode true")
	}
	b2 := NewBuffer("ov", "a你c\nend")
	b2.SetOverwriteMode(true)
	b2.SetPoint(1) // before '你'
	b2.InsertChar('X')
	if b2.Text() != "aXc\nend" {
		t.Fatalf("overwrite multi-byte rune failed: %q", b2.Text())
	}
	// Single undo restores '你'.
	if !b2.Undo() || b2.Text() != "a你c\nend" {
		t.Fatalf("undo of overwrite InsertChar failed: %q", b2.Text())
	}
	// At EOL before '\n', InsertChar inserts rather than overwriting '\n'.
	b2.SetPoint(len("a你c"))
	b2.InsertChar('!')
	if b2.Text() != "a你c!\nend" {
		t.Fatalf("overwrite at EOL must not eat newline: %q", b2.Text())
	}
	// Newline always inserts.
	b2.SetPoint(0)
	b2.InsertChar('\n')
	if b2.Text() != "\na你c!\nend" {
		t.Fatalf("overwrite newline must insert: %q", b2.Text())
	}

	// ANSIStyles storage.
	spans := [][]Span{{{Start: 0, End: 3, FG: DraculaTheme.Green}}}
	b.SetANSIStyles(spans)
	if got := b.ANSIStyles(); len(got) != 1 || len(got[0]) != 1 || got[0][0].FG != DraculaTheme.Green {
		t.Fatalf("ANSIStyles mismatch: %+v", got)
	}
}
