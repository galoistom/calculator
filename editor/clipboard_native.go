//go:build !js || !wasm

package editor

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

const systemClipboardTimeout = 2 * time.Second

type clipboardCmd struct {
	name string
	args []string
}

func unixClipboardCmds(wayland, xclip, xsel clipboardCmd) []clipboardCmd {
	hasWayland := os.Getenv("WAYLAND_DISPLAY") != ""
	hasX11 := os.Getenv("DISPLAY") != ""
	var cmds []clipboardCmd
	if hasWayland {
		cmds = append(cmds, wayland)
	}
	if hasX11 {
		cmds = append(cmds, xclip, xsel)
	}
	if !hasWayland {
		cmds = append(cmds, wayland)
	}
	if !hasX11 {
		cmds = append(cmds, xclip, xsel)
	}
	return cmds
}

func systemClipboardWriteCmds() []clipboardCmd {
	switch runtime.GOOS {
	case "darwin":
		return []clipboardCmd{{name: "pbcopy"}}
	case "windows":
		return []clipboardCmd{{name: "clip"}}
	default:
		return unixClipboardCmds(
			clipboardCmd{name: "wl-copy"},
			clipboardCmd{name: "xclip", args: []string{"-selection", "clipboard"}},
			clipboardCmd{name: "xsel", args: []string{"--clipboard", "--input"}},
		)
	}
}

func systemClipboardReadCmds() []clipboardCmd {
	switch runtime.GOOS {
	case "darwin":
		return []clipboardCmd{{name: "pbpaste"}}
	case "windows":
		return []clipboardCmd{{name: "powershell.exe", args: []string{"-NoProfile", "-Command", "Get-Clipboard -Raw"}}}
	default:
		return unixClipboardCmds(
			clipboardCmd{name: "wl-paste", args: []string{"--no-newline"}},
			clipboardCmd{name: "xclip", args: []string{"-selection", "clipboard", "-o"}},
			clipboardCmd{name: "xsel", args: []string{"--clipboard", "--output"}},
		)
	}
}

// WriteSystemClipboard writes text to the OS clipboard using native clipboard tools
// (pbcopy on macOS, wl-copy/xclip/xsel on Linux/BSD, clip on Windows).
func WriteSystemClipboard(text string) error {
	var lastErr error
	for _, spec := range systemClipboardWriteCmds() {
		bin, err := exec.LookPath(spec.name)
		if err != nil {
			lastErr = err
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), systemClipboardTimeout)
		cmd := exec.CommandContext(ctx, bin, spec.args...)
		cmd.Stdin = strings.NewReader(text)
		// Leave Stdout/Stderr nil so backgrounded X11/Wayland clipboard helpers
		// (like xclip or wl-copy) do not keep Go's pipe descriptors open.
		err = cmd.Run()
		cancel()
		if err == nil {
			return nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return lastErr
	}
	return ErrClipboardUnsupported
}

// ReadSystemClipboard reads text from the OS clipboard using native clipboard tools
// (pbpaste on macOS, wl-paste/xclip/xsel on Linux/BSD).
func ReadSystemClipboard() (string, error) {
	var lastErr error
	for _, spec := range systemClipboardReadCmds() {
		bin, err := exec.LookPath(spec.name)
		if err != nil {
			lastErr = err
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), systemClipboardTimeout)
		cmd := exec.CommandContext(ctx, bin, spec.args...)
		var out bytes.Buffer
		cmd.Stdout = &out
		err = cmd.Run()
		cancel()
		if err == nil {
			return NormalizeClipboardText(out.String()), nil
		}
		lastErr = err
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", ErrClipboardUnsupported
}
