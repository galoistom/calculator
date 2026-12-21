package editor

import (
	"bytes"
	"io"
	"strconv"
	"unicode"
	"unicode/utf8"
)

// Color represents a 24-bit truecolor value, default terminal color (Set == false),
// or explicit transparent terminal background (Transparent == true, emitting SGR 49).
type Color struct {
	R, G, B     uint8
	Set         bool
	Transparent bool
}

// DefaultColor uses the terminal's default foreground or background color.
var DefaultColor = Color{}

// TransparentColor preserves the terminal's real background by emitting SGR 49 (\x1b[49m).
var TransparentColor = Color{Transparent: true}

// RGB constructs a 24-bit Color.
func RGB(r, g, b uint8) Color {
	return Color{R: r, G: g, B: b, Set: true}
}

// Hex constructs a 24-bit Color from a 0xRRGGBB integer.
func Hex(rgb uint32) Color {
	return Color{
		R:   uint8((rgb >> 16) & 0xff),
		G:   uint8((rgb >> 8) & 0xff),
		B:   uint8(rgb & 0xff),
		Set: true,
	}
}

// Attr is a bitmask of terminal text attributes.
type Attr uint8

const (
	AttrNone Attr = 0
	AttrBold Attr = 1 << iota
	AttrDim
	AttrItalic
	AttrUnderline
	AttrReverse
)

// Theme holds the color palette for rendering the editor UI and buffer highlights.
type Theme struct {
	BG        Color
	Chrome    Color
	Selection Color
	FG        Color
	Comment   Color
	Purple    Color
	Pink      Color
	Cyan      Color
	Green     Color
	Yellow    Color
	Red       Color
}

// DraculaTheme is the default 24-bit truecolor Dracula palette.
var DraculaTheme = Theme{
	BG:        Hex(0x282a36),
	Chrome:    Hex(0x21222c),
	Selection: Hex(0x44475a),
	FG:        Hex(0xf8f8f2),
	Comment:   Hex(0x6272a4),
	Purple:    Hex(0xbd93f9),
	Pink:      Hex(0xff79c6),
	Cyan:      Hex(0x8be9fd),
	Green:     Hex(0x50fa7b),
	Yellow:    Hex(0xf1fa8c),
	Red:       Hex(0xff5555),
}

// Cell represents one terminal character cell.
type Cell struct {
	Rune rune
	FG   Color
	BG   Color
	Attr Attr
}

// Span describes a styled byte subrange [Start, End) relative to a single line's start.
type Span struct {
	Start int
	End   int
	FG    Color
	BG    Color
	Attr  Attr
}

const wideContinuation rune = 0

// RuneWidth returns the terminal cell display width of r (0, 1, or 2).
func RuneWidth(r rune) int {
	if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
		return 0
	}
	if r < 0x0300 {
		return 1
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || r == 0x200b || r == 0x200c || r == 0x200d || r == 0xfeff {
		return 0
	}
	if isWideRune(r) {
		return 2
	}
	return 1
}

func isWideRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115f) ||
		r == 0x2329 || r == 0x232a ||
		(r >= 0x2600 && r <= 0x27bf) ||
		(r >= 0x2e80 && r <= 0x303e) ||
		(r >= 0x3041 && r <= 0x33ff) ||
		(r >= 0x3400 && r <= 0x4dbf) ||
		(r >= 0x4e00 && r <= 0xa4cf) ||
		(r >= 0xa960 && r <= 0xa97f) ||
		(r >= 0xac00 && r <= 0xd7a3) ||
		(r >= 0xf900 && r <= 0xfaff) ||
		(r >= 0xfe10 && r <= 0xfe19) ||
		(r >= 0xfe30 && r <= 0xfe6f) ||
		(r >= 0xff01 && r <= 0xff60) ||
		(r >= 0xffe0 && r <= 0xffe6) ||
		(r >= 0x1f300 && r <= 0x1faff) ||
		(r >= 0x20000 && r <= 0x2fffd) ||
		(r >= 0x30000 && r <= 0x3fffd)
}

// Screen is a double-buffered virtual cell grid that emits minimal ANSI diff updates.
type Screen struct {
	width  int
	height int
	front  []Cell
	back   []Cell

	cursorX       int
	cursorY       int
	cursorVisible bool

	lastCursorX       int
	lastCursorY       int
	lastCursorVisible bool

	dirtyAll bool
	out      bytes.Buffer
}

// NewScreen allocates a double-buffered Screen of size width x height.
func NewScreen(width, height int) *Screen {
	s := &Screen{
		cursorVisible: true,
		dirtyAll:      true,
	}
	s.Resize(width, height)
	return s
}

// Size returns the current (width, height) of the screen in cells.
func (s *Screen) Size() (width, height int) {
	return s.width, s.height
}

// Resize reallocates the front and back buffers for a new terminal size and marks dirty.
func (s *Screen) Resize(width, height int) {
	if width < 0 {
		width = 0
	}
	if height < 0 {
		height = 0
	}
	s.width = width
	s.height = height
	n := width * height
	s.front = make([]Cell, n)
	s.back = make([]Cell, n)
	blank := Cell{Rune: ' ', FG: DraculaTheme.FG, BG: DraculaTheme.BG}
	for i := range s.back {
		s.back[i] = blank
	}
	s.dirtyAll = true
	s.lastCursorX = -1
	s.lastCursorY = -1
}

// Invalidate forces the next Flush to redraw all cells.
func (s *Screen) Invalidate() {
	s.dirtyAll = true
}

// Clear fills the back buffer with space cells styled with (fg, bg).
func (s *Screen) Clear(fg, bg Color) {
	blank := Cell{Rune: ' ', FG: fg, BG: bg}
	for i := range s.back {
		s.back[i] = blank
	}
}

// SetCursor sets the desired terminal cursor position and visibility.
func (s *Screen) SetCursor(x, y int, visible bool) {
	if s.width > 0 {
		if x < 0 {
			x = 0
		}
		if x >= s.width {
			x = s.width - 1
		}
	} else {
		x = 0
	}
	if s.height > 0 {
		if y < 0 {
			y = 0
		}
		if y >= s.height {
			y = s.height - 1
		}
	} else {
		y = 0
	}
	s.cursorX = x
	s.cursorY = y
	s.cursorVisible = visible
}

// Cursor returns the current back-buffer cursor (x, y, visible).
func (s *Screen) Cursor() (x, y int, visible bool) {
	return s.cursorX, s.cursorY, s.cursorVisible
}

// CellAt returns the back-buffer cell at (x, y), or a zero Cell if out of bounds.
func (s *Screen) CellAt(x, y int) Cell {
	if x < 0 || x >= s.width || y < 0 || y >= s.height {
		return Cell{}
	}
	return s.back[y*s.width+x]
}

// FrontCellAt returns the front-buffer (already flushed) cell at (x, y).
func (s *Screen) FrontCellAt(x, y int) Cell {
	if x < 0 || x >= s.width || y < 0 || y >= s.height {
		return Cell{}
	}
	return s.front[y*s.width+x]
}

// SetCell writes c into the back buffer at (x, y), maintaining wide-character cell invariants.
func (s *Screen) SetCell(x, y int, c Cell) {
	if x < 0 || x >= s.width || y < 0 || y >= s.height {
		return
	}
	if c.Rune == 0 {
		c.Rune = ' '
	}
	rw := RuneWidth(c.Rune)
	if rw == 0 {
		c.Rune = ' '
		rw = 1
	}

	rowBase := y * s.width
	idx := rowBase + x

	// Repair any previously wide character whose right or left half is being overwritten.
	if s.back[idx].Rune == wideContinuation && x > 0 {
		s.back[idx-1].Rune = ' '
	}
	if RuneWidth(s.back[idx].Rune) == 2 && x+1 < s.width && s.back[idx+1].Rune == wideContinuation {
		s.back[idx+1].Rune = ' '
	}

	if rw == 2 {
		if x+1 >= s.width {
			// Wide rune doesn't fit in the final column: write a space instead of overflowing.
			c.Rune = ' '
			s.back[idx] = c
			return
		}
		if RuneWidth(s.back[idx+1].Rune) == 2 && x+2 < s.width && s.back[idx+2].Rune == wideContinuation {
			s.back[idx+2].Rune = ' '
		}
		s.back[idx] = c
		s.back[idx+1] = Cell{
			Rune: wideContinuation,
			FG:   c.FG,
			BG:   c.BG,
			Attr: c.Attr,
		}
		return
	}
	s.back[idx] = c
}

// SetText writes text starting at (x, y) clipped to maxWidth terminal columns.
// Returns the number of terminal columns written.
func (s *Screen) SetText(x, y, maxWidth int, text string, fg, bg Color, attr Attr) int {
	if y < 0 || y >= s.height || maxWidth <= 0 || x >= s.width {
		return 0
	}
	col := 0
	for _, r := range text {
		if col >= maxWidth || x+col >= s.width {
			break
		}
		rw := RuneWidth(r)
		if rw == 0 {
			continue
		}
		if col+rw > maxWidth || x+col+rw > s.width {
			if col < maxWidth && x+col < s.width {
				s.SetCell(x+col, y, Cell{Rune: ' ', FG: fg, BG: bg, Attr: attr})
				col++
			}
			break
		}
		s.SetCell(x+col, y, Cell{Rune: r, FG: fg, BG: bg, Attr: attr})
		col += rw
	}
	return col
}

// FillRect fills a rectangle with space cells of the given style.
func (s *Screen) FillRect(x, y, w, h int, fg, bg Color, attr Attr) {
	c := Cell{Rune: ' ', FG: fg, BG: bg, Attr: attr}
	for row := y; row < y+h; row++ {
		if row < 0 || row >= s.height {
			continue
		}
		for col := x; col < x+w; col++ {
			if col < 0 || col >= s.width {
				continue
			}
			s.SetCell(col, row, c)
		}
	}
}

func appendMoveCursor(buf *bytes.Buffer, x, y int, scratch *[32]byte) {
	b := scratch[:0]
	b = append(b, '\x1b', '[')
	b = strconv.AppendInt(b, int64(y+1), 10)
	b = append(b, ';')
	b = strconv.AppendInt(b, int64(x+1), 10)
	b = append(b, 'H')
	buf.Write(b)
}

func appendStyle(buf *bytes.Buffer, fg, bg Color, attr Attr, hasStyle bool, curFG, curBG Color, curAttr Attr, scratch *[64]byte) {
	b := scratch[:0]
	b = append(b, '\x1b', '[')
	needSep := false
	addSep := func() {
		if needSep {
			b = append(b, ';')
		}
		needSep = true
	}

	fgHasColor := fg.Set && !fg.Transparent
	bgHasColor := bg.Set && !bg.Transparent
	curFGHasColor := curFG.Set && !curFG.Transparent
	curBGHasColor := curBG.Set && !curBG.Transparent

	reset := !hasStyle || (curAttr&^attr) != 0 || (curFGHasColor && !fgHasColor)
	if reset {
		b = append(b, '0')
		needSep = true
		curAttr = AttrNone
		curFG = DefaultColor
		curBG = DefaultColor
		curFGHasColor = false
		curBGHasColor = false
	}

	if diff := attr &^ curAttr; diff != 0 {
		if diff&AttrBold != 0 {
			addSep()
			b = append(b, '1')
		}
		if diff&AttrDim != 0 {
			addSep()
			b = append(b, '2')
		}
		if diff&AttrItalic != 0 {
			addSep()
			b = append(b, '3')
		}
		if diff&AttrUnderline != 0 {
			addSep()
			b = append(b, '4')
		}
		if diff&AttrReverse != 0 {
			addSep()
			b = append(b, '7')
		}
	}

	if fgHasColor && (!curFGHasColor || fg.R != curFG.R || fg.G != curFG.G || fg.B != curFG.B) {
		addSep()
		b = append(b, '3', '8', ';', '2', ';')
		b = strconv.AppendInt(b, int64(fg.R), 10)
		b = append(b, ';')
		b = strconv.AppendInt(b, int64(fg.G), 10)
		b = append(b, ';')
		b = strconv.AppendInt(b, int64(fg.B), 10)
	}

	emitTransparentBG := false
	if bgHasColor {
		if !curBGHasColor || bg.R != curBG.R || bg.G != curBG.G || bg.B != curBG.B {
			addSep()
			b = append(b, '4', '8', ';', '2', ';')
			b = strconv.AppendInt(b, int64(bg.R), 10)
			b = append(b, ';')
			b = strconv.AppendInt(b, int64(bg.G), 10)
			b = append(b, ';')
			b = strconv.AppendInt(b, int64(bg.B), 10)
		}
	} else if bg.Transparent {
		// Explicitly emit \x1b[49m on transparent background so Kitty/terminal background shows through.
		if !hasStyle || reset || curBGHasColor || !curBG.Transparent {
			emitTransparentBG = true
		}
	} else if curBGHasColor {
		// Transition from colored BG to default terminal BG without forcing a full reset.
		emitTransparentBG = true
	}

	if needSep {
		b = append(b, 'm')
		buf.Write(b)
	}
	if emitTransparentBG {
		buf.WriteString("\x1b[49m")
	}
}

// Flush computes the minimal diff between front and back buffers and writes
// ANSI escape sequences to w. Returns the number of bytes written.
func (s *Screen) Flush(w io.Writer) (int, error) {
	if s.width <= 0 || s.height <= 0 {
		return 0, nil
	}

	s.out.Reset()
	var moveScratch [32]byte
	var styleScratch [64]byte
	var runeScratch [utf8.UTFMax]byte

	curX, curY := -1, -1
	styleValid := false
	var curFG, curBG Color
	var curAttr Attr
	emittedCells := false

	emitCell := func(x, y int, cell Cell) {
		if !emittedCells {
			s.out.WriteString("\x1b[?25l")
			emittedCells = true
		}
		if curX != x || curY != y {
			appendMoveCursor(&s.out, x, y, &moveScratch)
		}
		if !styleValid || cell.FG != curFG || cell.BG != curBG || cell.Attr != curAttr {
			appendStyle(&s.out, cell.FG, cell.BG, cell.Attr, styleValid, curFG, curBG, curAttr, &styleScratch)
			curFG, curBG, curAttr = cell.FG, cell.BG, cell.Attr
			styleValid = true
		}
		r := cell.Rune
		if r == 0 {
			r = ' '
		}
		n := utf8.EncodeRune(runeScratch[:], r)
		s.out.Write(runeScratch[:n])
		rw := RuneWidth(r)
		if rw < 1 {
			rw = 1
		}
		curX = x + rw
		curY = y
		if curX >= s.width {
			curX = -1
		}
	}

	for y := 0; y < s.height; y++ {
		rowBase := y * s.width
		for x := 0; x < s.width; x++ {
			idx := rowBase + x
			cell := s.back[idx]
			if !s.dirtyAll && s.front[idx] == cell {
				continue
			}
			if cell.Rune == wideContinuation {
				// If a continuation cell changed without its leader being emitted yet, re-emit the leader.
				if x > 0 {
					lead := s.back[idx-1]
					emitCell(x-1, y, lead)
					s.front[idx-1] = lead
				}
				s.front[idx] = cell
				continue
			}
			emitCell(x, y, cell)
			s.front[idx] = cell
			if RuneWidth(cell.Rune) == 2 && x+1 < s.width && s.back[idx+1].Rune == wideContinuation {
				s.front[idx+1] = s.back[idx+1]
				x++
			}
		}
	}

	cursorChanged := s.dirtyAll || emittedCells ||
		s.cursorX != s.lastCursorX ||
		s.cursorY != s.lastCursorY ||
		s.cursorVisible != s.lastCursorVisible

	if emittedCells && styleValid {
		s.out.WriteString("\x1b[0m")
	}

	if cursorChanged {
		if s.cursorVisible {
			appendMoveCursor(&s.out, s.cursorX, s.cursorY, &moveScratch)
			s.out.WriteString("\x1b[?25h")
		} else {
			s.out.WriteString("\x1b[?25l")
		}
		s.lastCursorX = s.cursorX
		s.lastCursorY = s.cursorY
		s.lastCursorVisible = s.cursorVisible
	}

	s.dirtyAll = false

	if s.out.Len() == 0 {
		return 0, nil
	}
	return w.Write(s.out.Bytes())
}
