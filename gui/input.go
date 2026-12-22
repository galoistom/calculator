//go:build gui && (!js || !wasm)

package gui

import (
	"fmt"
	"math"
	"strings"

	"calculator/editor"
)

// SpecialAction represents a GUI-handled shortcut that does not map directly to a Scheme key.
type SpecialAction uint8

const (
	ActionNone SpecialAction = iota
	ActionCopy
	ActionPaste
	ActionQuit
	ActionZoomIn
	ActionZoomOut
	ActionZoomReset
)

// PixelToCell converts pixel coordinates to clamped 0-based grid coordinates.
func PixelToCell(px, py, cellW, cellH, cols, rows int) (col, row int) {
	if cellW <= 0 || cellH <= 0 || cols <= 0 || rows <= 0 {
		return 0, 0
	}
	col = px / cellW
	row = py / cellH
	if col < 0 {
		col = 0
	}
	if col >= cols {
		col = cols - 1
	}
	if row < 0 {
		row = 0
	}
	if row >= rows {
		row = rows - 1
	}
	return col, row
}

func resolveModifiers(mods Keymod, isMac, macSwapCmdOpt bool) (shift, ctrl, meta, cmd bool) {
	shift = (mods & KmodShift) != 0
	ctrl = (mods & KmodCtrl) != 0
	if isMac {
		if macSwapCmdOpt {
			// Default macOS Emacs swap: Left Command & Right Option = Meta; Left Option & Right Command = Cmd.
			meta = (mods&KmodLGUI) != 0 || (mods&KmodRAlt) != 0
			cmd = (mods&KmodLAlt) != 0 || (mods&KmodRGUI) != 0
		} else {
			meta = (mods & KmodAlt) != 0
			cmd = (mods & KmodGUI) != 0
		}
	} else {
		meta = (mods & KmodAlt) != 0
		cmd = (mods & KmodGUI) != 0
		if (mods & KmodMode) != 0 {
			// AltGr produces localized text instead of an Emacs chord.
			meta = false
			ctrl = false
		}
	}
	return shift, ctrl, meta, cmd
}

// IsZoomMod reports whether mods should trigger font zoom on mouse wheel scrolling.
func IsZoomMod(mods Keymod, isMac, macSwapCmdOpt bool) bool {
	_, ctrl, meta, cmd := resolveModifiers(mods, isMac, macSwapCmdOpt)
	return (ctrl || cmd) && !meta
}

// ResolveWheelY returns the vertical scroll delta honoring OS natural scrolling direction
// (SDL3 already adjusts rawY for SDL_MOUSEWHEEL_FLIPPED, so do not negate it again).
// When invertScroll is true, the direction is explicitly flipped.
func ResolveWheelY(rawY float32, _ bool, invertScroll bool) float32 {
	if invertScroll {
		return -rawY
	}
	return rawY
}

// WheelAccumulator collects fractional trackpad scroll deltas into discrete whole steps.
type WheelAccumulator struct {
	accum float64
}

// Reset clears any accumulated fractional delta.
func (w *WheelAccumulator) Reset() { w.accum = 0 }

// Add accumulates delta and returns whole scroll steps (positive = up, negative = down).
// Direction reversal resets the residual fraction for crisp trackpad response.
func (w *WheelAccumulator) Add(delta float32) int {
	d := float64(delta)
	if d == 0 {
		return 0
	}
	if (w.accum > 0 && d < 0) || (w.accum < 0 && d > 0) {
		w.accum = 0
	}
	w.accum += d
	steps := int(math.Trunc(w.accum))
	w.accum -= float64(steps)
	return steps
}

// TranslateKey converts an SDL3 keyboard event into an Emacs editor.KeyEvent,
// an optional chordAscii byte to deduplicate driver-emitted TEXT_INPUT events,
// and an optional GUI SpecialAction (clipboard, zoom, quit).
func TranslateKey(scan Scancode, key Keycode, mods Keymod, isMac, macSwapCmdOpt bool) (editor.KeyEvent, byte, SpecialAction) {
	shift, ctrl, meta, cmd := resolveModifiers(mods, isMac, macSwapCmdOpt)

	// GUI-level shortcuts (clipboard, zoom, macOS quit).
	if cmd || (ctrl && shift) {
		switch scan {
		case ScancodeC:
			return editor.KeyEvent{}, 0, ActionCopy
		case ScancodeV:
			return editor.KeyEvent{}, 0, ActionPaste
		}
	}
	if isMac && cmd && scan == ScancodeQ {
		return editor.KeyEvent{}, 0, ActionQuit
	}
	if (cmd || ctrl) && !meta {
		switch {
		case scan == ScancodeEquals || key == KeyPlus:
			return editor.KeyEvent{}, 0, ActionZoomIn
		case scan == ScancodeMinus && (cmd || !shift):
			// Leave Ctrl+Shift+- free for Emacs C-_ (undo).
			return editor.KeyEvent{}, 0, ActionZoomOut
		case scan == Scancode0 && (cmd || !shift):
			return editor.KeyEvent{}, 0, ActionZoomReset
		}
	}

	// Special non-character keys.
	if name := specialKeyName(scan); name != "" {
		return formatModifiedSpecial(name, ctrl, meta, shift), 0, ActionNone
	}

	// For Ctrl or Meta chords, map physical US scancode so bindings remain consistent.
	if ctrl || meta {
		if ch, ok := scancodeToUSASCII(scan, shift); ok {
			if ctrl && ch == ' ' {
				return editor.KeyEvent{Key: prefixMods("SPC", true, meta, false), Ctrl: true, Meta: meta}, ' ', ActionNone
			}
			if ctrl && ch == '@' {
				return editor.KeyEvent{Key: prefixMods("@", true, meta, false), Ctrl: true, Meta: meta}, '@', ActionNone
			}
			if ctrl && ch >= 'A' && ch <= 'Z' {
				ch = ch - 'A' + 'a'
			}
			// Preserve Shift on punctuation (M-%, M-<, M->, M-!, M-:) and C-_ / C-@.
			ev := editor.KeyEvent{
				Key:   prefixMods(string(ch), ctrl, meta, false),
				Ctrl:  ctrl,
				Meta:  meta,
				Shift: shift,
			}
			return ev, ch, ActionNone
		}
	}

	// Plain printable keys arrive via SDL_EVENT_TEXT_INPUT so IME and layouts work natively.
	return editor.KeyEvent{}, 0, ActionNone
}

func specialKeyName(scan Scancode) string {
	switch scan {
	case ScancodeReturn, ScancodeKPEnter:
		return "RET"
	case ScancodeEscape:
		return "ESC"
	case ScancodeBackspace:
		return "DEL"
	case ScancodeTab:
		return "TAB"
	case ScancodeDelete:
		return "DC"
	case ScancodeInsert:
		return "INS"
	case ScancodeHome:
		return "HOME"
	case ScancodeEnd:
		return "END"
	case ScancodePageUp:
		return "PGUP"
	case ScancodePageDown:
		return "PGDN"
	case ScancodeUp:
		return "UP"
	case ScancodeDown:
		return "DOWN"
	case ScancodeLeft:
		return "LEFT"
	case ScancodeRight:
		return "RIGHT"
	case ScancodeF1:
		return "F1"
	case ScancodeF2:
		return "F2"
	case ScancodeF3:
		return "F3"
	case ScancodeF4:
		return "F4"
	case ScancodeF5:
		return "F5"
	case ScancodeF6:
		return "F6"
	case ScancodeF7:
		return "F7"
	case ScancodeF8:
		return "F8"
	case ScancodeF9:
		return "F9"
	case ScancodeF10:
		return "F10"
	case ScancodeF11:
		return "F11"
	case ScancodeF12:
		return "F12"
	default:
		return ""
	}
}

func formatModifiedSpecial(name string, ctrl, meta, shift bool) editor.KeyEvent {
	key := prefixMods(name, ctrl, meta, shift)
	return editor.KeyEvent{
		Key:   key,
		Ctrl:  ctrl,
		Meta:  meta,
		Shift: shift,
	}
}

func prefixMods(base string, ctrl, meta, shift bool) string {
	var b strings.Builder
	if ctrl {
		b.WriteString("C-")
	}
	if meta {
		b.WriteString("M-")
	}
	if shift {
		b.WriteString("S-")
	}
	b.WriteString(base)
	return b.String()
}

func scancodeToUSASCII(scan Scancode, shift bool) (byte, bool) {
	if scan >= ScancodeA && scan <= ScancodeZ {
		ch := byte('a' + (scan - ScancodeA))
		if shift {
			ch = ch - 'a' + 'A'
		}
		return ch, true
	}
	switch scan {
	case Scancode1:
		return pick(shift, '!', '1'), true
	case Scancode2:
		return pick(shift, '@', '2'), true
	case Scancode3:
		return pick(shift, '#', '3'), true
	case Scancode4:
		return pick(shift, '$', '4'), true
	case Scancode5:
		return pick(shift, '%', '5'), true
	case Scancode6:
		return pick(shift, '^', '6'), true
	case Scancode7:
		return pick(shift, '&', '7'), true
	case Scancode8:
		return pick(shift, '*', '8'), true
	case Scancode9:
		return pick(shift, '(', '9'), true
	case Scancode0:
		return pick(shift, ')', '0'), true
	case ScancodeSpace:
		return ' ', true
	case ScancodeMinus:
		return pick(shift, '_', '-'), true
	case ScancodeEquals:
		return pick(shift, '+', '='), true
	case ScancodeLeftBracket:
		return pick(shift, '{', '['), true
	case ScancodeRightBracket:
		return pick(shift, '}', ']'), true
	case ScancodeBackslash, ScancodeNonUSHash:
		return pick(shift, '|', '\\'), true
	case ScancodeSemicolon:
		return pick(shift, ':', ';'), true
	case ScancodeApostrophe:
		return pick(shift, '"', '\''), true
	case ScancodeGrave:
		return pick(shift, '~', '`'), true
	case ScancodeComma:
		return pick(shift, '<', ','), true
	case ScancodePeriod:
		return pick(shift, '>', '.'), true
	case ScancodeSlash:
		return pick(shift, '?', '/'), true
	default:
		return 0, false
	}
}

func pick(shift bool, shifted, normal byte) byte {
	if shift {
		return shifted
	}
	return normal
}

// DescribeKeyEvent formats an editor.KeyEvent for debugging if needed.
func DescribeKeyEvent(ev editor.KeyEvent) string {
	if ev.Key != "" {
		return ev.Key
	}
	if ev.Rune != 0 {
		return fmt.Sprintf("%q", ev.Rune)
	}
	return ""
}
