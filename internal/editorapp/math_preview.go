package editorapp

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"calculator/editor"
	"calculator/internal/scheme"
)

const (
	// MathPreviewProtocolVersion is the JSON line protocol version spoken by math-preview.
	MathPreviewProtocolVersion = 5
	defaultMathPreviewDebounce = 250 * time.Millisecond
)

var (
	// ErrMathPreviewUnsupported is returned on platforms without subprocess execution (e.g. js/wasm).
	ErrMathPreviewUnsupported = errors.New("math-preview daemon is not supported on this platform")
	// ErrMathPreviewUnavailable is returned when the math-preview executable cannot be located.
	ErrMathPreviewUnavailable = errors.New("math-preview executable not found")
	// ErrMathPreviewClosed is returned when a request races with daemon shutdown.
	ErrMathPreviewClosed = errors.New("math-preview daemon closed")
)

// MathFormulaKind identifies which delimiter syntax produced a MathSpan.
type MathFormulaKind string

const (
	MathKindDollar       MathFormulaKind = "dollar"
	MathKindParen        MathFormulaKind = "paren"
	MathKindDoubleDollar MathFormulaKind = "double-dollar"
	MathKindBracket      MathFormulaKind = "bracket"
	MathKindEnv          MathFormulaKind = "env"
)

// MathSpan describes one extracted LaTeX formula in a buffer or source string.
type MathSpan struct {
	Start    int
	End      int
	Formula  string // TeX payload sent to math-preview (delimiters stripped except \begin{env}...\end{env})
	Raw      string // verbatim source slice text[Start:End]
	Kind     MathFormulaKind
	Inline   bool
	Centered bool
}

// MathPreviewRequest matches the JSON v5 input schema of math-preview.
type MathPreviewRequest struct {
	Version        int     `json:"version"`
	ID             int64   `json:"id"`
	EM             float64 `json:"em"`
	EX             float64 `json:"ex"`
	Scale          float64 `json:"scale"`
	Inline         bool    `json:"inline"`
	ContainerWidth float64 `json:"containerWidth"`
	LineWidth      float64 `json:"lineWidth"`
	Payload        string  `json:"payload"`
	From           string  `json:"from"`
	To             string  `json:"to"`
}

// MathPreviewResponse matches the JSON v5 output object of math-preview.
type MathPreviewResponse struct {
	ID      int64  `json:"id"`
	Type    string `json:"type"` // "svg" or "error"
	Payload string `json:"payload"`
}

// MathPreviewDaemonConfig configures a persistent MathPreviewDaemon process.
type MathPreviewDaemonConfig struct {
	Command string
	Args    []string
	Dir     string
}

var nonMathLaTeXEnvs = map[string]bool{
	"abstract":        true,
	"center":          true,
	"column":          true,
	"columns":         true,
	"description":     true,
	"document":        true,
	"enumerate":       true,
	"figure":          true,
	"flushleft":       true,
	"flushright":      true,
	"frame":           true,
	"itemize":         true,
	"lstlisting":      true,
	"minted":          true,
	"quotation":       true,
	"quote":           true,
	"table":           true,
	"tabular":         true,
	"thebibliography": true,
	"tikzpicture":     true,
	"verbatim":        true,
	"verse":           true,
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// MathCacheKey computes the deterministic SHA-256 hex digest for a rendered math formula image.
func MathCacheKey(formula string, inline bool, scale float64, fgHex string, em, ex float64, cellW, cellH int) string {
	h := sha256.New()
	writeLenStr := func(s string) {
		var lenBuf [4]byte
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(s)))
		h.Write(lenBuf[:])
		h.Write([]byte(s))
	}
	writeFloat := func(f float64) {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], math.Float64bits(f))
		h.Write(b[:])
	}
	writeInt := func(n int) {
		var b [8]byte
		binary.LittleEndian.PutUint64(b[:], uint64(int64(n)))
		h.Write(b[:])
	}
	writeLenStr(formula)
	if inline {
		h.Write([]byte{1})
	} else {
		h.Write([]byte{0})
	}
	writeFloat(scale)
	writeLenStr(strings.ToLower(strings.TrimSpace(fgHex)))
	writeFloat(em)
	writeFloat(ex)
	writeInt(cellW)
	writeInt(cellH)
	return hex.EncodeToString(h.Sum(nil))
}

func editorCacheBaseDir() string {
	if base, err := os.UserCacheDir(); err == nil && base != "" {
		return filepath.Join(base, "calculator")
	}
	return filepath.Join(os.TempDir(), "calculator")
}

// MathPreviewCacheDir returns the cache directory under os.UserCacheDir()/calculator/math-preview.
func MathPreviewCacheDir() string {
	return filepath.Join(editorCacheBaseDir(), "math-preview")
}

// ScanMathFormulas scans all LaTeX formulas in src, ignoring code blocks and inline code spans.
func ScanMathFormulas(src string) []MathSpan {
	return scanMathInternal(src, 0, len(src))
}

// ScanMathFormulasInRange extracts formulas fully contained within byte range [beg, end)
// while respecting surrounding code fences and inline code spans in src.
func ScanMathFormulasInRange(src string, beg, end int) []MathSpan {
	if beg < 0 {
		beg = 0
	}
	if end > len(src) {
		end = len(src)
	}
	if beg >= end {
		return nil
	}
	return scanMathInternal(src, beg, end)
}

// FindMathFormulaAt returns the formula containing byte offset (preferring [Start, End),
// falling back to offset == End when cursor sits right at the end delimiter).
func FindMathFormulaAt(src string, offset int) (MathSpan, bool) {
	if offset < 0 {
		offset = 0
	}
	if offset > len(src) {
		offset = len(src)
	}
	spans := ScanMathFormulas(src)
	for _, sp := range spans {
		if sp.Start <= offset && offset < sp.End {
			return sp, true
		}
	}
	for _, sp := range spans {
		if offset == sp.End {
			return sp, true
		}
	}
	return MathSpan{}, false
}

func scanMathInternal(src string, rangeBeg, rangeEnd int) []MathSpan {
	if len(src) == 0 {
		return nil
	}
	masked := maskCodeRegions(src)
	n := len(masked)
	var out []MathSpan

	pos := 0
	for pos < n {
		// 1. Display $$...$$
		if pos+1 < n && masked[pos] == '$' && masked[pos+1] == '$' && !isBytesEscaped(masked, pos) {
			if closeStart, ok := findClosingDoubleDollar(masked, pos+2); ok {
				end := closeStart + 2
				inner := src[pos+2 : closeStart]
				if strings.TrimSpace(inner) != "" && pos >= rangeBeg && end <= rangeEnd {
					out = append(out, MathSpan{
						Start:    pos,
						End:      end,
						Formula:  inner,
						Raw:      src[pos:end],
						Kind:     MathKindDoubleDollar,
						Inline:   false,
						Centered: isBlockCentered(src, pos, end),
					})
				}
				pos = end
				continue
			}
			pos += 2
			continue
		}

		// 2. Display \[...\]
		if pos+1 < n && masked[pos] == '\\' && masked[pos+1] == '[' && !isBytesEscaped(masked, pos) {
			if closeStart, ok := findClosingEscapedPair(masked, pos+2, '\\', ']'); ok {
				end := closeStart + 2
				inner := src[pos+2 : closeStart]
				if strings.TrimSpace(inner) != "" && pos >= rangeBeg && end <= rangeEnd {
					out = append(out, MathSpan{
						Start:    pos,
						End:      end,
						Formula:  inner,
						Raw:      src[pos:end],
						Kind:     MathKindBracket,
						Inline:   false,
						Centered: isBlockCentered(src, pos, end),
					})
				}
				pos = end
				continue
			}
			pos += 2
			continue
		}

		// 3. Inline \(...\)
		if pos+1 < n && masked[pos] == '\\' && masked[pos+1] == '(' && !isBytesEscaped(masked, pos) {
			if closeStart, ok := findClosingInlineParen(masked, pos+2); ok {
				end := closeStart + 2
				inner := src[pos+2 : closeStart]
				if strings.TrimSpace(inner) != "" && pos >= rangeBeg && end <= rangeEnd {
					out = append(out, MathSpan{
						Start:    pos,
						End:      end,
						Formula:  inner,
						Raw:      src[pos:end],
						Kind:     MathKindParen,
						Inline:   true,
						Centered: false,
					})
				}
				pos = end
				continue
			}
			pos += 2
			continue
		}

		// 4. Display \begin{env}...\end{env}
		if pos+7 < n && masked[pos] == '\\' && hasBytesPrefix(masked[pos:], `\begin{`) && !isBytesEscaped(masked, pos) {
			if envName, openEnd, ok := parseEnvHeader(masked, pos+len(`\begin{`)); ok && !nonMathLaTeXEnvs[envName] {
				if end, hasBody, okEnd := findMatchingEndEnv(masked, openEnd, envName); okEnd {
					if hasBody && pos >= rangeBeg && end <= rangeEnd {
						raw := src[pos:end]
						out = append(out, MathSpan{
							Start:    pos,
							End:      end,
							Formula:  raw,
							Raw:      raw,
							Kind:     MathKindEnv,
							Inline:   false,
							Centered: isBlockCentered(src, pos, end),
						})
					}
					pos = end
					continue
				}
			}
		}

		// 5. Strict single-line inline $...$ (mirrors user's org.el rules)
		if masked[pos] == '$' && !isBytesEscaped(masked, pos) {
			if closePos, ok := findSameLineClosingDollar(masked, pos+1); ok {
				end := closePos + 1
				inner := src[pos+1 : closePos]
				if isValidInlineDollarInner(inner) {
					if pos >= rangeBeg && end <= rangeEnd {
						out = append(out, MathSpan{
							Start:    pos,
							End:      end,
							Formula:  inner,
							Raw:      src[pos:end],
							Kind:     MathKindDollar,
							Inline:   true,
							Centered: false,
						})
					}
					pos = end
					continue
				}
			}
			// Invalid or unpaired $: advance past opening $ so subsequent $ can act as a fresh start.
			pos++
			continue
		}

		pos++
	}
	return out
}

func isBytesEscaped(b []byte, pos int) bool {
	count := 0
	for i := pos - 1; i >= 0 && b[i] == '\\'; i-- {
		count++
	}
	return count%2 == 1
}

func hasBytesPrefix(b []byte, prefix string) bool {
	if len(b) < len(prefix) {
		return false
	}
	for i := 0; i < len(prefix); i++ {
		if b[i] != prefix[i] {
			return false
		}
	}
	return true
}

func findClosingDoubleDollar(masked []byte, from int) (int, bool) {
	n := len(masked)
	for i := from; i+1 < n; i++ {
		if masked[i] == '$' && masked[i+1] == '$' && !isBytesEscaped(masked, i) {
			return i, true
		}
	}
	return 0, false
}

func findClosingEscapedPair(masked []byte, from int, a, b byte) (int, bool) {
	n := len(masked)
	for i := from; i+1 < n; i++ {
		if masked[i] == a && masked[i+1] == b && !isBytesEscaped(masked, i) {
			return i, true
		}
	}
	return 0, false
}

func findClosingInlineParen(masked []byte, from int) (int, bool) {
	n := len(masked)
	for i := from; i+1 < n; i++ {
		if masked[i] == '\n' && isBlankLineAhead(masked, i+1) {
			return 0, false
		}
		if masked[i] == '\\' && masked[i+1] == ')' && !isBytesEscaped(masked, i) {
			return i, true
		}
	}
	return 0, false
}

func isBlankLineAhead(b []byte, pos int) bool {
	for i := pos; i < len(b); i++ {
		switch b[i] {
		case ' ', '\t', '\r':
			continue
		case '\n':
			return true
		default:
			return false
		}
	}
	return false
}

func parseEnvHeader(masked []byte, nameStart int) (envName string, afterBrace int, ok bool) {
	i := nameStart
	for i < len(masked) {
		c := masked[i]
		if c == '}' {
			if i == nameStart {
				return "", 0, false
			}
			return string(masked[nameStart:i]), i + 1, true
		}
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '*' || c == '-' || c == '_' {
			i++
			continue
		}
		return "", 0, false
	}
	return "", 0, false
}

func findMatchingEndEnv(masked []byte, from int, envName string) (endPos int, hasBody bool, ok bool) {
	beginPat := `\begin{` + envName + `}`
	endPat := `\end{` + envName + `}`
	depth := 1
	i := from
	for i < len(masked) {
		if masked[i] == '\\' && !isBytesEscaped(masked, i) {
			if hasBytesPrefix(masked[i:], beginPat) {
				depth++
				i += len(beginPat)
				continue
			}
			if hasBytesPrefix(masked[i:], endPat) {
				depth--
				i += len(endPat)
				if depth == 0 {
					body := string(masked[from : i-len(endPat)])
					return i, strings.TrimSpace(body) != "", true
				}
				continue
			}
		}
		i++
	}
	return 0, false, false
}

func findSameLineClosingDollar(masked []byte, from int) (int, bool) {
	n := len(masked)
	for i := from; i < n; i++ {
		c := masked[i]
		if c == '\n' {
			return 0, false
		}
		if c == '$' && !isBytesEscaped(masked, i) {
			if i+1 < n && masked[i+1] == '$' {
				// Do not cross or split a $$ display delimiter.
				return 0, false
			}
			return i, true
		}
	}
	return 0, false
}

func isValidInlineDollarInner(inner string) bool {
	if inner == "" {
		return false
	}
	first, _ := utf8.DecodeRuneInString(inner)
	last, _ := utf8.DecodeLastRuneInString(inner)
	if unicode.IsSpace(first) || unicode.IsSpace(last) {
		return false
	}
	return true
}

func isBlockCentered(src string, start, end int) bool {
	lineStart := start
	for lineStart > 0 && src[lineStart-1] != '\n' {
		lineStart--
	}
	for i := lineStart; i < start; {
		r, sz := utf8.DecodeRuneInString(src[i:start])
		if sz == 0 || !unicode.IsSpace(r) || r == '\n' {
			return false
		}
		i += sz
	}
	lineEnd := end
	for lineEnd < len(src) && src[lineEnd] != '\n' {
		lineEnd++
	}
	for i := end; i < lineEnd; {
		r, sz := utf8.DecodeRuneInString(src[i:lineEnd])
		if sz == 0 || !unicode.IsSpace(r) || r == '\n' {
			return false
		}
		i += sz
	}
	return true
}

// maskCodeRegions returns a byte slice of the same length as src where non-'\n'
// bytes inside fenced code blocks (Markdown ``` / ~~~, Org #+begin_src..#+end_src
// and #+begin_example..#+end_example) and inline code spans (`...`, ~...~, =...=)
// are replaced with ASCII spaces.
func maskCodeRegions(src string) []byte {
	masked := []byte(src)
	blankFences(masked)
	blankBacktickCodeSpans(masked)
	blankOrgInlineCode(masked)
	return masked
}

func blankBytesPreservingNewlines(b []byte, beg, end int) {
	if beg < 0 {
		beg = 0
	}
	if end > len(b) {
		end = len(b)
	}
	for i := beg; i < end; i++ {
		if b[i] != '\n' {
			b[i] = ' '
		}
	}
}

func blankFences(masked []byte) {
	n := len(masked)
	pos := 0
	for pos < n {
		lineStart := pos
		lineEnd := lineStart
		for lineEnd < n && masked[lineEnd] != '\n' {
			lineEnd++
		}
		nextPos := lineEnd
		if nextPos < n && masked[nextPos] == '\n' {
			nextPos++
		}

		// Trim leading horizontal whitespace on the line.
		trimStart := lineStart
		for trimStart < lineEnd && (masked[trimStart] == ' ' || masked[trimStart] == '\t') {
			trimStart++
		}
		line := masked[trimStart:lineEnd]

		// 1. Markdown fence: ``` or ~~~ (3+ chars; for ``` info string must not contain backticks).
		if len(line) >= 3 && (line[0] == '`' || line[0] == '~') {
			fc := line[0]
			flen := 0
			for flen < len(line) && line[flen] == fc {
				flen++
			}
			validFence := flen >= 3
			if validFence && fc == '`' {
				for k := flen; k < len(line); k++ {
					if line[k] == '`' {
						validFence = false
						break
					}
				}
			}
			if validFence {
				closeEnd := n
				scan := nextPos
				for scan < n {
					cStart := scan
					cEnd := cStart
					for cEnd < n && masked[cEnd] != '\n' {
						cEnd++
					}
					cNext := cEnd
					if cNext < n && masked[cNext] == '\n' {
						cNext++
					}
					ct := cStart
					for ct < cEnd && (masked[ct] == ' ' || masked[ct] == '\t') {
						ct++
					}
					cf := ct
					for cf < cEnd && masked[cf] == fc {
						cf++
					}
					if cf-ct >= flen {
						onlySpace := true
						for k := cf; k < cEnd; k++ {
							if masked[k] != ' ' && masked[k] != '\t' && masked[k] != '\r' {
								onlySpace = false
								break
							}
						}
						if onlySpace {
							closeEnd = cEnd
							nextPos = cNext
							break
						}
					}
					scan = cNext
				}
				blankBytesPreservingNewlines(masked, lineStart, closeEnd)
				pos = nextPos
				if closeEnd == n {
					break
				}
				continue
			}
		}

		// 2. Org #+begin_src..#+end_src and #+begin_example..#+end_example (case-insensitive).
		if endTag, ok := matchOrgCodeBlockOpen(line); ok {
			closeEnd := n
			scan := nextPos
			for scan < n {
				cStart := scan
				cEnd := cStart
				for cEnd < n && masked[cEnd] != '\n' {
					cEnd++
				}
				cNext := cEnd
				if cNext < n && masked[cNext] == '\n' {
					cNext++
				}
				ct := cStart
				for ct < cEnd && (masked[ct] == ' ' || masked[ct] == '\t') {
					ct++
				}
				if matchOrgDirective(masked[ct:cEnd], endTag) {
					closeEnd = cEnd
					nextPos = cNext
					break
				}
				scan = cNext
			}
			blankBytesPreservingNewlines(masked, lineStart, closeEnd)
			pos = nextPos
			if closeEnd == n {
				break
			}
			continue
		}

		pos = nextPos
	}
}

func matchOrgDirective(line []byte, prefix string) bool {
	if len(line) < len(prefix) {
		return false
	}
	if !strings.EqualFold(string(line[:len(prefix)]), prefix) {
		return false
	}
	if len(line) == len(prefix) {
		return true
	}
	next := line[len(prefix)]
	return next == ' ' || next == '\t' || next == '\r'
}

func matchOrgCodeBlockOpen(line []byte) (endTag string, ok bool) {
	if matchOrgDirective(line, "#+begin_src") {
		return "#+end_src", true
	}
	if matchOrgDirective(line, "#+begin_example") {
		return "#+end_example", true
	}
	return "", false
}

func blankBacktickCodeSpans(masked []byte) {
	n := len(masked)
	i := 0
	for i < n {
		if masked[i] != '`' || isBytesEscaped(masked, i) {
			i++
			continue
		}
		beg := i
		for i < n && masked[i] == '`' {
			i++
		}
		tickLen := i - beg
		j := i
		foundEnd := -1
		for j < n {
			if masked[j] == '\n' && isBlankLineAhead(masked, j+1) {
				break
			}
			if masked[j] == '`' {
				runStart := j
				for j < n && masked[j] == '`' {
					j++
				}
				if j-runStart == tickLen {
					foundEnd = j
					break
				}
				continue
			}
			j++
		}
		if foundEnd > 0 {
			blankBytesPreservingNewlines(masked, beg, foundEnd)
			i = foundEnd
		}
	}
}

func isValidOrgCodePre(masked []byte, pos int) bool {
	if pos <= 0 {
		return true
	}
	r, _ := utf8.DecodeLastRune(masked[:pos])
	if r == '\n' || r == ' ' || r == '\t' || r == '(' || r == '{' || r == '[' ||
		r == '\'' || r == '"' || r == '-' || r == '*' || r == '/' || r == '_' || r == '>' {
		return true
	}
	return r >= 0x80
}

func isValidOrgCodePost(masked []byte, pos int) bool {
	if pos >= len(masked) {
		return true
	}
	r, _ := utf8.DecodeRune(masked[pos:])
	if r == '\n' || r == '\r' || r == ' ' || r == '\t' || r == '.' || r == ',' ||
		r == ';' || r == ':' || r == '!' || r == '?' || r == ')' || r == '}' ||
		r == ']' || r == '\'' || r == '"' || r == '-' || r == '*' || r == '/' || r == '_' || r == '<' {
		return true
	}
	return r >= 0x80
}

func blankOrgInlineCode(masked []byte) {
	n := len(masked)
	i := 0
	for i < n {
		delim := masked[i]
		if delim != '~' && delim != '=' {
			i++
			continue
		}
		if !isValidOrgCodePre(masked, i) || i+1 >= n {
			i++
			continue
		}
		nextR, _ := utf8.DecodeRune(masked[i+1:])
		if nextR == rune(delim) || nextR == ' ' || nextR == '\t' || nextR == '\n' || nextR == '\r' {
			i++
			continue
		}
		closeIdx := -1
		for j := i + 1; j < n; j++ {
			if masked[j] == '\n' {
				break
			}
			if masked[j] == delim {
				prevR, _ := utf8.DecodeLastRune(masked[i+1 : j])
				if prevR == ' ' || prevR == '\t' || prevR == '\r' {
					continue
				}
				if isValidOrgCodePost(masked, j+1) {
					closeIdx = j
					break
				}
			}
		}
		if closeIdx > i+1 {
			blankBytesPreservingNewlines(masked, i, closeIdx+1)
			i = closeIdx + 1
			continue
		}
		i++
	}
}

// --- Per-EditorApp Math Preview Debounce & After-Change State ---

type mathPreviewAppState struct {
	mu              sync.Mutex
	enabled         map[*editor.Buffer]bool
	timers          map[*editor.Buffer]*time.Timer
	lastNotifiedRev map[*editor.Buffer]uint64
	debounceDelay   time.Duration
	closed          bool
}

var (
	mathPreviewStatesMu sync.RWMutex
	mathPreviewStates   = make(map[*EditorApp]*mathPreviewAppState)
)

func getMathPreviewState(a *EditorApp) *mathPreviewAppState {
	if a == nil {
		return nil
	}
	mathPreviewStatesMu.RLock()
	st, ok := mathPreviewStates[a]
	mathPreviewStatesMu.RUnlock()
	if ok {
		return st
	}
	mathPreviewStatesMu.Lock()
	defer mathPreviewStatesMu.Unlock()
	if st, ok = mathPreviewStates[a]; ok {
		return st
	}
	st = &mathPreviewAppState{
		enabled:         make(map[*editor.Buffer]bool),
		timers:          make(map[*editor.Buffer]*time.Timer),
		lastNotifiedRev: make(map[*editor.Buffer]uint64),
		debounceDelay:   defaultMathPreviewDebounce,
	}
	mathPreviewStates[a] = st
	return st
}

func (a *EditorApp) setMathPreviewDebounceDelay(d time.Duration) {
	if d <= 0 {
		d = defaultMathPreviewDebounce
	}
	st := getMathPreviewState(a)
	if st == nil {
		return
	}
	st.mu.Lock()
	st.debounceDelay = d
	st.mu.Unlock()
}

func (a *EditorApp) setMathPreviewEnabled(buf *editor.Buffer, enabled bool) bool {
	if a == nil || buf == nil {
		return false
	}
	st := getMathPreviewState(a)
	st.mu.Lock()
	if !enabled {
		delete(st.enabled, buf)
		if t := st.timers[buf]; t != nil {
			t.Stop()
			delete(st.timers, buf)
		}
	} else {
		st.enabled[buf] = true
	}
	st.mu.Unlock()
	return enabled
}

func (a *EditorApp) isMathPreviewEnabled(buf *editor.Buffer) bool {
	if a == nil || buf == nil {
		return false
	}
	st := getMathPreviewState(a)
	st.mu.Lock()
	on := st.enabled[buf]
	st.mu.Unlock()
	return on
}

func (a *EditorApp) scheduleMathPreviewDebounce(buf *editor.Buffer, fn func(scheduledRev uint64)) bool {
	if a == nil || buf == nil || fn == nil {
		return false
	}
	st := getMathPreviewState(a)
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed || !st.enabled[buf] {
		return false
	}
	if prev := st.timers[buf]; prev != nil {
		prev.Stop()
	}
	scheduledRev := buf.Revision()
	delay := st.debounceDelay
	if delay <= 0 {
		delay = defaultMathPreviewDebounce
	}
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		st.mu.Lock()
		stillValid := !st.closed && st.enabled[buf] && st.timers[buf] == timer
		st.mu.Unlock()
		if !stillValid {
			return
		}
		a.session.PostEvent(func() {
			st.mu.Lock()
			run := !st.closed && st.enabled[buf] && st.timers[buf] == timer
			if run {
				delete(st.timers, buf)
			}
			st.mu.Unlock()
			if !run || buf.Revision() != scheduledRev {
				return
			}
			fn(scheduledRev)
		})
	})
	st.timers[buf] = timer
	return true
}

func (a *EditorApp) notifyBufferAfterChange(buf *editor.Buffer) {
	if a == nil || buf == nil {
		return
	}
	st := getMathPreviewState(a)
	rev := buf.Revision()
	st.mu.Lock()
	prev, seen := st.lastNotifiedRev[buf]
	if !seen && rev == 0 {
		st.lastNotifiedRev[buf] = 0
		st.mu.Unlock()
		return
	}
	if seen && prev == rev {
		st.mu.Unlock()
		return
	}
	st.lastNotifiedRev[buf] = rev
	st.mu.Unlock()

	if a.env != nil {
		if _, err := a.env.Lookup("run-hooks!"); err == nil {
			_, _ = a.callSchemeFunc("run-hooks!", []scheme.Expr{scheme.NewSymbol("after-change")}, a.stepBudget)
		}
	}
}

func (a *EditorApp) cleanupMathPreviewBuffer(buf *editor.Buffer) {
	if a == nil || buf == nil {
		return
	}
	st := getMathPreviewState(a)
	st.mu.Lock()
	delete(st.enabled, buf)
	delete(st.lastNotifiedRev, buf)
	if t := st.timers[buf]; t != nil {
		t.Stop()
		delete(st.timers, buf)
	}
	st.mu.Unlock()
}

func (a *EditorApp) closeMathPreviewState() {
	if a == nil {
		return
	}
	mathPreviewStatesMu.Lock()
	st, ok := mathPreviewStates[a]
	if ok {
		delete(mathPreviewStates, a)
	}
	mathPreviewStatesMu.Unlock()
	if !ok || st == nil {
		return
	}
	st.mu.Lock()
	st.closed = true
	for buf, t := range st.timers {
		if t != nil {
			t.Stop()
		}
		delete(st.timers, buf)
	}
	st.enabled = make(map[*editor.Buffer]bool)
	st.lastNotifiedRev = make(map[*editor.Buffer]uint64)
	st.mu.Unlock()
}

func resolveStyleHex(a *EditorApp, role string) string {
	role = strings.TrimSpace(role)
	theme := editor.DraculaTheme
	if a != nil && a.session != nil && a.session.Frame() != nil {
		theme = a.session.Frame().Theme
	}
	var c editor.Color
	switch strings.ToLower(role) {
	case "", "fg", "foreground":
		if a != nil && a.styles != nil {
			c = a.styles.Color("default")
		} else {
			c = theme.FG
		}
	case "bg", "background":
		c = theme.BG
	case "chrome":
		c = theme.Chrome
	case "selection":
		c = theme.Selection
	case "purple":
		c = theme.Purple
	case "pink":
		c = theme.Pink
	case "cyan":
		c = theme.Cyan
	case "green":
		c = theme.Green
	case "yellow":
		c = theme.Yellow
	case "red":
		c = theme.Red
	case "orange":
		c = editor.DraculaOrange
	default:
		if a != nil && a.styles != nil {
			c = a.styles.Color(role)
		} else {
			c = theme.FG
		}
	}
	if !c.Set {
		c = editor.DraculaTheme.FG
	}
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}
