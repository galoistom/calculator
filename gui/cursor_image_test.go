//go:build gui && (linux || darwin || freebsd)

package gui

import (
	"strings"
	"testing"

	"calculator/editor"
)

func TestCursorOverlapsRenderedImage(t *testing.T) {
	const cellW, cellH, baselinePx = 9, 19, 14

	// Inline SVG formula: cols 10..15 (X=90..135), 42x15 centered vertically at Y=40..55.
	inlineP := editor.ImagePlacement{
		Path:     "/tmp/inline.svg",
		CellX:    10,
		CellY:    2,
		CellW:    5,
		CellH:    1,
		ClipX:    4,
		ClipY:    0,
		ClipW:    80,
		ClipH:    20,
		IsInline: true,
		PixelW:   42,
		PixelH:   15,
		ExactFit: true,
	}
	_, inlineDst, inlineVis := computePlacementSrcDst(inlineP, 42, 15, cellW, cellH, baselinePx)
	if !inlineVis {
		t.Fatal("expected inline placement visible=true")
	}

	// Centered block formula inside textX=4, textW=60 -> dst.X=246..366, dst.Y=99..129.
	blockP := editor.ImagePlacement{
		Path:     "/tmp/block.svg",
		CellX:    4,
		CellY:    5,
		CellW:    60,
		CellH:    2,
		ClipX:    4,
		ClipY:    0,
		ClipW:    60,
		ClipH:    20,
		IsInline: true,
		PixelW:   120,
		PixelH:   30,
		Centered: true,
		ExactFit: true,
	}
	_, blockDst, blockVis := computePlacementSrcDst(blockP, 120, 30, cellW, cellH, baselinePx)
	if !blockVis {
		t.Fatal("expected block placement visible=true")
	}

	// Wide centered block formula spanning full textW=60 (540px) -> dst.X=36 (touches textX=4 margin).
	wideBlockP := editor.ImagePlacement{
		Path:     "/tmp/wide-block.svg",
		CellX:    4,
		CellY:    8,
		CellW:    60,
		CellH:    2,
		ClipX:    4,
		ClipY:    0,
		ClipW:    60,
		ClipH:    20,
		IsInline: true,
		PixelW:   600,
		PixelH:   30,
		Centered: true,
		ExactFit: true,
	}
	_, wideDst, wideVis := computePlacementSrcDst(wideBlockP, 600, 30, cellW, cellH, baselinePx)
	if !wideVis {
		t.Fatal("expected wide block placement visible=true")
	}

	imgs := []sdlFRect{inlineDst, blockDst, wideDst}

	cases := []struct {
		name string
		cur  CursorRect
		imgs []sdlFRect
		want bool
	}{
		{
			name: "empty_imgs",
			cur:  CursorRect{X: 90, Y: 38, W: cellW, H: cellH},
			imgs: nil,
			want: false,
		},
		{
			name: "zero_cur_rect",
			cur:  CursorRect{X: 90, Y: 38, W: 0, H: cellH},
			imgs: imgs,
			want: false,
		},
		{
			name: "zero_img_rect_ignored",
			cur:  CursorRect{X: 90, Y: 38, W: cellW, H: cellH},
			imgs: []sdlFRect{{X: 90, Y: 38, W: 0, H: 15}},
			want: false,
		},
		{
			name: "inline_start_cell_overlaps",
			cur:  CursorRect{X: 10 * cellW, Y: 2 * cellH, W: cellW, H: cellH},
			imgs: imgs,
			want: true,
		},
		{
			name: "inline_interior_cell_overlaps",
			cur:  CursorRect{X: 12 * cellW, Y: 2 * cellH, W: cellW, H: cellH},
			imgs: imgs,
			want: true,
		},
		{
			name: "cell_before_inline_edge_touch_no_overlap",
			cur:  CursorRect{X: 9 * cellW, Y: 2 * cellH, W: cellW, H: cellH},
			imgs: imgs,
			want: false,
		},
		{
			name: "cell_after_inline_no_overlap",
			cur:  CursorRect{X: 15 * cellW, Y: 2 * cellH, W: cellW, H: cellH},
			imgs: imgs,
			want: false,
		},
		{
			name: "row_above_inline_no_overlap",
			cur:  CursorRect{X: 10 * cellW, Y: 1 * cellH, W: cellW, H: cellH},
			imgs: imgs,
			want: false,
		},
		{
			name: "row_below_inline_no_overlap",
			cur:  CursorRect{X: 10 * cellW, Y: 3 * cellH, W: cellW, H: cellH},
			imgs: imgs,
			want: false,
		},
		{
			name: "centered_block_cursor_at_margin_no_overlap",
			cur:  CursorRect{X: 4 * cellW, Y: 5 * cellH, W: cellW, H: cellH},
			imgs: imgs,
			want: false,
		},
		{
			name: "centered_block_cursor_at_center_overlaps",
			cur:  CursorRect{X: 30 * cellW, Y: 5 * cellH, W: cellW, H: cellH},
			imgs: imgs,
			want: true,
		},
		{
			name: "wide_centered_block_cursor_at_margin_overlaps",
			cur:  CursorRect{X: 4 * cellW, Y: 8 * cellH, W: cellW, H: cellH},
			imgs: imgs,
			want: true,
		},
		{
			name: "regular_text_cell_no_overlap",
			cur:  CursorRect{X: 5 * cellW, Y: 0, W: cellW, H: cellH},
			imgs: imgs,
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := cursorOverlapsRenderedImage(tc.cur, tc.imgs)
			if got != tc.want {
				t.Fatalf("cursorOverlapsRenderedImage(%+v) = %v, want %v", tc.cur, got, tc.want)
			}
		})
	}
}

func TestCursorOverlapSessionEndToEnd(t *testing.T) {
	const cellW, cellH, baselinePx = 9, 19, 14

	text := strings.Join([]string{
		"plain text",
		"see $E=mc^2$ end",
		"$$",
		`\frac{1}{2}`,
		"$$",
	}, "\n")
	buf := editor.NewBuffer("math.org", text)

	inStart := strings.Index(text, "$E=mc^2$")
	inEnd := inStart + len("$E=mc^2$")
	blkStart := strings.Index(text, "$$")
	blkEnd := strings.LastIndex(text, "$$") + 2

	buf.SetMathOverlays([]editor.MathOverlay{
		{
			ID:     "inl",
			Start:  inStart,
			End:    inEnd,
			Path:   "/tmp/emc2.svg",
			ImgW:   45, // 5 cells at cellW=9
			ImgH:   16,
			Inline: true,
		},
		{
			ID:       "blk",
			Start:    blkStart,
			End:      blkEnd,
			Path:     "/tmp/half.svg",
			ImgW:     120,
			ImgH:     36,
			Inline:   false,
			Centered: true,
		},
	})

	sess := editor.NewSession(80, 20, buf)
	sess.SetShowLineNumbers(false)
	sess.SetCellPixelSize(cellW, cellH)
	sess.SetMathRevealAtPoint(false)

	cursorAndImgRects := func() (CursorRect, []sdlFRect, bool) {
		sess.Render()
		scr := sess.Screen()
		cx, cy, vis := scr.Cursor()
		if !vis {
			t.Fatal("expected visible cursor")
		}
		curCell := scr.CellAt(cx, cy)
		curW := cellW
		if editor.RuneWidth(curCell.Rune) == 2 {
			curW = cellW * 2
		}
		cur := CursorRect{X: cx * cellW, Y: cy * cellH, W: curW, H: cellH}

		var dsts []sdlFRect
		for _, img := range sess.Images() {
			imgW, imgH := img.PixelW, img.PixelH
			if imgW <= 0 {
				imgW = img.CellW * cellW
			}
			if imgH <= 0 {
				imgH = img.CellH * cellH
			}
			_, dst, ok := computePlacementSrcDst(img, imgW, imgH, cellW, cellH, baselinePx)
			if ok {
				dsts = append(dsts, dst)
			}
		}
		return cur, dsts, cursorOverlapsRenderedImage(cur, dsts)
	}

	// 1. Confirm concealed inline placeholder cells emit ' ' cleanly with AttrNone (no source rune bleed).
	buf.SetPoint(0)
	_, _, _ = cursorAndImgRects()
	scr := sess.Screen()
	for col := 4; col < 9; col++ { // "see " is cols 0..3; "$E=mc^2$" concealed into cols 4..8
		c := scr.CellAt(col, 1)
		if c.Rune != ' ' || c.Attr != editor.AttrNone {
			t.Fatalf("concealed cell (%d,1) = %+v, want Rune=' ' AttrNone", col, c)
		}
	}
	if c := scr.CellAt(9, 1); c.Rune != ' ' {
		t.Fatalf("space after inline formula (9,1) = %+v", c)
	}
	if c := scr.CellAt(10, 1); c.Rune != 'e' {
		t.Fatalf("text after inline formula (10,1) = %+v, want 'e'", c)
	}

	// 2. Cursor on regular text line -> no overlap.
	buf.SetPoint(2)
	cur, _, overlaps := cursorAndImgRects()
	if overlaps {
		t.Fatalf("regular text cursor %+v unexpectedly overlaps image", cur)
	}

	// 3. Cursor right before inline formula (on ' ' before '$') -> no overlap.
	buf.SetPoint(inStart - 1)
	if _, _, overlaps = cursorAndImgRects(); overlaps {
		t.Fatal("cursor before inline formula should not overlap")
	}

	// 4. Cursor at Start of inline SVG formula -> overlaps=true.
	buf.SetPoint(inStart)
	cur, _, overlaps = cursorAndImgRects()
	if !overlaps {
		t.Fatalf("cursor at inline formula Start %+v should overlap rendered SVG dst", cur)
	}

	// 5. Cursor inside inline formula (with reveal-at-point off) -> stays on formula cell, overlaps=true.
	buf.SetPoint(inStart + 2)
	cur, _, overlaps = cursorAndImgRects()
	if !overlaps {
		t.Fatalf("cursor inside concealed inline formula %+v should overlap rendered SVG dst", cur)
	}

	// 6. Cursor right after inline formula (at inEnd, on trailing space) -> no overlap.
	buf.SetPoint(inEnd)
	if _, _, overlaps = cursorAndImgRects(); overlaps {
		t.Fatal("cursor after inline formula End should not overlap")
	}

	// 7. Cursor on centered block formula sits at left margin -> no overlap with centered 120px dst.
	buf.SetPoint(blkStart)
	cur, _, overlaps = cursorAndImgRects()
	if cur.X != 0 {
		t.Fatalf("expected block cursor at left margin X=0, got %+v", cur)
	}
	if overlaps {
		t.Fatalf("margin cursor %+v should not overlap narrow centered block dst", cur)
	}
}

func TestTrailOverlapsAndOverlayIndicatorRects(t *testing.T) {
	imgs := []sdlFRect{
		{X: 90, Y: 38, W: 45, H: 15},
	}

	// Trail completely to the left of image -> false.
	leftQuad := TrailQuad{
		{X: 0, Y: 38}, {X: 40, Y: 38}, {X: 40, Y: 57}, {X: 0, Y: 57},
	}
	if trailOverlapsRenderedImage(leftQuad, imgs) {
		t.Fatal("expected leftQuad not to overlap image")
	}

	// Trail touching right at X=90 -> false.
	touchQuad := TrailQuad{
		{X: 50, Y: 38}, {X: 90, Y: 38}, {X: 90, Y: 57}, {X: 50, Y: 57},
	}
	if trailOverlapsRenderedImage(touchQuad, imgs) {
		t.Fatal("expected edge-touching touchQuad not to overlap image")
	}

	// Trail sweeping across image from X=40 to X=180 -> true.
	crossQuad := TrailQuad{
		{X: 40, Y: 38}, {X: 180, Y: 38}, {X: 180, Y: 57}, {X: 40, Y: 57},
	}
	if !trailOverlapsRenderedImage(crossQuad, imgs) {
		t.Fatal("expected crossQuad spanning across image to overlap")
	}

	// Indicator geometry checks.
	out, bar := overlayCursorIndicatorRects(CursorRect{X: 90, Y: 38, W: 9, H: 19}, 9)
	assertFRectNear(t, "outline9", out, sdlFRect{X: 90, Y: 38, W: 9, H: 19})
	assertFRectNear(t, "bar9", bar, sdlFRect{X: 90, Y: 38, W: 2, H: 19})

	out15, bar15 := overlayCursorIndicatorRects(CursorRect{X: 90, Y: 38, W: 15, H: 30}, 15)
	assertFRectNear(t, "outline15", out15, sdlFRect{X: 90, Y: 38, W: 15, H: 30})
	assertFRectNear(t, "bar15", bar15, sdlFRect{X: 90, Y: 38, W: 3, H: 30})

	_, barThin := overlayCursorIndicatorRects(CursorRect{X: 90, Y: 38, W: 1, H: 19}, 9)
	assertFRectNear(t, "barThin", barThin, sdlFRect{X: 90, Y: 38, W: 1, H: 19})
}
