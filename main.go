//go:build !js || !wasm

package main

import (
	"fmt"
	"io"
	"os"
	"runtime"

	"calculator/editor"
	"calculator/internal/editorapp"
	"calculator/internal/scheme"
)

func main() {
	scheme.SetShow(true)
	var opt, bootstrap, useVM bool
flags:
	for i := 1; i < len(os.Args); {
		switch os.Args[i] {
		case "--opt":
			opt = true
		case "--bootstrap":
			bootstrap = true
		case "--vm":
			useVM = true
		case "--typed", "--check", "--edit", "--gui":
			i++
			continue
		default:
			break flags
		}
		os.Args = append(os.Args[:i], os.Args[i+1:]...)
	}
	if !bootstrap && len(os.Args) > 1 && os.Args[1] == "--edit" {
		if err := runEditorCLI(os.Args[2:], opt, false); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if !bootstrap && len(os.Args) > 1 && os.Args[1] == "--gui" {
		if err := runEditorGUI(os.Args[2:], opt, false); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	env, err := scheme.InitEnvironment()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	scheme.SetEnvironment(env)
	if bootstrap {
		if err := scheme.BootstrapTyped(env, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if len(os.Args) == 1 {
			return
		}
	}
	scheme.SetCompilerOpt(env, opt)
	if len(os.Args) > 1 && os.Args[1] == "--edit" {
		if err := runEditorCLI(os.Args[2:], opt, bootstrap); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--gui" {
		if err := runEditorGUI(os.Args[2:], opt, bootstrap); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "--check" || os.Args[1] == "--typed") {
		if err := scheme.TypedCLI(os.Args[1:], env, os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	input := getExpression()
	if input == "" {
		return
	}
	if useVM {
		if os.Args[1] == "-f" || os.Args[1] == "--file" {
			_, err = scheme.ProcessVMFile(os.Args[2], input)
		} else {
			_, err = scheme.ProcessVMFile("<input>", input)
		}
	} else if os.Args[1] == "-f" || os.Args[1] == "--file" {
		_, err = scheme.ProcessFile(os.Args[2], input)
	} else {
		_, err = scheme.Process(input)
	}
	if err != nil {
		fmt.Println(err)
		return
	}
}

func isFileTerminal(f *os.File) bool {
	if f == nil {
		return false
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		return editor.NewTTY(f, nil).IsTerminal()
	}
	fi, err := f.Stat()
	return err == nil && (fi.Mode()&os.ModeCharDevice) != 0
}

func runEditorCLI(args []string, opt, bootstrap bool) error {
	opts, err := editorapp.ParseEditorCLIArgs(args)
	if err != nil {
		return err
	}
	if opt {
		opts.Opt = true
	}
	if bootstrap {
		opts.Bootstrap = true
	}

	pipedStdin := !isFileTerminal(os.Stdin) && opts.Path == ""

	var tty *editor.TTY
	var initial *editor.Buffer
	if pipedStdin {
		raw, readErr := io.ReadAll(os.Stdin)
		if readErr != nil {
			return fmt.Errorf("read stdin scrollback: %w", readErr)
		}
		initial = editorapp.NewPagerBuffer(raw)
		opts.PagerMode = true
		tty, err = editor.OpenControllingTTY()
		if err != nil {
			return fmt.Errorf("open controlling tty: %w", err)
		}
		defer tty.Close()
	} else {
		if opts.Path == "" {
			initial = editor.NewBuffer("*scratch*", editorapp.DefaultScratchContent)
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

	var app *editorapp.EditorApp
	if opts.Bootstrap {
		app, err = editorapp.NewEditorAppWithEnvOptions(scheme.GetEnvironment(), w, h, initial, opts)
	} else {
		app, err = editorapp.NewEditorAppWithOptions(w, h, initial, opts)
		if err == nil && opts.Opt {
			scheme.SetCompilerOpt(app.Env(), true)
		}
	}
	if err != nil {
		return err
	}
	defer app.Close()
	if !pipedStdin && opts.Path != "" {
		if err := app.OpenInitialFile(opts.Path); err != nil {
			return err
		}
	}
	app.ApplyInitialPosition(opts)
	return app.Session().Run(tty)
}

func getExpression() string {
	input := ""
	var err error
	if len(os.Args) <= 1 {
		fmt.Println("usage: calculator [option] <code>\n",
			"        -r/--repl to enter repl\n",
			"        -f/--file to read code from file\n",
			"        -e/--eval to read from arguments\n",
			"        --edit [opts] [+line[:col]] [file] to launch the Scheme-hosted TUI editor\n",
			"               (--input-line, --cursor-line, --cursor-column, --clipboard 0|1|2, --mouse 0|1|2, --no-lsp, -q/--no-init-file)\n",
			"        --gui  [opts] [+line[:col]] [file] to launch the SDL3 GUI editor (requires -tags gui)\n",
			"               (--font, --cjk-font, --font-size, --no-mac-cmd-meta, --invert-scroll, --cursor-trail-ms, --cursor-trail-threshold, --no-lsp, -q/--no-init-file)\n",
			"        --check or --typed before -e, -f or -r\n",
			"        --opt enables the Scheme optimizer\n",
			"        --vm compiles to Core bytecode and runs on the bytecode VM\n",
			"        --bootstrap first builds two checked generations")
		return ""
	}
	switch os.Args[1] {
	case "--file", "-f":
		filepath := os.Args[2]
		input, err = scheme.ReadSourceFile(filepath)
		if err != nil {
			fmt.Println(err)
			return ""
		}
		scheme.SetShow(false)
	case "--eval", "-e":
		input = os.Args[2]
	case "--repl", "-r":
		input = "(displayln \"type 'exit to exit\") (define (foldr func init l) (if (null? l) init (func (car l) (foldr func init (cdr l))))) (let loop () (let ((x (readline))) (if (or (eof-object? x) (eq? x 'exit)) (displayln \"good bye!\")(loop))))"
	default:
		fmt.Println("usage: calculator [option] <code>\n",
			"        -r/--repl to enter repl\n",
			"        -f/--file to read code from file\n",
			"        -e/--eval to read from arguments\n",
			"        --edit [opts] [+line[:col]] [file] to launch the Scheme-hosted TUI editor\n",
			"               (--input-line, --cursor-line, --cursor-column, --clipboard 0|1|2, --mouse 0|1|2, --no-lsp, -q/--no-init-file)\n",
			"        --gui  [opts] [+line[:col]] [file] to launch the SDL3 GUI editor (requires -tags gui)\n",
			"               (--font, --cjk-font, --font-size, --no-mac-cmd-meta, --invert-scroll, --cursor-trail-ms, --cursor-trail-threshold, --no-lsp, -q/--no-init-file)\n",
			"        --check or --typed before -e, -f or -r\n",
			"        --opt enables the Scheme optimizer\n",
			"        --vm compiles to Core bytecode and runs on the bytecode VM\n",
			"        --bootstrap first builds two checked generations")
		return ""
	}
	return input
}
