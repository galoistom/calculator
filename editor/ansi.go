package editor

// ansi16Palette maps standard (0-7) and bright (8-15) ANSI colors to
// Dracula-harmonized 24-bit RGB values.
var ansi16Palette = [16]Color{
	DraculaTheme.Chrome,   // 0: Black (#21222c)
	DraculaTheme.Red,      // 1: Red (#ff5555)
	DraculaTheme.Green,    // 2: Green (#50fa7b)
	DraculaTheme.Yellow,   // 3: Yellow (#f1fa8c)
	DraculaTheme.Purple,   // 4: Blue (#bd93f9)
	DraculaTheme.Pink,     // 5: Magenta (#ff79c6)
	DraculaTheme.Cyan,     // 6: Cyan (#8be9fd)
	DraculaTheme.FG,       // 7: White (#f8f8f2)
	DraculaTheme.Comment,  // 8: Bright Black (#6272a4)
	RGB(0xff, 0x6e, 0x6e), // 9: Bright Red
	RGB(0x69, 0xff, 0x94), // 10: Bright Green
	RGB(0xff, 0xff, 0xa5), // 11: Bright Yellow
	RGB(0xd6, 0xac, 0xff), // 12: Bright Blue
	RGB(0xff, 0x92, 0xdf), // 13: Bright Magenta
	RGB(0xa4, 0xff, 0xff), // 14: Bright Cyan
	RGB(0xff, 0xff, 0xff), // 15: Bright White
}

var ansiCubeLevels = [6]uint8{0, 95, 135, 175, 215, 255}

// ANSI256Color maps an xterm 256-color palette index [0, 255] to a 24-bit Color.
// Indices 0-15 use the Dracula-harmonized ANSI 16 palette, 16-231 use the 6x6x6
// xterm color cube, and 232-255 use the 24-step grayscale ramp. Out-of-range
// indices return DefaultColor.
func ANSI256Color(index int) Color {
	if index < 0 || index > 255 {
		return DefaultColor
	}
	if index < 16 {
		return ansi16Palette[index]
	}
	if index < 232 {
		c := index - 16
		r := c / 36
		g := (c / 6) % 6
		b := c % 6
		return RGB(ansiCubeLevels[r], ansiCubeLevels[g], ansiCubeLevels[b])
	}
	v := uint8(8 + (index-232)*10)
	return RGB(v, v, v)
}

// ANSIStreamParser incrementally decodes streaming ANSI byte chunks into plain
// UTF-8 text and per-line SGR style Spans while buffering incomplete escape
// sequences and preserving active SGR attributes across chunk boundaries.
type ANSIStreamParser struct {
	pending []byte
	curFG   Color
	curBG   Color
	curAttr Attr
}

// NewANSIStreamParser returns a ready-to-use streaming ANSI decoder.
func NewANSIStreamParser() *ANSIStreamParser {
	return &ANSIStreamParser{}
}

// Reset clears any buffered partial escape sequence and active SGR state.
func (p *ANSIStreamParser) Reset() {
	p.pending = p.pending[:0]
	p.curFG = DefaultColor
	p.curBG = DefaultColor
	p.curAttr = AttrNone
}

// Feed decodes the next chunk of raw terminal bytes. Incomplete escape
// sequences at the tail of chunk are retained until the next Feed or Flush.
func (p *ANSIStreamParser) Feed(raw []byte) (plain string, lineStyles [][]Span) {
	return p.feed(raw, false)
}

// Flush finishes decoding any trailing incomplete escape bytes retained from
// prior Feed calls and resets active SGR state.
func (p *ANSIStreamParser) Flush() (plain string, lineStyles [][]Span) {
	return p.feed(nil, true)
}

func ansiEscapeReady(raw []byte, i int) bool {
	n := len(raw)
	if i+1 >= n {
		return false
	}
	switch raw[i+1] {
	case '[':
		j := i + 2
		for j < n && raw[j] >= 0x30 && raw[j] <= 0x3f {
			j++
		}
		for j < n && raw[j] >= 0x20 && raw[j] <= 0x2f {
			j++
		}
		if j < n && raw[j] >= 0x40 && raw[j] <= 0x7e {
			return true
		}
		return n-i > 512
	case ']', 'P', '_', '^', 'X':
		for j := i + 2; j < n; j++ {
			if raw[j] == 0x07 {
				return true
			}
			if raw[j] == 0x1b && j+1 < n && raw[j+1] == '\\' {
				return true
			}
		}
		return n-i > 4096
	case '(', ')', '*', '+', '-', '.', '/':
		return i+2 < n
	default:
		return true
	}
}

func (p *ANSIStreamParser) feed(raw []byte, flush bool) (plain string, lineStyles [][]Span) {
	var data []byte
	if len(p.pending) > 0 {
		data = make([]byte, len(p.pending)+len(raw))
		copy(data, p.pending)
		copy(data[len(p.pending):], raw)
		p.pending = p.pending[:0]
	} else {
		data = raw
	}

	if len(data) == 0 {
		return "", [][]Span{nil}
	}

	out := make([]byte, 0, len(data))
	lineStyles = make([][]Span, 0, 64)
	spanArena := make([]Span, 0, 256)

	lineStartOut := 0
	lineSpanStart := 0

	appendRun := func(chunk []byte) {
		if len(chunk) == 0 {
			return
		}
		if p.curFG.Set || p.curBG.Set || p.curAttr != AttrNone {
			start := len(out) - lineStartOut
			end := start + len(chunk)
			if len(spanArena) > lineSpanStart {
				prev := &spanArena[len(spanArena)-1]
				if prev.End == start && prev.FG == p.curFG && prev.BG == p.curBG && prev.Attr == p.curAttr {
					prev.End = end
				} else {
					spanArena = append(spanArena, Span{
						Start: start,
						End:   end,
						FG:    p.curFG,
						BG:    p.curBG,
						Attr:  p.curAttr,
					})
				}
			} else {
				spanArena = append(spanArena, Span{
					Start: start,
					End:   end,
					FG:    p.curFG,
					BG:    p.curBG,
					Attr:  p.curAttr,
				})
			}
		}
		out = append(out, chunk...)
	}

	i := 0
	n := len(data)
	for i < n {
		// Fast-scan plain bytes until ESC, '\n', or '\r'.
		runStart := i
		for i < n {
			b := data[i]
			if b == 0x1b || b == '\n' || b == '\r' {
				break
			}
			i++
		}
		if i > runStart {
			appendRun(data[runStart:i])
		}
		if i >= n {
			break
		}

		switch data[i] {
		case '\r':
			// Strip standalone '\r' and the '\r' in "\r\n".
			i++
		case '\n':
			if len(spanArena) > lineSpanStart {
				end := len(spanArena)
				lineStyles = append(lineStyles, spanArena[lineSpanStart:end:end])
				lineSpanStart = end
			} else {
				lineStyles = append(lineStyles, nil)
			}
			p.curFG = DefaultColor
			p.curBG = DefaultColor
			p.curAttr = AttrNone
			out = append(out, '\n')
			lineStartOut = len(out)
			i++
		case 0x1b:
			if !flush && !ansiEscapeReady(data, i) {
				p.pending = append(p.pending[:0], data[i:]...)
				i = n
				continue
			}
			if spaces, nextIdx, ok := ansiCursorForwardCount(data, i); ok {
				for k := 0; k < spaces; k++ {
					appendRun([]byte{' '})
				}
				i = nextIdx
				continue
			}
			i = ansiConsumeEscape(data, i, &p.curFG, &p.curBG, &p.curAttr)
		}
	}

	if flush {
		p.curFG = DefaultColor
		p.curBG = DefaultColor
		p.curAttr = AttrNone
	}

	if len(spanArena) > lineSpanStart {
		end := len(spanArena)
		lineStyles = append(lineStyles, spanArena[lineSpanStart:end:end])
	} else {
		lineStyles = append(lineStyles, nil)
	}
	return string(out), lineStyles
}

// ParseANSI strips ANSI escape sequences and carriage returns from raw scrollback
// bytes and extracts per-line SGR style Spans relative to each line in plain.
//
// Supported escape handling:
//   - CSI SGR (ESC [ ... m): reset (0/empty), bold (1), dim (2), italic (3),
//     underline (4), reverse (7), normal intensity (22), not italic (23),
//     not underline (24), not reverse (27), standard 8 fg/bg (30-37, 40-47),
//     bright 8 fg/bg (90-97, 100-107), default fg/bg (39, 49), 256-color
//     (38;5;N / 48;5;N), 24-bit TrueColor (38;2;R;G;B / 48;2;R;G;B), and
//     colon-delimited SGR subparameters (e.g. 38:2::R:G:B, 4:3, 58:...).
//   - Non-SGR CSI sequences, OSC sequences (BEL or ST terminated), DCS/APC/PM/SOS
//     strings, charset designations, and standalone '\r' (treating "\r\n" as "\n")
//     are stripped cleanly.
//   - SGR attributes are reset on every '\n' so EOL padding never bleeds styles.
//   - Emitted spans per line are sorted, merged, and non-overlapping.
func ParseANSI(raw []byte) (plain string, lineStyles [][]Span) {
	var p ANSIStreamParser
	return p.feed(raw, true)
}

// ansiCursorForwardCount recognizes CSI [n] C (CUF cursor forward) so tools
// that align columns with ESC[nC (such as fastfetch padding) emit spaces instead of collapsing columns.
func ansiCursorForwardCount(raw []byte, i int) (count int, next int, ok bool) {
	n := len(raw)
	if i+2 >= n || raw[i] != 0x1b || raw[i+1] != '[' {
		return 0, i, false
	}
	j := i + 2
	val := 0
	hasDigit := false
	for j < n && raw[j] >= '0' && raw[j] <= '9' {
		hasDigit = true
		if val < 1000 {
			val = val*10 + int(raw[j]-'0')
		}
		j++
	}
	if j >= n || raw[j] != 'C' {
		return 0, i, false
	}
	if !hasDigit || val <= 0 {
		val = 1
	}
	if val > 160 {
		val = 160
	}
	return val, j + 1, true
}

// ansiConsumeEscape parses/strips an escape sequence starting at raw[i] == 0x1b
// and returns the next byte index to process.
func ansiConsumeEscape(raw []byte, i int, fg, bg *Color, attr *Attr) int {
	n := len(raw)
	if i+1 >= n {
		return n
	}

	switch raw[i+1] {
	case '[':
		// CSI: ESC [ <parameter bytes 0x30-0x3f>* <intermediate bytes 0x20-0x2f>* <final byte 0x40-0x7e>
		pStart := i + 2
		j := pStart
		sgrSafe := true
		for j < n && raw[j] >= 0x30 && raw[j] <= 0x3f {
			b := raw[j]
			if (b < '0' || b > '9') && b != ';' && b != ':' {
				sgrSafe = false
			}
			j++
		}
		pEnd := j
		hasIntermediate := false
		for j < n && raw[j] >= 0x20 && raw[j] <= 0x2f {
			hasIntermediate = true
			j++
		}
		if j < n && raw[j] >= 0x40 && raw[j] <= 0x7e {
			final := raw[j]
			j++
			if final == 'm' && sgrSafe && !hasIntermediate {
				ansiApplySGR(raw[pStart:pEnd], fg, bg, attr)
			}
			return j
		}
		return j

	case ']':
		// OSC: ESC ] ... (BEL | ESC \)
		j := i + 2
		for j < n {
			if raw[j] == 0x07 {
				return j + 1
			}
			if raw[j] == 0x1b && j+1 < n && raw[j+1] == '\\' {
				return j + 2
			}
			j++
		}
		return n

	case 'P', '_', '^', 'X':
		// DCS / APC / PM / SOS: ESC <type> ... (ESC \ | BEL)
		j := i + 2
		for j < n {
			if raw[j] == 0x07 {
				return j + 1
			}
			if raw[j] == 0x1b && j+1 < n && raw[j+1] == '\\' {
				return j + 2
			}
			j++
		}
		return n

	case '(', ')', '*', '+', '-', '.', '/':
		// Character set designation: ESC ( B, etc.
		if i+2 < n {
			return i + 3
		}
		return n

	default:
		// Standard 2-byte ESC sequence (e.g. ESC 7, ESC 8, ESC M, ESC =, ESC >).
		if raw[i+1] >= 0x20 && raw[i+1] <= 0x7e {
			return i + 2
		}
		return i + 1
	}
}

type ansiSGRToken struct {
	val      int
	hasColon bool
	raw      []byte
}

func ansiNextSGRToken(params []byte, pos int) (tok ansiSGRToken, next int, ok bool) {
	if pos > len(params) {
		return ansiSGRToken{}, pos, false
	}
	start := pos
	val := 0
	hasColon := false
	for pos < len(params) && params[pos] != ';' {
		b := params[pos]
		if b == ':' {
			hasColon = true
		} else if !hasColon && b >= '0' && b <= '9' {
			if val < 1000000 {
				val = val*10 + int(b-'0')
			}
		}
		pos++
	}
	tok = ansiSGRToken{
		val:      val,
		hasColon: hasColon,
		raw:      params[start:pos],
	}
	if pos < len(params) && params[pos] == ';' {
		next = pos + 1
	} else {
		next = len(params) + 1
	}
	return tok, next, true
}

func ansiClampByte(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func ansiApplyColonSGR(tok []byte, fg, bg *Color, attr *Attr) {
	var sub [8]int
	var hasVal [8]bool
	count := 0
	i := 0
	for count < len(sub) {
		start := i
		v := 0
		for i < len(tok) && tok[i] != ':' {
			if tok[i] >= '0' && tok[i] <= '9' && v < 1000000 {
				v = v*10 + int(tok[i]-'0')
			}
			i++
		}
		if i > start {
			sub[count] = v
			hasVal[count] = true
		}
		count++
		if i >= len(tok) {
			break
		}
		i++ // skip ':'
	}
	if count == 0 || !hasVal[0] {
		return
	}

	switch sub[0] {
	case 4:
		// Underline style (4:0 off, 4:1..4:5 on).
		if count >= 2 && hasVal[1] && sub[1] == 0 {
			*attr &^= AttrUnderline
		} else {
			*attr |= AttrUnderline
		}
	case 38, 48:
		if count < 3 || !hasVal[1] {
			return
		}
		var col Color
		switch sub[1] {
		case 5:
			if hasVal[2] {
				col = ANSI256Color(sub[2])
			} else {
				return
			}
		case 2:
			// ISO 8613-6 form: 38:2:colorspace:R:G:B (6 parts) or short 38:2:R:G:B (5 parts).
			if count >= 6 {
				col = RGB(ansiClampByte(sub[3]), ansiClampByte(sub[4]), ansiClampByte(sub[5]))
			} else if count >= 5 {
				col = RGB(ansiClampByte(sub[2]), ansiClampByte(sub[3]), ansiClampByte(sub[4]))
			} else {
				return
			}
		default:
			return
		}
		if sub[0] == 38 {
			*fg = col
		} else {
			*bg = col
		}
	case 58:
		// Underline color: ignore safely.
	}
}

func ansiApplySGR(params []byte, fg, bg *Color, attr *Attr) {
	if len(params) == 0 {
		*fg = DefaultColor
		*bg = DefaultColor
		*attr = AttrNone
		return
	}

	pos := 0
	for {
		tok, next, ok := ansiNextSGRToken(params, pos)
		if !ok {
			break
		}
		pos = next

		if tok.hasColon {
			ansiApplyColonSGR(tok.raw, fg, bg, attr)
			continue
		}

		code := tok.val
		switch {
		case code == 0:
			*fg = DefaultColor
			*bg = DefaultColor
			*attr = AttrNone
		case code == 1:
			*attr |= AttrBold
		case code == 2:
			*attr |= AttrDim
		case code == 3:
			*attr |= AttrItalic
		case code == 4:
			*attr |= AttrUnderline
		case code == 7:
			*attr |= AttrReverse
		case code == 22:
			*attr &^= AttrBold | AttrDim
		case code == 23:
			*attr &^= AttrItalic
		case code == 24:
			*attr &^= AttrUnderline
		case code == 27:
			*attr &^= AttrReverse
		case code >= 30 && code <= 37:
			*fg = ansi16Palette[code-30]
		case code == 39:
			*fg = DefaultColor
		case code >= 40 && code <= 47:
			*bg = ansi16Palette[code-40]
		case code == 49:
			*bg = DefaultColor
		case code >= 90 && code <= 97:
			*fg = ansi16Palette[8+code-90]
		case code >= 100 && code <= 107:
			*bg = ansi16Palette[8+code-100]
		case code == 38 || code == 48 || code == 58:
			modeTok, next2, ok2 := ansiNextSGRToken(params, pos)
			if !ok2 || modeTok.hasColon {
				continue
			}
			pos = next2
			switch modeTok.val {
			case 5:
				idxTok, next3, ok3 := ansiNextSGRToken(params, pos)
				if !ok3 {
					continue
				}
				pos = next3
				col := ANSI256Color(idxTok.val)
				if code == 38 {
					*fg = col
				} else if code == 48 {
					*bg = col
				}
			case 2:
				rTok, next3, ok3 := ansiNextSGRToken(params, pos)
				if !ok3 {
					continue
				}
				pos = next3
				gTok, next4, ok4 := ansiNextSGRToken(params, pos)
				if !ok4 {
					continue
				}
				pos = next4
				bTok, next5, ok5 := ansiNextSGRToken(params, pos)
				if !ok5 {
					continue
				}
				pos = next5
				col := RGB(ansiClampByte(rTok.val), ansiClampByte(gTok.val), ansiClampByte(bTok.val))
				if code == 38 {
					*fg = col
				} else if code == 48 {
					*bg = col
				}
			}
		}
	}
}
