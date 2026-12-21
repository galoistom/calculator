//go:build linux

package editor

import (
	"os"
	"os/signal"
	"sync"
	"syscall"
	"unsafe"
)

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

// TTY manages raw terminal mode, window size queries, and SIGWINCH notifications
// using pure Go syscalls (CGO_ENABLED=0).
type TTY struct {
	in  *os.File
	out *os.File

	mu        sync.Mutex
	raw       bool
	orig      syscall.Termios
	rawFd     int
	mouseMode int
	ownsIn    bool
	inClosed  bool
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

// OpenControllingTTY returns a TTY suitable for interactive keyboard input even when
// os.Stdin is a pipe (e.g., Kitty pager mode). When os.Stdin is not a terminal, it opens
// /dev/tty for keyboard input while keeping os.Stdout for display; the opened /dev/tty
// descriptor is closed automatically on Restore() or Close().
func OpenControllingTTY() (*TTY, error) {
	if os.Stdin != nil {
		if _, err := ioctlGetTermios(int(os.Stdin.Fd())); err == nil {
			return NewTTY(os.Stdin, os.Stdout), nil
		}
	}
	f, err := os.OpenFile("/dev/tty", os.O_RDWR, 0)
	if err != nil {
		f, err = os.OpenFile("/dev/tty", os.O_RDONLY, 0)
		if err != nil {
			return nil, err
		}
	}
	return &TTY{
		in:     f,
		out:    os.Stdout,
		ownsIn: true,
	}, nil
}

func ioctlGetTermios(fd int) (syscall.Termios, error) {
	var t syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&t)))
	if errno != 0 {
		return t, errno
	}
	return t, nil
}

func ioctlSetTermios(fd int, t *syscall.Termios) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TCSETS), uintptr(unsafe.Pointer(t)))
	if errno != 0 {
		return errno
	}
	return nil
}

func ioctlWinSize(fd int) (int, int, error) {
	var ws winsize
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
	if errno != 0 {
		return 0, 0, errno
	}
	return int(ws.Col), int(ws.Row), nil
}

// IsTerminal reports whether the input descriptor is a terminal.
func (t *TTY) IsTerminal() bool {
	if t.in == nil {
		return false
	}
	_, err := ioctlGetTermios(int(t.in.Fd()))
	return err == nil
}

// EnterRaw puts the terminal into raw mode and saves the original termios state.
func (t *TTY) EnterRaw() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.raw {
		return nil
	}
	if t.in == nil {
		return ErrUnsupportedTTY
	}
	fd := int(t.in.Fd())
	orig, err := ioctlGetTermios(fd)
	if err != nil {
		return err
	}
	raw := orig
	raw.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP |
		syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	raw.Oflag &^= syscall.OPOST
	raw.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	raw.Cflag &^= syscall.CSIZE | syscall.PARENB
	raw.Cflag |= syscall.CS8
	raw.Cc[syscall.VMIN] = 1
	raw.Cc[syscall.VTIME] = 0

	if err := ioctlSetTermios(fd, &raw); err != nil {
		return err
	}
	t.orig = orig
	t.rawFd = fd
	t.raw = true
	return nil
}

// Restore restores the terminal's original termios state, disables mouse reporting
// if enabled, and closes any /dev/tty descriptor opened by OpenControllingTTY.
// Safe to call repeatedly.
func (t *TTY) Restore() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	var firstErr error
	if err := t.disableMouseLocked(false); err != nil && firstErr == nil {
		firstErr = err
	}
	if t.raw {
		if err := ioctlSetTermios(t.rawFd, &t.orig); err != nil && firstErr == nil {
			firstErr = err
		}
		t.raw = false
	}
	if t.ownsIn && !t.inClosed && t.in != nil {
		if err := t.in.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		t.inClosed = true
	}
	return firstErr
}

// Close restores terminal state and closes any controlling /dev/tty opened by OpenControllingTTY.
func (t *TTY) Close() error {
	return t.Restore()
}

// Size queries the terminal window size via TIOCGWINSZ.
func (t *TTY) Size() (width, height int, err error) {
	if t.out != nil {
		if w, h, e := ioctlWinSize(int(t.out.Fd())); e == nil && w > 0 && h > 0 {
			return w, h, nil
		}
	}
	if t.in != nil {
		if w, h, e := ioctlWinSize(int(t.in.Fd())); e == nil && w > 0 && h > 0 {
			return w, h, nil
		} else if e != nil {
			w, h := fallbackSizeFromEnv()
			return w, h, e
		}
	}
	w, h := fallbackSizeFromEnv()
	return w, h, ErrUnsupportedTTY
}

// WatchResize listens for SIGWINCH and emits updated WinSize values on the returned channel.
// Call the returned stop function to unregister the signal handler and stop the goroutine.
func (t *TTY) WatchResize() (<-chan WinSize, func()) {
	sigCh := make(chan os.Signal, 4)
	signal.Notify(sigCh, syscall.SIGWINCH)
	outCh := make(chan WinSize, 4)
	done := make(chan struct{})
	var once sync.Once

	go func() {
		defer close(outCh)
		for {
			select {
			case <-done:
				return
			case <-sigCh:
				w, h, _ := t.Size()
				if w > 0 && h > 0 {
					ws := WinSize{Width: w, Height: h}
					select {
					case outCh <- ws:
					default:
						select {
						case <-outCh:
						default:
						}
						select {
						case outCh <- ws:
						default:
						}
					}
				}
			}
		}
	}()

	stop := func() {
		once.Do(func() {
			signal.Stop(sigCh)
			close(done)
		})
	}
	return outCh, stop
}

// Read reads raw input bytes from the terminal.
func (t *TTY) Read(p []byte) (int, error) {
	return t.in.Read(p)
}

// Write writes ANSI output bytes to the terminal.
func (t *TTY) Write(p []byte) (int, error) {
	return t.out.Write(p)
}
