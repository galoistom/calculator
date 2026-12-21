package editor

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// KeyEvent represents a decoded Emacs-style terminal key event.
type KeyEvent struct {
	Key  string // Emacs notation: "C-f", "M-x", "RET", "UP", "a", "你", etc.
	Rune rune   // Non-zero for printable character input without Ctrl/Meta modifiers.
	Ctrl bool
	Meta bool
}

// String returns the Emacs key notation for the event.
func (k KeyEvent) String() string { return k.Key }

// KeyDecoder incrementally decodes raw terminal byte streams into Emacs KeyEvents.
type KeyDecoder struct {
	pending []byte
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
	return len(d.pending) > 0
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
	if len(d.pending) == 0 {
		return nil
	}
	return d.drain(true)
}

func (d *KeyDecoder) drain(flush bool) []KeyEvent {
	var events []KeyEvent
	for len(d.pending) > 0 {
		ev, consumed, needMore := decodeNextKey(d.pending, flush)
		if needMore {
			break
		}
		if consumed <= 0 {
			consumed = 1
		}
		if ev.Key != "" {
			events = append(events, ev)
		}
		d.pending = d.pending[consumed:]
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
	default:
		return KeyEvent{Key: "M-O", Meta: true}, 2, false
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
		if i > 32 {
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

	baseKey := ""
	modCode := 0

	parts := strings.Split(params, ";")
	if len(parts) >= 2 {
		if m, err := strconv.Atoi(parts[len(parts)-1]); err == nil {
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
	case 'Z':
		return KeyEvent{Key: "S-TAB"}, consumed, false
	case '~':
		code, _ := strconv.Atoi(parts[0])
		switch code {
		case 1, 7:
			baseKey = "HOME"
		case 3:
			baseKey = "DELETE"
		case 4, 8:
			baseKey = "END"
		case 5:
			baseKey = "PGUP"
		case 6:
			baseKey = "PGDN"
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
	var prefix strings.Builder
	ev := KeyEvent{}
	if bits&4 != 0 {
		prefix.WriteString("C-")
		ev.Ctrl = true
	}
	if bits&2 != 0 {
		prefix.WriteString("M-")
		ev.Meta = true
	}
	if bits&1 != 0 {
		prefix.WriteString("S-")
	}
	prefix.WriteString(base)
	ev.Key = prefix.String()
	return ev
}
