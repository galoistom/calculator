package editor

import "strings"

// CommentSyntax defines the line and/or block comment delimiters for a major mode.
type CommentSyntax struct {
	Line       string
	BlockStart string
	BlockEnd   string
}

// CommentSyntaxForMode returns the comment delimiters for a canonical mode name
// matching DetectMode in lang.go.
func CommentSyntaxForMode(mode string) (CommentSyntax, bool) {
	switch mode {
	case "go-mode", "c-mode", "cpp-mode", "js-mode", "ts-mode", "rust-mode", "java-mode", "swift-mode":
		return CommentSyntax{Line: "//", BlockStart: "/*", BlockEnd: "*/"}, true
	case "scheme-mode", "lisp-mode", "ini-mode":
		return CommentSyntax{Line: ";"}, true
	case "python-mode", "sh-mode", "yaml-mode", "toml-mode", "makefile-mode":
		return CommentSyntax{Line: "#"}, true
	case "sql-mode", "lua-mode":
		return CommentSyntax{Line: "--"}, true
	case "html-mode", "xml-mode":
		return CommentSyntax{BlockStart: "<!--", BlockEnd: "-->"}, true
	case "css-mode":
		return CommentSyntax{BlockStart: "/*", BlockEnd: "*/"}, true
	default:
		return CommentSyntax{}, false
	}
}

// leadingIndentLen returns the byte length of leading spaces and tabs in s.
func leadingIndentLen(s string) int {
	i := 0
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

// commonPrefix returns the longest common byte prefix of a and b.
func commonPrefix(a, b string) string {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	i := 0
	for i < n && a[i] == b[i] {
		i++
	}
	return a[:i]
}

// ToggleCommentLines comments or uncomments all non-blank lines in [startLine, endLine]
// (0-based, inclusive) inside a single undo group. It returns the number of lines modified.
func ToggleCommentLines(buf *Buffer, startLine, endLine int, syntax CommentSyntax) int {
	if buf == nil || buf.ReadOnly() {
		return 0
	}
	if syntax.Line == "" && (syntax.BlockStart == "" || syntax.BlockEnd == "") {
		return 0
	}
	lineCount := buf.LineCount()
	if lineCount == 0 {
		return 0
	}
	if startLine > endLine {
		startLine, endLine = endLine, startLine
	}
	if startLine < 0 {
		startLine = 0
	}
	if endLine >= lineCount {
		endLine = lineCount - 1
	}
	if startLine > endLine {
		return 0
	}

	buf.BeginUndoGroup()
	defer buf.EndUndoGroup()

	if syntax.Line != "" {
		return toggleLineComments(buf, startLine, endLine, syntax.Line)
	}
	return toggleBlockComments(buf, startLine, endLine, syntax.BlockStart, syntax.BlockEnd)
}

func toggleLineComments(buf *Buffer, startLine, endLine int, linePrefix string) int {
	hasNonBlank := false
	allCommented := true
	commonIndent := ""
	firstIndent := true

	for line := startLine; line <= endLine; line++ {
		text := buf.Line(line)
		if strings.TrimSpace(text) == "" {
			continue
		}
		hasNonBlank = true
		wsLen := leadingIndentLen(text)
		indent := text[:wsLen]
		if firstIndent {
			commonIndent = indent
			firstIndent = false
		} else {
			commonIndent = commonPrefix(commonIndent, indent)
		}
		if !strings.HasPrefix(text[wsLen:], linePrefix) {
			allCommented = false
		}
	}
	if !hasNonBlank {
		return 0
	}

	modified := 0
	prefixLen := len(linePrefix)
	insertText := linePrefix + " "
	insertCol := len(commonIndent)

	for line := endLine; line >= startLine; line-- {
		text := buf.Line(line)
		if strings.TrimSpace(text) == "" {
			continue
		}
		lineStart, _ := buf.LineBounds(line)
		if allCommented {
			wsLen := leadingIndentLen(text)
			delLen := prefixLen
			if wsLen+delLen < len(text) && text[wsLen+delLen] == ' ' {
				delLen++
			}
			buf.Delete(lineStart+wsLen, delLen)
		} else {
			buf.Insert(lineStart+insertCol, insertText)
		}
		modified++
	}
	return modified
}

func toggleBlockComments(buf *Buffer, startLine, endLine int, blockStart, blockEnd string) int {
	first := -1
	last := -1
	for line := startLine; line <= endLine; line++ {
		if strings.TrimSpace(buf.Line(line)) != "" {
			if first < 0 {
				first = line
			}
			last = line
		}
	}
	if first < 0 {
		return 0
	}

	firstLine := buf.Line(first)
	lastLine := buf.Line(last)
	firstWS := leadingIndentLen(firstLine)
	lastTrimEnd := len(strings.TrimRight(lastLine, " \t"))
	firstStart, _ := buf.LineBounds(first)
	lastStart, _ := buf.LineBounds(last)

	isWrapped := false
	if first == last {
		inner := firstLine[firstWS:lastTrimEnd]
		isWrapped = len(inner) >= len(blockStart)+len(blockEnd) &&
			strings.HasPrefix(inner, blockStart) &&
			strings.HasSuffix(inner, blockEnd)
	} else {
		isWrapped = strings.HasPrefix(firstLine[firstWS:], blockStart) &&
			strings.HasSuffix(lastLine[:lastTrimEnd], blockEnd)
	}

	if isWrapped {
		// Delete end delimiter first so start offsets remain valid.
		endDelStart := lastStart + lastTrimEnd - len(blockEnd)
		endDelLen := len(blockEnd)
		if endDelStart > lastStart && lastLine[endDelStart-lastStart-1] == ' ' {
			// Avoid overlapping blockStart on single-line comments like "/* */".
			if first != last || endDelStart-1 >= firstStart+firstWS+len(blockStart) {
				endDelStart--
				endDelLen++
			}
		}
		buf.Delete(endDelStart, endDelLen)

		startDelStart := firstStart + firstWS
		startDelLen := len(blockStart)
		if firstWS+startDelLen < len(firstLine) && firstLine[firstWS+startDelLen] == ' ' {
			// Re-check against endDelStart on single-line comments so we don't eat into deleted bytes.
			if first != last || startDelStart+startDelLen+1 <= endDelStart {
				startDelLen++
			}
		}
		buf.Delete(startDelStart, startDelLen)
	} else {
		// Insert end delimiter first so start offsets remain valid.
		buf.Insert(lastStart+lastTrimEnd, " "+blockEnd)
		buf.Insert(firstStart+firstWS, blockStart+" ")
	}

	if first == last {
		return 1
	}
	return 2
}

// ToggleCommentCurrentLine toggles the comment on the buffer's current line.
func ToggleCommentCurrentLine(buf *Buffer, syntax CommentSyntax) int {
	if buf == nil {
		return 0
	}
	line := buf.OffsetToLine(buf.Point())
	return ToggleCommentLines(buf, line, line, syntax)
}

// ToggleCommentSelectionOrLine toggles comments on the active mark region if mark is active
// and non-empty, otherwise toggles the current line.
func ToggleCommentSelectionOrLine(buf *Buffer, syntax CommentSyntax) int {
	if buf == nil {
		return 0
	}
	start, end, ok := buf.Region()
	if !ok || start == end {
		return ToggleCommentCurrentLine(buf, syntax)
	}
	startLine := buf.OffsetToLine(start)
	endLine := buf.OffsetToLine(end)
	// When selection ends right after a newline, don't include the untouched following line.
	if end > start && buf.ReadAt(end-1, 1) == "\n" {
		endLine = buf.OffsetToLine(end - 1)
	}
	return ToggleCommentLines(buf, startLine, endLine, syntax)
}
