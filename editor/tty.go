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
