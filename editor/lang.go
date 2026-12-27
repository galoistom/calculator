package editor

import (
	"fmt"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

// DraculaOrange is the standard Dracula orange accent (#ffb86c) used for warnings and preprocessor directives.
var DraculaOrange = Hex(0xffb86c)

// StyleTable holds a mutable, concurrency-safe mapping of semantic highlight roles
// to 24-bit terminal colors, supporting live updates via (set-style! role "#rrggbb").
type StyleTable struct {
	mu     sync.RWMutex
	colors map[string]Color
}

// ParseHexColor parses a 6-digit hexadecimal color string in "#rrggbb" format.
func ParseHexColor(hex string) (Color, error) {
	if len(hex) != 7 || hex[0] != '#' {
		return Color{}, fmt.Errorf("invalid hex color %q: expected #rrggbb", hex)
	}
	var rgb [3]uint8
	for i := 0; i < 3; i++ {
		hi, ok1 := langHexNibble(hex[1+i*2])
		lo, ok2 := langHexNibble(hex[2+i*2])
		if !ok1 || !ok2 {
			return Color{}, fmt.Errorf("invalid hex color %q: expected #rrggbb", hex)
		}
		rgb[i] = (hi << 4) | lo
	}
	return RGB(rgb[0], rgb[1], rgb[2]), nil
}

func langHexNibble(b byte) (uint8, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

// DefaultStyleTable returns a new StyleTable populated with Dracula theme defaults
// for all built-in semantic roles.
func DefaultStyleTable() *StyleTable {
	t := DraculaTheme
	return &StyleTable{
		colors: map[string]Color{
			"default":        t.FG,
			"keyword":        t.Pink,
			"string":         t.Yellow,
			"comment":        t.Comment,
			"number":         t.Purple,
			"type":           t.Cyan,
			"function":       t.Green,
			"variable":       t.Cyan,
			"preprocess":     DraculaOrange,
			"operator":       t.Pink,
			"heading1":       t.Purple,
			"heading2":       t.Cyan,
			"heading3":       t.Green,
			"error":          t.Red,
			"warning":        DraculaOrange,
			"ok":             t.Green,
			"diff-add":       t.Green,
			"diff-del":       t.Red,
			"diff-hunk":      t.Purple,
			"paren-match":    t.Cyan,
			"paren-mismatch": t.Red,
			"prompt":         t.Green,
			"dir":            t.Cyan,
		},
	}
}

// SetColor updates the color of role using a "#rrggbb" hex string.
func (st *StyleTable) SetColor(role, hex string) error {
	if st == nil {
		return fmt.Errorf("nil StyleTable")
	}
	if role == "" {
		return fmt.Errorf("empty style role")
	}
	c, err := ParseHexColor(hex)
	if err != nil {
		return err
	}
	st.mu.Lock()
	if st.colors == nil {
		st.colors = make(map[string]Color)
	}
	st.colors[role] = c
	st.mu.Unlock()
	return nil
}

// Color returns the Color configured for role, falling back to "default" or DraculaTheme.FG.
func (st *StyleTable) Color(role string) Color {
	if st == nil {
		return DraculaTheme.FG
	}
	st.mu.RLock()
	c, ok := st.colors[role]
	if !ok {
		c, ok = st.colors["default"]
	}
	st.mu.RUnlock()
	if !ok {
		return DraculaTheme.FG
	}
	return c
}

// Clone returns an independent deep copy of the StyleTable.
func (st *StyleTable) Clone() *StyleTable {
	if st == nil {
		return DefaultStyleTable()
	}
	st.mu.RLock()
	cp := make(map[string]Color, len(st.colors))
	for k, v := range st.colors {
		cp[k] = v
	}
	st.mu.RUnlock()
	return &StyleTable{colors: cp}
}

// DetectMode determines the canonical major mode name from a buffer's name, file path,
// and first line (shebang). Falls back to "text-mode".
func DetectMode(name, path, firstLine string) string {
	// 1. Special Emacs-style buffer names.
	switch {
	case name == "*compilation*" || name == "*grep*":
		return "compilation-mode"
	case name == "*eshell*" || strings.HasPrefix(name, "*eshell"):
		return "eshell-mode"
	case name == "*dired*" || strings.HasPrefix(name, "*dired"):
		return "dired-mode"
	case name == "*Buffer List*":
		return "bufed-mode"
	case name == "*Diff*" || strings.HasPrefix(name, "*Diff") ||
		name == "*Git Diff*" || name == "*Git Show*":
		return "diff-mode"
	case name == "*git-status*" || strings.HasPrefix(name, "*magit:"):
		return "git-status-mode"
	case name == "*Git Log*":
		return "git-log-mode"
	case name == "*LSP References*" || name == "*LSP Diagnostics*" || name == "*LSP Hover*" || name == "*LSP Log*":
		return "lsp-info-mode"
	case name == "*Messages*":
		return "messages-mode"
	case name == "*Help*":
		return "help-mode"
	case strings.HasPrefix(name, "*stdlib:") && strings.HasSuffix(name, ".scm*"):
		return "scheme-mode"
	case name == "*scratch*":
		return "scheme-mode"
	}

	// 2. Path or buffer name filename / extension.
	if mode := langDetectFromFilename(path); mode != "" {
		return mode
	}
	if mode := langDetectFromFilename(name); mode != "" {
		return mode
	}

	// 3. Shebang inspection on firstLine.
	if mode := langDetectFromShebang(firstLine); mode != "" {
		return mode
	}

	return "text-mode"
}

func langBaseName(p string) string {
	if p == "" {
		return ""
	}
	p = strings.TrimRight(p, "/\\")
	if p == "" {
		return ""
	}
	idx := strings.LastIndexAny(p, "/\\")
	if idx >= 0 {
		return p[idx+1:]
	}
	return p
}

func langFileExt(base string) string {
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || dot == len(base)-1 {
		return ""
	}
	return strings.ToLower(base[dot:])
}

func langDetectFromFilename(p string) string {
	base := langBaseName(p)
	if base == "" {
		return ""
	}
	if base == "Makefile" || base == "GNUmakefile" || strings.HasPrefix(base, "Makefile.") {
		return "makefile-mode"
	}
	switch langFileExt(base) {
	case ".diff", ".patch":
		return "diff-mode"
	case ".scm", ".ss", ".sld", ".rkt", ".el", ".lisp":
		return "scheme-mode"
	case ".go":
		return "go-mode"
	case ".c", ".h":
		return "c-mode"
	case ".cc", ".cpp", ".cxx", ".hpp", ".hh":
		return "cpp-mode"
	case ".py", ".pyi":
		return "python-mode"
	case ".rs":
		return "rust-mode"
	case ".js", ".mjs", ".cjs", ".jsx":
		return "js-mode"
	case ".ts", ".tsx":
		return "ts-mode"
	case ".sh", ".bash", ".zsh":
		return "sh-mode"
	case ".mk":
		return "makefile-mode"
	case ".json":
		return "json-mode"
	case ".yml", ".yaml":
		return "yaml-mode"
	case ".toml":
		return "toml-mode"
	case ".ini", ".conf", ".cfg":
		return "ini-mode"
	case ".md", ".markdown":
		return "markdown-mode"
	case ".org":
		return "org-mode"
	}
	return ""
}

func langDetectFromShebang(firstLine string) string {
	line := strings.TrimPrefix(firstLine, "\xef\xbb\xbf")
	if !strings.HasPrefix(line, "#!") {
		return ""
	}
	fields := strings.Fields(strings.TrimSpace(line[2:]))
	if len(fields) == 0 {
		return ""
	}
	interp := strings.ToLower(langBaseName(fields[0]))
	if interp == "env" {
		interp = ""
		for _, tok := range fields[1:] {
			if strings.HasPrefix(tok, "-") || strings.Contains(tok, "=") {
				continue
			}
			interp = strings.ToLower(langBaseName(tok))
			break
		}
	}
	if interp == "" {
		return ""
	}
	switch {
	case strings.HasPrefix(interp, "python") || strings.HasPrefix(interp, "pypy"):
		return "python-mode"
	case interp == "sh" || interp == "bash" || interp == "zsh" || interp == "dash" || interp == "ash" || interp == "ksh":
		return "sh-mode"
	case interp == "node" || interp == "nodejs" || interp == "deno" || interp == "bun":
		return "js-mode"
	case interp == "racket" || interp == "guile" || interp == "scheme" || interp == "csi":
		return "scheme-mode"
	}
	return ""
}

// Lexer end-of-line states encoded in uint16 for compact per-line caching.
const (
	lexStateNormal uint16 = 0

	// C-family / Go / JS / TS / Rust block comment depth: 1..255.
	lexStateBlockComment    uint16 = 1
	lexStateBlockCommentMax uint16 = 255

	// Multi-line strings and literal blocks.
	lexStateBacktickString   uint16 = 256 // Go raw string `...`, JS/TS template string `...`
	lexStateTripleDoubleStr  uint16 = 257 // Python/TOML """..."""
	lexStateTripleSingleStr  uint16 = 258 // Python/TOML '''...'''
	lexStateSchemeString     uint16 = 259 // Scheme multi-line "..."
	lexStateSingleQuoteStr   uint16 = 260 // Shell multi-line '...'
	lexStateDoubleQuoteStr   uint16 = 261 // Shell multi-line "..."
	lexStateMarkdownFenceBT  uint16 = 262 // Markdown ``` ... ```
	lexStateMarkdownFenceTil uint16 = 263 // Markdown ~~~ ... ~~~
	lexStateOrgSrcBlock      uint16 = 264 // Org #+BEGIN_SRC ... #+END_SRC

	// Scheme nested #| ... |# block comment depth: base + depth (depth 1..255).
	lexStateSchemeBlockBase uint16 = 512
	lexStateSchemeBlockMax  uint16 = 767
)

const (
	langMaxForwardGap = 4096
	langJumpLookback  = 256
)

// SyntaxHighlighter provides stateful, lazily-cached multi-line syntax highlighting
// across all supported modes with bounded lookback for huge buffers.
type SyntaxHighlighter struct {
	mode   string
	styles *StyleTable

	windowBase int
	endStates  []uint16
	cachedBuf  *Buffer
}

// NewSyntaxHighlighter constructs a SyntaxHighlighter for mode using styles
// (defaults to "text-mode" and DefaultStyleTable() when empty/nil).
func NewSyntaxHighlighter(mode string, styles *StyleTable) *SyntaxHighlighter {
	if mode == "" {
		mode = "text-mode"
	}
	if styles == nil {
		styles = DefaultStyleTable()
	}
	return &SyntaxHighlighter{
		mode:   mode,
		styles: styles,
	}
}

// Mode returns the highlighter's current canonical mode name.
func (h *SyntaxHighlighter) Mode() string {
	if h == nil {
		return "text-mode"
	}
	return h.mode
}

// SetMode changes the active highlighting mode and clears cached lexer states.
func (h *SyntaxHighlighter) SetMode(mode string) {
	if h == nil {
		return
	}
	if mode == "" {
		mode = "text-mode"
	}
	if h.mode != mode {
		h.mode = mode
		h.windowBase = 0
		h.endStates = h.endStates[:0]
	}
}

// SetStyles replaces the active StyleTable without invalidating lexer states.
func (h *SyntaxHighlighter) SetStyles(styles *StyleTable) {
	if h == nil {
		return
	}
	if styles == nil {
		styles = DefaultStyleTable()
	}
	h.styles = styles
}

// InvalidateFrom invalidates cached line-end lexer states starting from line onward.
func (h *SyntaxHighlighter) InvalidateFrom(line int) {
	if h == nil {
		return
	}
	if line <= 0 || line <= h.windowBase {
		h.windowBase = 0
		h.endStates = h.endStates[:0]
		return
	}
	rel := line - h.windowBase
	if rel < len(h.endStates) {
		h.endStates = h.endStates[:rel]
	}
}

func langModeIsStateful(mode string) bool {
	switch mode {
	case "scheme-mode", "go-mode", "c-mode", "cpp-mode", "python-mode",
		"rust-mode", "js-mode", "ts-mode", "sh-mode", "toml-mode",
		"markdown-mode", "org-mode":
		return true
	default:
		return false
	}
}

func langReadLineCapped(buf *Buffer, line, maxBytes int) string {
	start, end := buf.LineBounds(line)
	if end <= start {
		return ""
	}
	length := end - start
	if maxBytes > 0 && length > maxBytes {
		length = maxBytes
	}
	return buf.ReadAt(start, length)
}

// HighlightLine returns sorted, non-overlapping syntax Spans within text for 0-based line,
// lazily advancing cached multi-line lexer state from buf when needed.
func (h *SyntaxHighlighter) HighlightLine(buf *Buffer, line int, text string) []Span {
	if h == nil || h.mode == "text-mode" {
		return nil
	}
	if h.styles == nil {
		h.styles = DefaultStyleTable()
	}
	if !langModeIsStateful(h.mode) || line < 0 {
		spans, _ := h.lexLine(text, lexStateNormal, true)
		return spans
	}

	if buf != nil && buf != h.cachedBuf {
		h.windowBase = 0
		h.endStates = h.endStates[:0]
		h.cachedBuf = buf
	}

	startState := lexStateNormal
	cachedEnd := h.windowBase + len(h.endStates)

	if line == 0 {
		if h.windowBase != 0 {
			h.windowBase = 0
			h.endStates = h.endStates[:0]
		}
		startState = lexStateNormal
	} else if line < h.windowBase {
		// Jumped backward before our cached window.
		if buf != nil {
			var newBase int
			if line <= langMaxForwardGap {
				newBase = 0
			} else {
				newBase = line - langJumpLookback
			}
			h.windowBase = newBase
			h.endStates = h.endStates[:0]
			startState = h.advanceStates(buf, newBase, line, lexStateNormal)
		} else {
			h.windowBase = line
			h.endStates = h.endStates[:0]
			startState = lexStateNormal
		}
	} else if line <= cachedEnd {
		if line == h.windowBase {
			startState = lexStateNormal
		} else {
			startState = h.endStates[line-1-h.windowBase]
		}
	} else {
		// line > cachedEnd
		if buf == nil {
			startState = lexStateNormal
		} else if line-cachedEnd > langMaxForwardGap {
			// Bounded lookback so jumping to line 500,000 in a huge file is instant.
			newBase := line - langJumpLookback
			if newBase < 0 {
				newBase = 0
			}
			h.windowBase = newBase
			h.endStates = h.endStates[:0]
			startState = h.advanceStates(buf, newBase, line, lexStateNormal)
		} else {
			curState := lexStateNormal
			if len(h.endStates) > 0 {
				curState = h.endStates[len(h.endStates)-1]
			}
			startState = h.advanceStates(buf, cachedEnd, line, curState)
		}
	}

	spans, endState := h.lexLine(text, startState, true)

	if line >= h.windowBase {
		idx := line - h.windowBase
		if idx == len(h.endStates) {
			h.endStates = append(h.endStates, endState)
		} else if idx < len(h.endStates) {
			if h.endStates[idx] != endState {
				h.endStates[idx] = endState
				h.endStates = h.endStates[:idx+1]
			}
		}
	}

	return spans
}

func (h *SyntaxHighlighter) advanceStates(buf *Buffer, fromLine, toLine int, state uint16) uint16 {
	totalLines := buf.LineCount()
	limit := toLine
	if limit > totalLines {
		limit = totalLines
	}
	for cur := fromLine; cur < limit; cur++ {
		lineText := langReadLineCapped(buf, cur, DefaultMaxHighlightLineBytes)
		_, state = h.lexLine(lineText, state, false)
		h.endStates = append(h.endStates, state)
	}
	return state
}

type spanBuilder struct {
	spans []Span
	emit  bool
	limit int
}

func (sb *spanBuilder) add(start, end int, fg Color, attr Attr) {
	if !sb.emit {
		return
	}
	if start < 0 {
		start = 0
	}
	if end > sb.limit {
		end = sb.limit
	}
	if start >= end {
		return
	}
	if n := len(sb.spans); n > 0 {
		prev := &sb.spans[n-1]
		if start < prev.End {
			start = prev.End
			if start >= end {
				return
			}
		}
		if prev.End == start && prev.FG == fg && !prev.BG.Set && prev.Attr == attr {
			prev.End = end
			return
		}
	}
	sb.spans = append(sb.spans, Span{
		Start: start,
		End:   end,
		FG:    fg,
		Attr:  attr,
	})
}

func (h *SyntaxHighlighter) lexLine(text string, state uint16, emit bool) ([]Span, uint16) {
	sb := spanBuilder{emit: emit, limit: len(text)}
	switch h.mode {
	case "scheme-mode":
		state = h.lexScheme(text, state, &sb)
	case "go-mode":
		state = h.lexGo(text, state, &sb)
	case "c-mode":
		state = h.lexC(text, state, false, &sb)
	case "cpp-mode":
		state = h.lexC(text, state, true, &sb)
	case "python-mode":
		state = h.lexPython(text, state, &sb)
	case "rust-mode":
		state = h.lexRust(text, state, &sb)
	case "js-mode":
		state = h.lexJS(text, state, false, &sb)
	case "ts-mode":
		state = h.lexJS(text, state, true, &sb)
	case "sh-mode":
		state = h.lexShell(text, state, &sb)
	case "makefile-mode":
		h.lexMakefile(text, &sb)
		state = lexStateNormal
	case "json-mode":
		h.lexJSON(text, &sb)
		state = lexStateNormal
	case "yaml-mode":
		h.lexYAML(text, &sb)
		state = lexStateNormal
	case "toml-mode":
		state = h.lexTOML(text, state, &sb)
	case "ini-mode":
		h.lexINI(text, &sb)
		state = lexStateNormal
	case "markdown-mode":
		state = h.lexMarkdown(text, state, &sb)
	case "org-mode":
		state = h.lexOrg(text, state, &sb)
	case "compilation-mode":
		h.lexCompilation(text, &sb)
		state = lexStateNormal
	case "diff-mode":
		h.lexDiff(text, &sb)
		state = lexStateNormal
	case "dired-mode":
		h.lexDired(text, &sb)
		state = lexStateNormal
	case "eshell-mode":
		h.lexEshell(text, &sb)
		state = lexStateNormal
	case "bufed-mode":
		h.lexBufed(text, &sb)
		state = lexStateNormal
	case "git-status-mode":
		h.lexGitStatus(text, &sb)
		state = lexStateNormal
	case "git-log-mode":
		h.lexGitLog(text, &sb)
		state = lexStateNormal
	case "help-mode":
		h.lexHelp(text, &sb)
		state = lexStateNormal
	default:
		return nil, lexStateNormal
	}
	return sb.spans, state
}

// --- Shared character and token helpers ---

func langIsIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func langIsIdentCont(b byte) bool {
	return langIsIdentStart(b) || (b >= '0' && b <= '9')
}

func langIsDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func langIsHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func langSkipSpaces(text string, i int) int {
	for i < len(text) && (text[i] == ' ' || text[i] == '\t') {
		i++
	}
	return i
}

// langScanNumber scans a numeric literal starting at text[i] (decimal, hex, binary, octal, float, suffix).
func langScanNumber(text string, i int) int {
	n := len(text)
	if i >= n {
		return i
	}
	if text[i] == '0' && i+1 < n {
		next := text[i+1]
		switch next {
		case 'x', 'X':
			i += 2
			for i < n && (langIsHexDigit(text[i]) || text[i] == '_' || text[i] == '.' || text[i] == 'p' || text[i] == 'P') {
				if (text[i] == 'p' || text[i] == 'P') && i+1 < n && (text[i+1] == '+' || text[i+1] == '-') {
					i += 2
					continue
				}
				i++
			}
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			return i
		case 'b', 'B':
			i += 2
			for i < n && (text[i] == '0' || text[i] == '1' || text[i] == '_') {
				i++
			}
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			return i
		case 'o', 'O':
			i += 2
			for i < n && ((text[i] >= '0' && text[i] <= '7') || text[i] == '_') {
				i++
			}
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			return i
		}
	}
	for i < n && (langIsDigit(text[i]) || text[i] == '_' || text[i] == '\'') {
		i++
	}
	if i < n && text[i] == '.' && (i+1 >= n || text[i+1] != '.') {
		if i+1 < n && langIsDigit(text[i+1]) {
			i++
			for i < n && (langIsDigit(text[i]) || text[i] == '_') {
				i++
			}
		} else if i > 0 && langIsDigit(text[i-1]) && (i+1 >= n || !langIsIdentStart(text[i+1])) {
			i++
		}
	}
	if i < n && (text[i] == 'e' || text[i] == 'E') {
		j := i + 1
		if j < n && (text[j] == '+' || text[j] == '-') {
			j++
		}
		if j < n && langIsDigit(text[j]) {
			i = j
			for i < n && (langIsDigit(text[i]) || text[i] == '_') {
				i++
			}
		}
	}
	// Trailing numeric suffixes (e.g. u32, f64, ull, n, i, j).
	for i < n && langIsIdentCont(text[i]) {
		i++
	}
	return i
}

func langScanQuotedSingleLine(text string, i int, quote byte) int {
	n := len(text)
	i++ // skip opening quote
	for i < n {
		if text[i] == '\\' {
			i += 2
			if i > n {
				return n
			}
			continue
		}
		if text[i] == quote {
			return i + 1
		}
		i++
	}
	return n
}

func langIsFollowedByCall(text string, afterIdent int) bool {
	j := langSkipSpaces(text, afterIdent)
	return j < len(text) && text[j] == '('
}

func langIsPascal(tok string) bool {
	if len(tok) < 2 {
		return false
	}
	r, sz := utf8.DecodeRuneInString(tok)
	if !unicode.IsUpper(r) {
		return false
	}
	for _, c := range tok[sz:] {
		if unicode.IsLower(c) {
			return true
		}
	}
	return false
}

// --- 1. Scheme Mode ---

var langSchemeKeywords = map[string]bool{
	"define": true, "define-syntax": true, "define-type": true,
	"define-values": true, "define-data": true, "define-for-syntax": true,
	"define-command": true, "defmacro": true, "lambda": true, "λ": true,
	"let": true, "let*": true, "letrec": true, "letrec*": true,
	"let-values": true, "let-syntax": true, "letrec-syntax": true,
	"if": true, "cond": true, "else": true, "case": true,
	"when": true, "unless": true, "and": true, "or": true,
	"begin": true, "begin-for-syntax": true, "set!": true, "do": true,
	"match": true, "quote": true, "quasiquote": true, "unquote": true,
	"unquote-splicing": true, "syntax": true, "syntax-rules": true,
	"syntax-case": true, "with-syntax": true, "delay": true, "force": true,
	"ann": true, "cast": true, "assert": true, "inst": true,
	":": true, "->": true, "Rec": true, "All": true,
	"call/cc": true, "call-with-current-continuation": true,
	"dynamic-wind": true, "values": true, "call-with-values": true,
	"require": true, "provide": true, "module": true, "import": true,
	"export": true, "library": true, "struct": true, "parameterize": true,
	"guard": true, "with-handlers": true,
}

var langSchemeTypes = map[string]bool{
	"Any": true, "Boolean": true, "Boxof": true, "Char": true,
	"Complex": true, "Dynamic": true, "Exact": true, "False": true,
	"Inexact": true, "Integer": true, "List": true, "Listof": true,
	"Natural": true, "Null": true, "Number": true, "Pair": true,
	"Port": true, "Procedure": true, "Promise": true, "Rational": true,
	"Real": true, "String": true, "Symbol": true, "True": true,
	"Tuple": true, "U": true, "Vector": true, "Vectorof": true, "Void": true,
}

func (h *SyntaxHighlighter) lexScheme(text string, state uint16, sb *spanBuilder) uint16 {
	n := len(text)
	if n == 0 {
		return state
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cNumber := h.styles.Color("number")
	cType := h.styles.Color("type")
	cVar := h.styles.Color("variable")
	cFunc := h.styles.Color("function")

	i := 0
	// Continue multi-line Scheme string if active.
	if state == lexStateSchemeString {
		start := 0
		for i < n {
			if text[i] == '\\' {
				i += 2
				if i > n {
					i = n
				}
				continue
			}
			if text[i] == '"' {
				i++
				state = lexStateNormal
				break
			}
			i++
		}
		sb.add(start, i, cString, AttrNone)
		if state != lexStateNormal {
			return state
		}
	}

	// Continue nested #| ... |# block comment if active.
	if state > lexStateSchemeBlockBase && state <= lexStateSchemeBlockMax {
		depth := int(state - lexStateSchemeBlockBase)
		start := i
		for i < n && depth > 0 {
			if i+1 < n && text[i] == '#' && text[i+1] == '|' {
				if depth < 255 {
					depth++
				}
				i += 2
				continue
			}
			if i+1 < n && text[i] == '|' && text[i+1] == '#' {
				depth--
				i += 2
				continue
			}
			i++
		}
		sb.add(start, i, cComment, AttrItalic)
		if depth > 0 {
			return lexStateSchemeBlockBase + uint16(depth)
		}
		state = lexStateNormal
	}

	expectDefName := false
	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			i++
			continue
		}
		if b == ';' {
			sb.add(i, n, cComment, AttrItalic)
			return lexStateNormal
		}
		if b == '"' {
			start := i
			i++
			closed := false
			for i < n {
				if text[i] == '\\' {
					i += 2
					if i > n {
						i = n
					}
					continue
				}
				if text[i] == '"' {
					i++
					closed = true
					break
				}
				i++
			}
			sb.add(start, i, cString, AttrNone)
			expectDefName = false
			if !closed {
				return lexStateSchemeString
			}
			continue
		}
		if b == '(' || b == '[' {
			i++
			continue
		}
		if b == ')' || b == ']' {
			expectDefName = false
			i++
			continue
		}
		if b == '\'' || b == '`' || b == ',' {
			start := i
			i++
			if b == ',' && i < n && text[i] == '@' {
				i++
			}
			if b == '\'' && i < n && !langIsSchemeDelim(text[i]) {
				for i < n && !langIsSchemeDelim(text[i]) {
					i++
				}
			}
			sb.add(start, i, cVar, AttrNone)
			expectDefName = false
			continue
		}
		if b == '#' {
			// Nested block comment #| ... |#
			if i+1 < n && text[i+1] == '|' {
				start := i
				i += 2
				depth := 1
				for i < n && depth > 0 {
					if i+1 < n && text[i] == '#' && text[i+1] == '|' {
						if depth < 255 {
							depth++
						}
						i += 2
						continue
					}
					if i+1 < n && text[i] == '|' && text[i+1] == '#' {
						depth--
						i += 2
						continue
					}
					i++
				}
				sb.add(start, i, cComment, AttrItalic)
				if depth > 0 {
					return lexStateSchemeBlockBase + uint16(depth)
				}
				continue
			}
			start := i
			if i+1 < n {
				switch text[i+1] {
				case '\\':
					i += 2
					if i < n {
						_, sz := utf8.DecodeRuneInString(text[i:])
						i += sz
						for i < n && !langIsSchemeDelim(text[i]) {
							i++
						}
					}
					sb.add(start, i, cNumber, AttrNone)
					expectDefName = false
					continue
				case ':':
					i += 2
					for i < n && !langIsSchemeDelim(text[i]) {
						i++
					}
					sb.add(start, i, cVar, AttrNone)
					expectDefName = false
					continue
				case '\'':
					i += 2
					sb.add(start, i, cVar, AttrNone)
					expectDefName = false
					continue
				case '(':
					i++
					continue
				}
			}
			i++
			for i < n && !langIsSchemeDelim(text[i]) {
				i++
			}
			tok := text[start:i]
			if tok == "#t" || tok == "#f" || tok == "#true" || tok == "#false" || langIsSchemePrefixedNum(tok) {
				sb.add(start, i, cNumber, AttrNone)
			}
			expectDefName = false
			continue
		}
		start := i
		for i < n && !langIsSchemeDelim(text[i]) {
			i++
		}
		tok := text[start:i]
		if expectDefName {
			sb.add(start, i, cFunc, AttrNone)
			expectDefName = false
			continue
		}
		if langSchemeKeywords[tok] {
			sb.add(start, i, cKeyword, AttrBold)
			if tok == "define" || tok == "define-syntax" || tok == "define-command" || tok == "defmacro" {
				expectDefName = true
			}
		} else if tok == "true" || tok == "false" || tok == "null" || langIsSchemeNum(tok) {
			sb.add(start, i, cNumber, AttrNone)
		} else if langSchemeTypes[tok] || langIsPascal(tok) {
			sb.add(start, i, cType, AttrNone)
		}
	}
	return lexStateNormal
}

func langIsSchemeDelim(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '(', ')', '[', ']', '"', ';', '\'', '`', ',':
		return true
	}
	return false
}

func langIsSchemePrefixedNum(tok string) bool {
	if len(tok) < 3 || tok[0] != '#' {
		return false
	}
	switch tok[1] {
	case 'b', 'B', 'o', 'O', 'd', 'D', 'x', 'X', 'e', 'E', 'i', 'I':
		return true
	}
	return false
}

func langIsSchemeNum(tok string) bool {
	if len(tok) == 0 {
		return false
	}
	idx := 0
	if tok[0] == '+' || tok[0] == '-' {
		if len(tok) == 1 {
			return false
		}
		idx = 1
	}
	if tok[idx] == '.' {
		if idx+1 >= len(tok) || !langIsDigit(tok[idx+1]) {
			return false
		}
	} else if !langIsDigit(tok[idx]) {
		return false
	}
	hasDigit := false
	for i := idx; i < len(tok); i++ {
		c := tok[i]
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case c == '.' || c == '/' || c == '+' || c == '-' || c == 'e' || c == 'E' || c == 'i' || c == 'I':
		default:
			return false
		}
	}
	return hasDigit
}

// --- 2. Go Mode ---

var langGoKeywords = map[string]bool{
	"break": true, "case": true, "chan": true, "const": true, "continue": true,
	"default": true, "defer": true, "else": true, "fallthrough": true, "for": true,
	"func": true, "go": true, "goto": true, "if": true, "import": true,
	"interface": true, "map": true, "package": true, "range": true, "return": true,
	"select": true, "struct": true, "switch": true, "type": true, "var": true,
}

var langGoTypes = map[string]bool{
	"any": true, "bool": true, "byte": true, "comparable": true,
	"complex64": true, "complex128": true, "error": true,
	"float32": true, "float64": true, "int": true, "int8": true,
	"int16": true, "int32": true, "int64": true, "rune": true,
	"string": true, "uint": true, "uint8": true, "uint16": true,
	"uint32": true, "uint64": true, "uintptr": true,
}

var langGoBuiltins = map[string]bool{
	"append": true, "cap": true, "clear": true, "close": true, "complex": true,
	"copy": true, "delete": true, "imag": true, "len": true, "make": true,
	"max": true, "min": true, "new": true, "panic": true, "print": true,
	"println": true, "real": true, "recover": true,
}

func (h *SyntaxHighlighter) lexGo(text string, state uint16, sb *spanBuilder) uint16 {
	n := len(text)
	if n == 0 {
		return state
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cNumber := h.styles.Color("number")
	cType := h.styles.Color("type")
	cFunc := h.styles.Color("function")

	i := 0
	if state == lexStateBlockComment {
		end := strings.Index(text, "*/")
		if end < 0 {
			sb.add(0, n, cComment, AttrItalic)
			return lexStateBlockComment
		}
		i = end + 2
		sb.add(0, i, cComment, AttrItalic)
		state = lexStateNormal
	} else if state == lexStateBacktickString {
		end := strings.IndexByte(text, '`')
		if end < 0 {
			sb.add(0, n, cString, AttrNone)
			return lexStateBacktickString
		}
		i = end + 1
		sb.add(0, i, cString, AttrNone)
		state = lexStateNormal
	}

	expectFuncName := false
	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			i++
			continue
		}
		if b == '/' && i+1 < n {
			if text[i+1] == '/' {
				sb.add(i, n, cComment, AttrItalic)
				return lexStateNormal
			}
			if text[i+1] == '*' {
				start := i
				rel := strings.Index(text[i+2:], "*/")
				if rel < 0 {
					sb.add(start, n, cComment, AttrItalic)
					return lexStateBlockComment
				}
				i = i + 2 + rel + 2
				sb.add(start, i, cComment, AttrItalic)
				continue
			}
		}
		if b == '`' {
			start := i
			rel := strings.IndexByte(text[i+1:], '`')
			if rel < 0 {
				sb.add(start, n, cString, AttrNone)
				return lexStateBacktickString
			}
			i = i + 1 + rel + 1
			sb.add(start, i, cString, AttrNone)
			expectFuncName = false
			continue
		}
		if b == '"' || b == '\'' {
			start := i
			i = langScanQuotedSingleLine(text, i, b)
			sb.add(start, i, cString, AttrNone)
			expectFuncName = false
			continue
		}
		if langIsDigit(b) || (b == '.' && i+1 < n && langIsDigit(text[i+1])) {
			start := i
			i = langScanNumber(text, i)
			sb.add(start, i, cNumber, AttrNone)
			expectFuncName = false
			continue
		}
		if langIsIdentStart(b) {
			start := i
			i++
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			tok := text[start:i]
			if expectFuncName {
				sb.add(start, i, cFunc, AttrNone)
				expectFuncName = false
				continue
			}
			switch {
			case langGoKeywords[tok]:
				sb.add(start, i, cKeyword, AttrBold)
				if tok == "func" {
					expectFuncName = true
				}
			case tok == "true" || tok == "false" || tok == "nil" || tok == "iota":
				sb.add(start, i, cNumber, AttrNone)
			case langGoTypes[tok]:
				sb.add(start, i, cType, AttrNone)
			case langGoBuiltins[tok] || langIsFollowedByCall(text, i):
				sb.add(start, i, cFunc, AttrNone)
			}
			continue
		}
		expectFuncName = false
		i++
	}
	return lexStateNormal
}

// --- 3. C & C++ Mode ---

var langCKeywords = map[string]bool{
	"auto": true, "break": true, "case": true, "const": true, "continue": true,
	"default": true, "do": true, "else": true, "enum": true, "extern": true,
	"for": true, "goto": true, "if": true, "inline": true, "register": true,
	"restrict": true, "return": true, "sizeof": true, "static": true,
	"struct": true, "switch": true, "typedef": true, "union": true,
	"volatile": true, "while": true, "_Alignas": true, "_Alignof": true,
	"_Atomic": true, "_Generic": true, "_Noreturn": true,
	"_Static_assert": true, "_Thread_local": true,
}

var langCPPExtraKeywords = map[string]bool{
	"alignas": true, "alignof": true, "asm": true, "catch": true, "class": true,
	"co_await": true, "co_return": true, "co_yield": true, "concept": true,
	"consteval": true, "constexpr": true, "constinit": true, "const_cast": true,
	"decltype": true, "delete": true, "dynamic_cast": true, "explicit": true,
	"export": true, "final": true, "friend": true, "mutable": true,
	"namespace": true, "new": true, "noexcept": true, "operator": true,
	"override": true, "private": true, "protected": true, "public": true,
	"reinterpret_cast": true, "requires": true, "static_assert": true,
	"static_cast": true, "template": true, "this": true, "throw": true,
	"try": true, "typeid": true, "typename": true, "using": true, "virtual": true,
}

var langCTypes = map[string]bool{
	"void": true, "bool": true, "char": true, "char8_t": true, "char16_t": true,
	"char32_t": true, "wchar_t": true, "short": true, "int": true, "long": true,
	"signed": true, "unsigned": true, "float": true, "double": true,
	"size_t": true, "ssize_t": true, "ptrdiff_t": true, "intptr_t": true,
	"uintptr_t": true, "int8_t": true, "int16_t": true, "int32_t": true,
	"int64_t": true, "uint8_t": true, "uint16_t": true, "uint32_t": true,
	"uint64_t": true, "FILE": true,
}

var langCPPExtraTypes = map[string]bool{
	"string": true, "string_view": true, "vector": true, "map": true,
	"unordered_map": true, "set": true, "unordered_set": true, "pair": true,
	"tuple": true, "optional": true, "variant": true, "span": true,
	"shared_ptr": true, "unique_ptr": true, "weak_ptr": true, "array": true,
}

func (h *SyntaxHighlighter) lexC(text string, state uint16, isCPP bool, sb *spanBuilder) uint16 {
	n := len(text)
	if n == 0 {
		return state
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cNumber := h.styles.Color("number")
	cType := h.styles.Color("type")
	cFunc := h.styles.Color("function")
	cPreproc := h.styles.Color("preprocess")

	i := 0
	if state == lexStateBlockComment {
		end := strings.Index(text, "*/")
		if end < 0 {
			sb.add(0, n, cComment, AttrItalic)
			return lexStateBlockComment
		}
		i = end + 2
		sb.add(0, i, cComment, AttrItalic)
		state = lexStateNormal
	}

	// Preprocessor directive at line start (after optional whitespace).
	first := langSkipSpaces(text, i)
	if i == 0 && first < n && text[first] == '#' {
		start := first
		j := langSkipSpaces(text, first+1)
		for j < n && langIsIdentCont(text[j]) {
			j++
		}
		directive := strings.TrimSpace(text[first+1 : j])
		sb.add(start, j, cPreproc, AttrBold)
		i = j
		// Highlight <header.h> after #include.
		if directive == "include" {
			k := langSkipSpaces(text, i)
			if k < n && text[k] == '<' {
				closeIdx := strings.IndexByte(text[k+1:], '>')
				if closeIdx >= 0 {
					end := k + 1 + closeIdx + 1
					sb.add(k, end, cString, AttrNone)
					i = end
				}
			}
		}
	}

	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			i++
			continue
		}
		if b == '/' && i+1 < n {
			if text[i+1] == '/' {
				sb.add(i, n, cComment, AttrItalic)
				return lexStateNormal
			}
			if text[i+1] == '*' {
				start := i
				rel := strings.Index(text[i+2:], "*/")
				if rel < 0 {
					sb.add(start, n, cComment, AttrItalic)
					return lexStateBlockComment
				}
				i = i + 2 + rel + 2
				sb.add(start, i, cComment, AttrItalic)
				continue
			}
		}
		if b == '"' || b == '\'' {
			start := i
			i = langScanQuotedSingleLine(text, i, b)
			sb.add(start, i, cString, AttrNone)
			continue
		}
		if langIsDigit(b) || (b == '.' && i+1 < n && langIsDigit(text[i+1])) {
			start := i
			i = langScanNumber(text, i)
			sb.add(start, i, cNumber, AttrNone)
			continue
		}
		if langIsIdentStart(b) {
			start := i
			i++
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			tok := text[start:i]
			switch {
			case langCKeywords[tok] || (isCPP && langCPPExtraKeywords[tok]):
				sb.add(start, i, cKeyword, AttrBold)
			case tok == "true" || tok == "false" || tok == "NULL" || (isCPP && tok == "nullptr"):
				sb.add(start, i, cNumber, AttrNone)
			case langCTypes[tok] || (isCPP && langCPPExtraTypes[tok]):
				sb.add(start, i, cType, AttrNone)
			case langIsFollowedByCall(text, i):
				sb.add(start, i, cFunc, AttrNone)
			}
			continue
		}
		i++
	}
	return lexStateNormal
}

// --- 4. Python Mode ---

var langPythonKeywords = map[string]bool{
	"and": true, "as": true, "assert": true, "async": true, "await": true,
	"break": true, "case": true, "class": true, "continue": true, "def": true,
	"del": true, "elif": true, "else": true, "except": true, "finally": true,
	"for": true, "from": true, "global": true, "if": true, "import": true,
	"in": true, "is": true, "lambda": true, "match": true, "nonlocal": true,
	"not": true, "or": true, "pass": true, "raise": true, "return": true,
	"try": true, "type": true, "while": true, "with": true, "yield": true,
}

var langPythonTypes = map[string]bool{
	"int": true, "float": true, "complex": true, "str": true, "bytes": true,
	"bytearray": true, "bool": true, "list": true, "tuple": true, "dict": true,
	"set": true, "frozenset": true, "object": true, "range": true, "slice": true,
	"Exception": true, "ValueError": true, "TypeError": true, "KeyError": true,
	"IndexError": true, "RuntimeError": true, "Any": true, "Optional": true,
	"Union": true, "List": true, "Dict": true, "Tuple": true, "Set": true,
	"Sequence": true, "Mapping": true, "Callable": true,
}

var langPythonBuiltins = map[string]bool{
	"abs": true, "all": true, "any": true, "bin": true, "chr": true,
	"enumerate": true, "filter": true, "getattr": true, "hasattr": true,
	"hex": true, "id": true, "input": true, "isinstance": true,
	"issubclass": true, "iter": true, "len": true, "map": true, "max": true,
	"min": true, "next": true, "oct": true, "open": true, "ord": true,
	"print": true, "repr": true, "reversed": true, "round": true,
	"setattr": true, "sorted": true, "sum": true, "super": true, "zip": true,
}

func langIsPythonStringPrefix(s string) bool {
	if len(s) == 0 || len(s) > 2 {
		return false
	}
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case 'r', 'R', 'f', 'F', 'b', 'B', 'u', 'U':
		default:
			return false
		}
	}
	return true
}

func langScanTripleString(text string, i int, q byte) (int, bool) {
	n := len(text)
	for i < n {
		if text[i] == '\\' {
			i += 2
			if i > n {
				return n, false
			}
			continue
		}
		if i+2 < n && text[i] == q && text[i+1] == q && text[i+2] == q {
			return i + 3, true
		}
		i++
	}
	return n, false
}

func (h *SyntaxHighlighter) lexPython(text string, state uint16, sb *spanBuilder) uint16 {
	n := len(text)
	if n == 0 {
		return state
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cNumber := h.styles.Color("number")
	cType := h.styles.Color("type")
	cFunc := h.styles.Color("function")
	cVar := h.styles.Color("variable")
	cPreproc := h.styles.Color("preprocess")

	i := 0
	if state == lexStateTripleDoubleStr || state == lexStateTripleSingleStr {
		q := byte('"')
		if state == lexStateTripleSingleStr {
			q = '\''
		}
		end, closed := langScanTripleString(text, 0, q)
		sb.add(0, end, cString, AttrNone)
		if !closed {
			return state
		}
		i = end
		state = lexStateNormal
	}

	// Decorator at start of line.
	if i == 0 {
		first := langSkipSpaces(text, 0)
		if first < n && text[first] == '@' {
			j := first + 1
			for j < n && (langIsIdentCont(text[j]) || text[j] == '.') {
				j++
			}
			sb.add(first, j, cPreproc, AttrNone)
			i = j
		}
	}

	expectFuncName := false
	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			i++
			continue
		}
		if b == '#' {
			sb.add(i, n, cComment, AttrItalic)
			return lexStateNormal
		}
		if b == '"' || b == '\'' {
			start := i
			if i+2 < n && text[i+1] == b && text[i+2] == b {
				end, closed := langScanTripleString(text, i+3, b)
				sb.add(start, end, cString, AttrNone)
				if !closed {
					if b == '"' {
						return lexStateTripleDoubleStr
					}
					return lexStateTripleSingleStr
				}
				i = end
				expectFuncName = false
				continue
			}
			i = langScanQuotedSingleLine(text, i, b)
			sb.add(start, i, cString, AttrNone)
			expectFuncName = false
			continue
		}
		if langIsDigit(b) || (b == '.' && i+1 < n && langIsDigit(text[i+1])) {
			start := i
			i = langScanNumber(text, i)
			sb.add(start, i, cNumber, AttrNone)
			expectFuncName = false
			continue
		}
		if langIsIdentStart(b) {
			start := i
			i++
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			tok := text[start:i]
			// Handle prefixed strings like r"...", f"""...""", b'...'.
			if i < n && (text[i] == '"' || text[i] == '\'') && langIsPythonStringPrefix(tok) {
				q := text[i]
				if i+2 < n && text[i+1] == q && text[i+2] == q {
					end, closed := langScanTripleString(text, i+3, q)
					sb.add(start, end, cString, AttrNone)
					if !closed {
						if q == '"' {
							return lexStateTripleDoubleStr
						}
						return lexStateTripleSingleStr
					}
					i = end
					expectFuncName = false
					continue
				}
				i = langScanQuotedSingleLine(text, i, q)
				sb.add(start, i, cString, AttrNone)
				expectFuncName = false
				continue
			}
			if expectFuncName {
				sb.add(start, i, cFunc, AttrNone)
				expectFuncName = false
				continue
			}
			switch {
			case langPythonKeywords[tok]:
				sb.add(start, i, cKeyword, AttrBold)
				if tok == "def" {
					expectFuncName = true
				}
			case tok == "True" || tok == "False" || tok == "None":
				sb.add(start, i, cNumber, AttrNone)
			case tok == "self" || tok == "cls":
				sb.add(start, i, cVar, AttrNone)
			case langPythonTypes[tok]:
				sb.add(start, i, cType, AttrNone)
			case langPythonBuiltins[tok] || langIsFollowedByCall(text, i):
				sb.add(start, i, cFunc, AttrNone)
			}
			continue
		}
		expectFuncName = false
		i++
	}
	return lexStateNormal
}

// --- 5. Rust Mode ---

var langRustKeywords = map[string]bool{
	"as": true, "async": true, "await": true, "break": true, "const": true,
	"continue": true, "crate": true, "dyn": true, "else": true, "enum": true,
	"extern": true, "fn": true, "for": true, "if": true, "impl": true,
	"in": true, "let": true, "loop": true, "match": true, "mod": true,
	"move": true, "mut": true, "pub": true, "ref": true, "return": true,
	"self": true, "Self": true, "static": true, "struct": true, "super": true,
	"trait": true, "type": true, "unsafe": true, "use": true, "where": true,
	"while": true,
}

var langRustTypes = map[string]bool{
	"bool": true, "char": true, "str": true, "i8": true, "i16": true,
	"i32": true, "i64": true, "i128": true, "isize": true, "u8": true,
	"u16": true, "u32": true, "u64": true, "u128": true, "usize": true,
	"f32": true, "f64": true, "String": true, "Vec": true, "Option": true,
	"Result": true, "Box": true, "Rc": true, "Arc": true, "HashMap": true,
	"HashSet": true, "BTreeMap": true, "BTreeSet": true, "Cow": true,
	"Pin": true, "PhantomData": true,
}

func (h *SyntaxHighlighter) lexRust(text string, state uint16, sb *spanBuilder) uint16 {
	n := len(text)
	if n == 0 {
		return state
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cNumber := h.styles.Color("number")
	cType := h.styles.Color("type")
	cFunc := h.styles.Color("function")
	cVar := h.styles.Color("variable")
	cPreproc := h.styles.Color("preprocess")

	i := 0
	// Rust supports nested /* /* ... */ */ block comments!
	if state >= lexStateBlockComment && state <= lexStateBlockCommentMax {
		depth := int(state)
		start := 0
		for i < n && depth > 0 {
			if i+1 < n && text[i] == '/' && text[i+1] == '*' {
				if depth < int(lexStateBlockCommentMax) {
					depth++
				}
				i += 2
				continue
			}
			if i+1 < n && text[i] == '*' && text[i+1] == '/' {
				depth--
				i += 2
				continue
			}
			i++
		}
		sb.add(start, i, cComment, AttrItalic)
		if depth > 0 {
			return uint16(depth)
		}
		state = lexStateNormal
	}

	expectFuncName := false
	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			i++
			continue
		}
		// Attributes #[...] or #![...]
		if b == '#' && ((i+1 < n && text[i+1] == '[') || (i+2 < n && text[i+1] == '!' && text[i+2] == '[')) {
			start := i
			depth := 0
			for i < n {
				if text[i] == '[' {
					depth++
				} else if text[i] == ']' {
					depth--
					i++
					if depth <= 0 {
						break
					}
					continue
				} else if text[i] == '"' {
					i = langScanQuotedSingleLine(text, i, '"')
					continue
				}
				i++
			}
			sb.add(start, i, cPreproc, AttrNone)
			expectFuncName = false
			continue
		}
		if b == '/' && i+1 < n {
			if text[i+1] == '/' {
				sb.add(i, n, cComment, AttrItalic)
				return lexStateNormal
			}
			if text[i+1] == '*' {
				start := i
				i += 2
				depth := 1
				for i < n && depth > 0 {
					if i+1 < n && text[i] == '/' && text[i+1] == '*' {
						if depth < int(lexStateBlockCommentMax) {
							depth++
						}
						i += 2
						continue
					}
					if i+1 < n && text[i] == '*' && text[i+1] == '/' {
						depth--
						i += 2
						continue
					}
					i++
				}
				sb.add(start, i, cComment, AttrItalic)
				if depth > 0 {
					return uint16(depth)
				}
				continue
			}
		}
		// Raw string literal r"..." or r#"..."# (single line).
		if b == 'r' && i+1 < n && (text[i+1] == '"' || text[i+1] == '#') {
			j := i + 1
			hashes := 0
			for j < n && text[j] == '#' {
				hashes++
				j++
			}
			if j < n && text[j] == '"' {
				start := i
				j++
				for j < n {
					if text[j] == '"' {
						k := j + 1
						matched := 0
						for matched < hashes && k < n && text[k] == '#' {
							matched++
							k++
						}
						if matched == hashes {
							j = k
							break
						}
					}
					j++
				}
				sb.add(start, j, cString, AttrNone)
				i = j
				expectFuncName = false
				continue
			}
		}
		// Byte string b"..." or byte char b'x'
		if b == 'b' && i+1 < n && (text[i+1] == '"' || text[i+1] == '\'') {
			start := i
			i = langScanQuotedSingleLine(text, i+1, text[i+1])
			sb.add(start, i, cString, AttrNone)
			expectFuncName = false
			continue
		}
		if b == '"' {
			start := i
			i = langScanQuotedSingleLine(text, i, '"')
			sb.add(start, i, cString, AttrNone)
			expectFuncName = false
			continue
		}
		// Char literal vs lifetime ('a, 'static, '_).
		if b == '\'' {
			start := i
			if i+1 < n && text[i+1] == '\\' {
				i = langScanQuotedSingleLine(text, i, '\'')
				sb.add(start, i, cString, AttrNone)
				expectFuncName = false
				continue
			}
			// Check for single-rune char literal: 'x'
			if i+1 < n {
				_, rsz := utf8.DecodeRuneInString(text[i+1:])
				if i+1+rsz < n && text[i+1+rsz] == '\'' {
					i = i + 1 + rsz + 1
					sb.add(start, i, cString, AttrNone)
					expectFuncName = false
					continue
				}
			}
			// Lifetime 'ident
			if i+1 < n && langIsIdentStart(text[i+1]) {
				i += 2
				for i < n && langIsIdentCont(text[i]) {
					i++
				}
				sb.add(start, i, cVar, AttrItalic)
				expectFuncName = false
				continue
			}
			i++
			continue
		}
		if langIsDigit(b) {
			start := i
			i = langScanNumber(text, i)
			sb.add(start, i, cNumber, AttrNone)
			expectFuncName = false
			continue
		}
		if langIsIdentStart(b) {
			start := i
			i++
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			tok := text[start:i]
			// Macro invocation ident!
			if i < n && text[i] == '!' && (i+1 >= n || text[i+1] != '=') {
				i++
				sb.add(start, i, cPreproc, AttrNone)
				expectFuncName = false
				continue
			}
			if expectFuncName {
				sb.add(start, i, cFunc, AttrNone)
				expectFuncName = false
				continue
			}
			switch {
			case langRustKeywords[tok]:
				sb.add(start, i, cKeyword, AttrBold)
				if tok == "fn" {
					expectFuncName = true
				}
			case tok == "true" || tok == "false":
				sb.add(start, i, cNumber, AttrNone)
			case langRustTypes[tok] || langIsPascal(tok):
				sb.add(start, i, cType, AttrNone)
			case langIsFollowedByCall(text, i):
				sb.add(start, i, cFunc, AttrNone)
			}
			continue
		}
		expectFuncName = false
		i++
	}
	return lexStateNormal
}

// --- 6. JS & TS Mode ---

var langJSKeywords = map[string]bool{
	"async": true, "await": true, "break": true, "case": true, "catch": true,
	"class": true, "const": true, "continue": true, "debugger": true,
	"default": true, "delete": true, "do": true, "else": true, "export": true,
	"extends": true, "finally": true, "for": true, "from": true,
	"function": true, "get": true, "if": true, "import": true, "in": true,
	"instanceof": true, "let": true, "new": true, "of": true, "return": true,
	"set": true, "static": true, "super": true, "switch": true, "this": true,
	"throw": true, "try": true, "typeof": true, "var": true, "void": true,
	"while": true, "with": true, "yield": true,
}

var langTSExtraKeywords = map[string]bool{
	"abstract": true, "as": true, "asserts": true, "declare": true, "enum": true,
	"implements": true, "infer": true, "interface": true, "is": true,
	"keyof": true, "module": true, "namespace": true, "override": true,
	"private": true, "protected": true, "public": true, "readonly": true,
	"satisfies": true, "type": true, "unique": true,
}

var langJSTypes = map[string]bool{
	"Array": true, "BigInt": true, "Boolean": true, "Date": true, "Error": true,
	"Function": true, "Map": true, "Math": true, "Number": true, "Object": true,
	"Promise": true, "RegExp": true, "Set": true, "String": true, "Symbol": true,
	"WeakMap": true, "WeakSet": true,
}

var langTSExtraTypes = map[string]bool{
	"any": true, "bigint": true, "boolean": true, "never": true, "number": true,
	"object": true, "string": true, "symbol": true, "unknown": true,
	"Record": true, "Partial": true, "Required": true, "Readonly": true,
	"Pick": true, "Omit": true, "Exclude": true, "Extract": true,
	"ReturnType": true,
}

func langScanTemplateString(text string, i int) (int, bool) {
	n := len(text)
	for i < n {
		if text[i] == '\\' {
			i += 2
			if i > n {
				return n, false
			}
			continue
		}
		if text[i] == '`' {
			return i + 1, true
		}
		i++
	}
	return n, false
}

func (h *SyntaxHighlighter) lexJS(text string, state uint16, isTS bool, sb *spanBuilder) uint16 {
	n := len(text)
	if n == 0 {
		return state
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cNumber := h.styles.Color("number")
	cType := h.styles.Color("type")
	cFunc := h.styles.Color("function")
	cPreproc := h.styles.Color("preprocess")

	i := 0
	if state == lexStateBlockComment {
		end := strings.Index(text, "*/")
		if end < 0 {
			sb.add(0, n, cComment, AttrItalic)
			return lexStateBlockComment
		}
		i = end + 2
		sb.add(0, i, cComment, AttrItalic)
		state = lexStateNormal
	} else if state == lexStateBacktickString {
		end, closed := langScanTemplateString(text, 0)
		sb.add(0, end, cString, AttrNone)
		if !closed {
			return lexStateBacktickString
		}
		i = end
		state = lexStateNormal
	}

	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			i++
			continue
		}
		if b == '@' && i+1 < n && langIsIdentStart(text[i+1]) {
			start := i
			i += 2
			for i < n && (langIsIdentCont(text[i]) || text[i] == '.') {
				i++
			}
			sb.add(start, i, cPreproc, AttrNone)
			continue
		}
		if b == '/' && i+1 < n {
			if text[i+1] == '/' {
				sb.add(i, n, cComment, AttrItalic)
				return lexStateNormal
			}
			if text[i+1] == '*' {
				start := i
				rel := strings.Index(text[i+2:], "*/")
				if rel < 0 {
					sb.add(start, n, cComment, AttrItalic)
					return lexStateBlockComment
				}
				i = i + 2 + rel + 2
				sb.add(start, i, cComment, AttrItalic)
				continue
			}
		}
		if b == '`' {
			start := i
			end, closed := langScanTemplateString(text, i+1)
			sb.add(start, end, cString, AttrNone)
			if !closed {
				return lexStateBacktickString
			}
			i = end
			continue
		}
		if b == '"' || b == '\'' {
			start := i
			i = langScanQuotedSingleLine(text, i, b)
			sb.add(start, i, cString, AttrNone)
			continue
		}
		if langIsDigit(b) || (b == '.' && i+1 < n && langIsDigit(text[i+1])) {
			start := i
			i = langScanNumber(text, i)
			sb.add(start, i, cNumber, AttrNone)
			continue
		}
		if langIsIdentStart(b) || b == '$' {
			start := i
			i++
			for i < n && (langIsIdentCont(text[i]) || text[i] == '$') {
				i++
			}
			tok := text[start:i]
			switch {
			case langJSKeywords[tok] || (isTS && langTSExtraKeywords[tok]):
				sb.add(start, i, cKeyword, AttrBold)
			case tok == "true" || tok == "false" || tok == "null" || tok == "undefined" || tok == "NaN" || tok == "Infinity":
				sb.add(start, i, cNumber, AttrNone)
			case langJSTypes[tok] || (isTS && langTSExtraTypes[tok]):
				sb.add(start, i, cType, AttrNone)
			case langIsFollowedByCall(text, i):
				sb.add(start, i, cFunc, AttrNone)
			}
			continue
		}
		i++
	}
	return lexStateNormal
}

// --- 7. Shell Mode ---

var langShellKeywords = map[string]bool{
	"if": true, "then": true, "else": true, "elif": true, "fi": true,
	"case": true, "esac": true, "in": true, "for": true, "while": true,
	"until": true, "do": true, "done": true, "function": true, "select": true,
	"time": true, "local": true, "export": true, "readonly": true,
	"declare": true, "typeset": true, "unset": true, "return": true,
	"exit": true, "break": true, "continue": true, "shift": true,
	"source": true, "eval": true, "exec": true, "trap": true, "set": true,
}

func (h *SyntaxHighlighter) lexShell(text string, state uint16, sb *spanBuilder) uint16 {
	n := len(text)
	if n == 0 {
		return state
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cNumber := h.styles.Color("number")
	cVar := h.styles.Color("variable")
	cPreproc := h.styles.Color("preprocess")

	i := 0
	if state == lexStateSingleQuoteStr {
		end := strings.IndexByte(text, '\'')
		if end < 0 {
			sb.add(0, n, cString, AttrNone)
			return lexStateSingleQuoteStr
		}
		i = end + 1
		sb.add(0, i, cString, AttrNone)
		state = lexStateNormal
	} else if state == lexStateDoubleQuoteStr {
		start := 0
		closed := false
		for i < n {
			if text[i] == '\\' {
				i += 2
				if i > n {
					i = n
				}
				continue
			}
			if text[i] == '"' {
				i++
				closed = true
				break
			}
			i++
		}
		sb.add(start, i, cString, AttrNone)
		if !closed {
			return lexStateDoubleQuoteStr
		}
		state = lexStateNormal
	}

	// Shebang on line.
	if i == 0 && strings.HasPrefix(text, "#!") {
		sb.add(0, n, cPreproc, AttrNone)
		return lexStateNormal
	}

	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			i++
			continue
		}
		if b == '#' && (i == 0 || text[i-1] == ' ' || text[i-1] == '\t' || text[i-1] == ';') {
			sb.add(i, n, cComment, AttrItalic)
			return lexStateNormal
		}
		if b == '\'' {
			start := i
			rel := strings.IndexByte(text[i+1:], '\'')
			if rel < 0 {
				sb.add(start, n, cString, AttrNone)
				return lexStateSingleQuoteStr
			}
			i = i + 1 + rel + 1
			sb.add(start, i, cString, AttrNone)
			continue
		}
		if b == '"' {
			start := i
			i++
			closed := false
			for i < n {
				if text[i] == '\\' {
					i += 2
					if i > n {
						i = n
					}
					continue
				}
				if text[i] == '"' {
					i++
					closed = true
					break
				}
				i++
			}
			sb.add(start, i, cString, AttrNone)
			if !closed {
				return lexStateDoubleQuoteStr
			}
			continue
		}
		if b == '$' {
			start := i
			i++
			if i < n && text[i] == '{' {
				closeIdx := strings.IndexByte(text[i+1:], '}')
				if closeIdx >= 0 {
					i = i + 1 + closeIdx + 1
				} else {
					i = n
				}
				sb.add(start, i, cVar, AttrNone)
				continue
			}
			if i < n && text[i] == '(' {
				i++
				sb.add(start, i, cVar, AttrNone)
				continue
			}
			if i < n && (text[i] == '?' || text[i] == '@' || text[i] == '*' || text[i] == '#' || text[i] == '$' || text[i] == '!' || langIsDigit(text[i])) {
				i++
				sb.add(start, i, cVar, AttrNone)
				continue
			}
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			if i > start+1 {
				sb.add(start, i, cVar, AttrNone)
			}
			continue
		}
		if langIsDigit(b) && (i == 0 || text[i-1] == ' ' || text[i-1] == '\t' || text[i-1] == '=' || text[i-1] == '(') {
			start := i
			i = langScanNumber(text, i)
			sb.add(start, i, cNumber, AttrNone)
			continue
		}
		if langIsIdentStart(b) {
			start := i
			i++
			for i < n && (langIsIdentCont(text[i]) || text[i] == '-') {
				i++
			}
			tok := text[start:i]
			if i < n && text[i] == '=' {
				sb.add(start, i, cVar, AttrNone)
			} else if langShellKeywords[tok] {
				sb.add(start, i, cKeyword, AttrBold)
			}
			continue
		}
		i++
	}
	return lexStateNormal
}

// --- 8. Makefile Mode ---

var langMakefileKeywords = map[string]bool{
	"ifeq": true, "ifneq": true, "ifdef": true, "ifndef": true, "else": true,
	"endif": true, "include": true, "-include": true, "sinclude": true,
	"override": true, "export": true, "unexport": true, "define": true,
	"endef": true, "vpath": true,
}

func (h *SyntaxHighlighter) lexMakefile(text string, sb *spanBuilder) {
	n := len(text)
	if n == 0 {
		return
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cFunc := h.styles.Color("function")
	cVar := h.styles.Color("variable")

	first := langSkipSpaces(text, 0)
	if first < n && text[first] == '#' {
		sb.add(first, n, cComment, AttrItalic)
		return
	}

	i := 0
	// Non-recipe lines (not starting with tab) may be targets, variable assignments, or directives.
	if text[0] != '\t' {
		// Check directive keyword at line start.
		j := first
		for j < n && (langIsIdentCont(text[j]) || text[j] == '-' || text[j] == '.') {
			j++
		}
		word := text[first:j]
		if langMakefileKeywords[word] {
			sb.add(first, j, cKeyword, AttrBold)
			i = j
		} else {
			// Scan for variable assignment (=, :=, ?=, +=, !=) or target (:).
			assignIdx := -1
			colonIdx := -1
			for k := 0; k < n; k++ {
				if text[k] == '#' {
					break
				}
				if text[k] == '=' {
					if k > 0 && (text[k-1] == ':' || text[k-1] == '?' || text[k-1] == '+' || text[k-1] == '!') {
						assignIdx = k - 1
					} else {
						assignIdx = k
					}
					break
				}
				if text[k] == ':' && colonIdx < 0 {
					if k+1 < n && text[k+1] == '=' {
						assignIdx = k
						break
					}
					colonIdx = k
				}
			}
			if assignIdx > 0 {
				endVar := assignIdx
				for endVar > first && (text[endVar-1] == ' ' || text[endVar-1] == '\t') {
					endVar--
				}
				sb.add(first, endVar, cVar, AttrNone)
				i = assignIdx
			} else if colonIdx > 0 {
				sb.add(first, colonIdx, cFunc, AttrBold)
				i = colonIdx + 1
			}
		}
	}

	for i < n {
		b := text[i]
		if b == '#' {
			sb.add(i, n, cComment, AttrItalic)
			return
		}
		if b == '$' {
			start := i
			if i+1 < n && (text[i+1] == '(' || text[i+1] == '{') {
				closeChar := byte(')')
				if text[i+1] == '{' {
					closeChar = '}'
				}
				closeIdx := strings.IndexByte(text[i+2:], closeChar)
				if closeIdx >= 0 {
					i = i + 2 + closeIdx + 1
				} else {
					i = n
				}
				sb.add(start, i, cVar, AttrNone)
				continue
			}
			if i+1 < n {
				i += 2
				sb.add(start, i, cVar, AttrNone)
				continue
			}
		}
		if b == '"' || b == '\'' {
			start := i
			i = langScanQuotedSingleLine(text, i, b)
			sb.add(start, i, cString, AttrNone)
			continue
		}
		i++
	}
}

// --- 9. JSON Mode ---

func (h *SyntaxHighlighter) lexJSON(text string, sb *spanBuilder) {
	n := len(text)
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cNumber := h.styles.Color("number")
	cVar := h.styles.Color("variable")

	i := 0
	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			i++
			continue
		}
		if b == '"' {
			start := i
			i = langScanQuotedSingleLine(text, i, '"')
			after := langSkipSpaces(text, i)
			if after < n && text[after] == ':' {
				sb.add(start, i, cVar, AttrNone)
			} else {
				sb.add(start, i, cString, AttrNone)
			}
			continue
		}
		if langIsDigit(b) || (b == '-' && i+1 < n && langIsDigit(text[i+1])) {
			start := i
			if b == '-' {
				i++
			}
			i = langScanNumber(text, i)
			sb.add(start, i, cNumber, AttrNone)
			continue
		}
		if langIsIdentStart(b) {
			start := i
			i++
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			tok := text[start:i]
			if tok == "true" || tok == "false" || tok == "null" {
				sb.add(start, i, cKeyword, AttrBold)
			}
			continue
		}
		i++
	}
}

// --- 10. YAML Mode ---

func (h *SyntaxHighlighter) lexYAML(text string, sb *spanBuilder) {
	n := len(text)
	if n == 0 {
		return
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cNumber := h.styles.Color("number")
	cVar := h.styles.Color("variable")
	cType := h.styles.Color("type")
	cPreproc := h.styles.Color("preprocess")

	first := langSkipSpaces(text, 0)
	if first >= n {
		return
	}
	if text[first] == '#' {
		sb.add(first, n, cComment, AttrItalic)
		return
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "---" || trimmed == "..." {
		sb.add(first, n, cPreproc, AttrBold)
		return
	}

	i := first
	// Skip list bullet "- " if present.
	if text[i] == '-' && (i+1 == n || text[i+1] == ' ' || text[i+1] == '\t') {
		i = langSkipSpaces(text, i+1)
	}

	// Check for mapping key "key:" before any quote/comment.
	if i < n && text[i] != '"' && text[i] != '\'' && text[i] != '#' {
		for k := i; k < n; k++ {
			if text[k] == '#' && k > 0 && (text[k-1] == ' ' || text[k-1] == '\t') {
				break
			}
			if text[k] == ':' && (k+1 == n || text[k+1] == ' ' || text[k+1] == '\t') {
				if k > i {
					sb.add(i, k, cVar, AttrNone)
				}
				i = k + 1
				break
			}
		}
	}

	// Highlight value portion.
	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' {
			i++
			continue
		}
		if b == '#' && (i == 0 || text[i-1] == ' ' || text[i-1] == '\t') {
			sb.add(i, n, cComment, AttrItalic)
			return
		}
		if b == '"' || b == '\'' {
			start := i
			i = langScanQuotedSingleLine(text, i, b)
			sb.add(start, i, cString, AttrNone)
			continue
		}
		if b == '&' || b == '*' || b == '!' {
			start := i
			i++
			for i < n && text[i] != ' ' && text[i] != '\t' && text[i] != ',' && text[i] != ']' && text[i] != '}' {
				i++
			}
			sb.add(start, i, cType, AttrNone)
			continue
		}
		if langIsDigit(b) || ((b == '-' || b == '+') && i+1 < n && langIsDigit(text[i+1])) {
			start := i
			if b == '-' || b == '+' {
				i++
			}
			i = langScanNumber(text, i)
			if i == n || text[i] == ' ' || text[i] == '\t' || text[i] == ',' || text[i] == ']' || text[i] == '}' {
				sb.add(start, i, cNumber, AttrNone)
			}
			continue
		}
		if langIsIdentStart(b) || b == '~' {
			start := i
			i++
			for i < n && (langIsIdentCont(text[i]) || text[i] == '-') {
				i++
			}
			tok := strings.ToLower(text[start:i])
			if tok == "true" || tok == "false" || tok == "null" || tok == "yes" || tok == "no" || tok == "~" {
				sb.add(start, i, cKeyword, AttrBold)
			}
			continue
		}
		i++
	}
}

// --- 11. TOML Mode ---

func (h *SyntaxHighlighter) lexTOML(text string, state uint16, sb *spanBuilder) uint16 {
	n := len(text)
	if n == 0 {
		return state
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cNumber := h.styles.Color("number")
	cVar := h.styles.Color("variable")
	cHead2 := h.styles.Color("heading2")

	i := 0
	if state == lexStateTripleDoubleStr || state == lexStateTripleSingleStr {
		q := byte('"')
		if state == lexStateTripleSingleStr {
			q = '\''
		}
		end, closed := langScanTripleString(text, 0, q)
		sb.add(0, end, cString, AttrNone)
		if !closed {
			return state
		}
		i = end
		state = lexStateNormal
	}

	if i == 0 {
		first := langSkipSpaces(text, 0)
		if first >= n {
			return lexStateNormal
		}
		if text[first] == '#' {
			sb.add(first, n, cComment, AttrItalic)
			return lexStateNormal
		}
		// Section header [table] or [[array_table]].
		if text[first] == '[' {
			closeIdx := strings.LastIndexByte(text, ']')
			if closeIdx > first {
				sb.add(first, closeIdx+1, cHead2, AttrBold)
				i = closeIdx + 1
			}
		} else {
			// Key before '='.
			eqIdx := strings.IndexByte(text[first:], '=')
			if eqIdx > 0 {
				keyEnd := first + eqIdx
				for keyEnd > first && (text[keyEnd-1] == ' ' || text[keyEnd-1] == '\t') {
					keyEnd--
				}
				sb.add(first, keyEnd, cVar, AttrNone)
				i = first + eqIdx + 1
			}
		}
	}

	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' {
			i++
			continue
		}
		if b == '#' {
			sb.add(i, n, cComment, AttrItalic)
			return lexStateNormal
		}
		if b == '"' || b == '\'' {
			start := i
			if i+2 < n && text[i+1] == b && text[i+2] == b {
				end, closed := langScanTripleString(text, i+3, b)
				sb.add(start, end, cString, AttrNone)
				if !closed {
					if b == '"' {
						return lexStateTripleDoubleStr
					}
					return lexStateTripleSingleStr
				}
				i = end
				continue
			}
			i = langScanQuotedSingleLine(text, i, b)
			sb.add(start, i, cString, AttrNone)
			continue
		}
		if langIsDigit(b) || ((b == '+' || b == '-') && i+1 < n && langIsDigit(text[i+1])) {
			start := i
			if b == '+' || b == '-' {
				i++
			}
			i = langScanNumber(text, i)
			// Also cover ISO-8601 date/time suffixes like 2026-12-21T14:00:00Z.
			for i < n && (langIsDigit(text[i]) || text[i] == '-' || text[i] == ':' || text[i] == 'T' || text[i] == 'Z' || text[i] == '.') {
				i++
			}
			sb.add(start, i, cNumber, AttrNone)
			continue
		}
		if langIsIdentStart(b) {
			start := i
			i++
			for i < n && (langIsIdentCont(text[i]) || text[i] == '-') {
				i++
			}
			tok := text[start:i]
			if tok == "true" || tok == "false" || tok == "inf" || tok == "nan" {
				sb.add(start, i, cKeyword, AttrBold)
			}
			continue
		}
		i++
	}
	return lexStateNormal
}

// --- 12. INI Mode ---

func (h *SyntaxHighlighter) lexINI(text string, sb *spanBuilder) {
	n := len(text)
	first := langSkipSpaces(text, 0)
	if first >= n {
		return
	}
	cKeyword := h.styles.Color("keyword")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cNumber := h.styles.Color("number")
	cVar := h.styles.Color("variable")
	cHead2 := h.styles.Color("heading2")

	if text[first] == ';' || text[first] == '#' {
		sb.add(first, n, cComment, AttrItalic)
		return
	}
	if text[first] == '[' {
		closeIdx := strings.IndexByte(text[first:], ']')
		if closeIdx > 0 {
			sb.add(first, first+closeIdx+1, cHead2, AttrBold)
			rest := langSkipSpaces(text, first+closeIdx+1)
			if rest < n && (text[rest] == ';' || text[rest] == '#') {
				sb.add(rest, n, cComment, AttrItalic)
			}
			return
		}
	}

	i := first
	sepIdx := strings.IndexAny(text[first:], "=:")
	if sepIdx > 0 {
		keyEnd := first + sepIdx
		for keyEnd > first && (text[keyEnd-1] == ' ' || text[keyEnd-1] == '\t') {
			keyEnd--
		}
		sb.add(first, keyEnd, cVar, AttrNone)
		i = first + sepIdx + 1
	}

	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' {
			i++
			continue
		}
		if b == ';' || b == '#' {
			sb.add(i, n, cComment, AttrItalic)
			return
		}
		if b == '"' || b == '\'' {
			start := i
			i = langScanQuotedSingleLine(text, i, b)
			sb.add(start, i, cString, AttrNone)
			continue
		}
		if langIsDigit(b) || (b == '-' && i+1 < n && langIsDigit(text[i+1])) {
			start := i
			if b == '-' {
				i++
			}
			i = langScanNumber(text, i)
			sb.add(start, i, cNumber, AttrNone)
			continue
		}
		if langIsIdentStart(b) {
			start := i
			i++
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			tok := strings.ToLower(text[start:i])
			if tok == "true" || tok == "false" || tok == "yes" || tok == "no" || tok == "on" || tok == "off" {
				sb.add(start, i, cKeyword, AttrBold)
			}
			continue
		}
		i++
	}
}

// --- 13. Markdown Mode ---

func (h *SyntaxHighlighter) lexMarkdown(text string, state uint16, sb *spanBuilder) uint16 {
	n := len(text)
	if n == 0 {
		return state
	}
	cHead1 := h.styles.Color("heading1")
	cHead2 := h.styles.Color("heading2")
	cHead3 := h.styles.Color("heading3")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cKeyword := h.styles.Color("keyword")
	cType := h.styles.Color("type")
	cOp := h.styles.Color("operator")

	first := langSkipSpaces(text, 0)

	// Handle fenced code block boundaries (``` or ~~~).
	if first < n && first <= 3 {
		if strings.HasPrefix(text[first:], "```") {
			sb.add(first, n, cComment, AttrItalic)
			if state == lexStateMarkdownFenceBT {
				return lexStateNormal
			}
			if state == lexStateNormal {
				return lexStateMarkdownFenceBT
			}
		} else if strings.HasPrefix(text[first:], "~~~") {
			sb.add(first, n, cComment, AttrItalic)
			if state == lexStateMarkdownFenceTil {
				return lexStateNormal
			}
			if state == lexStateNormal {
				return lexStateMarkdownFenceTil
			}
		}
	}

	if state == lexStateMarkdownFenceBT || state == lexStateMarkdownFenceTil {
		sb.add(0, n, cString, AttrNone)
		return state
	}

	if first >= n {
		return lexStateNormal
	}

	// ATX headings: #, ##, ###...
	if text[first] == '#' {
		level := 0
		for first+level < n && text[first+level] == '#' && level < 6 {
			level++
		}
		if first+level == n || text[first+level] == ' ' || text[first+level] == '\t' {
			col := cHead3
			if level == 1 {
				col = cHead1
			} else if level == 2 {
				col = cHead2
			}
			sb.add(first, n, col, AttrBold)
			return lexStateNormal
		}
	}

	// Blockquote.
	if text[first] == '>' {
		sb.add(first, n, cComment, AttrItalic)
		return lexStateNormal
	}

	i := first
	// List bullets (- , * , + , or 1. ).
	if (text[i] == '-' || text[i] == '*' || text[i] == '+') && i+1 < n && (text[i+1] == ' ' || text[i+1] == '\t') {
		sb.add(i, i+1, cOp, AttrBold)
		i += 2
	} else if langIsDigit(text[i]) {
		j := i
		for j < n && langIsDigit(text[j]) {
			j++
		}
		if j < n && (text[j] == '.' || text[j] == ')') && j+1 < n && text[j+1] == ' ' {
			sb.add(i, j+1, cOp, AttrBold)
			i = j + 2
		}
	}

	// Inline elements: `code`, **bold**, __bold__, [text](url).
	for i < n {
		b := text[i]
		if b == '`' {
			start := i
			rel := strings.IndexByte(text[i+1:], '`')
			if rel >= 0 {
				i = i + 1 + rel + 1
				sb.add(start, i, cString, AttrNone)
				continue
			}
		}
		if (b == '*' || b == '_') && i+1 < n && text[i+1] == b {
			delim := text[i : i+2]
			rel := strings.Index(text[i+2:], delim)
			if rel > 0 {
				end := i + 2 + rel + 2
				sb.add(i, end, cKeyword, AttrBold)
				i = end
				continue
			}
		}
		if b == '[' {
			closeBr := strings.IndexByte(text[i+1:], ']')
			if closeBr > 0 {
				afterBr := i + 1 + closeBr + 1
				if afterBr < n && text[afterBr] == '(' {
					closePar := strings.IndexByte(text[afterBr+1:], ')')
					if closePar >= 0 {
						end := afterBr + 1 + closePar + 1
						sb.add(i, end, cType, AttrUnderline)
						i = end
						continue
					}
				}
			}
		}
		i++
	}
	return lexStateNormal
}

// --- 14. Org Mode ---

func (h *SyntaxHighlighter) lexOrg(text string, state uint16, sb *spanBuilder) uint16 {
	n := len(text)
	if n == 0 {
		return state
	}
	cHead1 := h.styles.Color("heading1")
	cHead2 := h.styles.Color("heading2")
	cHead3 := h.styles.Color("heading3")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cPreproc := h.styles.Color("preprocess")
	cType := h.styles.Color("type")
	cErr := h.styles.Color("error")
	cOK := h.styles.Color("ok")

	first := langSkipSpaces(text, 0)
	upperTrim := ""
	if first < n && text[first] == '#' && first+1 < n && text[first+1] == '+' {
		upperTrim = strings.ToUpper(text[first:])
	}

	if state == lexStateOrgSrcBlock {
		if strings.HasPrefix(upperTrim, "#+END_SRC") {
			sb.add(first, n, cPreproc, AttrBold)
			return lexStateNormal
		}
		sb.add(0, n, cString, AttrNone)
		return lexStateOrgSrcBlock
	}

	if first >= n {
		return lexStateNormal
	}

	// Org directives (#+TITLE, #+BEGIN_SRC, #+OPTIONS, ...).
	if upperTrim != "" {
		sb.add(first, n, cPreproc, AttrBold)
		if strings.HasPrefix(upperTrim, "#+BEGIN_SRC") {
			return lexStateOrgSrcBlock
		}
		return lexStateNormal
	}

	// Org comments (# ...).
	if text[first] == '#' && (first+1 == n || text[first+1] == ' ' || text[first+1] == '\t') {
		sb.add(first, n, cComment, AttrItalic)
		return lexStateNormal
	}

	// Org headings (*, **, *** ...).
	if text[0] == '*' {
		stars := 0
		for stars < n && text[stars] == '*' {
			stars++
		}
		if stars < n && text[stars] == ' ' {
			headCol := cHead3
			if stars == 1 {
				headCol = cHead1
			} else if stars == 2 {
				headCol = cHead2
			}
			afterSpace := stars + 1
			if strings.HasPrefix(text[afterSpace:], "TODO") && (afterSpace+4 == n || text[afterSpace+4] == ' ') {
				sb.add(0, afterSpace, headCol, AttrBold)
				sb.add(afterSpace, afterSpace+4, cErr, AttrBold)
				if afterSpace+4 < n {
					sb.add(afterSpace+4, n, headCol, AttrBold)
				}
				return lexStateNormal
			}
			if strings.HasPrefix(text[afterSpace:], "DONE") && (afterSpace+4 == n || text[afterSpace+4] == ' ') {
				sb.add(0, afterSpace, headCol, AttrBold)
				sb.add(afterSpace, afterSpace+4, cOK, AttrBold)
				if afterSpace+4 < n {
					sb.add(afterSpace+4, n, headCol, AttrBold)
				}
				return lexStateNormal
			}
			sb.add(0, n, headCol, AttrBold)
			return lexStateNormal
		}
	}

	// Inline Org elements: [[link]], =code=, ~code~.
	i := 0
	for i < n {
		b := text[i]
		if b == '[' && i+1 < n && text[i+1] == '[' {
			rel := strings.Index(text[i+2:], "]]")
			if rel >= 0 {
				end := i + 2 + rel + 2
				sb.add(i, end, cType, AttrUnderline)
				i = end
				continue
			}
		}
		if (b == '=' || b == '~') && (i == 0 || text[i-1] == ' ' || text[i-1] == '\t' || text[i-1] == '(') {
			rel := strings.IndexByte(text[i+1:], b)
			if rel > 0 {
				end := i + 1 + rel + 1
				sb.add(i, end, cString, AttrNone)
				i = end
				continue
			}
		}
		i++
	}
	return lexStateNormal
}

// --- 15. Compilation Mode ---

func (h *SyntaxHighlighter) lexCompilation(text string, sb *spanBuilder) {
	n := len(text)
	if n == 0 {
		return
	}
	cVar := h.styles.Color("variable") // cyan for file paths
	cStr := h.styles.Color("string")   // yellow for line:col
	cErr := h.styles.Color("error")    // red bold
	cWarn := h.styles.Color("warning") // orange
	cOK := h.styles.Color("ok")        // green

	i := 0
	// Match leading file:line[:col]: pattern (after optional whitespace).
	first := langSkipSpaces(text, 0)
	if first < n {
		// Find ":<digits>" where prefix before ':' has no spaces.
		colon := -1
		for k := first; k < n; k++ {
			if text[k] == ' ' || text[k] == '\t' {
				break
			}
			if text[k] == ':' && k > first && k+1 < n && langIsDigit(text[k+1]) {
				// Avoid matching Windows drive letter C:\foo as line number.
				colon = k
				break
			}
		}
		if colon > first {
			numStart := colon + 1
			numEnd := numStart
			for numEnd < n && langIsDigit(text[numEnd]) {
				numEnd++
			}
			// Optional :col
			if numEnd < n && text[numEnd] == ':' && numEnd+1 < n && langIsDigit(text[numEnd+1]) {
				numEnd++
				for numEnd < n && langIsDigit(text[numEnd]) {
					numEnd++
				}
			}
			if numEnd == n || text[numEnd] == ':' || text[numEnd] == ' ' || text[numEnd] == '\t' {
				sb.add(first, colon, cVar, AttrNone)
				sb.add(numStart, numEnd, cStr, AttrNone)
				i = numEnd
			}
		}
	}

	// Scan remaining tokens for error/FAIL/warning/PASS/ok badges.
	for i < n {
		if langIsIdentStart(text[i]) {
			start := i
			i++
			for i < n && langIsIdentCont(text[i]) {
				i++
			}
			tok := text[start:i]
			lower := strings.ToLower(tok)
			switch {
			case lower == "error" || lower == "fatal" || lower == "panic" || tok == "FAIL" || tok == "FAILED":
				sb.add(start, i, cErr, AttrBold)
			case lower == "warning" || lower == "warn":
				sb.add(start, i, cWarn, AttrBold)
			case tok == "PASS" || tok == "PASSED" || tok == "ok" || tok == "OK":
				sb.add(start, i, cOK, AttrBold)
			}
			continue
		}
		i++
	}
}

// --- 16. Diff Mode ---

func (h *SyntaxHighlighter) lexDiff(text string, sb *spanBuilder) {
	n := len(text)
	if n == 0 {
		return
	}
	cAdd := h.styles.Color("diff-add")
	cDel := h.styles.Color("diff-del")
	cHunk := h.styles.Color("diff-hunk")
	cDef := h.styles.Color("default")
	cType := h.styles.Color("type")

	switch {
	case strings.HasPrefix(text, "diff --git") || strings.HasPrefix(text, "index ") ||
		strings.HasPrefix(text, "new file") || strings.HasPrefix(text, "deleted file"):
		sb.add(0, n, cDef, AttrBold)
	case strings.HasPrefix(text, "+++"):
		sb.add(0, n, cAdd, AttrBold)
	case strings.HasPrefix(text, "---"):
		sb.add(0, n, cDel, AttrBold)
	case strings.HasPrefix(text, "@@"):
		rel := strings.Index(text[2:], "@@")
		if rel >= 0 {
			end := 2 + rel + 2
			sb.add(0, end, cHunk, AttrBold)
			if end < n {
				sb.add(end, n, cType, AttrNone)
			}
		} else {
			sb.add(0, n, cHunk, AttrBold)
		}
	case text[0] == '+':
		sb.add(0, n, cAdd, AttrNone)
	case text[0] == '-':
		sb.add(0, n, cDel, AttrNone)
	}
}

// --- 16b. Magit / Git Status & Log Modes ---

func (h *SyntaxHighlighter) lexGitStatus(text string, sb *spanBuilder) {
	n := len(text)
	if n == 0 {
		return
	}
	cKey := h.styles.Color("keyword")
	cSection := h.styles.Color("type")
	cBranch := h.styles.Color("diff-add")
	cMod := h.styles.Color("string")
	cDel := h.styles.Color("diff-del")
	cAdd := h.styles.Color("diff-add")
	cHash := h.styles.Color("number")
	cComment := h.styles.Color("comment")

	switch {
	case strings.HasPrefix(text, "Head:") || strings.HasPrefix(text, "Upstream:") || strings.HasPrefix(text, "Repo:"):
		colon := strings.IndexByte(text, ':')
		sb.add(0, colon+1, cComment, AttrBold)
		rest := langSkipSpaces(text, colon+1)
		if rest < n {
			sb.add(rest, n, cBranch, AttrBold)
		}
	case strings.HasPrefix(text, "Untracked files") ||
		strings.HasPrefix(text, "Unstaged changes") ||
		strings.HasPrefix(text, "Staged changes") ||
		strings.HasPrefix(text, "Recent commits"):
		sb.add(0, n, cKey, AttrBold)
	case strings.HasPrefix(text, "  @@"):
		sb.add(0, n, h.styles.Color("diff-hunk"), AttrBold)
	case strings.HasPrefix(text, "  +"):
		sb.add(0, n, cAdd, AttrNone)
	case strings.HasPrefix(text, "  -"):
		sb.add(0, n, cDel, AttrNone)
	case strings.HasPrefix(text, "  diff --git") || strings.HasPrefix(text, "  index "):
		sb.add(0, n, cComment, AttrBold)
	case strings.HasPrefix(text, "  ") && n > 2:
		rest := strings.TrimPrefix(text, "  ")
		for _, tag := range []struct {
			prefix string
			color  Color
		}{
			{"modified", cMod},
			{"new file", cAdd},
			{"untracked", cMod},
			{"deleted", cDel},
			{"renamed", cSection},
			{"copied", cSection},
			{"unmerged", cDel},
		} {
			if strings.HasPrefix(rest, tag.prefix) {
				sb.add(2, 2+len(tag.prefix), tag.color, AttrBold)
				return
			}
		}
		// Recent commit line: "  <hash> <summary>"
		if sp := strings.IndexByte(rest, ' '); sp > 0 && sp <= 12 {
			sb.add(2, 2+sp, cHash, AttrBold)
		}
	}
}

func (h *SyntaxHighlighter) lexGitLog(text string, sb *spanBuilder) {
	n := len(text)
	if n == 0 {
		return
	}
	cHash := h.styles.Color("number")
	if sp := strings.IndexByte(text, ' '); sp > 0 && sp <= 16 {
		sb.add(0, sp, cHash, AttrBold)
	}
}

// --- 17. Dired Mode ---

func (h *SyntaxHighlighter) lexDired(text string, sb *spanBuilder) {
	n := len(text)
	if n == 0 {
		return
	}
	cDir := h.styles.Color("dir")
	cErr := h.styles.Color("error")
	cWarn := h.styles.Color("string") // yellow for '*' mark
	cNum := h.styles.Color("number")
	cComment := h.styles.Color("comment")

	trimmed := strings.TrimSpace(text)
	if strings.HasSuffix(trimmed, ":") && !strings.Contains(trimmed, "  ") {
		start := langSkipSpaces(text, 0)
		sb.add(start, n, cDir, AttrBold)
		return
	}
	if sortIdx := strings.Index(text, ": (sort:"); sortIdx > 0 {
		start := langSkipSpaces(text, 0)
		sb.add(start, sortIdx+1, cDir, AttrBold)
		sb.add(sortIdx+2, n, cComment, AttrItalic)
		return
	}

	// Mark character at column 0 ('D' delete, '*' marked).
	if text[0] == 'D' {
		sb.add(0, 1, cErr, AttrBold)
	} else if text[0] == '*' {
		sb.add(0, 1, cWarn, AttrBold)
	}

	// Locate permissions token like drwxr-xr-x or -rw-r--r-- (10 chars).
	isDir := false
	permIdx := -1
	for i := 0; i+10 <= n; i++ {
		if i > 0 && text[i-1] != ' ' && text[i-1] != '\t' {
			continue
		}
		if langIsUnixPerms(text[i : i+10]) {
			permIdx = i
			isDir = text[i] == 'd'
			sb.add(i, i+10, cComment, AttrNone)
			break
		}
	}

	if permIdx < 0 {
		return
	}

	// Parse subsequent whitespace-separated fields: links, user, group, size, month, day, time/year, name...
	type fieldSpan struct{ start, end int }
	var fields []fieldSpan
	pos := permIdx + 10
	for pos < n {
		for pos < n && (text[pos] == ' ' || text[pos] == '\t') {
			pos++
		}
		if pos >= n {
			break
		}
		start := pos
		for pos < n && text[pos] != ' ' && text[pos] != '\t' {
			pos++
		}
		fields = append(fields, fieldSpan{start, pos})
		// Standard ls -l has 7 metadata fields after permissions before filename;
		// compact dired may have fewer, so collect all tokens.
	}

	// Highlight size field (typically index 3 in standard ls -l, or first numeric metadata token in compact dired).
	sizeIdx := -1
	if len(fields) >= 4 && langAllDigits(text[fields[3].start:fields[3].end]) {
		sizeIdx = 3
	} else {
		for k := 0; k < len(fields)-1; k++ {
			if langAllDigits(text[fields[k].start:fields[k].end]) {
				sizeIdx = k
				break
			}
		}
	}
	if sizeIdx >= 0 {
		sb.add(fields[sizeIdx].start, fields[sizeIdx].end, cNum, AttrNone)
	}

	// Highlight directory entry name in cyan bold.
	if len(fields) > 0 {
		nameStart := fields[len(fields)-1].start
		if len(fields) >= 8 {
			nameStart = fields[7].start
		} else if len(fields) >= 4 && strings.ContainsRune(text[fields[2].start:fields[2].end], ':') {
			// Compact dired layout: <size> <YYYY-MM-DD> <HH:MM> <name...>
			nameStart = fields[3].start
		}
		entryName := strings.TrimSpace(text[nameStart:])
		if isDir || strings.HasSuffix(entryName, "/") {
			sb.add(nameStart, n, cDir, AttrBold)
		}
	}
}

func langIsUnixPerms(s string) bool {
	if len(s) != 10 {
		return false
	}
	switch s[0] {
	case '-', 'd', 'l', 'L', 'b', 'c', 'p', 's', 'S', 'D':
	default:
		return false
	}
	for i := 1; i < 10; i++ {
		switch s[i] {
		case '-', 'r', 'w', 'x', 's', 'S', 't', 'T':
		default:
			return false
		}
	}
	return true
}

func langAllDigits(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !langIsDigit(s[i]) {
			return false
		}
	}
	return true
}

// --- 18. Eshell Mode ---

func eshellIsShellBuiltin(cmd string) bool {
	switch cmd {
	case "cd", "pwd", "clear", "exit", "echo", "printf", "true", "false", "export", "unset", "alias", "source", ".", "test", "[", "which", "command":
		return true
	default:
		return false
	}
}

func (h *SyntaxHighlighter) lexEshell(text string, sb *spanBuilder) {
	n := len(text)
	if n == 0 {
		return
	}
	cPrompt := h.styles.Color("prompt")
	cHead1 := h.styles.Color("heading1")
	cString := h.styles.Color("string")
	cComment := h.styles.Color("comment")
	cFunc := h.styles.Color("function")
	cOk := h.styles.Color("ok")
	cErr := h.styles.Color("error")
	cWarn := h.styles.Color("warning")
	cPreproc := h.styles.Color("preprocess")
	cVar := h.styles.Color("variable")
	cOp := h.styles.Color("operator")
	cDir := h.styles.Color("dir")
	cNum := h.styles.Color("number")

	idx := strings.Index(text, "$ ")
	isPromptLine := idx == 0 || (idx > 0 && idx < 160 && !strings.HasPrefix(text, " ") && !strings.HasPrefix(text, "\t") &&
		(text[0] == '~' || text[0] == '/' || (len(text) > 2 && text[1] == ':')) &&
		!strings.ContainsAny(text[:idx], "\"'|&;><"))

	if !isPromptLine {
		// Fallback output highlighting when a line does not already carry ANSI styles.
		trimmed := strings.TrimSpace(text)
		switch {
		case strings.HasPrefix(trimmed, "Error:") || strings.HasPrefix(trimmed, "error:") || strings.HasPrefix(trimmed, "fatal:") || strings.HasPrefix(trimmed, "FAIL"):
			sb.add(0, n, cErr, AttrNone)
		case strings.HasPrefix(trimmed, "Warning:") || strings.HasPrefix(trimmed, "warning:") || trimmed == "[interrupted]":
			sb.add(0, n, cWarn, AttrNone)
		case trimmed == "PASS" || strings.HasPrefix(trimmed, "PASS ") || strings.HasPrefix(trimmed, "ok "):
			sb.add(0, n, cOk, AttrNone)
		}
		return
	}

	// Highlight prompt prefix (with optional parenthesized git/env badge) and bold '$ '.
	if idx > 0 {
		prefix := text[:idx]
		if branchStart := strings.LastIndex(prefix, " ("); branchStart >= 0 && strings.HasSuffix(strings.TrimRight(prefix, " "), ")") {
			sb.add(0, branchStart+1, cPrompt, AttrBold)
			sb.add(branchStart+1, idx, h.styles.Color("heading2"), AttrBold)
		} else {
			sb.add(0, idx, cPrompt, AttrBold)
		}
	}
	sb.add(idx, idx+2, cHead1, AttrBold)

	i := langSkipSpaces(text, idx+2)
	if i >= n {
		return
	}

	// Inline Scheme expression after prompt uses full Scheme syntax highlighting.
	if text[i] == '(' || text[i] == '\'' {
		subSB := spanBuilder{emit: sb.emit, limit: n - i}
		h.lexScheme(text[i:], lexStateNormal, &subSB)
		for _, sp := range subSB.spans {
			sb.add(i+sp.Start, i+sp.End, sp.FG, sp.Attr)
		}
		return
	}

	// Shell command highlighting (eshell-syntax-highlighting style).
	expectCmd := true
	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' {
			i++
			continue
		}
		if b == '#' && (i == idx+2 || text[i-1] == ' ' || text[i-1] == '\t') {
			sb.add(i, n, cComment, AttrItalic)
			return
		}
		if b == '"' || b == '\'' {
			start := i
			i = langScanQuotedSingleLine(text, i, b)
			sb.add(start, i, cString, AttrNone)
			expectCmd = false
			continue
		}
		// Pipes, logical operators, redirections, command separators.
		if b == '|' || b == '&' || b == ';' || b == '>' || b == '<' {
			start := i
			if i+1 < n && ((b == '|' && text[i+1] == '|') || (b == '&' && text[i+1] == '&') || (b == '>' && text[i+1] == '>') || (b == '<' && text[i+1] == '<')) {
				i += 2
			} else {
				i++
			}
			sb.add(start, i, cOp, AttrBold)
			if b == '|' || b == ';' || (i-start == 2 && (text[start:i] == "&&" || text[start:i] == "||")) {
				expectCmd = true
			}
			continue
		}
		if b == '$' {
			start := i
			i++
			if i < n && text[i] == '{' {
				if end := strings.IndexByte(text[i+1:], '}'); end >= 0 {
					i = i + 1 + end + 1
				} else {
					i = n
				}
			} else {
				for i < n && (langIsIdentCont(text[i]) || text[i] == '?' || text[i] == '$') {
					i++
				}
			}
			sb.add(start, i, cVar, AttrNone)
			expectCmd = false
			continue
		}

		// Read whitespace/operator-delimited token.
		tokStart := i
		for i < n && text[i] != ' ' && text[i] != '\t' && text[i] != '|' && text[i] != '&' && text[i] != ';' && text[i] != '>' && text[i] != '<' && text[i] != '"' && text[i] != '\'' && text[i] != '#' {
			i++
		}
		tok := text[tokStart:i]
		if expectCmd {
			if eqIdx := strings.IndexByte(tok, '='); eqIdx > 0 && langIsIdentStart(tok[0]) {
				sb.add(tokStart, tokStart+eqIdx, cVar, AttrNone)
				sb.add(tokStart+eqIdx, tokStart+eqIdx+1, cOp, AttrNone)
				if tokStart+eqIdx+1 < i {
					sb.add(tokStart+eqIdx+1, i, cString, AttrNone)
				}
				continue // Next token is still the command name.
			}
			switch {
			case isBuiltinName(tok) || eshellIsShellBuiltin(tok):
				sb.add(tokStart, i, cFunc, AttrBold)
			case strings.Contains(tok, "/") || strings.HasPrefix(tok, "~") || strings.ContainsAny(tok, "$*?{}"):
				sb.add(tokStart, i, cOk, AttrBold)
			case eshellCommandExists(tok):
				sb.add(tokStart, i, cOk, AttrBold)
			default:
				sb.add(tokStart, i, cErr, AttrBold)
			}
			expectCmd = false
			continue
		}

		// Argument highlighting: flags, paths (including embedded $VAR), numbers, KEY=val.
		switch {
		case strings.HasPrefix(tok, "-") && len(tok) > 1:
			sb.add(tokStart, i, cPreproc, AttrNone)
		case strings.Contains(tok, "$"):
			for k := tokStart; k < i; {
				if text[k] == '$' {
					vStart := k
					k++
					if k < i && text[k] == '{' {
						if end := strings.IndexByte(text[k+1:i], '}'); end >= 0 {
							k = k + 1 + end + 1
						} else {
							k = i
						}
					} else {
						for k < i && (langIsIdentCont(text[k]) || text[k] == '?' || text[k] == '$') {
							k++
						}
					}
					sb.add(vStart, k, cVar, AttrNone)
					continue
				}
				segStart := k
				for k < i && text[k] != '$' {
					k++
				}
				if strings.Contains(tok, "/") || strings.HasPrefix(tok, "~") {
					sb.add(segStart, k, cDir, AttrNone)
				}
			}
		case strings.Contains(tok, "/") || strings.HasPrefix(tok, "~") || tok == "." || tok == "..":
			sb.add(tokStart, i, cDir, AttrNone)
		case langIsDigit(tok[0]) && langScanNumber(tok, 0) == len(tok):
			sb.add(tokStart, i, cNum, AttrNone)
		case strings.Contains(tok, "="):
			eqIdx := strings.IndexByte(tok, '=')
			sb.add(tokStart+eqIdx, tokStart+eqIdx+1, cOp, AttrNone)
		}
	}
}

// --- 19. Bufed Mode (*Buffer List*) ---

func (h *SyntaxHighlighter) lexBufed(text string, sb *spanBuilder) {
	n := len(text)
	if n == 0 {
		return
	}
	cHead2 := h.styles.Color("heading2")
	cMod := h.styles.Color("string") // yellow for '*'
	cRO := h.styles.Color("warning") // orange for '%'
	cCur := h.styles.Color("ok")     // green for '.'
	cDel := h.styles.Color("error")  // red for 'D'
	cNum := h.styles.Color("number")

	trimmed := strings.TrimSpace(text)
	// Header / separator lines (e.g., " CRM Buffer   Size  Mode" or " --- ------").
	if strings.HasPrefix(trimmed, "CRM ") || strings.HasPrefix(trimmed, "MR ") ||
		strings.HasPrefix(trimmed, "Buffer") || strings.HasPrefix(trimmed, "---") {
		sb.add(0, n, cHead2, AttrBold)
		return
	}

	// Leading status flags in the first 4 columns.
	flagLimit := 4
	if flagLimit > n {
		flagLimit = n
	}
	for i := 0; i < flagLimit; i++ {
		switch text[i] {
		case '*':
			sb.add(i, i+1, cMod, AttrBold)
		case '%':
			sb.add(i, i+1, cRO, AttrBold)
		case '.':
			sb.add(i, i+1, cCur, AttrBold)
		case 'D':
			sb.add(i, i+1, cDel, AttrBold)
		}
	}

	// Highlight standalone numeric size column if present.
	i := flagLimit
	for i < n {
		if langIsDigit(text[i]) && (i == 0 || text[i-1] == ' ' || text[i-1] == '\t') {
			start := i
			for i < n && langIsDigit(text[i]) {
				i++
			}
			if i == n || text[i] == ' ' || text[i] == '\t' {
				sb.add(start, i, cNum, AttrNone)
			}
			continue
		}
		i++
	}
}

// --- Matching Bracket Finder (show-paren) ---

const defaultMaxParenScanBytes = 65536

func langMatchingClose(open byte) (byte, bool) {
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

func langMatchingOpen(close byte) (byte, bool) {
	switch close {
	case ')':
		return '(', true
	case ']':
		return '[', true
	case '}':
		return '{', true
	default:
		return 0, false
	}
}

func langIsBracket(b byte) bool {
	switch b {
	case '(', ')', '[', ']', '{', '}':
		return true
	default:
		return false
	}
}

func langIsEscapedQuote(s string, quoteIdx int) bool {
	bs := 0
	for j := quoteIdx - 1; j >= 0 && s[j] == '\\'; j-- {
		bs++
	}
	return bs%2 == 1
}

// FindMatchingParen finds the matching delimiter for (), [], or {} at point or point-1.
// It scans up to maxScanBytes (default 65536 when <= 0), skipping simple quoted strings "...".
// Returns:
//   - (openOff, closeOff, true) when a match is found (always openOff < closeOff)
//   - (origOff, -1, false) when cursor is on an unmatched bracket
//   - (-1, -1, false) when neither point nor point-1 is a bracket
func FindMatchingParen(buf *Buffer, point int, maxScanBytes int) (openOff, closeOff int, matched bool) {
	if buf == nil {
		return -1, -1, false
	}
	total := buf.Len()
	if total == 0 {
		return -1, -1, false
	}
	if maxScanBytes <= 0 {
		maxScanBytes = defaultMaxParenScanBytes
	}
	if point < 0 {
		point = 0
	}
	if point > total {
		point = total
	}

	origOff := -1
	var origByte byte
	if point < total {
		if b, ok := buf.byteAt(point); ok && langIsBracket(b) {
			origOff = point
			origByte = b
		}
	}
	if origOff < 0 && point > 0 {
		if b, ok := buf.byteAt(point - 1); ok && langIsBracket(b) {
			origOff = point - 1
			origByte = b
		}
	}
	if origOff < 0 {
		return -1, -1, false
	}

	// Forward scan for opening delimiter.
	if expectedClose, isOpen := langMatchingClose(origByte); isOpen {
		scanEnd := origOff + 1 + maxScanBytes
		if scanEnd > total {
			scanEnd = total
		}
		chunk := buf.ReadAt(origOff, scanEnd-origOff)
		stack := []byte{expectedClose}
		inString := false
		for i := 1; i < len(chunk); i++ {
			c := chunk[i]
			if inString {
				if c == '\\' {
					i++
					continue
				}
				if c == '"' {
					inString = false
				}
				continue
			}
			if c == '"' {
				inString = true
				continue
			}
			if closeCh, ok := langMatchingClose(c); ok {
				stack = append(stack, closeCh)
				continue
			}
			if _, ok := langMatchingOpen(c); ok {
				if len(stack) == 0 || stack[len(stack)-1] != c {
					return origOff, -1, false
				}
				stack = stack[:len(stack)-1]
				if len(stack) == 0 {
					return origOff, origOff + i, true
				}
			}
		}
		return origOff, -1, false
	}

	// Backward scan for closing delimiter.
	expectedOpen, _ := langMatchingOpen(origByte)
	scanStart := origOff - maxScanBytes
	if scanStart < 0 {
		scanStart = 0
	}
	chunk := buf.ReadAt(scanStart, origOff-scanStart+1)
	stack := []byte{expectedOpen}
	inString := false
	for i := len(chunk) - 2; i >= 0; i-- {
		c := chunk[i]
		if c == '"' && !langIsEscapedQuote(chunk, i) {
			inString = !inString
			continue
		}
		if inString {
			continue
		}
		if openCh, ok := langMatchingOpen(c); ok {
			stack = append(stack, openCh)
			continue
		}
		if _, ok := langMatchingClose(c); ok {
			if len(stack) == 0 || stack[len(stack)-1] != c {
				return origOff, -1, false
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return scanStart + i, origOff, true
			}
		}
	}
	return origOff, -1, false
}

func (h *SyntaxHighlighter) lexHelp(text string, sb *spanBuilder) {
	n := len(text)
	if n == 0 {
		return
	}
	cKey := h.styles.Color("keyword")
	cFunc := h.styles.Color("function")
	cType := h.styles.Color("type")
	cCom := h.styles.Color("comment")

	// Footer action bar: [RET / s: jump to source | q / ESC / C-g: close]
	if strings.HasPrefix(text, "[") && strings.HasSuffix(text, "]") {
		sb.add(0, n, cCom, AttrNone)
		return
	}

	// Section headings like "Signature:", "Type:", "Keybindings:", "Documentation:", "Source:", "Current value:", "Behavior:".
	for _, heading := range []string{
		"Signature:", "Type:", "Keybindings:", "Documentation:",
		"Source:", "Current value:", "Behavior:",
	} {
		if text == heading {
			sb.add(0, n, cKey, AttrBold)
			return
		}
	}

	// Source file hyperlink line: indented "  path/to/file.ext:123" or "  stdlib/..."
	if strings.HasPrefix(text, "  ") && !strings.HasPrefix(text, "  Accepts:") {
		trimmed := strings.TrimSpace(text)
		if trimmed != "" && !strings.Contains(trimmed, " ") &&
			(strings.Contains(trimmed, ".scm") || strings.Contains(trimmed, ".go") ||
				strings.Contains(trimmed, ".el") || strings.Contains(trimmed, ".org") ||
				strings.Contains(trimmed, "/")) {
			sb.add(2, n, cType, AttrUnderline)
			return
		}
	}

	// "  Accepts: ..." sub-label under Type:
	if strings.HasPrefix(text, "  Accepts:") {
		sb.add(2, len("  Accepts:"), cKey, AttrNone)
		return
	}

	// Header line: "<name> is a ..." or "<key> runs the command <cmd> ..."
	if idx := strings.Index(text, " is "); idx > 0 {
		sb.add(0, idx, cFunc, AttrBold)
		return
	}
	if idx := strings.Index(text, " runs the command "); idx > 0 {
		sb.add(0, idx, cKey, AttrBold)
		cmdStart := idx + len(" runs the command ")
		cmdEnd := cmdStart
		for cmdEnd < n && text[cmdEnd] != ' ' && text[cmdEnd] != '.' {
			cmdEnd++
		}
		if cmdEnd > cmdStart {
			sb.add(cmdStart, cmdEnd, cFunc, AttrBold)
		}
	}
}
