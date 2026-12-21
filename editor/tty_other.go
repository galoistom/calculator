//go:build !linux && !darwin

package editor

import (
	"os"
	"sync"
)

// TTY provides a portable fallback for platforms without POSIX termios/SIGWINCH
// (such as Windows and WebAssembly).
type TTY struct {
	in        *os.File
	out       *os.File
	mu        sync.Mutex
	mouseMode int
}

// NewTTY creates a TTY wrapper around in and out (defaulting to os.Stdin/os.Stdout).
func NewTTY(in, out *os.File) *TTY {
	if in == nil {
		in = os.Stdin
	}
	if out == nil {
		out = os.Stdout
	}
	return &TTY{in: in, out: out}
}

// OpenControllingTTY returns ErrUnsupportedTTY on fallback platforms.
func OpenControllingTTY() (*TTY, error) {
	return nil, ErrUnsupportedTTY
}

// IsTerminal reports false on fallback platforms.
func (t *TTY) IsTerminal() bool { return false }

// EnterRaw returns ErrUnsupportedTTY on fallback platforms.
func (t *TTY) EnterRaw() error { return ErrUnsupportedTTY }

// Restore disables mouse mode if active and is otherwise a no-op on fallback platforms.
func (t *TTY) Restore() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.disableMouseLocked(false)
}

// Close calls Restore on fallback platforms.
func (t *TTY) Close() error { return t.Restore() }

// Size returns dimensions from COLUMNS/LINES environment variables or 80x24.
func (t *TTY) Size() (width, height int, err error) {
	w, h := fallbackSizeFromEnv()
	return w, h, ErrUnsupportedTTY
}

// WatchResize returns a channel that remains open until stop is called.
func (t *TTY) WatchResize() (<-chan WinSize, func()) {
	ch := make(chan WinSize)
	var once sync.Once
	stop := func() {
		once.Do(func() {
			close(ch)
		})
	}
	return ch, stop
}

// Read reads raw input bytes from the underlying file.
func (t *TTY) Read(p []byte) (int, error) {
	return t.in.Read(p)
}

// Write writes ANSI output bytes to the underlying file.
func (t *TTY) Write(p []byte) (int, error) {
	return t.out.Write(p)
}
