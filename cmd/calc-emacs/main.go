//go:build !js || !wasm

package main

import (
	"fmt"
	"os"
	"runtime"
	"strings"

	"calculator/internal/editorapp"
	"calculator/internal/scheme"
	"calculator/stdlib"
)

func init() {
	scheme.SetStdlibFS(stdlib.FS())
}

type cliAction uint8

const (
	actionEditor cliAction = iota
	actionHelp
	actionVersion
	actionBatch
)

type uiMode uint8

const (
	uiAuto uiMode = iota
	uiTUI
	uiGUI
)

type standaloneConfig struct {
	action     cliAction
	ui         uiMode
	editorOpts editorapp.EditorOptions
	batchEval  []string
	batchFile  string
	batchREPL  bool
	batchCheck bool
	batchTyped bool
	batchVM    bool
}

func parseStandaloneArgs(args []string) (standaloneConfig, error) {
	cfg := standaloneConfig{
		action:     actionEditor,
		ui:         uiAuto,
		editorOpts: editorapp.DefaultEditorOptions(),
	}
	cfg.editorOpts.AutoStartLSP = true

	var rawEvals []string
	var positional []string
	stopOpts := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !stopOpts && arg == "--" {
			stopOpts = true
			continue
		}
		if !stopOpts {
			switch {
			case arg == "-h" || arg == "--help":
				cfg.action = actionHelp
				continue
			case arg == "-V" || arg == "--version":
				cfg.action = actionVersion
				continue
			case arg == "-nw" || arg == "--nw" || arg == "--no-window-system" || arg == "--tui" || arg == "--edit":
				cfg.ui = uiTUI
				continue
			case arg == "-g" || arg == "--gui":
				cfg.ui = uiGUI
				continue
			case arg == "--pager":
				cfg.editorOpts.PagerMode = true
				continue
			case arg == "--batch":
				cfg.action = actionBatch
				continue
			case arg == "--check":
				cfg.batchCheck = true
				cfg.action = actionBatch
				continue
			case arg == "--typed":
				cfg.batchTyped = true
				cfg.action = actionBatch
				continue
			case arg == "--vm":
				cfg.batchVM = true
				continue
			case arg == "-r" || arg == "--repl":
				cfg.batchREPL = true
				cfg.action = actionBatch
				continue
			case arg == "-M" || arg == "--mode" || strings.HasPrefix(arg, "--mode="):
				flagName := "--mode"
				if arg == "-M" {
					flagName = "-M"
				}
				val, nextI, err := editorapp.ExtractFlagValue(args, i, flagName)
				if err != nil {
					return cfg, err
				}
				cfg.editorOpts.InitialMode = val
				i = nextI
				continue
			case arg == "--funcall" || strings.HasPrefix(arg, "--funcall="):
				val, nextI, err := editorapp.ExtractFlagValue(args, i, "--funcall")
				if err != nil {
					return cfg, err
				}
				cfg.editorOpts.Funcalls = append(cfg.editorOpts.Funcalls, val)
				i = nextI
				continue
			case arg == "-e" || arg == "--eval" || strings.HasPrefix(arg, "--eval="):
				flagName := "--eval"
				if arg == "-e" {
					flagName = "-e"
				}
				val, nextI, err := editorapp.ExtractFlagValue(args, i, flagName)
				if err != nil {
					return cfg, err
				}
				rawEvals = append(rawEvals, val)
				i = nextI
				continue
			case arg == "-f" || arg == "--file" || strings.HasPrefix(arg, "--file="):
				flagName := "--file"
				if arg == "-f" {
					flagName = "-f"
				}
				val, nextI, err := editorapp.ExtractFlagValue(args, i, flagName)
				if err != nil {
					return cfg, err
				}
				cfg.batchFile = val
				cfg.action = actionBatch
				i = nextI
				continue
			}

			consumed, nextI, err := editorapp.ApplyEditorCLIFlag(&cfg.editorOpts, args, i)
			if err != nil {
				return cfg, err
			}
			if consumed {
				i = nextI
				continue
			}
			if strings.HasPrefix(arg, "-") {
				return cfg, fmt.Errorf("unknown flag: %s (try --help)", arg)
			}
		}
		positional = append(positional, arg)
	}

	if cfg.action == actionBatch {
		cfg.batchEval = rawEvals
		if cfg.batchFile == "" && len(positional) > 0 {
			cfg.batchFile = positional[0]
		}
		return cfg, nil
	}

	cfg.editorOpts.EvalExprs = rawEvals
	if len(positional) > 0 {
		cfg.editorOpts.Path = positional[0]
		if len(positional) > 1 {
			cfg.editorOpts.ExtraPaths = positional[1:]
		}
	}
	return cfg, nil
}

func shouldUseGUI(cfg standaloneConfig, hasGUI, pipedStdin bool, goos string, getenv func(string) string) (bool, error) {
	switch cfg.ui {
	case uiTUI:
		return false, nil
	case uiGUI:
		if !hasGUI {
			return false, fmt.Errorf("GUI mode requires the full build (-tags gui); this slim binary only supports TUI (-nw)")
		}
		return true, nil
	default: // uiAuto
		if !hasGUI {
			return false, nil
		}
		if cfg.editorOpts.PagerMode || pipedStdin {
			return false, nil
		}
		if goos == "linux" && getenv("DISPLAY") == "" && getenv("WAYLAND_DISPLAY") == "" && getenv("SDL_VIDEODRIVER") == "" {
			return false, nil
		}
		return true, nil
	}
}

func buildEditionLabel(hasGUI bool) string {
	if hasGUI {
		return "full (SDL3 GUI + TUI)"
	}
	return "tui-only (slim)"
}

func usageText(hasGUI bool) string {
	defaultDesc := "SDL3 GUI (or TUI when piped / -nw / headless Linux)"
	if !hasGUI {
		defaultDesc = "Terminal UI (TUI-only slim build)"
	}
	return fmt.Sprintf(`ParenPoint — Scheme-hosted Emacs-style editor [%s]

Usage:
  ParenPoint [options] [+line[:col]] [file ...]

Default behavior:
  Enters the editor directly (%s).

UI Mode Flags:
  -nw, --nw, --no-window-system, --tui
                          Run terminal UI (TUI) inside the current terminal
  -g, --gui               Force SDL3 desktop GUI (requires -tags gui full build)
  --pager                 Open file or piped stdin in read-only pager mode

Editor Startup Modes & Flags:
  -M, --mode <mode>       Set initial major mode (e.g. scheme, go, org, text)
  --funcall <cmd>         Invoke editor command on startup (e.g. magit-status, dired, eshell)
  -e, --eval <expr>       Evaluate Scheme expression in editor on startup (or headless with --batch)
  +line[:col]             Jump to 1-based line (and optional column)
  -q, --no-init-file      Do not load ~/.parenpoint.scm or ~/.config/parenpoint/init.scm
                          (legacy ~/.calc-emacs.scm and ~/.config/calculator/init.scm still work)
  --no-lsp                Disable automatic LSP server startup
  --input-line N          Kitty scrollback pager alignment
  --cursor-line N         Kitty scrollback cursor row
  --cursor-column N       Kitty scrollback cursor column
  --clipboard 0|1|2       OSC 52 mode (0=off, 1=BEL, 2=ST)
  --mouse 0|1|2           SGR mouse mode (0=off, 1=drag, 2=all motion)

GUI Options:
  --font <path>           Override primary monospace font
  --cjk-font <path>       Override CJK fallback font
  --font-size <pt>        Override GUI font size (8..42)
  --mac-cmd-meta / --no-mac-cmd-meta
  --invert-scroll
  --cursor-trail-ms <ms>
  --cursor-trail-threshold <cells>

Headless / Compiler Modes:
  --batch                 Run without opening editor UI (with -e, -f, -r, --check, or --typed)
  -f, --file <file>       Execute Scheme source file headless
  -r, --repl              Start interactive Scheme REPL
  --check [file]          Run Typed Scheme static type checker without execution
  --typed [file]          Type-check and execute Scheme program
  --vm / --opt / --bootstrap
                          Use Core bytecode VM / Scheme optimizer / two-gen bootstrap

Info:
  -h, --help              Show this help
  -V, --version           Show edition info
`, buildEditionLabel(hasGUI), defaultDesc)
}

func runBatch(cfg standaloneConfig) error {
	scheme.SetShow(true)
	env, err := scheme.InitEnvironment()
	if err != nil {
		return err
	}
	scheme.SetEnvironment(env)
	if cfg.editorOpts.Bootstrap {
		if err := scheme.BootstrapTyped(env, os.Stderr); err != nil {
			return err
		}
	}
	scheme.SetCompilerOpt(env, cfg.editorOpts.Opt)

	if cfg.batchCheck || cfg.batchTyped {
		var cliArgs []string
		if cfg.batchTyped {
			cliArgs = append(cliArgs, "--typed")
		} else {
			cliArgs = append(cliArgs, "--check")
		}
		switch {
		case cfg.batchFile != "":
			cliArgs = append(cliArgs, "-f", cfg.batchFile)
		case len(cfg.batchEval) > 0:
			cliArgs = append(cliArgs, "-e", strings.Join(cfg.batchEval, "\n"))
		case cfg.batchREPL:
			cliArgs = append(cliArgs, "-r")
		default:
			return fmt.Errorf("--check/--typed requires a file, -e/--eval, or -r/--repl")
		}
		return scheme.TypedCLI(cliArgs, env, os.Stdin, os.Stdout, os.Stderr)
	}

	if cfg.batchREPL {
		replExpr := `(displayln "type 'exit to exit") (define (foldr func init l) (if (null? l) init (func (car l) (foldr func init (cdr l))))) (let loop () (let ((x (readline))) (if (or (eof-object? x) (eq? x 'exit)) (displayln "good bye!") (loop))))`
		_, err = scheme.Process(replExpr)
		return err
	}

	if cfg.batchFile != "" {
		src, err := scheme.ReadSourceFile(cfg.batchFile)
		if err != nil {
			return err
		}
		scheme.SetShow(false)
		if cfg.batchVM {
			_, err = scheme.ProcessVMFile(cfg.batchFile, src)
			return err
		}
		_, err = scheme.ProcessFile(cfg.batchFile, src)
		return err
	}

	if len(cfg.batchEval) > 0 {
		for _, expr := range cfg.batchEval {
			if cfg.batchVM {
				_, err = scheme.ProcessVMFile("<eval>", expr)
			} else {
				_, err = scheme.Process(expr)
			}
			if err != nil {
				return err
			}
		}
		return nil
	}

	return fmt.Errorf("--batch requires -e/--eval, -f/--file, -r/--repl, --check, or --typed")
}

func run(args []string) error {
	cfg, err := parseStandaloneArgs(args)
	if err != nil {
		return err
	}
	switch cfg.action {
	case actionHelp:
		fmt.Print(usageText(editorapp.HasGUI))
		return nil
	case actionVersion:
		fmt.Printf("ParenPoint (calc-emacs) [%s]\n", buildEditionLabel(editorapp.HasGUI))
		return nil
	case actionBatch:
		return runBatch(cfg)
	default:
		pipedStdin := editorapp.HasPipedStdin(os.Stdin) && cfg.editorOpts.Path == "" && len(cfg.editorOpts.ExtraPaths) == 0
		useGUI, err := shouldUseGUI(cfg, editorapp.HasGUI, pipedStdin, runtime.GOOS, os.Getenv)
		if err != nil {
			return err
		}
		if useGUI {
			return editorapp.RunGUI(cfg.editorOpts)
		}
		return editorapp.RunCLI(cfg.editorOpts)
	}
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
