package editor

import (
	"fmt"
	"math"
	"path/filepath"
	"strconv"
	"unicode/utf8"
)

// OverlayCell replaces the displayed character cell at 0-based (Line, Col) rune coordinates
// on top of syntax, ANSI, region, and search highlights (e.g. for Flash jump labels).
type OverlayCell struct {
	Line int
	Col  int
	Rune rune
	FG   Color
	BG   Color
	Attr Attr
}

// Window represents a single leaf viewport pane in a Session's binary split tree.
type Window struct {
	ID              int
	Buffer          *Buffer
	Point           int
	ScrollTop       int
	ScrollSubRow    int
	ScrollLeft      int
	ShowLineNumbers bool
	TruncateLines   bool
	WordWrap        bool
	TabWidth        int

	// Cached layout rectangle in terminal cell coordinates.
	X      int
	Y      int
	Width  int
	Height int

	// Cell pixel metrics and auto-reveal setting for math formula overlays.
	CellPixelW        int
	CellPixelH        int
	MathRevealAtPoint bool
}

type splitDir uint8

const (
	splitNone       splitDir = iota
	splitVertical            // top / bottom (SplitWindowBelow, C-x 2)
	splitHorizontal          // left │ right (SplitWindowRight, C-x 3)
)

type windowNode struct {
	dir    splitDir
	ratio  float64
	left   *windowNode
	right  *windowNode
	parent *windowNode
	win    *Window
}

type verticalDivider struct {
	X      int
	Y      int
	Height int
}

func (n *windowNode) isLeaf() bool {
	return n != nil && n.dir == splitNone && n.win != nil
}

func (n *windowNode) firstLeaf() *windowNode {
	cur := n
	for cur != nil && !cur.isLeaf() {
		cur = cur.left
	}
	return cur
}

func (n *windowNode) collectWindows(dst []*Window) []*Window {
	if n == nil {
		return dst
	}
	if n.isLeaf() {
		return append(dst, n.win)
	}
	dst = n.left.collectWindows(dst)
	dst = n.right.collectWindows(dst)
	return dst
}

func (n *windowNode) findNode(target *Window) *windowNode {
	if n == nil || target == nil {
		return nil
	}
	if n.isLeaf() {
		if n.win == target {
			return n
		}
		return nil
	}
	if found := n.left.findNode(target); found != nil {
		return found
	}
	return n.right.findNode(target)
}

func (n *windowNode) layout(x, y, w, h int, dividers *[]verticalDivider) {
	if n == nil {
		return
	}
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	if n.isLeaf() {
		n.win.X = x
		n.win.Y = y
		n.win.Width = w
		n.win.Height = h
		return
	}
	ratio := n.ratio
	if ratio <= 0.1 || ratio >= 0.9 {
		ratio = 0.5
	}
	switch n.dir {
	case splitVertical:
		if h <= 1 {
			n.left.layout(x, y, w, h, dividers)
			n.right.layout(x, y+h, w, 0, dividers)
			return
		}
		h1 := int(float64(h) * ratio)
		if h1 < 1 {
			h1 = 1
		}
		if h1 >= h {
			h1 = h - 1
		}
		h2 := h - h1
		n.left.layout(x, y, w, h1, dividers)
		n.right.layout(x, y+h1, w, h2, dividers)
	case splitHorizontal:
		if w <= 2 {
			w1 := w / 2
			w2 := w - w1
			n.left.layout(x, y, w1, h, dividers)
			n.right.layout(x+w1, y, w2, h, dividers)
			return
		}
		avail := w - 1 // 1 column reserved for '│' divider
		w1 := int(float64(avail) * ratio)
		if w1 < 1 {
			w1 = 1
		}
		if w1 >= avail {
			w1 = avail - 1
		}
		w2 := avail - w1
		divX := x + w1
		if dividers != nil && h > 0 {
			*dividers = append(*dividers, verticalDivider{X: divX, Y: y, Height: h})
		}
		n.left.layout(x, y, w1, h, dividers)
		n.right.layout(divX+1, y, w2, h, dividers)
	}
}

func (w *Window) tabWidth() int {
	if w.TabWidth <= 0 {
		return 4
	}
	return w.TabWidth
}

func (w *Window) cellPixelW() int {
	if w != nil && w.CellPixelW > 0 {
		return w.CellPixelW
	}
	return DefaultCellPixelW
}

func (w *Window) cellPixelH() int {
	if w != nil && w.CellPixelH > 0 {
		return w.CellPixelH
	}
	return DefaultCellPixelH
}

func (w *Window) mathCtx(isActive bool) mathRenderCtx {
	pt := 0
	if w != nil {
		pt = w.Point
	}
	return mathRenderCtx{
		point:         pt,
		isActive:      isActive,
		revealAtPoint: w != nil && w.MathRevealAtPoint,
		cellPixelW:    w.cellPixelW(),
		cellPixelH:    w.cellPixelH(),
	}
}

// ViewportHeight returns the number of buffer text rows inside w.
func (w *Window) ViewportHeight(showModeLine bool) int {
	if w.Height <= 0 {
		return 0
	}
	if showModeLine && w.Height >= 2 {
		return w.Height - 1
	}
	return w.Height
}

func displayedLineCount(buf *Buffer) int {
	if buf == nil {
		return 0
	}
	lines := buf.LineCount()
	if lines > 1 {
		if s, e := buf.LineBounds(lines - 1); s == e {
			lines--
		}
	}
	return lines
}

// GutterWidth returns the width of w's line-number gutter (0 when disabled or in pager mode).
func (w *Window) GutterWidth(pagerMode bool) int {
	if pagerMode || !w.ShowLineNumbers || w.Buffer == nil {
		return 0
	}
	lines := displayedLineCount(w.Buffer)
	digits := 1
	for n := lines; n >= 10; n /= 10 {
		digits++
	}
	if digits < 3 {
		digits = 3
	}
	gw := digits + 2
	if gw >= w.Width {
		return 0
	}
	return gw
}

// TextWidth returns the horizontal cell width available for buffer text in w.
func (w *Window) TextWidth(pagerMode bool) int {
	tw := w.Width - w.GutterWidth(pagerMode)
	if tw < 1 {
		return 1
	}
	return tw
}

func inlineImageRows(buf *Buffer, line int) int {
	if buf == nil || !buf.InlineImagesEnabled || len(buf.InlineImages) == 0 {
		return 0
	}
	img, ok := buf.InlineImageAt(line)
	if !ok {
		return 0
	}
	return img.effectiveRows()
}

// VisibleLineRange returns the half-open logical line range [topLine, endLine)
// currently visible inside w's viewport, accounting for soft wrap when active.
func (w *Window) VisibleLineRange(showModeLine, pagerMode bool) (topLine, endLine int) {
	if w == nil || w.Buffer == nil {
		return 0, 0
	}
	vh := w.ViewportHeight(showModeLine && !pagerMode)
	if vh <= 0 {
		return 0, 0
	}
	topLine = w.ScrollTop
	if topLine < 0 {
		topLine = 0
	}
	lc := w.Buffer.LineCount()
	if topLine >= lc {
		return lc, lc
	}
	if w.Buffer.hasMathOverlays() {
		return visibleLineRangeWithMath(w, showModeLine, pagerMode)
	}
	if w.TruncateLines {
		if !w.Buffer.InlineImagesEnabled || len(w.Buffer.InlineImages) == 0 {
			endLine = topLine + vh
			if endLine > lc {
				endLine = lc
			}
			return topLine, endLine
		}
		used := 0
		ln := topLine
		for ln < lc && used < vh {
			used += 1 + inlineImageRows(w.Buffer, ln)
			ln++
		}
		return topLine, ln
	}
	tw := w.TextWidth(pagerMode)
	used := 0
	ln := topLine
	for ln < lc && used < vh {
		maxR := vh - used
		startSub := 0
		if ln == topLine && w.ScrollSubRow > 0 {
			startSub = w.ScrollSubRow
			maxR += startSub
		}
		segs := computeWrapSegments(w.Buffer, ln, tw, w.TabWidth, w.WordWrap, maxR)
		if startSub >= len(segs) {
			startSub = max(0, len(segs)-1)
		}
		used += (len(segs) - startSub) + inlineImageRows(w.Buffer, ln)
		ln++
	}
	return topLine, ln
}

// IsOffsetVisible reports whether offset on logical line is visible inside w's
// current viewport (both vertically and horizontally / within visible wrapped rows).
func (w *Window) IsOffsetVisible(line, offset int, showModeLine, pagerMode bool) bool {
	if w == nil || w.Buffer == nil {
		return false
	}
	if w.Buffer.hasMathOverlays() {
		return isOffsetVisibleWithMath(w, line, offset, showModeLine, pagerMode)
	}
	topLine, endLine := w.VisibleLineRange(showModeLine, pagerMode)
	if line < topLine || line >= endLine {
		return false
	}
	tw := w.TextWidth(pagerMode)
	if w.TruncateLines {
		visCol := visualColAt(w.Buffer, line, offset, w.TabWidth)
		return visCol >= w.ScrollLeft && visCol < w.ScrollLeft+tw
	}
	vh := w.ViewportHeight(showModeLine && !pagerMode)
	used := 0
	for ln := topLine; ln < line; ln++ {
		maxR := vh - used
		startSub := 0
		if ln == topLine && w.ScrollSubRow > 0 {
			startSub = w.ScrollSubRow
			maxR += startSub
		}
		segs := computeWrapSegments(w.Buffer, ln, tw, w.TabWidth, w.WordWrap, maxR)
		if startSub >= len(segs) {
			startSub = max(0, len(segs)-1)
		}
		used += (len(segs) - startSub) + inlineImageRows(w.Buffer, ln)
		if used >= vh {
			return false
		}
	}
	lineStart, lineEnd := w.Buffer.LineBounds(line)
	relByte := offset - lineStart
	if relByte < 0 {
		relByte = 0
	}
	maxR := vh - used
	startSub := 0
	if line == topLine && w.ScrollSubRow > 0 {
		startSub = w.ScrollSubRow
		maxR += startSub
	}
	segs := computeWrapSegments(w.Buffer, line, tw, w.TabWidth, w.WordWrap, maxR)
	if len(segs) == 0 {
		return false
	}
	if startSub >= len(segs) {
		startSub = len(segs) - 1
	}
	last := segs[len(segs)-1]
	lineLen := lineEnd - lineStart
	return relByte >= segs[startSub].startByte && (relByte < last.endByte || (last.endByte == lineLen && relByte <= lineLen))
}

type wrapSegment struct {
	startByte    int // relative to line start
	endByte      int // relative to line start
	startRuneCol int // 0-based rune column at startByte
}

// computeWrapSegments splits line [lineStart, lineEnd) into visual wrap segments of width <= textW.
// Reads at most enough bytes to produce maxRows segments so ultra-long lines remain bounded.
func computeWrapSegments(buf *Buffer, lineIdx, textW, tabW int, wordWrap bool, maxRows int) []wrapSegment {
	if textW < 1 {
		textW = 1
	}
	if maxRows < 1 {
		maxRows = 1
	}
	if buf.hasMathOverlays() {
		lSegs, _ := buildLineVisualSegments(buf, lineIdx, textW, tabW, wordWrap, false, maxRows, mathRenderCtx{
			cellPixelW: DefaultCellPixelW,
			cellPixelH: DefaultCellPixelH,
		})
		if len(lSegs) == 0 {
			return []wrapSegment{{startByte: 0, endByte: 0, startRuneCol: 0}}
		}
		out := make([]wrapSegment, 0, len(lSegs))
		for _, s := range lSegs {
			out = append(out, wrapSegment{
				startByte:    s.startByte,
				endByte:      s.endByte,
				startRuneCol: s.startRuneCol,
			})
		}
		return out
	}
	lineStart, lineEnd := buf.LineBounds(lineIdx)
	lineLen := lineEnd - lineStart
	if lineLen <= 0 {
		return []wrapSegment{{startByte: 0, endByte: 0, startRuneCol: 0}}
	}

	// Cap bytes read so a 1MB line only reads what can fit into maxRows visual rows.
	maxBytes := textW * maxRows * 4
	if maxBytes < 4096 {
		maxBytes = 4096
	}
	readLen := lineLen
	if readLen > maxBytes {
		readLen = maxBytes
	}
	raw := buf.ReadBytes(lineStart, readLen, nil)

	segs := make([]wrapSegment, 0, 2)
	segStart := 0
	segStartRune := 0

	for segStart < len(raw) && len(segs) < maxRows {
		pos := segStart
		runeCol := segStartRune
		visCol := 0
		lastBreakByte := -1
		lastBreakRune := segStartRune
		broken := false

		for pos < len(raw) {
			r, sz := utf8.DecodeRune(raw[pos:])
			if sz <= 0 {
				sz = 1
			}
			var rw int
			switch {
			case r == '\t':
				rw = tabW - (visCol % tabW)
			case r < 0x20 || r == 0x7f:
				rw = 2
			default:
				rw = RuneWidth(r)
			}
			if visCol > 0 && visCol+rw > textW {
				if wordWrap && lastBreakByte > segStart {
					segs = append(segs, wrapSegment{
						startByte:    segStart,
						endByte:      lastBreakByte,
						startRuneCol: segStartRune,
					})
					segStart = lastBreakByte
					segStartRune = lastBreakRune
				} else {
					segs = append(segs, wrapSegment{
						startByte:    segStart,
						endByte:      pos,
						startRuneCol: segStartRune,
					})
					segStart = pos
					segStartRune = runeCol
				}
				broken = true
				break
			}
			visCol += rw
			pos += sz
			runeCol++
			if wordWrap && (r == ' ' || r == '\t') {
				lastBreakByte = pos
				lastBreakRune = runeCol
			}
		}
		if !broken {
			segs = append(segs, wrapSegment{
				startByte:    segStart,
				endByte:      pos,
				startRuneCol: segStartRune,
			})
			break
		}
	}
	if len(segs) == 0 {
		return []wrapSegment{{startByte: 0, endByte: 0, startRuneCol: 0}}
	}
	return segs
}

func visualColAt(buf *Buffer, line, targetOffset, tabW int) int {
	if buf == nil {
		return 0
	}
	if tabW <= 0 {
		tabW = 4
	}
	if buf.hasMathOverlays() {
		return visualColAtCtx(buf, line, targetOffset, tabW, mathRenderCtx{
			cellPixelW: DefaultCellPixelW,
			cellPixelH: DefaultCellPixelH,
		})
	}
	start, end := buf.LineBounds(line)
	if targetOffset < start {
		targetOffset = start
	}
	if targetOffset > end {
		targetOffset = end
	}
	if targetOffset <= start {
		return 0
	}
	visCol := 0
	var tail [utf8.UTFMax]byte
	tailLen := 0

	advanceRune := func(r rune) {
		if r == '\t' {
			visCol += tabW - (visCol % tabW)
			return
		}
		if r < 0x20 || r == 0x7f {
			visCol += 2
			return
		}
		visCol += RuneWidth(r)
	}

	buf.ForEachChunk(start, targetOffset, func(chunk []byte) bool {
		if tailLen > 0 {
			for len(chunk) > 0 && tailLen < utf8.UTFMax {
				tail[tailLen] = chunk[0]
				tailLen++
				chunk = chunk[1:]
				if utf8.FullRune(tail[:tailLen]) {
					r, sz := utf8.DecodeRune(tail[:tailLen])
					advanceRune(r)
					rem := tailLen - sz
					if rem > 0 {
						copy(tail[:], tail[sz:tailLen])
					}
					tailLen = rem
					if tailLen == 0 {
						break
					}
				}
			}
		}
		for len(chunk) > 0 {
			if chunk[0] < utf8.RuneSelf {
				advanceRune(rune(chunk[0]))
				chunk = chunk[1:]
				continue
			}
			if !utf8.FullRune(chunk) {
				tailLen = copy(tail[:], chunk)
				break
			}
			r, sz := utf8.DecodeRune(chunk)
			advanceRune(r)
			chunk = chunk[sz:]
		}
		return true
	})
	return visCol
}

func visualWrapSegmentsForLine(buf *Buffer, line, textW, tabW int, wordWrap bool) []wrapSegment {
	start, end := buf.LineBounds(line)
	lineLen := end - start
	w := max(1, textW)
	maxRows := min(4096, max(64, (lineLen+w-1)/w+4))
	return computeWrapSegments(buf, line, textW, tabW, wordWrap, maxRows)
}

func locatePointInSegments(buf *Buffer, lineStart int, segs []wrapSegment, pt, tabW int) (segIdx, visCol int) {
	relPoint := pt - lineStart
	segIdx = len(segs) - 1
	for i, seg := range segs {
		if relPoint < seg.endByte || i == len(segs)-1 {
			segIdx = i
			break
		}
	}
	seg := segs[segIdx]
	endOff := min(pt, lineStart+seg.endByte)
	visCol = visualColInSubSlice(buf, lineStart+seg.startByte, endOff, tabW)
	return segIdx, visCol
}

func offsetAtVisualColInSegment(buf *Buffer, lineStart int, seg wrapSegment, isLastSeg bool, goalCol, tabW int) int {
	segStart := lineStart + seg.startByte
	segEnd := lineStart + seg.endByte
	if segStart >= segEnd || goalCol <= 0 {
		return segStart
	}
	if tabW <= 0 {
		tabW = 4
	}
	raw := buf.ReadBytes(segStart, segEnd-segStart, nil)
	visCol := 0
	pos := 0
	lastPos := 0
	for pos < len(raw) {
		r, sz := utf8.DecodeRune(raw[pos:])
		if sz <= 0 {
			sz = 1
		}
		var rw int
		switch {
		case r == '\t':
			rw = tabW - (visCol % tabW)
		case r < 0x20 || r == 0x7f:
			rw = 2
		default:
			rw = RuneWidth(r)
		}
		if visCol+rw > goalCol {
			break
		}
		lastPos = pos
		visCol += rw
		pos += sz
	}
	if !isLastSeg && pos >= len(raw) {
		return segStart + lastPos
	}
	return segStart + pos
}

// MoveVisualLine moves Point vertically by delta visual lines (honoring word/soft wrap
// when TruncateLines is false) while preserving sticky visual goal column.
func (w *Window) MoveVisualLine(delta int, showModeLine, pagerMode bool) int {
	if w == nil || w.Buffer == nil {
		return 0
	}
	buf := w.Buffer
	if delta == 0 {
		return buf.Point()
	}
	if buf.hasMathOverlays() {
		return moveVisualLineWithMath(w, delta, showModeLine, pagerMode)
	}
	if w.TruncateLines {
		pt := buf.MoveLine(delta)
		w.Point = pt
		return pt
	}

	textW := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	pt := clampOffset(buf.Point(), buf.Len())
	line := buf.OffsetToLine(pt)
	lineStart, _ := buf.LineBounds(line)
	segs := visualWrapSegmentsForLine(buf, line, textW, tabW, w.WordWrap)
	segIdx, visCol := locatePointInSegments(buf, lineStart, segs, pt, tabW)

	goal := buf.GoalCol()
	if goal < 0 {
		goal = visCol
	}

	moved := 0
	maxLine := max(0, buf.LineCount()-1)
	if delta > 0 {
		for moved < delta {
			if segIdx+1 < len(segs) {
				segIdx++
				moved++
			} else if line < maxLine {
				line++
				lineStart, _ = buf.LineBounds(line)
				segs = visualWrapSegmentsForLine(buf, line, textW, tabW, w.WordWrap)
				segIdx = 0
				moved++
			} else {
				break
			}
		}
	} else {
		need := -delta
		for moved < need {
			if segIdx > 0 {
				segIdx--
				moved++
			} else if line > 0 {
				line--
				lineStart, _ = buf.LineBounds(line)
				segs = visualWrapSegmentsForLine(buf, line, textW, tabW, w.WordWrap)
				segIdx = len(segs) - 1
				moved++
			} else {
				break
			}
		}
	}

	if moved == 0 {
		buf.SetPointPreservingGoal(pt, goal)
		w.Point = pt
		return pt
	}
	isLastSeg := segIdx == len(segs)-1
	targetPt := offsetAtVisualColInSegment(buf, lineStart, segs[segIdx], isLastSeg, goal, tabW)
	buf.SetPointPreservingGoal(targetPt, goal)
	w.Point = targetPt
	return targetPt
}

// VisualLineStart moves Point to the start of the current visual line when soft-wrapping is enabled.
func (w *Window) VisualLineStart(pagerMode bool) int {
	if w == nil || w.Buffer == nil {
		return 0
	}
	buf := w.Buffer
	if buf.hasMathOverlays() {
		return visualLineStartWithMath(w, pagerMode)
	}
	if w.TruncateLines {
		pt := buf.LineStart()
		w.Point = pt
		return pt
	}
	textW := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	pt := clampOffset(buf.Point(), buf.Len())
	line := buf.OffsetToLine(pt)
	lineStart, _ := buf.LineBounds(line)
	segs := visualWrapSegmentsForLine(buf, line, textW, tabW, w.WordWrap)
	segIdx, _ := locatePointInSegments(buf, lineStart, segs, pt, tabW)
	targetPt := lineStart + segs[segIdx].startByte
	buf.SetPoint(targetPt)
	w.Point = targetPt
	return targetPt
}

// VisualLineEnd moves Point to the end of the current visual line when soft-wrapping is enabled.
func (w *Window) VisualLineEnd(pagerMode bool) int {
	if w == nil || w.Buffer == nil {
		return 0
	}
	buf := w.Buffer
	if buf.hasMathOverlays() {
		return visualLineEndWithMath(w, pagerMode)
	}
	if w.TruncateLines {
		pt := buf.LineEnd()
		w.Point = pt
		return pt
	}
	textW := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	pt := clampOffset(buf.Point(), buf.Len())
	line := buf.OffsetToLine(pt)
	lineStart, _ := buf.LineBounds(line)
	segs := visualWrapSegmentsForLine(buf, line, textW, tabW, w.WordWrap)
	segIdx, _ := locatePointInSegments(buf, lineStart, segs, pt, tabW)
	var targetPt int
	if segIdx == len(segs)-1 {
		targetPt = lineStart + segs[segIdx].endByte
	} else {
		segStart := lineStart + segs[segIdx].startByte
		segEnd := lineStart + segs[segIdx].endByte
		targetPt = max(segStart, buf.prevRuneOffset(segEnd))
	}
	buf.SetPoint(targetPt)
	w.Point = targetPt
	return targetPt
}

func visualColToLineOffset(buf *Buffer, line, startRelByte, endRelByte, targetVisCol, tabW int) int {
	if buf == nil {
		return 0
	}
	if tabW <= 0 {
		tabW = 4
	}
	lineStart, lineEnd := buf.LineBounds(line)
	segStart := lineStart + startRelByte
	segEnd := lineStart + endRelByte
	if segStart > lineEnd {
		segStart = lineEnd
	}
	if segEnd > lineEnd {
		segEnd = lineEnd
	}
	if targetVisCol <= 0 || segStart >= segEnd {
		return segStart
	}

	visCol := 0
	off := segStart
	var tail [utf8.UTFMax]byte
	tailLen := 0
	tailStart := segStart
	done := false

	stepRune := func(r rune, runeStart, sz int) bool {
		var rw int
		switch {
		case r == '\t':
			rw = tabW - (visCol % tabW)
		case r < 0x20 || r == 0x7f:
			rw = 2
		default:
			rw = RuneWidth(r)
		}
		if visCol+rw > targetVisCol {
			off = runeStart
			done = true
			return false
		}
		visCol += rw
		off = runeStart + sz
		return true
	}

	curOff := segStart
	buf.ForEachChunk(segStart, segEnd, func(chunk []byte) bool {
		if tailLen > 0 {
			for len(chunk) > 0 && tailLen < utf8.UTFMax {
				tail[tailLen] = chunk[0]
				tailLen++
				curOff++
				chunk = chunk[1:]
				if utf8.FullRune(tail[:tailLen]) {
					r, sz := utf8.DecodeRune(tail[:tailLen])
					if !stepRune(r, tailStart, sz) {
						return false
					}
					rem := tailLen - sz
					tailStart += sz
					if rem > 0 {
						copy(tail[:], tail[sz:tailLen])
					}
					tailLen = rem
					if tailLen == 0 {
						break
					}
				}
			}
		}
		for len(chunk) > 0 {
			if chunk[0] < utf8.RuneSelf {
				if !stepRune(rune(chunk[0]), curOff, 1) {
					return false
				}
				curOff++
				chunk = chunk[1:]
				continue
			}
			if !utf8.FullRune(chunk) {
				tailStart = curOff
				tailLen = copy(tail[:], chunk)
				curOff += tailLen
				break
			}
			r, sz := utf8.DecodeRune(chunk)
			if !stepRune(r, curOff, sz) {
				return false
			}
			curOff += sz
			chunk = chunk[sz:]
		}
		return !done
	})
	if off > segEnd {
		off = segEnd
	}
	return off
}

// EnsureCursorVisible adjusts w.ScrollTop and w.ScrollLeft so w.Point remains visible.
func (w *Window) EnsureCursorVisible(showModeLine, pagerMode bool) {
	if w == nil || w.Buffer == nil {
		return
	}
	buf := w.Buffer
	w.Point = clampOffset(w.Point, buf.Len())
	if buf.hasMathOverlays() {
		ensureCursorVisibleWithMath(w, showModeLine, pagerMode)
		return
	}
	vh := w.ViewportHeight(showModeLine && !pagerMode)
	if vh <= 0 {
		return
	}
	line := buf.OffsetToLine(w.Point)
	if w.ScrollTop < 0 {
		w.ScrollTop = 0
	}
	maxLine := buf.LineCount() - 1
	if w.ScrollTop > maxLine {
		w.ScrollTop = maxLine
	}

	if w.TruncateLines {
		w.ScrollSubRow = 0
		if line < w.ScrollTop {
			w.ScrollTop = line
		} else if buf.InlineImagesEnabled && len(buf.InlineImages) > 0 {
			for {
				rowsUsed := 0
				for l := w.ScrollTop; l < line; l++ {
					rowsUsed += 1 + inlineImageRows(buf, l)
					if rowsUsed >= vh {
						break
					}
				}
				if rowsUsed < vh || w.ScrollTop >= line {
					break
				}
				w.ScrollTop++
			}
		} else if line >= w.ScrollTop+vh {
			w.ScrollTop = line - vh + 1
		}
		if w.ScrollTop < 0 {
			w.ScrollTop = 0
		}
		tw := w.TextWidth(pagerMode)
		visCol := visualColAt(buf, line, w.Point, w.tabWidth())
		if visCol < w.ScrollLeft {
			w.ScrollLeft = visCol
		} else if visCol >= w.ScrollLeft+tw {
			w.ScrollLeft = visCol - tw + 1
		}
		if w.ScrollLeft < 0 {
			w.ScrollLeft = 0
		}
		return
	}

	// Soft-wrapped mode: horizontal scroll is always 0.
	w.ScrollLeft = 0
	if w.ScrollSubRow < 0 {
		w.ScrollSubRow = 0
	}
	textW := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	lineStart, _ := buf.LineBounds(line)
	relPoint := w.Point - lineStart
	curMaxRows := vh*2 + 4
	if textW > 0 {
		if needed := (relPoint*max(tabW, 2))/textW*2 + vh + 4; needed > curMaxRows {
			if needed > 10000 {
				needed = 10000
			}
			curMaxRows = needed
		}
	}
	curSegs := computeWrapSegments(buf, line, textW, tabW, w.WordWrap, curMaxRows)
	subRow := len(curSegs) - 1
	if subRow < 0 {
		subRow = 0
	}
	for i, seg := range curSegs {
		if relPoint < seg.endByte || i == len(curSegs)-1 {
			subRow = i
			break
		}
	}

	if line < w.ScrollTop {
		w.ScrollTop = line
		w.ScrollSubRow = subRow
		return
	}
	if line == w.ScrollTop {
		if w.ScrollSubRow >= len(curSegs) {
			w.ScrollSubRow = max(0, len(curSegs)-1)
		}
		if subRow < w.ScrollSubRow {
			w.ScrollSubRow = subRow
		} else if subRow >= w.ScrollSubRow+vh {
			w.ScrollSubRow = subRow - vh + 1
		}
		return
	}

	// Ensure we don't scan unboundedly if line is far below ScrollTop.
	if line-w.ScrollTop >= vh {
		w.ScrollTop = line - vh + 1
		w.ScrollSubRow = 0
	}
	for w.ScrollTop < line {
		rowsUsed := 0
		var topSegs []wrapSegment
		for l := w.ScrollTop; l < line; l++ {
			maxR := vh + 1
			if l == w.ScrollTop && w.ScrollSubRow > 0 {
				maxR = vh + w.ScrollSubRow + 1
			}
			segs := computeWrapSegments(buf, l, textW, tabW, w.WordWrap, maxR)
			startSub := 0
			if l == w.ScrollTop {
				topSegs = segs
				if w.ScrollSubRow > 0 {
					startSub = min(w.ScrollSubRow, max(0, len(segs)-1))
				}
			}
			rowsUsed += (len(segs) - startSub) + inlineImageRows(buf, l)
			if rowsUsed >= vh {
				break
			}
		}
		if rowsUsed+subRow < vh {
			break
		}
		if w.ScrollTop == line-1 && len(topSegs) > 0 {
			curStart := min(w.ScrollSubRow, len(topSegs)-1)
			excess := rowsUsed + subRow - (vh - 1)
			if excess > 0 && curStart+excess < len(topSegs) {
				w.ScrollSubRow = curStart + excess
				break
			}
		}
		w.ScrollTop++
		w.ScrollSubRow = 0
	}
	if w.ScrollTop == line {
		if w.ScrollSubRow >= len(curSegs) {
			w.ScrollSubRow = max(0, len(curSegs)-1)
		}
		if subRow < w.ScrollSubRow {
			w.ScrollSubRow = subRow
		} else if subRow >= w.ScrollSubRow+vh {
			w.ScrollSubRow = subRow - vh + 1
		}
	}
}

// PosToOffset converts screen cell coordinates (col, row) inside w into a buffer byte offset.
func (w *Window) PosToOffset(col, row int, showModeLine, pagerMode bool) (int, bool) {
	if w == nil || w.Buffer == nil {
		return 0, false
	}
	if w.Buffer.hasMathOverlays() {
		return posToOffsetWithMath(w, col, row, showModeLine, pagerMode)
	}
	vh := w.ViewportHeight(showModeLine && !pagerMode)
	if vh <= 0 || col < w.X || col >= w.X+w.Width || row < w.Y || row >= w.Y+vh {
		return 0, false
	}
	buf := w.Buffer
	relRow := row - w.Y
	gw := w.GutterWidth(pagerMode)
	relCol := col - (w.X + gw)
	if relCol < 0 {
		relCol = 0
	}
	totalLines := buf.LineCount()
	if totalLines <= 0 {
		return 0, true
	}

	if w.TruncateLines {
		if !buf.InlineImagesEnabled || len(buf.InlineImages) == 0 {
			lineIdx := w.ScrollTop + relRow
			if lineIdx >= totalLines {
				return buf.Len(), true
			}
			lineStart, lineEnd := buf.LineBounds(lineIdx)
			return visualColToLineOffset(buf, lineIdx, 0, lineEnd-lineStart, w.ScrollLeft+relCol, w.tabWidth()), true
		}
		curRow := 0
		for lineIdx := w.ScrollTop; lineIdx < totalLines && curRow <= relRow; lineIdx++ {
			lineStart, lineEnd := buf.LineBounds(lineIdx)
			if curRow == relRow {
				return visualColToLineOffset(buf, lineIdx, 0, lineEnd-lineStart, w.ScrollLeft+relCol, w.tabWidth()), true
			}
			curRow++
			imgRows := inlineImageRows(buf, lineIdx)
			if relRow < curRow+imgRows {
				return lineStart, true
			}
			curRow += imgRows
		}
		return buf.Len(), true
	}

	// Soft-wrapped mode: walk wrapped visual rows from ScrollTop/ScrollSubRow.
	textW := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	curRow := 0
	for lineIdx := w.ScrollTop; lineIdx < totalLines && curRow <= relRow; lineIdx++ {
		maxR := vh + 1
		startSub := 0
		if lineIdx == w.ScrollTop && w.ScrollSubRow > 0 {
			startSub = w.ScrollSubRow
			maxR += startSub
		}
		segs := computeWrapSegments(buf, lineIdx, textW, tabW, w.WordWrap, maxR)
		if startSub >= len(segs) {
			startSub = max(0, len(segs)-1)
		}
		visSegs := segs[startSub:]
		if curRow+len(visSegs) > relRow {
			seg := visSegs[relRow-curRow]
			return visualColToLineOffset(buf, lineIdx, seg.startByte, seg.endByte, relCol, tabW), true
		}
		curRow += len(visSegs)
		imgRows := inlineImageRows(buf, lineIdx)
		if relRow < curRow+imgRows {
			lineStart, _ := buf.LineBounds(lineIdx)
			return lineStart, true
		}
		curRow += imgRows
	}
	return buf.Len(), true
}

type renderConfig struct {
	theme             Theme
	bgOverride        Color
	pagerMode         bool
	showModeLine      bool
	maxHLBytes        int
	highlight         HighlightFunc
	highlightBuf      func(buf *Buffer, line int, text string) []Span
	parenSpans        map[int][]Span
	searchSpans       map[int][]Span
	overlayByLine     map[int]map[int]OverlayCell
	images            *[]ImagePlacement
	videos            *[]VideoPlacement
	cellPixelW        int
	cellPixelH        int
	mathRevealAtPoint bool
}

func indexOverlays(cells []OverlayCell) map[int]map[int]OverlayCell {
	if len(cells) == 0 {
		return nil
	}
	m := make(map[int]map[int]OverlayCell)
	for _, c := range cells {
		row := m[c.Line]
		if row == nil {
			row = make(map[int]OverlayCell)
			m[c.Line] = row
		}
		row[c.Col] = c
	}
	return m
}

func renderWindowPane(
	scr *Screen,
	w *Window,
	isActive bool,
	statusLeft, statusRight string,
	cfg *renderConfig,
) (cursorX, cursorY int, cursorVisible bool) {
	if scr == nil || w == nil || w.Width <= 0 || w.Height <= 0 {
		return 0, 0, false
	}
	buf := w.Buffer
	theme := cfg.theme
	baseBG := theme.BG
	if cfg.pagerMode {
		baseBG = TransparentColor
	} else if cfg.bgOverride.Set || cfg.bgOverride.Transparent {
		baseBG = cfg.bgOverride
	}

	showML := cfg.showModeLine && !cfg.pagerMode && w.Height >= 2
	vh := w.ViewportHeight(showML)
	gw := w.GutterWidth(cfg.pagerMode)
	textX := w.X + gw
	textW := w.Width - gw
	if textW < 0 {
		textW = 0
	}

	if buf != nil && buf.ImageView != nil {
		if vh > 0 && w.Width > 0 {
			zoom := buf.ImageView.Zoom
			if zoom <= 0 {
				zoom = 1.0
			}
			imgName := filepath.Base(buf.ImageView.Path)
			if buf.ImageView.Path == "" {
				imgName = buf.Name()
			}
			label := fmt.Sprintf("[Image: %s (Zoom: %d%%)]", imgName, int(math.Round(zoom*100)))
			scr.SetText(w.X, w.Y, w.Width, label, theme.Comment, baseBG, AttrNone)
			if cfg.images != nil {
				*cfg.images = append(*cfg.images, ImagePlacement{
					Path:     buf.ImageView.Path,
					CellX:    w.X,
					CellY:    w.Y,
					CellW:    w.Width,
					CellH:    vh,
					Zoom:     buf.ImageView.Zoom,
					PanX:     buf.ImageView.PanX,
					PanY:     buf.ImageView.PanY,
					ClipX:    w.X,
					ClipY:    w.Y,
					ClipW:    w.Width,
					ClipH:    vh,
					IsInline: false,
				})
			}
		}
		if showML {
			mlRow := w.Y + w.Height - 1
			mlBG := theme.Chrome
			leftFG := theme.Comment
			rightFG := theme.Comment
			leftAttr := AttrNone
			if isActive {
				mlBG = theme.Selection
				leftFG = theme.Purple
				rightFG = theme.Cyan
				leftAttr = AttrBold
			}
			scr.FillRect(w.X, mlRow, w.Width, 1, theme.FG, mlBG, AttrNone)
			if w.Width >= 2 {
				leftW := scr.SetText(w.X+1, mlRow, w.Width-2, statusLeft, leftFG, mlBG, leftAttr)
				rightCols := stringDisplayWidth(statusRight)
				rightX := w.X + w.Width - 1 - rightCols
				if rightX > w.X+1+leftW+1 {
					scr.SetText(rightX, mlRow, rightCols, statusRight, rightFG, mlBG, AttrNone)
				}
			}
		}
		return 0, 0, false
	}

	if buf != nil && buf.VideoView != nil {
		if vh > 0 && w.Width > 0 {
			vidName := filepath.Base(buf.VideoView.Path)
			if buf.VideoView.Path == "" {
				vidName = buf.Name()
			}
			label := fmt.Sprintf("[Video: %s]", vidName)
			scr.SetText(w.X, w.Y, w.Width, label, theme.Comment, baseBG, AttrNone)
			if cfg.videos != nil {
				*cfg.videos = append(*cfg.videos, VideoPlacement{
					Path:    buf.VideoView.Path,
					CellX:   w.X,
					CellY:   w.Y,
					CellW:   w.Width,
					CellH:   vh,
					ClipX:   w.X,
					ClipY:   w.Y,
					ClipW:   w.Width,
					ClipH:   vh,
					IsFloat: false,
				})
			}
		}
		if showML {
			mlRow := w.Y + w.Height - 1
			mlBG := theme.Chrome
			leftFG := theme.Comment
			rightFG := theme.Comment
			leftAttr := AttrNone
			if isActive {
				mlBG = theme.Selection
				leftFG = theme.Purple
				rightFG = theme.Cyan
				leftAttr = AttrBold
			}
			scr.FillRect(w.X, mlRow, w.Width, 1, theme.FG, mlBG, AttrNone)
			if w.Width >= 2 {
				leftW := scr.SetText(w.X+1, mlRow, w.Width-2, statusLeft, leftFG, mlBG, leftAttr)
				rightCols := stringDisplayWidth(statusRight)
				rightX := w.X + w.Width - 1 - rightCols
				if rightX > w.X+1+leftW+1 {
					scr.SetText(rightX, mlRow, rightCols, statusRight, rightFG, mlBG, AttrNone)
				}
			}
		}
		return 0, 0, false
	}

	var selStart, selEnd int
	var hasSel bool
	var curLine int
	totalLines := 0
	if buf != nil {
		if isActive {
			selStart, selEnd, hasSel = buf.Region()
		}
		curLine = buf.OffsetToLine(w.Point)
		totalLines = buf.LineCount()
	}

	emitInlineImage := func(lineIdx int, rowStart int) int {
		if buf == nil || !buf.InlineImagesEnabled {
			return 0
		}
		img, ok := buf.InlineImageAt(lineIdx)
		if !ok {
			return 0
		}
		imgRows := img.effectiveRows()
		if rowStart < vh && textW > 0 {
			if cfg.images != nil {
				*cfg.images = append(*cfg.images, ImagePlacement{
					Path:     img.Path,
					CellX:    textX,
					CellY:    w.Y + rowStart,
					CellW:    textW,
					CellH:    imgRows,
					Zoom:     1.0,
					ClipX:    textX,
					ClipY:    w.Y,
					ClipW:    textW,
					ClipH:    vh,
					IsInline: true,
				})
			}
			label := fmt.Sprintf("[img: %s]", filepath.Base(img.Path))
			scr.SetText(textX, w.Y+rowStart, textW, label, theme.Comment, baseBG, AttrNone)
		}
		return imgRows
	}

	if buf.hasMathOverlays() {
		cw := cfg.cellPixelW
		if cw <= 0 {
			cw = w.cellPixelW()
		}
		ch := cfg.cellPixelH
		if ch <= 0 {
			ch = w.cellPixelH()
		}
		ctx := mathRenderCtx{
			point:         w.Point,
			isActive:      isActive,
			revealAtPoint: cfg.mathRevealAtPoint || w.MathRevealAtPoint,
			cellPixelW:    cw,
			cellPixelH:    ch,
		}
		topLine := normalizeMathScrollTop(buf, max(0, w.ScrollTop), ctx)
		row := 0
		lineIdx := topLine
		tabW := w.tabWidth()
		for row < vh {
			if lineIdx < 0 || lineIdx >= totalLines {
				row++
				lineIdx++
				continue
			}
			lineStart, lineEnd := buf.LineBounds(lineIdx)
			maxR := vh - row
			startSub := 0
			if lineIdx == topLine && w.ScrollSubRow > 0 {
				startSub = w.ScrollSubRow
				maxR += startSub
			}
			segs, st := buildLineVisualSegments(buf, lineIdx, textW, tabW, w.WordWrap, w.TruncateLines, maxR, ctx)
			if len(segs) == 0 {
				row += emitInlineImage(lineIdx, row)
				lineIdx++
				continue
			}
			if startSub >= len(segs) {
				startSub = max(0, len(segs)-1)
			}
			lastBlockStart := -1
			for sIdx := startSub; sIdx < len(segs) && row < vh; sIdx++ {
				seg := segs[sIdx]
				scrRow := w.Y + row
				if gw > 0 && sIdx == 0 && showGutterLineNumber(buf, lineIdx, totalLines, lineStart, lineEnd) {
					drawGutterNumber(scr, w.X, scrRow, gw, lineIdx, lineIdx == curLine && isActive, theme, baseBG)
				}
				if seg.isBlock {
					blk := seg.blockOverlay
					if textW > 0 {
						if hasSel && selStart < blk.End && selEnd > blk.Start {
							scr.FillRect(textX, scrRow, textW, 1, theme.FG, theme.Selection, AttrNone)
						}
						if blk.Start != lastBlockStart && cfg.images != nil {
							lastBlockStart = blk.Start
							*cfg.images = append(*cfg.images, ImagePlacement{
								Path:     blk.Path,
								CellX:    textX,
								CellY:    scrRow - seg.blockSubRow,
								CellW:    textW,
								CellH:    seg.blockRows,
								Zoom:     1.0,
								ClipX:    textX,
								ClipY:    w.Y,
								ClipW:    textW,
								ClipH:    vh,
								IsInline: true,
								PixelW:   blk.ImgW,
								PixelH:   blk.ImgH,
								OffsetY:  blk.OffsetY,
								Baseline: blk.Baseline,
								Centered: true,
								ExactFit: true,
							})
						}
					}
					if isActive && !cursorVisible && curLine >= lineIdx && curLine <= seg.blockEndLine {
						hasLaterText := false
						for j := sIdx + 1; j < len(segs); j++ {
							if !segs[j].isBlock {
								hasLaterText = true
								break
							}
						}
						if (w.Point <= blk.End || (lineIdx == curLine && !hasLaterText)) && !(w.Point == blk.End && hasLaterText) {
							cursorX, cursorY, cursorVisible = textX, scrRow, true
						}
					}
					row++
					continue
				}
				isLastSeg := (sIdx == len(segs)-1) && (lineStart+seg.endByte >= lineEnd)
				scrollLeft := 0
				if w.TruncateLines {
					scrollLeft = w.ScrollLeft
				}
				if textW > 0 {
					renderLineSlice(
						scr, buf, lineIdx, lineStart, lineEnd, seg.startByte, seg.endByte, seg.startRuneCol,
						scrRow, textX, textW, w.Y, vh, scrollLeft, tabW,
						isActive, hasSel, selStart, selEnd, isLastSeg, baseBG, cfg, st.inlines, ctx,
					)
				}
				if isActive && lineIdx == curLine && !cursorVisible {
					relPoint := w.Point - lineStart
					inSeg := (relPoint >= seg.startByte && relPoint < seg.endByte) ||
						((sIdx == len(segs)-1 || segs[sIdx+1].isBlock) && relPoint >= seg.startByte && relPoint <= seg.endByte)
					if inSeg {
						visCol := visualColWithMath(buf, lineIdx, lineStart+seg.startByte, clampOffset(w.Point, lineStart+seg.endByte), tabW, st.inlines, ctx)
						cx := textX + (visCol - scrollLeft)
						if cx < textX {
							cx = textX
						}
						if cx >= w.X+w.Width {
							cx = w.X + w.Width - 1
						}
						cursorX, cursorY, cursorVisible = cx, scrRow, true
					}
				}
				row++
			}
			row += emitInlineImage(lineIdx, row)
			lineIdx++
		}
	} else if w.TruncateLines {
		row := 0
		lineIdx := w.ScrollTop
		curRow := -1
		for row < vh {
			scrRow := w.Y + row
			if buf == nil || lineIdx < 0 || lineIdx >= totalLines {
				row++
				lineIdx++
				continue
			}
			if lineIdx == curLine {
				curRow = row
			}
			lineStart, lineEnd := buf.LineBounds(lineIdx)
			if gw > 0 && showGutterLineNumber(buf, lineIdx, totalLines, lineStart, lineEnd) {
				drawGutterNumber(scr, w.X, scrRow, gw, lineIdx, lineIdx == curLine && isActive, theme, baseBG)
			}
			if textW > 0 {
				renderLineSlice(
					scr, buf, lineIdx, lineStart, lineEnd, 0, lineEnd-lineStart, 0,
					scrRow, textX, textW, w.Y, vh, w.ScrollLeft, w.tabWidth(),
					isActive, hasSel, selStart, selEnd, true, baseBG, cfg, nil, mathRenderCtx{},
				)
			}
			row++
			row += emitInlineImage(lineIdx, row)
			lineIdx++
		}
		if buf != nil && vh > 0 && isActive && curRow >= 0 && curRow < vh {
			visCol := visualColAt(buf, curLine, w.Point, w.tabWidth())
			cx := textX + (visCol - w.ScrollLeft)
			if cx < textX {
				cx = textX
			}
			if cx >= w.X+w.Width {
				cx = w.X + w.Width - 1
			}
			cursorX, cursorY, cursorVisible = cx, w.Y+curRow, true
		}
	} else {
		// Soft-wrapped rendering.
		row := 0
		lineIdx := w.ScrollTop
		tabW := w.tabWidth()
		for row < vh {
			scrRow := w.Y + row
			if buf == nil || lineIdx < 0 || lineIdx >= totalLines {
				row++
				lineIdx++
				continue
			}
			lineStart, lineEnd := buf.LineBounds(lineIdx)
			maxR := vh - row
			startSub := 0
			if lineIdx == w.ScrollTop && w.ScrollSubRow > 0 {
				startSub = w.ScrollSubRow
				maxR += startSub
			}
			segs := computeWrapSegments(buf, lineIdx, textW, tabW, w.WordWrap, maxR)
			if startSub >= len(segs) {
				startSub = max(0, len(segs)-1)
			}
			relPoint := w.Point - lineStart
			for sIdx := startSub; sIdx < len(segs); sIdx++ {
				seg := segs[sIdx]
				if row >= vh {
					break
				}
				scrRow = w.Y + row
				if gw > 0 && sIdx == 0 && showGutterLineNumber(buf, lineIdx, totalLines, lineStart, lineEnd) {
					drawGutterNumber(scr, w.X, scrRow, gw, lineIdx, lineIdx == curLine && isActive, theme, baseBG)
				}
				isLastSeg := (sIdx == len(segs)-1) && (lineStart+seg.endByte >= lineEnd)
				if textW > 0 {
					renderLineSlice(
						scr, buf, lineIdx, lineStart, lineEnd, seg.startByte, seg.endByte, seg.startRuneCol,
						scrRow, textX, textW, w.Y, vh, 0, tabW,
						isActive, hasSel, selStart, selEnd, isLastSeg, baseBG, cfg, nil, mathRenderCtx{},
					)
				}
				if isActive && lineIdx == curLine && !cursorVisible {
					inSeg := (relPoint >= seg.startByte && relPoint < seg.endByte) ||
						(sIdx == len(segs)-1 && relPoint >= seg.startByte)
					if inSeg {
						visCol := visualColInSubSlice(buf, lineStart+seg.startByte, clampOffset(w.Point, lineStart+seg.endByte), tabW)
						cx := textX + visCol
						if cx >= w.X+w.Width {
							cx = w.X + w.Width - 1
						}
						cursorX, cursorY, cursorVisible = cx, scrRow, true
					}
				}
				row++
			}
			row += emitInlineImage(lineIdx, row)
			lineIdx++
		}
	}

	// Render window mode-line on bottom row of w when enabled.
	if showML {
		mlRow := w.Y + w.Height - 1
		mlBG := theme.Chrome
		leftFG := theme.Comment
		rightFG := theme.Comment
		leftAttr := AttrNone
		if isActive {
			mlBG = theme.Selection
			leftFG = theme.Purple
			rightFG = theme.Cyan
			leftAttr = AttrBold
		}
		scr.FillRect(w.X, mlRow, w.Width, 1, theme.FG, mlBG, AttrNone)
		if w.Width >= 2 {
			leftW := scr.SetText(w.X+1, mlRow, w.Width-2, statusLeft, leftFG, mlBG, leftAttr)
			rightCols := stringDisplayWidth(statusRight)
			rightX := w.X + w.Width - 1 - rightCols
			if rightX > w.X+1+leftW+1 {
				scr.SetText(rightX, mlRow, rightCols, statusRight, rightFG, mlBG, AttrNone)
			}
		}
	}

	return cursorX, cursorY, cursorVisible
}

func visualColInSubSlice(buf *Buffer, startOff, endOff, tabW int) int {
	if endOff <= startOff {
		return 0
	}
	visCol := 0
	raw := buf.ReadBytes(startOff, endOff-startOff, nil)
	for len(raw) > 0 {
		r, sz := utf8.DecodeRune(raw)
		if sz <= 0 {
			sz = 1
		}
		switch {
		case r == '\t':
			visCol += tabW - (visCol % tabW)
		case r < 0x20 || r == 0x7f:
			visCol += 2
		default:
			visCol += RuneWidth(r)
		}
		raw = raw[sz:]
	}
	return visCol
}

func showGutterLineNumber(buf *Buffer, lineIdx, totalLines, lineStart, lineEnd int) bool {
	if buf == nil || lineIdx < 0 || lineIdx >= totalLines {
		return false
	}
	if lineIdx == totalLines-1 && totalLines > 1 && lineStart == lineEnd {
		return false
	}
	return true
}

func drawGutterNumber(scr *Screen, x, row, gw, lineIdx int, isCur bool, theme Theme, baseBG Color) {
	numStr := strconv.Itoa(lineIdx + 1)
	numFG := theme.Comment
	if isCur {
		numFG = theme.Purple
	}
	pad := gw - 2 - len(numStr)
	if pad < 0 {
		pad = 0
	}
	scr.SetText(x+pad, row, gw-1-pad, numStr, numFG, baseBG, AttrNone)
}

func renderLineSlice(
	scr *Screen,
	buf *Buffer,
	lineIdx, lineStart, lineEnd int,
	segStartRel, segEndRel, startRuneCol int,
	row, textX, textW, winY, winVH, scrollLeft, tabW int,
	isActive bool,
	hasSel bool, selStart, selEnd int,
	isLastSeg bool,
	baseBG Color,
	cfg *renderConfig,
	inlines []MathOverlay,
	ctx mathRenderCtx,
) {
	theme := cfg.theme
	lineLen := lineEnd - lineStart

	var ansiSpans []Span
	if allANSI := buf.ANSIStyles(); lineIdx >= 0 && lineIdx < len(allANSI) {
		ansiSpans = allANSI[lineIdx]
	}

	var hlSpans []Span
	maxHL := cfg.maxHLBytes
	if maxHL <= 0 {
		maxHL = DefaultMaxHighlightLineBytes
	}
	if lineLen > 0 && lineLen <= maxHL {
		if cfg.highlightBuf != nil {
			hlSpans = cfg.highlightBuf(buf, lineIdx, buf.ReadAt(lineStart, lineLen))
		} else if cfg.highlight != nil {
			hlSpans = cfg.highlight(lineIdx, buf.ReadAt(lineStart, lineLen))
		}
	}

	var parenSpans []Span
	if isActive && cfg.parenSpans != nil {
		parenSpans = cfg.parenSpans[lineIdx]
	}

	var searchSpans []Span
	if cfg.searchSpans != nil {
		searchSpans = cfg.searchSpans[lineIdx]
	}

	var lineOverlays map[int]OverlayCell
	if cfg.overlayByLine != nil {
		lineOverlays = cfg.overlayByLine[lineIdx]
	}

	visCol := 0
	maxVisCol := scrollLeft + textW
	byteOff := segStartRel
	runeCol := startRuneCol
	ansiIdx, hlIdx, parenIdx, searchIdx := 0, 0, 0, 0

	resolveStyle := func(relByte int) (Color, Color, Attr) {
		fg, bg, attr := theme.FG, baseBG, AttrNone

		for ansiIdx < len(ansiSpans) && ansiSpans[ansiIdx].End <= relByte {
			ansiIdx++
		}
		if ansiIdx < len(ansiSpans) && ansiSpans[ansiIdx].Start <= relByte && relByte < ansiSpans[ansiIdx].End {
			sp := ansiSpans[ansiIdx]
			if sp.FG.Set {
				fg = sp.FG
			}
			if sp.BG.Set && !sp.BG.Transparent {
				bg = sp.BG
			}
			attr |= sp.Attr
		}

		for hlIdx < len(hlSpans) && hlSpans[hlIdx].End <= relByte {
			hlIdx++
		}
		if hlIdx < len(hlSpans) && hlSpans[hlIdx].Start <= relByte && relByte < hlSpans[hlIdx].End {
			sp := hlSpans[hlIdx]
			if sp.FG.Set {
				fg = sp.FG
			}
			if sp.BG.Set && !sp.BG.Transparent {
				bg = sp.BG
			}
			attr = sp.Attr
		}

		for parenIdx < len(parenSpans) && parenSpans[parenIdx].End <= relByte {
			parenIdx++
		}
		if parenIdx < len(parenSpans) && parenSpans[parenIdx].Start <= relByte && relByte < parenSpans[parenIdx].End {
			sp := parenSpans[parenIdx]
			if !sp.FG.Set && !sp.BG.Set {
				fg = theme.BG
				bg = theme.Cyan
				attr = AttrBold
			} else {
				if sp.FG.Set {
					fg = sp.FG
				}
				if sp.BG.Set && !sp.BG.Transparent {
					bg = sp.BG
				}
				if sp.Attr != AttrNone {
					attr = sp.Attr
				}
			}
		}

		if hasSel {
			absOff := lineStart + relByte
			if absOff >= selStart && absOff < selEnd {
				bg = theme.Selection
			}
		}

		for searchIdx < len(searchSpans) && searchSpans[searchIdx].End <= relByte {
			searchIdx++
		}
		if searchIdx < len(searchSpans) && searchSpans[searchIdx].Start <= relByte && relByte < searchSpans[searchIdx].End {
			sp := searchSpans[searchIdx]
			if !sp.FG.Set && !sp.BG.Set {
				fg = theme.BG
				bg = theme.Yellow
				attr = AttrBold
			} else {
				if sp.FG.Set {
					fg = sp.FG
				}
				if sp.BG.Set {
					bg = sp.BG
				}
				if sp.Attr != AttrNone {
					attr = sp.Attr
				}
			}
		}

		return fg, bg, attr
	}

	resolveOverlay := func(rc int) (OverlayCell, bool) {
		if lineOverlays == nil {
			return OverlayCell{}, false
		}
		ov, ok := lineOverlays[rc]
		if !ok {
			return OverlayCell{}, false
		}
		if !ov.FG.Set {
			ov.FG = theme.Chrome
		}
		if !ov.BG.Set {
			ov.BG = theme.Red
		}
		if ov.Attr == AttrNone {
			ov.Attr = AttrBold
		}
		return ov, true
	}

	emitGlyph := func(r rune, relByte int) bool {
		rc := runeCol
		runeCol++

		ov, hasOv := resolveOverlay(rc)
		fg, bg, attr := resolveStyle(relByte)

		if r == '\t' {
			spaces := tabW - (visCol % tabW)
			for i := 0; i < spaces; i++ {
				if visCol >= maxVisCol {
					return false
				}
				if visCol >= scrollLeft {
					cell := Cell{Rune: ' ', FG: fg, BG: bg, Attr: attr}
					if hasOv && i == 0 {
						cell = Cell{Rune: ov.Rune, FG: ov.FG, BG: ov.BG, Attr: ov.Attr}
					}
					scr.SetCell(textX+(visCol-scrollLeft), row, cell)
				}
				visCol++
			}
			return visCol < maxVisCol
		}
		if r < 0x20 || r == 0x7f {
			glyphs := [2]rune{'^', rune('@' + (r & 0x1f))}
			if r == 0x7f {
				glyphs[1] = '?'
			}
			for i, g := range glyphs {
				if visCol >= maxVisCol {
					return false
				}
				if visCol >= scrollLeft {
					cell := Cell{Rune: g, FG: theme.Comment, BG: bg, Attr: attr}
					if hasOv && i == 0 {
						cell = Cell{Rune: ov.Rune, FG: ov.FG, BG: ov.BG, Attr: ov.Attr}
					}
					scr.SetCell(textX+(visCol-scrollLeft), row, cell)
				}
				visCol++
			}
			return visCol < maxVisCol
		}

		rw := RuneWidth(r)
		if rw == 0 {
			return true
		}
		if visCol+rw <= scrollLeft {
			visCol += rw
			return true
		}
		if visCol >= maxVisCol {
			return false
		}
		if hasOv {
			ovW := RuneWidth(ov.Rune)
			if ovW < 1 {
				ovW = 1
			}
			if visCol >= scrollLeft {
				scr.SetCell(textX+(visCol-scrollLeft), row, Cell{Rune: ov.Rune, FG: ov.FG, BG: ov.BG, Attr: ov.Attr})
				if rw == 2 && ovW == 1 && visCol+1 < maxVisCol {
					scr.SetCell(textX+(visCol+1-scrollLeft), row, Cell{Rune: ' ', FG: ov.FG, BG: ov.BG, Attr: ov.Attr})
				}
			}
			visCol += rw
			return visCol < maxVisCol
		}
		if rw == 2 {
			if visCol < scrollLeft {
				scr.SetCell(textX, row, Cell{Rune: ' ', FG: fg, BG: bg, Attr: attr})
				visCol += 2
				return visCol < maxVisCol
			}
			if visCol+2 > maxVisCol {
				scr.SetCell(textX+(visCol-scrollLeft), row, Cell{Rune: ' ', FG: fg, BG: bg, Attr: attr})
				visCol = maxVisCol
				return false
			}
		}
		scr.SetCell(textX+(visCol-scrollLeft), row, Cell{Rune: r, FG: fg, BG: bg, Attr: attr})
		visCol += rw
		return visCol < maxVisCol
	}

	streamRange := func(fromRel, toRel int) bool {
		if toRel <= fromRel || visCol >= maxVisCol {
			return visCol < maxVisCol
		}
		byteOff = fromRel
		var tail [utf8.UTFMax]byte
		tailLen := 0
		tailStartByte := fromRel
		ok := true

		buf.ForEachChunk(lineStart+fromRel, lineStart+toRel, func(chunk []byte) bool {
			if tailLen > 0 {
				for len(chunk) > 0 && tailLen < utf8.UTFMax {
					tail[tailLen] = chunk[0]
					tailLen++
					byteOff++
					chunk = chunk[1:]
					if utf8.FullRune(tail[:tailLen]) {
						r, sz := utf8.DecodeRune(tail[:tailLen])
						if !emitGlyph(r, tailStartByte) {
							ok = false
							return false
						}
						rem := tailLen - sz
						tailStartByte += sz
						if rem > 0 {
							copy(tail[:], tail[sz:tailLen])
						}
						tailLen = rem
						if tailLen == 0 {
							break
						}
					}
				}
			}
			for len(chunk) > 0 {
				if chunk[0] < utf8.RuneSelf {
					r := rune(chunk[0])
					if !emitGlyph(r, byteOff) {
						ok = false
						return false
					}
					byteOff++
					chunk = chunk[1:]
					continue
				}
				if !utf8.FullRune(chunk) {
					tailStartByte = byteOff
					tailLen = copy(tail[:], chunk)
					byteOff += tailLen
					break
				}
				r, sz := utf8.DecodeRune(chunk)
				if !emitGlyph(r, byteOff) {
					ok = false
					return false
				}
				byteOff += sz
				chunk = chunk[sz:]
			}
			return visCol < maxVisCol
		})
		return ok && visCol < maxVisCol
	}

	emitConcealedOverlay := func(ov MathOverlay, ovStartRel, ovEndRel int) bool {
		cols := ov.concealCols(ctx.cellW(), ctx.cellH())
		visStart := visCol
		ovSelected := hasSel && selStart < ov.End && selEnd > ov.Start
		bg := baseBG
		if ovSelected {
			bg = theme.Selection
		}
		for searchIdx < len(searchSpans) && searchSpans[searchIdx].End <= ovStartRel {
			searchIdx++
		}
		if searchIdx < len(searchSpans) && searchSpans[searchIdx].Start < ovEndRel && searchSpans[searchIdx].End > ovStartRel {
			sp := searchSpans[searchIdx]
			if sp.BG.Set {
				bg = sp.BG
			} else {
				bg = theme.Yellow
			}
		}

		if cfg.images != nil && visStart+cols > scrollLeft && visStart < maxVisCol {
			*cfg.images = append(*cfg.images, ImagePlacement{
				Path:     ov.Path,
				CellX:    textX + (visStart - scrollLeft),
				CellY:    row,
				CellW:    cols,
				CellH:    1,
				Zoom:     1.0,
				ClipX:    textX,
				ClipY:    winY,
				ClipW:    textW,
				ClipH:    winVH,
				IsInline: true,
				PixelW:   ov.ImgW,
				PixelH:   ov.ImgH,
				OffsetY:  ov.OffsetY,
				Baseline: ov.Baseline,
				Centered: false,
				ExactFit: true,
			})
		}

		ovCell, hasOv := resolveOverlay(runeCol)
		for i := 0; i < cols; i++ {
			if visCol >= maxVisCol {
				runeCol += runeCountBetween(buf, ov.Start, ov.End)
				return false
			}
			if visCol >= scrollLeft {
				cell := Cell{Rune: ' ', FG: theme.FG, BG: bg, Attr: AttrNone}
				if hasOv && i == 0 {
					cell = Cell{Rune: ovCell.Rune, FG: ovCell.FG, BG: ovCell.BG, Attr: ovCell.Attr}
				}
				scr.SetCell(textX+(visCol-scrollLeft), row, cell)
			}
			visCol++
		}
		runeCol += runeCountBetween(buf, ov.Start, ov.End)
		return visCol < maxVisCol
	}

	curRel := segStartRel
	for _, ov := range inlines {
		ovStartRel := ov.Start - lineStart
		ovEndRel := ov.End - lineStart
		if ovEndRel <= curRel {
			continue
		}
		if ovStartRel >= segEndRel {
			break
		}
		if ovStartRel < curRel {
			ovStartRel = curRel
		}
		if ovEndRel > segEndRel {
			ovEndRel = segEndRel
		}
		if !streamRange(curRel, ovStartRel) {
			curRel = segEndRel
			break
		}
		if !emitConcealedOverlay(ov, ovStartRel, ovEndRel) {
			curRel = ovEndRel
			break
		}
		curRel = ovEndRel
	}
	if curRel < segEndRel && visCol < maxVisCol {
		streamRange(curRel, segEndRel)
	}

	// Handle EOL selection highlight (when selection crosses '\n') or EOL overlay (e.g. empty line).
	if isLastSeg && visCol >= scrollLeft && visCol < maxVisCol {
		if ov, ok := resolveOverlay(runeCol); ok {
			scr.SetCell(textX+(visCol-scrollLeft), row, Cell{Rune: ov.Rune, FG: ov.FG, BG: ov.BG, Attr: ov.Attr})
		} else if hasSel && lineEnd >= selStart && lineEnd < selEnd {
			scr.SetCell(textX+(visCol-scrollLeft), row, Cell{Rune: ' ', FG: theme.FG, BG: theme.Selection, Attr: AttrNone})
		}
	}
}

// --- Session multi-window split tree methods ---

func (s *Session) initWindowTree(initial *Buffer) {
	cw, ch := s.CellPixelSize()
	win := &Window{
		ID:                1,
		Buffer:            initial,
		Point:             0,
		ShowLineNumbers:   s.ShowLineNumbers,
		TruncateLines:     s.TruncateLines,
		WordWrap:          s.WordWrap,
		TabWidth:          s.TabWidth,
		CellPixelW:        cw,
		CellPixelH:        ch,
		MathRevealAtPoint: s.MathRevealAtPoint,
	}
	if initial != nil {
		win.Point = initial.Point()
	}
	node := &windowNode{win: win}
	s.winRoot = node
	s.activeWinNode = node
	s.nextWinID = 2
	s.layoutWindows()
}

func (s *Session) layoutWindows() {
	if s.winRoot == nil {
		return
	}
	w, h := s.frame.Width, s.frame.Height
	echoRows := s.echoAreaRows()
	if echoRows > 0 && h > echoRows {
		h -= echoRows
	}
	s.dividers = s.dividers[:0]
	s.winRoot.layout(0, 0, w, h, &s.dividers)
	s.layoutFloatWindow()
}

func (s *Session) syncActiveToWindow() {
	if s.floatWin != nil {
		if s.floatWin.Buffer != nil {
			s.floatWin.Point = s.floatWin.Buffer.Point()
		}
		return
	}
	if s.activeWinNode == nil || s.activeWinNode.win == nil {
		return
	}
	w := s.activeWinNode.win
	if w.Buffer != nil {
		w.Point = w.Buffer.Point()
	}
}

func (s *Session) syncWindowToActive() {
	w := s.ActiveWindow()
	if w == nil {
		return
	}
	if w.Buffer != nil {
		w.Point = clampOffset(w.Point, w.Buffer.Len())
		w.Buffer.SetPoint(w.Point)
		for i, b := range s.buffers {
			if b == w.Buffer {
				s.activeIdx = i
				break
			}
		}
	}
	s.frame.ScrollLine = w.ScrollTop
	s.frame.ScrollCol = w.ScrollLeft
	s.frame.ShowLineNumbers = w.ShowLineNumbers
	s.frame.TabWidth = w.tabWidth()
	cw, ch := s.CellPixelSize()
	w.CellPixelW = cw
	w.CellPixelH = ch
	w.MathRevealAtPoint = s.MathRevealAtPoint
}

func (s *Session) syncDisplayFlags() {
	cw, ch := s.CellPixelSize()
	s.frame.CellPixelW = cw
	s.frame.CellPixelH = ch
	s.frame.MathRevealAtPoint = s.MathRevealAtPoint
	for _, win := range s.Windows() {
		win.CellPixelW = cw
		win.CellPixelH = ch
		win.MathRevealAtPoint = s.MathRevealAtPoint
	}
	if s.floatWin != nil {
		s.floatWin.CellPixelW = cw
		s.floatWin.CellPixelH = ch
		s.floatWin.MathRevealAtPoint = s.MathRevealAtPoint
	}
	if s.activeWinNode == nil || s.activeWinNode.win == nil {
		return
	}
	w := s.activeWinNode.win
	if s.ShowLineNumbers != s.syncedShowLineNumbers {
		w.ShowLineNumbers = s.ShowLineNumbers
		s.frame.ShowLineNumbers = s.ShowLineNumbers
		s.syncedShowLineNumbers = s.ShowLineNumbers
	}
	if s.TruncateLines != s.syncedTruncateLines {
		w.TruncateLines = s.TruncateLines
		s.syncedTruncateLines = s.TruncateLines
	}
	if s.WordWrap != s.syncedWordWrap {
		w.WordWrap = s.WordWrap
		s.syncedWordWrap = s.WordWrap
	}
	if s.TabWidth != s.syncedTabWidth {
		if s.TabWidth > 0 {
			w.TabWidth = s.TabWidth
			s.frame.TabWidth = s.TabWidth
		}
		s.syncedTabWidth = s.TabWidth
	}
}

// Windows returns all leaf windows in visual left-to-right, top-to-bottom order.
func (s *Session) Windows() []*Window {
	if s.winRoot == nil {
		return nil
	}
	return s.winRoot.collectWindows(nil)
}

// ActiveWindow returns the currently focused Window (floating window if open, else active tiled leaf).
func (s *Session) ActiveWindow() *Window {
	if s.floatWin != nil {
		return s.floatWin
	}
	if s.activeWinNode == nil {
		return nil
	}
	return s.activeWinNode.win
}

// SetActiveWindow focuses target if it is the active floating window or belongs to the tiled tree.
func (s *Session) SetActiveWindow(target *Window) bool {
	if target == nil {
		return false
	}
	if s.floatWin != nil && target == s.floatWin {
		return true
	}
	if s.winRoot == nil {
		return false
	}
	node := s.winRoot.findNode(target)
	if node == nil {
		return false
	}
	if s.floatWin != nil {
		s.CloseFloatBuffer()
	}
	if node == s.activeWinNode {
		return true
	}
	s.syncActiveToWindow()
	s.activeWinNode = node
	s.syncWindowToActive()
	return true
}

func (s *Session) splitActiveWindow(dir splitDir) *Window {
	if s.activeWinNode == nil || s.activeWinNode.win == nil {
		return nil
	}
	s.syncActiveToWindow()
	cur := s.activeWinNode.win
	newWin := &Window{
		ID:                s.nextWinID,
		Buffer:            cur.Buffer,
		Point:             cur.Point,
		ScrollTop:         cur.ScrollTop,
		ScrollSubRow:      cur.ScrollSubRow,
		ScrollLeft:        cur.ScrollLeft,
		ShowLineNumbers:   cur.ShowLineNumbers,
		TruncateLines:     cur.TruncateLines,
		WordWrap:          cur.WordWrap,
		TabWidth:          cur.TabWidth,
		CellPixelW:        cur.CellPixelW,
		CellPixelH:        cur.CellPixelH,
		MathRevealAtPoint: cur.MathRevealAtPoint,
	}
	s.nextWinID++

	oldNode := s.activeWinNode
	newLeaf := &windowNode{win: newWin}
	parent := oldNode.parent
	split := &windowNode{
		dir:    dir,
		ratio:  0.5,
		left:   oldNode,
		right:  newLeaf,
		parent: parent,
	}
	oldNode.parent = split
	newLeaf.parent = split
	if parent == nil {
		s.winRoot = split
	} else if parent.left == oldNode {
		parent.left = split
	} else {
		parent.right = split
	}
	s.layoutWindows()
	cur.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
	newWin.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
	s.frame.ScrollLine = cur.ScrollTop
	s.frame.ScrollCol = cur.ScrollLeft
	return newWin
}

// SplitWindowBelow splits the active window vertically into top and bottom panes (C-x 2)
// and returns the newly created lower Window.
func (s *Session) SplitWindowBelow() *Window {
	return s.splitActiveWindow(splitVertical)
}

// SplitWindowRight splits the active window horizontally into left and right panes (C-x 3)
// separated by a vertical '│' divider, and returns the newly created right Window.
func (s *Session) SplitWindowRight() *Window {
	return s.splitActiveWindow(splitHorizontal)
}

// OtherWindow cycles focus by delta windows (e.g. +1 for C-x o / C-x n, -1 for C-x p).
func (s *Session) OtherWindow(delta int) *Window {
	wins := s.Windows()
	if len(wins) <= 1 || delta == 0 {
		return s.ActiveWindow()
	}
	cur := s.ActiveWindow()
	idx := 0
	for i, w := range wins {
		if w == cur {
			idx = i
			break
		}
	}
	nextIdx := ((idx+delta)%len(wins) + len(wins)) % len(wins)
	s.SetActiveWindow(wins[nextIdx])
	return s.ActiveWindow()
}

// DeleteWindow closes the active floating window if open, or deletes the active tiled split (C-x 0).
// Refuses to delete the last remaining tiled window.
func (s *Session) DeleteWindow() bool {
	if s.floatWin != nil {
		return s.CloseFloatBuffer()
	}
	if s.winRoot == nil || s.winRoot.isLeaf() || s.activeWinNode == nil {
		return false
	}
	parent := s.activeWinNode.parent
	if parent == nil {
		return false
	}
	sibling := parent.left
	if sibling == s.activeWinNode {
		sibling = parent.right
	}
	grand := parent.parent
	sibling.parent = grand
	if grand == nil {
		s.winRoot = sibling
	} else if grand.left == parent {
		grand.left = sibling
	} else {
		grand.right = sibling
	}
	s.activeWinNode = sibling.firstLeaf()
	s.layoutWindows()
	s.syncWindowToActive()
	if w := s.ActiveWindow(); w != nil {
		w.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
		s.frame.ScrollLine = w.ScrollTop
		s.frame.ScrollCol = w.ScrollLeft
	}
	return true
}

// DeleteOtherWindows closes all windows except the currently active window (C-x 1).
func (s *Session) DeleteOtherWindows() {
	if s.floatWin != nil {
		s.CloseFloatBuffer()
	}
	if s.activeWinNode == nil {
		return
	}
	s.syncActiveToWindow()
	s.activeWinNode.parent = nil
	s.winRoot = s.activeWinNode
	s.layoutWindows()
	s.syncWindowToActive()
	if w := s.ActiveWindow(); w != nil {
		w.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
		s.frame.ScrollLine = w.ScrollTop
		s.frame.ScrollCol = w.ScrollLeft
	}
}

// SwapWindows swaps the buffer and viewport state between the active window and the next window (C-x /).
func (s *Session) SwapWindows() bool {
	wins := s.Windows()
	if len(wins) < 2 {
		return false
	}
	s.syncActiveToWindow()
	cur := s.ActiveWindow()
	idx := 0
	for i, w := range wins {
		if w == cur {
			idx = i
			break
		}
	}
	other := wins[(idx+1)%len(wins)]
	cur.Buffer, other.Buffer = other.Buffer, cur.Buffer
	cur.Point, other.Point = other.Point, cur.Point
	cur.ScrollTop, other.ScrollTop = other.ScrollTop, cur.ScrollTop
	cur.ScrollLeft, other.ScrollLeft = other.ScrollLeft, cur.ScrollLeft
	s.syncWindowToActive()
	cur.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
	other.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
	return true
}

// WindowAt returns the Window containing terminal cell (col, row), prioritizing an active floating window.
func (s *Session) WindowAt(col, row int) *Window {
	s.layoutWindows()
	if s.floatWin != nil && s.floatWinSpec != nil {
		x, y, w, h := ComputeFloatRect(s.frame.Width, s.frame.Height, s.floatWinSpec)
		if col >= x && col < x+w && row >= y && row < y+h {
			return s.floatWin
		}
	}
	for _, w := range s.Windows() {
		if col >= w.X && col < w.X+w.Width && row >= w.Y && row < w.Y+w.Height {
			return w
		}
	}
	return nil
}

// EnlargeWindow expands the active window by delta steps (adjusting its nearest split ratio,
// clamped to [0.15, 0.85]) and re-lays out all windows immediately.
func (s *Session) EnlargeWindow(delta int) bool {
	if delta == 0 {
		delta = 1
	}
	return s.resizeActiveWindow(delta)
}

// ShrinkWindow contracts the active window by delta steps (adjusting its nearest split ratio,
// clamped to [0.15, 0.85]) and re-lays out all windows immediately.
func (s *Session) ShrinkWindow(delta int) bool {
	if delta == 0 {
		delta = 1
	}
	return s.resizeActiveWindow(-delta)
}

func (s *Session) resizeActiveWindow(delta int) bool {
	if s.activeWinNode == nil || s.activeWinNode.parent == nil {
		return false
	}
	parent := s.activeWinNode.parent
	step := float64(delta) * 0.05
	if parent.left == s.activeWinNode {
		parent.ratio += step
	} else {
		parent.ratio -= step
	}
	if parent.ratio < 0.15 {
		parent.ratio = 0.15
	}
	if parent.ratio > 0.85 {
		parent.ratio = 0.85
	}
	s.layoutWindows()
	s.syncActiveToWindow()
	for _, w := range s.Windows() {
		w.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
	}
	if w := s.ActiveWindow(); w != nil {
		s.frame.ScrollLine = w.ScrollTop
		s.frame.ScrollCol = w.ScrollLeft
	}
	return true
}

// FormatWindowStatusLine builds the left and right mode-line text for window w.
func (s *Session) FormatWindowStatusLine(w *Window) (left, right string) {
	if w == s.ActiveWindow() && s.statusText != "" {
		return s.statusText, ""
	}
	if w == nil || w.Buffer == nil {
		return " [no buffer]", ""
	}
	buf := w.Buffer
	state := "-"
	if buf.ReadOnly() {
		state = "%"
	} else if buf.Dirty() {
		state = "*"
	}
	pt := w.Point
	if w == s.ActiveWindow() {
		pt = buf.Point()
	}
	pt = clampOffset(pt, buf.Len())
	line, col := buf.OffsetToLineCol(pt)
	totalLines := buf.LineCount()
	mode := buf.ModeName()
	if mode == "" {
		mode = s.modeName
	}
	if mode == "" {
		mode = "Text"
	}
	if s.LSPStatus != nil {
		if badge := s.LSPStatus(buf); badge != "" {
			mode += " " + badge
		}
	}
	if buf.OverwriteMode() {
		mode += " Ovwrt"
	}
	left = fmt.Sprintf(" %s %s  (%s)", state, buf.Name(), mode)
	right = fmt.Sprintf("L%d:%d  %dL ", line+1, col+1, totalLines)
	return left, right
}
