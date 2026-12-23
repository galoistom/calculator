package editor

import "strings"

// RectangleBounds returns the normalized 0-based line and rune-column bounds
// of the active region between mark and point in buf.
// startLine <= endLine and colA <= colB when ok is true.
func RectangleBounds(buf *Buffer) (startLine, endLine, colA, colB int, ok bool) {
	return rectangleBounds(buf)
}

func rectangleBounds(buf *Buffer) (startLine, endLine, colA, colB int, ok bool) {
	if buf == nil {
		return 0, 0, 0, 0, false
	}
	mark, active := buf.Mark()
	if !active {
		return 0, 0, 0, 0, false
	}
	l1, c1 := buf.OffsetToLineCol(mark)
	l2, c2 := buf.OffsetToLineCol(buf.Point())
	if l1 <= l2 {
		startLine, endLine = l1, l2
	} else {
		startLine, endLine = l2, l1
	}
	if c1 <= c2 {
		colA, colB = c1, c2
	} else {
		colA, colB = c2, c1
	}
	return startLine, endLine, colA, colB, true
}

func normalizeRectArgs(buf *Buffer, startLine, endLine, col1, col2 int) (sLine, eLine, c1, c2 int, ok bool) {
	if buf == nil {
		return 0, 0, 0, 0, false
	}
	total := buf.LineCount()
	if total <= 0 {
		return 0, 0, 0, 0, false
	}
	if startLine > endLine {
		startLine, endLine = endLine, startLine
	}
	if col1 > col2 {
		col1, col2 = col2, col1
	}
	if col1 < 0 {
		col1 = 0
	}
	if col2 < 0 {
		col2 = 0
	}
	if startLine < 0 {
		startLine = 0
	}
	if endLine >= total {
		endLine = total - 1
	}
	if startLine > endLine {
		return 0, 0, 0, 0, false
	}
	return startLine, endLine, col1, col2, true
}

// lineRuneSlice returns the runes of line n and the start byte offset of line n.
func lineRunes(buf *Buffer, line int) (runes []rune, startByte int) {
	start, end := buf.LineBounds(line)
	if end <= start {
		return nil, start
	}
	return []rune(buf.ReadAt(start, end-start)), start
}

// ExtractRectangle returns the text slice between rune columns [col1, col2)
// for each line in [startLine, endLine]. Short lines yield the available
// portion or an empty string.
func ExtractRectangle(buf *Buffer, startLine, endLine, col1, col2 int) []string {
	sLine, eLine, c1, c2, ok := normalizeRectArgs(buf, startLine, endLine, col1, col2)
	if !ok {
		return nil
	}
	out := make([]string, 0, eLine-sLine+1)
	for line := sLine; line <= eLine; line++ {
		runes, _ := lineRunes(buf, line)
		if c1 >= len(runes) || c1 >= c2 {
			out = append(out, "")
			continue
		}
		hi := c2
		if hi > len(runes) {
			hi = len(runes)
		}
		out = append(out, string(runes[c1:hi]))
	}
	return out
}

// DeleteRectangle deletes the rectangle [col1, col2) across lines
// [startLine, endLine] in a single undo group and returns the deleted lines.
func DeleteRectangle(buf *Buffer, startLine, endLine, col1, col2 int) []string {
	sLine, eLine, c1, c2, ok := normalizeRectArgs(buf, startLine, endLine, col1, col2)
	if !ok {
		return nil
	}
	deleted := ExtractRectangle(buf, sLine, eLine, c1, c2)
	if buf.ReadOnly() || c1 >= c2 {
		return deleted
	}

	buf.BeginUndoGroup()
	defer buf.EndUndoGroup()

	// Edit from bottom line to top line so earlier line offsets stay valid.
	for line := eLine; line >= sLine; line-- {
		startOff := buf.LineColToOffset(line, c1)
		endOff := buf.LineColToOffset(line, c2)
		if endOff > startOff {
			buf.Delete(startOff, endOff-startOff)
		}
	}
	buf.SetPoint(buf.LineColToOffset(sLine, c1))
	return deleted
}

// YankRectangle inserts rect column-aligned at point, padding short lines
// with spaces and appending new lines if rect extends past the end of the
// buffer. All edits are grouped into a single undo step.
// Returns the number of lines inserted.
func YankRectangle(buf *Buffer, rect []string) int {
	if buf == nil || buf.ReadOnly() || len(rect) == 0 {
		return 0
	}
	startLine, targetCol := buf.OffsetToLineCol(buf.Point())

	buf.BeginUndoGroup()
	defer buf.EndUndoGroup()

	for i, text := range rect {
		line := startLine + i
		if line >= buf.LineCount() {
			// Append a new line at end of buffer.
			endOff := buf.Len()
			buf.Insert(endOff, "\n"+strings.Repeat(" ", targetCol)+text)
			continue
		}
		runes, _ := lineRunes(buf, line)
		if len(runes) < targetCol {
			pad := strings.Repeat(" ", targetCol-len(runes))
			_, lineEnd := buf.LineBounds(line)
			buf.Insert(lineEnd, pad+text)
		} else {
			insOff := buf.LineColToOffset(line, targetCol)
			buf.Insert(insOff, text)
		}
	}

	endLine := startLine + len(rect) - 1
	endCol := targetCol + len([]rune(rect[len(rect)-1]))
	buf.SetPoint(buf.LineColToOffset(endLine, endCol))
	return len(rect)
}

// StringRectangle replaces the rectangle width [col1, col2) on each line in
// [startLine, endLine] with replacement (padding short lines with spaces up to
// col1) in a single undo group.
func StringRectangle(buf *Buffer, startLine, endLine, col1, col2 int, replacement string) {
	sLine, eLine, c1, c2, ok := normalizeRectArgs(buf, startLine, endLine, col1, col2)
	if !ok || buf.ReadOnly() {
		return
	}

	buf.BeginUndoGroup()
	defer buf.EndUndoGroup()

	for line := eLine; line >= sLine; line-- {
		runes, _ := lineRunes(buf, line)
		if len(runes) < c1 {
			pad := strings.Repeat(" ", c1-len(runes))
			_, lineEnd := buf.LineBounds(line)
			buf.Insert(lineEnd, pad+replacement)
			continue
		}
		startOff := buf.LineColToOffset(line, c1)
		endOff := buf.LineColToOffset(line, c2)
		if endOff > startOff {
			buf.Delete(startOff, endOff-startOff)
		}
		if replacement != "" {
			buf.Insert(startOff, replacement)
		}
	}
	buf.SetPoint(buf.LineColToOffset(sLine, c1+len([]rune(replacement))))
}

// OpenRectangle inserts (col2 - col1) blank spaces at col1 on each line in
// [startLine, endLine], pushing existing text right, in a single undo group.
func OpenRectangle(buf *Buffer, startLine, endLine, col1, col2 int) {
	sLine, eLine, c1, c2, ok := normalizeRectArgs(buf, startLine, endLine, col1, col2)
	if !ok || buf.ReadOnly() || c1 >= c2 {
		return
	}
	spaces := strings.Repeat(" ", c2-c1)

	buf.BeginUndoGroup()
	defer buf.EndUndoGroup()

	for line := eLine; line >= sLine; line-- {
		runes, _ := lineRunes(buf, line)
		if len(runes) < c1 {
			// Line ends before col1; pad to col1 + width.
			pad := strings.Repeat(" ", c1-len(runes))
			_, lineEnd := buf.LineBounds(line)
			buf.Insert(lineEnd, pad+spaces)
			continue
		}
		insOff := buf.LineColToOffset(line, c1)
		buf.Insert(insOff, spaces)
	}
	buf.SetPoint(buf.LineColToOffset(sLine, c1))
}
