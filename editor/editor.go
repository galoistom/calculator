package editor

import (
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// HighlightFunc returns styled byte Spans relative to the start of line for syntax/type highlighting.
type HighlightFunc func(line int, text string) []Span

// DefaultMaxHighlightLineBytes caps the maximum line byte length passed to HighlightLine
// so ultra-long lines (e.g. 1MB minified files) never trigger full-line allocations.
const DefaultMaxHighlightLineBytes = 64 * 1024

// MinibufferState holds the interactive prompt/input state rendered on the bottom row.
type MinibufferState struct {
	Active   bool
	Prompt   string
	Input    string
	Cursor   int // byte offset within Input
	OnSubmit func(input string)
	OnCancel func()
}

// Frame manages viewport layout, scroll state, theming, and viewport-only buffer rendering.
type Frame struct {
	Width                 int
	Height                int
	ScrollLine            int
	ScrollCol             int
	ShowLineNumbers       bool
	TabWidth              int
	Theme                 Theme
	MaxHighlightLineBytes int
}

// NewFrame creates a Frame with Dracula defaults.
func NewFrame(width, height int) *Frame {
	return &Frame{
		Width:                 width,
		Height:                height,
		ShowLineNumbers:       true,
		TabWidth:              4,
		Theme:                 DraculaTheme,
		MaxHighlightLineBytes: DefaultMaxHighlightLineBytes,
	}
}

// ViewportHeight returns the number of rows dedicated to buffer text.
func (f *Frame) ViewportHeight() int {
	if f.Height <= 0 {
		return 0
	}
	if f.Height == 1 {
		return 1
	}
	if f.Height == 2 {
		return 1
	}
	return f.Height - 2
}

// GutterWidth computes the width of the line-number gutter (including trailing space).
func (f *Frame) GutterWidth(buf *Buffer) int {
	if !f.ShowLineNumbers || buf == nil {
		return 0
	}
	lines := buf.LineCount()
	digits := 1
	for n := lines; n >= 10; n /= 10 {
		digits++
	}
	if digits < 3 {
		digits = 3
	}
	gw := digits + 2 // right-aligned digits + 1 padding space + 1 separator space
	if gw >= f.Width {
		return 0
	}
	return gw
}

// TextWidth returns the horizontal width available for buffer text cells.
func (f *Frame) TextWidth(buf *Buffer) int {
	w := f.Width - f.GutterWidth(buf)
	if w < 1 {
		return 1
	}
	return w
}

func (f *Frame) tabWidth() int {
	if f.TabWidth <= 0 {
		return 4
	}
	return f.TabWidth
}

// VisualColAt computes the visual column (accounting for tabs and wide runes)
// for a byte offset on its line, stopping immediately once offset is reached.
func (f *Frame) VisualColAt(buf *Buffer, line, targetOffset int) int {
	if buf == nil {
		return 0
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
	tw := f.tabWidth()
	visCol := 0
	var tail [utf8.UTFMax]byte
	tailLen := 0

	advanceRune := func(r rune) {
		if r == '\t' {
			visCol += tw - (visCol % tw)
			return
		}
		if r < 0x20 || r == 0x7f {
			visCol += 2 // rendered as ^X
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

// EnsureCursorVisible adjusts ScrollLine and ScrollCol so buf.Point() stays inside the viewport.
func (f *Frame) EnsureCursorVisible(buf *Buffer) {
	if buf == nil {
		return
	}
	vh := f.ViewportHeight()
	if vh <= 0 {
		return
	}
	line := buf.OffsetToLine(buf.Point())
	if line < f.ScrollLine {
		f.ScrollLine = line
	} else if line >= f.ScrollLine+vh {
		f.ScrollLine = line - vh + 1
	}
	if f.ScrollLine < 0 {
		f.ScrollLine = 0
	}

	tw := f.TextWidth(buf)
	visCol := f.VisualColAt(buf, line, buf.Point())
	if visCol < f.ScrollCol {
		f.ScrollCol = visCol
	} else if visCol >= f.ScrollCol+tw {
		f.ScrollCol = visCol - tw + 1
	}
	if f.ScrollCol < 0 {
		f.ScrollCol = 0
	}
}

// Render draws the visible buffer viewport, status line, and minibuffer/echo area into scr.
// Only visible rows and visible horizontal columns are read from buf; ultra-long lines
// are clipped on the fly without allocating the full line.
func (f *Frame) Render(scr *Screen, buf *Buffer, statusLeft, statusRight, message string, mb *MinibufferState, highlight HighlightFunc) {
	if scr == nil || f.Width <= 0 || f.Height <= 0 {
		return
	}
	sw, sh := scr.Size()
	if sw != f.Width || sh != f.Height {
		scr.Resize(f.Width, f.Height)
	}
	theme := f.Theme
	scr.Clear(theme.FG, theme.BG)

	vh := f.ViewportHeight()
	gutterW := f.GutterWidth(buf)
	textX := gutterW
	textW := f.Width - gutterW
	if textW < 0 {
		textW = 0
	}

	var selStart, selEnd int
	var hasSel bool
	var curLine int
	if buf != nil {
		selStart, selEnd, hasSel = buf.Region()
		curLine = buf.OffsetToLine(buf.Point())
	}

	totalLines := 0
	if buf != nil {
		totalLines = buf.LineCount()
	}

	for row := 0; row < vh; row++ {
		lineIdx := f.ScrollLine + row
		if buf == nil || lineIdx < 0 || lineIdx >= totalLines {
			if gutterW > 0 {
				scr.SetText(0, row, gutterW, "~", theme.Comment, theme.BG, AttrNone)
			}
			continue
		}

		// Render line number gutter.
		if gutterW > 0 {
			numStr := strconv.Itoa(lineIdx + 1)
			numFG := theme.Comment
			if lineIdx == curLine {
				numFG = theme.Purple
			}
			pad := gutterW - 2 - len(numStr)
			if pad < 0 {
				pad = 0
			}
			scr.SetText(pad, row, gutterW-1-pad, numStr, numFG, theme.BG, AttrNone)
		}

		if textW <= 0 {
			continue
		}
		f.renderBufferLine(scr, buf, lineIdx, row, textX, textW, hasSel, selStart, selEnd, highlight)
	}

	// Render status line (mode line) on row Height-2 when Height >= 2.
	if f.Height >= 2 {
		statusRow := f.Height - 2
		if f.Height == 2 {
			statusRow = 1
		}
		scr.FillRect(0, statusRow, f.Width, 1, theme.FG, theme.Chrome, AttrNone)
		leftW := scr.SetText(1, statusRow, f.Width-2, statusLeft, theme.Purple, theme.Chrome, AttrBold)
		rightCols := stringDisplayWidth(statusRight)
		rightX := f.Width - 1 - rightCols
		if rightX > 1+leftW+1 {
			scr.SetText(rightX, statusRow, rightCols, statusRight, theme.Cyan, theme.Chrome, AttrNone)
		}
	}

	// Render minibuffer / echo area on bottom row when Height >= 3.
	if f.Height >= 3 {
		mbRow := f.Height - 1
		scr.FillRect(0, mbRow, f.Width, 1, theme.FG, theme.BG, AttrNone)
		if mb != nil && mb.Active {
			promptCols := scr.SetText(0, mbRow, f.Width, mb.Prompt, theme.Pink, theme.BG, AttrBold)
			avail := f.Width - promptCols
			if avail > 0 {
				// Clip minibuffer input horizontally if it exceeds screen width.
				cursorCol := stringDisplayWidth(mb.Input[:clampOffset(mb.Cursor, len(mb.Input))])
				scroll := 0
				if cursorCol >= avail {
					scroll = cursorCol - avail + 1
				}
				renderClippedString(scr, promptCols, mbRow, avail, scroll, mb.Input, theme.FG, theme.BG, AttrNone)
				scr.SetCursor(promptCols+(cursorCol-scroll), mbRow, true)
			} else {
				scr.SetCursor(f.Width-1, mbRow, true)
			}
			return
		}
		if message != "" {
			scr.SetText(0, mbRow, f.Width, message, theme.Yellow, theme.BG, AttrNone)
		}
	}

	// Position terminal cursor at active buffer point.
	if buf != nil && vh > 0 {
		curRow := curLine - f.ScrollLine
		if curRow >= 0 && curRow < vh {
			visCol := f.VisualColAt(buf, curLine, buf.Point())
			curX := textX + (visCol - f.ScrollCol)
			if curX < textX {
				curX = textX
			}
			if curX >= f.Width {
				curX = f.Width - 1
			}
			scr.SetCursor(curX, curRow, true)
		} else {
			scr.SetCursor(textX, 0, false)
		}
	}
}

func (f *Frame) renderBufferLine(
	scr *Screen,
	buf *Buffer,
	lineIdx, row, textX, textW int,
	hasSel bool, selStart, selEnd int,
	highlight HighlightFunc,
) {
	lineStart, lineEnd := buf.LineBounds(lineIdx)
	lineLen := lineEnd - lineStart
	theme := f.Theme

	var spans []Span
	maxHL := f.MaxHighlightLineBytes
	if maxHL <= 0 {
		maxHL = DefaultMaxHighlightLineBytes
	}
	if highlight != nil && lineLen > 0 && lineLen <= maxHL {
		spans = highlight(lineIdx, buf.ReadAt(lineStart, lineLen))
	}

	tw := f.tabWidth()
	visCol := 0
	maxVisCol := f.ScrollCol + textW
	byteOff := 0 // relative byte offset within the line
	spanIdx := 0

	resolveStyle := func(relByte int) (Color, Color, Attr) {
		fg, bg, attr := theme.FG, theme.BG, AttrNone
		for spanIdx < len(spans) && spans[spanIdx].End <= relByte {
			spanIdx++
		}
		if spanIdx < len(spans) && spans[spanIdx].Start <= relByte && relByte < spans[spanIdx].End {
			sp := spans[spanIdx]
			if sp.FG.Set {
				fg = sp.FG
			}
			if sp.BG.Set {
				bg = sp.BG
			}
			attr = sp.Attr
		}
		if hasSel {
			absOff := lineStart + relByte
			if absOff >= selStart && absOff < selEnd {
				bg = theme.Selection
			}
		}
		return fg, bg, attr
	}

	emitGlyph := func(r rune, relByte int) bool {
		fg, bg, attr := resolveStyle(relByte)
		if r == '\t' {
			spaces := tw - (visCol % tw)
			for i := 0; i < spaces; i++ {
				if visCol >= maxVisCol {
					return false
				}
				if visCol >= f.ScrollCol {
					scr.SetCell(textX+(visCol-f.ScrollCol), row, Cell{Rune: ' ', FG: fg, BG: bg, Attr: attr})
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
			for _, g := range glyphs {
				if visCol >= maxVisCol {
					return false
				}
				if visCol >= f.ScrollCol {
					scr.SetCell(textX+(visCol-f.ScrollCol), row, Cell{Rune: g, FG: theme.Comment, BG: bg, Attr: attr})
				}
				visCol++
			}
			return visCol < maxVisCol
		}

		rw := RuneWidth(r)
		if rw == 0 {
			return true
		}
		if visCol+rw <= f.ScrollCol {
			visCol += rw
			return true
		}
		if visCol >= maxVisCol {
			return false
		}
		if rw == 2 {
			if visCol < f.ScrollCol {
				// Right half of a wide rune crosses left viewport edge: pad with space.
				scr.SetCell(textX, row, Cell{Rune: ' ', FG: fg, BG: bg, Attr: attr})
				visCol += 2
				return visCol < maxVisCol
			}
			if visCol+2 > maxVisCol {
				// Wide rune doesn't fit in final viewport column: pad with space.
				scr.SetCell(textX+(visCol-f.ScrollCol), row, Cell{Rune: ' ', FG: fg, BG: bg, Attr: attr})
				visCol = maxVisCol
				return false
			}
		}
		scr.SetCell(textX+(visCol-f.ScrollCol), row, Cell{Rune: r, FG: fg, BG: bg, Attr: attr})
		visCol += rw
		return visCol < maxVisCol
	}

	var tail [utf8.UTFMax]byte
	tailLen := 0
	tailStartByte := 0

	buf.ForEachChunk(lineStart, lineEnd, func(chunk []byte) bool {
		if tailLen > 0 {
			for len(chunk) > 0 && tailLen < utf8.UTFMax {
				tail[tailLen] = chunk[0]
				tailLen++
				byteOff++
				chunk = chunk[1:]
				if utf8.FullRune(tail[:tailLen]) {
					r, sz := utf8.DecodeRune(tail[:tailLen])
					if !emitGlyph(r, tailStartByte) {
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
				return false
			}
			byteOff += sz
			chunk = chunk[sz:]
		}
		return visCol < maxVisCol
	})
}

func stringDisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += RuneWidth(r)
	}
	return w
}

func renderClippedString(scr *Screen, x, y, maxW, scroll int, s string, fg, bg Color, attr Attr) {
	visCol := 0
	limit := scroll + maxW
	for _, r := range s {
		rw := RuneWidth(r)
		if rw == 0 {
			continue
		}
		if visCol+rw <= scroll {
			visCol += rw
			continue
		}
		if visCol >= limit {
			break
		}
		if rw == 2 && (visCol < scroll || visCol+2 > limit) {
			if visCol >= scroll {
				scr.SetCell(x+(visCol-scroll), y, Cell{Rune: ' ', FG: fg, BG: bg, Attr: attr})
			} else {
				scr.SetCell(x, y, Cell{Rune: ' ', FG: fg, BG: bg, Attr: attr})
			}
			visCol += rw
			continue
		}
		scr.SetCell(x+(visCol-scroll), y, Cell{Rune: r, FG: fg, BG: bg, Attr: attr})
		visCol += rw
	}
}

// Session is the high-level editor controller holding active buffers, viewport Frame,
// double-buffered Screen, minibuffer state, status/echo text, and pluggable hooks
// (OnKey and HighlightLine) for Step 3's Scheme layer.
type Session struct {
	buffers    []*Buffer
	activeIdx  int
	frame      *Frame
	screen     *Screen
	decoder    *KeyDecoder
	minibuffer MinibufferState
	message    string
	statusText string
	modeName   string
	running    bool
	killRing   string

	// OnKey is invoked for every decoded key string (e.g. "C-x", "M-x", "a").
	// Returning true indicates the hook consumed the key and suppresses default handling.
	OnKey func(key string) bool

	// HighlightLine returns syntax/diagnostic spans for a visible line.
	HighlightLine HighlightFunc
}

// NewSession initializes an editor Session with an initial buffer (or *scratch* if nil).
func NewSession(width, height int, initial *Buffer) *Session {
	if width <= 0 {
		width = defaultTermWidth
	}
	if height <= 0 {
		height = defaultTermHeight
	}
	if initial == nil {
		initial = NewBuffer("*scratch*", "")
	}
	return &Session{
		buffers:  []*Buffer{initial},
		frame:    NewFrame(width, height),
		screen:   NewScreen(width, height),
		decoder:  NewKeyDecoder(),
		modeName: "Text",
		running:  true,
	}
}

// Frame returns the session's viewport Frame.
func (s *Session) Frame() *Frame { return s.frame }

// Screen returns the session's double-buffered Screen.
func (s *Session) Screen() *Screen { return s.screen }

// Buffers returns all open buffers in the session.
func (s *Session) Buffers() []*Buffer { return s.buffers }

// ActiveBuffer returns the currently active Buffer (or nil if none).
func (s *Session) ActiveBuffer() *Buffer {
	if s.activeIdx < 0 || s.activeIdx >= len(s.buffers) {
		return nil
	}
	return s.buffers[s.activeIdx]
}

// AddBuffer registers buf and makes it the active buffer.
func (s *Session) AddBuffer(buf *Buffer) {
	if buf == nil {
		return
	}
	s.buffers = append(s.buffers, buf)
	s.activeIdx = len(s.buffers) - 1
	s.frame.ScrollLine = 0
	s.frame.ScrollCol = 0
	s.frame.EnsureCursorVisible(buf)
}

// FindBuffer returns the first buffer matching name, or nil.
func (s *Session) FindBuffer(name string) *Buffer {
	for _, b := range s.buffers {
		if b.Name() == name {
			return b
		}
	}
	return nil
}

// SwitchBuffer activates the first buffer with the given name.
func (s *Session) SwitchBuffer(name string) bool {
	for i, b := range s.buffers {
		if b.Name() == name {
			s.activeIdx = i
			s.frame.EnsureCursorVisible(b)
			return true
		}
	}
	return false
}

// SwitchBufferByIndex activates the buffer at index idx.
func (s *Session) SwitchBufferByIndex(idx int) bool {
	if idx < 0 || idx >= len(s.buffers) {
		return false
	}
	s.activeIdx = idx
	s.frame.EnsureCursorVisible(s.buffers[idx])
	return true
}

// KillBuffer removes the named buffer. Always keeps at least one *scratch* buffer.
func (s *Session) KillBuffer(name string) bool {
	idx := -1
	for i, b := range s.buffers {
		if b.Name() == name {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	s.buffers = append(s.buffers[:idx], s.buffers[idx+1:]...)
	if len(s.buffers) == 0 {
		s.buffers = []*Buffer{NewBuffer("*scratch*", "")}
		s.activeIdx = 0
		return true
	}
	if s.activeIdx >= len(s.buffers) {
		s.activeIdx = len(s.buffers) - 1
	}
	return true
}

// OpenFile loads path into a new buffer (or switches to it if already open).
func (s *Session) OpenFile(path string) (*Buffer, error) {
	for i, b := range s.buffers {
		if b.Path() == path && path != "" {
			s.activeIdx = i
			s.frame.EnsureCursorVisible(b)
			return b, nil
		}
	}
	buf, err := LoadFile(path)
	if err != nil {
		return nil, err
	}
	s.AddBuffer(buf)
	return buf, nil
}

// SaveActiveBuffer saves the active buffer to its associated path.
func (s *Session) SaveActiveBuffer() error {
	buf := s.ActiveBuffer()
	if buf == nil {
		return nil
	}
	return buf.SaveFile("")
}

// Message returns the current echo-area message.
func (s *Session) Message() string { return s.message }

// SetMessage sets the echo-area message.
func (s *Session) SetMessage(msg string) { s.message = msg }

// StatusText returns the optional custom status-line text.
func (s *Session) StatusText() string { return s.statusText }

// SetStatusText sets a custom status-line override (empty uses the default mode line).
func (s *Session) SetStatusText(text string) { s.statusText = text }

// ModeName returns the mode label shown in the mode line.
func (s *Session) ModeName() string { return s.modeName }

// SetModeName updates the mode label shown in the mode line.
func (s *Session) SetModeName(name string) { s.modeName = name }

// Minibuffer returns a pointer to the session's MinibufferState.
func (s *Session) Minibuffer() *MinibufferState { return &s.minibuffer }

// StartMinibuffer activates the minibuffer with prompt, initial text, and callbacks.
func (s *Session) StartMinibuffer(prompt, initial string, onSubmit func(string), onCancel func()) {
	s.minibuffer = MinibufferState{
		Active:   true,
		Prompt:   prompt,
		Input:    initial,
		Cursor:   len(initial),
		OnSubmit: onSubmit,
		OnCancel: onCancel,
	}
}

// CancelMinibuffer deactivates the minibuffer and invokes OnCancel if set.
func (s *Session) CancelMinibuffer() {
	cb := s.minibuffer.OnCancel
	s.minibuffer = MinibufferState{}
	if cb != nil {
		cb()
	}
}

// Running reports whether the interactive session loop should keep running.
func (s *Session) Running() bool { return s.running }

// Quit marks the session to exit its Run loop.
func (s *Session) Quit() { s.running = false }

// KillRing returns the last killed text (e.g. from KillLine).
func (s *Session) KillRing() string { return s.killRing }

// Resize updates both Frame and Screen dimensions.
func (s *Session) Resize(width, height int) {
	if width <= 0 || height <= 0 {
		return
	}
	s.frame.Width = width
	s.frame.Height = height
	s.screen.Resize(width, height)
	s.frame.EnsureCursorVisible(s.ActiveBuffer())
}

// FormatStatusLine builds the left and right segments of the mode line.
func (s *Session) FormatStatusLine() (left, right string) {
	if s.statusText != "" {
		return s.statusText, ""
	}
	buf := s.ActiveBuffer()
	if buf == nil {
		return " [no buffer]", ""
	}
	dirty := "-"
	if buf.Dirty() {
		dirty = "*"
	}
	line, col := buf.OffsetToLineCol(buf.Point())
	totalLines := buf.LineCount()
	left = fmt.Sprintf(" %s %s  (%s)", dirty, buf.Name(), s.modeName)
	right = fmt.Sprintf("L%d:%d  %dL ", line+1, col+1, totalLines)
	return left, right
}

// Render updates the back buffer of Screen without writing ANSI output.
func (s *Session) Render() {
	buf := s.ActiveBuffer()
	s.frame.EnsureCursorVisible(buf)
	left, right := s.FormatStatusLine()
	s.frame.Render(s.screen, buf, left, right, s.message, &s.minibuffer, s.HighlightLine)
}

// RenderTo renders the current session frame and flushes minimal ANSI diffs to w.
func (s *Session) RenderTo(w io.Writer) (int, error) {
	s.Render()
	return s.screen.Flush(w)
}

// HandleBytes feeds raw input bytes into the KeyDecoder and dispatches decoded keys.
// Returns the number of KeyEvents dispatched.
func (s *Session) HandleBytes(b []byte) int {
	events := s.decoder.Feed(b)
	for _, ev := range events {
		s.HandleKey(ev)
	}
	return len(events)
}

// FlushKeys flushes any pending ESC in the KeyDecoder and dispatches resulting keys.
func (s *Session) FlushKeys() int {
	events := s.decoder.Flush()
	for _, ev := range events {
		s.HandleKey(ev)
	}
	return len(events)
}

// HandleKey dispatches one KeyEvent through OnKey first, falling back to built-in
// minibuffer or Emacs-style buffer editing commands.
func (s *Session) HandleKey(ev KeyEvent) bool {
	if s.OnKey != nil && s.OnKey(ev.Key) {
		s.frame.EnsureCursorVisible(s.ActiveBuffer())
		return true
	}
	if s.minibuffer.Active {
		return s.handleMinibufferKey(ev)
	}
	handled := s.handleBufferKey(ev)
	s.frame.EnsureCursorVisible(s.ActiveBuffer())
	return handled
}

func (s *Session) handleMinibufferKey(ev KeyEvent) bool {
	mb := &s.minibuffer
	switch ev.Key {
	case "C-g", "ESC":
		s.CancelMinibuffer()
		s.SetMessage("Quit")
		return true
	case "RET":
		input := mb.Input
		cb := mb.OnSubmit
		s.minibuffer = MinibufferState{}
		if cb != nil {
			cb(input)
		}
		return true
	case "DEL":
		if mb.Cursor > 0 {
			_, sz := utf8.DecodeLastRuneInString(mb.Input[:mb.Cursor])
			mb.Input = mb.Input[:mb.Cursor-sz] + mb.Input[mb.Cursor:]
			mb.Cursor -= sz
		}
		return true
	case "C-d", "DELETE":
		if mb.Cursor < len(mb.Input) {
			_, sz := utf8.DecodeRuneInString(mb.Input[mb.Cursor:])
			mb.Input = mb.Input[:mb.Cursor] + mb.Input[mb.Cursor+sz:]
		}
		return true
	case "C-a", "HOME":
		mb.Cursor = 0
		return true
	case "C-e", "END":
		mb.Cursor = len(mb.Input)
		return true
	case "C-b", "LEFT":
		if mb.Cursor > 0 {
			_, sz := utf8.DecodeLastRuneInString(mb.Input[:mb.Cursor])
			mb.Cursor -= sz
		}
		return true
	case "C-f", "RIGHT":
		if mb.Cursor < len(mb.Input) {
			_, sz := utf8.DecodeRuneInString(mb.Input[mb.Cursor:])
			mb.Cursor += sz
		}
		return true
	case "C-k":
		mb.Input = mb.Input[:mb.Cursor]
		return true
	default:
		if ev.Rune != 0 {
			ins := string(ev.Rune)
			mb.Input = mb.Input[:mb.Cursor] + ins + mb.Input[mb.Cursor:]
			mb.Cursor += len(ins)
			return true
		}
	}
	return false
}

func (s *Session) handleBufferKey(ev KeyEvent) bool {
	buf := s.ActiveBuffer()
	if buf == nil {
		return false
	}
	switch ev.Key {
	case "C-f", "RIGHT":
		buf.MoveChar(1)
		return true
	case "C-b", "LEFT":
		buf.MoveChar(-1)
		return true
	case "C-n", "DOWN":
		buf.MoveLine(1)
		return true
	case "C-p", "UP":
		buf.MoveLine(-1)
		return true
	case "C-a", "HOME":
		buf.LineStart()
		return true
	case "C-e", "END":
		buf.LineEnd()
		return true
	case "PGDN", "C-v":
		vh := s.frame.ViewportHeight()
		if vh < 1 {
			vh = 1
		}
		buf.MoveLine(vh)
		return true
	case "PGUP", "M-v":
		vh := s.frame.ViewportHeight()
		if vh < 1 {
			vh = 1
		}
		buf.MoveLine(-vh)
		return true
	case "C-k":
		if killed := buf.KillLine(); killed != "" {
			s.killRing = killed
		}
		return true
	case "C-y":
		if s.killRing != "" {
			buf.Insert(buf.Point(), s.killRing)
		}
		return true
	case "C-d", "DELETE":
		buf.DeleteForwardChar()
		return true
	case "DEL":
		buf.DeleteBackwardChar()
		return true
	case "RET":
		buf.Insert(buf.Point(), "\n")
		return true
	case "TAB":
		buf.Insert(buf.Point(), strings.Repeat(" ", s.frame.tabWidth()))
		return true
	case "C-SPC":
		buf.SetMark(buf.Point())
		s.SetMessage("Mark set")
		return true
	case "C-g":
		buf.ClearMark()
		s.SetMessage("Quit")
		return true
	case "C-_":
		if !buf.Undo() {
			s.SetMessage("No further undo information")
		}
		return true
	default:
		if ev.Rune != 0 {
			buf.Insert(buf.Point(), string(ev.Rune))
			return true
		}
	}
	return false
}

// Run starts the interactive TUI event loop on tty until Quit() is called or EOF occurs.
func (s *Session) Run(tty *TTY) error {
	if tty == nil {
		tty = NewTTY(nil, nil)
	}
	if err := tty.EnterRaw(); err != nil {
		return err
	}
	defer tty.Restore()

	if err := tty.EnterAltScreen(); err != nil {
		return err
	}
	defer tty.ExitAltScreen()

	if w, h, err := tty.Size(); err == nil && w > 0 && h > 0 {
		s.Resize(w, h)
	}

	resizeCh, stopResize := tty.WatchResize()
	defer stopResize()

	type readChunk struct {
		data []byte
		err  error
	}
	inputCh := make(chan readChunk, 8)
	go func() {
		buf := make([]byte, 256)
		for {
			n, err := tty.Read(buf)
			if n > 0 {
				cp := make([]byte, n)
				copy(cp, buf[:n])
				inputCh <- readChunk{data: cp}
			}
			if err != nil {
				inputCh <- readChunk{err: err}
				return
			}
		}
	}()

	s.running = true
	if _, err := s.RenderTo(tty); err != nil {
		return err
	}

	var escTimer *time.Timer
	var escCh <-chan time.Time
	stopEscTimer := func() {
		if escTimer != nil {
			if !escTimer.Stop() {
				select {
				case <-escTimer.C:
				default:
				}
			}
			escTimer = nil
			escCh = nil
		}
	}
	defer stopEscTimer()

	for s.running {
		select {
		case ws, ok := <-resizeCh:
			if !ok {
				resizeCh = nil
				continue
			}
			s.Resize(ws.Width, ws.Height)
			if _, err := s.RenderTo(tty); err != nil {
				return err
			}
		case chunk := <-inputCh:
			if len(chunk.data) > 0 {
				stopEscTimer()
				s.HandleBytes(chunk.data)
				if s.decoder.HasPending() {
					escTimer = time.NewTimer(25 * time.Millisecond)
					escCh = escTimer.C
				}
				if s.running {
					if _, err := s.RenderTo(tty); err != nil {
						return err
					}
				}
			}
			if chunk.err != nil {
				if chunk.err == io.EOF {
					return nil
				}
				return chunk.err
			}
		case <-escCh:
			escTimer = nil
			escCh = nil
			if s.FlushKeys() > 0 && s.running {
				if _, err := s.RenderTo(tty); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
