package editor

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	bracketedPasteEnd  = "\x1b[201~"
	pasteStartSentinel = "\x00PASTE_START"
)

// MouseEvent represents a decoded SGR (1006) terminal mouse event.
// Col and Row are 0-based terminal coordinates.
type MouseEvent struct {
	Button    int // 0=left, 1=middle, 2=right, 3=none/motion; 64+=wheel
	Col       int // 0-based column
	Row       int // 0-based row
	Press     bool
	Release   bool
	Drag      bool
	WheelUp   bool
	WheelDown bool
	Shift     bool
	Meta      bool
	Ctrl      bool
}

// KeyEvent represents a decoded Emacs-style terminal key, mouse, or paste event.
type KeyEvent struct {
	Key   string // Emacs notation: "C-f", "M-x", "RET", "UP", "MOUSE", "PASTE", "a", "你", etc.
	Rune  rune   // Non-zero for printable character input without Ctrl/Meta modifiers.
	Paste string // Payload when Key == "PASTE"
	Ctrl  bool
	Meta  bool
	Shift bool
	Mouse *MouseEvent // Non-nil when Key == "MOUSE"
}

// String returns the Emacs key notation for the event.
func (k KeyEvent) String() string { return k.Key }

// KeyDecoder incrementally decodes raw terminal byte streams into Emacs KeyEvents.
type KeyDecoder struct {
	pending  []byte
	inPaste  bool
	pasteBuf []byte
}

// NewKeyDecoder creates a new streaming KeyDecoder.
func NewKeyDecoder() *KeyDecoder {
	return &KeyDecoder{}
}

// DecodeKeys decodes a complete byte slice in one shot (Feed + Flush).
func DecodeKeys(b []byte) []KeyEvent {
	d := NewKeyDecoder()
	out := d.Feed(b)
	out = append(out, d.Flush()...)
	return out
}

// HasPending reports whether incomplete bytes (such as a lone ESC) are buffered.
func (d *KeyDecoder) HasPending() bool {
	return !d.inPaste && len(d.pending) > 0
}

// Feed appends raw terminal bytes and returns all complete decoded KeyEvents.
func (d *KeyDecoder) Feed(b []byte) []KeyEvent {
	if len(b) > 0 {
		d.pending = append(d.pending, b...)
	}
	return d.drain(false)
}

// Flush resolves any remaining buffered bytes (e.g. a standalone ESC after a timeout).
func (d *KeyDecoder) Flush() []KeyEvent {
	if !d.inPaste && len(d.pending) == 0 {
		return nil
	}
	return d.drain(true)
}

func trailingPrefixLen(buf, marker []byte) int {
	maxKeep := len(marker) - 1
	if maxKeep > len(buf) {
		maxKeep = len(buf)
	}
	for k := maxKeep; k > 0; k-- {
		if bytes.Equal(buf[len(buf)-k:], marker[:k]) {
			return k
		}
	}
	return 0
}

func (d *KeyDecoder) drain(flush bool) []KeyEvent {
	var events []KeyEvent
	pasteEnd := []byte(bracketedPasteEnd)
	for len(d.pending) > 0 || (d.inPaste && flush) {
		if d.inPaste {
			if idx := bytes.Index(d.pending, pasteEnd); idx >= 0 {
				d.pasteBuf = append(d.pasteBuf, d.pending[:idx]...)
				text := NormalizeClipboardText(string(d.pasteBuf))
				d.pasteBuf = nil
				d.inPaste = false
				d.pending = d.pending[idx+len(pasteEnd):]
				if text != "" {
					events = append(events, KeyEvent{Key: "PASTE", Paste: text})
				}
				continue
			}
			if flush {
				d.pasteBuf = append(d.pasteBuf, d.pending...)
				text := NormalizeClipboardText(string(d.pasteBuf))
				d.pasteBuf = nil
				d.inPaste = false
				d.pending = d.pending[:0]
				if text != "" {
					events = append(events, KeyEvent{Key: "PASTE", Paste: text})
				}
				break
			}
			keep := trailingPrefixLen(d.pending, pasteEnd)
			split := len(d.pending) - keep
			if split > 0 {
				d.pasteBuf = append(d.pasteBuf, d.pending[:split]...)
				copy(d.pending, d.pending[split:])
				d.pending = d.pending[:keep]
			}
			break
		}
		ev, consumed, needMore := decodeNextKey(d.pending, flush)
		if needMore {
			break
		}
		if consumed <= 0 {
			consumed = 1
		}
		d.pending = d.pending[consumed:]
		if ev.Key == pasteStartSentinel {
			d.inPaste = true
			d.pasteBuf = d.pasteBuf[:0]
			continue
		}
		if ev.Key != "" {
			events = append(events, ev)
		}
	}
	if len(d.pending) == 0 {
		d.pending = d.pending[:0]
	} else if cap(d.pending) > 64 && len(d.pending) < 16 {
		compact := make([]byte, len(d.pending))
		copy(compact, d.pending)
		d.pending = compact
	}
	return events
}

func decodeControlByte(b byte) (KeyEvent, bool) {
	switch b {
	case 0x00:
		return KeyEvent{Key: "C-SPC", Ctrl: true}, true
	case 0x09:
		return KeyEvent{Key: "TAB"}, true
	case 0x0d:
		return KeyEvent{Key: "RET"}, true
	case 0x1c:
		return KeyEvent{Key: "C-\\", Ctrl: true}, true
	case 0x1d:
		return KeyEvent{Key: "C-]", Ctrl: true}, true
	case 0x1e:
		return KeyEvent{Key: "C-^", Ctrl: true}, true
	case 0x1f:
		return KeyEvent{Key: "C-_", Ctrl: true}, true
	case 0x7f:
		return KeyEvent{Key: "DEL"}, true
	}
	if b >= 0x01 && b <= 0x1a {
		ch := byte('a' + (b - 1))
		return KeyEvent{Key: "C-" + string(ch), Ctrl: true}, true
	}
	return KeyEvent{}, false
}

func decodeNextKey(buf []byte, flush bool) (ev KeyEvent, consumed int, needMore bool) {
	b0 := buf[0]

	// Escape sequences and Meta-prefixed keys.
	if b0 == 0x1b {
		if len(buf) == 1 {
			if flush {
				return KeyEvent{Key: "ESC"}, 1, false
			}
			return KeyEvent{}, 0, true
		}
		b1 := buf[1]
		switch b1 {
		case '[':
			return decodeCSI(buf, flush)
		case 'O':
			return decodeSS3(buf, flush)
		case 0x1b:
			// Double ESC: emit first ESC and leave the second for subsequent decoding.
			return KeyEvent{Key: "ESC"}, 1, false
		}
		// ESC + control byte => Meta + control key (e.g. C-M-f, M-RET, M-DEL).
		if ctrlEv, ok := decodeControlByte(b1); ok {
			if ctrlEv.Ctrl {
				suffix := strings.TrimPrefix(ctrlEv.Key, "C-")
				return KeyEvent{Key: "C-M-" + suffix, Ctrl: true, Meta: true}, 2, false
			}
			return KeyEvent{Key: "M-" + ctrlEv.Key, Meta: true}, 2, false
		}
		// ESC + printable ASCII or UTF-8 rune => M-<rune>.
		if !utf8.FullRune(buf[1:]) {
			if !flush && len(buf)-1 < utf8.UTFMax {
				return KeyEvent{}, 0, true
			}
		}
		r, sz := utf8.DecodeRune(buf[1:])
		if r == utf8.RuneError && sz == 1 {
			return KeyEvent{Key: "ESC"}, 1, false
		}
		return KeyEvent{Key: "M-" + string(r), Meta: true}, 1 + sz, false
	}

	if ctrlEv, ok := decodeControlByte(b0); ok {
		return ctrlEv, 1, false
	}

	// Printable ASCII fast path.
	if b0 >= 0x20 && b0 < 0x7f {
		r := rune(b0)
		return KeyEvent{Key: string(r), Rune: r}, 1, false
	}

	// Multi-byte UTF-8 rune.
	if !utf8.FullRune(buf) {
		if !flush && len(buf) < utf8.UTFMax {
			return KeyEvent{}, 0, true
		}
	}
	r, sz := utf8.DecodeRune(buf)
	if r == utf8.RuneError && sz == 1 {
		return KeyEvent{}, 1, false
	}
	return KeyEvent{Key: string(r), Rune: r}, sz, false
}

func decodeSS3(buf []byte, flush bool) (KeyEvent, int, bool) {
	if len(buf) < 3 {
		if flush {
			// Treat bare ESC O as M-O on flush.
			return KeyEvent{Key: "M-O", Meta: true}, 2, false
		}
		return KeyEvent{}, 0, true
	}
	switch buf[2] {
	case 'A':
		return KeyEvent{Key: "UP"}, 3, false
	case 'B':
		return KeyEvent{Key: "DOWN"}, 3, false
	case 'C':
		return KeyEvent{Key: "RIGHT"}, 3, false
	case 'D':
		return KeyEvent{Key: "LEFT"}, 3, false
	case 'H':
		return KeyEvent{Key: "HOME"}, 3, false
	case 'F':
		return KeyEvent{Key: "END"}, 3, false
	case 'P':
		return KeyEvent{Key: "F1"}, 3, false
	case 'Q':
		return KeyEvent{Key: "F2"}, 3, false
	case 'R':
		return KeyEvent{Key: "F3"}, 3, false
	case 'S':
		return KeyEvent{Key: "F4"}, 3, false
	default:
		return KeyEvent{Key: "M-O", Meta: true}, 2, false
	}
}

func parseSubParamInt(s string) (int, bool) {
	if idx := strings.IndexByte(s, ':'); idx >= 0 {
		s = s[:idx]
	}
	if s == "" {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return v, true
}

func decodeSGRMouse(params string, final byte) (KeyEvent, bool) {
	// params starts with '<': "<Cb;Cx;Cy"
	parts := strings.Split(params[1:], ";")
	if len(parts) != 3 {
		return KeyEvent{}, false
	}
	cb, err1 := strconv.Atoi(parts[0])
	cx, err2 := strconv.Atoi(parts[1])
	cy, err3 := strconv.Atoi(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return KeyEvent{}, false
	}
	col := cx - 1
	if col < 0 {
		col = 0
	}
	row := cy - 1
	if row < 0 {
		row = 0
	}
	me := &MouseEvent{
		Col:   col,
		Row:   row,
		Shift: (cb & 4) != 0,
		Meta:  (cb & 8) != 0,
		Ctrl:  (cb & 16) != 0,
	}
	if (cb & 64) != 0 {
		btn := cb & 3
		me.Button = 64 + btn
		if btn == 0 {
			me.WheelUp = true
		} else if btn == 1 {
			me.WheelDown = true
		}
	} else {
		me.Button = cb & 3
		if final == 'm' {
			me.Release = true
		} else if (cb & 32) != 0 {
			me.Drag = true
		} else {
			me.Press = true
		}
	}
	return KeyEvent{
		Key:   "MOUSE",
		Ctrl:  me.Ctrl,
		Meta:  me.Meta,
		Shift: me.Shift,
		Mouse: me,
	}, true
}

func decodeExtendedCodepoint(code, mod int) KeyEvent {
	modBits := 0
	if mod > 1 {
		modBits = mod - 1
	}
	shift := (modBits & 1) != 0
	meta := (modBits & 2) != 0
	ctrl := (modBits & 4) != 0

	switch code {
	case 8:
		if !ctrl && !meta && !shift {
			return KeyEvent{Key: "DEL"}
		}
		return formatNamedModifier("BACKSPACE", ctrl, meta, shift)
	case 9:
		return formatNamedModifier("TAB", ctrl, meta, shift)
	case 13:
		return formatNamedModifier("RET", ctrl, meta, shift)
	case 27:
		return formatNamedModifier("ESC", ctrl, meta, shift)
	case 127:
		return formatNamedModifier("DEL", ctrl, meta, shift)
	case 32:
		if !ctrl && !meta && !shift {
			return KeyEvent{Key: " ", Rune: ' '}
		}
		return formatNamedModifier("SPC", ctrl, meta, shift)
	}

	if code < 0x20 || !utf8.ValidRune(rune(code)) {
		return KeyEvent{}
	}
	r := rune(code)
	if !ctrl && !meta {
		if shift && r >= 'a' && r <= 'z' {
			r = r - 'a' + 'A'
		}
		return KeyEvent{Key: string(r), Rune: r, Shift: shift}
	}
	if ctrl {
		if r == '@' {
			return formatNamedModifier("SPC", true, meta, false)
		}
		if r >= 'A' && r <= 'Z' {
			r = r - 'A' + 'a'
			shift = true
		}
		var prefix strings.Builder
		prefix.WriteString("C-")
		if meta {
			prefix.WriteString("M-")
		}
		if shift && r >= 'a' && r <= 'z' {
			prefix.WriteString("S-")
		}
		prefix.WriteRune(r)
		return KeyEvent{Key: prefix.String(), Ctrl: true, Meta: meta, Shift: shift}
	}
	// Meta without Ctrl.
	if shift && r >= 'a' && r <= 'z' {
		r = r - 'a' + 'A'
	}
	return KeyEvent{Key: "M-" + string(r), Meta: true, Shift: shift}
}

func formatNamedModifier(base string, ctrl, meta, shift bool) KeyEvent {
	var prefix strings.Builder
	if ctrl {
		prefix.WriteString("C-")
	}
	if meta {
		prefix.WriteString("M-")
	}
	if shift {
		prefix.WriteString("S-")
	}
	prefix.WriteString(base)
	return KeyEvent{
		Key:   prefix.String(),
		Ctrl:  ctrl,
		Meta:  meta,
		Shift: shift,
	}
}

func decodeCSI(buf []byte, flush bool) (KeyEvent, int, bool) {
	// buf starts with ESC '['
	if len(buf) < 3 {
		if flush {
			return KeyEvent{Key: "M-[", Meta: true}, 2, false
		}
		return KeyEvent{}, 0, true
	}
	// CSI parameter bytes: 0x30-0x3F, intermediate bytes: 0x20-0x2F, final byte: 0x40-0x7E.
	i := 2
	for i < len(buf) && buf[i] >= 0x20 && buf[i] <= 0x3f {
		i++
		if i > 48 {
			// Guard against malformed runaway CSI sequences.
			return KeyEvent{Key: "ESC"}, 1, false
		}
	}
	if i >= len(buf) {
		if flush {
			return KeyEvent{Key: "M-[", Meta: true}, 2, false
		}
		return KeyEvent{}, 0, true
	}

	params := string(buf[2:i])
	final := buf[i]
	consumed := i + 1

	// SGR (1006) mouse reporting: \x1b[<Cb;Cx;CyM or \x1b[<Cb;Cx;Cym
	if len(params) > 0 && params[0] == '<' && (final == 'M' || final == 'm') {
		if ev, ok := decodeSGRMouse(params, final); ok {
			return ev, consumed, false
		}
		return KeyEvent{}, consumed, false
	}

	parts := strings.Split(params, ";")

	// CSI u (Kitty keyboard protocol / fixterms): \x1b[code;mod u
	if final == 'u' {
		code, ok := parseSubParamInt(parts[0])
		if !ok {
			return KeyEvent{}, consumed, false
		}
		mod := 1
		if len(parts) >= 2 {
			// Ignore Kitty key-release events (event type 3 in mod:event).
			if subIdx := strings.IndexByte(parts[1], ':'); subIdx >= 0 {
				if evType, err := strconv.Atoi(parts[1][subIdx+1:]); err == nil && evType == 3 {
					return KeyEvent{}, consumed, false
				}
			}
			if m, ok := parseSubParamInt(parts[1]); ok {
				mod = m
			}
		}
		return decodeExtendedCodepoint(code, mod), consumed, false
	}

	// xterm modifyOtherKeys: \x1b[27;mod;code~
	if final == '~' && len(parts) == 3 && parts[0] == "27" {
		mod, ok1 := parseSubParamInt(parts[1])
		code, ok2 := parseSubParamInt(parts[2])
		if ok1 && ok2 {
			return decodeExtendedCodepoint(code, mod), consumed, false
		}
		return KeyEvent{}, consumed, false
	}

	baseKey := ""
	modCode := 0

	if len(parts) >= 2 {
		if m, ok := parseSubParamInt(parts[len(parts)-1]); ok {
			modCode = m
		}
	}

	switch final {
	case 'A':
		baseKey = "UP"
	case 'B':
		baseKey = "DOWN"
	case 'C':
		baseKey = "RIGHT"
	case 'D':
		baseKey = "LEFT"
	case 'H':
		baseKey = "HOME"
	case 'F':
		baseKey = "END"
	case 'P':
		baseKey = "F1"
	case 'Q':
		baseKey = "F2"
	case 'R':
		if params == "" || params == "1" || strings.HasPrefix(params, "1;") {
			baseKey = "F3"
		}
	case 'S':
		baseKey = "F4"
	case 'Z':
		return KeyEvent{Key: "S-TAB", Shift: true}, consumed, false
	case '~':
		code, _ := parseSubParamInt(parts[0])
		switch code {
		case 1, 7:
			baseKey = "HOME"
		case 2:
			baseKey = "INSERT"
		case 3:
			baseKey = "DELETE"
		case 4, 8:
			baseKey = "END"
		case 5:
			baseKey = "PGUP"
		case 6:
			baseKey = "PGDN"
		case 11:
			baseKey = "F1"
		case 12:
			baseKey = "F2"
		case 13:
			baseKey = "F3"
		case 14:
			baseKey = "F4"
		case 15:
			baseKey = "F5"
		case 17:
			baseKey = "F6"
		case 18:
			baseKey = "F7"
		case 19:
			baseKey = "F8"
		case 20:
			baseKey = "F9"
		case 21:
			baseKey = "F10"
		case 23:
			baseKey = "F11"
		case 24:
			baseKey = "F12"
		case 200:
			if modCode == 0 {
				return KeyEvent{Key: pasteStartSentinel}, consumed, false
			}
		}
	}

	if baseKey == "" {
		return KeyEvent{}, consumed, false
	}
	return applyCSIModifier(baseKey, modCode), consumed, false
}

func applyCSIModifier(base string, mod int) KeyEvent {
	// xterm CSI modifier parameter: 1 + bitmask(1=Shift, 2=Meta/Alt, 4=Ctrl)
	if mod <= 1 {
		return KeyEvent{Key: base}
	}
	bits := mod - 1
	return formatNamedModifier(base, (bits&4) != 0, (bits&2) != 0, (bits&1) != 0)
}
