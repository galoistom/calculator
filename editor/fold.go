package editor

import (
	"sort"
	"strings"
)

// FoldRange represents a foldable line region where StartLine is the header
// line (kept visible) and lines (StartLine+1)..EndLine are hidden when folded.
type FoldRange struct {
	StartLine int
	EndLine   int
}

// DetectFoldRanges returns sorted foldable ranges for buf based on mode.
// Brace-based modes (Go, C, C++, JS, TS, Rust, Java, CSS) fold balanced `{`..`}`
// blocks spanning multiple lines; other modes (Python, YAML, Org, Markdown,
// Scheme, etc.) fall back to indentation-based folding.
func DetectFoldRanges(buf *Buffer, mode string) []FoldRange {
	if buf == nil {
		return nil
	}
	lineCount := buf.LineCount()
	if lineCount <= 1 {
		return nil
	}
	lines := make([]string, lineCount)
	for i := 0; i < lineCount; i++ {
		lines[i] = buf.Line(i)
	}

	var ranges []FoldRange
	if isBraceFoldMode(mode) {
		ranges = detectBraceFolds(lines)
	} else {
		ranges = detectIndentFolds(lines)
	}
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].StartLine != ranges[j].StartLine {
			return ranges[i].StartLine < ranges[j].StartLine
		}
		return ranges[i].EndLine > ranges[j].EndLine
	})
	return ranges
}

func isBraceFoldMode(mode string) bool {
	m := strings.ToLower(strings.TrimSpace(mode))
	m = strings.TrimSuffix(m, "-mode")
	switch m {
	case "go", "golang", "c", "cpp", "c++", "cc", "cxx", "h", "hpp",
		"js", "javascript", "jsx", "ts", "typescript", "tsx",
		"rust", "rs", "java", "css", "scss", "less":
		return true
	default:
		return false
	}
}

func detectBraceFolds(lines []string) []FoldRange {
	var stack []int
	var ranges []FoldRange

	inBlockComment := false
	for lineIdx, line := range lines {
		inSingle := false
		inDouble := false
		inBacktick := false
		escaped := false

		for i := 0; i < len(line); i++ {
			ch := line[i]
			if inBlockComment {
				if ch == '*' && i+1 < len(line) && line[i+1] == '/' {
					inBlockComment = false
					i++
				}
				continue
			}
			if inSingle {
				if escaped {
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
					continue
				}
				if ch == '\'' {
					inSingle = false
				}
				continue
			}
			if inDouble {
				if escaped {
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
					continue
				}
				if ch == '"' {
					inDouble = false
				}
				continue
			}
			if inBacktick {
				if ch == '`' {
					inBacktick = false
				}
				continue
			}
			if ch == '/' && i+1 < len(line) {
				if line[i+1] == '/' {
					break // rest of line is line comment
				}
				if line[i+1] == '*' {
					inBlockComment = true
					i++
					continue
				}
			}
			switch ch {
			case '\'':
				inSingle = true
			case '"':
				inDouble = true
			case '`':
				inBacktick = true
			case '{':
				stack = append(stack, lineIdx)
			case '}':
				if len(stack) > 0 {
					start := stack[len(stack)-1]
					stack = stack[:len(stack)-1]
					if lineIdx > start {
						ranges = append(ranges, FoldRange{
							StartLine: start,
							EndLine:   lineIdx,
						})
					}
				}
			}
		}
	}
	return ranges
}

func leadingIndent(s string) (indent int, blank bool) {
	col := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ' ':
			col++
		case '\t':
			col += 4 - (col % 4)
		case '\r':
			continue
		default:
			return col, false
		}
	}
	return 0, true
}

func detectIndentFolds(lines []string) []FoldRange {
	n := len(lines)
	indents := make([]int, n)
	blanks := make([]bool, n)
	for i, line := range lines {
		indents[i], blanks[i] = leadingIndent(line)
	}

	var ranges []FoldRange
	for i := 0; i < n; i++ {
		if blanks[i] {
			continue
		}
		base := indents[i]
		lastChild := -1
		for j := i + 1; j < n; j++ {
			if blanks[j] {
				continue
			}
			if indents[j] > base {
				lastChild = j
			} else {
				break
			}
		}
		if lastChild > i {
			ranges = append(ranges, FoldRange{
				StartLine: i,
				EndLine:   lastChild,
			})
		}
	}
	return ranges
}

// FoldState tracks currently collapsed FoldRanges for a single buffer.
type FoldState struct {
	collapsed map[int]FoldRange // keyed by StartLine
}

// NewFoldState returns an initialized empty FoldState.
func NewFoldState() *FoldState {
	return &FoldState{
		collapsed: make(map[int]FoldRange),
	}
}

func (f *FoldState) ensureInit() {
	if f.collapsed == nil {
		f.collapsed = make(map[int]FoldRange)
	}
}

// ToggleAt toggles folding for the innermost FoldRange covering line.
// Returns (true, true) if collapsed, (true, false) if expanded, or
// (false, false) if no foldable range covers line.
func (f *FoldState) ToggleAt(line int, ranges []FoldRange) (toggled bool, collapsed bool) {
	if f == nil {
		return false, false
	}
	f.ensureInit()

	// Find innermost range covering line.
	bestIdx := -1
	bestSpan := 0
	for i, r := range ranges {
		if r.EndLine <= r.StartLine {
			continue
		}
		if line >= r.StartLine && line <= r.EndLine {
			span := r.EndLine - r.StartLine
			if bestIdx < 0 || span < bestSpan {
				bestIdx = i
				bestSpan = span
			}
		}
	}
	if bestIdx < 0 {
		return false, false
	}
	target := ranges[bestIdx]
	if _, exists := f.collapsed[target.StartLine]; exists {
		delete(f.collapsed, target.StartLine)
		return true, false
	}
	f.collapsed[target.StartLine] = target
	return true, true
}

// CollapseAll collapses all provided foldable ranges.
func (f *FoldState) CollapseAll(ranges []FoldRange) {
	if f == nil {
		return
	}
	f.ensureInit()
	for _, r := range ranges {
		if r.EndLine > r.StartLine {
			f.collapsed[r.StartLine] = r
		}
	}
}

// ExpandAll expands all currently collapsed ranges.
func (f *FoldState) ExpandAll() {
	if f == nil || len(f.collapsed) == 0 {
		return
	}
	f.collapsed = make(map[int]FoldRange)
}

// IsLineHidden reports whether line is hidden inside any collapsed fold range.
// A range's StartLine itself remains visible.
func (f *FoldState) IsLineHidden(line int) bool {
	if f == nil || len(f.collapsed) == 0 {
		return false
	}
	for _, r := range f.collapsed {
		if line > r.StartLine && line <= r.EndLine {
			return true
		}
	}
	return false
}

// FoldSummaryAt reports how many lines are hidden directly under a collapsed
// fold starting at line, suitable for rendering "... (N lines)".
func (f *FoldState) FoldSummaryAt(line int) (hiddenCount int, ok bool) {
	if f == nil || len(f.collapsed) == 0 {
		return 0, false
	}
	r, exists := f.collapsed[line]
	if !exists || r.EndLine <= r.StartLine {
		return 0, false
	}
	return r.EndLine - r.StartLine, true
}

// CollapsedCount returns the number of currently collapsed fold headers.
func (f *FoldState) CollapsedCount() int {
	if f == nil {
		return 0
	}
	return len(f.collapsed)
}
