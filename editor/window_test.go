package editor

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestWindowSplitTreeOperations(t *testing.T) {
	buf := NewBuffer("main.scm", "line0\nline1\nline2\nline3\nline4\n")
	sess := NewSession(80, 24, buf)

	if len(sess.Windows()) != 1 {
		t.Fatalf("expected 1 initial window, got %d", len(sess.Windows()))
	}
	w1 := sess.ActiveWindow()
	if w1 == nil || w1.X != 0 || w1.Y != 0 || w1.Width != 80 || w1.Height != 23 {
		t.Fatalf("unexpected initial window layout: %+v", w1)
	}
	// Refuses to delete sole window.
	if sess.DeleteWindow() {
		t.Fatal("DeleteWindow must refuse to delete the last remaining window")
	}

	// Split vertically (C-x 2) -> top/bottom.
	w2 := sess.SplitWindowBelow()
	if w2 == nil || len(sess.Windows()) != 2 {
		t.Fatalf("expected 2 windows after SplitWindowBelow, got %d", len(sess.Windows()))
	}
	if w1.Y != 0 || w2.Y != w1.Height || w1.Height+w2.Height != 23 {
		t.Fatalf("vertical split geometry wrong: w1=%+v w2=%+v", w1, w2)
	}

	// Split right (C-x 3) on w1 -> left │ right with 1-col divider.
	w3 := sess.SplitWindowRight()
	if w3 == nil || len(sess.Windows()) != 3 {
		t.Fatalf("expected 3 windows after SplitWindowRight, got %d", len(sess.Windows()))
	}
	if w1.Width+1+w3.Width != 80 || w3.X != w1.Width+1 {
		t.Fatalf("horizontal split geometry wrong: w1=%+v w3=%+v", w1, w3)
	}

	// WindowAt locates each pane accurately and returns nil on divider column.
	if got := sess.WindowAt(0, 0); got != w1 {
		t.Fatalf("WindowAt(0,0) = %v, want w1", got)
	}
	if got := sess.WindowAt(w3.X+1, 0); got != w3 {
		t.Fatalf("WindowAt(w3) = %v, want w3", got)
	}
	if got := sess.WindowAt(0, w2.Y+1); got != w2 {
		t.Fatalf("WindowAt(w2) = %v, want w2", got)
	}
	if got := sess.WindowAt(w1.Width, 0); got != nil {
		t.Fatalf("expected nil on vertical divider column %d, got %+v", w1.Width, got)
	}

	// Independent point sync when two windows view the SAME buffer.
	buf.SetPoint(buf.LineStartOffset(0))
	sess.OtherWindow(1) // -> w3
	if sess.ActiveWindow() != w3 {
		t.Fatalf("OtherWindow(1) = %v, want w3", sess.ActiveWindow())
	}
	buf.SetPoint(buf.LineStartOffset(3))
	sess.OtherWindow(-1) // -> w1
	if sess.ActiveWindow() != w1 {
		t.Fatalf("OtherWindow(-1) = %v, want w1", sess.ActiveWindow())
	}
	if buf.Point() != buf.LineStartOffset(0) {
		t.Fatalf("expected w1 point restored to line 0, got %d", buf.Point())
	}
	sess.OtherWindow(1) // -> w3
	if buf.Point() != buf.LineStartOffset(3) {
		t.Fatalf("expected w3 point restored to line 3, got %d", buf.Point())
	}

	// Render verifies vertical '│' divider and distinct active vs inactive mode-line.
	sess.Render()
	divCell := sess.Screen().CellAt(w1.Width, 0)
	if divCell.Rune != '│' {
		t.Fatalf("expected vertical divider '│' at (%d,0), got %q", w1.Width, divCell.Rune)
	}
	activeML := sess.Screen().CellAt(w3.X, w3.Y+w3.Height-1)
	inactiveML := sess.Screen().CellAt(w1.X, w1.Y+w1.Height-1)
	if activeML.BG == inactiveML.BG {
		t.Fatalf("active and inactive mode-lines should have distinct BG: active=%+v inactive=%+v", activeML.BG, inactiveML.BG)
	}

	// SwapWindows swaps buffers between active window and next window.
	buf2 := NewBuffer("other.scm", "other content\n")
	sess.AddBuffer(buf2) // w3 now shows buf2
	if w3.Buffer != buf2 || w2.Buffer != buf {
		t.Fatalf("unexpected buffers before swap")
	}
	if !sess.SwapWindows() {
		t.Fatal("SwapWindows expected true")
	}
	if w3.Buffer != buf || w2.Buffer != buf2 {
		t.Fatalf("SwapWindows did not swap buffers: w3=%q w2=%q", w3.Buffer.Name(), w2.Buffer.Name())
	}

	// DeleteWindow removes active window cleanly.
	if !sess.DeleteWindow() || len(sess.Windows()) != 2 {
		t.Fatalf("DeleteWindow failed, remaining=%d", len(sess.Windows()))
	}

	// DeleteOtherWindows collapses back to 1 full-size window.
	sess.DeleteOtherWindows()
	if len(sess.Windows()) != 1 {
		t.Fatalf("expected 1 window after DeleteOtherWindows, got %d", len(sess.Windows()))
	}
	sole := sess.ActiveWindow()
	if sole.Width != 80 || sole.Height != 23 {
		t.Fatalf("sole window should reclaim full dimensions, got %+v", sole)
	}
}

func TestWindowPrefixChordsAndDisplayToggles(t *testing.T) {
	sess := NewSession(80, 20, NewBuffer("doc", "hello world\n"))
	// C-x 3 splits right, C-x o switches, C-x 0 deletes, C-c m/l/t toggles display flags.
	sess.HandleBytes([]byte{0x18, '3'})
	if len(sess.Windows()) != 2 {
		t.Fatalf("C-x 3 should create 2 windows, got %d", len(sess.Windows()))
	}
	first := sess.ActiveWindow()
	sess.HandleBytes([]byte{0x18, 'o'})
	if sess.ActiveWindow() == first {
		t.Fatal("C-x o should move focus to other window")
	}
	sess.HandleBytes([]byte{0x18, '0'})
	if len(sess.Windows()) != 1 {
		t.Fatalf("C-x 0 should delete active window, got %d", len(sess.Windows()))
	}

	sess.HandleBytes([]byte{0x03, 'm'}) // C-c m
	if sess.ShowModeLine {
		t.Fatal("C-c m should toggle ShowModeLine off")
	}
	sess.HandleBytes([]byte{0x03, 'l'}) // C-c l
	if sess.ShowLineNumbers {
		t.Fatal("C-c l should toggle ShowLineNumbers off")
	}
	if sess.TruncateLines || !sess.WordWrap {
		t.Fatalf("expected default auto-wrap (TruncateLines=false, WordWrap=true), got TruncateLines=%v WordWrap=%v",
			sess.TruncateLines, sess.WordWrap)
	}
	sess.HandleBytes([]byte{0x03, 't'}) // C-c t
	if !sess.TruncateLines {
		t.Fatal("C-c t should toggle TruncateLines on")
	}
	sess.HandleBytes([]byte{0x03, 't'}) // C-c t again
	if sess.TruncateLines {
		t.Fatal("second C-c t should toggle TruncateLines back off")
	}
}

func TestPagerModeRenderingAndBadge(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 10; i++ {
		sb.WriteString("row ")
		sb.WriteByte(byte('0' + i))
		sb.WriteByte('\n')
	}
	buf := NewBuffer("*pager*", sb.String())
	buf.SetReadOnly(true)
	// Attach per-line ANSI style to line 0 ("row 0").
	buf.SetANSIStyles([][]Span{
		{{Start: 0, End: 3, FG: DraculaTheme.Green, Attr: AttrBold}},
	})

	sess := NewSession(40, 10, buf)
	sess.SetPagerMode(true)

	var out bytes.Buffer
	if _, err := sess.RenderTo(&out); err != nil {
		t.Fatal(err)
	}

	// Transparent BG must emit \x1b[49m.
	if !strings.Contains(out.String(), "\x1b[49m") {
		t.Fatalf("PagerMode must emit \\x1b[49m for transparent background, got %q", out.String())
	}

	// Line numbers hidden: column 0 row 0 must be 'r' in ANSI green+bold!
	c0 := sess.Screen().CellAt(0, 0)
	if c0.Rune != 'r' || c0.FG != DraculaTheme.Green || c0.Attr != AttrBold || !c0.BG.Transparent {
		t.Fatalf("PagerMode line 0 cell 0 mismatch: %+v", c0)
	}

	// 1:1 row alignment across all 10 rows (no mode-line hiding row 9).
	c9 := sess.Screen().CellAt(0, 9)
	if c9.Rune != 'r' {
		t.Fatalf("expected 1:1 line alignment on row 9, got %+v", c9)
	}

	// Bottom-right " SCROLL MODE " badge on row 9.
	badgeStart := 40 - len(" SCROLL MODE ")
	var gotBadge strings.Builder
	for x := badgeStart; x < 40; x++ {
		cell := sess.Screen().CellAt(x, 9)
		gotBadge.WriteRune(cell.Rune)
		if cell.BG != DraculaTheme.Purple {
			t.Fatalf("badge cell at x=%d should have purple BG, got %+v", x, cell.BG)
		}
	}
	if gotBadge.String() != " SCROLL MODE " {
		t.Fatalf("badge text = %q, want %q", gotBadge.String(), " SCROLL MODE ")
	}

	// When minibuffer is active in PagerMode, badge shifts up to row 8 so minibuffer on row 9 stays intact.
	sess.StartMinibuffer("Search: ", "foo", nil, nil)
	sess.Render()
	if sess.Screen().CellAt(0, 9).Rune != 'S' {
		t.Fatalf("expected minibuffer prompt on row 9, got %+v", sess.Screen().CellAt(0, 9))
	}
	if sess.Screen().CellAt(badgeStart+1, 8).Rune != 'S' {
		t.Fatalf("expected badge shifted to row 8 when minibuffer active, got %+v", sess.Screen().CellAt(badgeStart+1, 8))
	}
}

func TestRegionSearchAndFlashOverlays(t *testing.T) {
	buf := NewBuffer("ov.txt", "alpha beta gamma\nsecond line\n")
	buf.SetANSIStyles([][]Span{
		{{Start: 0, End: 5, FG: DraculaTheme.Cyan}},
	})
	// Select "alpha beta" [0, 10)
	buf.SetMark(0)
	buf.SetPoint(10)

	sess := NewSession(40, 10, buf)
	sess.SetShowLineNumbers(false)
	// Search highlight on "beta" [6, 10)
	sess.SetSearchSpans(map[int][]Span{
		0: {{Start: 6, End: 10}},
	})
	// Flash jump overlay on line 0, col 6 ('b' -> 'j')
	sess.SetOverlays([]OverlayCell{
		{Line: 0, Col: 6, Rune: 'j'},
	})
	sess.Render()

	// Col 0 ('a'): ANSI cyan FG + Region selection BG.
	c0 := sess.Screen().CellAt(0, 0)
	if c0.Rune != 'a' || c0.FG != DraculaTheme.Cyan || c0.BG != DraculaTheme.Selection {
		t.Fatalf("col 0 expected ANSI cyan + Selection bg, got %+v", c0)
	}
	// Col 7 ('e' in "beta"): Search yellow BG overrides Region selection BG.
	c7 := sess.Screen().CellAt(7, 0)
	if c7.Rune != 'e' || c7.BG != DraculaTheme.Yellow {
		t.Fatalf("col 7 expected Search yellow bg, got %+v", c7)
	}
	// Col 6 ('b' replaced by Flash label 'j'): Red BG overrides everything!
	c6 := sess.Screen().CellAt(6, 0)
	if c6.Rune != 'j' || c6.BG != DraculaTheme.Red || c6.Attr != AttrBold {
		t.Fatalf("col 6 expected Flash label 'j' on red bg, got %+v", c6)
	}
}

func TestRichIdoMinibufferRendering(t *testing.T) {
	sess := NewSession(60, 10, NewBuffer("test", "abc"))
	sess.StartMinibuffer("Switch buffer: ", "ma", nil, nil)
	mb := sess.Minibuffer()
	mb.Candidates = []string{"main.go", "Makefile", "match.scm"}
	mb.ActiveCandidate = 1 // rotates Makefile to front!
	mb.ExactMatch = true

	sess.Render()
	mbRow := 9

	// Cursor must stay right at the end of "Switch buffer: ma" (len 15 + 2 = 17).
	cx, cy, vis := sess.Screen().Cursor()
	if !vis || cy != mbRow || cx != len("Switch buffer: ma") {
		t.Fatalf("ido cursor = (%d,%d,vis=%v), want (%d,%d,true)", cx, cy, vis, len("Switch buffer: ma"), mbRow)
	}

	// Read rendered minibuffer row text.
	var rowText strings.Builder
	for x := 0; x < 60; x++ {
		rowText.WriteRune(sess.Screen().CellAt(x, mbRow).Rune)
	}
	line := strings.TrimRight(rowText.String(), " ")
	want := "Switch buffer: ma [exact] {Makefile | match.scm | main.go}"
	if line != want {
		t.Fatalf("ido minibuffer line = %q, want %q", line, want)
	}

	// Verify coloring: [exact] in green, active front candidate "Makefile" in cyan+bold, "|" in comment color.
	exactX := strings.Index(line, "[exact]")
	if cell := sess.Screen().CellAt(exactX, mbRow); cell.FG != DraculaTheme.Green || cell.Attr != AttrBold {
		t.Fatalf("[exact] cell color wrong: %+v", cell)
	}
	activeX := strings.Index(line, "Makefile")
	if cell := sess.Screen().CellAt(activeX, mbRow); cell.FG != DraculaTheme.Cyan || cell.Attr != AttrBold {
		t.Fatalf("active candidate cell color wrong: %+v", cell)
	}
	pipeX := strings.Index(line, "|")
	if cell := sess.Screen().CellAt(pipeX, mbRow); cell.FG != DraculaTheme.Comment {
		t.Fatalf("separator cell color wrong: %+v", cell)
	}

	// Also test custom Suffix + SuffixSpans mode.
	mb.Candidates = nil
	mb.Suffix = " [custom]"
	mb.SuffixSpans = []Span{{Start: 1, End: 9, FG: DraculaTheme.Yellow, Attr: AttrBold}}
	sess.Render()
	customX := len("Switch buffer: ma") + 1
	if cell := sess.Screen().CellAt(customX, mbRow); cell.Rune != '[' || cell.FG != DraculaTheme.Yellow {
		t.Fatalf("custom suffix span cell wrong: %+v", cell)
	}
}

func TestSoftWrapAndWordWrap(t *testing.T) {
	buf := NewBuffer("wrap", "hello world foo\nsecond")
	sess := NewSession(10, 8, buf)
	sess.SetShowLineNumbers(false)
	sess.SetTruncateLines(false)
	sess.SetWordWrap(true)

	// Move point to 'f' in "foo" (offset 12 -> wrapped row 1, col 6).
	buf.SetPoint(12)
	sess.Render()

	readRow := func(y int) string {
		var sb strings.Builder
		for x := 0; x < 10; x++ {
			sb.WriteRune(sess.Screen().CellAt(x, y).Rune)
		}
		return strings.TrimRight(sb.String(), " ")
	}
	if r0, r1, r2 := readRow(0), readRow(1), readRow(2); r0 != "hello" || r1 != "world foo" || r2 != "second" {
		t.Fatalf("word-wrap rows = (%q, %q, %q), want (%q, %q, %q)", r0, r1, r2, "hello", "world foo", "second")
	}
	cx, cy, vis := sess.Screen().Cursor()
	if !vis || cy != 1 || cx != 6 {
		t.Fatalf("wrapped cursor = (%d,%d,vis=%v), want (6,1,true)", cx, cy, vis)
	}

	// PosToOffset maps wrapped row 1, col 6 back to byte offset 12 ('f').
	off, ok := sess.ActiveWindow().PosToOffset(6, 1, sess.ShowModeLine, sess.PagerMode)
	if !ok || off != 12 {
		t.Fatalf("PosToOffset(6,1) = (%d,%v), want (12,true)", off, ok)
	}
}

func TestMinibufferAndEchoAreaAutoWrap(t *testing.T) {
	buf := NewBuffer("wrap-mb", "body\n")
	sess := NewSession(20, 10, buf)

	// 1. Echo message exceeding width wraps onto 2 bottom rows (rows 8..9) instead of disappearing.
	sess.SetMessage("1234567890abcdefghijtail")
	sess.Render()
	rowText := func(y int) string {
		var sb strings.Builder
		for x := 0; x < 20; x++ {
			sb.WriteRune(sess.Screen().CellAt(x, y).Rune)
		}
		return strings.TrimRight(sb.String(), " ")
	}
	if r8, r9 := rowText(8), rowText(9); r8 != "1234567890abcdefghij" || r9 != "tail" {
		t.Fatalf("wrapped echo rows = (%q, %q), want (%q, %q)", r8, r9, "1234567890abcdefghij", "tail")
	}

	// 2. Minibuffer Prompt+Input exceeding width wraps dynamically with cursor tracked on row 9.
	sess.StartMinibuffer("Eval: ", "0123456789abcdef", nil, nil)
	sess.Render()
	if r8, r9 := rowText(8), rowText(9); r8 != "Eval: 0123456789abcd" || r9 != "ef" {
		t.Fatalf("wrapped minibuffer rows = (%q, %q), want (%q, %q)", r8, r9, "Eval: 0123456789abcd", "ef")
	}
	cx, cy, vis := sess.Screen().Cursor()
	if !vis || cx != 2 || cy != 9 {
		t.Fatalf("wrapped minibuffer cursor = (%d,%d,vis=%v), want (2,9,true)", cx, cy, vis)
	}
}

func TestVisualLineNavigationAndStickyGoalCol(t *testing.T) {
	// Width 10, no linum: "hello world foo\nbar" wraps into:
	// row 0: "hello "      [0,6)
	// row 1: "world foo"   [6,15)
	// row 2: "bar"         [16,19)
	buf := NewBuffer("nav", "hello world foo\nbar")
	sess := NewSession(10, 8, buf)
	sess.SetShowLineNumbers(false)
	buf.SetPoint(2) // 'l' on row 0, visual col 2

	// Move down 1 visual line -> stays within logical line 0, lands on row 1 col 2 ('r' at offset 8).
	sess.MoveLine(1)
	if buf.Point() != 8 {
		t.Fatalf("C-n visual line 1: Point = %d, want 8", buf.Point())
	}

	// Move down 1 more visual line -> lands on logical line 1 ("bar") col 2 ('r' at offset 18).
	sess.MoveLine(1)
	if buf.Point() != 18 {
		t.Fatalf("C-n visual line 2: Point = %d, want 18", buf.Point())
	}

	// Move up 1 visual line -> back to row 1 col 2 (offset 8), then up 1 -> back to row 0 col 2 (offset 2).
	sess.MoveLine(-1)
	if buf.Point() != 8 {
		t.Fatalf("C-p back to row 1: Point = %d, want 8", buf.Point())
	}
	sess.MoveLine(-1)
	if buf.Point() != 2 {
		t.Fatalf("C-p back to row 0: Point = %d, want 2", buf.Point())
	}

	// Sticky visual col past end of shorter wrapped row preserves goal column (col 8 -> row 0 col 5 -> row 1 col 8 'o' at 14).
	buf.SetPoint(14) // 'o' in "foo", row 1 col 8
	sess.MoveLine(-1)
	if buf.Point() != 5 {
		t.Fatalf("C-p from col 8 to shorter row 0: Point = %d, want 5", buf.Point())
	}
	sess.MoveLine(1)
	if buf.Point() != 14 {
		t.Fatalf("C-n restoring sticky goal col 8: Point = %d, want 14", buf.Point())
	}

	// VisualLineStart / VisualLineEnd stay on current visual row.
	sess.VisualLineStart()
	if buf.Point() != 6 {
		t.Fatalf("VisualLineStart on row 1: Point = %d, want 6", buf.Point())
	}
	sess.VisualLineEnd()
	if buf.Point() != 15 {
		t.Fatalf("VisualLineEnd on row 1: Point = %d, want 15", buf.Point())
	}
}

func TestSessionMouseHandlingAndClipboard(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		sb.WriteString("0123456789abcdef\n")
	}
	buf := NewBuffer("mouse.txt", sb.String())
	sess := NewSession(40, 12, buf)
	sess.SetShowLineNumbers(false)

	var copied string
	sess.OnClipboard = func(text string) {
		copied = text
	}

	w1 := sess.ActiveWindow()
	w2 := sess.SplitWindowRight()
	sess.Render()

	// Click in right window (w2) at relative col 4, row 2 -> focuses w2 & moves point!
	sess.HandleKey(KeyEvent{
		Key: "MOUSE",
		Mouse: &MouseEvent{
			Button: 0,
			Col:    w2.X + 4,
			Row:    w2.Y + 2,
			Press:  true,
		},
	})
	if sess.ActiveWindow() != w2 {
		t.Fatalf("mouse click should focus w2, got %v (w1=%v w2=%v)", sess.ActiveWindow(), w1, w2)
	}
	line, col := buf.OffsetToLineCol(buf.Point())
	if line != 2 || col != 4 {
		t.Fatalf("click point = (%d,%d), want (2,4)", line, col)
	}

	// Drag to col 9 on row 2, then release -> sets mark, updates point, invokes OnClipboard!
	sess.HandleKey(KeyEvent{
		Key: "MOUSE",
		Mouse: &MouseEvent{
			Button: 0,
			Col:    w2.X + 9,
			Row:    w2.Y + 2,
			Drag:   true,
		},
	})
	if !buf.MarkActive() || buf.RegionText() != "45678" {
		t.Fatalf("drag selection = %q (active=%v), want %q", buf.RegionText(), buf.MarkActive(), "45678")
	}
	sess.HandleKey(KeyEvent{
		Key: "MOUSE",
		Mouse: &MouseEvent{
			Button:  0,
			Col:     w2.X + 9,
			Row:     w2.Y + 2,
			Release: true,
		},
	})
	if copied != "45678" {
		t.Fatalf("OnClipboard = %q, want %q", copied, "45678")
	}

	// Wheel down scrolls w2 forward.
	sess.HandleKey(KeyEvent{
		Key: "MOUSE",
		Mouse: &MouseEvent{
			Col:       w2.X + 1,
			Row:       w2.Y + 1,
			WheelDown: true,
		},
	})
	if w2.ScrollTop != 3 {
		t.Fatalf("WheelDown ScrollTop = %d, want 3", w2.ScrollTop)
	}

	// OnMouse hook intercepts mouse events when returning true.
	hooked := false
	sess.OnMouse = func(me MouseEvent) bool {
		hooked = true
		return true
	}
	sess.HandleBytes([]byte("\x1b[<0;1;1M"))
	if !hooked {
		t.Fatal("expected OnMouse hook to be called")
	}
}

func TestTTYMouseEscapeSequences(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	tty := NewTTY(r, w)
	if err := tty.EnableMouse(MouseModeButtonDrag); err != nil {
		t.Fatal(err)
	}
	if err := tty.EnableMouse(MouseModeAllMotion); err != nil {
		t.Fatal(err)
	}
	if err := tty.DisableMouse(); err != nil {
		t.Fatal(err)
	}
	if err := tty.Close(); err != nil {
		t.Fatal(err)
	}
	w.Close()

	var buf bytes.Buffer
	if _, err := buf.ReadFrom(r); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !strings.Contains(out, "\x1b[?1002;1006h") {
		t.Fatalf("missing button-drag mouse enable sequence in %q", out)
	}
	if !strings.Contains(out, "\x1b[?1003;1006h") {
		t.Fatalf("missing all-motion mouse enable sequence in %q", out)
	}
	if !strings.Contains(out, "\x1b[?1003;1006l") {
		t.Fatalf("missing mouse disable sequence in %q", out)
	}
}

func TestWindowKillBufferCJKWrapAndEmptyOverlays(t *testing.T) {
	// KillBuffer must cleanly replace the buffer in all windows viewing it.
	b1 := NewBuffer("one", "first")
	b2 := NewBuffer("two", "second")
	sess := NewSession(60, 12, b1)
	w1 := sess.ActiveWindow()
	w2 := sess.SplitWindowRight()
	sess.AddBuffer(b2) // w1 -> b2, w2 -> b1
	if !sess.KillBuffer("one") {
		t.Fatal("KillBuffer(one) failed")
	}
	if w2.Buffer != b2 || w1.Buffer != b2 {
		t.Fatalf("killed buffer left dangling in split window: w1=%q w2=%q", w1.Buffer.Name(), w2.Buffer.Name())
	}
	sess.Render()

	// Empty buffer, CJK soft-wrap, and overlays on CJK + empty line must never panic.
	cjk := NewBuffer("cjk", "你好世界abc\n\n"+strings.Repeat("x", 100_000))
	sess2 := NewSession(8, 10, cjk)
	sess2.SetShowLineNumbers(false)
	sess2.SetTruncateLines(false)
	sess2.SetOverlays([]OverlayCell{
		{Line: 0, Col: 1, Rune: 'a'}, // replaces wide rune '好'
		{Line: 1, Col: 0, Rune: 'b'}, // overlay on empty line
	})
	var out bytes.Buffer
	if _, err := sess2.RenderTo(&out); err != nil {
		t.Fatal(err)
	}
	// Line 0 col 1 ('好' starts at visCol 2) replaced with 'a' on red BG.
	if c := sess2.Screen().CellAt(2, 0); c.Rune != 'a' || c.BG != DraculaTheme.Red {
		t.Fatalf("CJK overlay cell mismatch: %+v", c)
	}
}

func TestSplitWindowPerBufferModeNames(t *testing.T) {
	goBuf := NewBuffer("main.go", "package main\n")
	infoBuf := NewBuffer("*LSP Diagnostics*", "LSP Diagnostics (1)\n")
	plainBuf := NewBuffer("notes", "hello\n")

	sess := NewSession(80, 20, goBuf)
	sess.SetModeName("Go")
	sess.LSPStatus = func(b *Buffer) string {
		if b == goBuf {
			return "LSP 1E"
		}
		return ""
	}

	wGo := sess.ActiveWindow()
	wInfo := sess.SplitWindowBelow()
	sess.SetActiveWindow(wInfo)
	sess.AddBuffer(infoBuf)
	sess.SetModeName("LSP-Info")

	// With *LSP Diagnostics* active, main.go must keep "(Go LSP 1E)".
	goLeft, _ := sess.FormatWindowStatusLine(wGo)
	infoLeft, _ := sess.FormatWindowStatusLine(wInfo)
	if !strings.Contains(goLeft, "(Go LSP 1E)") {
		t.Fatalf("expected main.go window mode line to keep (Go LSP 1E), got %q", goLeft)
	}
	if !strings.Contains(infoLeft, "(LSP-Info)") {
		t.Fatalf("expected *LSP Diagnostics* window mode line to show (LSP-Info), got %q", infoLeft)
	}

	// Switching focus back to main.go must keep *LSP Diagnostics* as "(LSP-Info)".
	sess.SetActiveWindow(wGo)
	if sess.ModeName() != "Go" {
		t.Fatalf("Session.ModeName() = %q, want Go", sess.ModeName())
	}
	goLeft, _ = sess.FormatWindowStatusLine(wGo)
	infoLeft, _ = sess.FormatWindowStatusLine(wInfo)
	if !strings.Contains(goLeft, "(Go LSP 1E)") {
		t.Fatalf("expected active main.go mode line (Go LSP 1E), got %q", goLeft)
	}
	if !strings.Contains(infoLeft, "(LSP-Info)") {
		t.Fatalf("expected inactive *LSP Diagnostics* mode line (LSP-Info), got %q", infoLeft)
	}

	// Uninitialized buffer must default to "Text", not inherit another buffer's mode.
	sess.AddBuffer(plainBuf)
	if sess.ModeName() != "Text" {
		t.Fatalf("uninitialized buffer ModeName() = %q, want Text", sess.ModeName())
	}
	plainLeft, _ := sess.FormatWindowStatusLine(wGo)
	if !strings.Contains(plainLeft, "(Text)") {
		t.Fatalf("expected uninitialized buffer mode line (Text), got %q", plainLeft)
	}
}

func TestEmacsTrailingEmptyLineAndNoTilde(t *testing.T) {
	// Buffer ending with '\n' leaves a trailing empty line at EOF without showing a line number,
	// and rows past EOF have no Vim '~' markers.
	buf := NewBuffer("test.scm", "alpha\nbeta\n")
	for _, trunc := range []bool{true, false} {
		sess := NewSession(40, 8, buf)
		sess.SetTruncateLines(trunc)
		buf.SetPoint(buf.Len()) // cursor on trailing empty line (line index 2)
		sess.Render()
		scr := sess.Screen()
		rowText := func(r int) string {
			var sb strings.Builder
			for c := 0; c < 40; c++ {
				ch := scr.CellAt(c, r).Rune
				if ch == 0 {
					ch = ' '
				}
				sb.WriteRune(ch)
			}
			return sb.String()
		}
		if !strings.Contains(rowText(0), "1") || !strings.Contains(rowText(0), "alpha") {
			t.Fatalf("trunc=%v row 0 = %q, want line 1 alpha", trunc, rowText(0))
		}
		if !strings.Contains(rowText(1), "2") || !strings.Contains(rowText(1), "beta") {
			t.Fatalf("trunc=%v row 1 = %q, want line 2 beta", trunc, rowText(1))
		}
		if strings.TrimSpace(rowText(2)) != "" {
			t.Fatalf("trunc=%v row 2 (trailing empty line) = %q, want blank gutter & empty text", trunc, rowText(2))
		}
		if strings.Contains(rowText(3), "~") || strings.Contains(rowText(4), "~") {
			t.Fatalf("trunc=%v expected no '~' below EOF: row3=%q row4=%q", trunc, rowText(3), rowText(4))
		}
		cx, cy, vis := scr.Cursor()
		gw := sess.ActiveWindow().GutterWidth(false)
		if !vis || cy != 2 || cx != gw {
			t.Fatalf("trunc=%v cursor = (%d,%d) vis=%v, want (%d,2) true", trunc, cx, cy, vis, gw)
		}
	}

	// Empty buffer still shows line number 1 on row 0.
	empty := NewBuffer("empty.txt", "")
	sessEmpty := NewSession(40, 6, empty)
	sessEmpty.Render()
	if got := sessEmpty.Screen().CellAt(2, 0).Rune; got != '1' {
		t.Fatalf("empty buffer row 0 gutter = %q, want '1'", got)
	}
}

func TestWrappedLongLineSubRowScrollingAndVisibility(t *testing.T) {
	longLine := strings.Repeat("abcd ", 60) + "TAILEND"
	buf := NewBuffer("long.txt", "short\n"+longLine+"\nafter\n")
	sess := NewSession(24, 8, buf)
	sess.SetTruncateLines(false)
	sess.SetWordWrap(true)

	// Move point right before TAILEND near the bottom of wrapped line 1 (> vh=7 rows).
	tailOff := strings.Index(buf.Text(), "TAILEND")
	buf.SetPoint(tailOff)
	sess.Render()

	win := sess.ActiveWindow()
	if win.ScrollTop != 1 || win.ScrollSubRow <= 0 {
		t.Fatalf("expected ScrollTop=1 ScrollSubRow>0 for tall wrapped line, got top=%d sub=%d", win.ScrollTop, win.ScrollSubRow)
	}
	cx, cy, vis := sess.Screen().Cursor()
	if !vis || cy < 0 || cy >= 7 {
		t.Fatalf("expected cursor visible within viewport, got (%d,%d) vis=%v", cx, cy, vis)
	}

	// Render output on cursor row must contain TAILEND.
	var rowStr strings.Builder
	for x := 0; x < 24; x++ {
		ch := sess.Screen().CellAt(x, cy).Rune
		if ch == 0 {
			ch = ' '
		}
		rowStr.WriteRune(ch)
	}
	if !strings.Contains(rowStr.String(), "TAILEND") {
		t.Fatalf("cursor row %d = %q, want TAILEND", cy, rowStr.String())
	}

	// Mouse click on cursor cell maps back to tailOff (not line 0 / un-scrolled segment 0).
	if off, ok := win.PosToOffset(cx, cy, true, false); !ok || off != tailOff {
		t.Fatalf("PosToOffset(%d,%d) = (%d,%v), want (%d,true)", cx, cy, off, ok, tailOff)
	}
}

func TestMessagesBufferPreservesPointMarkAndScrollDuringCopy(t *testing.T) {
	sess := NewSession(40, 8, NewBuffer("work.scm", "(+ 1 2)\n"))
	for i := 0; i < 12; i++ {
		sess.SetMessage(fmt.Sprintf("msg %02d alpha", i))
	}
	longMsg := "ERROR-START " + strings.Repeat("detail-word ", 80) + "ERROR-END"
	sess.SetMessage(longMsg)

	mbuf := sess.OpenMessagesBuffer()
	sess.Render()
	cx, cy, vis := sess.Screen().Cursor()
	if !vis || cy < 0 || cy >= 7 {
		t.Fatalf("expected *Messages* cursor visible on open, got (%d,%d) vis=%v", cx, cy, vis)
	}
	// Screen must NOT be empty blank EOF when last message wraps longer than viewport.
	var screenText strings.Builder
	for r := 0; r < 7; r++ {
		for x := 0; x < 40; x++ {
			ch := sess.Screen().CellAt(x, r).Rune
			if ch != 0 {
				screenText.WriteRune(ch)
			}
		}
		screenText.WriteByte('\n')
	}
	if !strings.Contains(screenText.String(), "ERROR-START") {
		t.Fatalf("expected *Messages* screen to show ERROR-START instead of blank EOF, got %q", screenText.String())
	}

	// Scroll to msg 02, set mark, trigger multiple SetMessage calls ("Mark set", "Copied to clipboard").
	msg2Off := strings.Index(mbuf.Text(), "msg 02 alpha")
	mbuf.SetPoint(msg2Off)
	sess.ActiveWindow().Point = msg2Off
	sess.ActiveWindow().EnsureCursorVisible(true, false)
	savedTop := sess.ActiveWindow().ScrollTop

	mbuf.SetMark(msg2Off)
	sess.SetMessage("Mark set")
	mbuf.SetPoint(msg2Off + len("msg 02 alpha"))
	sess.SetMessage("Copied to clipboard")

	if !mbuf.MarkActive() {
		t.Fatal("expected mark to remain active in *Messages* after SetMessage")
	}
	if got := mbuf.RegionText(); got != "msg 02 alpha" {
		t.Fatalf("RegionText after SetMessage = %q, want %q", got, "msg 02 alpha")
	}
	if mbuf.Point() != msg2Off+len("msg 02 alpha") {
		t.Fatalf("Point after SetMessage = %d, want %d", mbuf.Point(), msg2Off+len("msg 02 alpha"))
	}
	if sess.ActiveWindow().ScrollTop != savedTop {
		t.Fatalf("ScrollTop moved from %d to %d after SetMessage", savedTop, sess.ActiveWindow().ScrollTop)
	}
}
