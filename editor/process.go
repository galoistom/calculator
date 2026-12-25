package editor

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrProcessUnsupported is returned on platforms without subprocess execution (e.g. js/wasm).
var ErrProcessUnsupported = errors.New("process execution is not supported on this platform")

// ProcessEvent describes a streamed chunk or completion notification from an AsyncProcess.
type ProcessEvent struct {
	ID       int
	Chunk    []byte
	Done     bool
	ExitCode int
	Err      error
	Duration time.Duration
}

// AppendANSIOutput parses raw ANSI output via ParseANSI and appends both plain text
// and per-line Span styles onto buf, preserving existing buf.ANSIStyles() and
// handling partial lines without a trailing newline cleanly.
func AppendANSIOutput(buf *Buffer, raw []byte) {
	if buf == nil || len(raw) == 0 {
		return
	}
	plain, newStyles := ParseANSI(raw)
	appendParsedANSI(buf, plain, newStyles)
}

// AppendANSIStreamOutput incrementally decodes streaming ANSI bytes using parser and
// appends plain text plus per-line Span styles onto buf across chunk boundaries.
func AppendANSIStreamOutput(buf *Buffer, parser *ANSIStreamParser, raw []byte) {
	if buf == nil || len(raw) == 0 {
		return
	}
	if parser == nil {
		AppendANSIOutput(buf, raw)
		return
	}
	plain, newStyles := parser.Feed(raw)
	appendParsedANSI(buf, plain, newStyles)
}

// FlushANSIStreamOutput releases any pending partial escape bytes in parser onto buf.
func FlushANSIStreamOutput(buf *Buffer, parser *ANSIStreamParser) {
	if buf == nil || parser == nil {
		return
	}
	plain, newStyles := parser.Flush()
	appendParsedANSI(buf, plain, newStyles)
}

func appendParsedANSI(buf *Buffer, plain string, newStyles [][]Span) {
	if buf == nil || plain == "" {
		return
	}

	oldLastLine := buf.LineCount() - 1
	oldLastLineLen := buf.LineLen(oldLastLine)

	wasRO := buf.ReadOnly()
	if wasRO {
		buf.SetReadOnly(false)
		defer buf.SetReadOnly(true)
	}
	buf.Insert(buf.Len(), plain)

	styles := buf.ANSIStyles()
	if len(styles) > oldLastLine+1 {
		styles = styles[:oldLastLine+1]
	}
	for len(styles) < oldLastLine+1 {
		styles = append(styles, nil)
	}

	if len(newStyles) > 0 && len(newStyles[0]) > 0 {
		styles[oldLastLine] = appendShiftedSpans(styles[oldLastLine], newStyles[0], oldLastLineLen)
	}
	if len(newStyles) > 1 {
		styles = append(styles, newStyles[1:]...)
	}
	buf.SetANSIStyles(styles)
}

func appendShiftedSpans(dst, src []Span, delta int) []Span {
	if len(src) == 0 {
		return dst
	}
	out := make([]Span, len(dst), len(dst)+len(src))
	copy(out, dst)
	for _, sp := range src {
		shifted := Span{
			Start: sp.Start + delta,
			End:   sp.End + delta,
			FG:    sp.FG,
			BG:    sp.BG,
			Attr:  sp.Attr,
		}
		if len(out) > 0 {
			prev := &out[len(out)-1]
			if prev.End == shifted.Start && prev.FG == shifted.FG && prev.BG == shifted.BG && prev.Attr == shifted.Attr {
				prev.End = shifted.End
				continue
			}
		}
		out = append(out, shifted)
	}
	return out
}

// ErrorLoc represents a parsed file/line/column diagnostic location from a
// compilation or grep output buffer.
type ErrorLoc struct {
	CompileLine int    // 0-based line index in *compilation* / *grep*
	File        string // resolved file path
	Line        int    // 1-based line number in target file
	Col         int    // 1-based column number in target file (1 if omitted)
	Message     string // trailing diagnostic/matched text
}

// ParseErrorLine parses a single line of compilation, grep, Rust, or Python traceback
// output into an ErrorLoc. Relative paths are stripped of leading "./" and resolved
// against baseDir.
func ParseErrorLine(compileLine int, lineText, baseDir string) (ErrorLoc, bool) {
	if strings.ContainsRune(lineText, '\x1b') {
		lineText, _ = ParseANSI([]byte(lineText))
	}
	trimmed := strings.TrimSpace(lineText)
	if trimmed == "" {
		return ErrorLoc{}, false
	}

	// 1. Python traceback format: File "/path/file.py", line 42[, in func]
	if loc, ok := parsePythonTracebackLine(compileLine, trimmed, baseDir); ok {
		return loc, true
	}

	// 2. Rust diagnostic pointer prefix: "--> path/to/file.rs:42:15"
	hasRustArrow := false
	if strings.HasPrefix(trimmed, "-->") {
		rest := strings.TrimSpace(trimmed[3:])
		if rest != "" {
			trimmed = rest
			hasRustArrow = true
		}
	}

	// 3. Standard GNU/Go/Rust/Clang/Scheme/grep format: file:line[:col][: message]
	return parseColonErrorLine(compileLine, trimmed, baseDir, hasRustArrow)
}

func parsePythonTracebackLine(compileLine int, trimmed, baseDir string) (ErrorLoc, bool) {
	const prefix = `File "`
	if !strings.HasPrefix(trimmed, prefix) {
		return ErrorLoc{}, false
	}
	rest := trimmed[len(prefix):]
	quoteIdx := strings.IndexByte(rest, '"')
	if quoteIdx <= 0 {
		return ErrorLoc{}, false
	}
	rawPath := rest[:quoteIdx]
	afterQuote := rest[quoteIdx+1:]
	const linePrefix = ", line "
	if !strings.HasPrefix(afterQuote, linePrefix) {
		return ErrorLoc{}, false
	}
	numPart := afterQuote[len(linePrefix):]
	digitsEnd := 0
	for digitsEnd < len(numPart) && numPart[digitsEnd] >= '0' && numPart[digitsEnd] <= '9' {
		digitsEnd++
	}
	if digitsEnd == 0 {
		return ErrorLoc{}, false
	}
	lineNum, err := strconv.Atoi(numPart[:digitsEnd])
	if err != nil || lineNum < 1 {
		return ErrorLoc{}, false
	}
	msg := strings.TrimSpace(numPart[digitsEnd:])
	msg = strings.TrimPrefix(msg, ",")
	msg = strings.TrimSpace(msg)

	resolved := resolveErrorPath(rawPath, baseDir)
	if resolved == "" {
		return ErrorLoc{}, false
	}

	return ErrorLoc{
		CompileLine: compileLine,
		File:        resolved,
		Line:        lineNum,
		Col:         1,
		Message:     msg,
	}, true
}

func parseColonErrorLine(compileLine int, trimmed, baseDir string, hasRustArrow bool) (ErrorLoc, bool) {
	// Skip Windows drive prefix (e.g. "C:\..." or "C:/...") when locating ":line".
	searchStart := 0
	if isWindowsDrivePath(trimmed) {
		searchStart = 2
	}

	relPos := strings.IndexByte(trimmed[searchStart:], ':')
	if relPos < 0 {
		return ErrorLoc{}, false
	}
	pos := searchStart + relPos
	rawPath := trimmed[:pos]
	if !isPlausibleErrorPath(rawPath) {
		return ErrorLoc{}, false
	}

	afterFirst := trimmed[pos+1:]
	lineDigits := scanASCIIUnsigned(afterFirst)
	if lineDigits == 0 {
		return ErrorLoc{}, false
	}
	lineNum, err := strconv.Atoi(afterFirst[:lineDigits])
	if err != nil || lineNum < 1 {
		return ErrorLoc{}, false
	}

	rest := afterFirst[lineDigits:]
	// Require ':', end-of-line, or whitespace right after line number.
	if len(rest) > 0 && rest[0] != ':' && rest[0] != ' ' && rest[0] != '\t' {
		return ErrorLoc{}, false
	}

	colNum := 1
	msg := ""
	hasTrailingColon := false

	if len(rest) == 0 {
		// Bare "file:line" (e.g. "--> src/main.rs:42" or "foo.go:42").
		if !hasRustArrow && !hasPathHint(rawPath) {
			return ErrorLoc{}, false
		}
	} else if rest[0] == ':' {
		hasTrailingColon = true
		afterLineColon := rest[1:]
		colDigits := scanASCIIUnsigned(afterLineColon)
		if colDigits > 0 {
			afterCol := afterLineColon[colDigits:]
			// Treat as column number ONLY when terminated by ':' or end-of-line,
			// so grep matches like "file.txt:10:2024 is a year" keep "2024 is a year" as Message.
			if len(afterCol) == 0 || afterCol[0] == ':' {
				if c, cErr := strconv.Atoi(afterLineColon[:colDigits]); cErr == nil && c >= 1 {
					colNum = c
					if len(afterCol) > 0 && afterCol[0] == ':' {
						msg = strings.TrimSpace(afterCol[1:])
					}
				} else {
					msg = strings.TrimSpace(afterLineColon)
				}
			} else {
				msg = strings.TrimSpace(afterLineColon)
			}
		} else {
			msg = strings.TrimSpace(afterLineColon)
		}
	} else {
		// Whitespace immediately after "file:line" without colon (e.g. "--> path:42 note").
		if !hasRustArrow && !hasPathHint(rawPath) {
			return ErrorLoc{}, false
		}
		msg = strings.TrimSpace(rest)
	}

	if !hasTrailingColon && !hasRustArrow && !hasPathHint(rawPath) {
		return ErrorLoc{}, false
	}

	resolved := resolveErrorPath(rawPath, baseDir)
	if resolved == "" {
		return ErrorLoc{}, false
	}

	return ErrorLoc{
		CompileLine: compileLine,
		File:        resolved,
		Line:        lineNum,
		Col:         colNum,
		Message:     msg,
	}, true
}

func scanASCIIUnsigned(s string) int {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isWindowsDrivePath(p string) bool {
	return len(p) >= 3 && isASCIIAlpha(p[0]) && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func hasPathHint(p string) bool {
	return strings.ContainsAny(p, `/\.`)
}

func isISODateHourPrefix(p string) bool {
	// Matches ISO-8601 date+hour prefixes like "2026-12-21T14".
	if len(p) != 13 {
		return false
	}
	if p[4] != '-' || p[7] != '-' || (p[10] != 'T' && p[10] != 't') {
		return false
	}
	return isAllDigits(p[0:4]) && isAllDigits(p[5:7]) && isAllDigits(p[8:10]) && isAllDigits(p[11:13])
}

func isPlausibleErrorPath(p string) bool {
	if p == "" {
		return false
	}
	if strings.Contains(p, "://") {
		return false
	}
	// Reject pure numbers (e.g. timestamps like "12:34:56") and ISO-8601 date-hour prefixes.
	if isAllDigits(p) || isISODateHourPrefix(p) {
		return false
	}
	// Reject whitespace in unquoted path unless it is an explicit Windows drive path.
	if strings.ContainsAny(p, " \t\r\n") && !isWindowsDrivePath(p) {
		return false
	}
	// Reject common non-path characters at start.
	if p[0] == '[' || p[0] == '(' || p[0] == '<' {
		return false
	}
	return true
}

func resolveErrorPath(rawPath, baseDir string) string {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return ""
	}
	// Keep Windows drive paths intact even when running on Unix hosts.
	if isWindowsDrivePath(p) {
		return p
	}
	if strings.HasPrefix(p, "~") {
		p = ExpandUserPath(p)
	}
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") {
		return filepath.Clean(p)
	}
	// Strip leading "./" or ".\" segments.
	for strings.HasPrefix(p, "./") || strings.HasPrefix(p, `.\`) {
		p = p[2:]
	}
	if p == "" {
		return ""
	}
	if baseDir != "" {
		base := ExpandUserPath(baseDir)
		joined := filepath.Join(base, p)
		if _, err := os.Stat(joined); err == nil {
			return joined
		}
		return joined
	}
	return filepath.Clean(p)
}

// ParseErrorLocations scans every line in buf and returns all parsed ErrorLoc entries
// in buffer line order.
func ParseErrorLocations(buf *Buffer, baseDir string) []ErrorLoc {
	if buf == nil {
		return nil
	}
	n := buf.LineCount()
	var locs []ErrorLoc
	for i := 0; i < n; i++ {
		if loc, ok := ParseErrorLine(i, buf.Line(i), baseDir); ok {
			locs = append(locs, loc)
		}
	}
	return locs
}

// NextError advances to the error location after currentIdx. Pass currentIdx < 0 to
// select the first error location.
func NextError(locs []ErrorLoc, currentIdx int) (ErrorLoc, int, bool) {
	if len(locs) == 0 {
		return ErrorLoc{}, -1, false
	}
	next := currentIdx + 1
	if currentIdx < 0 {
		next = 0
	}
	if next >= len(locs) {
		return ErrorLoc{}, -1, false
	}
	return locs[next], next, true
}

// PrevError moves to the error location before currentIdx.
func PrevError(locs []ErrorLoc, currentIdx int) (ErrorLoc, int, bool) {
	if len(locs) == 0 || currentIdx <= 0 {
		return ErrorLoc{}, -1, false
	}
	prev := currentIdx - 1
	if prev >= len(locs) {
		prev = len(locs) - 1
	}
	return locs[prev], prev, true
}

// ErrorAtLine returns the ErrorLoc matching compileLine (0-based) and its index in locs.
func ErrorAtLine(locs []ErrorLoc, compileLine int) (ErrorLoc, int, bool) {
	for i, loc := range locs {
		if loc.CompileLine == compileLine {
			return loc, i, true
		}
	}
	return ErrorLoc{}, -1, false
}

// --- Pure-Go Unified Diff Engine ---

type diffOpKind uint8

const (
	diffEqual diffOpKind = iota
	diffDelete
	diffInsert
)

type diffOp struct {
	kind diffOpKind
	text string
	noNL bool // true if this line is the last line of its file and lacked a trailing '\n'
}

// maxMyersEditDistance bounds Myers trace memory (~9 MB worst-case) before falling
// back to a linear delete+insert script on huge completely-divergent files.
const maxMyersEditDistance = 1500

// UnifiedDiff computes a standard unified diff between origText and curText using a
// pure-Go Myers LCS line diff with bounded-memory fallback for huge divergent files.
// Returns "" when origText and curText are identical.
func UnifiedDiff(origLabel, origText, curLabel, curText string, contextLines int) string {
	if origText == curText {
		return ""
	}
	if contextLines < 0 {
		contextLines = 3
	}

	aLines, aNL := splitDiffLines(origText)
	bLines, bNL := splitDiffLines(curText)

	ops := computeDiffOps(aLines, aNL, bLines, bNL)
	if !hasDiffChanges(ops) {
		return ""
	}

	var sb strings.Builder
	sb.WriteString("--- ")
	sb.WriteString(origLabel)
	sb.WriteByte('\n')
	sb.WriteString("+++ ")
	sb.WriteString(curLabel)
	sb.WriteByte('\n')

	writeUnifiedHunks(&sb, ops, contextLines)
	return sb.String()
}

func splitDiffLines(s string) (lines []string, trailingNL bool) {
	if s == "" {
		return nil, true
	}
	trailingNL = strings.HasSuffix(s, "\n")
	if trailingNL {
		s = s[:len(s)-1]
	}
	return strings.Split(s, "\n"), trailingNL
}

func hasDiffChanges(ops []diffOp) bool {
	for _, op := range ops {
		if op.kind != diffEqual {
			return true
		}
	}
	return false
}

func computeDiffOps(a []string, aNL bool, b []string, bNL bool) []diffOp {
	n, m := len(a), len(b)

	lineHasNL := func(idx, total int, trailingNL bool) bool {
		return idx < total-1 || trailingNL
	}
	linesEqual := func(ai, bi int) bool {
		return a[ai] == b[bi] && lineHasNL(ai, n, aNL) == lineHasNL(bi, m, bNL)
	}

	// Trim common prefix.
	prefix := 0
	for prefix < n && prefix < m && linesEqual(prefix, prefix) {
		prefix++
	}

	// Trim common suffix (without overlapping prefix).
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && linesEqual(n-1-suffix, m-1-suffix) {
		suffix++
	}

	aMid := a[prefix : n-suffix]
	bMid := b[prefix : m-suffix]

	midOps := myersDiff(aMid, bMid, prefix, n, m, aNL, bNL)

	ops := make([]diffOp, 0, prefix+len(midOps)+suffix)
	for i := 0; i < prefix; i++ {
		ops = append(ops, diffOp{kind: diffEqual, text: a[i], noNL: !lineHasNL(i, n, aNL)})
	}
	ops = append(ops, midOps...)
	for i := 0; i < suffix; i++ {
		ai := n - suffix + i
		ops = append(ops, diffOp{kind: diffEqual, text: a[ai], noNL: !lineHasNL(ai, n, aNL)})
	}
	return ops
}

func myersDiff(a, b []string, baseOffset, totalA, totalB int, aNL, bNL bool) []diffOp {
	n, m := len(a), len(b)
	lineHasNL := func(idx, total int, trailingNL bool) bool {
		return idx < total-1 || trailingNL
	}
	makeDelete := func(i int) diffOp {
		return diffOp{
			kind: diffDelete,
			text: a[i],
			noNL: !lineHasNL(baseOffset+i, totalA, aNL),
		}
	}
	makeInsert := func(j int) diffOp {
		return diffOp{
			kind: diffInsert,
			text: b[j],
			noNL: !lineHasNL(baseOffset+j, totalB, bNL),
		}
	}
	makeEqual := func(i, j int) diffOp {
		return diffOp{
			kind: diffEqual,
			text: a[i],
			noNL: !lineHasNL(baseOffset+i, totalA, aNL),
		}
	}

	if n == 0 && m == 0 {
		return nil
	}
	if n == 0 {
		ops := make([]diffOp, m)
		for j := 0; j < m; j++ {
			ops[j] = makeInsert(j)
		}
		return ops
	}
	if m == 0 {
		ops := make([]diffOp, n)
		for i := 0; i < n; i++ {
			ops[i] = makeDelete(i)
		}
		return ops
	}

	midEqual := func(i, j int) bool {
		return a[i] == b[j] && lineHasNL(baseOffset+i, totalA, aNL) == lineHasNL(baseOffset+j, totalB, bNL)
	}

	maxD := n + m
	if maxD > maxMyersEditDistance {
		maxD = maxMyersEditDistance
	}

	trace := make([][]int, 0, min(maxD+1, 64))
	found := false

	// d == 0: follow initial diagonal snake from (0, 0).
	x, y := 0, 0
	for x < n && y < m && midEqual(x, y) {
		x++
		y++
	}
	trace = append(trace, []int{x})
	if x >= n && y >= m {
		found = true
	}

	for d := 1; !found && d <= maxD; d++ {
		prev := trace[d-1]
		cur := make([]int, d+1)
		for idx := 0; idx <= d; idx++ {
			k := 2*idx - d
			var cx int
			if idx == 0 || (idx != d && prev[idx-1] < prev[idx]) {
				cx = prev[idx] // move down (insert from b)
			} else {
				cx = prev[idx-1] + 1 // move right (delete from a)
			}
			cy := cx - k
			for cx < n && cy < m && midEqual(cx, cy) {
				cx++
				cy++
			}
			cur[idx] = cx
			if cx >= n && cy >= m {
				found = true
				break
			}
		}
		trace = append(trace, cur)
	}

	if !found {
		// Bounded-memory fallback for huge divergent slices: delete all a, insert all b.
		ops := make([]diffOp, 0, n+m)
		for i := 0; i < n; i++ {
			ops = append(ops, makeDelete(i))
		}
		for j := 0; j < m; j++ {
			ops = append(ops, makeInsert(j))
		}
		return ops
	}

	// Backtrack shortest edit script from (n, m) to (0, 0).
	revOps := make([]diffOp, 0, n+m)
	bx, by := n, m
	for d := len(trace) - 1; d > 0; d-- {
		prev := trace[d-1]
		k := bx - by
		idx := (k + d) / 2
		var prevK, prevX int
		if idx == 0 || (idx != d && prev[idx-1] < prev[idx]) {
			prevK = k + 1
			prevX = prev[idx]
		} else {
			prevK = k - 1
			prevX = prev[idx-1]
		}
		prevY := prevX - prevK

		for bx > prevX && by > prevY {
			bx--
			by--
			revOps = append(revOps, makeEqual(bx, by))
		}
		if bx == prevX {
			by--
			revOps = append(revOps, makeInsert(by))
		} else {
			bx--
			revOps = append(revOps, makeDelete(bx))
		}
	}
	for bx > 0 && by > 0 {
		bx--
		by--
		revOps = append(revOps, makeEqual(bx, by))
	}

	// Reverse revOps in place.
	for i, j := 0, len(revOps)-1; i < j; i, j = i+1, j-1 {
		revOps[i], revOps[j] = revOps[j], revOps[i]
	}
	return revOps
}

type hunkSpan struct {
	start int // inclusive index in ops
	end   int // exclusive index in ops
}

func writeUnifiedHunks(sb *strings.Builder, ops []diffOp, contextLines int) {
	// Precompute cumulative line counts before each op index.
	aBefore := make([]int, len(ops)+1)
	bBefore := make([]int, len(ops)+1)
	for i, op := range ops {
		aBefore[i+1] = aBefore[i]
		bBefore[i+1] = bBefore[i]
		switch op.kind {
		case diffEqual:
			aBefore[i+1]++
			bBefore[i+1]++
		case diffDelete:
			aBefore[i+1]++
		case diffInsert:
			bBefore[i+1]++
		}
	}

	// Build and merge hunk spans around non-equal ops.
	var hunks []hunkSpan
	i := 0
	for i < len(ops) {
		if ops[i].kind == diffEqual {
			i++
			continue
		}
		changeStart := i
		for i < len(ops) && ops[i].kind != diffEqual {
			i++
		}
		changeEnd := i

		hs := changeStart - contextLines
		if hs < 0 {
			hs = 0
		}
		he := changeEnd + contextLines
		if he > len(ops) {
			he = len(ops)
		}

		if len(hunks) > 0 && hs <= hunks[len(hunks)-1].end {
			if he > hunks[len(hunks)-1].end {
				hunks[len(hunks)-1].end = he
			}
		} else {
			hunks = append(hunks, hunkSpan{start: hs, end: he})
		}
	}

	for _, h := range hunks {
		aCount := aBefore[h.end] - aBefore[h.start]
		bCount := bBefore[h.end] - bBefore[h.start]
		aStart := aBefore[h.start]
		if aCount > 0 {
			aStart++
		}
		bStart := bBefore[h.start]
		if bCount > 0 {
			bStart++
		}
		fmt.Fprintf(sb, "@@ -%d,%d +%d,%d @@\n", aStart, aCount, bStart, bCount)
		for idx := h.start; idx < h.end; idx++ {
			op := ops[idx]
			switch op.kind {
			case diffEqual:
				sb.WriteByte(' ')
			case diffDelete:
				sb.WriteByte('-')
			case diffInsert:
				sb.WriteByte('+')
			}
			sb.WriteString(op.text)
			sb.WriteByte('\n')
			if op.noNL {
				sb.WriteString(`\ No newline at end of file`)
				sb.WriteByte('\n')
			}
		}
	}
}

// --- Eshell Session Backend ---

var eshellBuiltins = []string{"cd", "clear", "exit", "pwd"}

// EshellSession manages state for an Emacs-style eshell buffer: working directory,
// active prompt byte offset, command history, built-in commands, token completion,
// and the currently running foreground AsyncProcess.
const EshellMaxHistorySize = 1024

type EshellSession struct {
	mu           sync.Mutex
	cwd          string
	prevCwd      string
	promptOffset int

	history     []string
	histIdx     int
	savedInput  string
	historyFile string

	activeProc *AsyncProcess
}

// NewEshellSession creates an EshellSession rooted at dir (defaulting to os.Getwd()).
func NewEshellSession(dir string) *EshellSession {
	cwd := resolveInitialDir(dir)
	return &EshellSession{
		cwd: cwd,
	}
}

func resolveInitialDir(dir string) string {
	if dir == "" {
		if wd, err := os.Getwd(); err == nil && wd != "" {
			return filepath.Clean(wd)
		}
		return "."
	}
	expanded := ExpandUserPath(dir)
	if abs, err := filepath.Abs(expanded); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(expanded)
}

// Cwd returns the session's current working directory.
func (s *EshellSession) Cwd() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cwd
}

// SetCwd validates and changes the session's working directory.
func (s *EshellSession) SetCwd(dir string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.setCwdLocked(dir)
}

func (s *EshellSession) setCwdLocked(dir string) error {
	if dir == "" {
		return os.ErrInvalid
	}
	target := ExpandUserPath(dir)
	if !filepath.IsAbs(target) {
		target = filepath.Join(s.cwd, target)
	}
	target = filepath.Clean(target)
	if abs, err := filepath.Abs(target); err == nil {
		target = filepath.Clean(abs)
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s: not a directory", dir)
	}
	if s.cwd != "" && s.cwd != target {
		s.prevCwd = s.cwd
	}
	s.cwd = target
	return nil
}

// Prompt returns the formatted eshell prompt with $HOME abbreviated as "~".
func (s *EshellSession) Prompt() string {
	s.mu.Lock()
	cwd := s.cwd
	s.mu.Unlock()

	display := abbreviateHome(cwd)
	return display + " $ "
}

func abbreviateHome(p string) string {
	if p == "" {
		return "~"
	}
	cleanP := filepath.Clean(p)
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return cleanP
	}
	cleanHome := filepath.Clean(home)
	if cleanP == cleanHome {
		return "~"
	}
	sep := string(os.PathSeparator)
	prefix := cleanHome
	if !strings.HasSuffix(prefix, sep) {
		prefix += sep
	}
	if strings.HasPrefix(cleanP, prefix) {
		return "~" + sep + cleanP[len(prefix):]
	}
	return cleanP
}

// PromptOffset returns the byte offset right after the active prompt.
func (s *EshellSession) PromptOffset() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.promptOffset
}

// SetPromptOffset updates the byte offset right after the active prompt.
func (s *EshellSession) SetPromptOffset(off int) {
	if off < 0 {
		off = 0
	}
	s.mu.Lock()
	s.promptOffset = off
	s.mu.Unlock()
}

// History returns a copy of the recorded command history (oldest first).
func (s *EshellSession) History() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.history) == 0 {
		return nil
	}
	out := make([]string, len(s.history))
	copy(out, s.history)
	return out
}

// HistoryNewestFirst returns a copy of the recorded command history ordered most-recent first.
func (s *EshellSession) HistoryNewestFirst() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := len(s.history)
	if n == 0 {
		return nil
	}
	out := make([]string, n)
	for i := 0; i < n; i++ {
		out[i] = s.history[n-1-i]
	}
	return out
}

func appendEshellHistoryLocked(hist []string, trimmed string) []string {
	if trimmed == "" {
		return hist
	}
	filtered := hist[:0]
	for _, h := range hist {
		if h != trimmed {
			filtered = append(filtered, h)
		}
	}
	filtered = append(filtered, trimmed)
	if len(filtered) > EshellMaxHistorySize {
		excess := len(filtered) - EshellMaxHistorySize
		trimmedCopy := make([]string, EshellMaxHistorySize)
		copy(trimmedCopy, filtered[excess:])
		filtered = trimmedCopy
	}
	return filtered
}

// SetHistoryFile binds path for persistent eshell history and loads existing entries.
func (s *EshellSession) SetHistoryFile(path string) {
	if path == "" {
		return
	}
	s.mu.Lock()
	s.historyFile = path
	data, err := os.ReadFile(path)
	if err == nil && len(data) > 0 {
		var loaded []string
		for _, line := range strings.Split(string(data), "\n") {
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				loaded = appendEshellHistoryLocked(loaded, trimmed)
			}
		}
		for _, cur := range s.history {
			loaded = appendEshellHistoryLocked(loaded, cur)
		}
		s.history = loaded
		s.histIdx = len(s.history)
	}
	s.mu.Unlock()
}

// SaveHistory persists recorded history lines to the configured history file if any.
func (s *EshellSession) SaveHistory() {
	s.mu.Lock()
	path := s.historyFile
	var payload string
	if path != "" && len(s.history) > 0 {
		payload = strings.Join(s.history, "\n") + "\n"
	}
	s.mu.Unlock()
	if path == "" || payload == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		_ = os.WriteFile(path, []byte(payload), 0o600)
	}
}

// AddHistory records a non-empty command in history (ignoring duplicates globally,
// capped at EshellMaxHistorySize) and resets the history navigation cursor.
func (s *EshellSession) AddHistory(cmd string) {
	trimmed := strings.TrimSpace(cmd)
	s.mu.Lock()
	if trimmed != "" {
		s.history = appendEshellHistoryLocked(s.history, trimmed)
	}
	s.histIdx = len(s.history)
	s.savedInput = ""
	path := s.historyFile
	var payload string
	if path != "" && trimmed != "" && len(s.history) > 0 {
		payload = strings.Join(s.history, "\n") + "\n"
	}
	s.mu.Unlock()
	if path != "" && payload != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
			_ = os.WriteFile(path, []byte(payload), 0o600)
		}
	}
}

// HistoryPrev moves backward in history, saving currentInput when starting traversal.
func (s *EshellSession) HistoryPrev(currentInput string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.history) == 0 {
		return "", false
	}
	if s.histIdx >= len(s.history) {
		s.savedInput = currentInput
		s.histIdx = len(s.history) - 1
		return s.history[s.histIdx], true
	}
	if s.histIdx == 0 {
		return "", false
	}
	s.histIdx--
	return s.history[s.histIdx], true
}

// HistoryNext moves forward in history, restoring the saved draft input when reaching the end.
func (s *EshellSession) HistoryNext() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.histIdx >= len(s.history) {
		return "", false
	}
	s.histIdx++
	if s.histIdx == len(s.history) {
		draft := s.savedInput
		s.savedInput = ""
		return draft, true
	}
	return s.history[s.histIdx], true
}

// ResetHistoryCursor resets history browsing back to the live prompt.
func (s *EshellSession) ResetHistoryCursor() {
	s.mu.Lock()
	s.histIdx = len(s.history)
	s.savedInput = ""
	s.mu.Unlock()
}

// IsBuiltin reports whether cmd is a simple eshell built-in command (cd, pwd, clear, exit).
// Compound shell pipelines or redirections (|, ;, &, >, <) are delegated to the shell.
func (s *EshellSession) IsBuiltin(cmd string) bool {
	args, simple := parseSimpleCommand(cmd)
	if !simple || len(args) == 0 {
		return false
	}
	return isBuiltinName(args[0])
}

func isBuiltinName(name string) bool {
	switch name {
	case "cd", "pwd", "clear", "exit":
		return true
	default:
		return false
	}
}

// RunBuiltin executes built-in eshell commands (cd, pwd, clear, exit).
func (s *EshellSession) RunBuiltin(cmd string) (handled bool, output string, clearBuf bool, quitBuf bool, err error) {
	args, simple := parseSimpleCommand(cmd)
	if !simple || len(args) == 0 || !isBuiltinName(args[0]) {
		return false, "", false, false, nil
	}

	switch args[0] {
	case "pwd":
		return true, s.Cwd() + "\n", false, false, nil

	case "clear":
		return true, "", true, false, nil

	case "exit":
		return true, "", false, true, nil

	case "cd":
		if len(args) > 2 {
			return true, "", false, false, errors.New("cd: too many arguments")
		}
		if len(args) == 1 {
			home, hErr := os.UserHomeDir()
			if hErr != nil || home == "" {
				return true, "", false, false, errors.New("cd: home directory not found")
			}
			if err := s.SetCwd(home); err != nil {
				return true, "", false, false, err
			}
			return true, "", false, false, nil
		}
		target := args[1]
		if target == "-" {
			s.mu.Lock()
			prev := s.prevCwd
			if prev == "" {
				s.mu.Unlock()
				return true, "", false, false, errors.New("cd: OLDPWD not set")
			}
			err := s.setCwdLocked(prev)
			newCwd := s.cwd
			s.mu.Unlock()
			if err != nil {
				return true, "", false, false, err
			}
			return true, newCwd + "\n", false, false, nil
		}
		if err := s.SetCwd(target); err != nil {
			return true, "", false, false, err
		}
		return true, "", false, false, nil
	}

	return false, "", false, false, nil
}

// parseSimpleCommand splits a simple shell command honoring single quotes, double
// quotes, and backslash escapes. Returns simple=false if unquoted shell operators
// (|, ;, &, >, <, `, $( ) appear.
func parseSimpleCommand(cmd string) (args []string, simple bool) {
	trimmed := strings.TrimSpace(cmd)
	if trimmed == "" {
		return nil, false
	}
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false

	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if inSingle {
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		if inDouble {
			if c == '"' {
				inDouble = false
			} else if c == '\\' && i+1 < len(trimmed) {
				i++
				cur.WriteByte(trimmed[i])
			} else if c == '`' || (c == '$' && i+1 < len(trimmed) && trimmed[i+1] == '(') {
				return nil, false
			} else {
				cur.WriteByte(c)
			}
			continue
		}

		switch c {
		case ' ', '\t', '\r', '\n':
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
		case '\'':
			inSingle = true
			inToken = true
		case '"':
			inDouble = true
			inToken = true
		case '\\':
			inToken = true
			if i+1 < len(trimmed) {
				i++
				cur.WriteByte(trimmed[i])
			}
		case '|', ';', '&', '>', '<', '`':
			return nil, false
		case '$':
			if i+1 < len(trimmed) && trimmed[i+1] == '(' {
				return nil, false
			}
			inToken = true
			cur.WriteByte(c)
		default:
			inToken = true
			cur.WriteByte(c)
		}
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args, len(args) > 0
}

// PrepareEshellCommand rewrites simple interactive display commands (such as ls,
// grep, diff, rg, tree) at display positions to emit ANSI colors when supported
// by the host tool, leaving pipes upstream, redirections, and explicit color flags intact.
func PrepareEshellCommand(cmd string) string {
	return prepareEshellCommand(cmd)
}

// EshellPathCommands returns cached executable command names available on $PATH.
func EshellPathCommands() []string {
	cmds := eshellPathCommands()
	sort.Strings(cmds)
	return cmds
}

// EshellEnvNames returns sorted environment variable names available to shell commands.
func EshellEnvNames() []string {
	names := eshellEnvNames()
	sort.Strings(names)
	return names
}

// CompleteEnvVars returns sorted completion items for $NAME or ${NAME} prefixes.
func CompleteEnvVars(prefix string) []LSPCompletionItem {
	if !strings.HasPrefix(prefix, "$") {
		return nil
	}
	brace := strings.HasPrefix(prefix, "${")
	varPrefix := strings.TrimPrefix(prefix, "$")
	if brace {
		varPrefix = strings.TrimPrefix(varPrefix, "{")
	}
	var items []LSPCompletionItem
	for _, name := range EshellEnvNames() {
		if strings.HasPrefix(name, varPrefix) {
			label := "$" + name
			if brace {
				label = "${" + name + "}"
			}
			items = append(items, LSPCompletionItem{
				Label:  label,
				Detail: "env",
				Kind:   21,
			})
		}
	}
	return items
}

// CompleteDirPaths completes file and directory paths matching prefix relative to baseDir.
// Directories include a trailing '/' and have Detail "dir".
func CompleteDirPaths(baseDir, prefix string) []LSPCompletionItem {
	dirPrefix := ""
	basePrefix := prefix
	if idx := strings.LastIndexAny(prefix, `/\`); idx >= 0 {
		dirPrefix = prefix[:idx+1]
		basePrefix = prefix[idx+1:]
	}

	var searchDir string
	if dirPrefix == "" {
		searchDir = baseDir
	} else if strings.HasPrefix(dirPrefix, "~") {
		searchDir = ExpandUserPath(dirPrefix)
	} else if filepath.IsAbs(dirPrefix) || isWindowsDrivePath(dirPrefix) {
		searchDir = dirPrefix
	} else {
		searchDir = filepath.Join(baseDir, dirPrefix)
	}

	entries, err := ListDir(searchDir)
	if err != nil {
		return nil
	}
	showHidden := strings.HasPrefix(basePrefix, ".")
	var items []LSPCompletionItem
	for _, e := range entries {
		if !showHidden && strings.HasPrefix(e.Name, ".") {
			continue
		}
		if strings.HasPrefix(e.Name, basePrefix) {
			detail := "file"
			kind := 17
			if e.IsDir {
				detail = "dir"
				kind = 19
			}
			items = append(items, LSPCompletionItem{
				Label:  dirPrefix + e.Name,
				Detail: detail,
				Kind:   kind,
			})
		}
	}
	return items
}

func splitEshellToken(input string) (prefix string, isFirstToken bool) {
	// Stop at shell command separators (space, tab, semicolon, pipe, ampersand) so
	// chained commands like "echo hi && ls" or "cat a | gr" enter command position.
	lastBreak := strings.LastIndexAny(input, " \t;|&")
	if lastBreak < 0 {
		return input, true
	}
	prefix = input[lastBreak+1:]
	before := strings.TrimSpace(input[:lastBreak+1])
	if before == "" || strings.HasSuffix(before, "|") || strings.HasSuffix(before, ";") || strings.HasSuffix(before, "&") {
		return prefix, true
	}
	return prefix, false
}

func (s *EshellSession) completeToken(input string, includePath bool) (prefix string, items []LSPCompletionItem) {
	var isFirstToken bool
	if includePath {
		prefix, isFirstToken = splitEshellToken(input)
	} else {
		lastSpace := strings.LastIndexAny(input, " \t")
		if lastSpace < 0 {
			prefix = input
			isFirstToken = true
		} else {
			prefix = input[lastSpace+1:]
			isFirstToken = strings.TrimSpace(input[:lastSpace]) == ""
		}
	}

	seen := make(map[string]struct{})
	addItem := func(item LSPCompletionItem) {
		if _, dup := seen[item.Label]; dup {
			return
		}
		seen[item.Label] = struct{}{}
		items = append(items, item)
	}

	// Environment variable completion ($FOO or ${FOO}) when rich completion is active.
	if includePath && strings.HasPrefix(prefix, "$") {
		items = CompleteEnvVars(prefix)
		return prefix, items
	}

	if isFirstToken && !strings.ContainsAny(prefix, `/\`) {
		for _, b := range eshellBuiltins {
			if strings.HasPrefix(b, prefix) {
				addItem(LSPCompletionItem{Label: b, Detail: "builtin", Kind: 3})
			}
		}
		if includePath {
			for _, cmd := range eshellPathCommands() {
				if strings.HasPrefix(cmd, prefix) {
					addItem(LSPCompletionItem{Label: cmd, Detail: "$PATH", Kind: 3})
				}
			}
		}
	}

	for _, item := range CompleteDirPaths(s.Cwd(), prefix) {
		addItem(item)
	}

	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	return prefix, items
}

// CompleteToken computes TAB completion candidates for the token at the end of input,
// completing built-in commands (when on the first token) and file/directory paths
// relative to Cwd(). Returns the active token prefix and sorted matching candidates.
func (s *EshellSession) CompleteToken(input string) (prefix string, candidates []string) {
	prefix, items := s.completeToken(input, false)
	candidates = make([]string, len(items))
	for i, it := range items {
		candidates[i] = it.Label
	}
	return prefix, candidates
}

// CompleteTokenRich computes rich completion candidates for popup/TAB completion,
// including eshell built-ins, cached $PATH executables, $ENV variables, and paths.
func (s *EshellSession) CompleteTokenRich(input string) (prefix string, items []LSPCompletionItem) {
	return s.completeToken(input, true)
}

// ActiveProcess returns the currently tracked foreground AsyncProcess, if any.
func (s *EshellSession) ActiveProcess() *AsyncProcess {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeProc
}

// SetActiveProcess sets or clears the active foreground AsyncProcess.
func (s *EshellSession) SetActiveProcess(p *AsyncProcess) {
	s.mu.Lock()
	s.activeProc = p
	s.mu.Unlock()
}

// Interrupt terminates the active foreground process if one is running (C-c C-c).
// Returns true if a running process was signaled.
func (s *EshellSession) Interrupt() bool {
	s.mu.Lock()
	p := s.activeProc
	s.mu.Unlock()
	if p == nil || !p.Running() {
		return false
	}
	p.Kill()
	return true
}
