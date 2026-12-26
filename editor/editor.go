package editor

import (
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// HighlightFunc returns styled byte Spans relative to the start of line for syntax/type highlighting.
type HighlightFunc func(line int, text string) []Span

// DefaultMaxHighlightLineBytes caps the maximum line byte length passed to HighlightLine
// so ultra-long lines (e.g. 1MB minified files) never trigger full-line allocations.
const DefaultMaxHighlightLineBytes = 64 * 1024

// MinibufferState holds the interactive prompt/input state rendered on the bottom row,
// including optional rich ido candidate completion suffixes.
type MinibufferState struct {
	Active   bool
	Prompt   string
	Input    string
	Cursor   int // byte offset within Input
	OnSubmit func(input string)
	OnCancel func()

	// Rich ido completion rendering:
	// Callers may provide either pre-formatted Suffix + SuffixSpans, OR structured
	// Candidates + ActiveCandidate + ExactMatch (auto-formatted as " {cand1 | cand2}").
	Suffix          string
	SuffixSpans     []Span
	Candidates      []string
	ActiveCandidate int
	ExactMatch      bool

	// Searchable ido popup overlay rendered above the minibuffer when PopupOpen is true.
	PopupOpen   bool
	PopupItems  []string
	PopupIndex  int
	PopupSearch string
}

// Frame manages viewport layout, scroll state, theming, and viewport-only buffer rendering.
type Frame struct {
	Width                 int
	Height                int
	ScrollLine            int
	ScrollCol             int
	ShowLineNumbers       bool
	ShowModeLine          bool
	TruncateLines         bool
	WordWrap              bool
	PagerMode             bool
	TabWidth              int
	Theme                 Theme
	MaxHighlightLineBytes int
	ParenSpans            map[int][]Span
	SearchSpans           map[int][]Span
	Overlays              []OverlayCell
	CellPixelW            int
	CellPixelH            int
	MathRevealAtPoint     bool
}

// NewFrame creates a Frame with Dracula defaults.
func NewFrame(width, height int) *Frame {
	return &Frame{
		Width:                 width,
		Height:                height,
		ShowLineNumbers:       true,
		ShowModeLine:          true,
		TruncateLines:         false,
		WordWrap:              true,
		TabWidth:              4,
		Theme:                 DraculaTheme,
		MaxHighlightLineBytes: DefaultMaxHighlightLineBytes,
		CellPixelW:            DefaultCellPixelW,
		CellPixelH:            DefaultCellPixelH,
	}
}

// ViewportHeight returns the number of rows dedicated to buffer text.
func (f *Frame) ViewportHeight() int {
	if f.Height <= 0 {
		return 0
	}
	if f.PagerMode {
		return f.Height
	}
	if !f.ShowModeLine {
		if f.Height >= 3 {
			return f.Height - 1
		}
		return f.Height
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
	if f.PagerMode || !f.ShowLineNumbers || buf == nil {
		return 0
	}
	lines := displayedLineCount(buf)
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

func (f *Frame) cellPixelW() int {
	if f.CellPixelW > 0 {
		return f.CellPixelW
	}
	return DefaultCellPixelW
}

func (f *Frame) cellPixelH() int {
	if f.CellPixelH > 0 {
		return f.CellPixelH
	}
	return DefaultCellPixelH
}

func (f *Frame) mathCtx(buf *Buffer) mathRenderCtx {
	pt := 0
	if buf != nil {
		pt = buf.Point()
	}
	return mathRenderCtx{
		point:         pt,
		isActive:      true,
		revealAtPoint: f.MathRevealAtPoint,
		cellPixelW:    f.cellPixelW(),
		cellPixelH:    f.cellPixelH(),
	}
}

// VisualColAt computes the visual column (accounting for tabs, wide runes, and concealed math spans)
// for a byte offset on its line, stopping immediately once offset is reached.
func (f *Frame) VisualColAt(buf *Buffer, line, targetOffset int) int {
	return visualColAtCtx(buf, line, targetOffset, f.tabWidth(), f.mathCtx(buf))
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
	win := Window{
		Buffer:            buf,
		Point:             buf.Point(),
		ScrollTop:         f.ScrollLine,
		ScrollLeft:        f.ScrollCol,
		ShowLineNumbers:   f.ShowLineNumbers,
		TruncateLines:     f.TruncateLines,
		WordWrap:          f.WordWrap,
		TabWidth:          f.tabWidth(),
		Width:             f.Width,
		Height:            vh,
		CellPixelW:        f.cellPixelW(),
		CellPixelH:        f.cellPixelH(),
		MathRevealAtPoint: f.MathRevealAtPoint,
	}
	win.EnsureCursorVisible(false, f.PagerMode)
	f.ScrollLine = win.ScrollTop
	f.ScrollCol = win.ScrollLeft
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
	baseBG := theme.BG
	if f.PagerMode {
		baseBG = TransparentColor
	}
	scr.Clear(theme.FG, baseBG)

	showMB := (!f.PagerMode && f.Height >= 3) || (f.PagerMode && ((mb != nil && mb.Active) || message != "") && f.Height >= 2)
	winH := f.Height
	if showMB {
		winH = f.Height - 1
	}

	win := Window{
		ID:                1,
		Buffer:            buf,
		ScrollTop:         f.ScrollLine,
		ScrollLeft:        f.ScrollCol,
		ShowLineNumbers:   f.ShowLineNumbers,
		TruncateLines:     f.TruncateLines,
		WordWrap:          f.WordWrap,
		TabWidth:          f.tabWidth(),
		X:                 0,
		Y:                 0,
		Width:             f.Width,
		Height:            winH,
		CellPixelW:        f.cellPixelW(),
		CellPixelH:        f.cellPixelH(),
		MathRevealAtPoint: f.MathRevealAtPoint,
	}
	if buf != nil {
		win.Point = buf.Point()
	}

	cfg := renderConfig{
		theme:             theme,
		pagerMode:         f.PagerMode,
		showModeLine:      f.ShowModeLine,
		maxHLBytes:        f.MaxHighlightLineBytes,
		highlight:         highlight,
		parenSpans:        f.ParenSpans,
		searchSpans:       f.SearchSpans,
		overlayByLine:     indexOverlays(f.Overlays),
		cellPixelW:        f.cellPixelW(),
		cellPixelH:        f.cellPixelH(),
		mathRevealAtPoint: f.MathRevealAtPoint,
	}

	cx, cy, cvis := renderWindowPane(scr, &win, true, statusLeft, statusRight, &cfg)

	if f.PagerMode {
		drawPagerBadge(scr, f.Width, f.Height, showMB, theme)
	}

	if showMB {
		renderMinibufferPopup(scr, f.Width, f.Height, 1, mb, theme)
		mbRow := f.Height - 1
		if renderMinibufferRow(scr, mbRow, f.Width, message, mb, theme, baseBG) {
			return
		}
	}

	if cvis {
		scr.SetCursor(cx, cy, true)
	} else {
		scr.SetCursor(win.GutterWidth(f.PagerMode), 0, false)
	}
}

const pagerBadgeText = " SCROLL MODE "

func drawPagerBadge(scr *Screen, width, height int, mbActive bool, theme Theme) {
	if width <= 0 || height <= 0 {
		return
	}
	badgeW := len(pagerBadgeText)
	if width < badgeW {
		return
	}
	badgeRow := height - 1
	if mbActive {
		if height < 2 {
			return
		}
		badgeRow = height - 2
	}
	badgeX := width - badgeW
	// Distinct Dracula purple/pink badge for Kitty pager scroll mode.
	scr.SetText(badgeX, badgeRow, badgeW, pagerBadgeText, theme.Chrome, theme.Purple, AttrBold)
}

// renderMinibufferPopup draws the searchable ido candidate popup box directly above
// the minibuffer area when mb.PopupOpen is true and items are present.
func renderMinibufferPopup(scr *Screen, width, height, echoRows int, mb *MinibufferState, theme Theme) {
	if scr == nil || mb == nil || !mb.Active || !mb.PopupOpen || len(mb.PopupItems) == 0 {
		return
	}
	if echoRows < 1 {
		echoRows = 1
	}
	if width < 8 || height < echoRows+3 {
		return
	}
	viewportH := height - echoRows - 1
	maxItemRows := viewportH - 2
	if maxItemRows > 12 {
		maxItemRows = 12
	}
	if maxItemRows < 1 {
		maxItemRows = 1
	}
	total := len(mb.PopupItems)
	visibleRows := total
	if visibleRows > maxItemRows {
		visibleRows = maxItemRows
	}
	boxH := visibleRows + 1 // 1 header row + visibleRows item rows
	topY := height - echoRows - boxH
	if topY < 0 {
		topY = 0
		boxH = height - echoRows
		visibleRows = boxH - 1
		if visibleRows < 1 {
			return
		}
	}

	idx := mb.PopupIndex
	if idx < 0 {
		idx = 0
	}
	if idx >= total {
		idx = total - 1
	}
	scroll := 0
	if idx >= visibleRows {
		scroll = idx - visibleRows + 1
	}
	if scroll+visibleRows > total {
		scroll = total - visibleRows
	}
	if scroll < 0 {
		scroll = 0
	}

	// Header row in Dracula surface chrome with purple/cyan accent.
	scr.FillRect(0, topY, width, 1, theme.Purple, theme.Chrome, AttrBold)
	header := fmt.Sprintf(" Candidates (%d/%d)", idx+1, total)
	if mb.PopupSearch != "" {
		header += fmt.Sprintf("  filter: %s", mb.PopupSearch)
	}
	header += "  [C-n/C-p: move  RET: select  C-g: close] "
	scr.SetText(0, topY, width, header, theme.Purple, theme.Chrome, AttrBold)

	// Candidate rows.
	for i := 0; i < visibleRows; i++ {
		itemIdx := scroll + i
		rowY := topY + 1 + i
		item := mb.PopupItems[itemIdx]
		if itemIdx == idx {
			scr.FillRect(0, rowY, width, 1, theme.Cyan, theme.Selection, AttrBold)
			scr.SetText(0, rowY, min(3, width), " > ", theme.Purple, theme.Selection, AttrBold)
			if width > 3 {
				scr.SetText(3, rowY, width-3, item, theme.Cyan, theme.Selection, AttrBold)
			}
		} else {
			scr.FillRect(0, rowY, width, 1, theme.FG, theme.Chrome, AttrNone)
			if width > 3 {
				scr.SetText(3, rowY, width-3, item, theme.FG, theme.Chrome, AttrNone)
			}
		}
	}
}

type echoCell struct {
	r    rune
	w    int
	fg   Color
	attr Attr
}

type echoRun struct {
	text string
	fg   Color
	attr Attr
}

func wrapEchoRuns(width int, runs []echoRun, targetRunIdx, targetByte int) (rows [][]echoCell, curRow, curCol int) {
	if width <= 0 {
		return nil, 0, 0
	}
	var line []echoCell
	col := 0
	curFound := false
	flush := func() {
		rows = append(rows, line)
		line = nil
		col = 0
	}
	for rIdx, run := range runs {
		s := run.text
		for i := 0; i < len(s); {
			if !curFound && rIdx == targetRunIdx && i >= targetByte {
				curRow = len(rows)
				curCol = col
				curFound = true
			}
			r, sz := utf8.DecodeRuneInString(s[i:])
			if sz <= 0 {
				sz = 1
			}
			if r == '\n' {
				flush()
				i += sz
				continue
			}
			if r == '\r' {
				i += sz
				continue
			}
			if r < 0x20 || r == 0x7f {
				r = ' '
			}
			rw := RuneWidth(r)
			if rw <= 0 {
				i += sz
				continue
			}
			if rw > width {
				rw = width
			}
			if col > 0 && col+rw > width {
				flush()
			}
			line = append(line, echoCell{r: r, w: rw, fg: run.fg, attr: run.attr})
			col += rw
			i += sz
		}
		if !curFound && rIdx == targetRunIdx && targetByte >= len(s) {
			if col >= width {
				flush()
			}
			curRow = len(rows)
			curCol = col
			curFound = true
		}
	}
	if len(line) > 0 || len(rows) == 0 {
		rows = append(rows, line)
	}
	if !curFound {
		curRow = max(0, len(rows)-1)
	}
	if curCol >= width {
		curCol = width - 1
	}
	return rows, curRow, curCol
}

func drawEchoRows(scr *Screen, width, startRow, topIdx, rowsCount int, baseBG Color, wrapped [][]echoCell) {
	for i := 0; i < rowsCount; i++ {
		wIdx := topIdx + i
		if wIdx >= len(wrapped) {
			break
		}
		col := 0
		for _, ec := range wrapped[wIdx] {
			scr.SetCell(col, startRow+i, Cell{Rune: ec.r, FG: ec.fg, BG: baseBG, Attr: ec.attr})
			col += ec.w
		}
	}
}

func computeEchoAreaRows(width, height int, pagerMode bool, message string, mb *MinibufferState) int {
	if width <= 0 || height <= 0 {
		return 0
	}
	if pagerMode {
		if (mb == nil || !mb.Active) && message == "" || height < 2 {
			return 0
		}
	} else if height < 3 {
		return 0
	}
	maxRows := 1
	if height >= 4 {
		maxRows = max(1, min(6, height/4))
	}
	var dummy Theme
	var rows [][]echoCell
	if mb != nil && mb.Active {
		curByte := clampOffset(mb.Cursor, len(mb.Input))
		rows, _, _ = wrapEchoRuns(width, []echoRun{
			{text: mb.Prompt, fg: dummy.Pink, attr: AttrBold},
			{text: mb.Input, fg: dummy.FG, attr: AttrNone},
		}, 1, curByte)
	} else if message != "" {
		rows, _, _ = wrapEchoRuns(width, []echoRun{
			{text: message, fg: dummy.Yellow, attr: AttrNone},
		}, 0, 0)
	}
	return max(1, min(maxRows, len(rows)))
}

func (s *Session) echoAreaRows() int {
	return computeEchoAreaRows(s.frame.Width, s.frame.Height, s.PagerMode, s.message, &s.minibuffer)
}

func renderMinibufferRow(scr *Screen, row, width int, message string, mb *MinibufferState, theme Theme, baseBG Color) bool {
	return renderMinibufferArea(scr, row, 1, width, message, mb, theme, baseBG)
}

func renderMinibufferArea(scr *Screen, startRow, rowsCount, width int, message string, mb *MinibufferState, theme Theme, baseBG Color) bool {
	if startRow < 0 || rowsCount <= 0 || width <= 0 {
		return false
	}
	scr.FillRect(0, startRow, width, rowsCount, theme.FG, baseBG, AttrNone)
	if mb != nil && mb.Active {
		if rowsCount == 1 && (mb.Suffix != "" || len(mb.Candidates) > 0) {
			promptCols := scr.SetText(0, startRow, width, mb.Prompt, theme.Pink, baseBG, AttrBold)
			avail := width - promptCols
			if avail <= 0 {
				scr.SetCursor(width-1, startRow, true)
				return true
			}
			curByte := clampOffset(mb.Cursor, len(mb.Input))
			cursorCol := stringDisplayWidth(mb.Input[:curByte])
			inputCols := stringDisplayWidth(mb.Input)
			scroll := 0
			if cursorCol >= avail {
				scroll = cursorCol - avail + 1
			}
			renderClippedString(scr, promptCols, startRow, avail, scroll, mb.Input, theme.FG, baseBG, AttrNone)

			afterX := promptCols + (inputCols - scroll)
			if afterX < width {
				rem := width - afterX
				if mb.Suffix != "" {
					renderStyledSuffix(scr, afterX, startRow, rem, mb.Suffix, mb.SuffixSpans, theme, baseBG)
				} else if len(mb.Candidates) > 0 {
					renderIdoCandidates(scr, afterX, startRow, rem, mb.Candidates, mb.ActiveCandidate, mb.ExactMatch, theme, baseBG)
				}
			}

			curX := max(promptCols, min(width-1, promptCols+(cursorCol-scroll)))
			scr.SetCursor(curX, startRow, true)
			return true
		}

		curByte := clampOffset(mb.Cursor, len(mb.Input))
		wrapped, curRow, curCol := wrapEchoRuns(width, []echoRun{
			{text: mb.Prompt, fg: theme.Pink, attr: AttrBold},
			{text: mb.Input, fg: theme.FG, attr: AttrNone},
		}, 1, curByte)
		topWrapped := 0
		if curRow >= rowsCount {
			topWrapped = curRow - rowsCount + 1
		}
		drawEchoRows(scr, width, startRow, topWrapped, rowsCount, baseBG, wrapped)
		scr.SetCursor(curCol, startRow+(curRow-topWrapped), true)
		return true
	}
	if message != "" {
		wrapped, _, _ := wrapEchoRuns(width, []echoRun{
			{text: message, fg: theme.Yellow, attr: AttrNone},
		}, 0, 0)
		drawEchoRows(scr, width, startRow, 0, rowsCount, baseBG, wrapped)
	}
	return false
}

func renderStyledSuffix(scr *Screen, x, row, maxW int, suffix string, spans []Span, theme Theme, baseBG Color) {
	if maxW <= 0 || suffix == "" {
		return
	}
	col := 0
	spanIdx := 0
	for byteOff, r := range suffix {
		if col >= maxW {
			break
		}
		rw := RuneWidth(r)
		if rw == 0 {
			continue
		}
		if col+rw > maxW {
			break
		}
		fg, bg, attr := theme.Comment, baseBG, AttrNone
		for spanIdx < len(spans) && spans[spanIdx].End <= byteOff {
			spanIdx++
		}
		if spanIdx < len(spans) && spans[spanIdx].Start <= byteOff && byteOff < spans[spanIdx].End {
			sp := spans[spanIdx]
			if sp.FG.Set {
				fg = sp.FG
			}
			if sp.BG.Set && !sp.BG.Transparent {
				bg = sp.BG
			}
			attr = sp.Attr
		}
		scr.SetCell(x+col, row, Cell{Rune: r, FG: fg, BG: bg, Attr: attr})
		col += rw
	}
}

func renderIdoCandidates(scr *Screen, x, row, maxW int, candidates []string, activeIdx int, exact bool, theme Theme, baseBG Color) {
	if maxW <= 0 || len(candidates) == 0 {
		return
	}
	if activeIdx < 0 || activeIdx >= len(candidates) {
		activeIdx = 0
	}
	col := 0
	writePart := func(text string, fg Color, attr Attr) bool {
		if col >= maxW {
			return false
		}
		n := scr.SetText(x+col, row, maxW-col, text, fg, baseBG, attr)
		col += n
		return col < maxW
	}

	if !writePart(" ", theme.Comment, AttrNone) {
		return
	}
	if exact {
		if !writePart("[exact] ", theme.Green, AttrBold) {
			return
		}
	}
	if !writePart("{", theme.Comment, AttrNone) {
		return
	}
	n := len(candidates)
	for i := 0; i < n; i++ {
		cand := candidates[(activeIdx+i)%n]
		if i > 0 {
			if !writePart(" | ", theme.Comment, AttrNone) {
				return
			}
		}
		fg := theme.FG
		attr := AttrNone
		if i == 0 {
			fg = theme.Cyan
			attr = AttrBold
		}
		if !writePart(cand, fg, attr) {
			return
		}
	}
	writePart("}", theme.Comment, AttrNone)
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

// Session is the high-level editor controller holding active buffers, multi-window
// split tree, viewport Frame, double-buffered Screen, minibuffer state, status/echo text,
// display modes, overlays, and pluggable hooks for the Scheme/Emacs layer.
type Session struct {
	buffers    []*Buffer
	activeIdx  int
	frame      *Frame
	screen     *Screen
	decoder    *KeyDecoder
	minibuffer MinibufferState
	message    string
	messageLog []string
	statusText string
	modeName   string
	running    bool
	killRing   string
	prefixKey  string

	// Multi-window binary split tree.
	winRoot       *windowNode
	activeWinNode *windowNode
	nextWinID     int
	dividers      []verticalDivider

	// Display options (also configurable via Set* methods).
	PagerMode            bool
	ShowModeLine         bool
	ShowLineNumbers      bool
	TruncateLines        bool
	WordWrap             bool
	LineMoveVisual       bool
	TabWidth             int
	FontSize             int // <=0 uses GUI default (DefaultFontSize=15)
	CursorTrailMs        int
	CursorTrailThreshold int
	MouseMode            int
	CellPixelW           int // cell width in pixels (default 9; updated by GUI font metrics)
	CellPixelH           int // cell height in pixels (default 19; updated by GUI font metrics)
	MathRevealAtPoint    bool

	syncedShowLineNumbers bool
	syncedTruncateLines   bool
	syncedWordWrap        bool
	syncedTabWidth        int

	// Overlays, paren & search highlights.
	parenSpans     map[int][]Span
	searchSpans    map[int][]Span
	overlays       []OverlayCell
	Float          *FloatWindow
	floatWin       *Window
	floatWinSpec   *FloatWindow
	WhichKeyPrefix string
	WhichKeyHints  []KeyHint
	images         []ImagePlacement
	videos         []VideoPlacement
	videoBackend   VideoBackend

	lastRenderedCursorX   int
	lastRenderedCursorY   int
	lastRenderedCursorVis bool

	// Thread-safe async event pump for background process output.
	eventMu     sync.Mutex
	eventQueue  []func()
	eventNotify chan struct{}

	// Mouse drag tracking for built-in mouse selection.
	mouseDragging   bool
	mouseDragAnchor int
	mouseDragWin    *Window

	// OnKey is invoked for every decoded non-mouse key string (e.g. "C-x", "M-x", "a").
	// Returning true indicates the hook consumed the key and suppresses default handling.
	OnKey func(key string) bool

	// OnMouse is invoked for every decoded SGR MouseEvent.
	// Returning true indicates the hook consumed the mouse event and suppresses default handling.
	OnMouse func(MouseEvent) bool

	// OnClipboard is invoked when built-in kill/mouse-selection copies text, allowing
	// callers (e.g. Wave 2) to wire OSC 52 clipboard synchronization automatically.
	OnClipboard func(text string)

	// OnPaste is invoked when a bracketed or GUI paste event arrives.
	// Returning true indicates the hook consumed the paste and suppresses default handling.
	OnPaste func(text string) bool

	// OnZoom is invoked by Scheme text-scale commands (delta > 0 zoom in, < 0 zoom out, reset=true resets).
	OnZoom func(delta int, reset bool)

	// OnFontSize is invoked when Scheme updates the configured GUI font size (<=0 clears override to default).
	OnFontSize func(pt int)

	// HighlightLine returns syntax/diagnostic spans for a visible line of the active buffer.
	HighlightLine HighlightFunc

	// HighlightBufferLine returns syntax/diagnostic spans for a visible line of a specific buffer.
	// When set, Session.Render prefers this over HighlightLine so split panes highlight independently.
	HighlightBufferLine func(buf *Buffer, line int, text string) []Span

	// LSPStatus returns an optional short LSP badge (e.g. "LSP", "LSP...", "LSP 2E") for a buffer's mode line.
	LSPStatus func(buf *Buffer) string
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
	s := &Session{
		buffers:               []*Buffer{initial},
		frame:                 NewFrame(width, height),
		screen:                NewScreen(width, height),
		decoder:               NewKeyDecoder(),
		modeName:              "Text",
		running:               true,
		ShowModeLine:          true,
		ShowLineNumbers:       true,
		TruncateLines:         false,
		WordWrap:              true,
		LineMoveVisual:        true,
		TabWidth:              4,
		CursorTrailMs:         -1,
		CursorTrailThreshold:  -1,
		CellPixelW:            DefaultCellPixelW,
		CellPixelH:            DefaultCellPixelH,
		syncedShowLineNumbers: true,
		syncedTruncateLines:   false,
		syncedWordWrap:        true,
		syncedTabWidth:        4,
		eventNotify:           make(chan struct{}, 1),
	}
	s.initWindowTree(initial)
	return s
}

// SetPagerMode enables or disables Kitty pager mode (transparent bg, hidden mode-line/linum, SCROLL MODE badge).
func (s *Session) SetPagerMode(v bool) {
	s.PagerMode = v
	s.frame.PagerMode = v
	s.layoutWindows()
	s.screen.Invalidate()
}

// SetShowModeLine toggles per-window mode-line display (C-c m).
func (s *Session) SetShowModeLine(v bool) {
	s.ShowModeLine = v
	s.frame.ShowModeLine = v
	s.layoutWindows()
}

// SetShowLineNumbers toggles line-number gutter display on the session and active window (C-c l).
func (s *Session) SetShowLineNumbers(v bool) {
	s.ShowLineNumbers = v
	s.syncedShowLineNumbers = v
	s.frame.ShowLineNumbers = v
	if w := s.ActiveWindow(); w != nil {
		w.ShowLineNumbers = v
	}
}

// SetTruncateLines toggles line truncation vs soft-wrapping on the session and active window (C-c t).
func (s *Session) SetTruncateLines(v bool) {
	s.TruncateLines = v
	s.syncedTruncateLines = v
	s.frame.TruncateLines = v
	if w := s.ActiveWindow(); w != nil {
		w.TruncateLines = v
		if !v {
			w.ScrollLeft = 0
		}
	}
}

// SetWordWrap toggles word-boundary soft wrapping (used when TruncateLines is false).
func (s *Session) SetWordWrap(v bool) {
	s.WordWrap = v
	s.syncedWordWrap = v
	s.frame.WordWrap = v
	if w := s.ActiveWindow(); w != nil {
		w.WordWrap = v
	}
}

// SetLineMoveVisual toggles visual-line vs logical-line vertical navigation (Emacs line-move-visual).
func (s *Session) SetLineMoveVisual(v bool) {
	s.LineMoveVisual = v
}

// MoveLine moves Point vertically by delta visual lines (when LineMoveVisual and soft wrap are active)
// or logical lines otherwise.
func (s *Session) MoveLine(delta int) int {
	if s.LineMoveVisual {
		if w := s.ActiveWindow(); w != nil && !w.TruncateLines {
			return w.MoveVisualLine(delta, s.ShowModeLine, s.PagerMode)
		}
	}
	if b := s.ActiveBuffer(); b != nil {
		return b.MoveLine(delta)
	}
	return 0
}

// VisualLineStart moves Point to the start of the active visual line (or logical line when truncated).
func (s *Session) VisualLineStart() int {
	if w := s.ActiveWindow(); w != nil {
		return w.VisualLineStart(s.PagerMode)
	}
	if b := s.ActiveBuffer(); b != nil {
		return b.LineStart()
	}
	return 0
}

// VisualLineEnd moves Point to the end of the active visual line (or logical line when truncated).
func (s *Session) VisualLineEnd() int {
	if w := s.ActiveWindow(); w != nil {
		return w.VisualLineEnd(s.PagerMode)
	}
	if b := s.ActiveBuffer(); b != nil {
		return b.LineEnd()
	}
	return 0
}

// SetTabWidth configures tab-stop width on the session, Frame, and active window.
func (s *Session) SetTabWidth(width int) {
	if width <= 0 {
		width = 4
	}
	s.TabWidth = width
	s.syncedTabWidth = width
	s.frame.TabWidth = width
	if w := s.ActiveWindow(); w != nil {
		w.TabWidth = width
	}
}

// Font size bounds for the GUI frontend.
const (
	MinFontSize     = 8
	MaxFontSize     = 42
	DefaultFontSize = 15
)

// ClampFontSize clamps pt into [MinFontSize, MaxFontSize].
func ClampFontSize(pt int) int {
	if pt < MinFontSize {
		return MinFontSize
	}
	if pt > MaxFontSize {
		return MaxFontSize
	}
	return pt
}

// SetFontSize sets the GUI font size override in points (<=0 clears override to GUI default).
func (s *Session) SetFontSize(pt int) {
	if pt <= 0 {
		s.FontSize = 0
	} else {
		s.FontSize = ClampFontSize(pt)
	}
	if s.OnFontSize != nil {
		s.OnFontSize(s.FontSize)
	}
}

// SetCursorTrailMs sets the GUI cursor trail duration override in milliseconds (<0 uses GUI default, 0 disables).
func (s *Session) SetCursorTrailMs(ms int) {
	if ms < 0 {
		ms = -1
	}
	s.CursorTrailMs = ms
}

// SetCursorTrailThreshold sets the GUI cursor trail movement threshold override in cells (<0 uses GUI default).
func (s *Session) SetCursorTrailThreshold(cells int) {
	if cells < 0 {
		cells = -1
	}
	s.CursorTrailThreshold = cells
}

// SetMouseMode configures SGR mouse tracking mode used by Session.Run (0=off, 1=button-drag, 2=all-motion).
func (s *Session) SetMouseMode(mode int) {
	if mode < MouseModeOff {
		mode = MouseModeOff
	}
	s.MouseMode = mode
}

// CellPixelSize returns the effective cell pixel dimensions (width, height),
// defaulting to DefaultCellPixelW x DefaultCellPixelH (9x19) if unset.
func (s *Session) CellPixelSize() (w, h int) {
	w = DefaultCellPixelW
	h = DefaultCellPixelH
	if s == nil {
		return w, h
	}
	if s.CellPixelW > 0 {
		w = s.CellPixelW
	}
	if s.CellPixelH > 0 {
		h = s.CellPixelH
	}
	return w, h
}

// SetCellPixelSize updates the cell pixel dimensions used for math formula
// conceal sizing and propagates them to the frame and all windows.
func (s *Session) SetCellPixelSize(w, h int) {
	if s == nil {
		return
	}
	if w > 0 {
		s.CellPixelW = w
	}
	if h > 0 {
		s.CellPixelH = h
	}
	cw, ch := s.CellPixelSize()
	if s.frame != nil {
		s.frame.CellPixelW = cw
		s.frame.CellPixelH = ch
	}
	for _, win := range s.Windows() {
		win.CellPixelW = cw
		win.CellPixelH = ch
	}
	if s.floatWin != nil {
		s.floatWin.CellPixelW = cw
		s.floatWin.CellPixelH = ch
	}
}

// SetMathRevealAtPoint enables or disables automatic source reveal when point
// enters (Start, End) of a concealed MathOverlay.
func (s *Session) SetMathRevealAtPoint(v bool) {
	if s == nil {
		return
	}
	s.MathRevealAtPoint = v
	if s.frame != nil {
		s.frame.MathRevealAtPoint = v
	}
	for _, win := range s.Windows() {
		win.MathRevealAtPoint = v
	}
	if s.floatWin != nil {
		s.floatWin.MathRevealAtPoint = v
	}
}

// ParenSpans returns the currently active per-line matching bracket spans.
func (s *Session) ParenSpans() map[int][]Span { return s.parenSpans }

// SetParenSpans sets per-line matching bracket spans rendered above syntax highlighting
// and below selection/search/Flash overlays.
func (s *Session) SetParenSpans(spans map[int][]Span) {
	s.parenSpans = spans
	s.frame.ParenSpans = spans
}

// EventNotify returns a channel signaled whenever PostEvent enqueues work.
func (s *Session) EventNotify() <-chan struct{} {
	s.eventMu.Lock()
	if s.eventNotify == nil {
		s.eventNotify = make(chan struct{}, 1)
	}
	ch := s.eventNotify
	s.eventMu.Unlock()
	return ch
}

// PostEvent enqueues fn for execution on the UI goroutine and wakes Run(tty) immediately.
// Safe to call concurrently from background goroutines without blocking or dropping events.
func (s *Session) PostEvent(fn func()) {
	if s == nil || fn == nil {
		return
	}
	s.eventMu.Lock()
	if s.eventNotify == nil {
		s.eventNotify = make(chan struct{}, 1)
	}
	notify := s.eventNotify
	s.eventQueue = append(s.eventQueue, fn)
	s.eventMu.Unlock()

	select {
	case notify <- struct{}{}:
	default:
	}
}

// DrainEvents executes all queued async UI events on the caller's goroutine and returns
// the number of events processed.
func (s *Session) DrainEvents() int {
	if s == nil {
		return 0
	}
	total := 0
	for {
		s.eventMu.Lock()
		if len(s.eventQueue) == 0 {
			s.eventMu.Unlock()
			return total
		}
		batch := s.eventQueue
		s.eventQueue = nil
		s.eventMu.Unlock()

		for _, fn := range batch {
			if fn != nil {
				fn()
				total++
			}
		}
	}
}

// SearchSpans returns the currently active per-line search highlight spans.
func (s *Session) SearchSpans() map[int][]Span { return s.searchSpans }

// SetSearchSpans sets per-line search match highlight spans rendered on top of syntax/ANSI/region.
func (s *Session) SetSearchSpans(spans map[int][]Span) {
	s.searchSpans = spans
	s.frame.SearchSpans = spans
}

// Overlays returns the currently active overlay cells (e.g. Flash jump labels).
func (s *Session) Overlays() []OverlayCell { return s.overlays }

// SetOverlays sets overlay cells rendered on top of all other highlights.
func (s *Session) SetOverlays(cells []OverlayCell) {
	s.overlays = cells
	s.frame.Overlays = cells
}

// SetFloat sets the active floating window overlay (or nil to hide it).
func (s *Session) SetFloat(fw *FloatWindow) {
	if s == nil {
		return
	}
	s.Float = fw
}

// GetFloat returns the currently active floating window overlay (or nil).
func (s *Session) GetFloat() *FloatWindow {
	if s == nil {
		return nil
	}
	return s.Float
}

// ClearFloat hides and clears the active floating window overlay.
func (s *Session) ClearFloat() {
	if s == nil {
		return
	}
	s.Float = nil
}

// FloatVisible reports whether a floating window overlay is currently active.
func (s *Session) FloatVisible() bool {
	return s != nil && s.Float != nil
}

// ScrollFloat adjusts the active floating window's ScrollTop by delta, clamping at >= 0.
// Returns the new ScrollTop, or 0 if no float is active.
func (s *Session) ScrollFloat(delta int) int {
	if s == nil || s.Float == nil {
		return 0
	}
	newTop := s.Float.ScrollTop + delta
	if newTop < 0 {
		newTop = 0
	}
	s.Float.ScrollTop = newTop
	return newTop
}

// SetFloatSelected sets the 0-based selected line index on the active floating window.
// Passing idx < 0 clears the selection and returns -1. Returns -1 if no float is active or has no lines.
func (s *Session) SetFloatSelected(idx int) int {
	if s == nil || s.Float == nil {
		return -1
	}
	if idx < 0 || len(s.Float.Lines) == 0 {
		s.Float.HasSelection = false
		s.Float.Selected = 0
		return -1
	}
	if idx >= len(s.Float.Lines) {
		idx = len(s.Float.Lines) - 1
	}
	s.Float.HasSelection = true
	s.Float.Selected = idx
	s.ensureFloatSelectionVisible()
	return idx
}

// MoveFloatSelection moves the floating window selection by delta lines, clamping within bounds.
// If no line is currently selected, starts at 0 for delta >= 0 or len(Lines)-1 for delta < 0.
// Returns the new 0-based index, or -1 if no float is active or it has no lines.
func (s *Session) MoveFloatSelection(delta int) int {
	if s == nil || s.Float == nil || len(s.Float.Lines) == 0 {
		return -1
	}
	var idx int
	if !s.Float.HasSelection {
		if delta >= 0 {
			idx = 0
		} else {
			idx = len(s.Float.Lines) - 1
		}
	} else {
		idx = s.Float.Selected + delta
	}
	if idx < 0 {
		idx = 0
	} else if idx >= len(s.Float.Lines) {
		idx = len(s.Float.Lines) - 1
	}
	s.Float.HasSelection = true
	s.Float.Selected = idx
	s.ensureFloatSelectionVisible()
	return idx
}

// FloatRect computes the screen rectangle (x, y, w, h) for the active floating window using
// the current screen dimensions and last rendered cursor position when AutoCursor is enabled.
func (s *Session) FloatRect() (x, y, w, h int) {
	if s == nil || s.Float == nil {
		return 0, 0, 0, 0
	}
	var screenW, screenH int
	if s.screen != nil {
		screenW, screenH = s.screen.Size()
	} else if s.frame != nil {
		screenW, screenH = s.frame.Width, s.frame.Height
	}
	fw := s.Float
	if fw.Anchor == FloatAnchorCursor && fw.AutoCursor && s.lastRenderedCursorVis {
		cp := *fw
		cp.Row = s.lastRenderedCursorY
		cp.Col = s.lastRenderedCursorX
		fw = &cp
	}
	return ComputeFloatRect(screenW, screenH, fw)
}

func (s *Session) ensureFloatSelectionVisible() {
	if s == nil || s.Float == nil || !s.Float.HasSelection || len(s.Float.Lines) == 0 {
		return
	}
	_, _, w, h := s.FloatRect()
	if w <= 0 || h <= 0 {
		return
	}
	innerH := h
	if s.Float.Border && w >= 2 && h >= 2 {
		innerH = h - 2
	} else if !s.Float.Border && s.Float.Title != "" && innerH > 0 {
		innerH--
	}
	if innerH <= 0 {
		return
	}
	sel := s.Float.Selected
	if sel < s.Float.ScrollTop {
		s.Float.ScrollTop = sel
	} else if sel >= s.Float.ScrollTop+innerH {
		s.Float.ScrollTop = sel - innerH + 1
	}
	if maxScroll := len(s.Float.Lines) - innerH; maxScroll >= 0 && s.Float.ScrollTop > maxScroll {
		s.Float.ScrollTop = maxScroll
	} else if maxScroll < 0 {
		s.Float.ScrollTop = 0
	}
	if s.Float.ScrollTop < 0 {
		s.Float.ScrollTop = 0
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
	if w := s.ActiveWindow(); w != nil && w.Buffer != nil {
		return w.Buffer
	}
	if s.activeIdx < 0 || s.activeIdx >= len(s.buffers) {
		return nil
	}
	return s.buffers[s.activeIdx]
}

// AddBuffer registers buf and makes it the active buffer in the active window.
func (s *Session) AddBuffer(buf *Buffer) {
	if buf == nil {
		return
	}
	if s.floatWin != nil {
		s.CloseFloatBuffer()
	}
	s.syncActiveToWindow()
	s.buffers = append(s.buffers, buf)
	s.activeIdx = len(s.buffers) - 1
	if w := s.ActiveWindow(); w != nil {
		w.Buffer = buf
		w.Point = buf.Point()
		w.ScrollTop = 0
		w.ScrollSubRow = 0
		w.ScrollLeft = 0
		w.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
		s.frame.ScrollLine = w.ScrollTop
		s.frame.ScrollCol = w.ScrollLeft
	} else {
		s.frame.ScrollLine = 0
		s.frame.ScrollCol = 0
		s.frame.EnsureCursorVisible(buf)
	}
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

// SwitchBuffer activates the first buffer with the given name in the active window.
func (s *Session) SwitchBuffer(name string) bool {
	for i, b := range s.buffers {
		if b.Name() == name {
			return s.SwitchBufferByIndex(i)
		}
	}
	return false
}

// SwitchBufferByIndex activates the buffer at index idx in the active window.
func (s *Session) SwitchBufferByIndex(idx int) bool {
	if idx < 0 || idx >= len(s.buffers) {
		return false
	}
	if s.floatWin != nil {
		s.CloseFloatBuffer()
	}
	s.syncActiveToWindow()
	s.activeIdx = idx
	buf := s.buffers[idx]
	if w := s.ActiveWindow(); w != nil {
		w.Buffer = buf
		w.Point = buf.Point()
		w.ScrollSubRow = 0
		w.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
		s.frame.ScrollLine = w.ScrollTop
		s.frame.ScrollCol = w.ScrollLeft
	} else {
		s.frame.EnsureCursorVisible(buf)
	}
	return true
}

// AddBackgroundBuffer registers buf in the session's buffer list without changing any tiled window.
func (s *Session) AddBackgroundBuffer(buf *Buffer) {
	if s == nil || buf == nil {
		return
	}
	for _, b := range s.buffers {
		if b == buf {
			return
		}
	}
	s.buffers = append(s.buffers, buf)
}

func (s *Session) windowHasModeLine(w *Window) bool {
	if w != nil && w == s.floatWin {
		return false
	}
	return s.ShowModeLine && !s.PagerMode
}

func (s *Session) layoutFloatWindow() {
	if s == nil || s.floatWin == nil || s.floatWinSpec == nil || s.frame == nil {
		return
	}
	screenW, screenH := s.frame.Width, s.frame.Height
	availH := screenH
	if screenH > 1 {
		availH = screenH - 1
	}
	w := (screenW * 4) / 5
	if screenW >= 56 && w < 48 {
		w = 48
	}
	if screenW >= 12 && w > screenW-4 {
		w = screenW - 4
	}
	if w < 1 {
		w = screenW
	}
	h := (availH * 18) / 25
	if availH >= 16 && h < 12 {
		h = 12
	}
	if availH >= 6 && h > availH-2 {
		h = availH - 2
	}
	if h < 1 {
		h = availH
	}
	s.floatWinSpec.Width = w
	s.floatWinSpec.Height = h
	ix, iy, iw, ih := ComputeFloatInnerRect(screenW, screenH, s.floatWinSpec)
	s.floatWin.X = ix
	s.floatWin.Y = iy
	s.floatWin.Width = iw
	s.floatWin.Height = ih
}

// OpenFloatBuffer opens buf inside a centered interactive floating window.
func (s *Session) OpenFloatBuffer(buf *Buffer, title string) *Window {
	if s == nil || buf == nil {
		return nil
	}
	s.syncActiveToWindow()
	s.AddBackgroundBuffer(buf)
	if title == "" {
		title = buf.Name()
	}
	s.floatWinSpec = &FloatWindow{
		Title:  title,
		Anchor: FloatAnchorCenter,
		Border: true,
		PadX:   1,
	}
	cw, ch := s.CellPixelSize()
	s.floatWin = &Window{
		ID:                s.nextWinID,
		Buffer:            buf,
		Point:             buf.Point(),
		ShowLineNumbers:   false,
		TruncateLines:     false,
		WordWrap:          true,
		TabWidth:          s.TabWidth,
		CellPixelW:        cw,
		CellPixelH:        ch,
		MathRevealAtPoint: s.MathRevealAtPoint,
	}
	s.nextWinID++
	s.layoutFloatWindow()
	s.floatWin.EnsureCursorVisible(false, false)
	s.syncWindowToActive()
	return s.floatWin
}

// CloseFloatBuffer closes the active floating buffer window and restores focus to the tiled window.
func (s *Session) CloseFloatBuffer() bool {
	if s == nil || s.floatWin == nil {
		return false
	}
	if s.floatWin.Buffer != nil {
		s.floatWin.Buffer.SetPoint(clampOffset(s.floatWin.Buffer.Point(), s.floatWin.Buffer.Len()))
	}
	s.floatWin = nil
	s.floatWinSpec = nil
	s.syncWindowToActive()
	if w := s.ActiveWindow(); w != nil {
		w.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
		s.frame.ScrollLine = w.ScrollTop
		s.frame.ScrollCol = w.ScrollLeft
	}
	return true
}

// FloatBufferVisible reports whether an interactive floating buffer window is open.
func (s *Session) FloatBufferVisible() bool {
	return s != nil && s.floatWin != nil
}

// FloatBufferWindow returns the active floating buffer window, or nil.
func (s *Session) FloatBufferWindow() *Window {
	if s == nil {
		return nil
	}
	return s.floatWin
}

// FloatBufferRect returns the outer screen rectangle (x, y, w, h) of the active floating buffer window.
func (s *Session) FloatBufferRect() (x, y, w, h int) {
	if s == nil || s.floatWin == nil || s.floatWinSpec == nil || s.frame == nil {
		return 0, 0, 0, 0
	}
	s.layoutFloatWindow()
	return ComputeFloatRect(s.frame.Width, s.frame.Height, s.floatWinSpec)
}

// KillBuffer removes the named buffer. Always keeps at least one *scratch* buffer,
// and updates any windows that were viewing the killed buffer.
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
	killed := s.buffers[idx]
	if s.floatWin != nil && s.floatWin.Buffer == killed {
		s.floatWin = nil
		s.floatWinSpec = nil
	}
	s.buffers = append(s.buffers[:idx], s.buffers[idx+1:]...)
	if len(s.buffers) == 0 {
		s.buffers = []*Buffer{NewBuffer("*scratch*", "")}
		s.activeIdx = 0
	} else if s.activeIdx >= len(s.buffers) {
		s.activeIdx = len(s.buffers) - 1
	}
	replacement := s.buffers[s.activeIdx]
	for _, w := range s.Windows() {
		if w.Buffer == killed {
			w.Buffer = replacement
			w.Point = replacement.Point()
			w.ScrollTop = 0
			w.ScrollSubRow = 0
			w.ScrollLeft = 0
		}
	}
	s.syncWindowToActive()
	return true
}

// OpenFile loads path into a new buffer (or switches to it if already open).
func (s *Session) OpenFile(path string) (*Buffer, error) {
	absPath := path
	if path != "" {
		if abs, err := filepath.Abs(path); err == nil {
			absPath = abs
		}
	}
	for i, b := range s.buffers {
		if path != "" && (b.Path() == path || b.Path() == absPath) {
			s.SwitchBufferByIndex(i)
			return b, nil
		}
	}
	if IsImageFile(path) {
		if _, err := os.Stat(path); err != nil {
			return nil, err
		}
		var imgW, imgH int
		if IsSVGFile(absPath) {
			if cfg, err := DecodeSVGConfigFile(absPath); err == nil {
				imgW, imgH = cfg.Width, cfg.Height
			}
		} else if f, err := os.Open(absPath); err == nil {
			if cfg, _, err := image.DecodeConfig(f); err == nil {
				imgW, imgH = cfg.Width, cfg.Height
			}
			f.Close()
		}
		buf := NewImageBuffer(filepath.Base(absPath), absPath, imgW, imgH)
		s.AddBuffer(buf)
		return buf, nil
	}
	if IsVideoFile(path) {
		if _, err := os.Stat(path); err != nil {
			return nil, err
		}
		buf := NewVideoBuffer(filepath.Base(absPath), absPath)
		s.AddBuffer(buf)
		return buf, nil
	}
	buf, err := LoadFile(path)
	if err != nil {
		return nil, err
	}
	s.AddBuffer(buf)
	return buf, nil
}

// Images returns the image placements collected during the most recent Render().
func (s *Session) Images() []ImagePlacement {
	if s == nil {
		return nil
	}
	return s.images
}

// Videos returns the video placements collected during the most recent Render().
func (s *Session) Videos() []VideoPlacement {
	if s == nil {
		return nil
	}
	return s.videos
}

// SetVideoBackend attaches a VideoBackend to the session.
func (s *Session) SetVideoBackend(b VideoBackend) {
	if s == nil {
		return
	}
	s.videoBackend = b
}

// OpenVideo opens path on the attached VideoBackend, if any.
func (s *Session) OpenVideo(path string) error {
	if s == nil || s.videoBackend == nil {
		return nil
	}
	return s.videoBackend.Open(path)
}

// CloseVideo closes playback on the attached VideoBackend, if any.
func (s *Session) CloseVideo() {
	if s == nil || s.videoBackend == nil {
		return
	}
	s.videoBackend.Close()
}

// VideoTogglePause toggles pause/play on the attached VideoBackend and returns the new paused state.
func (s *Session) VideoTogglePause() bool {
	if s == nil || s.videoBackend == nil {
		return false
	}
	return s.videoBackend.TogglePause()
}

// VideoSeek seeks by deltaSec seconds on the attached VideoBackend, if any.
func (s *Session) VideoSeek(deltaSec float64) {
	if s == nil || s.videoBackend == nil {
		return
	}
	s.videoBackend.Seek(deltaSec)
}

// VideoSetVolume sets the playback volume on the attached VideoBackend, if any.
func (s *Session) VideoSetVolume(vol float64) {
	if s == nil || s.videoBackend == nil {
		return
	}
	s.videoBackend.SetVolume(vol)
}

// VideoSetSpeed sets the playback speed on the attached VideoBackend, if any.
func (s *Session) VideoSetSpeed(speed float64) {
	if s == nil || s.videoBackend == nil {
		return
	}
	s.videoBackend.SetSpeed(speed)
}

// VideoState returns the current VideoState from the attached VideoBackend, or zero-value if nil.
func (s *Session) VideoState() VideoState {
	if s == nil || s.videoBackend == nil {
		return VideoState{}
	}
	return s.videoBackend.State()
}

// ZoomImage multiplies the active image buffer's zoom by factor and returns the new zoom.
// Returns 0 if the active buffer is not an image buffer.
func (s *Session) ZoomImage(factor float64) float64 {
	if s == nil {
		return 0
	}
	buf := s.ActiveBuffer()
	if buf == nil || buf.ImageView == nil {
		return 0
	}
	if buf.ImageView.Zoom <= 0 {
		buf.ImageView.Zoom = 1.0
	}
	if factor > 0 {
		z := buf.ImageView.Zoom * factor
		if z < 0.05 {
			z = 0.05
		} else if z > 64.0 {
			z = 64.0
		}
		buf.ImageView.Zoom = z
	}
	return buf.ImageView.Zoom
}

// PanImage shifts the active image buffer's pan offset by (dx, dy) cell units.
func (s *Session) PanImage(dx, dy float64) {
	if s == nil {
		return
	}
	buf := s.ActiveBuffer()
	if buf == nil || buf.ImageView == nil {
		return
	}
	buf.ImageView.PanX += dx
	buf.ImageView.PanY += dy
}

// ResetImage resets the active image buffer's zoom to 1.0 and pan to (0, 0).
func (s *Session) ResetImage() {
	if s == nil {
		return
	}
	buf := s.ActiveBuffer()
	if buf == nil || buf.ImageView == nil {
		return
	}
	buf.ImageView.Zoom = 1.0
	buf.ImageView.PanX = 0
	buf.ImageView.PanY = 0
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
// SetMessage displays msg in the echo area and appends non-empty messages to *Messages*.
func (s *Session) SetMessage(msg string) {
	s.message = msg
	s.appendMessageLog(msg)
}

func (s *Session) appendMessageLog(msg string) {
	clean := strings.TrimRight(msg, "\r\n")
	if clean == "" {
		return
	}
	// Skip transient incomplete key-prefix prompts such as "C-x-" or "C-c-".
	if strings.HasSuffix(clean, "-") && len(clean) <= 16 {
		return
	}
	const maxMessageLogLines = 1000
	for _, line := range strings.Split(clean, "\n") {
		if line == "" {
			continue
		}
		s.messageLog = append(s.messageLog, line)
	}
	if len(s.messageLog) > maxMessageLogLines {
		s.messageLog = append([]string(nil), s.messageLog[len(s.messageLog)-maxMessageLogLines:]...)
	}
	if b := s.FindBuffer("*Messages*"); b != nil {
		s.syncMessagesBuffer(b, false)
	}
}

func (s *Session) messagesText() string {
	if len(s.messageLog) == 0 {
		return ""
	}
	return strings.Join(s.messageLog, "\n") + "\n"
}

func messagesEndPoint(b *Buffer) int {
	if b == nil || b.Len() == 0 {
		return 0
	}
	lc := b.LineCount()
	if lc >= 2 && b.Line(lc-1) == "" {
		start, _ := b.LineBounds(lc - 2)
		return start
	}
	start, _ := b.LineBounds(lc - 1)
	return start
}

func (s *Session) syncMessagesBuffer(b *Buffer, moveToEnd bool) {
	if b == nil {
		return
	}
	oldText := b.Text()
	oldLen := len(oldText)
	oldPt := b.Point()
	oldMark, oldMarkActive := b.Mark()
	activeWin := s.ActiveWindow()

	type winSnapshot struct {
		win     *Window
		point   int
		top     int
		subRow  int
		left    int
		isFloat bool
	}
	var snaps []winSnapshot
	for _, w := range s.Windows() {
		if w != nil && w.Buffer == b {
			pt := w.Point
			if w == activeWin {
				pt = oldPt
			}
			snaps = append(snaps, winSnapshot{win: w, point: pt, top: w.ScrollTop, subRow: w.ScrollSubRow, left: w.ScrollLeft})
		}
	}
	if s.floatWin != nil && s.floatWin.Buffer == b {
		pt := s.floatWin.Point
		if s.floatWin == activeWin {
			pt = oldPt
		}
		snaps = append(snaps, winSnapshot{win: s.floatWin, point: pt, top: s.floatWin.ScrollTop, subRow: s.floatWin.ScrollSubRow, left: s.floatWin.ScrollLeft, isFloat: true})
	}

	newText := s.messagesText()
	trimBytes := 0
	prefixMatch := strings.HasPrefix(newText, oldText)
	if newText != oldText {
		wasRO := b.ReadOnly()
		b.SetReadOnly(false)
		if prefixMatch {
			b.Insert(oldLen, newText[oldLen:])
		} else {
			for off := 0; off < oldLen; {
				nl := strings.IndexByte(oldText[off:], '\n')
				if nl < 0 {
					break
				}
				nextOff := off + nl + 1
				if strings.HasPrefix(newText, oldText[nextOff:]) {
					trimBytes = nextOff
					break
				}
				off = nextOff
			}
			if trimBytes > 0 {
				b.Delete(0, trimBytes)
				rem := b.Len()
				if rem < len(newText) {
					b.Insert(rem, newText[rem:])
				}
			} else {
				b.Delete(0, oldLen)
				if newText != "" {
					b.Insert(0, newText)
				}
			}
		}
		b.MarkSaved()
		b.SetReadOnly(wasRO)
	}

	shiftPos := func(pos int) int {
		if trimBytes > 0 {
			pos -= trimBytes
		}
		if pos < 0 {
			return 0
		}
		if pos > b.Len() {
			return b.Len()
		}
		return pos
	}

	endPt := messagesEndPoint(b)
	activeShowingB := activeWin != nil && activeWin.Buffer == b
	maxLine := max(0, b.LineCount()-1)

	if moveToEnd {
		b.ClearMark()
		b.SetPoint(endPt)
	} else if activeShowingB {
		// Never yank cursor, selection mark, or scroll while user is actively viewing/copying *Messages*.
		b.SetPoint(shiftPos(oldPt))
		if oldMarkActive {
			b.SetMark(shiftPos(oldMark))
		} else {
			b.ClearMark()
		}
	} else {
		if !oldMarkActive && oldPt >= oldLen {
			b.SetPoint(endPt)
		} else {
			b.SetPoint(shiftPos(oldPt))
		}
		if oldMarkActive {
			b.SetMark(shiftPos(oldMark))
		} else {
			b.ClearMark()
		}
	}

	for _, snap := range snaps {
		w := snap.win
		isAct := w == activeWin
		if moveToEnd && isAct {
			w.Point = endPt
			w.ScrollSubRow = 0
			w.EnsureCursorVisible(s.ShowModeLine && !snap.isFloat, s.PagerMode && !snap.isFloat)
			s.frame.ScrollLine = w.ScrollTop
			s.frame.ScrollCol = w.ScrollLeft
			continue
		}
		if !moveToEnd && isAct {
			w.Point = b.Point()
			top := snap.top
			if top < 0 {
				top = 0
			}
			if top > maxLine {
				top = maxLine
			}
			w.ScrollTop = top
			w.ScrollSubRow = snap.subRow
			w.ScrollLeft = snap.left
			s.frame.ScrollLine = w.ScrollTop
			s.frame.ScrollCol = w.ScrollLeft
			continue
		}
		if !isAct && !oldMarkActive && snap.point >= oldLen {
			w.Point = endPt
			w.ScrollSubRow = 0
			w.EnsureCursorVisible(s.ShowModeLine && !snap.isFloat, s.PagerMode && !snap.isFloat)
			continue
		}
		w.Point = shiftPos(snap.point)
		top := snap.top
		if top > maxLine {
			top = maxLine
		}
		w.ScrollTop = top
		w.ScrollSubRow = snap.subRow
		w.ScrollLeft = snap.left
	}
}

// Messages returns a copy of the logged echo-area messages.
func (s *Session) Messages() []string {
	out := make([]string, len(s.messageLog))
	copy(out, s.messageLog)
	return out
}

// OpenMessagesBuffer refreshes and switches to the read-only *Messages* buffer.
func (s *Session) OpenMessagesBuffer() *Buffer {
	if b := s.FindBuffer("*Messages*"); b != nil {
		b.SetReadOnly(true)
		s.syncMessagesBuffer(b, true)
		s.SwitchBuffer("*Messages*")
		return b
	}
	b := NewBuffer("*Messages*", s.messagesText())
	b.SetReadOnly(true)
	b.MarkSaved()
	b.SetPoint(messagesEndPoint(b))
	s.AddBuffer(b)
	if w := s.ActiveWindow(); w != nil && w.Buffer == b {
		w.Point = b.Point()
		w.ScrollSubRow = 0
		w.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
		s.frame.ScrollLine = w.ScrollTop
		s.frame.ScrollCol = w.ScrollLeft
	}
	return b
}

// StatusText returns the optional custom status-line text.
func (s *Session) StatusText() string { return s.statusText }

// SetStatusText sets a custom status-line override (empty uses the default mode line).
func (s *Session) SetStatusText(text string) { s.statusText = text }

// ModeName returns the mode label shown in the mode line.
func (s *Session) ModeName() string {
	if b := s.ActiveBuffer(); b != nil && b.ModeName() != "" {
		return b.ModeName()
	}
	if s.modeName != "" {
		return s.modeName
	}
	return "Text"
}

// SetModeName updates the mode label shown in the mode line.
func (s *Session) SetModeName(name string) {
	if b := s.ActiveBuffer(); b != nil {
		b.SetModeName(name)
		return
	}
	s.modeName = name
}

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

// SetRunning updates whether the interactive session loop should keep running.
func (s *Session) SetRunning(v bool) { s.running = v }

// Quit marks the session to exit its Run loop.
func (s *Session) Quit() {
	s.running = false
	s.CloseVideo()
}

// KillRing returns the last killed text (e.g. from KillLine).
func (s *Session) KillRing() string { return s.killRing }

// Resize updates Frame, Screen, and window split-tree layout dimensions.
func (s *Session) Resize(width, height int) {
	if width <= 0 || height <= 0 {
		return
	}
	s.frame.Width = width
	s.frame.Height = height
	s.screen.Resize(width, height)
	s.layoutWindows()
	s.syncActiveToWindow()
	for _, w := range s.Windows() {
		w.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
	}
	if s.floatWin != nil {
		s.floatWin.EnsureCursorVisible(false, false)
	}
	if w := s.ActiveWindow(); w != nil {
		s.frame.ScrollLine = w.ScrollTop
		s.frame.ScrollCol = w.ScrollLeft
	}
}

// FormatStatusLine builds the left and right segments of the active window's mode line.
func (s *Session) FormatStatusLine() (left, right string) {
	return s.FormatWindowStatusLine(s.ActiveWindow())
}

// Render updates the back buffer of Screen across all split windows without writing ANSI output.
func (s *Session) Render() {
	w, h := s.frame.Width, s.frame.Height
	if w <= 0 || h <= 0 {
		return
	}
	sw, sh := s.screen.Size()
	if sw != w || sh != h {
		s.screen.Resize(w, h)
	}

	s.syncDisplayFlags()
	s.syncActiveToWindow()
	s.layoutWindows()
	s.images = s.images[:0]
	s.videos = s.videos[:0]

	theme := s.frame.Theme
	baseBG := theme.BG
	if s.PagerMode {
		baseBG = TransparentColor
	}
	s.screen.Clear(theme.FG, baseBG)

	cw, ch := s.CellPixelSize()
	cfg := renderConfig{
		theme:             theme,
		pagerMode:         s.PagerMode,
		showModeLine:      s.ShowModeLine,
		maxHLBytes:        s.frame.MaxHighlightLineBytes,
		highlight:         s.HighlightLine,
		highlightBuf:      s.HighlightBufferLine,
		parenSpans:        s.parenSpans,
		searchSpans:       s.searchSpans,
		overlayByLine:     indexOverlays(s.overlays),
		images:            &s.images,
		videos:            &s.videos,
		cellPixelW:        cw,
		cellPixelH:        ch,
		mathRevealAtPoint: s.MathRevealAtPoint,
	}

	activeWin := s.ActiveWindow()
	var cursorX, cursorY int
	var cursorVis bool

	for _, win := range s.Windows() {
		isActive := (s.floatWin == nil && win == activeWin)
		if isActive {
			win.EnsureCursorVisible(s.ShowModeLine, s.PagerMode)
			s.frame.ScrollLine = win.ScrollTop
			s.frame.ScrollCol = win.ScrollLeft
		} else if win.Buffer != nil {
			win.Point = clampOffset(win.Point, win.Buffer.Len())
			if win.ScrollTop >= win.Buffer.LineCount() {
				win.ScrollTop = max(0, win.Buffer.LineCount()-1)
			}
		}
		left, right := s.FormatWindowStatusLine(win)
		cx, cy, cvis := renderWindowPane(s.screen, win, isActive, left, right, &cfg)
		if isActive {
			cursorX, cursorY, cursorVis = cx, cy, cvis
		}
	}

	// Draw vertical '│' dividers between side-by-side windows.
	for _, div := range s.dividers {
		for row := div.Y; row < div.Y+div.Height; row++ {
			s.screen.SetCell(div.X, row, Cell{
				Rune: '│',
				FG:   theme.Comment,
				BG:   baseBG,
			})
		}
	}

	// Draw PagerMode bottom-right SCROLL MODE badge.
	echoRows := s.echoAreaRows()
	showMB := echoRows > 0
	if s.PagerMode {
		drawPagerBadge(s.screen, w, h, showMB, theme)
	}

	// Draw active centered/floating buffer window (e.g. popup *eshell*) above tiled panes.
	if s.floatWin != nil && s.floatWinSpec != nil {
		s.layoutFloatWindow()
		if s.floatWin.Buffer != nil {
			s.floatWin.Point = clampOffset(s.floatWin.Buffer.Point(), s.floatWin.Buffer.Len())
		}
		s.floatWin.EnsureCursorVisible(false, false)
		s.frame.ScrollLine = s.floatWin.ScrollTop
		s.frame.ScrollCol = s.floatWin.ScrollLeft
		RenderFloat(s.screen, theme, s.floatWinSpec)
		floatBG := theme.Chrome
		if !floatBG.Set && !floatBG.Transparent {
			floatBG = theme.BG
		}
		floatCfg := cfg
		floatCfg.showModeLine = false
		floatCfg.pagerMode = false
		floatCfg.bgOverride = floatBG
		cx, cy, cvis := renderWindowPane(s.screen, s.floatWin, true, "", "", &floatCfg)
		cursorX, cursorY, cursorVis = cx, cy, cvis
	}

	s.lastRenderedCursorX = cursorX
	s.lastRenderedCursorY = cursorY
	s.lastRenderedCursorVis = cursorVis

	// Draw floating window / which-key overlay when active.
	if s.Float != nil {
		fw := s.Float
		if fw.Anchor == FloatAnchorCursor && fw.AutoCursor && cursorVis {
			cp := *fw
			cp.Row = cursorY
			cp.Col = cursorX
			fw = &cp
		}
		RenderFloat(s.screen, theme, fw)
		if fw.ImagePath != "" {
			innerX, innerY, innerW, innerH := ComputeFloatInnerRect(w, h, fw)
			if innerW > 0 && innerH > 0 {
				s.images = append(s.images, ImagePlacement{
					Path:     fw.ImagePath,
					CellX:    innerX,
					CellY:    innerY,
					CellW:    innerW,
					CellH:    innerH,
					Zoom:     fw.ImageZoom,
					ClipX:    innerX,
					ClipY:    innerY,
					ClipW:    innerW,
					ClipH:    innerH,
					IsInline: false,
				})
			}
		}
		if fw.VideoPath != "" {
			innerX, innerY, innerW, innerH := ComputeFloatInnerRect(w, h, fw)
			if innerW > 0 && innerH > 0 {
				s.videos = append(s.videos, VideoPlacement{
					Path:    fw.VideoPath,
					CellX:   innerX,
					CellY:   innerY,
					CellW:   innerW,
					CellH:   innerH,
					ClipX:   innerX,
					ClipY:   innerY,
					ClipW:   innerW,
					ClipH:   innerH,
					IsFloat: true,
				})
			}
		}
	} else if len(s.WhichKeyHints) > 0 {
		RenderKeyHintsFloat(s.screen, theme, s.WhichKeyPrefix, s.WhichKeyHints)
	}

	// Draw minibuffer popup & echo area when visible.
	if showMB {
		renderMinibufferPopup(s.screen, w, h, echoRows, &s.minibuffer, theme)
		if renderMinibufferArea(s.screen, h-echoRows, echoRows, w, s.message, &s.minibuffer, theme, baseBG) {
			return
		}
	}

	if cursorVis {
		s.screen.SetCursor(cursorX, cursorY, true)
	} else if activeWin != nil {
		s.screen.SetCursor(activeWin.X+activeWin.GutterWidth(s.PagerMode), activeWin.Y, false)
	}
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

func (s *Session) notifyClipboard(text string) {
	if text == "" {
		return
	}
	s.killRing = text
	if s.OnClipboard != nil {
		s.OnClipboard(text)
	}
}

func (s *Session) syncViewportAfterDispatch() {
	s.syncActiveToWindow()
	if w := s.ActiveWindow(); w != nil {
		w.EnsureCursorVisible(s.ShowModeLine && w != s.floatWin, s.PagerMode && w != s.floatWin)
		s.frame.ScrollLine = w.ScrollTop
		s.frame.ScrollCol = w.ScrollLeft
	}
}

// HandleKey dispatches one KeyEvent through OnMouse/OnKey first, falling back to built-in
// mouse, minibuffer, or Emacs-style buffer/window commands.
func (s *Session) HandleKey(ev KeyEvent) bool {
	if ev.Mouse != nil {
		if s.OnMouse != nil && s.OnMouse(*ev.Mouse) {
			s.syncViewportAfterDispatch()
			return true
		}
		return s.handleMouse(*ev.Mouse)
	}
	if ev.Key == "PASTE" {
		var handled bool
		if s.OnPaste != nil {
			handled = s.OnPaste(ev.Paste)
		} else {
			handled = s.handlePaste(ev.Paste)
		}
		s.syncViewportAfterDispatch()
		return handled
	}
	if s.OnKey != nil && s.OnKey(ev.Key) {
		s.syncViewportAfterDispatch()
		return true
	}
	if s.minibuffer.Active {
		return s.handleMinibufferKey(ev)
	}
	handled := s.handleBufferKey(ev)
	s.syncViewportAfterDispatch()
	return handled
}

func (s *Session) handleMouse(me MouseEvent) bool {
	w := s.WindowAt(me.Col, me.Row)
	if w == nil && me.Drag && s.mouseDragWin != nil {
		w = s.mouseDragWin
	}
	if w == nil || w.Buffer == nil {
		if me.Release {
			s.mouseDragging = false
			s.mouseDragWin = nil
		}
		return false
	}

	if me.WheelUp || me.WheelDown {
		const scrollLines = 3
		delta := scrollLines
		if me.WheelUp {
			delta = -scrollLines
		}
		buf := w.Buffer
		maxLine := max(0, buf.LineCount()-1)
		newTop := w.ScrollTop + delta
		if newTop < 0 {
			newTop = 0
		}
		if newTop > maxLine {
			newTop = maxLine
		}
		if buf.hasMathOverlays() {
			ctx := w.mathCtx(w == s.ActiveWindow())
			if st := buf.lineMathStateFor(newTop, ctx); st.absorbed {
				if delta > 0 {
					for newTop < maxLine && buf.lineMathStateFor(newTop, ctx).absorbed {
						newTop++
					}
				} else {
					newTop = st.blockStartLine
				}
			}
		}
		w.ScrollTop = newTop
		w.ScrollSubRow = 0

		// Keep cursor inside the scrolled viewport so EnsureCursorVisible doesn't snap back.
		hasML := s.windowHasModeLine(w)
		vh := w.ViewportHeight(hasML)
		if vh < 1 {
			vh = 1
		}
		pt := w.Point
		if w == s.ActiveWindow() {
			pt = buf.Point()
		}
		curLine, curCol := buf.OffsetToLineCol(pt)
		if curLine < w.ScrollTop {
			curLine = w.ScrollTop
		} else if curLine >= w.ScrollTop+vh {
			curLine = min(maxLine, w.ScrollTop+vh-1)
		}
		newPt := buf.LineColToOffset(curLine, curCol)
		w.Point = newPt
		if w == s.ActiveWindow() {
			buf.SetPoint(newPt)
			s.frame.ScrollLine = w.ScrollTop
		}
		return true
	}

	if me.Press && me.Button == 0 {
		s.SetActiveWindow(w)
		showML := s.ShowModeLine && w != s.floatWin
		pager := s.PagerMode && w != s.floatWin
		if off, ok := w.PosToOffset(me.Col, me.Row, showML, pager); ok {
			w.Buffer.ClearMark()
			w.Buffer.SetPoint(off)
			w.Point = off
			s.mouseDragging = true
			s.mouseDragAnchor = off
			s.mouseDragWin = w
		}
		return true
	}

	if me.Drag && me.Button == 0 {
		if s.mouseDragWin != nil {
			w = s.mouseDragWin
		}
		s.SetActiveWindow(w)
		showML := s.ShowModeLine && w != s.floatWin
		pager := s.PagerMode && w != s.floatWin
		if off, ok := w.PosToOffset(me.Col, me.Row, showML, pager); ok {
			if !w.Buffer.MarkActive() {
				anchor := s.mouseDragAnchor
				if !s.mouseDragging {
					anchor = w.Buffer.Point()
					s.mouseDragAnchor = anchor
					s.mouseDragging = true
					s.mouseDragWin = w
				}
				w.Buffer.SetMark(anchor)
			}
			w.Buffer.SetPoint(off)
			w.Point = off
		}
		return true
	}

	if me.Release {
		if s.mouseDragging && s.mouseDragWin != nil && s.mouseDragWin.Buffer != nil {
			if text := s.mouseDragWin.Buffer.RegionText(); text != "" {
				s.notifyClipboard(text)
			}
		}
		s.mouseDragging = false
		s.mouseDragWin = nil
		return true
	}

	return false
}

func (s *Session) handlePaste(text string) bool {
	text = NormalizeClipboardText(text)
	if text == "" {
		return false
	}
	if s.minibuffer.Active {
		handled := false
		for _, r := range text {
			if r == '\n' {
				continue
			}
			if r == '\t' {
				r = ' '
			}
			if s.handleMinibufferKey(KeyEvent{Key: string(r), Rune: r}) {
				handled = true
			}
		}
		return handled
	}
	buf := s.ActiveBuffer()
	if buf == nil {
		return false
	}
	if buf.ReadOnly() {
		s.SetMessage("Buffer is read-only")
		return true
	}
	buf.BreakUndoBoundary()
	buf.Insert(buf.Point(), text)
	buf.BreakUndoBoundary()
	return true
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
	if s.prefixKey != "" {
		prefix := s.prefixKey
		s.prefixKey = ""
		if ev.Key == "C-g" {
			s.SetMessage("Quit")
			return true
		}
		switch prefix {
		case "C-x":
			switch ev.Key {
			case "0":
				if !s.DeleteWindow() {
					s.SetMessage("Attempt to delete sole ordinary window")
				}
				return true
			case "1":
				s.DeleteOtherWindows()
				return true
			case "2":
				s.SplitWindowBelow()
				return true
			case "3":
				s.SplitWindowRight()
				return true
			case "o", "n":
				s.OtherWindow(1)
				return true
			case "p":
				s.OtherWindow(-1)
				return true
			case "/":
				s.SwapWindows()
				return true
			}
		case "C-c":
			switch ev.Key {
			case "m":
				s.SetShowModeLine(!s.ShowModeLine)
				return true
			case "l":
				s.SetShowLineNumbers(!s.ShowLineNumbers)
				return true
			case "t":
				s.SetTruncateLines(!s.TruncateLines)
				return true
			}
		}
		return false
	}

	buf := s.ActiveBuffer()
	if buf == nil {
		return false
	}
	switch ev.Key {
	case "C-x":
		s.prefixKey = "C-x"
		return true
	case "C-c":
		s.prefixKey = "C-c"
		return true
	case "C-f", "RIGHT":
		buf.MoveChar(1)
		return true
	case "C-b", "LEFT":
		buf.MoveChar(-1)
		return true
	case "M-f", "C-RIGHT", "M-RIGHT":
		buf.ForwardWord()
		return true
	case "M-b", "C-LEFT", "M-LEFT":
		buf.BackwardWord()
		return true
	case "C-n", "DOWN":
		s.MoveLine(1)
		return true
	case "C-p", "UP":
		s.MoveLine(-1)
		return true
	case "C-a", "HOME":
		buf.LineStart()
		return true
	case "C-e", "END":
		buf.LineEnd()
		return true
	case "M-m":
		buf.BackToIndentation()
		return true
	case "M-<", "C-HOME":
		buf.BufferStart()
		return true
	case "M->", "C-END":
		buf.BufferEnd()
		return true
	case "PGDN", "C-v":
		vh := s.activeViewportHeight()
		buf.MoveLine(vh)
		return true
	case "PGUP", "M-v":
		vh := s.activeViewportHeight()
		buf.MoveLine(-vh)
		return true
	case "C-k":
		if killed := buf.KillLine(); killed != "" {
			s.notifyClipboard(killed)
		}
		return true
	case "M-d":
		if killed := buf.KillWord(); killed != "" {
			s.notifyClipboard(killed)
		}
		return true
	case "M-DEL", "M-BACKSPACE", "C-DEL", "C-BACKSPACE":
		if killed := buf.BackwardKillWord(); killed != "" {
			s.notifyClipboard(killed)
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
			buf.InsertChar(ev.Rune)
			return true
		}
	}
	return false
}

func (s *Session) activeViewportHeight() int {
	if w := s.ActiveWindow(); w != nil {
		if vh := w.ViewportHeight(s.ShowModeLine && !s.PagerMode); vh > 0 {
			return vh
		}
	}
	vh := s.frame.ViewportHeight()
	if vh < 1 {
		return 1
	}
	return vh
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

	if err := tty.EnableBracketedPaste(); err != nil {
		return err
	}
	defer tty.DisableBracketedPaste()

	if s.MouseMode > MouseModeOff {
		if err := tty.EnableMouse(s.MouseMode); err != nil {
			return err
		}
		defer tty.DisableMouse()
	}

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

	s.eventMu.Lock()
	if s.eventNotify == nil {
		s.eventNotify = make(chan struct{}, 1)
	}
	eventNotify := s.eventNotify
	s.eventMu.Unlock()

	s.DrainEvents()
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
		case <-eventNotify:
			if s.DrainEvents() > 0 && s.running {
				if _, err := s.RenderTo(tty); err != nil {
					return err
				}
			}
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
