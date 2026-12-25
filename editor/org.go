package editor

import (
	"os"
	"strings"
	"time"
	"unicode/utf8"
)

// --- Org-mode outline operations ---

// OrgHeadingInfo parses an Org-mode heading line of the form "*+ [TODO |DONE ]title".
// Returns level (number of leading '*'), optional todo keyword ("TODO" or "DONE"),
// heading title, and ok=true when lineText is a valid Org heading.
func OrgHeadingInfo(lineText string) (level int, todo string, title string, ok bool) {
	for level < len(lineText) && lineText[level] == '*' {
		level++
	}
	if level == 0 || level >= len(lineText) || lineText[level] != ' ' {
		return 0, "", "", false
	}
	rest := strings.TrimLeft(lineText[level+1:], " \t")
	switch {
	case rest == "TODO":
		return level, "TODO", "", true
	case strings.HasPrefix(rest, "TODO ") || strings.HasPrefix(rest, "TODO\t"):
		return level, "TODO", strings.TrimLeft(rest[4:], " \t"), true
	case rest == "DONE":
		return level, "DONE", "", true
	case strings.HasPrefix(rest, "DONE ") || strings.HasPrefix(rest, "DONE\t"):
		return level, "DONE", strings.TrimLeft(rest[4:], " \t"), true
	default:
		return level, "", rest, true
	}
}

// OrgNextHeading finds the next Org heading strictly after fromLine.
// Returns (-1, false) if none exists.
func OrgNextHeading(buf *Buffer, fromLine int) (int, bool) {
	if buf == nil {
		return -1, false
	}
	total := buf.LineCount()
	start := fromLine + 1
	if start < 0 {
		start = 0
	}
	for l := start; l < total; l++ {
		if _, _, _, ok := OrgHeadingInfo(buf.Line(l)); ok {
			return l, true
		}
	}
	return -1, false
}

// OrgPrevHeading finds the previous Org heading strictly before fromLine.
// Returns (-1, false) if none exists.
func OrgPrevHeading(buf *Buffer, fromLine int) (int, bool) {
	if buf == nil {
		return -1, false
	}
	total := buf.LineCount()
	start := fromLine - 1
	if start >= total {
		start = total - 1
	}
	for l := start; l >= 0; l-- {
		if _, _, _, ok := OrgHeadingInfo(buf.Line(l)); ok {
			return l, true
		}
	}
	return -1, false
}

// OrgCycleTodo cycles an Org heading's TODO keyword on line through
// "" -> "TODO" -> "DONE" -> "" in a single undoable edit.
func OrgCycleTodo(buf *Buffer, line int) (newState string, ok bool) {
	if buf == nil || buf.ReadOnly() || line < 0 || line >= buf.LineCount() {
		return "", false
	}
	lineText := buf.Line(line)
	level, todo, title, isHeading := OrgHeadingInfo(lineText)
	if !isHeading {
		return "", false
	}
	switch todo {
	case "":
		newState = "TODO"
	case "TODO":
		newState = "DONE"
	default:
		newState = ""
	}

	start, end := buf.LineBounds(line)
	stars := strings.Repeat("*", level)
	var newLine string
	switch {
	case newState == "" && title == "":
		newLine = stars + " "
	case newState == "":
		newLine = stars + " " + title
	case title == "":
		newLine = stars + " " + newState
	default:
		newLine = stars + " " + newState + " " + title
	}

	// Preserve point position relative to the heading text when point is on this line.
	origPoint := buf.Point()
	onLine := origPoint >= start && origPoint <= end

	buf.BeginUndoGroup()
	buf.Delete(start, end-start)
	buf.Insert(start, newLine)
	buf.EndUndoGroup()

	if onLine {
		newPt := origPoint
		if origPoint > start+level+1 {
			newPt = origPoint + (len(newLine) - len(lineText))
		}
		if newPt < start {
			newPt = start
		}
		if newPt > start+len(newLine) {
			newPt = start + len(newLine)
		}
		buf.SetPoint(newPt)
	}
	return newState, true
}

// OrgPromoteHeading removes one leading '*' from an Org heading on line if level > 1.
func OrgPromoteHeading(buf *Buffer, line int) bool {
	if buf == nil || buf.ReadOnly() || line < 0 || line >= buf.LineCount() {
		return false
	}
	level, _, _, ok := OrgHeadingInfo(buf.Line(line))
	if !ok || level <= 1 {
		return false
	}
	start, _ := buf.LineBounds(line)
	buf.BeginUndoGroup()
	buf.Delete(start, 1)
	buf.EndUndoGroup()
	return true
}

// OrgDemoteHeading adds one leading '*' to an Org heading on line.
func OrgDemoteHeading(buf *Buffer, line int) bool {
	if buf == nil || buf.ReadOnly() || line < 0 || line >= buf.LineCount() {
		return false
	}
	if _, _, _, ok := OrgHeadingInfo(buf.Line(line)); !ok {
		return false
	}
	start, _ := buf.LineBounds(line)
	buf.BeginUndoGroup()
	buf.Insert(start, "*")
	buf.EndUndoGroup()
	return true
}

// OrgInsertHeading inserts a new heading right after line with the same level as
// the nearest heading at or above line (defaulting to "* "), moves point to the
// end of the new heading prefix, and returns the new point offset.
func OrgInsertHeading(buf *Buffer, line int) (newPoint int) {
	if buf == nil {
		return 0
	}
	if buf.ReadOnly() {
		return buf.Point()
	}
	total := buf.LineCount()
	if line < 0 {
		line = 0
	}
	if line >= total {
		line = total - 1
	}

	level := 1
	for l := line; l >= 0; l-- {
		if lv, _, _, ok := OrgHeadingInfo(buf.Line(l)); ok {
			level = lv
			break
		}
	}

	prefix := strings.Repeat("*", level) + " "
	_, end := buf.LineBounds(line)
	insertText := "\n" + prefix
	newPoint = end + len(insertText)

	buf.BeginUndoGroup()
	buf.Insert(end, insertText)
	buf.EndUndoGroup()
	buf.SetPoint(newPoint)
	return newPoint
}

// --- Smart Auto-Indent & IndentRegion ---

const schemeIndentLookbackLines = 200

var schemeSpecialForms = map[string]bool{
	"define":         true,
	"lambda":         true,
	"let":            true,
	"let*":           true,
	"letrec":         true,
	"letrec*":        true,
	"cond":           true,
	"if":             true,
	"begin":          true,
	"match":          true,
	"when":           true,
	"unless":         true,
	"define-command": true,
	"define-syntax":  true,
	"syntax-rules":   true,
	"syntax-case":    true,
	"case":           true,
	"do":             true,
}

func indentNormalizeTabWidth(tabWidth int) int {
	if tabWidth <= 0 {
		return 4
	}
	return tabWidth
}

func indentLeadingWhitespace(s string) string {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return s[:i]
}

func indentStep(tabWidth int, useTabs bool) string {
	if useTabs {
		return "\t"
	}
	return strings.Repeat(" ", tabWidth)
}

func indentVisualCols(s string, tabWidth int) int {
	col := 0
	for _, r := range s {
		if r == '\t' {
			col += tabWidth - (col % tabWidth)
		} else {
			col++
		}
	}
	return col
}

func indentMakeString(cols int, tabWidth int, useTabs bool) string {
	if cols <= 0 {
		return ""
	}
	if !useTabs {
		return strings.Repeat(" ", cols)
	}
	return strings.Repeat("\t", cols/tabWidth) + strings.Repeat(" ", cols%tabWidth)
}

func indentDedentOneLevel(ws string, tabWidth int) string {
	if ws == "" {
		return ""
	}
	if strings.HasSuffix(ws, "\t") {
		return ws[:len(ws)-1]
	}
	target := indentVisualCols(ws, tabWidth) - tabWidth
	if target <= 0 {
		return ""
	}
	for len(ws) > 0 && indentVisualCols(ws, tabWidth) > target {
		ws = ws[:len(ws)-1]
	}
	if rem := target - indentVisualCols(ws, tabWidth); rem > 0 {
		ws += strings.Repeat(" ", rem)
	}
	return ws
}

func indentStripLineComment(s, marker string, allowSingleQuoteString bool) string {
	inSingle := false
	inDouble := false
	inBacktick := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			escaped = false
			continue
		}
		if (inSingle || inDouble) && c == '\\' {
			escaped = true
			continue
		}
		if !inSingle && !inDouble && c == '`' {
			inBacktick = !inBacktick
			continue
		}
		if inBacktick {
			continue
		}
		if !inDouble && c == '\'' {
			if allowSingleQuoteString {
				inSingle = !inSingle
				continue
			}
			// Handle single-character literals like '/' or '\'' without tripping on Rust lifetimes like 'a.
			if i+2 < len(s) && s[i+1] != '\\' && s[i+2] == '\'' {
				i += 2
				continue
			}
			if i+3 < len(s) && s[i+1] == '\\' && s[i+3] == '\'' {
				i += 3
				continue
			}
			continue
		}
		if !inSingle && c == '"' {
			inDouble = !inDouble
			continue
		}
		if !inSingle && !inDouble && strings.HasPrefix(s[i:], marker) {
			return s[:i]
		}
	}
	return s
}

func indentPrevNonEmptyLine(buf *Buffer, line int) (int, bool) {
	for l := line - 1; l >= 0; l-- {
		if strings.TrimSpace(buf.Line(l)) != "" {
			return l, true
		}
	}
	return -1, false
}

type schemeOpenParen struct {
	ch      byte
	line    int
	col     int
	byteIdx int
}

func isSchemeIndentDelim(b byte) bool {
	return b == ' ' || b == '\t' || b == '(' || b == ')' || b == '[' || b == ']' || b == '"' || b == ';'
}

func computeSchemeIndent(buf *Buffer, line int, tabWidth int, useTabs bool) string {
	startLine := line - schemeIndentLookbackLines
	if startLine < 0 {
		startLine = 0
	}

	var stack []schemeOpenParen
	inString := false
	blockCommentDepth := 0

	for l := startLine; l < line; l++ {
		text := buf.Line(l)
		col := 0
		escaped := false
		for i := 0; i < len(text); {
			b := text[i]
			if blockCommentDepth > 0 {
				if b == '#' && i+1 < len(text) && text[i+1] == '|' {
					blockCommentDepth++
					i += 2
					col += 2
					continue
				}
				if b == '|' && i+1 < len(text) && text[i+1] == '#' {
					blockCommentDepth--
					i += 2
					col += 2
					continue
				}
				r, sz := utf8.DecodeRuneInString(text[i:])
				if r == '\t' {
					col += tabWidth - (col % tabWidth)
				} else {
					col++
				}
				i += sz
				continue
			}

			if inString {
				if escaped {
					escaped = false
				} else if b == '\\' {
					escaped = true
				} else if b == '"' {
					inString = false
				}
				r, sz := utf8.DecodeRuneInString(text[i:])
				if r == '\t' {
					col += tabWidth - (col % tabWidth)
				} else {
					col++
				}
				i += sz
				continue
			}

			// Outside string and block comments.
			if b == ';' {
				break
			}
			if b == '#' && i+1 < len(text) {
				next := text[i+1]
				if next == '|' {
					blockCommentDepth++
					i += 2
					col += 2
					continue
				}
				if next == '\\' {
					// Scheme character literal: #\x, #\(, #\), #\space, etc.
					i += 2
					col += 2
					if i < len(text) {
						_, sz := utf8.DecodeRuneInString(text[i:])
						i += sz
						col++
						for i < len(text) && !isSchemeIndentDelim(text[i]) {
							_, sz = utf8.DecodeRuneInString(text[i:])
							i += sz
							col++
						}
					}
					continue
				}
			}
			if b == '"' {
				inString = true
				i++
				col++
				continue
			}
			if b == '(' || b == '[' {
				stack = append(stack, schemeOpenParen{
					ch:      b,
					line:    l,
					col:     col,
					byteIdx: i,
				})
				i++
				col++
				continue
			}
			if b == ')' || b == ']' {
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				i++
				col++
				continue
			}

			r, sz := utf8.DecodeRuneInString(text[i:])
			if r == '\t' {
				col += tabWidth - (col % tabWidth)
			} else {
				col++
			}
			i += sz
		}
	}

	if len(stack) == 0 {
		return ""
	}

	top := stack[len(stack)-1]
	lineText := buf.Line(top.line)
	idx := top.byteIdx + 1
	col := top.col + 1

	// Skip spaces/tabs immediately after '('.
	for idx < len(lineText) && (lineText[idx] == ' ' || lineText[idx] == '\t') {
		if lineText[idx] == '\t' {
			col += tabWidth - (col % tabWidth)
		} else {
			col++
		}
		idx++
	}

	// Nothing (or only a comment) follows '(' on its line.
	if idx >= len(lineText) || lineText[idx] == ';' {
		return indentMakeString(top.col+1, tabWidth, useTabs)
	}

	// If another list/bracket starts right after '(' (e.g., let bindings / cond clauses),
	// align directly under that first sub-element.
	if lineText[idx] == '(' || lineText[idx] == '[' {
		return indentMakeString(col, tabWidth, useTabs)
	}

	// Read head token.
	headStart := idx
	headCol := col
	for idx < len(lineText) && !isSchemeIndentDelim(lineText[idx]) {
		_, sz := utf8.DecodeRuneInString(lineText[idx:])
		idx += sz
		col++
	}
	head := lineText[headStart:idx]

	if schemeSpecialForms[head] {
		return indentMakeString(top.col+2, tabWidth, useTabs)
	}

	// Regular function call: check if there is an argument on the same line.
	for idx < len(lineText) && (lineText[idx] == ' ' || lineText[idx] == '\t') {
		if lineText[idx] == '\t' {
			col += tabWidth - (col % tabWidth)
		} else {
			col++
		}
		idx++
	}
	if idx < len(lineText) && lineText[idx] != ';' && lineText[idx] != ')' && lineText[idx] != ']' {
		// Align under first argument on the same line.
		return indentMakeString(col, tabWidth, useTabs)
	}
	// No argument on the same line (or head was empty): use parenCol + 2.
	_ = headCol
	return indentMakeString(top.col+2, tabWidth, useTabs)
}

// ComputeAutoIndent computes the appropriate leading indentation string for line
// in buf according to mode, tabWidth, and useTabs.
func ComputeAutoIndent(buf *Buffer, mode string, line int, tabWidth int, useTabs bool) string {
	if buf == nil || line <= 0 || line >= buf.LineCount() {
		return ""
	}
	tabWidth = indentNormalizeTabWidth(tabWidth)

	switch mode {
	case "scheme-mode":
		return computeSchemeIndent(buf, line, tabWidth, useTabs)

	case "go-mode", "c-mode", "cpp-mode", "rust-mode", "js-mode", "ts-mode":
		prevIdx, ok := indentPrevNonEmptyLine(buf, line)
		if !ok {
			return ""
		}
		prevLine := buf.Line(prevIdx)
		indent := indentLeadingWhitespace(prevLine)
		allowSingleQuote := mode == "js-mode" || mode == "ts-mode"
		prevTrim := strings.TrimSpace(indentStripLineComment(prevLine, "//", allowSingleQuote))
		if len(prevTrim) > 0 {
			last := prevTrim[len(prevTrim)-1]
			if last == '{' || last == '(' || last == ':' {
				indent += indentStep(tabWidth, useTabs)
			}
		}
		curTrim := strings.TrimSpace(buf.Line(line))
		if len(curTrim) > 0 {
			first := curTrim[0]
			if first == '}' || first == ')' || first == ']' {
				indent = indentDedentOneLevel(indent, tabWidth)
			}
		}
		return indent

	case "python-mode":
		prevIdx, ok := indentPrevNonEmptyLine(buf, line)
		if !ok {
			return ""
		}
		prevLine := buf.Line(prevIdx)
		indent := indentLeadingWhitespace(prevLine)
		prevTrim := strings.TrimSpace(indentStripLineComment(prevLine, "#", true))
		if strings.HasSuffix(prevTrim, ":") {
			indent += indentStep(tabWidth, useTabs)
		}
		return indent

	default:
		prevIdx, ok := indentPrevNonEmptyLine(buf, line)
		if !ok {
			return ""
		}
		return indentLeadingWhitespace(buf.Line(prevIdx))
	}
}

// IndentLine replaces line's leading whitespace with the indentation computed by
// ComputeAutoIndent and returns the byte offset of the first non-whitespace
// character on line (lineStart + len(indent)).
func IndentLine(buf *Buffer, mode string, line int, tabWidth int, useTabs bool) int {
	if buf == nil || line < 0 || line >= buf.LineCount() {
		return 0
	}
	start, _ := buf.LineBounds(line)
	oldWS := indentLeadingWhitespace(buf.Line(line))
	if buf.ReadOnly() {
		return start + len(oldWS)
	}
	want := ComputeAutoIndent(buf, mode, line, tabWidth, useTabs)
	if want != oldWS {
		buf.BeginUndoGroup()
		if len(oldWS) > 0 {
			buf.Delete(start, len(oldWS))
		}
		if len(want) > 0 {
			buf.Insert(start, want)
		}
		buf.EndUndoGroup()
	}
	return start + len(want)
}

// IndentRegion indents all non-empty lines spanned by byte offsets [startOff, endOff]
// inside a single undo group and returns the number of lines indented.
func IndentRegion(buf *Buffer, mode string, startOff, endOff, tabWidth int, useTabs bool) int {
	if buf == nil || buf.ReadOnly() {
		return 0
	}
	total := buf.Len()
	startOff = clampOffset(startOff, total)
	endOff = clampOffset(endOff, total)
	if startOff > endOff {
		startOff, endOff = endOff, startOff
	}
	startLine := buf.OffsetToLine(startOff)
	endLine := buf.OffsetToLine(endOff)
	if endOff > startOff {
		if ch, ok := buf.byteAt(endOff - 1); ok && ch == '\n' && endLine > startLine {
			endLine--
		}
	}

	buf.BeginUndoGroup()
	defer buf.EndUndoGroup()

	count := 0
	for line := startLine; line <= endLine; line++ {
		text := buf.Line(line)
		if strings.TrimSpace(text) == "" {
			if len(text) > 0 {
				start, _ := buf.LineBounds(line)
				buf.Delete(start, len(text))
			}
			continue
		}
		IndentLine(buf, mode, line, tabWidth, useTabs)
		count++
	}
	return count
}

// --- Auto-Pair (electric-pair-mode) ---

func autoPairMatchingClose(open rune) (rune, bool) {
	switch open {
	case '(':
		return ')', true
	case '[':
		return ']', true
	case '{':
		return '}', true
	default:
		return 0, false
	}
}

func isEmptyAutoPair(left, right rune) bool {
	return (left == '(' && right == ')') ||
		(left == '[' && right == ']') ||
		(left == '{' && right == '}') ||
		(left == '"' && right == '"')
}

func autoPairPrecedingBackslashes(buf *Buffer, pos int) int {
	count := 0
	for p := pos; p > 0; {
		r, sz, ok := buf.prevRuneAt(p)
		if !ok || r != '\\' {
			break
		}
		count++
		p -= sz
	}
	return count
}

func autoPairPrecedingBackslashesString(text string, pos int) int {
	count := 0
	for p := pos; p > 0; {
		r, sz := utf8.DecodeLastRuneInString(text[:p])
		if sz == 0 || r != '\\' {
			break
		}
		count++
		p -= sz
	}
	return count
}

func decideAutoPairInsert(prevR rune, hasPrev bool, prevBackslashes int, nextR rune, nextSz int, hasNext bool, pos int, r rune) (insert string, newPos int, handled bool) {
	if closeR, isOpen := autoPairMatchingClose(r); isOpen {
		if hasNext && isWordRune(nextR) {
			return "", pos, false
		}
		return string([]rune{r, closeR}), pos + utf8.RuneLen(r), true
	}

	switch r {
	case ')', ']', '}':
		if hasNext && nextR == r {
			return "", pos + nextSz, true
		}
		return "", pos, false

	case '"':
		if prevBackslashes%2 == 1 {
			return "", pos, false
		}
		if hasNext && nextR == '"' {
			return "", pos + nextSz, true
		}
		if hasPrev && (prevR == '\\' || isWordRune(prevR)) {
			return "", pos, false
		}
		return `""`, pos + 1, true
	}

	return "", pos, false
}

// AutoPairInsert handles electric-pair-mode insertion at buf.Point():
//   - '(', '[', '{': inserts matching pair and places point between them unless next rune is alphanumeric.
//   - ')', ']', '}': skips over the closing delimiter if next rune already equals r.
//   - '"': skips over '"' if next rune is '"' (and not escaped), otherwise inserts `""`
//     when not immediately preceded by '\' or an alphanumeric rune.
//
// Returns handled=true when the keystroke was handled and caller should not insert r normally.
func AutoPairInsert(buf *Buffer, r rune) (handled bool) {
	if buf == nil || buf.ReadOnly() {
		return false
	}
	pos := buf.Point()
	nextR, nextSz, hasNext := buf.runeAt(pos)
	prevR, _, hasPrev := buf.prevRuneAt(pos)
	insert, newPos, ok := decideAutoPairInsert(prevR, hasPrev, autoPairPrecedingBackslashes(buf, pos), nextR, nextSz, hasNext, pos, r)
	if !ok {
		return false
	}
	if insert != "" {
		buf.BeginUndoGroup()
		buf.Insert(pos, insert)
		buf.EndUndoGroup()
	}
	buf.SetPoint(newPos)
	return true
}

// AutoPairInsertString applies the same electric-pair-mode insertion/skip rules to a single-line string and cursor offset.
func AutoPairInsertString(text string, cursor int, r rune) (string, int, bool) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(text) {
		cursor = len(text)
	}
	var nextR rune
	var nextSz int
	hasNext := cursor < len(text)
	if hasNext {
		nextR, nextSz = utf8.DecodeRuneInString(text[cursor:])
	}
	var prevR rune
	hasPrev := cursor > 0
	if hasPrev {
		prevR, _ = utf8.DecodeLastRuneInString(text[:cursor])
	}
	insert, newPos, ok := decideAutoPairInsert(prevR, hasPrev, autoPairPrecedingBackslashesString(text, cursor), nextR, nextSz, hasNext, cursor, r)
	if !ok {
		return text, cursor, false
	}
	if insert != "" {
		text = text[:cursor] + insert + text[cursor:]
	}
	return text, newPos, true
}

// AutoPairBackspace deletes both delimiters in a single undo group when point sits
// immediately between an empty pair: (), [], {}, or "".
func AutoPairBackspace(buf *Buffer) (handled bool) {
	if buf == nil || buf.ReadOnly() {
		return false
	}
	pos := buf.Point()
	prevR, prevSz, hasPrev := buf.prevRuneAt(pos)
	nextR, nextSz, hasNext := buf.runeAt(pos)
	if !hasPrev || !hasNext || !isEmptyAutoPair(prevR, nextR) {
		return false
	}
	buf.BeginUndoGroup()
	buf.Delete(pos-prevSz, prevSz+nextSz)
	buf.EndUndoGroup()
	return true
}

// AutoPairBackspaceString deletes both empty pair delimiters around cursor inside text.
func AutoPairBackspaceString(text string, cursor int) (string, int, bool) {
	if cursor <= 0 || cursor >= len(text) {
		return text, cursor, false
	}
	prevR, prevSz := utf8.DecodeLastRuneInString(text[:cursor])
	nextR, nextSz := utf8.DecodeRuneInString(text[cursor:])
	if prevSz == 0 || nextSz == 0 || !isEmptyAutoPair(prevR, nextR) {
		return text, cursor, false
	}
	return text[:cursor-prevSz] + text[cursor+nextSz:], cursor - prevSz, true
}

// --- Disk External Change Detection ---

// FileStamp captures a file's modification time and size for external change detection.
type FileStamp struct {
	ModTime time.Time
	Size    int64
	Valid   bool
}

// StatFileStamp queries path on disk and returns a FileStamp.
// Returns FileStamp{Valid: false} if path is empty or cannot be stat'd.
func StatFileStamp(path string) FileStamp {
	if path == "" {
		return FileStamp{}
	}
	info, err := os.Stat(path)
	if err != nil {
		return FileStamp{}
	}
	return FileStamp{
		ModTime: info.ModTime(),
		Size:    info.Size(),
		Valid:   true,
	}
}

// HasFileChangedOnDisk reports whether path on disk differs from prev.
// Returns false when prev is invalid or path is empty; returns true if the file
// was modified (ModTime or Size differs) or removed since prev was recorded.
func HasFileChangedOnDisk(path string, prev FileStamp) bool {
	if !prev.Valid || path == "" {
		return false
	}
	cur := StatFileStamp(path)
	if !cur.Valid {
		return true
	}
	return !cur.ModTime.Equal(prev.ModTime) || cur.Size != prev.Size
}
