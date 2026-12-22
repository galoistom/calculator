package editor

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestDraculaPaletteColors(t *testing.T) {
	if DraculaTheme.BG != Hex(0x282a36) ||
		DraculaTheme.Chrome != Hex(0x21222c) ||
		DraculaTheme.Selection != Hex(0x44475a) ||
		DraculaTheme.FG != Hex(0xf8f8f2) ||
		DraculaTheme.Comment != Hex(0x6272a4) ||
		DraculaTheme.Purple != Hex(0xbd93f9) ||
		DraculaTheme.Pink != Hex(0xff79c6) ||
		DraculaTheme.Cyan != Hex(0x8be9fd) ||
		DraculaTheme.Green != Hex(0x50fa7b) ||
		DraculaTheme.Yellow != Hex(0xf1fa8c) ||
		DraculaTheme.Red != Hex(0xff5555) {
		t.Fatalf("DraculaTheme palette mismatch: %+v", DraculaTheme)
	}
}

func TestScreenDiffMinimization(t *testing.T) {
	scr := NewScreen(80, 24)
	scr.Clear(DraculaTheme.FG, DraculaTheme.BG)
	scr.SetText(0, 0, 80, "(define x 42)", DraculaTheme.Purple, DraculaTheme.BG, AttrBold)
	scr.SetCursor(13, 0, true)

	var out bytes.Buffer
	firstBytes, err := scr.Flush(&out)
	if err != nil {
		t.Fatal(err)
	}
	if firstBytes == 0 {
		t.Fatal("initial flush should emit ANSI bytes")
	}
	// Verify 24-bit truecolor escape code for Dracula purple #bd93f9 (189,147,249).
	if !strings.Contains(out.String(), "38;2;189;147;249") {
		t.Fatalf("expected Dracula purple SGR in output, got %q", out.String())
	}

	// Second flush with zero changes must emit 0 bytes.
	out.Reset()
	noopBytes, err := scr.Flush(&out)
	if err != nil {
		t.Fatal(err)
	}
	if noopBytes != 0 || out.Len() != 0 {
		t.Fatalf("expected 0 bytes on unchanged flush, got %d (%q)", noopBytes, out.String())
	}

	// Change a single cell and verify diff is tiny compared to full redraw.
	scr.SetCell(11, 0, Cell{Rune: '9', FG: DraculaTheme.Green, BG: DraculaTheme.BG})
	out.Reset()
	diffBytes, err := scr.Flush(&out)
	if err != nil {
		t.Fatal(err)
	}
	if diffBytes == 0 {
		t.Fatal("expected non-empty diff for single-cell edit")
	}
	if diffBytes >= firstBytes/4 {
		t.Fatalf("diff not minimal: single cell diff=%d bytes vs full=%d bytes", diffBytes, firstBytes)
	}
	if !strings.Contains(out.String(), "9") {
		t.Fatalf("diff should contain changed rune '9', got %q", out.String())
	}
}

func TestScreenWideCharSafety(t *testing.T) {
	scr := NewScreen(10, 3)
	scr.Clear(DraculaTheme.FG, DraculaTheme.BG)

	// Write CJK text ("你好ab" = 2+2+1+1 = 6 columns).
	cols := scr.SetText(0, 0, 10, "你好ab", DraculaTheme.FG, DraculaTheme.BG, AttrNone)
	if cols != 6 {
		t.Fatalf("SetText wide cols = %d, want 6", cols)
	}
	if scr.CellAt(0, 0).Rune != '你' || scr.CellAt(1, 0).Rune != wideContinuation {
		t.Fatalf("unexpected cells at 0,1: %+v %+v", scr.CellAt(0, 0), scr.CellAt(1, 0))
	}
	if scr.CellAt(2, 0).Rune != '好' || scr.CellAt(3, 0).Rune != wideContinuation {
		t.Fatalf("unexpected cells at 2,3: %+v %+v", scr.CellAt(2, 0), scr.CellAt(3, 0))
	}

	// Overwriting the continuation cell (col 1) must clear leader (col 0) to space.
	scr.SetCell(1, 0, Cell{Rune: 'X', FG: DraculaTheme.Red, BG: DraculaTheme.BG})
	if scr.CellAt(0, 0).Rune != ' ' || scr.CellAt(1, 0).Rune != 'X' {
		t.Fatalf("wide char overwrite repair failed: col0=%q col1=%q", scr.CellAt(0, 0).Rune, scr.CellAt(1, 0).Rune)
	}

	// Overwriting the leader cell (col 2) with narrow char must clear continuation (col 3).
	scr.SetCell(2, 0, Cell{Rune: 'Y', FG: DraculaTheme.Cyan, BG: DraculaTheme.BG})
	if scr.CellAt(2, 0).Rune != 'Y' || scr.CellAt(3, 0).Rune != ' ' {
		t.Fatalf("leader overwrite repair failed: col2=%q col3=%q", scr.CellAt(2, 0).Rune, scr.CellAt(3, 0).Rune)
	}

	// Wide rune at the final column (col 9 of width 10) must not overflow; degrades to space.
	scr.SetCell(9, 1, Cell{Rune: '中', FG: DraculaTheme.FG, BG: DraculaTheme.BG})
	if scr.CellAt(9, 1).Rune != ' ' {
		t.Fatalf("wide rune at right edge should degrade to space, got %q", scr.CellAt(9, 1).Rune)
	}

	var out bytes.Buffer
	if _, err := scr.Flush(&out); err != nil {
		t.Fatal(err)
	}
	// Continuation sentinel NUL (0x00) must never leak into ANSI output.
	if bytes.IndexByte(out.Bytes(), 0) >= 0 {
		t.Fatalf("NUL continuation sentinel leaked into flushed ANSI output")
	}
}

func TestScreenUltraLongLineClippingSpeed(t *testing.T) {
	// 1,000,000-byte single line rendered into an 80x24 viewport must complete
	// in microseconds and never allocate the entire 1MB line.
	oneMB := strings.Repeat("a", 1_000_000)
	buf := NewBuffer("minified.json", oneMB)
	frame := NewFrame(80, 24)
	scr := NewScreen(80, 24)
	var out bytes.Buffer

	// Warm up once.
	frame.Render(scr, buf, " minified.json", "L1:1", "", nil, nil)
	if _, err := scr.Flush(&out); err != nil {
		t.Fatal(err)
	}

	// Verify rendered cells contain 'a' clipped to viewport width.
	gw := frame.GutterWidth(buf)
	for x := gw; x < 80; x++ {
		if scr.CellAt(x, 0).Rune != 'a' {
			t.Fatalf("expected 'a' at (%d,0), got %q", x, scr.CellAt(x, 0).Rune)
		}
	}

	// Measure 100 renders + flushes of the 1MB line; each should take well under 1ms.
	start := time.Now()
	const iters = 100
	for i := 0; i < iters; i++ {
		frame.Render(scr, buf, " minified.json", "L1:1", "", nil, nil)
		out.Reset()
		if _, err := scr.Flush(&out); err != nil {
			t.Fatal(err)
		}
	}
	elapsed := time.Since(start)
	perFrame := elapsed / iters
	if perFrame > 5*time.Millisecond {
		t.Fatalf("ultra-long 1MB line render too slow: %v/frame", perFrame)
	}

	// Verify memory allocation per Render does not allocate the 1MB line.
	allocs := testing.AllocsPerRun(50, func() {
		frame.Render(scr, buf, " minified.json", "L1:1", "", nil, nil)
	})
	if allocs > 25 {
		t.Fatalf("unexpectedly high allocations per Render on 1MB line: %.1f", allocs)
	}

	// Even with HighlightLine attached, ultra-long lines exceeding MaxHighlightLineBytes
	// must not trigger full-line allocation.
	hlCalled := false
	frame.Render(scr, buf, " minified.json", "L1:1", "", nil, func(line int, text string) []Span {
		hlCalled = true
		return nil
	})
	if hlCalled {
		t.Fatal("HighlightLine should be skipped for lines exceeding MaxHighlightLineBytes")
	}
}

func TestScreenTransparentBackground(t *testing.T) {
	scr := NewScreen(20, 3)
	scr.Clear(DraculaTheme.FG, TransparentColor)
	scr.SetText(0, 0, 20, "plain", DraculaTheme.FG, TransparentColor, AttrNone)
	// Badge with solid purple background followed by transparent cell.
	scr.SetText(6, 0, 5, "BADGE", DraculaTheme.Chrome, DraculaTheme.Purple, AttrBold)
	scr.SetText(12, 0, 4, "back", DraculaTheme.FG, TransparentColor, AttrNone)

	var out bytes.Buffer
	if _, err := scr.Flush(&out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	if !strings.Contains(s, "\x1b[49m") {
		t.Fatalf("expected SGR 49 (\\x1b[49m) for transparent background, got %q", s)
	}
	// Must contain purple BG for BADGE and a subsequent \x1b[49m after BADGE.
	badgeIdx := strings.Index(s, "BADGE")
	if badgeIdx < 0 {
		t.Fatalf("expected BADGE in output, got %q", s)
	}
	if !strings.Contains(s[badgeIdx:], "\x1b[49m") {
		t.Fatalf("expected \\x1b[49m after colored BADGE to restore transparent bg, got %q", s[badgeIdx:])
	}
}
