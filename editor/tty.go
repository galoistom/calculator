package editor

import (
	"errors"
	"os"
	"strconv"
)

// ErrUnsupportedTTY is returned when raw TTY operations are invoked on platforms
// without POSIX termios/ioctl support (or non-terminal streams).
var ErrUnsupportedTTY = errors.New("editor: raw TTY unsupported on this platform or descriptor")

// WinSize represents terminal dimensions in character cells.
type WinSize struct {
	Width  int
	Height int
}

const (
	defaultTermWidth  = 80
	defaultTermHeight = 24
)

// Mouse tracking modes supported via SGR (1006) mouse reporting.
const (
	MouseModeOff        = 0
	MouseModeButtonDrag = 1 // DECSET 1002 + 1006 (button events + drag)
	MouseModeAllMotion  = 2 // DECSET 1003 + 1006 (all motion events)
)

func fallbackSizeFromEnv() (int, int) {
	w, h := defaultTermWidth, defaultTermHeight
	if v, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && v > 0 {
		w = v
	}
	if v, err := strconv.Atoi(os.Getenv("LINES")); err == nil && v > 0 {
		h = v
	}
	return w, h
}

// EnterAltScreen switches the terminal to the alternate screen buffer and clears it.
func (t *TTY) EnterAltScreen() error {
	_, err := t.Write([]byte("\x1b[?1049h\x1b[2J\x1b[H"))
	return err
}

// ExitAltScreen restores the main screen buffer and shows the cursor.
func (t *TTY) ExitAltScreen() error {
	_, err := t.Write([]byte("\x1b[0m\x1b[?25h\x1b[?1049l"))
	return err
}

// EnableMouse enables SGR (1006) mouse reporting in the requested mode:
//   - MouseModeOff (0): disables mouse reporting
//   - MouseModeButtonDrag (1): emits "\x1b[?1002;1006h"
//   - MouseModeAllMotion (2): emits "\x1b[?1003;1006h"
func (t *TTY) EnableMouse(mode int) error {
	if mode <= MouseModeOff {
		return t.DisableMouse()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var seq string
	switch mode {
	case MouseModeAllMotion:
		if t.mouseMode == MouseModeButtonDrag {
			seq = "\x1b[?1002l\x1b[?1003;1006h"
		} else {
			seq = "\x1b[?1003;1006h"
		}
	default:
		mode = MouseModeButtonDrag
		if t.mouseMode == MouseModeAllMotion {
			seq = "\x1b[?1003l\x1b[?1002;1006h"
		} else {
			seq = "\x1b[?1002;1006h"
		}
	}
	if t.out != nil {
		if _, err := t.out.Write([]byte(seq)); err != nil {
			return err
		}
	}
	t.mouseMode = mode
	return nil
}

// DisableMouse disables SGR (1006) mouse reporting.
func (t *TTY) DisableMouse() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.disableMouseLocked(true)
}

// EnableBracketedPaste enables terminal bracketed paste mode (\x1b[?2004h).
func (t *TTY) EnableBracketedPaste() error {
	_, err := t.Write([]byte("\x1b[?2004h"))
	return err
}

// DisableBracketedPaste disables terminal bracketed paste mode (\x1b[?2004l).
func (t *TTY) DisableBracketedPaste() error {
	_, err := t.Write([]byte("\x1b[?2004l"))
	return err
}

func (t *TTY) disableMouseLocked(force bool) error {
	if !force && t.mouseMode == MouseModeOff {
		return nil
	}
	seq := "\x1b[?1002;1006l"
	if t.mouseMode == MouseModeAllMotion {
		seq = "\x1b[?1003;1006l"
	}
	t.mouseMode = MouseModeOff
	if t.out != nil {
		_, err := t.out.Write([]byte(seq))
		return err
	}
	return nil
}

// MouseMode returns the currently active mouse tracking mode.
func (t *TTY) MouseMode() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.mouseMode
}
