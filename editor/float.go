package editor

import (
	"fmt"
	"path/filepath"
	"strings"
)

// FloatAnchor specifies how a FloatWindow is positioned relative to the screen or cursor.
type FloatAnchor int

const (
	FloatAnchorCursor FloatAnchor = iota
	FloatAnchorBottomRight
	FloatAnchorBottomFull
	FloatAnchorCenter
	FloatAnchorTopRight
)

// FloatWindow describes a reusable floating overlay window (similar to nvim_open_win / posframe).
type FloatWindow struct {
	Title        string
	Lines        []string
	LineSpans    [][]Span
	Anchor       FloatAnchor
	Border       bool
	ASCIIBorder  bool // Use ASCII +-| box glyphs instead of rounded Unicode borders.
	Width        int  // 0 = auto-fit within max bounds and screen size.
	Height       int  // 0 = auto-fit within max bounds and screen size.
	MaxWidth     int  // Optional cap (0 = screen width).
	MaxHeight    int  // Optional cap (0 = available screen height).
	ScrollTop    int
	Row          int  // Cursor anchor row in screen space (FloatAnchorCursor).
	Col          int  // Cursor anchor col in screen space (FloatAnchorCursor).
	PadX         int  // Horizontal padding inside the window.
	AutoCursor   bool // When Anchor == FloatAnchorCursor and AutoCursor is true, Session.Render uses the active window's rendered cursorY/cursorX.
	HasSelection bool // Whether Selected highlights a line.
	Selected     int  // 0-based selected line index when HasSelection is true.
	ImagePath    string
	ImageZoom    float64
	VideoPath    string
}

// KeyHint describes a single keybinding entry rendered in a which-key floating grid.
type KeyHint struct {
	Key   string
	Label string
}

// ComputeFloatRect calculates the clamped screen rectangle (x, y, w, h) for fw.
// It keeps the window within screen bounds and avoids the bottom echo line (screenH-1)
// when the terminal has more than 1 row.
func ComputeFloatRect(screenW, screenH int, fw *FloatWindow) (x, y, w, h int) {
	if fw == nil || screenW <= 0 || screenH <= 0 {
		return 0, 0, 0, 0
	}

	availH := screenH
	if screenH > 1 {
		availH = screenH - 1
	}

	padX := fw.PadX
	if padX < 0 {
		padX = 0
	}

	bw := 0
	if fw.Border {
		bw = 1
	}

	maxW := screenW
	if fw.MaxWidth > 0 && fw.MaxWidth < maxW {
		maxW = fw.MaxWidth
	}
	maxH := availH
	if fw.MaxHeight > 0 && fw.MaxHeight < maxH {
		maxH = fw.MaxHeight
	}

	// Width calculation.
	switch {
	case fw.Width > 0:
		w = fw.Width
	case fw.Anchor == FloatAnchorBottomFull:
		w = maxW
	case fw.ImagePath != "" && len(fw.Lines) == 0:
		w = min(maxW, 40)
	case fw.VideoPath != "" && len(fw.Lines) == 0:
		w = min(maxW, 48)
	default:
		maxLineW := 0
		for _, line := range fw.Lines {
			if lw := stringDisplayWidth(line); lw > maxLineW {
				maxLineW = lw
			}
		}
		w = maxLineW + padX*2 + bw*2
		if fw.Title != "" {
			titleW := stringDisplayWidth(fw.Title)
			if fw.Border {
				// Leave room for border corners and 1 space on each side of the title.
				titleW += 4
			} else {
				titleW += padX * 2
			}
			if titleW > w {
				w = titleW
			}
		}
		minW := bw*2 + padX*2 + 1
		if w < minW {
			w = minW
		}
	}

	if w > maxW {
		w = maxW
	}
	if w > screenW {
		w = screenW
	}
	if w < 1 {
		w = 1
	}

	// Height calculation.
	switch {
	case fw.Height > 0:
		h = fw.Height
	case fw.ImagePath != "" && len(fw.Lines) == 0:
		h = min(maxH, 16)
	case fw.VideoPath != "" && len(fw.Lines) == 0:
		h = min(maxH, 18)
	default:
		contentH := len(fw.Lines)
		if contentH < 1 {
			contentH = 1
		}
		titleRow := 0
		if !fw.Border && fw.Title != "" {
			titleRow = 1
		}
		h = contentH + bw*2 + titleRow
	}

	if h > maxH {
		h = maxH
	}
	if h > availH {
		h = availH
	}
	if h < 1 {
		h = 1
	}

	// Anchor placement.
	switch fw.Anchor {
	case FloatAnchorCursor:
		x = fw.Col
		if x+w > screenW {
			x = screenW - w
		}
		if fw.Row+1+h <= availH {
			// Fits below cursor.
			y = fw.Row + 1
		} else if fw.Row-h >= 0 {
			// Flip above cursor.
			y = fw.Row - h
		} else {
			// Neither side fits cleanly; pick the roomier side and clamp.
			spaceBelow := availH - (fw.Row + 1)
			spaceAbove := fw.Row
			if spaceAbove > spaceBelow {
				y = 0
			} else {
				y = availH - h
			}
		}
	case FloatAnchorBottomRight:
		x = screenW - w
		y = availH - h
	case FloatAnchorBottomFull:
		x = 0
		y = availH - h
	case FloatAnchorCenter:
		x = (screenW - w) / 2
		y = (availH - h) / 2
	case FloatAnchorTopRight:
		x = screenW - w
		y = 0
	default:
		x = 0
		y = availH - h
	}

	// Final clamp so the rectangle never escapes [0, screenW) x [0, availH).
	if x < 0 {
		x = 0
	}
	if x+w > screenW {
		x = screenW - w
	}
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	if y+h > availH {
		y = availH - h
	}
	if y < 0 {
		y = 0
	}

	return x, y, w, h
}

// ComputeFloatInnerRect returns the inner content rectangle (innerX, innerY, innerW, innerH)
// of fw inside a screen of size (screenW, screenH), accounting for border and title.
func ComputeFloatInnerRect(screenW, screenH int, fw *FloatWindow) (innerX, innerY, innerW, innerH int) {
	x, y, w, h := ComputeFloatRect(screenW, screenH, fw)
	if w <= 0 || h <= 0 {
		return 0, 0, 0, 0
	}
	innerX, innerY, innerW, innerH = x, y, w, h
	if fw.Border && w >= 2 && h >= 2 {
		innerX = x + 1
		innerY = y + 1
		innerW = w - 2
		innerH = h - 2
	} else if !fw.Border && fw.Title != "" && innerH > 0 {
		innerY++
		innerH--
	}
	return innerX, innerY, innerW, innerH
}

// RenderFloat draws fw onto scr using theme colors, rounded Unicode borders (or ASCII fallback),
// an optional title, and CJK-safe clipped plain or styled lines.
func RenderFloat(scr *Screen, theme Theme, fw *FloatWindow) {
	if scr == nil || fw == nil {
		return
	}
	screenW, screenH := scr.Size()
	x, y, w, h := ComputeFloatRect(screenW, screenH, fw)
	if w <= 0 || h <= 0 {
		return
	}

	bg := theme.Chrome
	if !bg.Set && !bg.Transparent {
		bg = theme.BG
	}
	fg := theme.FG
	borderFG := theme.Comment
	titleFG := theme.Purple

	scr.FillRect(x, y, w, h, fg, bg, AttrNone)

	drawBorder := fw.Border && w >= 2 && h >= 2
	innerX, innerY, innerW, innerH := x, y, w, h

	if drawBorder {
		tl, tr, bl, br := '╭', '╮', '╰', '╯'
		hz, vt := '─', '│'
		if fw.ASCIIBorder {
			tl, tr, bl, br = '+', '+', '+', '+'
			hz, vt = '-', '|'
		}

		scr.SetCell(x, y, Cell{Rune: tl, FG: borderFG, BG: bg})
		scr.SetCell(x+w-1, y, Cell{Rune: tr, FG: borderFG, BG: bg})
		scr.SetCell(x, y+h-1, Cell{Rune: bl, FG: borderFG, BG: bg})
		scr.SetCell(x+w-1, y+h-1, Cell{Rune: br, FG: borderFG, BG: bg})

		for col := x + 1; col < x+w-1; col++ {
			scr.SetCell(col, y, Cell{Rune: hz, FG: borderFG, BG: bg})
			scr.SetCell(col, y+h-1, Cell{Rune: hz, FG: borderFG, BG: bg})
		}
		for row := y + 1; row < y+h-1; row++ {
			scr.SetCell(x, row, Cell{Rune: vt, FG: borderFG, BG: bg})
			scr.SetCell(x+w-1, row, Cell{Rune: vt, FG: borderFG, BG: bg})
		}

		if fw.Title != "" && w > 2 {
			maxTitleCols := w - 2
			titleText := fw.Title
			if stringDisplayWidth(titleText)+2 <= maxTitleCols {
				titleText = " " + titleText + " "
			}
			titleCols := stringDisplayWidth(titleText)
			if titleCols > maxTitleCols {
				titleCols = maxTitleCols
			}
			tx := x + 2
			if fw.Anchor == FloatAnchorCenter {
				tx = x + (w-titleCols)/2
			}
			if tx+titleCols > x+w-1 {
				tx = x + w - 1 - titleCols
			}
			if tx < x+1 {
				tx = x + 1
			}
			scr.SetText(tx, y, x+w-1-tx, titleText, titleFG, bg, AttrBold)
		}

		innerX = x + 1
		innerY = y + 1
		innerW = w - 2
		innerH = h - 2
	} else if !fw.Border && fw.Title != "" && innerH > 0 {
		pad := fw.PadX
		if pad < 0 || pad*2 >= innerW {
			pad = 0
		}
		scr.SetText(innerX+pad, innerY, innerW-pad*2, fw.Title, titleFG, bg, AttrBold)
		innerY++
		innerH--
	}

	if innerW <= 0 || innerH <= 0 {
		return
	}

	if fw.ImagePath != "" {
		scr.FillRect(innerX, innerY, innerW, innerH, fg, bg, AttrNone)
		label := fmt.Sprintf("[Image: %s]", filepath.Base(fw.ImagePath))
		scr.SetText(innerX, innerY, innerW, label, theme.Comment, bg, AttrNone)
		return
	}

	if fw.VideoPath != "" {
		scr.FillRect(innerX, innerY, innerW, innerH, fg, bg, AttrNone)
		label := fmt.Sprintf("[Video: %s]", filepath.Base(fw.VideoPath))
		scr.SetText(innerX, innerY, innerW, label, theme.Comment, bg, AttrNone)
		return
	}

	if len(fw.Lines) == 0 {
		return
	}

	padX := fw.PadX
	if padX < 0 || padX*2 >= innerW {
		padX = 0
	}
	textX := innerX + padX
	textW := innerW - padX*2

	sel := -1
	if fw.HasSelection && len(fw.Lines) > 0 {
		sel = fw.Selected
		if sel < 0 {
			sel = 0
		} else if sel >= len(fw.Lines) {
			sel = len(fw.Lines) - 1
		}
	}

	scrollTop := fw.ScrollTop
	if sel >= 0 {
		if sel < scrollTop {
			scrollTop = sel
		} else if sel >= scrollTop+innerH {
			scrollTop = sel - innerH + 1
		}
	}
	if scrollTop < 0 {
		scrollTop = 0
	}
	if len(fw.Lines) <= innerH {
		scrollTop = 0
	} else if maxScroll := len(fw.Lines) - innerH; scrollTop > maxScroll {
		scrollTop = maxScroll
	}

	selBG := theme.Selection
	if !selBG.Set && !selBG.Transparent {
		selBG = theme.Comment
	}
	if !selBG.Set && !selBG.Transparent {
		selBG = theme.Purple
	}

	for i := 0; i < innerH; i++ {
		lineIdx := scrollTop + i
		if lineIdx >= len(fw.Lines) {
			break
		}
		var spans []Span
		if lineIdx < len(fw.LineSpans) {
			spans = fw.LineSpans[lineIdx]
		}
		rowBG := bg
		rowAttr := AttrNone
		if lineIdx == sel {
			rowBG = selBG
			rowAttr = AttrBold
			scr.FillRect(innerX, innerY+i, innerW, 1, fg, selBG, AttrBold)
		}
		renderFloatLine(scr, textX, innerY+i, textW, fw.Lines[lineIdx], spans, fg, rowBG, rowAttr)
	}
}

func renderFloatLine(scr *Screen, x, y, maxW int, line string, spans []Span, defaultFG, defaultBG Color, baseAttr Attr) {
	if maxW <= 0 || line == "" {
		return
	}
	col := 0
	spanIdx := 0
	for byteOff, r := range line {
		if col >= maxW {
			break
		}
		rw := RuneWidth(r)
		if rw == 0 {
			continue
		}
		if col+rw > maxW {
			scr.SetCell(x+col, y, Cell{Rune: ' ', FG: defaultFG, BG: defaultBG, Attr: baseAttr})
			break
		}
		fg, bg, attr := defaultFG, defaultBG, baseAttr
		for spanIdx < len(spans) && spans[spanIdx].End <= byteOff {
			spanIdx++
		}
		if spanIdx < len(spans) && spans[spanIdx].Start <= byteOff && byteOff < spans[spanIdx].End {
			sp := spans[spanIdx]
			if sp.FG.Set || sp.FG.Transparent {
				fg = sp.FG
			}
			if sp.BG.Set || sp.BG.Transparent {
				bg = sp.BG
			}
			attr = sp.Attr | baseAttr
		}
		scr.SetCell(x+col, y, Cell{Rune: r, FG: fg, BG: bg, Attr: attr})
		col += rw
	}
}

// RenderKeyHintsFloat renders a which-key style bottom full-width floating grid of key hints.
func RenderKeyHintsFloat(scr *Screen, theme Theme, prefix string, hints []KeyHint) {
	if scr == nil {
		return
	}
	screenW, screenH := scr.Size()
	if screenW <= 0 || screenH <= 0 {
		return
	}

	title := "which-key"
	if prefix != "" {
		title = "which-key: " + prefix
	}

	maxH := screenH / 2
	if maxH < 3 {
		maxH = 3
	}

	if len(hints) == 0 {
		fw := &FloatWindow{
			Title:     title,
			Lines:     []string{"(no bindings)"},
			LineSpans: [][]Span{{{Start: 0, End: len("(no bindings)"), FG: theme.Comment}}},
			Anchor:    FloatAnchorBottomFull,
			Border:    true,
			PadX:      1,
			MaxHeight: maxH,
		}
		RenderFloat(scr, theme, fw)
		return
	}

	const sep = " → "
	const colGap = 2
	sepW := stringDisplayWidth(sep)

	maxKeyW := 0
	maxLabelW := 0
	for _, h := range hints {
		if kw := stringDisplayWidth(h.Key); kw > maxKeyW {
			maxKeyW = kw
		}
		if lw := stringDisplayWidth(h.Label); lw > maxLabelW {
			maxLabelW = lw
		}
	}

	innerW := screenW - 4 // 2 border columns + PadX=1 on both sides
	if innerW < 1 {
		innerW = 1
	}

	cellW := maxKeyW + sepW + maxLabelW
	if cellW < 1 {
		cellW = 1
	}
	numCols := (innerW + colGap) / (cellW + colGap)
	if numCols < 1 {
		numCols = 1
	}
	if numCols > len(hints) {
		numCols = len(hints)
	}

	numRows := (len(hints) + numCols - 1) / numCols
	lines := make([]string, numRows)
	lineSpans := make([][]Span, numRows)

	for r := 0; r < numRows; r++ {
		var sb strings.Builder
		var spans []Span
		for c := 0; c < numCols; c++ {
			idx := r*numCols + c
			if idx >= len(hints) {
				break
			}
			if c > 0 {
				sb.WriteString(strings.Repeat(" ", colGap))
			}
			h := hints[idx]
			keyStart := sb.Len()
			sb.WriteString(h.Key)
			keyEnd := sb.Len()
			spans = append(spans, Span{Start: keyStart, End: keyEnd, FG: theme.Cyan, Attr: AttrBold})

			if pad := maxKeyW - stringDisplayWidth(h.Key); pad > 0 {
				sb.WriteString(strings.Repeat(" ", pad))
			}

			sepStart := sb.Len()
			sb.WriteString(sep)
			sepEnd := sb.Len()
			spans = append(spans, Span{Start: sepStart, End: sepEnd, FG: theme.Comment})

			labelStart := sb.Len()
			sb.WriteString(h.Label)
			labelEnd := sb.Len()
			labelFG := theme.FG
			labelAttr := AttrNone
			if strings.HasPrefix(h.Label, "+") {
				labelFG = theme.Purple
				labelAttr = AttrBold
			}
			spans = append(spans, Span{Start: labelStart, End: labelEnd, FG: labelFG, Attr: labelAttr})

			if c < numCols-1 {
				if pad := maxLabelW - stringDisplayWidth(h.Label); pad > 0 {
					sb.WriteString(strings.Repeat(" ", pad))
				}
			}
		}
		lines[r] = sb.String()
		lineSpans[r] = spans
	}

	fw := &FloatWindow{
		Title:     title,
		Lines:     lines,
		LineSpans: lineSpans,
		Anchor:    FloatAnchorBottomFull,
		Border:    true,
		PadX:      1,
		MaxHeight: maxH,
	}
	RenderFloat(scr, theme, fw)
}
