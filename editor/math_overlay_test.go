package editor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsImageFileSVGAndScan(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"eq.svg", true},
		{"/tmp/math/EQ.SVG", true},
		{"diagram.Svg", true},
		{"eq.svg.txt", false},
	}
	for _, tc := range cases {
		if got := IsImageFile(tc.path); got != tc.want {
			t.Errorf("IsImageFile(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}

	content := "[[file:eq1.svg]]\n![eq2](sub/eq2.SVG)\n"
	buf := newBufferFromBytes("math.org", "/docs/math.org", []byte(content))
	if n := buf.ScanInlineImages(); n != 2 {
		t.Fatalf("ScanInlineImages() = %d, want 2", n)
	}
	if img, ok := buf.InlineImageAt(0); !ok || img.Path != filepath.Join("/docs", "eq1.svg") {
		t.Fatalf("line 0 inline image = %+v, ok=%v", img, ok)
	}
	if img, ok := buf.InlineImageAt(1); !ok || img.Path != filepath.Join("/docs", "sub/eq2.SVG") {
		t.Fatalf("line 1 inline image = %+v, ok=%v", img, ok)
	}
}

func TestSessionCellPixelSizeAndImagePlacementDefaults(t *testing.T) {
	var zero ImagePlacement
	if zero.ExactFit || zero.Centered || zero.PixelW != 0 || zero.PixelH != 0 || zero.OffsetX != 0 || zero.OffsetY != 0 || zero.Baseline != 0 {
		t.Fatalf("unexpected non-zero defaults in ImagePlacement: %+v", zero)
	}

	sess := NewSession(80, 24, nil)
	w, h := sess.CellPixelSize()
	if w != DefaultCellPixelW || h != DefaultCellPixelH {
		t.Fatalf("default CellPixelSize = (%d,%d), want (%d,%d)", w, h, DefaultCellPixelW, DefaultCellPixelH)
	}
	if sess.MathRevealAtPoint {
		t.Fatalf("expected default MathRevealAtPoint=false")
	}

	sess.SetCellPixelSize(11, 23)
	if cw, ch := sess.CellPixelSize(); cw != 11 || ch != 23 {
		t.Fatalf("updated CellPixelSize = (%d,%d), want (11,23)", cw, ch)
	}
	if sess.ActiveWindow().CellPixelW != 11 || sess.ActiveWindow().CellPixelH != 23 {
		t.Fatalf("window cell metrics not updated: %+v", sess.ActiveWindow())
	}
	sess.SetCellPixelSize(0, -5)
	if cw, ch := sess.CellPixelSize(); cw != 11 || ch != 23 {
		t.Fatalf("invalid SetCellPixelSize should preserve previous (11,23), got (%d,%d)", cw, ch)
	}
	sess.SetMathRevealAtPoint(true)
	if !sess.MathRevealAtPoint || !sess.ActiveWindow().MathRevealAtPoint || !sess.Frame().MathRevealAtPoint {
		t.Fatalf("SetMathRevealAtPoint(true) did not propagate")
	}
}

func TestBufferMathOverlayCRUDAndRanges(t *testing.T) {
	var nilBuf *Buffer
	nilBuf.SetMathOverlays([]MathOverlay{{Start: 0, End: 1}})
	nilBuf.UpsertMathOverlay(MathOverlay{Start: 0, End: 1})
	nilBuf.ClearMathOverlays()
	if n := nilBuf.ClearMathOverlaysInRange(0, 1); n != 0 {
		t.Fatalf("nil ClearMathOverlaysInRange = %d, want 0", n)
	}
	if nilBuf.ClearMathOverlayAt(0) {
		t.Fatalf("nil ClearMathOverlayAt expected false")
	}
	if _, ok := nilBuf.MathOverlayAt(0); ok {
		t.Fatalf("nil MathOverlayAt expected false")
	}
	if got := nilBuf.MathOverlays(); got != nil {
		t.Fatalf("nil MathOverlays = %v, want nil", got)
	}

	buf := NewBuffer("math.org", "0123456789abcdefghij")
	// SetMathOverlays sorts, clamps, drops empty/invalid, and deduplicates overlaps.
	buf.SetMathOverlays([]MathOverlay{
		{ID: "b", Start: 12, End: 16, Path: "/b.svg", Inline: true},
		{ID: "bad", Start: 5, End: 5, Path: "/bad.svg"},
		{ID: "a", Start: 2, End: 6, Path: "/a.svg", Inline: true},
		{ID: "overlap", Start: 4, End: 8, Path: "/ov.svg", Inline: true},
	})
	got := buf.MathOverlays()
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("SetMathOverlays = %+v, want [a, b]", got)
	}

	// Returned slice must be a defensive copy.
	got[0].ID = "mutated"
	if cur, ok := buf.MathOverlayAt(3); !ok || cur.ID != "a" {
		t.Fatalf("MathOverlayAt(3) = %+v, ok=%v (slice mutation leaked!)", cur, ok)
	}
	// Half-open [Start, End): Start=2 matches, End=6 does not.
	if _, ok := buf.MathOverlayAt(2); !ok {
		t.Fatalf("expected MathOverlayAt(2) to match")
	}
	if _, ok := buf.MathOverlayAt(6); ok {
		t.Fatalf("did not expect MathOverlayAt(6) to match")
	}

	// Upsert by overlapping range replaces existing overlay; upsert by ID moves/replaces cleanly.
	buf.UpsertMathOverlay(MathOverlay{ID: "c", Start: 1, End: 7, Path: "/c.svg", Inline: true})
	if cur, ok := buf.MathOverlayAt(1); !ok || cur.ID != "c" || len(buf.MathOverlays()) != 2 {
		t.Fatalf("after overlap upsert: %+v", buf.MathOverlays())
	}
	buf.UpsertMathOverlay(MathOverlay{ID: "c", Start: 17, End: 19, Path: "/c2.svg", Inline: true})
	got = buf.MathOverlays()
	if len(got) != 2 || got[0].ID != "b" || got[1].ID != "c" || got[1].Start != 17 {
		t.Fatalf("after ID move upsert: %+v", got)
	}

	if !buf.SetMathOverlayRevealed(13, true) {
		t.Fatalf("SetMathOverlayRevealed(13) failed")
	}
	if ov, _ := buf.MathOverlayAt(13); !ov.Revealed {
		t.Fatalf("expected Revealed=true on b")
	}

	if !buf.ClearMathOverlayAt(13) {
		t.Fatalf("ClearMathOverlayAt(13) failed")
	}
	if len(buf.MathOverlays()) != 1 {
		t.Fatalf("expected 1 overlay remaining, got %+v", buf.MathOverlays())
	}

	if removed := buf.ClearMathOverlaysInRange(16, 18); removed != 1 {
		t.Fatalf("ClearMathOverlaysInRange = %d, want 1", removed)
	}
	if len(buf.MathOverlays()) != 0 {
		t.Fatalf("expected 0 overlays after ClearMathOverlaysInRange")
	}

	buf.UpsertMathOverlay(MathOverlay{ID: "x", Start: 0, End: 3, Path: "/x.svg"})
	buf.ClearMathOverlays()
	if len(buf.MathOverlays()) != 0 {
		t.Fatalf("expected 0 overlays after ClearMathOverlays")
	}
}

func TestBufferEditsShiftMathOverlaysAndInlineImages(t *testing.T) {
	buf := NewBuffer("edit.org", "head\n$a+b$\nmiddle\n$c+d$\n[[file:img.png]]\ntail\n")
	aStart := strings.Index(buf.Text(), "$a+b$")
	aEnd := aStart + len("$a+b$")
	cStart := strings.Index(buf.Text(), "$c+d$")
	cEnd := cStart + len("$c+d$")

	buf.SetMathOverlays([]MathOverlay{
		{ID: "a", Start: aStart, End: aEnd, Path: "/a.svg", ImgW: 27, ImgH: 19, Inline: true},
		{ID: "c", Start: cStart, End: cEnd, Path: "/c.svg", ImgW: 27, ImgH: 19, Inline: true},
	})
	buf.InlineImagesEnabled = true
	if n := buf.ScanInlineImages(); n != 1 {
		t.Fatalf("ScanInlineImages = %d, want 1", n)
	}
	if _, ok := buf.InlineImageAt(4); !ok {
		t.Fatalf("expected inline image at line 4")
	}

	// 1. Insert strictly before both overlays (with 2 newlines).
	buf.BreakUndoBoundary()
	buf.Insert(0, "p1\np2\n")
	shift := len("p1\np2\n")
	ovs := buf.MathOverlays()
	if ovs[0].Start != aStart+shift || ovs[0].End != aEnd+shift || ovs[0].Dirty {
		t.Fatalf("ov[0] after prefix insert = %+v", ovs[0])
	}
	if ovs[1].Start != cStart+shift || ovs[1].End != cEnd+shift || ovs[1].Dirty {
		t.Fatalf("ov[1] after prefix insert = %+v", ovs[1])
	}
	if _, ok := buf.InlineImageAt(6); !ok {
		t.Fatalf("expected InlineImage shifted from line 4 to line 6, got %+v", buf.InlineImages)
	}

	// 2. Insert right at Start boundary of ov[0] shifts ov[0] without marking Dirty;
	// insert right at End boundary of ov[0] leaves ov[0] unchanged and shifts ov[1].
	buf.BreakUndoBoundary()
	buf.Insert(ovs[0].Start, "pre ")
	ovs = buf.MathOverlays()
	if ovs[0].Start != aStart+shift+4 || ovs[0].End != aEnd+shift+4 || ovs[0].Dirty {
		t.Fatalf("ov[0] after insert at Start = %+v", ovs[0])
	}
	buf.BreakUndoBoundary()
	buf.Insert(ovs[0].End, " post")
	ovs = buf.MathOverlays()
	if ovs[0].Start != aStart+shift+4 || ovs[0].End != aEnd+shift+4 || ovs[0].Dirty {
		t.Fatalf("ov[0] after insert at End = %+v", ovs[0])
	}
	if ovs[1].Start != cStart+shift+9 || ovs[1].Dirty {
		t.Fatalf("ov[1] after insert before it = %+v", ovs[1])
	}

	// 3. Edit strictly inside ov[0] marks ONLY ov[0] Dirty while cleanly shifting ov[1].
	ov1StartBefore := ovs[1].Start
	buf.BreakUndoBoundary()
	buf.Insert(ovs[0].Start+2, "+z")
	ovs = buf.MathOverlays()
	if !ovs[0].Dirty || ovs[0].End != aEnd+shift+4+2 {
		t.Fatalf("expected ov[0] dirty with expanded End, got %+v", ovs[0])
	}
	if ovs[1].Dirty || ovs[1].Start != ov1StartBefore+2 {
		t.Fatalf("expected ov[1] clean and shifted +2, got %+v", ovs[1])
	}

	// 4. Undo reverts shift & restores InlineImages line number.
	if !buf.Undo() {
		t.Fatalf("Undo failed")
	}
	ovs = buf.MathOverlays()
	if ovs[1].Start != ov1StartBefore {
		t.Fatalf("after Undo, ov[1].Start = %d, want %d", ovs[1].Start, ov1StartBefore)
	}

	// 5. Delete ov[0] completely; verify ov[1] shifts back and remains clean.
	buf.BreakUndoBoundary()
	delLen := ovs[0].End - ovs[0].Start
	buf.Delete(ovs[0].Start, delLen)
	ovs = buf.MathOverlays()
	if len(ovs) != 1 || ovs[0].ID != "c" || ovs[0].Dirty || ovs[0].Start != ov1StartBefore-delLen {
		t.Fatalf("after deleting ov[0]: %+v", ovs)
	}

	// 6. Delete prefix newlines above InlineImage (lines 0..1 "p1\np2\n"): line 6 -> line 4.
	buf.BreakUndoBoundary()
	buf.Delete(0, len("p1\np2\n"))
	if _, ok := buf.InlineImageAt(4); !ok {
		t.Fatalf("expected InlineImage shifted back to line 4, got %+v", buf.InlineImages)
	}
	// Undo brings it back to line 6!
	if !buf.Undo() {
		t.Fatalf("Undo line delete failed")
	}
	if _, ok := buf.InlineImageAt(6); !ok {
		t.Fatalf("expected InlineImage restored to line 6 after Undo, got %+v", buf.InlineImages)
	}

	// 7. Insert '\n' at end of line 6 (NOT at line start) keeps InlineImage on line 6.
	l6Start, l6End := buf.LineBounds(6)
	buf.BreakUndoBoundary()
	buf.Insert(l6End, "\n")
	if _, ok := buf.InlineImageAt(6); !ok {
		t.Fatalf("inserting newline at EOL should keep InlineImage on line 6, got %+v", buf.InlineImages)
	}
	// Insert '\n' at start of line 6 shifts it to line 7.
	buf.BreakUndoBoundary()
	buf.Insert(l6Start, "\n")
	if _, ok := buf.InlineImageAt(7); !ok {
		t.Fatalf("inserting newline at BOL should shift InlineImage to line 7, got %+v", buf.InlineImages)
	}
}

func screenRowPlain(scr *Screen, row, width int) string {
	var sb strings.Builder
	for x := 0; x < width; x++ {
		ch := scr.CellAt(x, row).Rune
		if ch == 0 {
			ch = ' '
		}
		sb.WriteRune(ch)
	}
	return strings.TrimRight(sb.String(), " ")
}

func TestInlineMathConcealMultiplePerLineSelectClickFlash(t *testing.T) {
	line := "Let $a$ + $b^2$ = 0"
	buf := NewBuffer("inline.org", line+"\nsecond line\n")
	aStart := strings.Index(line, "$a$")
	aEnd := aStart + len("$a$")
	bStart := strings.Index(line, "$b^2$")
	bEnd := bStart + len("$b^2$")

	buf.SetMathOverlays([]MathOverlay{
		{ID: "a", Start: aStart, End: aEnd, Path: "/tmp/a.svg", ImgW: 14, ImgH: 18, Inline: true, OffsetY: -1, Baseline: 0.75},
		{ID: "b", Start: bStart, End: bEnd, Path: "/tmp/b.svg", ImgW: 27, ImgH: 20, Inline: true},
	})

	sess := NewSession(50, 10, buf)
	sess.SetShowLineNumbers(true) // gutter width = 5 (3 digits + 2 spaces)
	// CellPixelW=9 (default): a -> ceil(14/9)=2 cols, b -> ceil(27/9)=3 cols
	// "Let " (4) + a (2) + " + " (3) + b (3) + " = 0" (4) = 16 visible cols.
	// Put cursor on '0' (offset len(line)-1 = 18).
	zeroOff := len(line) - 1
	buf.SetPoint(zeroOff)
	// Put Flash overlay on '=' (runeCol = 16).
	eqRuneCol := strings.Index(line, "=")
	sess.SetOverlays([]OverlayCell{{Line: 0, Col: eqRuneCol, Rune: 'J'}})

	sess.Render()

	gw := sess.ActiveWindow().GutterWidth(false)
	row0 := screenRowPlain(sess.Screen(), 0, 50)
	// Expect gutter + "Let " (4) + $a$ (2 spaces) + " + " (3) + $b^2$ (3 spaces) + " " + J + " 0"
	wantSuffix := "Let    +     J 0"
	if !strings.HasSuffix(row0, wantSuffix) {
		t.Fatalf("row0 = %q, want suffix %q", row0, wantSuffix)
	}

	// Cursor must sit on '0' at textX + 15.
	cx, cy, cvis := sess.Screen().Cursor()
	if !cvis || cy != 0 || cx != gw+15 {
		t.Fatalf("cursor = (%d,%d,vis=%v), want (%d,0,true)", cx, cy, cvis, gw+15)
	}

	// VisualColAt on Frame respects concealed width.
	if vc := sess.Frame().VisualColAt(buf, 0, zeroOff); vc != 15 {
		t.Fatalf("Frame.VisualColAt(zeroOff) = %d, want 15", vc)
	}

	// Select across "$a$" and " + " ([2, 9)): Selection BG covers $a$ (textX+4, textX+5) and NOT $b^2$ (textX+9).
	buf.SetMark(2)
	buf.SetPoint(9)
	sess.Render()
	if cell := sess.Screen().CellAt(gw+4, 0); cell.BG != DraculaTheme.Selection {
		t.Fatalf("expected Selection BG on concealed $a$ cell 0, got %+v", cell)
	}
	if cell := sess.Screen().CellAt(gw+5, 0); cell.BG != DraculaTheme.Selection {
		t.Fatalf("expected Selection BG on concealed $a$ cell 1, got %+v", cell)
	}
	if cell := sess.Screen().CellAt(gw+9, 0); cell.BG == DraculaTheme.Selection {
		t.Fatalf("did not expect Selection BG on $b^2$, got %+v", cell)
	}

	// Check emitted ImagePlacements.
	imgs := sess.Images()
	if len(imgs) != 2 {
		t.Fatalf("expected 2 ImagePlacements, got %d: %+v", len(imgs), imgs)
	}
	if imgs[0].Path != "/tmp/a.svg" || imgs[0].CellX != gw+4 || imgs[0].CellY != 0 || imgs[0].CellW != 2 || imgs[0].CellH != 1 ||
		imgs[0].PixelW != 14 || imgs[0].PixelH != 18 || !imgs[0].ExactFit || imgs[0].Centered || !imgs[0].IsInline ||
		imgs[0].OffsetY != -1 || imgs[0].Baseline != 0.75 {
		t.Fatalf("unexpected imgs[0]: %+v", imgs[0])
	}
	if imgs[1].Path != "/tmp/b.svg" || imgs[1].CellX != gw+9 || imgs[1].CellY != 0 || imgs[1].CellW != 3 || imgs[1].CellH != 1 ||
		imgs[1].PixelW != 27 || imgs[1].PixelH != 20 || !imgs[1].ExactFit || imgs[1].Centered || !imgs[1].IsInline {
		t.Fatalf("unexpected imgs[1]: %+v", imgs[1])
	}

	// PosToOffset clicks inside $a$ -> aStart; inside $b^2$ -> bStart; on '=' -> eqOff; on '0' -> zeroOff.
	w := sess.ActiveWindow()
	if off, ok := w.PosToOffset(gw+5, 0, true, false); !ok || off != aStart {
		t.Fatalf("PosToOffset inside $a$ = (%d,%v), want (%d,true)", off, ok, aStart)
	}
	if off, ok := w.PosToOffset(gw+11, 0, true, false); !ok || off != bStart {
		t.Fatalf("PosToOffset inside $b^2$ = (%d,%v), want (%d,true)", off, ok, bStart)
	}
	if off, ok := w.PosToOffset(gw+15, 0, true, false); !ok || off != zeroOff {
		t.Fatalf("PosToOffset on '0' = (%d,%v), want (%d,true)", off, ok, zeroOff)
	}

	// Updating CellPixelSize dynamically changes cell counts (CellPixelW=14 -> a=1 col, b=2 cols).
	buf.ClearMark()
	sess.SetOverlays(nil)
	sess.SetCellPixelSize(14, 22)
	sess.Render()
	imgs = sess.Images()
	if len(imgs) != 2 || imgs[0].CellW != 1 || imgs[1].CellX != gw+8 || imgs[1].CellW != 2 {
		t.Fatalf("after SetCellPixelSize(14,22): imgs = %+v", imgs)
	}
}

func TestInlineMathWrapNavigationAndTruncateClip(t *testing.T) {
	// Line: "hello $x+y+z$ world"
	// With CellPixelW=9, ImgW=36 -> cols=4:
	// "hello " (6) + $x+y+z$ (4) = 10 -> fits width 10; " world" wraps to row 1!
	// With width 9: "hello " (6) + 4 = 10 > 9 -> wraps BEFORE $x+y+z$ onto row 1!
	line := "hello $x+y+z$ world"
	buf := NewBuffer("wrap.org", line+"\n0123456789")
	fStart := strings.Index(line, "$x+y+z$")
	fEnd := fStart + len("$x+y+z$")
	buf.SetMathOverlays([]MathOverlay{
		{ID: "f", Start: fStart, End: fEnd, Path: "/tmp/f.svg", ImgW: 36, ImgH: 19, Inline: true},
	})

	sess := NewSession(9, 8, buf)
	sess.SetShowLineNumbers(false)
	sess.SetTruncateLines(false)
	sess.SetWordWrap(true)

	// Put point on 'w' in "world":
	// Row 0: "hello " [0,6)
	// Row 1: "$x+y+z$ " [6,14) -> 4 concealed cells + ' ' = 5 cols (trailing spaces trimmed -> "")
	// Row 2: "world" [14,19) -> cursor at (0, 2)
	wOff := strings.Index(line, "world")
	buf.SetPoint(wOff)
	sess.Render()

	if r0 := screenRowPlain(sess.Screen(), 0, 9); r0 != "hello" {
		t.Fatalf("wrapped row 0 = %q, want %q", r0, "hello")
	}
	if r1 := screenRowPlain(sess.Screen(), 1, 9); r1 != "" {
		t.Fatalf("wrapped row 1 (concealed formula) = %q, want empty spaces", r1)
	}
	if r2 := screenRowPlain(sess.Screen(), 2, 9); r2 != "world" {
		t.Fatalf("wrapped row 2 = %q, want %q", r2, "world")
	}
	imgs := sess.Images()
	if len(imgs) != 1 || imgs[0].CellX != 0 || imgs[0].CellY != 1 || imgs[0].CellW != 4 {
		t.Fatalf("wrapped ImagePlacement = %+v", imgs)
	}
	cx, cy, vis := sess.Screen().Cursor()
	if !vis || cx != 0 || cy != 2 {
		t.Fatalf("wrapped cursor = (%d,%d,vis=%v), want (0,2,true)", cx, cy, vis)
	}

	// MoveVisualLine(-1) from row 2 col 0 lands at start of row 1 (formula start fStart),
	// MoveVisualLine(-1) moves to row 0 ("hello "),
	// MoveVisualLine(+1) moves back to fStart, MoveVisualLine(+1) moves back to "world" (wOff).
	sess.MoveLine(-1)
	if buf.Point() != fStart {
		t.Fatalf("MoveLine(-1) to formula row = %d, want %d", buf.Point(), fStart)
	}
	sess.MoveLine(-1)
	if buf.Point() != 0 {
		t.Fatalf("MoveLine(-1) to row 0 = %d, want 0", buf.Point())
	}
	sess.MoveLine(1)
	if buf.Point() != fStart {
		t.Fatalf("MoveLine(+1) to formula row = %d, want %d", buf.Point(), fStart)
	}
	sess.MoveLine(1)
	if buf.Point() != wOff {
		t.Fatalf("MoveLine(+1) back to row 2 = %d, want %d", buf.Point(), wOff)
	}

	// TruncateLines + ScrollLeft clipping:
	// Width 9, ScrollLeft = 7 -> "hello " (6 cols) scrolled off, formula starts at col 6 -> CellX = 6-7 = -1, ClipX = 0, ClipW = 9!
	sess.SetTruncateLines(true)
	buf.SetPoint(strings.Index(line, "ld"))
	sess.Render()
	w := sess.ActiveWindow()
	if w.ScrollLeft == 0 {
		t.Fatalf("expected ScrollLeft > 0 for truncated line")
	}
	imgs = sess.Images()
	if len(imgs) != 1 || imgs[0].CellX != 6-w.ScrollLeft || imgs[0].ClipX != 0 || imgs[0].ClipW != 9 {
		t.Fatalf("truncated clip placement = %+v (scrollLeft=%d)", imgs, w.ScrollLeft)
	}
}

func TestMathRevealAtPointAndSplitIsolation(t *testing.T) {
	line := "a $x^2$ b"
	buf := NewBuffer("rev.org", line)
	fStart := 2
	fEnd := 7
	buf.SetMathOverlays([]MathOverlay{
		{ID: "x2", Start: fStart, End: fEnd, Path: "/tmp/x2.svg", ImgW: 18, ImgH: 19, Inline: true},
	})

	sess := NewSession(40, 10, buf)
	sess.SetShowLineNumbers(false)

	// 1. With MathRevealAtPoint=false (default), cursor inside (Start, End) keeps formula concealed.
	buf.SetPoint(fStart + 2) // '^'
	sess.Render()
	if len(sess.Images()) != 1 {
		t.Fatalf("expected concealed image when MathRevealAtPoint=false, got %d", len(sess.Images()))
	}
	cx, _, _ := sess.Screen().Cursor()
	if cx != fStart {
		t.Fatalf("expected cursor at start cell %d of concealed overlay, got %d", fStart, cx)
	}

	// 2. Enable MathRevealAtPoint=true: at Start (2) or End (7) stays concealed; inside (3..6) reveals!
	sess.SetMathRevealAtPoint(true)
	buf.SetPoint(fStart)
	sess.Render()
	if len(sess.Images()) != 1 {
		t.Fatalf("expected concealed at Start boundary, got %d", len(sess.Images()))
	}
	buf.SetPoint(fEnd)
	sess.Render()
	if len(sess.Images()) != 1 {
		t.Fatalf("expected concealed at End boundary, got %d", len(sess.Images()))
	}

	buf.SetPoint(fStart + 2) // strictly inside (Start, End)
	sess.Render()
	if len(sess.Images()) != 0 {
		t.Fatalf("expected revealed (0 images) when point inside (Start, End), got %+v", sess.Images())
	}
	if row0 := screenRowPlain(sess.Screen(), 0, 40); row0 != "a $x^2$ b" {
		t.Fatalf("expected revealed source %q, got %q", "a $x^2$ b", row0)
	}
	cx, _, _ = sess.Screen().Cursor()
	if cx != fStart+2 {
		t.Fatalf("expected cursor at revealed col %d, got %d", fStart+2, cx)
	}

	// 3. Split window showing the same buffer: active pane reveals, inactive pane stays concealed!
	w1 := sess.ActiveWindow()
	w2 := sess.SplitWindowRight()
	w2.Point = fStart // w2 point not inside (Start, End); active is w1
	sess.Render()
	if len(sess.Images()) != 1 || sess.Images()[0].CellX != w2.X+fStart {
		t.Fatalf("expected inactive split pane w2 to remain concealed at x=%d, got %+v", w2.X+fStart, sess.Images())
	}
	_ = w1
}

func TestBlockMathOverlayCenteringMultiLineNavigationAndScroll(t *testing.T) {
	text := strings.Join([]string{
		"Intro line",
		"$$",
		`\frac{1}{2} + \sqrt{x}`,
		"$$",
		"After block",
	}, "\n")
	buf := NewBuffer("block.org", text)
	blkStart := strings.Index(text, "$$")
	blkEnd := strings.LastIndex(text, "$$") + 2

	// ImgH = 50, CellPixelH = 19 -> rows = ceil(50/19) = 3!
	buf.SetMathOverlays([]MathOverlay{
		{ID: "blk", Start: blkStart, End: blkEnd, Path: "/tmp/blk.svg", ImgW: 120, ImgH: 50, Inline: false, Centered: true},
	})

	sess := NewSession(40, 10, buf)
	sess.SetShowLineNumbers(true) // gw = 5, textX = 5, textW = 35
	gw := sess.ActiveWindow().GutterWidth(false)
	textW := sess.ActiveWindow().TextWidth(false)

	buf.SetPoint(len("Intro")) // line 0, col 5
	sess.Render()

	// Row 0: "Intro line"
	// Rows 1..3: 3 concealed block rows (lines 2..3 absorbed!)
	// Row 4: "After block"
	if r0 := screenRowPlain(sess.Screen(), 0, 40); !strings.HasSuffix(r0, "Intro line") {
		t.Fatalf("row 0 = %q", r0)
	}
	if r4 := screenRowPlain(sess.Screen(), 4, 40); !strings.HasSuffix(r4, "After block") {
		t.Fatalf("expected After block on row 4 right after 3 block rows, got %q", r4)
	}
	imgs := sess.Images()
	if len(imgs) != 1 {
		t.Fatalf("expected 1 block ImagePlacement, got %d", len(imgs))
	}
	p := imgs[0]
	if p.Path != "/tmp/blk.svg" || p.CellX != gw || p.CellY != 1 || p.CellW != textW || p.CellH != 3 ||
		!p.Centered || !p.ExactFit || p.PixelW != 120 || p.PixelH != 50 || !p.IsInline {
		t.Fatalf("unexpected block ImagePlacement: %+v", p)
	}

	// PosToOffset clicking block rows 1..3 returns blkStart; clicking row 4 col (gw+6) returns "After |block".
	w := sess.ActiveWindow()
	for r := 1; r <= 3; r++ {
		if off, ok := w.PosToOffset(gw+10, r, true, false); !ok || off != blkStart {
			t.Fatalf("PosToOffset block row %d = (%d,%v), want (%d,true)", r, off, ok, blkStart)
		}
	}
	afterOff := strings.Index(text, "After block")
	if off, ok := w.PosToOffset(gw+6, 4, true, false); !ok || off != afterOff+6 {
		t.Fatalf("PosToOffset row 4 col+6 = (%d,%v), want (%d,true)", off, ok, afterOff+6)
	}

	// MoveVisualLine down from line 0 col 5 -> lands on block (blkStart), then down -> "After block" col 5!
	sess.MoveLine(1)
	if buf.Point() != blkStart {
		t.Fatalf("MoveLine(1) onto block = %d, want %d", buf.Point(), blkStart)
	}
	sess.MoveLine(1)
	if buf.Point() != afterOff+5 {
		t.Fatalf("MoveLine(1) past block = %d, want %d (sticky col 5)", buf.Point(), afterOff+5)
	}
	// MoveVisualLine up -> back onto block -> up -> back to line 0 col 5!
	sess.MoveLine(-1)
	if buf.Point() != blkStart {
		t.Fatalf("MoveLine(-1) back onto block = %d, want %d", buf.Point(), blkStart)
	}
	sess.MoveLine(-1)
	if buf.Point() != 5 {
		t.Fatalf("MoveLine(-1) back to line 0 = %d, want 5", buf.Point())
	}

	// Partial scroll clipping on block overlay (vh = 9, ScrollTop = 1, ScrollSubRow = 1):
	w.ScrollTop = 1
	w.ScrollSubRow = 1
	buf.SetPoint(afterOff)
	// Test direct renderWindowPane with ScrollTop=1, ScrollSubRow=1 so top row of block clips cleanly.
	scr := NewScreen(40, 10)
	wTest := &Window{
		ID:            1,
		Buffer:        buf,
		Point:         blkStart,
		ScrollTop:     1,
		ScrollSubRow:  1,
		TruncateLines: false,
		WordWrap:      true,
		Width:         40,
		Height:        9, // vh = 8
	}
	var clipImgs []ImagePlacement
	cfg := renderConfig{theme: DraculaTheme, showModeLine: true, images: &clipImgs}
	renderWindowPane(scr, wTest, true, "block.org", "Org", &cfg)
	if len(clipImgs) != 1 || clipImgs[0].CellY != -1 || clipImgs[0].CellH != 3 || clipImgs[0].ClipY != 0 || clipImgs[0].ClipH != 8 {
		t.Fatalf("partial scroll block placement = %+v", clipImgs)
	}

	// MathRevealAtPoint reveals all lines of the multi-line block when cursor enters (blkStart, blkEnd).
	w.ScrollTop = 0
	w.ScrollSubRow = 0
	sess.SetMathRevealAtPoint(true)
	buf.SetPoint(blkStart + 4)
	sess.Render()
	if len(sess.Images()) != 0 {
		t.Fatalf("expected 0 images when multi-line block revealed at point, got %+v", sess.Images())
	}
	if r2 := screenRowPlain(sess.Screen(), 2, 40); !strings.Contains(r2, `\frac{1}{2}`) {
		t.Fatalf("expected revealed block formula line 2, got %q", r2)
	}
}

func TestInlineMathCJKTabAndBlockSingleLineZeroHeight(t *testing.T) {
	// Test tab stop after concealed formula + CJK text alignment.
	line := "\t$a$\tb\t你好"
	buf := NewBuffer("tabcjk.org", line+"\n$$E=mc^2$$\n")
	aStart := 1
	aEnd := 4 // "$a$"
	blkStart := len(line) + 1
	blkEnd := blkStart + len("$$E=mc^2$$")

	// CellPixelW=9: $a$ ImgW=14 -> 2 cols.
	// Tab 0 -> visCol 4; $a$ -> visCol 6; Tab 1 -> tabW=4 advances 6 -> 8; 'b' -> 9; Tab 2 -> 12; "你好" -> 16.
	// Block overlay has ImgH=0 -> at least 1 row!
	buf.SetMathOverlays([]MathOverlay{
		{ID: "a", Start: aStart, End: aEnd, Path: "/tmp/a.svg", ImgW: 14, ImgH: 18, Inline: true},
		{ID: "blk1", Start: blkStart, End: blkEnd, Path: "/tmp/e.svg", ImgW: 60, ImgH: 0, Inline: false},
	})

	sess := NewSession(40, 10, buf)
	sess.SetShowLineNumbers(false)
	// Select across block overlay so Selection BG applies to block row.
	buf.SetMark(blkStart)
	buf.SetPoint(len(line) + 1) // blkStart, wait: move point to EOF to select block
	buf.SetPoint(buf.Len())
	sess.Render()

	// Check visual column of 'b' (offset 5) = 8, and "你好" end = 16.
	bOff := strings.Index(line, "b")
	if vc := sess.Frame().VisualColAt(buf, 0, bOff); vc != 8 {
		t.Fatalf("VisualColAt('b' after tab+$a$+tab) = %d, want 8", vc)
	}
	if cell := sess.Screen().CellAt(8, 0); cell.Rune != 'b' {
		t.Fatalf("cell at col 8 = %+v, want 'b'", cell)
	}
	if cell := sess.Screen().CellAt(12, 0); cell.Rune != '你' {
		t.Fatalf("cell at col 12 = %+v, want '你'", cell)
	}
	// Block overlay on row 1 has 1 row, Centered=true even though Centered field on MathOverlay was false (!Inline triggers block centering).
	if cell := sess.Screen().CellAt(5, 1); cell.BG != DraculaTheme.Selection {
		t.Fatalf("expected Selection BG on selected block row, got %+v", cell)
	}
	imgs := sess.Images()
	if len(imgs) != 2 {
		t.Fatalf("expected 2 images, got %+v", imgs)
	}
	if !imgs[1].Centered || !imgs[1].ExactFit || imgs[1].CellY != 1 || imgs[1].CellH != 1 || imgs[1].CellW != 40 {
		t.Fatalf("single-line !Inline block placement = %+v", imgs[1])
	}
}

func TestSessionOpenFileSVGSafe(t *testing.T) {
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "formula.svg")
	if err := os.WriteFile(svgPath, []byte(`<svg width="40" height="20"></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}

	sess := NewSession(80, 24, nil)
	buf, err := sess.OpenFile(svgPath)
	if err != nil {
		t.Fatalf("OpenFile(%q) failed: %v", svgPath, err)
	}
	if buf.ImageView == nil || buf.ImageView.Path != svgPath {
		t.Fatalf("expected ImageView for .svg file, got %+v", buf.ImageView)
	}
	if buf.ImageView.ImgWidth != 40 || buf.ImageView.ImgHeight != 20 {
		t.Fatalf("decoded SVG dimensions = %dx%d, want 40x20", buf.ImageView.ImgWidth, buf.ImageView.ImgHeight)
	}
	sess.Render()
	if imgs := sess.Images(); len(imgs) != 1 || imgs[0].Path != svgPath {
		t.Fatalf("expected 1 ImagePlacement for .svg, got %+v", imgs)
	}

	// Dimensionless / invalid SVG must still open safely with 0x0 dimensions.
	badSVG := filepath.Join(dir, "broken.SVG")
	if err := os.WriteFile(badSVG, []byte(`<not-svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	buf2, err := sess.OpenFile(badSVG)
	if err != nil {
		t.Fatalf("OpenFile(%q) failed: %v", badSVG, err)
	}
	if buf2.ImageView == nil || buf2.ImageView.ImgWidth != 0 || buf2.ImageView.ImgHeight != 0 {
		t.Fatalf("expected 0x0 fallback on malformed SVG, got %+v", buf2.ImageView)
	}
}

func TestInlineMathConcealColsFitsOversizedHeight(t *testing.T) {
	// Cell is 10x20.
	// 1) ImgH <= cellH (100x20): unchanged width 100 -> 10 cols.
	fitOv := MathOverlay{ImgW: 100, ImgH: 20, Inline: true}
	if got := fitOv.concealCols(10, 20); got != 10 {
		t.Fatalf("ImgH==cellH concealCols = %d, want 10", got)
	}

	// 2) Oversized inline formula (100x40 in 10x20 cells):
	// gui/image.go scales down by 20/40 = 0.5 -> effectiveW = ceil(100*20/40) = 50 -> 5 cols (no 5 trailing blank cols!).
	tallOv := MathOverlay{ImgW: 100, ImgH: 40, Inline: true}
	if got := tallOv.concealCols(10, 20); got != 5 {
		t.Fatalf("oversized inline concealCols = %d, want 5", got)
	}

	// 3) Fractional ceiling: ImgW=45, ImgH=40, cellH=20 -> ceil(22.5)=23 -> ceil(23/10)=3 cols.
	fracOv := MathOverlay{ImgW: 45, ImgH: 40, Inline: true}
	if got := fracOv.concealCols(10, 20); got != 3 {
		t.Fatalf("fractional oversized inline concealCols = %d, want 3", got)
	}

	// 4) Non-inline / centered overlays are not clamped by single-row height.
	blkOv := MathOverlay{ImgW: 100, ImgH: 40, Inline: false, Centered: true}
	if got := blkOv.concealCols(10, 20); got != 10 {
		t.Fatalf("block concealCols = %d, want 10", got)
	}

	// End-to-end Session render check: text after oversized inline formula starts right at col 5, not col 10!
	line := "A $x$ B"
	buf := NewBuffer("tall.org", line)
	s := strings.Index(line, "$x$")
	e := s + len("$x$")
	buf.SetMathOverlays([]MathOverlay{
		{ID: "tall", Start: s, End: e, Path: "/tmp/tall.svg", ImgW: 100, ImgH: 40, Inline: true},
	})
	sess := NewSession(40, 10, buf)
	sess.SetShowLineNumbers(false)
	sess.SetCellPixelSize(10, 20)
	sess.Render()

	if cell := sess.Screen().CellAt(8, 0); cell.Rune != 'B' {
		t.Fatalf("expected 'B' at col 8 ('A '=2 + 5 concealed + ' '=1), got %+v (row=%q)", cell, screenRowPlain(sess.Screen(), 0, 40))
	}
	imgs := sess.Images()
	if len(imgs) != 1 || imgs[0].CellW != 5 || imgs[0].CellH != 1 {
		t.Fatalf("expected oversized inline ImagePlacement CellW=5 CellH=1, got %+v", imgs)
	}
}
