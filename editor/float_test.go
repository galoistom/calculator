package editor

import (
	"strings"
	"testing"
)

func screenRowText(scr *Screen, y int) string {
	w, h := scr.Size()
	if y < 0 || y >= h {
		return ""
	}
	var sb strings.Builder
	for x := 0; x < w; x++ {
		c := scr.CellAt(x, y)
		if c.Rune == 0 {
			continue
		}
		sb.WriteRune(c.Rune)
	}
	return sb.String()
}

func TestFloatComputeRectCursorAndFlip(t *testing.T) {
	fw := &FloatWindow{
		Title:  "hover",
		Lines:  []string{"line1", "line2", "line3"},
		Anchor: FloatAnchorCursor,
		Border: true,
		PadX:   1,
		Row:    5,
		Col:    10,
	}

	// Enough room below cursor: should place at Row+1 = 6.
	x, y, w, h := ComputeFloatRect(80, 24, fw)
	if x != 10 || y != 6 {
		t.Fatalf("expected (10, 6), got (%d, %d)", x, y)
	}
	// Width: max("line1"=5) + PadX*2(2) + border(2) = 9, title "hover"(5)+4 = 9.
	if w != 9 || h != 5 {
		t.Fatalf("expected size (9, 5), got (%d, %d)", w, h)
	}

	// Near bottom edge (screenH=24, echo row=23, availH=23): row 20 + 1 + 5 = 26 > 23 -> flip above.
	fw.Row = 20
	x, y, w, h = ComputeFloatRect(80, 24, fw)
	if y != 20-h {
		t.Fatalf("expected flip above to y=%d, got y=%d (h=%d)", 20-h, y, h)
	}
	if y+h > 23 {
		t.Fatalf("float overlapped echo row: y=%d h=%d", y, h)
	}

	// Near right edge: should shift left so x+w == screenW.
	fw.Row = 5
	fw.Col = 78
	x, y, w, h = ComputeFloatRect(80, 24, fw)
	if x+w != 80 {
		t.Fatalf("expected right-clamped x+w=80, got x=%d w=%d", x, w)
	}
}

func TestFloatComputeRectAnchors(t *testing.T) {
	lines := []string{"hello", "world"}

	// BottomFull avoids echo row (screenH-1 = 23).
	x, y, w, h := ComputeFloatRect(80, 24, &FloatWindow{
		Lines:  lines,
		Anchor: FloatAnchorBottomFull,
		Border: true,
		PadX:   1,
	})
	if x != 0 || w != 80 || h != 4 || y != 23-4 {
		t.Fatalf("BottomFull got (%d,%d,%d,%d), want (0,19,80,4)", x, y, w, h)
	}

	// Center within (80, 23).
	x, y, w, h = ComputeFloatRect(80, 24, &FloatWindow{
		Lines:  lines,
		Anchor: FloatAnchorCenter,
		Border: true,
		PadX:   1,
	})
	wantW := 5 + 2 + 2
	wantH := 2 + 2
	wantX := (80 - wantW) / 2
	wantY := (23 - wantH) / 2
	if x != wantX || y != wantY || w != wantW || h != wantH {
		t.Fatalf("Center got (%d,%d,%d,%d), want (%d,%d,%d,%d)", x, y, w, h, wantX, wantY, wantW, wantH)
	}

	// BottomRight avoids echo row.
	x, y, w, h = ComputeFloatRect(80, 24, &FloatWindow{
		Lines:  lines,
		Anchor: FloatAnchorBottomRight,
		Border: true,
		PadX:   1,
	})
	if x != 80-wantW || y != 23-wantH {
		t.Fatalf("BottomRight got (%d,%d), want (%d,%d)", x, y, 80-wantW, 23-wantH)
	}

	// TopRight sits at top row.
	x, y, w, h = ComputeFloatRect(80, 24, &FloatWindow{
		Lines:  lines,
		Anchor: FloatAnchorTopRight,
		Border: true,
		PadX:   1,
	})
	if x != 80-wantW || y != 0 {
		t.Fatalf("TopRight got (%d,%d), want (%d,0)", x, y, 80-wantW)
	}

	// MaxWidth and MaxHeight caps.
	_, _, w, h = ComputeFloatRect(80, 24, &FloatWindow{
		Lines:     []string{"12345678901234567890", "a", "b", "c", "d", "e"},
		Anchor:    FloatAnchorCenter,
		Border:    true,
		MaxWidth:  12,
		MaxHeight: 4,
	})
	if w != 12 || h != 4 {
		t.Fatalf("expected capped (12,4), got (%d,%d)", w, h)
	}
}

func TestFloatComputeRectTinyTerminals(t *testing.T) {
	// Zero/nil safety.
	if x, y, w, h := ComputeFloatRect(0, 0, &FloatWindow{}); x != 0 || y != 0 || w != 0 || h != 0 {
		t.Fatalf("expected zeros for 0x0, got (%d,%d,%d,%d)", x, y, w, h)
	}
	if x, y, w, h := ComputeFloatRect(80, 24, nil); x != 0 || y != 0 || w != 0 || h != 0 {
		t.Fatalf("expected zeros for nil, got (%d,%d,%d,%d)", x, y, w, h)
	}

	cases := []struct{ sw, sh int }{
		{1, 1},
		{2, 2},
		{3, 2},
		{5, 3},
	}
	for _, tc := range cases {
		x, y, w, h := ComputeFloatRect(tc.sw, tc.sh, &FloatWindow{
			Title:  "very long title text",
			Lines:  []string{"very long body line", "second line", "third line"},
			Anchor: FloatAnchorCursor,
			Border: true,
			PadX:   2,
			Row:    1,
			Col:    2,
		})
		availH := tc.sh
		if tc.sh > 1 {
			availH = tc.sh - 1
		}
		if x < 0 || y < 0 || w < 1 || h < 1 || x+w > tc.sw || y+h > availH {
			t.Fatalf("tiny %dx%d out of bounds: rect=(%d,%d,%d,%d) availH=%d", tc.sw, tc.sh, x, y, w, h, availH)
		}
	}
}

func TestFloatRenderBordersTitleAndSpans(t *testing.T) {
	scr := NewScreen(30, 10)
	theme := DraculaTheme

	line := "key: value"
	fw := &FloatWindow{
		Title: "Info",
		Lines: []string{line},
		LineSpans: [][]Span{{
			{Start: 0, End: 3, FG: theme.Cyan, Attr: AttrBold},
			{Start: 5, End: 10, FG: theme.Green},
		}},
		Anchor: FloatAnchorCenter,
		Border: true,
		Width:  20,
		Height: 3,
		PadX:   1,
	}

	RenderFloat(scr, theme, fw)
	x, y, w, h := ComputeFloatRect(30, 10, fw)

	// Rounded Unicode border corners.
	if got := scr.CellAt(x, y).Rune; got != '╭' {
		t.Fatalf("top-left corner = %q, want '╭'", got)
	}
	if got := scr.CellAt(x+w-1, y).Rune; got != '╮' {
		t.Fatalf("top-right corner = %q, want '╮'", got)
	}
	if got := scr.CellAt(x, y+h-1).Rune; got != '╰' {
		t.Fatalf("bottom-left corner = %q, want '╰'", got)
	}
	if got := scr.CellAt(x+w-1, y+h-1).Rune; got != '╯' {
		t.Fatalf("bottom-right corner = %q, want '╯'", got)
	}
	if got := scr.CellAt(x, y+1).Rune; got != '│' {
		t.Fatalf("left border = %q, want '│'", got)
	}
	if got := scr.CellAt(x+w-1, y+1).Rune; got != '│' {
		t.Fatalf("right border = %q, want '│'", got)
	}

	// Title appears on top border row.
	topRow := screenRowText(scr, y)
	if !strings.Contains(topRow, " Info ") {
		t.Fatalf("expected centered title in top row %q", topRow)
	}

	// Background fill + styled spans.
	kCell := scr.CellAt(x+2, y+1)
	if kCell.Rune != 'k' || kCell.FG != theme.Cyan || kCell.BG != theme.Chrome || kCell.Attr != AttrBold {
		t.Fatalf("styled key cell mismatch: %+v", kCell)
	}
	vCell := scr.CellAt(x+2+5, y+1)
	if vCell.Rune != 'v' || vCell.FG != theme.Green || vCell.BG != theme.Chrome {
		t.Fatalf("styled value cell mismatch: %+v", vCell)
	}

	// ASCII fallback borders.
	scr2 := NewScreen(30, 10)
	fwASCII := *fw
	fwASCII.ASCIIBorder = true
	RenderFloat(scr2, theme, &fwASCII)
	if got := scr2.CellAt(x, y).Rune; got != '+' {
		t.Fatalf("ASCII top-left corner = %q, want '+'", got)
	}
	if got := scr2.CellAt(x+w-1, y+h-1).Rune; got != '+' {
		t.Fatalf("ASCII bottom-right corner = %q, want '+'", got)
	}
	if got := scr2.CellAt(x, y+1).Rune; got != '|' {
		t.Fatalf("ASCII side border = %q, want '|'", got)
	}
}

func TestFloatRenderCJKTruncation(t *testing.T) {
	scr := NewScreen(20, 8)
	theme := DraculaTheme

	// "日本語テスト" = 12 display cols.
	// With Width=11, Border=true, PadX=1 -> innerW=9, textW=7.
	// 3 CJK runes = 6 cols fit; 4th CJK rune (col 6+2=8 > 7) must not overflow or corrupt the border.
	fw := &FloatWindow{
		Title:  "日本語タイトル",
		Lines:  []string{"日本語テスト"},
		Anchor: FloatAnchorTopRight,
		Border: true,
		Width:  11,
		Height: 3,
		PadX:   1,
	}
	RenderFloat(scr, theme, fw)
	x, y, w, _ := ComputeFloatRect(20, 8, fw)

	// Corners must stay intact.
	if got := scr.CellAt(x, y).Rune; got != '╭' {
		t.Fatalf("top-left corrupted: %q", got)
	}
	if got := scr.CellAt(x+w-1, y).Rune; got != '╮' {
		t.Fatalf("top-right corrupted: %q", got)
	}
	if got := scr.CellAt(x+w-1, y+1).Rune; got != '│' {
		t.Fatalf("right border corrupted by CJK line: %q", got)
	}

	// First 3 wide runes at textX + 0, +2, +4.
	textX := x + 2
	if scr.CellAt(textX, y+1).Rune != '日' ||
		scr.CellAt(textX+2, y+1).Rune != '本' ||
		scr.CellAt(textX+4, y+1).Rune != '語' {
		t.Fatalf("expected 日, 本, 語 at text positions, got %q %q %q",
			scr.CellAt(textX, y+1).Rune,
			scr.CellAt(textX+2, y+1).Rune,
			scr.CellAt(textX+4, y+1).Rune)
	}
	// Column textX+6 (the 7th text col) must be space, not 'テ'.
	if got := scr.CellAt(textX+6, y+1).Rune; got != ' ' {
		t.Fatalf("expected trailing space where 4th CJK rune didn't fit, got %q", got)
	}
}

func TestFloatRenderScrollTop(t *testing.T) {
	scr := NewScreen(20, 10)
	fw := &FloatWindow{
		Lines:     []string{"L0", "L1", "L2", "L3", "L4"},
		Anchor:    FloatAnchorCenter,
		Border:    true,
		Width:     10,
		Height:    4, // innerH = 2
		PadX:      1,
		ScrollTop: 2,
	}
	RenderFloat(scr, DraculaTheme, fw)
	x, y, _, _ := ComputeFloatRect(20, 10, fw)
	if r := scr.CellAt(x+2, y+1).Rune; r != 'L' {
		t.Fatalf("row 0 expected L2, got rune %q", r)
	}
	if r := scr.CellAt(x+3, y+1).Rune; r != '2' {
		t.Fatalf("row 0 expected L2, got 'L%c'", r)
	}
	if r := scr.CellAt(x+3, y+2).Rune; r != '3' {
		t.Fatalf("row 1 expected L3, got 'L%c'", r)
	}

	// ScrollTop past max clamps to last page (L3, L4).
	fw.ScrollTop = 99
	RenderFloat(scr, DraculaTheme, fw)
	if r := scr.CellAt(x+3, y+1).Rune; r != '3' {
		t.Fatalf("clamped row 0 expected L3, got 'L%c'", r)
	}
	if r := scr.CellAt(x+3, y+2).Rune; r != '4' {
		t.Fatalf("clamped row 1 expected L4, got 'L%c'", r)
	}
}

func TestFloatRenderKeyHintsFloat(t *testing.T) {
	scr := NewScreen(80, 20)
	theme := DraculaTheme
	hints := []KeyHint{
		{Key: "f", Label: "find-file"},
		{Key: "g", Label: "grep"},
		{Key: "d", Label: "+lsp"},
		{Key: "b", Label: "switch-buffer"},
		{Key: "k", Label: "kill-buffer"},
		{Key: "s", Label: "save-buffer"},
	}

	RenderKeyHintsFloat(scr, theme, "C-x", hints)

	// Bottom full-width float sits flush above echo line (row 19).
	// Find top border row.
	topY := -1
	for y := 0; y < 19; y++ {
		if scr.CellAt(0, y).Rune == '╭' {
			topY = y
			break
		}
	}
	if topY < 0 {
		t.Fatalf("expected rounded top border for which-key float")
	}
	if scr.CellAt(79, topY).Rune != '╮' {
		t.Fatalf("expected right border corner at col 79, got %q", scr.CellAt(79, topY).Rune)
	}
	if scr.CellAt(0, 18).Rune != '╰' || scr.CellAt(79, 18).Rune != '╯' {
		t.Fatalf("expected bottom border on row 18 (above echo line 19)")
	}

	titleRow := screenRowText(scr, topY)
	if !strings.Contains(titleRow, "which-key: C-x") {
		t.Fatalf("expected title 'which-key: C-x' in %q", titleRow)
	}

	// Verify multi-column layout: 6 hints on 80 cols should fit in fewer than 6 content rows.
	contentRows := 18 - topY - 1
	if contentRows >= len(hints) {
		t.Fatalf("expected multi-column layout (< %d rows), got %d rows", len(hints), contentRows)
	}

	var allContent strings.Builder
	for y := topY + 1; y < 18; y++ {
		allContent.WriteString(screenRowText(scr, y))
		allContent.WriteByte('\n')
	}
	body := allContent.String()
	for _, h := range hints {
		if !strings.Contains(body, h.Key) || !strings.Contains(body, h.Label) {
			t.Fatalf("missing hint %+v in rendered body:\n%s", h, body)
		}
	}

	// Verify prefix group "+lsp" is styled in Purple Bold.
	foundPlus := false
	for y := topY + 1; y < 18; y++ {
		for x := 0; x < 79; x++ {
			c := scr.CellAt(x, y)
			if c.Rune == '+' && scr.CellAt(x+1, y).Rune == 'l' {
				if c.FG != theme.Purple || c.Attr != AttrBold {
					t.Fatalf("expected '+lsp' to be Purple Bold, got %+v", c)
				}
				foundPlus = true
			}
		}
	}
	if !foundPlus {
		t.Fatalf("did not locate '+lsp' cell to verify styling")
	}

	// Empty hints should render "(no bindings)" cleanly.
	scrEmpty := NewScreen(40, 10)
	RenderKeyHintsFloat(scrEmpty, theme, "C-z", nil)
	if !strings.Contains(screenRowText(scrEmpty, 7), "(no bindings)") {
		t.Fatalf("expected '(no bindings)' for empty hints, got %q", screenRowText(scrEmpty, 7))
	}
}
