package editor

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func assertValidLineSpans(t *testing.T, plain string, lineStyles [][]Span) {
	t.Helper()
	lines := strings.Split(plain, "\n")
	if len(lineStyles) != len(lines) {
		t.Fatalf("len(lineStyles) = %d, want %d (lines=%q)", len(lineStyles), len(lines), lines)
	}
	for li, spans := range lineStyles {
		lineLen := len(lines[li])
		for si, sp := range spans {
			if sp.Start < 0 || sp.End <= sp.Start || sp.End > lineLen {
				t.Fatalf("line %d span %d out of bounds: %+v (lineLen=%d)", li, si, sp, lineLen)
			}
			if !sp.FG.Set && !sp.BG.Set && sp.Attr == AttrNone {
				t.Fatalf("line %d span %d has empty default style: %+v", li, si, sp)
			}
			if si > 0 {
				prev := spans[si-1]
				if sp.Start < prev.End {
					t.Fatalf("line %d spans overlap: prev=%+v cur=%+v", li, prev, sp)
				}
				if sp.Start == prev.End && sp.FG == prev.FG && sp.BG == prev.BG && sp.Attr == prev.Attr {
					t.Fatalf("line %d adjacent identical spans were not merged: prev=%+v cur=%+v", li, prev, sp)
				}
			}
		}
	}
}

func TestParseANSIEmptyAndPlain(t *testing.T) {
	plain, styles := ParseANSI(nil)
	if plain != "" {
		t.Fatalf("plain = %q, want empty", plain)
	}
	assertValidLineSpans(t, plain, styles)
	if len(styles) != 1 || len(styles[0]) != 0 {
		t.Fatalf("styles = %#v, want 1 empty line", styles)
	}

	plain, styles = ParseANSI([]byte("hello\r\nworld\r!"))
	if plain != "hello\nworld!" {
		t.Fatalf("plain = %q, want %q", plain, "hello\nworld!")
	}
	assertValidLineSpans(t, plain, styles)
}

func TestParseANSI16Colors(t *testing.T) {
	// Test all 8 standard + 8 bright foreground and background codes.
	for i := 0; i < 8; i++ {
		raw := fmt.Sprintf("\x1b[%dmF\x1b[%dmB\x1b[%dmf\x1b[%dmb\x1b[0m",
			30+i, 40+i, 90+i, 100+i)
		plain, styles := ParseANSI([]byte(raw))
		if plain != "FBfb" {
			t.Fatalf("idx %d: plain = %q, want FBfb", i, plain)
		}
		assertValidLineSpans(t, plain, styles)
		spans := styles[0]
		if len(spans) != 4 {
			t.Fatalf("idx %d: len(spans) = %d, want 4: %+v", i, len(spans), spans)
		}
		if spans[0].FG != ansi16Palette[i] || spans[0].BG != DefaultColor {
			t.Fatalf("idx %d fg mismatch: got %+v, want %+v", i, spans[0].FG, ansi16Palette[i])
		}
		if spans[1].FG != ansi16Palette[i] || spans[1].BG != ansi16Palette[i] {
			t.Fatalf("idx %d bg mismatch: got %+v", i, spans[1])
		}
		if spans[2].FG != ansi16Palette[8+i] || spans[2].BG != ansi16Palette[i] {
			t.Fatalf("idx %d bright fg mismatch: got %+v", i, spans[2])
		}
		if spans[3].FG != ansi16Palette[8+i] || spans[3].BG != ansi16Palette[8+i] {
			t.Fatalf("idx %d bright bg mismatch: got %+v", i, spans[3])
		}
	}

	// Verify Dracula harmony for key colors.
	if ANSI256Color(1) != DraculaTheme.Red ||
		ANSI256Color(2) != DraculaTheme.Green ||
		ANSI256Color(3) != DraculaTheme.Yellow ||
		ANSI256Color(4) != DraculaTheme.Purple ||
		ANSI256Color(5) != DraculaTheme.Pink ||
		ANSI256Color(6) != DraculaTheme.Cyan {
		t.Fatalf("ANSI 16 palette not harmonized with DraculaTheme")
	}
}

func TestParseANSI256AndTrueColor(t *testing.T) {
	// 256-color cube & grayscale ramp checks.
	if got := ANSI256Color(16); got != RGB(0, 0, 0) {
		t.Fatalf("ANSI256Color(16) = %+v, want (0,0,0)", got)
	}
	if got := ANSI256Color(196); got != RGB(255, 0, 0) { // 16 + 5*36 = 196
		t.Fatalf("ANSI256Color(196) = %+v, want (255,0,0)", got)
	}
	if got := ANSI256Color(21); got != RGB(0, 0, 255) { // 16 + 5 = 21
		t.Fatalf("ANSI256Color(21) = %+v, want (0,0,255)", got)
	}
	if got := ANSI256Color(231); got != RGB(255, 255, 255) {
		t.Fatalf("ANSI256Color(231) = %+v, want (255,255,255)", got)
	}
	if got := ANSI256Color(232); got != RGB(8, 8, 8) {
		t.Fatalf("ANSI256Color(232) = %+v, want (8,8,8)", got)
	}
	if got := ANSI256Color(255); got != RGB(238, 238, 238) {
		t.Fatalf("ANSI256Color(255) = %+v, want (238,238,238)", got)
	}
	if got := ANSI256Color(-1); got != DefaultColor {
		t.Fatalf("ANSI256Color(-1) = %+v, want DefaultColor", got)
	}
	if got := ANSI256Color(256); got != DefaultColor {
		t.Fatalf("ANSI256Color(256) = %+v, want DefaultColor", got)
	}

	raw := "\x1b[38;5;196;48;5;234mX\x1b[38;2;12;34;56;48;2;200;150;100mY\x1b[38:2::10:20:30;48:5:255mZ\x1b[58;2;255;0;0;4:3mU\x1b[4:0mP"
	plain, styles := ParseANSI([]byte(raw))
	if plain != "XYZUP" {
		t.Fatalf("plain = %q, want XYZUP", plain)
	}
	assertValidLineSpans(t, plain, styles)
	spans := styles[0]
	if len(spans) != 5 {
		t.Fatalf("len(spans) = %d, want 5: %+v", len(spans), spans)
	}
	if spans[0].FG != RGB(255, 0, 0) || spans[0].BG != RGB(28, 28, 28) {
		t.Fatalf("256-color span mismatch: %+v", spans[0])
	}
	if spans[1].FG != RGB(12, 34, 56) || spans[1].BG != RGB(200, 150, 100) {
		t.Fatalf("truecolor span mismatch: %+v", spans[1])
	}
	if spans[2].FG != RGB(10, 20, 30) || spans[2].BG != RGB(238, 238, 238) {
		t.Fatalf("colon subparam span mismatch: %+v", spans[2])
	}
	if spans[3].Attr != AttrUnderline || spans[3].FG != RGB(10, 20, 30) {
		t.Fatalf("58 underline color should not corrupt fg/attr: %+v", spans[3])
	}
	if spans[4].Attr != AttrNone {
		t.Fatalf("4:0 should clear underline: %+v", spans[4])
	}
}

func TestParseANSICombinedAttrsAndSelectiveResets(t *testing.T) {
	raw := "\x1b[1;2;3;4;7;31;42mALL\x1b[22mNO_INT\x1b[23mNO_IT\x1b[24mNO_UL\x1b[27;39;49mPLAIN\x1b[1mB\x1b[mEND"
	plain, styles := ParseANSI([]byte(raw))
	wantPlain := "ALLNO_INTNO_ITNO_ULPLAINBEND"
	if plain != wantPlain {
		t.Fatalf("plain = %q, want %q", plain, wantPlain)
	}
	assertValidLineSpans(t, plain, styles)

	spans := styles[0]
	if len(spans) != 5 {
		t.Fatalf("len(spans) = %d, want 5: %+v", len(spans), spans)
	}
	// "ALL": Bold|Dim|Italic|Underline|Reverse, Red fg, Green bg
	wantAll := AttrBold | AttrDim | AttrItalic | AttrUnderline | AttrReverse
	if spans[0].Attr != wantAll || spans[0].FG != DraculaTheme.Red || spans[0].BG != DraculaTheme.Green {
		t.Fatalf("span[0] = %+v", spans[0])
	}
	// "NO_INT": Italic|Underline|Reverse
	if spans[1].Attr != (AttrItalic | AttrUnderline | AttrReverse) {
		t.Fatalf("span[1] attr = %v", spans[1].Attr)
	}
	// "NO_IT": Underline|Reverse
	if spans[2].Attr != (AttrUnderline | AttrReverse) {
		t.Fatalf("span[2] attr = %v", spans[2].Attr)
	}
	// "NO_UL": Reverse
	if spans[3].Attr != AttrReverse {
		t.Fatalf("span[3] attr = %v", spans[3].Attr)
	}
	// "PLAIN" has DefaultColor fg/bg and AttrNone -> no span!
	// "B" has Bold only
	bStart := strings.Index(plain, "B")
	if spans[4].Start != bStart || spans[4].End != bStart+1 || spans[4].Attr != AttrBold || spans[4].FG.Set || spans[4].BG.Set {
		t.Fatalf("span[4] = %+v, want Bold at [%d,%d)", spans[4], bStart, bStart+1)
	}
}

func TestParseANSIResetOnNewline(t *testing.T) {
	// Background/fg/attrs set on line 0 MUST reset on '\n' so line 1 starts clean.
	raw := "\x1b[1;31;44mline1\nline2\n\x1b[32mline3\x1b[0m\n"
	plain, styles := ParseANSI([]byte(raw))
	if plain != "line1\nline2\nline3\n" {
		t.Fatalf("plain = %q", plain)
	}
	assertValidLineSpans(t, plain, styles)
	if len(styles) != 4 {
		t.Fatalf("len(styles) = %d, want 4", len(styles))
	}
	if len(styles[0]) != 1 || styles[0][0].FG != DraculaTheme.Red || styles[0][0].BG != DraculaTheme.Purple || styles[0][0].Attr != AttrBold {
		t.Fatalf("line 0 styles = %+v", styles[0])
	}
	if len(styles[1]) != 0 {
		t.Fatalf("line 1 should have reset styles, got %+v", styles[1])
	}
	if len(styles[2]) != 1 || styles[2][0].FG != DraculaTheme.Green || styles[2][0].BG.Set || styles[2][0].Attr != AttrNone {
		t.Fatalf("line 2 styles = %+v", styles[2])
	}
	if len(styles[3]) != 0 {
		t.Fatalf("line 3 styles = %+v", styles[3])
	}
}

func TestParseANSIStripOSCAndNonSGRCSI(t *testing.T) {
	raw := "" +
		"\x1b]0;Window Title\x07" + // OSC BEL
		"\x1b]8;;https://example.com\x1b\\" + // OSC ST hyperlink start
		"\x1b[34mClick\x1b[0m" +
		"\x1b]8;;\x1b\\" + // OSC ST hyperlink end
		"\x1b[2J\x1b[H\x1b[?25l\x1b[10;20H" + // non-SGR CSI
		"\x1b(B" + // charset designation
		"\x1bP1$r0m\x1b\\" + // DCS
		"OK" +
		"\x1b[31" // unterminated CSI at EOF

	plain, styles := ParseANSI([]byte(raw))
	if plain != "ClickOK" {
		t.Fatalf("plain = %q, want ClickOK", plain)
	}
	assertValidLineSpans(t, plain, styles)
	if len(styles[0]) != 1 || styles[0][0].Start != 0 || styles[0][0].End != 5 || styles[0][0].FG != DraculaTheme.Purple {
		t.Fatalf("styles[0] = %+v", styles[0])
	}
}

func TestParseANSIUTF8CJKAndSpanMerging(t *testing.T) {
	// Adjacent segments with identical effective style should merge into one Span.
	// "你好" (6 bytes) + same style "世界" (6 bytes) -> single span [0, 12)
	// followed by normal "!" and styled "🚀" (4 bytes).
	raw := "\x1b[36m你好\x1b[36m世界\x1b[0m!\x1b[1;35m🚀\x1b[0m"
	plain, styles := ParseANSI([]byte(raw))
	wantPlain := "你好世界!🚀"
	if plain != wantPlain {
		t.Fatalf("plain = %q, want %q", plain, wantPlain)
	}
	assertValidLineSpans(t, plain, styles)
	spans := styles[0]
	if len(spans) != 2 {
		t.Fatalf("len(spans) = %d, want 2 (merged CJK + emoji): %+v", len(spans), spans)
	}
	if plain[spans[0].Start:spans[0].End] != "你好世界" || spans[0].FG != DraculaTheme.Cyan {
		t.Fatalf("span[0] = %+v (%q)", spans[0], plain[spans[0].Start:spans[0].End])
	}
	if plain[spans[1].Start:spans[1].End] != "🚀" || spans[1].FG != DraculaTheme.Pink || spans[1].Attr != AttrBold {
		t.Fatalf("span[1] = %+v (%q)", spans[1], plain[spans[1].Start:spans[1].End])
	}
}

func BenchmarkParseANSIMultiMB(b *testing.B) {
	// Build a ~4MB realistic terminal scrollback stream with 16/256/24-bit SGR and OSC codes.
	line := "\x1b]133;A\x07\x1b[1;32muser@host\x1b[0m:\x1b[38;5;39m~/Projects/calculator\x1b[0m$ \x1b[38;2;255;121;198mgo test -v ./...\x1b[0m  # テスト PASS\r\n"
	const targetBytes = 4 * 1024 * 1024
	var buf bytes.Buffer
	buf.Grow(targetBytes + len(line))
	for buf.Len() < targetBytes {
		buf.WriteString(line)
	}
	raw := buf.Bytes()

	b.SetBytes(int64(len(raw)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		plain, styles := ParseANSI(raw)
		if len(plain) == 0 || len(styles) == 0 {
			b.Fatal("unexpected empty result")
		}
	}
}

func TestANSIStreamParserChunkBoundariesAndBufferClear(t *testing.T) {
	buf := NewBuffer("*eshell*", "")
	p := NewANSIStreamParser()

	// Split both a 24-bit TrueColor escape sequence and an active SGR attribute across chunks.
	AppendANSIStreamOutput(buf, p, []byte("\x1b[38;2;255;121;"))
	if buf.Len() != 0 {
		t.Fatalf("expected no plain text emitted for incomplete ESC sequence, got %q", buf.Text())
	}

	AppendANSIStreamOutput(buf, p, []byte("198mhello "))
	AppendANSIStreamOutput(buf, p, []byte("\x1b[1mworld\x1b[0m\nline2\n"))
	FlushANSIStreamOutput(buf, p)

	wantPlain := "hello world\nline2\n"
	if buf.Text() != wantPlain {
		t.Fatalf("buf.Text() = %q, want %q", buf.Text(), wantPlain)
	}
	styles := buf.ANSIStyles()
	if len(styles) < 2 || len(styles[0]) != 2 {
		t.Fatalf("expected 2 merged spans on line 0, got %#v", styles)
	}
	wantCol := RGB(255, 121, 198)
	if styles[0][0] != (Span{Start: 0, End: 6, FG: wantCol, Attr: AttrNone}) {
		t.Fatalf("span[0] = %+v, want FG=%+v [0,6)", styles[0][0], wantCol)
	}
	if styles[0][1] != (Span{Start: 6, End: 11, FG: wantCol, Attr: AttrBold}) {
		t.Fatalf("span[1] = %+v, want FG=%+v Bold [6,11)", styles[0][1], wantCol)
	}

	// Clearing buffer must clear stale ANSI styles so subsequent lines don't inherit old colors.
	buf.Delete(0, buf.Len())
	if len(buf.ANSIStyles()) != 0 {
		t.Fatalf("expected ANSIStyles cleared on full buffer delete, got %#v", buf.ANSIStyles())
	}
}

func TestParseANSICursorForward(t *testing.T) {
	plain, styles := ParseANSI([]byte("\x1b[32mlogo\x1b[0m\x1b[4Cinfo"))
	if plain != "logo    info" {
		t.Fatalf("plain = %q, want %q", plain, "logo    info")
	}
	assertValidLineSpans(t, plain, styles)
	if len(styles[0]) != 1 || styles[0][0] != (Span{Start: 0, End: 4, FG: ansi16Palette[2]}) {
		t.Fatalf("styles[0] = %#v", styles[0])
	}
}
