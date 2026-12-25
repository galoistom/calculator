//go:build !js || !wasm

package editorapp

import (
	"fmt"
	"io"
	"os"
	"runtime"

	"calculator/editor"
	"calculator/internal/scheme"
)

// IsTerminalFile reports whether f refers to an interactive TTY device.
func IsTerminalFile(f *os.File) bool {
	if f == nil {
		return false
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		return editor.NewTTY(f, nil).IsTerminal()
	}
	fi, err := f.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}

// HasPipedStdin reports whether f carries non-empty piped or redirected file input
// rather than a TTY, /dev/null character device, or already-closed empty pipe
// (such as desktop/WM launchers like niri passing Stdio::null()).
func HasPipedStdin(f *os.File) bool {
	if f == nil || IsTerminalFile(f) {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	mode := fi.Mode()
	if (mode & os.ModeCharDevice) != 0 {
		return false
	}
	if mode.IsRegular() {
		return fi.Size() > 0
	}
	if (mode & os.ModeNamedPipe) != 0 {
		return !isClosedEmptyPipe(f)
	}
	return false
}

func openInitialBuffers(app *EditorApp, opts EditorOptions) error {
	for i := len(opts.ExtraPaths) - 1; i >= 0; i-- {
		if err := app.OpenInitialFile(opts.ExtraPaths[i]); err != nil {
			return err
		}
	}
	if opts.Path != "" {
		if err := app.OpenInitialFile(opts.Path); err != nil {
			return err
		}
	}
	if opts.PagerMode {
		if b := app.Session().ActiveBuffer(); b != nil {
			b.SetReadOnly(true)
		}
	}
	return nil
}

func initEditorApp(width, height int, initial *editor.Buffer, opts EditorOptions) (*EditorApp, error) {
	var baseEnv *scheme.Environment
	if opts.Bootstrap {
		env, err := scheme.InitEnvironment()
		if err != nil {
			return nil, err
		}
		scheme.SetEnvironment(env)
		if err := scheme.BootstrapTyped(env, os.Stderr); err != nil {
			return nil, err
		}
		scheme.SetCompilerOpt(env, opts.Opt)
		baseEnv = env
	}

	var app *EditorApp
	var err error
	if baseEnv != nil {
		app, err = NewEditorAppWithEnvOptions(baseEnv, width, height, initial, opts)
	} else {
		app, err = NewEditorAppWithOptions(width, height, initial, opts)
		if err == nil && opts.Opt {
			scheme.SetCompilerOpt(app.Env(), true)
		}
	}
	if err != nil {
		return nil, err
	}
	if err := openInitialBuffers(app, opts); err != nil {
		app.Close()
		return nil, err
	}
	app.ApplyInitialPosition(opts)
	if err := app.ApplyStartupDirectives(opts); err != nil {
		app.Close()
		return nil, err
	}
	return app, nil
}

// RunCLI launches the interactive terminal UI (TUI) editor with opts.
func RunCLI(opts EditorOptions) error {
	pipedStdin := HasPipedStdin(os.Stdin) && opts.Path == "" && len(opts.ExtraPaths) == 0

	var tty *editor.TTY
	var initial *editor.Buffer
	if pipedStdin {
		raw, err := io.ReadAll(os.Stdin)
		if err != nil {
			return fmt.Errorf("read stdin scrollback: %w", err)
		}
		initial = NewPagerBuffer(raw)
		opts.PagerMode = true
		tty, err = editor.OpenControllingTTY()
		if err != nil {
			return fmt.Errorf("open controlling tty: %w", err)
		}
		defer tty.Close()
	} else {
		if opts.Path == "" && len(opts.ExtraPaths) == 0 {
			initial = editor.NewBuffer("*scratch*", DefaultScratchContent)
		}
		tty = editor.NewTTY(os.Stdin, os.Stdout)
	}

	w, h, err := tty.Size()
	if err != nil || w <= 0 || h <= 0 {
		w, h = 80, 24
	}
	opts.ClipboardWriter = tty
	if opts.ClipboardMode != editor.OSC52Disabled {
		opts.SystemClipboard = true
	}

	app, err := initEditorApp(w, h, initial, opts)
	if err != nil {
		return err
	}
	defer app.Close()
	return app.Session().Run(tty)
}
