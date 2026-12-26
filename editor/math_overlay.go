package editor

import (
	"math"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Default cell pixel dimensions used by TUI/headless rendering when no GUI
// backend has supplied font metrics via Session.SetCellPixelSize.
const (
	DefaultCellPixelW = 9
	DefaultCellPixelH = 19
)

// MathOverlay represents a byte-range math formula preview on a Buffer.
// Active overlays visually conceal [Start, End) as an inline formula image on
// the same line or as a centered display block spanning rows.
type MathOverlay struct {
	ID       string
	Start    int
	End      int
	Path     string
	ImgW     int
	ImgH     int
	Inline   bool
	Centered bool
	Formula  string
	Dirty    bool
	Revealed bool
	OffsetY  int
	Baseline float64
}

func (ov MathOverlay) concealCols(cellPixelW, cellPixelH int) int {
	if cellPixelW <= 0 {
		cellPixelW = DefaultCellPixelW
	}
	if cellPixelH <= 0 {
		cellPixelH = DefaultCellPixelH
	}
	if ov.ImgW <= 0 {
		return 1
	}
	effectiveW := ov.ImgW
	if ov.Inline && !ov.Centered && ov.ImgH > cellPixelH {
		effectiveW = int(math.Ceil(float64(ov.ImgW) * float64(cellPixelH) / float64(ov.ImgH)))
		if effectiveW < 1 {
			effectiveW = 1
		}
	}
	cols := (effectiveW + cellPixelW - 1) / cellPixelW
	if cols < 1 {
		return 1
	}
	return cols
}

func (ov MathOverlay) concealRows(cellPixelH int) int {
	if cellPixelH <= 0 {
		cellPixelH = DefaultCellPixelH
	}
	if ov.ImgH <= 0 {
		return 1
	}
	rows := (ov.ImgH + cellPixelH - 1) / cellPixelH
	if rows < 1 {
		return 1
	}
	return rows
}

func (ov MathOverlay) isRevealed(point int, isActive, revealAtPoint bool) bool {
	if ov.Revealed || ov.Dirty || ov.Path == "" {
		return true
	}
	if isActive && revealAtPoint && point > ov.Start && point < ov.End {
		return true
	}
	return false
}

func (ov MathOverlay) isBlock(buf *Buffer) bool {
	if !ov.Inline || ov.Centered {
		return true
	}
	if buf != nil && ov.End > ov.Start {
		if buf.OffsetToLine(ov.Start) != buf.OffsetToLine(ov.End-1) {
			return true
		}
	}
	return false
}

func normalizeMathOverlay(ov MathOverlay, maxLen int) (MathOverlay, bool) {
	ov.Start = clampOffset(ov.Start, maxLen)
	ov.End = clampOffset(ov.End, maxLen)
	if ov.Start >= ov.End {
		return MathOverlay{}, false
	}
	return ov, true
}

// SetMathOverlays replaces all math overlays on the buffer with a sorted,
// non-overlapping copy of overlays.
func (b *Buffer) SetMathOverlays(overlays []MathOverlay) {
	if b == nil {
		return
	}
	if len(overlays) == 0 {
		b.mathOverlays = nil
		return
	}
	maxLen := b.Len()
	cleaned := make([]MathOverlay, 0, len(overlays))
	for _, ov := range overlays {
		if norm, ok := normalizeMathOverlay(ov, maxLen); ok {
			cleaned = append(cleaned, norm)
		}
	}
	if len(cleaned) == 0 {
		b.mathOverlays = nil
		return
	}
	sort.SliceStable(cleaned, func(i, j int) bool {
		if cleaned[i].Start != cleaned[j].Start {
			return cleaned[i].Start < cleaned[j].Start
		}
		return cleaned[i].End < cleaned[j].End
	})
	out := make([]MathOverlay, 0, len(cleaned))
	for _, ov := range cleaned {
		if len(out) > 0 && ov.Start < out[len(out)-1].End {
			if ov.Start == out[len(out)-1].Start {
				out[len(out)-1] = ov
			}
			continue
		}
		out = append(out, ov)
	}
	b.mathOverlays = out
}

// UpsertMathOverlay inserts or updates a math overlay, replacing any existing
// overlay with the same non-empty ID or overlapping [Start, End).
func (b *Buffer) UpsertMathOverlay(ov MathOverlay) {
	if b == nil {
		return
	}
	norm, ok := normalizeMathOverlay(ov, b.Len())
	if !ok {
		return
	}
	filtered := make([]MathOverlay, 0, len(b.mathOverlays)+1)
	inserted := false
	for _, cur := range b.mathOverlays {
		if norm.ID != "" && cur.ID == norm.ID {
			continue
		}
		if cur.Start < norm.End && norm.Start < cur.End {
			continue
		}
		if !inserted && norm.Start < cur.Start {
			filtered = append(filtered, norm)
			inserted = true
		}
		filtered = append(filtered, cur)
	}
	if !inserted {
		filtered = append(filtered, norm)
	}
	b.mathOverlays = filtered
}

// ClearMathOverlays removes all math overlays from the buffer.
func (b *Buffer) ClearMathOverlays() {
	if b == nil {
		return
	}
	b.mathOverlays = nil
}

// ClearMathOverlaysInRange removes all overlays overlapping [start, end)
// and returns the number of removed overlays.
func (b *Buffer) ClearMathOverlaysInRange(start, end int) int {
	if b == nil || len(b.mathOverlays) == 0 {
		return 0
	}
	if start > end {
		start, end = end, start
	}
	if start >= end {
		return 0
	}
	removed := 0
	kept := b.mathOverlays[:0]
	for _, ov := range b.mathOverlays {
		if ov.Start < end && start < ov.End {
			removed++
			continue
		}
		kept = append(kept, ov)
	}
	if len(kept) == 0 {
		b.mathOverlays = nil
	} else {
		b.mathOverlays = kept
	}
	return removed
}

// ClearMathOverlayAt removes the overlay containing byte offset ([Start, End)).
func (b *Buffer) ClearMathOverlayAt(offset int) bool {
	if b == nil || len(b.mathOverlays) == 0 {
		return false
	}
	idx := sort.Search(len(b.mathOverlays), func(i int) bool {
		return b.mathOverlays[i].End > offset
	})
	if idx >= len(b.mathOverlays) {
		return false
	}
	ov := b.mathOverlays[idx]
	if offset < ov.Start || offset >= ov.End {
		return false
	}
	b.mathOverlays = append(b.mathOverlays[:idx], b.mathOverlays[idx+1:]...)
	if len(b.mathOverlays) == 0 {
		b.mathOverlays = nil
	}
	return true
}

// MathOverlayAt returns the overlay covering byte offset ([Start, End)), if any.
func (b *Buffer) MathOverlayAt(offset int) (MathOverlay, bool) {
	if b == nil || len(b.mathOverlays) == 0 {
		return MathOverlay{}, false
	}
	idx := sort.Search(len(b.mathOverlays), func(i int) bool {
		return b.mathOverlays[i].End > offset
	})
	if idx < len(b.mathOverlays) {
		ov := b.mathOverlays[idx]
		if ov.Start <= offset && offset < ov.End {
			return ov, true
		}
	}
	return MathOverlay{}, false
}

// MathOverlays returns a copy of all math overlays attached to the buffer.
func (b *Buffer) MathOverlays() []MathOverlay {
	if b == nil || len(b.mathOverlays) == 0 {
		return nil
	}
	out := make([]MathOverlay, len(b.mathOverlays))
	copy(out, b.mathOverlays)
	return out
}

// SetMathOverlayRevealed sets the Revealed flag on the overlay containing offset.
func (b *Buffer) SetMathOverlayRevealed(offset int, revealed bool) bool {
	if b == nil || len(b.mathOverlays) == 0 {
		return false
	}
	idx := sort.Search(len(b.mathOverlays), func(i int) bool {
		return b.mathOverlays[i].End > offset
	})
	if idx < len(b.mathOverlays) && b.mathOverlays[idx].Start <= offset && offset < b.mathOverlays[idx].End {
		b.mathOverlays[idx].Revealed = revealed
		return true
	}
	return false
}

func (b *Buffer) shiftMathOverlaysForInsert(offset, length int) {
	if len(b.mathOverlays) == 0 || length <= 0 {
		return
	}
	for i := range b.mathOverlays {
		ov := &b.mathOverlays[i]
		if offset <= ov.Start {
			ov.Start += length
			ov.End += length
		} else if offset < ov.End {
			ov.End += length
			ov.Dirty = true
		}
	}
}

func (b *Buffer) shiftMathOverlaysForDelete(offset, length int) {
	if len(b.mathOverlays) == 0 || length <= 0 {
		return
	}
	delStart := offset
	delEnd := offset + length
	kept := b.mathOverlays[:0]
	for _, ov := range b.mathOverlays {
		if delEnd <= ov.Start {
			ov.Start -= length
			ov.End -= length
			kept = append(kept, ov)
			continue
		}
		if delStart >= ov.End {
			kept = append(kept, ov)
			continue
		}
		shiftPos := func(p int) int {
			if p >= delEnd {
				return p - length
			}
			if p > delStart {
				return delStart
			}
			return p
		}
		ns := shiftPos(ov.Start)
		ne := shiftPos(ov.End)
		if ns < ne {
			ov.Start = ns
			ov.End = ne
			ov.Dirty = true
			kept = append(kept, ov)
		}
	}
	if len(kept) == 0 {
		b.mathOverlays = nil
	} else {
		b.mathOverlays = kept
	}
}

func (b *Buffer) shiftInlineImagesForInsert(insertLine int, atLineStart bool, text string) {
	if len(b.InlineImages) == 0 || text == "" {
		return
	}
	nlCount := strings.Count(text, "\n")
	if nlCount == 0 {
		return
	}
	next := make(map[int]InlineImage, len(b.InlineImages))
	for ln, img := range b.InlineImages {
		if ln > insertLine || (ln == insertLine && atLineStart) {
			ln += nlCount
		}
		img.Line = ln
		next[ln] = img
	}
	b.InlineImages = next
}

func (b *Buffer) shiftInlineImagesForDelete(offset, length int, deleted string) {
	if len(b.InlineImages) == 0 || length <= 0 || deleted == "" {
		return
	}
	nlCount := strings.Count(deleted, "\n")
	if nlCount == 0 {
		return
	}
	startLine := b.OffsetToLine(offset)
	endLine := startLine + nlCount
	next := make(map[int]InlineImage, len(b.InlineImages))
	var endCandidate *InlineImage

	for ln, img := range b.InlineImages {
		switch {
		case ln < startLine:
			img.Line = ln
			next[ln] = img
		case ln > endLine:
			img.Line = ln - nlCount
			next[img.Line] = img
		case ln == startLine:
			ls, le := b.LineBounds(ln)
			if !(offset <= ls && offset+length > le) {
				img.Line = startLine
				next[startLine] = img
			}
		case ln == endLine:
			ls, _ := b.LineBounds(ln)
			if offset+length == ls {
				cp := img
				cp.Line = startLine
				endCandidate = &cp
			}
		}
	}
	if endCandidate != nil {
		if _, exists := next[startLine]; !exists {
			next[startLine] = *endCandidate
		}
	}
	b.InlineImages = next
}

// --- Visual layout & conceal helpers ---

type mathRenderCtx struct {
	point         int
	isActive      bool
	revealAtPoint bool
	cellPixelW    int
	cellPixelH    int
}

func (c mathRenderCtx) cellW() int {
	if c.cellPixelW > 0 {
		return c.cellPixelW
	}
	return DefaultCellPixelW
}

func (c mathRenderCtx) cellH() int {
	if c.cellPixelH > 0 {
		return c.cellPixelH
	}
	return DefaultCellPixelH
}

type lineVisualSegment struct {
	startByte    int // relative to line start
	endByte      int // relative to line start
	startRuneCol int // 0-based rune column at startByte
	isBlock      bool
	blockOverlay MathOverlay
	blockSubRow  int
	blockRows    int
	blockEndLine int
}

type lineMathState struct {
	absorbed       bool
	blockStartLine int
	minStartRel    int
	blocks         []MathOverlay
	inlines        []MathOverlay
}

func (b *Buffer) hasMathOverlays() bool {
	return b != nil && len(b.mathOverlays) > 0
}

func (b *Buffer) isLineWhitespaceRange(startOff, endOff int) bool {
	if endOff <= startOff {
		return true
	}
	allWS := true
	b.ForEachChunk(startOff, endOff, func(chunk []byte) bool {
		for _, ch := range chunk {
			if ch == ' ' || ch == '\t' || ch == '\r' {
				continue
			}
			if ch < utf8.RuneSelf {
				allWS = false
				return false
			}
			// Non-ASCII: decode with ReadAt below for correctness.
			allWS = false
			return false
		}
		return true
	})
	if allWS {
		return true
	}
	for _, r := range b.ReadAt(startOff, endOff-startOff) {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func (b *Buffer) lineMathStateFor(lineIdx int, ctx mathRenderCtx) lineMathState {
	var st lineMathState
	if b == nil || len(b.mathOverlays) == 0 {
		return st
	}
	lineStart, lineEnd := b.LineBounds(lineIdx)
	lineLen := lineEnd - lineStart

	idx := sort.Search(len(b.mathOverlays), func(i int) bool {
		return b.mathOverlays[i].End > lineStart
	})
	for i := idx; i < len(b.mathOverlays); i++ {
		ov := b.mathOverlays[i]
		if ov.Start > lineEnd {
			break
		}
		if ov.isRevealed(ctx.point, ctx.isActive, ctx.revealAtPoint) {
			continue
		}
		if ov.isBlock(b) {
			sLine := b.OffsetToLine(ov.Start)
			eLine := b.OffsetToLine(ov.End - 1)
			if sLine < lineIdx && lineIdx < eLine {
				st.absorbed = true
				st.blockStartLine = sLine
				return st
			}
			if sLine < lineIdx && lineIdx == eLine {
				tailRel := ov.End - lineStart
				if tailRel > st.minStartRel {
					st.minStartRel = tailRel
				}
				st.blockStartLine = sLine
				continue
			}
			if sLine == lineIdx {
				st.blocks = append(st.blocks, ov)
				if eLine > lineIdx {
					break
				}
				continue
			}
		}
		// Inline single-line overlay completely within [lineStart, lineEnd].
		if ov.Start >= lineStart && ov.End <= lineEnd {
			if ov.Start-lineStart >= st.minStartRel {
				st.inlines = append(st.inlines, ov)
			}
		}
	}

	if st.minStartRel > 0 && len(st.blocks) == 0 && len(st.inlines) == 0 {
		if st.minStartRel >= lineLen || b.isLineWhitespaceRange(lineStart+st.minStartRel, lineEnd) {
			st.absorbed = true
		}
	}
	return st
}

// normalizeMathScrollTop snaps topLine backward to the startLine of a multi-line
// block overlay if topLine points to an absorbed interior/ending line.
func normalizeMathScrollTop(buf *Buffer, topLine int, ctx mathRenderCtx) int {
	if !buf.hasMathOverlays() || topLine <= 0 {
		return topLine
	}
	st := buf.lineMathStateFor(topLine, ctx)
	if st.absorbed && st.blockStartLine < topLine {
		return st.blockStartLine
	}
	return topLine
}

// activeBlockCoveringLine checks if logical lineIdx is part of an active concealed block
// overlay when Point is inside [ov.Start, ov.End], returning its owning startLine.
func activeBlockOwnerForPoint(buf *Buffer, lineIdx, point int, ctx mathRenderCtx) (ownerLine int, ov MathOverlay, ok bool) {
	if !buf.hasMathOverlays() {
		return 0, MathOverlay{}, false
	}
	idx := sort.Search(len(buf.mathOverlays), func(i int) bool {
		return buf.mathOverlays[i].End >= point
	})
	for i := idx; i < len(buf.mathOverlays); i++ {
		cand := buf.mathOverlays[i]
		if cand.Start > point {
			break
		}
		if point < cand.Start || point > cand.End {
			continue
		}
		if cand.isRevealed(ctx.point, ctx.isActive, ctx.revealAtPoint) {
			continue
		}
		if !cand.isBlock(buf) {
			continue
		}
		sLine := buf.OffsetToLine(cand.Start)
		eLine := buf.OffsetToLine(cand.End - 1)
		if lineIdx >= sLine && lineIdx <= eLine {
			return sLine, cand, true
		}
	}
	return 0, MathOverlay{}, false
}

func runeCountBetween(buf *Buffer, startOff, endOff int) int {
	if endOff <= startOff {
		return 0
	}
	count := 0
	var tail [utf8.UTFMax]byte
	tailLen := 0
	buf.ForEachChunk(startOff, endOff, func(chunk []byte) bool {
		if tailLen > 0 {
			for len(chunk) > 0 && tailLen < utf8.UTFMax {
				tail[tailLen] = chunk[0]
				tailLen++
				chunk = chunk[1:]
				if utf8.FullRune(tail[:tailLen]) {
					_, sz := utf8.DecodeRune(tail[:tailLen])
					count++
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
				i := 0
				for i < len(chunk) && chunk[i] < utf8.RuneSelf {
					i++
				}
				count += i
				chunk = chunk[i:]
				continue
			}
			if !utf8.FullRune(chunk) {
				tailLen = copy(tail[:], chunk)
				break
			}
			_, sz := utf8.DecodeRune(chunk)
			count++
			chunk = chunk[sz:]
		}
		return true
	})
	return count
}

func appendTextSegmentsWithMath(
	buf *Buffer,
	lineIdx, lineStart, rangeStartRel, rangeEndRel, startRuneCol int,
	textW, tabW int,
	wordWrap, truncateLines bool,
	maxRows int,
	inlines []MathOverlay,
	ctx mathRenderCtx,
	dst []lineVisualSegment,
) []lineVisualSegment {
	if truncateLines {
		return append(dst, lineVisualSegment{
			startByte:    rangeStartRel,
			endByte:      rangeEndRel,
			startRuneCol: startRuneCol,
		})
	}
	if textW < 1 {
		textW = 1
	}
	if rangeEndRel <= rangeStartRel {
		return append(dst, lineVisualSegment{
			startByte:    rangeStartRel,
			endByte:      rangeStartRel,
			startRuneCol: startRuneCol,
		})
	}

	// Collect inline overlays falling inside [rangeStartRel, rangeEndRel).
	var localInlines []MathOverlay
	extraConcealedBytes := 0
	for _, ov := range inlines {
		sRel := ov.Start - lineStart
		eRel := ov.End - lineStart
		if sRel >= rangeStartRel && eRel <= rangeEndRel {
			localInlines = append(localInlines, ov)
			extraConcealedBytes += eRel - sRel
		}
	}

	maxBytes := textW*maxRows*4 + extraConcealedBytes
	if maxBytes < 4096 {
		maxBytes = 4096
	}
	spanLen := rangeEndRel - rangeStartRel
	readLen := spanLen
	if readLen > maxBytes {
		readLen = maxBytes
	}
	raw := buf.ReadBytes(lineStart+rangeStartRel, readLen, nil)

	segStartRel := 0
	segStartRune := startRuneCol
	ovIdx := 0
	for ovIdx < len(localInlines) && localInlines[ovIdx].End-lineStart <= rangeStartRel {
		ovIdx++
	}

	for segStartRel < len(raw) && len(dst) < maxRows {
		pos := segStartRel
		runeCol := segStartRune
		visCol := 0
		lastBreakRel := -1
		lastBreakRune := segStartRune
		broken := false

		for pos < len(raw) {
			absPos := lineStart + rangeStartRel + pos
			if ovIdx < len(localInlines) && absPos == localInlines[ovIdx].Start {
				ov := localInlines[ovIdx]
				ovBytes := ov.End - ov.Start
				if pos+ovBytes > len(raw) {
					break
				}
				cols := ov.concealCols(ctx.cellW(), ctx.cellH())
				if visCol > 0 && visCol+cols > textW {
					if wordWrap && lastBreakRel > segStartRel {
						dst = append(dst, lineVisualSegment{
							startByte:    rangeStartRel + segStartRel,
							endByte:      rangeStartRel + lastBreakRel,
							startRuneCol: segStartRune,
						})
						segStartRel = lastBreakRel
						segStartRune = lastBreakRune
						// Reset ovIdx to first inline starting at/after new segStartRel.
						ovIdx = 0
						newAbs := lineStart + rangeStartRel + segStartRel
						for ovIdx < len(localInlines) && localInlines[ovIdx].End <= newAbs {
							ovIdx++
						}
					} else {
						dst = append(dst, lineVisualSegment{
							startByte:    rangeStartRel + segStartRel,
							endByte:      rangeStartRel + pos,
							startRuneCol: segStartRune,
						})
						segStartRel = pos
						segStartRune = runeCol
					}
					broken = true
					break
				}
				visCol += cols
				runeCol += utf8.RuneCount(raw[pos : pos+ovBytes])
				pos += ovBytes
				ovIdx++
				continue
			}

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
				if wordWrap && lastBreakRel > segStartRel {
					dst = append(dst, lineVisualSegment{
						startByte:    rangeStartRel + segStartRel,
						endByte:      rangeStartRel + lastBreakRel,
						startRuneCol: segStartRune,
					})
					segStartRel = lastBreakRel
					segStartRune = lastBreakRune
					ovIdx = 0
					newAbs := lineStart + rangeStartRel + segStartRel
					for ovIdx < len(localInlines) && localInlines[ovIdx].End <= newAbs {
						ovIdx++
					}
				} else {
					dst = append(dst, lineVisualSegment{
						startByte:    rangeStartRel + segStartRel,
						endByte:      rangeStartRel + pos,
						startRuneCol: segStartRune,
					})
					segStartRel = pos
					segStartRune = runeCol
				}
				broken = true
				break
			}
			visCol += rw
			pos += sz
			runeCol++
			if wordWrap && (r == ' ' || r == '\t') {
				lastBreakRel = pos
				lastBreakRune = runeCol
			}
		}
		if !broken {
			dst = append(dst, lineVisualSegment{
				startByte:    rangeStartRel + segStartRel,
				endByte:      rangeStartRel + pos,
				startRuneCol: segStartRune,
			})
			break
		}
	}
	if len(dst) == 0 {
		dst = append(dst, lineVisualSegment{
			startByte:    rangeStartRel,
			endByte:      rangeStartRel,
			startRuneCol: startRuneCol,
		})
	}
	return dst
}

func buildLineVisualSegments(
	buf *Buffer,
	lineIdx, textW, tabW int,
	wordWrap, truncateLines bool,
	maxRows int,
	ctx mathRenderCtx,
) ([]lineVisualSegment, lineMathState) {
	if maxRows < 1 {
		maxRows = 1
	}
	st := buf.lineMathStateFor(lineIdx, ctx)
	if st.absorbed {
		return nil, st
	}
	lineStart, lineEnd := buf.LineBounds(lineIdx)
	lineLen := lineEnd - lineStart

	if len(st.blocks) == 0 {
		startRune := 0
		if st.minStartRel > 0 {
			startRune = runeCountBetween(buf, lineStart, lineStart+st.minStartRel)
		}
		segs := appendTextSegmentsWithMath(
			buf, lineIdx, lineStart, st.minStartRel, lineLen, startRune,
			textW, tabW, wordWrap, truncateLines, maxRows, st.inlines, ctx,
			make([]lineVisualSegment, 0, 2),
		)
		return segs, st
	}

	segs := make([]lineVisualSegment, 0, 4)
	curRel := st.minStartRel
	for _, blk := range st.blocks {
		if len(segs) >= maxRows {
			break
		}
		blkStartRel := blk.Start - lineStart
		if blkStartRel > curRel {
			hasInlineBefore := false
			for _, inl := range st.inlines {
				if inl.Start-lineStart >= curRel && inl.End-lineStart <= blkStartRel {
					hasInlineBefore = true
					break
				}
			}
			if hasInlineBefore || !buf.isLineWhitespaceRange(lineStart+curRel, lineStart+blkStartRel) {
				startRune := 0
				if curRel > 0 {
					startRune = runeCountBetween(buf, lineStart, lineStart+curRel)
				}
				segs = appendTextSegmentsWithMath(
					buf, lineIdx, lineStart, curRel, blkStartRel, startRune,
					textW, tabW, wordWrap, truncateLines, maxRows, st.inlines, ctx, segs,
				)
			}
		}
		eLine := buf.OffsetToLine(blk.End - 1)
		rows := blk.concealRows(ctx.cellH())
		blkEndRel := lineLen
		if eLine == lineIdx {
			blkEndRel = min(lineLen, blk.End-lineStart)
		}
		for sub := 0; sub < rows && len(segs) < maxRows; sub++ {
			segs = append(segs, lineVisualSegment{
				startByte:    blkStartRel,
				endByte:      blkEndRel,
				isBlock:      true,
				blockOverlay: blk,
				blockSubRow:  sub,
				blockRows:    rows,
				blockEndLine: eLine,
			})
		}
		if eLine > lineIdx {
			curRel = lineLen
			break
		}
		curRel = blk.End - lineStart
	}

	if curRel < lineLen && len(segs) < maxRows {
		hasInlineAfter := false
		for _, inl := range st.inlines {
			if inl.Start-lineStart >= curRel {
				hasInlineAfter = true
				break
			}
		}
		if hasInlineAfter || !buf.isLineWhitespaceRange(lineStart+curRel, lineEnd) {
			startRune := runeCountBetween(buf, lineStart, lineStart+curRel)
			segs = appendTextSegmentsWithMath(
				buf, lineIdx, lineStart, curRel, lineLen, startRune,
				textW, tabW, wordWrap, truncateLines, maxRows, st.inlines, ctx, segs,
			)
		}
	}
	return segs, st
}

func visualColWithMath(buf *Buffer, line, startOff, endOff, tabW int, inlines []MathOverlay, ctx mathRenderCtx) int {
	if endOff <= startOff {
		return 0
	}
	if tabW <= 0 {
		tabW = 4
	}
	if len(inlines) == 0 {
		return visualColInRangeRaw(buf, startOff, endOff, tabW)
	}
	visCol := 0
	curOff := startOff
	for _, ov := range inlines {
		if ov.End <= curOff {
			continue
		}
		if ov.Start >= endOff {
			break
		}
		if ov.Start > curOff {
			visCol = advanceVisualColRaw(buf, curOff, ov.Start, visCol, tabW)
			curOff = ov.Start
		}
		// If target endOff falls strictly inside [ov.Start, ov.End), stay at ov.Start cell.
		if endOff < ov.End {
			return visCol
		}
		visCol += ov.concealCols(ctx.cellW(), ctx.cellH())
		curOff = ov.End
	}
	if curOff < endOff {
		visCol = advanceVisualColRaw(buf, curOff, endOff, visCol, tabW)
	}
	return visCol
}

func visualColInRangeRaw(buf *Buffer, startOff, endOff, tabW int) int {
	return advanceVisualColRaw(buf, startOff, endOff, 0, tabW)
}

func advanceVisualColRaw(buf *Buffer, startOff, endOff, visCol, tabW int) int {
	if endOff <= startOff {
		return visCol
	}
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
	buf.ForEachChunk(startOff, endOff, func(chunk []byte) bool {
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

func visualColToOffsetWithMath(
	buf *Buffer,
	segStart, segEnd, targetVisCol, tabW int,
	inlines []MathOverlay,
	ctx mathRenderCtx,
	stopBeforeLast bool,
) int {
	if segStart >= segEnd || targetVisCol <= 0 {
		return segStart
	}
	if tabW <= 0 {
		tabW = 4
	}
	if len(inlines) == 0 {
		return visualColToOffsetRaw(buf, segStart, segEnd, targetVisCol, tabW, stopBeforeLast)
	}

	visCol := 0
	curOff := segStart
	lastPos := segStart

	for _, ov := range inlines {
		if ov.End <= curOff {
			continue
		}
		if ov.Start >= segEnd {
			break
		}
		if ov.Start > curOff {
			off, newVis, lastP, stopped := stepVisualColToOffsetRaw(buf, curOff, ov.Start, visCol, targetVisCol, tabW)
			visCol = newVis
			lastPos = lastP
			if stopped {
				return off
			}
			curOff = ov.Start
		}
		cols := ov.concealCols(ctx.cellW(), ctx.cellH())
		if visCol+cols > targetVisCol {
			return ov.Start
		}
		lastPos = ov.Start
		visCol += cols
		curOff = ov.End
	}
	if curOff < segEnd {
		off, _, lastP, stopped := stepVisualColToOffsetRaw(buf, curOff, segEnd, visCol, targetVisCol, tabW)
		if stopped {
			return off
		}
		lastPos = lastP
		curOff = off
	}
	if stopBeforeLast && curOff >= segEnd {
		return lastPos
	}
	return curOff
}

func visualColToOffsetRaw(buf *Buffer, segStart, segEnd, targetVisCol, tabW int, stopBeforeLast bool) int {
	off, _, lastPos, stopped := stepVisualColToOffsetRaw(buf, segStart, segEnd, 0, targetVisCol, tabW)
	if !stopped && stopBeforeLast && off >= segEnd {
		return lastPos
	}
	return off
}

func stepVisualColToOffsetRaw(buf *Buffer, startOff, endOff, visCol, targetVisCol, tabW int) (off, outVis, lastRunePos int, stopped bool) {
	off = startOff
	lastRunePos = startOff
	if startOff >= endOff {
		return startOff, visCol, startOff, false
	}

	var tail [utf8.UTFMax]byte
	tailLen := 0
	tailStart := startOff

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
			stopped = true
			return false
		}
		lastRunePos = runeStart
		visCol += rw
		off = runeStart + sz
		return true
	}

	curOff := startOff
	buf.ForEachChunk(startOff, endOff, func(chunk []byte) bool {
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
		return !stopped
	})
	if off > endOff {
		off = endOff
	}
	return off, visCol, lastRunePos, stopped
}

func visualColAtCtx(buf *Buffer, line, targetOffset, tabW int, ctx mathRenderCtx) int {
	if !buf.hasMathOverlays() {
		return visualColAt(buf, line, targetOffset, tabW)
	}
	st := buf.lineMathStateFor(line, ctx)
	start, end := buf.LineBounds(line)
	if targetOffset < start {
		targetOffset = start
	}
	if targetOffset > end {
		targetOffset = end
	}
	return visualColWithMath(buf, line, start, targetOffset, tabW, st.inlines, ctx)
}

func visualSegmentsForLineMax(buf *Buffer, line, textW, tabW int, wordWrap bool, ctx mathRenderCtx) ([]lineVisualSegment, lineMathState) {
	start, end := buf.LineBounds(line)
	lineLen := end - start
	w := max(1, textW)
	maxRows := min(4096, max(64, (lineLen+w-1)/w+4))
	return buildLineVisualSegments(buf, line, textW, tabW, wordWrap, false, maxRows, ctx)
}

func locatePointInLineSegments(
	buf *Buffer,
	lineIdx, lineStart int,
	segs []lineVisualSegment,
	st lineMathState,
	pt, tabW int,
	ctx mathRenderCtx,
) (segIdx, visCol int) {
	if len(segs) == 0 {
		return 0, 0
	}
	relPoint := pt - lineStart
	for i, seg := range segs {
		if seg.isBlock {
			hasLaterText := false
			for j := i + 1; j < len(segs); j++ {
				if !segs[j].isBlock {
					hasLaterText = true
					break
				}
			}
			if pt <= seg.blockOverlay.End && !(pt == seg.blockOverlay.End && hasLaterText) {
				return i, 0
			}
			if i == len(segs)-1 {
				return i, 0
			}
			continue
		}
		if relPoint < seg.endByte || i == len(segs)-1 {
			endOff := min(pt, lineStart+seg.endByte)
			return i, visualColWithMath(buf, lineIdx, lineStart+seg.startByte, endOff, tabW, st.inlines, ctx)
		}
	}
	return len(segs) - 1, 0
}

func visibleLineRangeWithMath(w *Window, showModeLine, pagerMode bool) (topLine, endLine int) {
	vh := w.ViewportHeight(showModeLine && !pagerMode)
	if vh <= 0 {
		return 0, 0
	}
	ctx := w.mathCtx(true)
	topLine = normalizeMathScrollTop(w.Buffer, max(0, w.ScrollTop), ctx)
	lc := w.Buffer.LineCount()
	if topLine >= lc {
		return lc, lc
	}
	tw := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	used := 0
	ln := topLine
	for ln < lc && used < vh {
		maxR := vh - used
		startSub := 0
		if ln == topLine && w.ScrollSubRow > 0 {
			startSub = w.ScrollSubRow
			maxR += startSub
		}
		segs, _ := buildLineVisualSegments(w.Buffer, ln, tw, tabW, w.WordWrap, w.TruncateLines, maxR, ctx)
		if len(segs) == 0 {
			used += inlineImageRows(w.Buffer, ln)
			ln++
			continue
		}
		if startSub >= len(segs) {
			startSub = max(0, len(segs)-1)
		}
		used += (len(segs) - startSub) + inlineImageRows(w.Buffer, ln)
		ln++
	}
	return topLine, ln
}

func isOffsetVisibleWithMath(w *Window, line, offset int, showModeLine, pagerMode bool) bool {
	ctx := w.mathCtx(true)
	if ownerLine, _, ok := activeBlockOwnerForPoint(w.Buffer, line, offset, ctx); ok {
		line = ownerLine
	}
	topLine, endLine := visibleLineRangeWithMath(w, showModeLine, pagerMode)
	if line < topLine || line >= endLine {
		return false
	}
	tw := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	vh := w.ViewportHeight(showModeLine && !pagerMode)
	used := 0
	for ln := topLine; ln < line; ln++ {
		maxR := vh - used
		startSub := 0
		if ln == topLine && w.ScrollSubRow > 0 {
			startSub = w.ScrollSubRow
			maxR += startSub
		}
		segs, _ := buildLineVisualSegments(w.Buffer, ln, tw, tabW, w.WordWrap, w.TruncateLines, maxR, ctx)
		if len(segs) == 0 {
			used += inlineImageRows(w.Buffer, ln)
		} else {
			if startSub >= len(segs) {
				startSub = max(0, len(segs)-1)
			}
			used += (len(segs) - startSub) + inlineImageRows(w.Buffer, ln)
		}
		if used >= vh {
			return false
		}
	}
	maxR := vh - used
	startSub := 0
	if line == topLine && w.ScrollSubRow > 0 {
		startSub = w.ScrollSubRow
		maxR += startSub
	}
	segs, _ := buildLineVisualSegments(w.Buffer, line, tw, tabW, w.WordWrap, w.TruncateLines, maxR, ctx)
	if len(segs) == 0 {
		return false
	}
	if startSub >= len(segs) {
		startSub = len(segs) - 1
	}
	for _, seg := range segs[startSub:] {
		if seg.isBlock && offset >= seg.blockOverlay.Start && offset <= seg.blockOverlay.End {
			return true
		}
	}
	if w.TruncateLines {
		visCol := visualColAtCtx(w.Buffer, line, offset, tabW, ctx)
		return visCol >= w.ScrollLeft && visCol < w.ScrollLeft+tw
	}
	lineStart, lineEnd := w.Buffer.LineBounds(line)
	relByte := offset - lineStart
	if relByte < 0 {
		relByte = 0
	}
	firstTextStart := -1
	lastTextEnd := -1
	for _, seg := range segs[startSub:] {
		if seg.isBlock {
			continue
		}
		if firstTextStart < 0 {
			firstTextStart = seg.startByte
		}
		lastTextEnd = seg.endByte
	}
	if firstTextStart < 0 {
		return false
	}
	lineLen := lineEnd - lineStart
	return relByte >= firstTextStart && (relByte < lastTextEnd || (lastTextEnd == lineLen && relByte <= lineLen))
}

func moveVisualLineWithMath(w *Window, delta int, showModeLine, pagerMode bool) int {
	buf := w.Buffer
	if w.TruncateLines {
		pt := buf.MoveLine(delta)
		w.Point = pt
		return pt
	}
	textW := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	pt := clampOffset(buf.Point(), buf.Len())
	ctx := w.mathCtx(true)
	ctx.point = pt
	line := buf.OffsetToLine(pt)
	if ownerLine, _, ok := activeBlockOwnerForPoint(buf, line, pt, ctx); ok {
		line = ownerLine
	}
	lineStart, _ := buf.LineBounds(line)
	segs, st := visualSegmentsForLineMax(buf, line, textW, tabW, w.WordWrap, ctx)
	segIdx, visCol := locatePointInLineSegments(buf, line, lineStart, segs, st, pt, tabW, ctx)

	goal := buf.GoalCol()
	if goal < 0 {
		goal = visCol
	}

	skipBlockTail := func() {
		if segIdx < len(segs) && segs[segIdx].isBlock {
			blkStart := segs[segIdx].blockOverlay.Start
			for segIdx+1 < len(segs) && segs[segIdx+1].isBlock && segs[segIdx+1].blockOverlay.Start == blkStart {
				segIdx++
			}
		}
	}
	snapBlockHead := func() {
		if segIdx >= 0 && segIdx < len(segs) && segs[segIdx].isBlock {
			blkStart := segs[segIdx].blockOverlay.Start
			for segIdx > 0 && segs[segIdx-1].isBlock && segs[segIdx-1].blockOverlay.Start == blkStart {
				segIdx--
			}
		}
	}

	moved := 0
	maxLine := max(0, buf.LineCount()-1)
	if delta > 0 {
		for moved < delta {
			skipBlockTail()
			if segIdx+1 < len(segs) {
				segIdx++
				moved++
				continue
			}
			nextLine := line + 1
			advanced := false
			for nextLine <= maxLine {
				nSegs, nSt := visualSegmentsForLineMax(buf, nextLine, textW, tabW, w.WordWrap, ctx)
				if len(nSegs) > 0 {
					line = nextLine
					lineStart, _ = buf.LineBounds(line)
					segs, st = nSegs, nSt
					segIdx = 0
					moved++
					advanced = true
					break
				}
				nextLine++
			}
			if !advanced {
				break
			}
		}
	} else {
		need := -delta
		for moved < need {
			snapBlockHead()
			if segIdx > 0 {
				segIdx--
				snapBlockHead()
				moved++
				continue
			}
			prevLine := line - 1
			retreated := false
			for prevLine >= 0 {
				pSegs, pSt := visualSegmentsForLineMax(buf, prevLine, textW, tabW, w.WordWrap, ctx)
				if len(pSegs) > 0 {
					line = prevLine
					lineStart, _ = buf.LineBounds(line)
					segs, st = pSegs, pSt
					segIdx = len(segs) - 1
					snapBlockHead()
					moved++
					retreated = true
					break
				}
				prevLine--
			}
			if !retreated {
				break
			}
		}
	}

	if moved == 0 {
		buf.SetPointPreservingGoal(pt, goal)
		w.Point = pt
		return pt
	}
	var targetPt int
	if segs[segIdx].isBlock {
		targetPt = segs[segIdx].blockOverlay.Start
	} else {
		stopBeforeLast := segIdx+1 < len(segs) && !segs[segIdx+1].isBlock
		targetPt = visualColToOffsetWithMath(buf, lineStart+segs[segIdx].startByte, lineStart+segs[segIdx].endByte, goal, tabW, st.inlines, ctx, stopBeforeLast)
	}
	buf.SetPointPreservingGoal(targetPt, goal)
	w.Point = targetPt
	return targetPt
}

func visualLineStartWithMath(w *Window, pagerMode bool) int {
	buf := w.Buffer
	if w.TruncateLines {
		pt := buf.LineStart()
		w.Point = pt
		return pt
	}
	textW := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	pt := clampOffset(buf.Point(), buf.Len())
	ctx := w.mathCtx(true)
	ctx.point = pt
	line := buf.OffsetToLine(pt)
	if ownerLine, _, ok := activeBlockOwnerForPoint(buf, line, pt, ctx); ok {
		line = ownerLine
	}
	lineStart, _ := buf.LineBounds(line)
	segs, st := visualSegmentsForLineMax(buf, line, textW, tabW, w.WordWrap, ctx)
	segIdx, _ := locatePointInLineSegments(buf, line, lineStart, segs, st, pt, tabW, ctx)
	var targetPt int
	if segs[segIdx].isBlock {
		targetPt = segs[segIdx].blockOverlay.Start
	} else {
		targetPt = lineStart + segs[segIdx].startByte
	}
	buf.SetPoint(targetPt)
	w.Point = targetPt
	return targetPt
}

func visualLineEndWithMath(w *Window, pagerMode bool) int {
	buf := w.Buffer
	if w.TruncateLines {
		pt := buf.LineEnd()
		w.Point = pt
		return pt
	}
	textW := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	pt := clampOffset(buf.Point(), buf.Len())
	ctx := w.mathCtx(true)
	ctx.point = pt
	line := buf.OffsetToLine(pt)
	if ownerLine, _, ok := activeBlockOwnerForPoint(buf, line, pt, ctx); ok {
		line = ownerLine
	}
	lineStart, _ := buf.LineBounds(line)
	segs, st := visualSegmentsForLineMax(buf, line, textW, tabW, w.WordWrap, ctx)
	segIdx, _ := locatePointInLineSegments(buf, line, lineStart, segs, st, pt, tabW, ctx)
	var targetPt int
	if segs[segIdx].isBlock {
		targetPt = segs[segIdx].blockOverlay.End
	} else if segIdx+1 >= len(segs) || segs[segIdx+1].isBlock {
		targetPt = lineStart + segs[segIdx].endByte
	} else {
		segStart := lineStart + segs[segIdx].startByte
		segEnd := lineStart + segs[segIdx].endByte
		// If the segment ends right at a concealed inline overlay, land on ov.Start rather than mid-overlay.
		targetPt = max(segStart, buf.prevRuneOffset(segEnd))
		for _, ov := range st.inlines {
			if ov.End == segEnd && ov.Start >= segStart {
				targetPt = ov.Start
				break
			}
		}
	}
	buf.SetPoint(targetPt)
	w.Point = targetPt
	return targetPt
}

func ensureCursorVisibleWithMath(w *Window, showModeLine, pagerMode bool) {
	buf := w.Buffer
	vh := w.ViewportHeight(showModeLine && !pagerMode)
	if vh <= 0 {
		return
	}
	ctx := w.mathCtx(true)
	maxLine := max(0, buf.LineCount()-1)
	if w.ScrollTop < 0 {
		w.ScrollTop = 0
	}
	if w.ScrollTop > maxLine {
		w.ScrollTop = maxLine
	}
	w.ScrollTop = normalizeMathScrollTop(buf, w.ScrollTop, ctx)

	line := buf.OffsetToLine(w.Point)
	if ownerLine, _, ok := activeBlockOwnerForPoint(buf, line, w.Point, ctx); ok {
		line = ownerLine
	}
	textW := w.TextWidth(pagerMode)
	tabW := w.tabWidth()

	if w.TruncateLines {
		w.ScrollSubRow = 0
		if line < w.ScrollTop {
			w.ScrollTop = line
		} else {
			curSegs, curSt := buildLineVisualSegments(buf, line, textW, tabW, w.WordWrap, true, vh+2, ctx)
			lineStart, _ := buf.LineBounds(line)
			curSubRow, _ := locatePointInLineSegments(buf, line, lineStart, curSegs, curSt, w.Point, tabW, ctx)
			for w.ScrollTop < line {
				rowsUsed := 0
				for l := w.ScrollTop; l < line; l++ {
					segs, _ := buildLineVisualSegments(buf, l, textW, tabW, w.WordWrap, true, vh+1, ctx)
					rowsUsed += len(segs) + inlineImageRows(buf, l)
					if rowsUsed >= vh {
						break
					}
				}
				if rowsUsed+curSubRow < vh {
					break
				}
				w.ScrollTop++
				for w.ScrollTop < line && buf.lineMathStateFor(w.ScrollTop, ctx).absorbed {
					w.ScrollTop++
				}
			}
		}
		if w.ScrollTop < 0 {
			w.ScrollTop = 0
		}
		curSegs, curSt := buildLineVisualSegments(buf, line, textW, tabW, w.WordWrap, true, vh+2, ctx)
		lineStart, _ := buf.LineBounds(line)
		curIdx, _ := locatePointInLineSegments(buf, line, lineStart, curSegs, curSt, w.Point, tabW, ctx)
		visCol := 0
		if curIdx < len(curSegs) && !curSegs[curIdx].isBlock {
			visCol = visualColAtCtx(buf, line, w.Point, tabW, ctx)
		}
		if visCol < w.ScrollLeft {
			w.ScrollLeft = visCol
		} else if visCol >= w.ScrollLeft+textW {
			w.ScrollLeft = visCol - textW + 1
		}
		if w.ScrollLeft < 0 {
			w.ScrollLeft = 0
		}
		return
	}

	w.ScrollLeft = 0
	if w.ScrollSubRow < 0 {
		w.ScrollSubRow = 0
	}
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
	curSegs, curSt := buildLineVisualSegments(buf, line, textW, tabW, w.WordWrap, false, curMaxRows, ctx)
	subRow, _ := locatePointInLineSegments(buf, line, lineStart, curSegs, curSt, w.Point, tabW, ctx)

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

	if line-w.ScrollTop >= vh {
		w.ScrollTop = normalizeMathScrollTop(buf, line-vh+1, ctx)
		w.ScrollSubRow = 0
	}
	for w.ScrollTop < line {
		rowsUsed := 0
		var topSegs []lineVisualSegment
		for l := w.ScrollTop; l < line; l++ {
			maxR := vh + 1
			if l == w.ScrollTop && w.ScrollSubRow > 0 {
				maxR = vh + w.ScrollSubRow + 1
			}
			segs, _ := buildLineVisualSegments(buf, l, textW, tabW, w.WordWrap, false, maxR, ctx)
			startSub := 0
			if l == w.ScrollTop {
				topSegs = segs
				if len(segs) > 0 && w.ScrollSubRow > 0 {
					startSub = min(w.ScrollSubRow, len(segs)-1)
				}
			}
			if len(segs) == 0 {
				rowsUsed += inlineImageRows(buf, l)
			} else {
				rowsUsed += (len(segs) - startSub) + inlineImageRows(buf, l)
			}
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
		for w.ScrollTop < line && buf.lineMathStateFor(w.ScrollTop, ctx).absorbed {
			w.ScrollTop++
		}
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

func posToOffsetWithMath(w *Window, col, row int, showModeLine, pagerMode bool) (int, bool) {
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

	ctx := w.mathCtx(true)
	topLine := normalizeMathScrollTop(buf, max(0, w.ScrollTop), ctx)
	textW := w.TextWidth(pagerMode)
	tabW := w.tabWidth()
	curRow := 0

	for lineIdx := topLine; lineIdx < totalLines && curRow <= relRow; lineIdx++ {
		maxR := vh + 1
		startSub := 0
		if lineIdx == topLine && w.ScrollSubRow > 0 {
			startSub = w.ScrollSubRow
			maxR += startSub
		}
		segs, st := buildLineVisualSegments(buf, lineIdx, textW, tabW, w.WordWrap, w.TruncateLines, maxR, ctx)
		lineStart, _ := buf.LineBounds(lineIdx)
		if len(segs) == 0 {
			imgRows := inlineImageRows(buf, lineIdx)
			if relRow < curRow+imgRows {
				return lineStart, true
			}
			curRow += imgRows
			continue
		}
		if startSub >= len(segs) {
			startSub = max(0, len(segs)-1)
		}
		visSegs := segs[startSub:]
		if curRow+len(visSegs) > relRow {
			seg := visSegs[relRow-curRow]
			if seg.isBlock {
				return seg.blockOverlay.Start, true
			}
			targetCol := relCol
			if w.TruncateLines {
				targetCol += w.ScrollLeft
			}
			return visualColToOffsetWithMath(buf, lineStart+seg.startByte, lineStart+seg.endByte, targetCol, tabW, st.inlines, ctx, false), true
		}
		curRow += len(visSegs)
		imgRows := inlineImageRows(buf, lineIdx)
		if relRow < curRow+imgRows {
			return lineStart, true
		}
		curRow += imgRows
	}
	return buf.Len(), true
}
