package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"calculator/editor"
)

// DefaultEditorStepBudget caps bytecode VM execution for interactive M-: / C-x C-e / key dispatch
// so runaway expressions cannot freeze the TUI.
const DefaultEditorStepBudget = 200000

// DefaultScratchContent is loaded into *scratch* when launching `--edit` without a file argument.
const DefaultScratchContent = `;; *scratch* — Scheme-hosted editor (scheme-mode)
;; C-x C-e: eval-last-sexp | C-c C-t: scheme-check-types | M-x: commands | M-:: eval | C-x C-c: quit

(define (square [x : Integer]) : Integer
  (* x x))

(square 7)
`

var errEditorStepBudget = errors.New("interrupted: step budget exceeded")

// EditorOptions configures CLI/pager/display/clipboard/init options for EditorApp.
type EditorOptions struct {
	Path                 string
	InputLine            int // 1-based Kitty INPUT_LINE_NUMBER (0 = unset)
	CursorLine           int // 1-based Kitty CURSOR_LINE (0 = unset)
	CursorColumn         int // 1-based Kitty CURSOR_COLUMN (0 = unset)
	GotoLine             int // 1-based line from +<line>[:<col>] (0 = unset)
	GotoCol              int // 1-based col from +<line>:<col> (0 = unset)
	ClipboardMode        int // 0=off, 1=OSC 52 BEL (default), 2=OSC 52 ST
	MouseMode            int // 0=off, 1=SGR button+drag+wheel (default), 2=all motion
	NoInitFile           bool
	AutoStartLSP         bool
	PagerMode            bool
	Opt                  bool
	Bootstrap            bool
	FontPath             string
	CJKFontPath          string
	FontSize             int
	MacNoSwapCmdOpt      bool // false (default) swaps Left Command <-> Left Option on macOS
	InvertScroll         bool // true flips vertical mouse/trackpad scroll direction
	CursorTrailMs        int  // <0 uses GUI default (180ms); 0 disables
	CursorTrailThreshold int  // <0 uses GUI default (1 cell)
	ClipboardWriter      io.Writer
	OnClipboardSet       func(string)
}

// DefaultEditorOptions returns the standard interactive defaults for `--edit`.
func DefaultEditorOptions() EditorOptions {
	return EditorOptions{
		ClipboardMode:        editor.OSC52BEL,
		MouseMode:            editor.MouseModeButtonDrag,
		CursorTrailMs:        -1,
		CursorTrailThreshold: -1,
	}
}

func parseEditorCLIArgs(args []string) (EditorOptions, error) {
	opts := DefaultEditorOptions()
	opts.AutoStartLSP = true
	parseIntArg := func(flagName string, val string) (int, error) {
		n, err := strconv.Atoi(val)
		if err != nil {
			return 0, fmt.Errorf("%s expects an integer, got %q", flagName, val)
		}
		return n, nil
	}
	stopOpts := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !stopOpts && arg == "--" {
			stopOpts = true
			continue
		}
		if !stopOpts {
			switch {
			case arg == "-q" || arg == "--no-init-file":
				opts.NoInitFile = true
				continue
			case arg == "--no-lsp":
				opts.AutoStartLSP = false
				continue
			case arg == "--opt":
				opts.Opt = true
				continue
			case arg == "--bootstrap":
				opts.Bootstrap = true
				continue
			case arg == "--input-line" || strings.HasPrefix(arg, "--input-line="):
				val, nextI, err := extractFlagValue(args, i, "--input-line")
				if err != nil {
					return opts, err
				}
				n, err := parseIntArg("--input-line", val)
				if err != nil {
					return opts, err
				}
				opts.InputLine = n
				i = nextI
				continue
			case arg == "--cursor-line" || strings.HasPrefix(arg, "--cursor-line="):
				val, nextI, err := extractFlagValue(args, i, "--cursor-line")
				if err != nil {
					return opts, err
				}
				n, err := parseIntArg("--cursor-line", val)
				if err != nil {
					return opts, err
				}
				opts.CursorLine = n
				i = nextI
				continue
			case arg == "--cursor-column" || strings.HasPrefix(arg, "--cursor-column="):
				val, nextI, err := extractFlagValue(args, i, "--cursor-column")
				if err != nil {
					return opts, err
				}
				n, err := parseIntArg("--cursor-column", val)
				if err != nil {
					return opts, err
				}
				opts.CursorColumn = n
				i = nextI
				continue
			case arg == "--clipboard" || strings.HasPrefix(arg, "--clipboard="):
				val, nextI, err := extractFlagValue(args, i, "--clipboard")
				if err != nil {
					return opts, err
				}
				n, err := parseIntArg("--clipboard", val)
				if err != nil {
					return opts, err
				}
				if n < editor.OSC52Disabled || n > editor.OSC52ST {
					return opts, fmt.Errorf("--clipboard expects 0, 1, or 2, got %d", n)
				}
				opts.ClipboardMode = n
				i = nextI
				continue
			case arg == "--mouse" || strings.HasPrefix(arg, "--mouse="):
				val, nextI, err := extractFlagValue(args, i, "--mouse")
				if err != nil {
					return opts, err
				}
				n, err := parseIntArg("--mouse", val)
				if err != nil {
					return opts, err
				}
				if n < editor.MouseModeOff || n > editor.MouseModeAllMotion {
					return opts, fmt.Errorf("--mouse expects 0, 1, or 2, got %d", n)
				}
				opts.MouseMode = n
				i = nextI
				continue
			case arg == "--font" || strings.HasPrefix(arg, "--font="):
				val, nextI, err := extractFlagValue(args, i, "--font")
				if err != nil {
					return opts, err
				}
				opts.FontPath = val
				i = nextI
				continue
			case arg == "--cjk-font" || strings.HasPrefix(arg, "--cjk-font="):
				val, nextI, err := extractFlagValue(args, i, "--cjk-font")
				if err != nil {
					return opts, err
				}
				opts.CJKFontPath = val
				i = nextI
				continue
			case arg == "--font-size" || strings.HasPrefix(arg, "--font-size="):
				val, nextI, err := extractFlagValue(args, i, "--font-size")
				if err != nil {
					return opts, err
				}
				n, err := parseIntArg("--font-size", val)
				if err != nil {
					return opts, err
				}
				if n <= 0 {
					return opts, fmt.Errorf("--font-size expects a positive integer, got %d", n)
				}
				opts.FontSize = n
				i = nextI
				continue
			case arg == "--mac-cmd-meta":
				opts.MacNoSwapCmdOpt = false
				continue
			case arg == "--no-mac-cmd-meta":
				opts.MacNoSwapCmdOpt = true
				continue
			case arg == "--invert-scroll":
				opts.InvertScroll = true
				continue
			case arg == "--cursor-trail-ms" || strings.HasPrefix(arg, "--cursor-trail-ms="):
				val, nextI, err := extractFlagValue(args, i, "--cursor-trail-ms")
				if err != nil {
					return opts, err
				}
				n, err := parseIntArg("--cursor-trail-ms", val)
				if err != nil {
					return opts, err
				}
				if n < 0 {
					return opts, fmt.Errorf("--cursor-trail-ms expects a non-negative integer, got %d", n)
				}
				opts.CursorTrailMs = n
				i = nextI
				continue
			case arg == "--cursor-trail-threshold" || strings.HasPrefix(arg, "--cursor-trail-threshold="):
				val, nextI, err := extractFlagValue(args, i, "--cursor-trail-threshold")
				if err != nil {
					return opts, err
				}
				n, err := parseIntArg("--cursor-trail-threshold", val)
				if err != nil {
					return opts, err
				}
				if n < 0 {
					return opts, fmt.Errorf("--cursor-trail-threshold expects a non-negative integer, got %d", n)
				}
				opts.CursorTrailThreshold = n
				i = nextI
				continue
			case len(arg) > 1 && arg[0] == '+':
				line, col, ok := parsePlusLineCol(arg[1:])
				if !ok {
					return opts, fmt.Errorf("invalid +line[:col] argument: %q", arg)
				}
				opts.GotoLine = line
				opts.GotoCol = col
				continue
			case strings.HasPrefix(arg, "-"):
				return opts, fmt.Errorf("unknown --edit flag: %s", arg)
			}
		}
		if opts.Path == "" {
			opts.Path = arg
		}
	}
	return opts, nil
}

func extractFlagValue(args []string, i int, name string) (string, int, error) {
	if strings.HasPrefix(args[i], name+"=") {
		return args[i][len(name)+1:], i, nil
	}
	if i+1 >= len(args) {
		return "", i, fmt.Errorf("%s requires a value", name)
	}
	return args[i+1], i + 1, nil
}

func parsePlusLineCol(s string) (line, col int, ok bool) {
	if s == "" {
		return 0, 0, false
	}
	parts := strings.SplitN(s, ":", 2)
	l, err := strconv.Atoi(parts[0])
	if err != nil || l < 1 {
		return 0, 0, false
	}
	c := 1
	if len(parts) == 2 && parts[1] != "" {
		c, err = strconv.Atoi(parts[1])
		if err != nil || c < 1 {
			return 0, 0, false
		}
	}
	return l, c, true
}

// NewPagerBuffer parses raw ANSI scrollback bytes into a read-only *scrollback* Buffer
// with preserved ANSI color/attribute styles.
func NewPagerBuffer(raw []byte) *editor.Buffer {
	plain, styles := editor.ParseANSI(raw)
	buf := editor.NewBuffer("*scrollback*", plain)
	buf.SetANSIStyles(styles)
	buf.SetReadOnly(true)
	return buf
}

type bufHighlighter struct {
	hl  *editor.SyntaxHighlighter
	rev uint64
}

// EditorApp connects the zero-CGO editor.Session TUI with a live Scheme environment
// running stdlib/editor/*.scm on the Core bytecode VM.
type EditorApp struct {
	session          *editor.Session
	env              *Environment
	evalOut          *bytes.Buffer
	killRing         []string
	stepBudget       int
	clipboardMode    int
	clipboardWriter  io.Writer
	onClipboardSet   func(string)
	lastClipboard    string
	lastClipboardSeq string
	noInitFile       bool

	styles       *editor.StyleTable
	highlighters map[*editor.Buffer]*bufHighlighter
	fileStamps   map[*editor.Buffer]editor.FileStamp

	compileMu      sync.Mutex
	compileProc    *editor.AsyncProcess
	compileNextID  int
	lastCompileCmd string
	compileDir     string
	compileBufName string
	compileErrIdx  int

	eshellMu       sync.Mutex
	eshellSessions map[*editor.Buffer]*editor.EshellSession
	eshellNextID   int

	autoStartLSP bool
	lsp          *editor.LSPManager
	lspSyncedRev map[*editor.Buffer]uint64
	lspXrefStack []lspXrefEntry
	lspComp      *lspCompletionState
	lspMu        sync.Mutex
	lspReqGen    map[string]uint64
	lspWG        sync.WaitGroup
}

// NewEditorApp creates a headless or interactive EditorApp with default options and its
// own isolated Scheme environment layered on top of the standard library.
func NewEditorApp(width, height int, initial *editor.Buffer) (*EditorApp, error) {
	return NewEditorAppWithOptions(width, height, initial, DefaultEditorOptions())
}

// NewEditorAppWithOptions creates an EditorApp configured with opts.
func NewEditorAppWithOptions(width, height int, initial *editor.Buffer, opts EditorOptions) (*EditorApp, error) {
	evalOut := new(bytes.Buffer)
	ioState := &ports{
		in:  &Port{reader: bufio.NewReader(strings.NewReader("")), ready: true},
		out: &Port{writer: evalOut},
	}
	baseEnv, err := sessionEnvironmentOptions(ioState, true, false)
	if err != nil {
		return nil, err
	}
	return newEditorApp(baseEnv, evalOut, width, height, initial, opts)
}

// NewEditorAppWithEnv creates an EditorApp whose child environment sits on top of baseEnv.
func NewEditorAppWithEnv(baseEnv *Environment, width, height int, initial *editor.Buffer) (*EditorApp, error) {
	return NewEditorAppWithEnvOptions(baseEnv, width, height, initial, DefaultEditorOptions())
}

// NewEditorAppWithEnvOptions creates an EditorApp on top of baseEnv with explicit opts.
func NewEditorAppWithEnvOptions(baseEnv *Environment, width, height int, initial *editor.Buffer, opts EditorOptions) (*EditorApp, error) {
	if baseEnv == nil {
		return NewEditorAppWithOptions(width, height, initial, opts)
	}
	return newEditorApp(baseEnv, nil, width, height, initial, opts)
}

func newEditorApp(baseEnv *Environment, evalOut *bytes.Buffer, width, height int, initial *editor.Buffer, opts EditorOptions) (*EditorApp, error) {
	app := &EditorApp{
		session:         editor.NewSession(width, height, initial),
		env:             NewEnvironment(baseEnv),
		evalOut:         evalOut,
		stepBudget:      DefaultEditorStepBudget,
		clipboardMode:   opts.ClipboardMode,
		clipboardWriter: opts.ClipboardWriter,
		onClipboardSet:  opts.OnClipboardSet,
		noInitFile:      opts.NoInitFile,
		styles:          editor.DefaultStyleTable(),
		highlighters:    make(map[*editor.Buffer]*bufHighlighter),
		fileStamps:      make(map[*editor.Buffer]editor.FileStamp),
		compileErrIdx:   -1,
		eshellSessions:  make(map[*editor.Buffer]*editor.EshellSession),
	}
	app.session.SetMouseMode(opts.MouseMode)
	if opts.PagerMode {
		app.session.SetPagerMode(true)
	}
	app.session.OnClipboard = app.copyToClipboard
	app.session.HighlightBufferLine = app.highlightBufferLine
	app.initLSP(opts.AutoStartLSP)

	app.registerPrimitives()
	app.registerLSPPrimitives()
	app.registerProjectPrimitives()
	app.registerCommentPrimitives()
	app.registerEditStructPrimitives()
	app.registerRegistryPrimitives()

	for _, path := range editorSources {
		chunk, _, err := loadEditorChunk(app.env, path)
		if err != nil {
			return nil, err
		}
		if _, err := NewVM(chunk, app.env).Run(); err != nil {
			return nil, fmt.Errorf("init %s: %w", path, err)
		}
	}

	app.session.OnKey = app.dispatchKey

	// Record initial file stamp if initial buffer has a path.
	if b := app.session.ActiveBuffer(); b != nil && b.Path() != "" {
		app.fileStamps[b] = editor.StatFileStamp(b.Path())
	}

	// Initialize buffer mode & syntax highlighter from Scheme.
	if _, err := app.callSchemeFunc("editor-init-mode!", nil, app.stepBudget); err != nil {
		return nil, fmt.Errorf("editor-init-mode!: %w", err)
	}
	app.refreshParenHighlights()

	// Auto-load ~/.calc-emacs.scm (or $XDG_CONFIG_HOME/calculator/init.scm) unless -q/--no-init-file.
	if !opts.NoInitFile {
		if initPath := defaultInitFilePath(); initPath != "" {
			if err := app.LoadInitFile(initPath); err != nil {
				app.session.SetMessage("Init file error: " + err.Error())
			}
		}
	}
	return app, nil
}

// Session returns the underlying editor.Session.
func (a *EditorApp) Session() *editor.Session { return a.session }

// Env returns the live Scheme environment hosting stdlib/editor/*.scm and user evaluations.
func (a *EditorApp) Env() *Environment { return a.env }

// Styles returns the live Dracula/custom StyleTable shared across syntax highlighters.
func (a *EditorApp) Styles() *editor.StyleTable { return a.styles }

func (a *EditorApp) detectBufferMode(buf *editor.Buffer) string {
	if buf == nil {
		return "text-mode"
	}
	firstLine := ""
	if buf.LineCount() > 0 {
		firstLine = buf.Line(0)
	}
	return editor.DetectMode(buf.Name(), buf.Path(), firstLine)
}

func resolveSyntaxMode(buf *editor.Buffer, mode string) string {
	if mode == "lsp-info-mode" && buf != nil {
		switch buf.Name() {
		case lspRefsBufName, lspDiagsBufName:
			return "compilation-mode"
		case lspHoverBufName:
			return "markdown-mode"
		default:
			return "text-mode"
		}
	}
	return mode
}

func (a *EditorApp) getHighlighter(buf *editor.Buffer) *bufHighlighter {
	if buf == nil {
		return nil
	}
	if bh, ok := a.highlighters[buf]; ok {
		return bh
	}
	mode := resolveSyntaxMode(buf, a.detectBufferMode(buf))
	bh := &bufHighlighter{
		hl:  editor.NewSyntaxHighlighter(mode, a.styles),
		rev: buf.Revision(),
	}
	a.highlighters[buf] = bh
	return bh
}

func (a *EditorApp) setBufferSyntaxMode(buf *editor.Buffer, mode string) {
	if buf == nil {
		return
	}
	mode = resolveSyntaxMode(buf, mode)
	if mode == "" {
		mode = "text-mode"
	}
	bh := a.highlighters[buf]
	if bh == nil {
		bh = &bufHighlighter{
			hl:  editor.NewSyntaxHighlighter(mode, a.styles),
			rev: buf.Revision(),
		}
		a.highlighters[buf] = bh
	} else {
		bh.hl.SetMode(mode)
		bh.hl.SetStyles(a.styles)
		bh.rev = buf.Revision()
	}
	if buf == a.session.ActiveBuffer() {
		if mode == "text-mode" {
			a.session.HighlightLine = nil
		} else {
			a.session.HighlightLine = a.highlightActiveLine
		}
	}
}

func (a *EditorApp) highlightBufferLine(buf *editor.Buffer, line int, text string) []editor.Span {
	if buf == nil {
		return nil
	}
	var base []editor.Span
	bh := a.getHighlighter(buf)
	if bh != nil && bh.hl.Mode() != "text-mode" {
		if rev := buf.Revision(); rev != bh.rev {
			bh.hl.InvalidateFrom(0)
			bh.rev = rev
		}
		base = bh.hl.HighlightLine(buf, line, text)
	}
	if a.lsp != nil && buf.Path() != "" {
		if diags := a.lsp.DiagnosticsForPath(buf.Path()); len(diags) > 0 {
			mode := a.detectBufferMode(buf)
			enc := a.lsp.PositionEncoding(mode, buf.Path())
			ov := editor.DiagnosticSpansForLine(buf, line, text, diags, enc, editor.DraculaTheme)
			if len(ov) > 0 {
				return editor.MergeOverlaySpans(base, ov)
			}
		}
	}
	return base
}

func (a *EditorApp) highlightActiveLine(line int, text string) []editor.Span {
	return a.highlightBufferLine(a.session.ActiveBuffer(), line, text)
}

func (a *EditorApp) cleanupBufferState(buf *editor.Buffer) {
	if buf == nil {
		return
	}
	a.lspNotifyClose(buf)
	a.eshellMu.Lock()
	es, ok := a.eshellSessions[buf]
	if ok {
		delete(a.eshellSessions, buf)
	}
	a.eshellMu.Unlock()
	if ok && es != nil {
		es.Interrupt()
	}
	delete(a.highlighters, buf)
	delete(a.fileStamps, buf)
}

func (a *EditorApp) refreshParenHighlights() {
	buf := a.session.ActiveBuffer()
	if buf == nil {
		a.session.SetParenSpans(nil)
		return
	}
	openOff, closeOff, matched := editor.FindMatchingParen(buf, buf.Point(), 0)
	if !matched {
		a.session.SetParenSpans(nil)
		return
	}
	openLine := buf.OffsetToLine(openOff)
	openLS, _ := buf.LineBounds(openLine)
	closeLine := buf.OffsetToLine(closeOff)
	closeLS, _ := buf.LineBounds(closeLine)

	fg := editor.DraculaTheme.BG
	bg := a.styles.Color("paren-match")
	spans := make(map[int][]editor.Span, 2)
	openSpan := editor.Span{Start: openOff - openLS, End: openOff - openLS + 1, FG: fg, BG: bg, Attr: editor.AttrBold}
	closeSpan := editor.Span{Start: closeOff - closeLS, End: closeOff - closeLS + 1, FG: fg, BG: bg, Attr: editor.AttrBold}
	if openLine == closeLine {
		if openSpan.Start <= closeSpan.Start {
			spans[openLine] = []editor.Span{openSpan, closeSpan}
		} else {
			spans[openLine] = []editor.Span{closeSpan, openSpan}
		}
	} else {
		spans[openLine] = []editor.Span{openSpan}
		spans[closeLine] = []editor.Span{closeSpan}
	}
	a.session.SetParenSpans(spans)
}

func (a *EditorApp) resolveCommandDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		if b := a.session.ActiveBuffer(); b != nil && b.Path() != "" {
			dir = filepath.Dir(b.Path())
		}
	}
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = wd
		} else {
			dir = "."
		}
	}
	return editor.ExpandUserPath(dir)
}

func (a *EditorApp) startCompileOrGrep(bufName, title, cmd, dir string) error {
	dir = a.resolveCommandDir(dir)
	a.compileMu.Lock()
	if a.compileProc != nil {
		a.compileProc.Kill()
		a.compileProc = nil
	}
	a.compileNextID++
	procID := a.compileNextID
	if bufName == "*compilation*" {
		a.lastCompileCmd = cmd
	}
	a.compileDir = dir
	a.compileBufName = bufName
	a.compileErrIdx = -1
	a.compileMu.Unlock()

	// Display output buffer in a split window (reuse existing split if already open).
	cur := a.session.ActiveBuffer()
	if cur == nil || cur.Name() != bufName {
		if len(a.session.Windows()) == 1 {
			a.session.SplitWindowBelow()
			a.session.OtherWindow(1)
		} else {
			switched := false
			for _, w := range a.session.Windows() {
				if w.Buffer != nil && w.Buffer.Name() == bufName {
					a.session.SetActiveWindow(w)
					switched = true
					break
				}
			}
			if !switched {
				a.session.OtherWindow(1)
			}
		}
	}
	if old := a.session.FindBuffer(bufName); old != nil {
		a.cleanupBufferState(old)
		a.session.KillBuffer(bufName)
	}
	header := fmt.Sprintf("-*- mode: compilation; default-directory: %q -*-\n%s started: %s\n\n", dir, title, cmd)
	compBuf := editor.NewBuffer(bufName, header)
	compBuf.SetReadOnly(true)
	a.session.AddBuffer(compBuf)
	a.setBufferSyntaxMode(compBuf, "compilation-mode")

	proc, err := editor.StartProcess(procID, dir, cmd, func(ev editor.ProcessEvent) {
		a.session.PostEvent(func() {
			a.compileMu.Lock()
			currentID := a.compileNextID
			a.compileMu.Unlock()
			if procID != currentID {
				return
			}
			if len(ev.Chunk) > 0 {
				editor.AppendANSIOutput(compBuf, ev.Chunk)
			}
			if ev.Done {
				status := "finished"
				if ev.ExitCode != 0 || ev.Err != nil {
					status = "exited abnormally"
				}
				footer := fmt.Sprintf("\n%s %s (exit %d, %s)\n", title, status, ev.ExitCode, ev.Duration.Round(time.Millisecond))
				editor.AppendANSIOutput(compBuf, []byte(footer))
				a.session.SetMessage(fmt.Sprintf("%s %s (exit %d)", title, status, ev.ExitCode))
			}
		})
	})
	if err != nil {
		editor.AppendANSIOutput(compBuf, []byte("Failed to start command: "+err.Error()+"\n"))
		return err
	}
	a.compileMu.Lock()
	if a.compileNextID == procID {
		a.compileProc = proc
	} else {
		proc.Kill()
	}
	a.compileMu.Unlock()
	return nil
}

func (a *EditorApp) resolveErrorBuffer(bufName string) (*editor.Buffer, string) {
	a.compileMu.Lock()
	dir := a.compileDir
	defaultName := a.compileBufName
	a.compileMu.Unlock()

	if bufName != "" {
		return a.session.FindBuffer(bufName), dir
	}
	if active := a.session.ActiveBuffer(); active != nil {
		if active.Name() == "*compilation*" || active.Name() == "*grep*" {
			return active, dir
		}
	}
	if defaultName != "" {
		if b := a.session.FindBuffer(defaultName); b != nil {
			return b, dir
		}
	}
	if b := a.session.FindBuffer("*compilation*"); b != nil {
		return b, dir
	}
	if b := a.session.FindBuffer("*grep*"); b != nil {
		return b, dir
	}
	return a.session.ActiveBuffer(), dir
}

func (a *EditorApp) getOrCreateEshell(buf *editor.Buffer, dir string) *editor.EshellSession {
	if buf == nil {
		return nil
	}
	a.eshellMu.Lock()
	defer a.eshellMu.Unlock()
	if es, ok := a.eshellSessions[buf]; ok {
		return es
	}
	if dir == "" {
		if wd, err := os.Getwd(); err == nil {
			dir = wd
		} else {
			dir = "."
		}
	}
	es := editor.NewEshellSession(dir)
	a.eshellSessions[buf] = es
	return es
}

// SetClipboardWriter sets the io.Writer receiving OSC 52 clipboard escape sequences.
func (a *EditorApp) SetClipboardWriter(w io.Writer) { a.clipboardWriter = w }

// SetClipboardMode sets the OSC 52 mode (0=off, 1=BEL, 2=ST).
func (a *EditorApp) SetClipboardMode(mode int) { a.clipboardMode = mode }

// LastClipboard returns the most recent text copied to clipboard via OSC 52 / kill-ring.
func (a *EditorApp) LastClipboard() string { return a.lastClipboard }

// LastClipboardSequence returns the most recent OSC 52 escape sequence generated.
func (a *EditorApp) LastClipboardSequence() string { return a.lastClipboardSeq }

// SetClipboardHandler registers a frontend callback invoked whenever the editor copies text.
func (a *EditorApp) SetClipboardHandler(fn func(string)) {
	a.onClipboardSet = fn
}

func (a *EditorApp) copyToClipboard(text string) {
	if text == "" {
		return
	}
	a.lastClipboard = text
	if a.onClipboardSet != nil {
		a.onClipboardSet(text)
	}
	if a.clipboardWriter != nil {
		a.lastClipboardSeq = editor.OSC52Sequence(text, a.clipboardMode)
		_ = editor.WriteOSC52(a.clipboardWriter, text, a.clipboardMode)
	}
}

func defaultInitFilePath() string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		p := filepath.Join(home, ".calc-emacs.scm")
		if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
			return p
		}
	}
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" && home != "" {
		xdg = filepath.Join(home, ".config")
	}
	if xdg != "" {
		p := filepath.Join(xdg, "calculator", "init.scm")
		if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
			return p
		}
	}
	return ""
}

// LoadInitFile compiles and executes a Scheme init file in the editor environment.
// If path is empty, it resolves ~/.calc-emacs.scm or $XDG_CONFIG_HOME/calculator/init.scm.
func (a *EditorApp) LoadInitFile(path string) error {
	resolved := path
	if resolved == "" {
		resolved = defaultInitFilePath()
		if resolved == "" {
			return fmt.Errorf("no init file found (~/.calc-emacs.scm)")
		}
	} else {
		resolved = editor.ExpandUserPath(resolved)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return err
	}
	source := string(data)
	var chunk *VMChunk
	var cachePath string
	if cacheDir, cacheErr := os.UserCacheDir(); cacheErr == nil && cacheDir != "" {
		cachePath = filepath.Join(cacheDir, "calculator", fmt.Sprintf("init-%016x.sbc", HashSBCSource(resolved)))
		if cached, ok := LoadSBCCache(cachePath, source); ok {
			chunk = cached
		}
	}
	if chunk == nil {
		chunk, err = CompileSource(resolved, source, a.env)
		if err != nil {
			return err
		}
		if cachePath != "" {
			_ = SaveSBCCache(cachePath, source, chunk)
		}
	}
	_, err = runVMWithBudget(NewVM(chunk, a.env), a.stepBudget)
	return err
}

// ApplyInitialPosition positions the cursor and viewport according to Kitty scrollback
// alignment flags (--input-line, --cursor-line, --cursor-column) or +line[:col].
func (a *EditorApp) ApplyInitialPosition(opts EditorOptions) {
	buf := a.session.ActiveBuffer()
	win := a.session.ActiveWindow()
	if buf == nil || win == nil {
		return
	}
	totalLines := buf.LineCount()
	if totalLines <= 0 {
		return
	}
	maxLine := totalLines - 1
	vh := win.ViewportHeight(a.session.ShowModeLine && !a.session.PagerMode)
	if vh < 1 {
		vh = 1
	}
	clampLine := func(l int) int {
		if l < 0 {
			return 0
		}
		if l > maxLine {
			return maxLine
		}
		return l
	}

	switch {
	case opts.InputLine > 0:
		// Kitty scrollback_pager alignment (kitty-qemacs qe.c:11033):
		// INPUT_LINE_NUMBER is the 1-based line at the top of Kitty's live viewport;
		// CURSOR_LINE is the 1-based row inside that viewport; CURSOR_COLUMN is 1-based column.
		topLine := clampLine(opts.InputLine - 1)
		targetLine := topLine
		if opts.CursorLine > 0 {
			targetLine = clampLine(topLine + (opts.CursorLine - 1))
		}
		targetCol := 0
		if opts.CursorColumn > 0 {
			targetCol = opts.CursorColumn - 1
		}
		off := buf.LineColToOffset(targetLine, targetCol)
		buf.SetPoint(off)
		win.Point = off
		if targetLine < topLine {
			topLine = targetLine
		} else if targetLine >= topLine+vh {
			topLine = clampLine(targetLine - vh + 1)
		}
		win.ScrollTop = topLine
		a.session.Frame().ScrollLine = topLine
	case opts.CursorLine > 0:
		targetLine := clampLine(opts.CursorLine - 1)
		targetCol := 0
		if opts.CursorColumn > 0 {
			targetCol = opts.CursorColumn - 1
		}
		off := buf.LineColToOffset(targetLine, targetCol)
		buf.SetPoint(off)
		win.Point = off
		win.EnsureCursorVisible(a.session.ShowModeLine, a.session.PagerMode)
		a.session.Frame().ScrollLine = win.ScrollTop
	case opts.GotoLine > 0:
		targetLine := clampLine(opts.GotoLine - 1)
		targetCol := 0
		if opts.GotoCol > 0 {
			targetCol = opts.GotoCol - 1
		}
		off := buf.LineColToOffset(targetLine, targetCol)
		buf.SetPoint(off)
		win.Point = off
		win.ScrollTop = clampLine(targetLine - vh/2)
		win.EnsureCursorVisible(a.session.ShowModeLine, a.session.PagerMode)
		a.session.Frame().ScrollLine = win.ScrollTop
	case opts.PagerMode:
		targetLine := maxLine
		if targetLine > 0 && buf.LineLen(targetLine) == 0 {
			targetLine--
		}
		off := buf.LineColToOffset(targetLine, 0)
		buf.SetPoint(off)
		win.Point = off
		topLine := totalLines - vh
		if topLine < 0 {
			topLine = 0
		}
		win.ScrollTop = topLine
		a.session.Frame().ScrollLine = topLine
	}
}

// OpenInitialFile opens path in the editor session (creating a fresh buffer with that path
// if the file does not yet exist) and initializes its Scheme mode.
func (a *EditorApp) OpenInitialFile(path string) error {
	if path == "" {
		return nil
	}
	path = editor.ExpandUserPath(path)
	buf, err := editor.LoadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			name := filepath.Base(path)
			if name == "" || name == "." || name == string(filepath.Separator) {
				name = path
			}
			buf = editor.NewBuffer(name, "")
			buf.SetPath(path)
		} else {
			return err
		}
	}
	a.session.AddBuffer(buf)
	if buf.Path() != "" {
		a.fileStamps[buf] = editor.StatFileStamp(buf.Path())
	}
	if a.session.FindBuffer("*scratch*") != nil && len(a.session.Buffers()) > 1 {
		a.session.KillBuffer("*scratch*")
	}
	_, err = a.callSchemeFunc("editor-init-mode!", nil, a.stepBudget)
	a.lspNotifyOpen(buf)
	a.refreshParenHighlights()
	return err
}

func (a *EditorApp) dispatchKey(key string) bool {
	res, err := a.callSchemeFunc("editor-dispatch-key", []Expr{newString(key)}, a.stepBudget)
	if err != nil {
		a.session.SetMessage("Error: " + err.Error())
		a.lspCheckBufferChange(a.session.ActiveBuffer())
		a.refreshParenHighlights()
		return true
	}
	a.lspCheckBufferChange(a.session.ActiveBuffer())
	a.refreshParenHighlights()
	return isTrue(res)
}

func (a *EditorApp) callSchemeFunc(name string, args []Expr, budget int) (Expr, error) {
	fn, err := a.env.Lookup(name)
	if err != nil {
		return nil, err
	}
	if c, ok := fn.(*VMClosure); ok {
		return runVMClosureBudget(c, args, a.env, budget)
	}
	// Fallback if the user rebound the function to a non-VM callable at runtime.
	quoted := make([]Expr, 0, len(args)+1)
	quoted = append(quoted, Symbol{content: name})
	for _, arg := range args {
		quoted = append(quoted, makeList(Symbol{content: "quote"}, arg))
	}
	chunk, err := CompileExpr(makeList(quoted...), a.env)
	if err != nil {
		return nil, err
	}
	return runVMWithBudget(NewVM(chunk, a.env), budget)
}

func runVMClosureBudget(c *VMClosure, args []Expr, callerEnv *Environment, budget int) (Expr, error) {
	env := c.env
	if env == nil {
		env = callerEnv
	}
	vm := &VM{
		chunk:       c.proto.chunk,
		env:         env,
		stack:       make([]vmVal, 64),
		frames:      make([]vmFrame, 32),
		cacheChunk:  c.proto.chunk,
		globalCache: make([]vmGlobalEntry, len(c.proto.chunk.globals)),
	}
	vm.ensureStack(len(args) + c.proto.numLocals + 16)
	vm.stack[0] = vmVal{ref: c}
	for i, arg := range args {
		vm.stack[1+i] = vmValFromExpr(arg)
	}
	vm.sp = 1 + len(args)
	if err := vm.callClosure(c, len(args), false); err != nil {
		return nil, err
	}
	return runVMWithBudget(vm, budget)
}

func runVMWithBudget(vm *VM, budget int) (Expr, error) {
	if budget <= 0 {
		budget = DefaultEditorStepBudget
	}
	if !vm.RunSteps(budget) {
		vm.Cancel()
		return nil, errEditorStepBudget
	}
	return vm.Result()
}

func (a *EditorApp) evalVMSource(source string, budget int) Expr {
	if a.evalOut != nil {
		a.evalOut.Reset()
	}
	chunk, err := CompileSource("<minibuffer>", source, a.env)
	if err != nil {
		return makeList(Symbol{content: "error"}, newString(err.Error()))
	}
	res, err := runVMWithBudget(NewVM(chunk, a.env), budget)
	printed := ""
	if a.evalOut != nil {
		printed = strings.TrimRight(a.evalOut.String(), "\n")
		a.evalOut.Reset()
	}
	if err != nil {
		return makeList(Symbol{content: "error"}, newString(err.Error()))
	}
	resStr := ""
	if res != nil {
		text, fmtErr := formatValue(res)
		if fmtErr != nil {
			return makeList(Symbol{content: "error"}, newString(fmtErr.Error()))
		}
		resStr = text
	}
	out := resStr
	if printed != "" {
		printed = strings.ReplaceAll(printed, "\n", " | ")
		if resStr == "" || resStr == "'ok" {
			out = printed
		} else {
			out = printed + " => " + resStr
		}
	}
	return makeList(Symbol{content: "ok"}, newString(out))
}

func findCompilerEnv(env *Environment) *Environment {
	for s := env; s != nil; s = s.parent {
		if s.compiler != nil {
			return s
		}
	}
	return nil
}

func (a *EditorApp) typeCheckActiveBuffer() Expr {
	buf := a.session.ActiveBuffer()
	if buf == nil {
		return makeList(Symbol{content: "ok"}, newString("Void"))
	}
	file := buf.Path()
	if file == "" {
		file = buf.Name()
	}
	if file == "" {
		file = "<buffer>"
	}
	return a.typeCheckSource(file, buf.Text())
}

func (a *EditorApp) typeCheckSource(file, source string) Expr {
	lexer := Lexer{input: source, file: file}
	parser := Parser{tokens: lexer.GetToken()}
	forms, err := parser.ParseSequence()
	if err != nil {
		line, col := 1, 1
		if len(parser.tokens) > 0 {
			pos := parser.tokens[min(parser.position, len(parser.tokens)-1)].Span
			if pos.Line > 0 {
				line = pos.Line
			}
			if pos.Column > 0 {
				col = pos.Column
			}
		}
		return makeList(Symbol{content: "error"}, integer(line), integer(col), newString(err.Error()))
	}
	if len(forms) == 0 {
		return makeList(Symbol{content: "ok"}, newString("Void"))
	}
	stdEnv := findCompilerEnv(a.env)
	if stdEnv == nil || stdEnv.compiler == nil {
		return makeList(Symbol{content: "error"}, integer(1), integer(1), newString("type checker unavailable"))
	}
	checkEnv := NewEnvironment(stdEnv)
	code := forms[0]
	if len(forms) > 1 {
		code = &Pair{car: Symbol{content: "begin"}, cdr: makeList(forms...)}
	}
	result, err := run(stdEnv.compiler.typedStep(code, checkEnv, nil, nil, false))
	if err != nil {
		line, col, msg := parseDiagnosticLocation(file, err.Error())
		return makeList(Symbol{content: "error"}, integer(line), integer(col), newString(msg))
	}
	if result == nil {
		return makeList(Symbol{content: "ok"}, newString("Void"))
	}
	text, err := render(result, writeMode)
	if err != nil {
		return makeList(Symbol{content: "error"}, integer(1), integer(1), newString(err.Error()))
	}
	return makeList(Symbol{content: "ok"}, newString(text))
}

func parseDiagnosticLocation(file, errMsg string) (int, int, string) {
	needle := file + ":"
	idx := strings.Index(errMsg, needle)
	if idx >= 0 {
		rest := errMsg[idx+len(needle):]
		if line, col, after, ok := parseLineColPrefix(rest); ok {
			msg := strings.TrimSpace(after)
			if strings.HasPrefix(msg, ":") {
				msg = strings.TrimSpace(msg[1:])
			}
			if msg == "" {
				msg = errMsg
			}
			return line, col, msg
		}
	}
	return 1, 1, errMsg
}

func parseLineColPrefix(s string) (line, col int, rest string, ok bool) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 || i >= len(s) || s[i] != ':' {
		return 0, 0, "", false
	}
	l, err := strconv.Atoi(s[:i])
	if err != nil || l < 1 {
		return 0, 0, "", false
	}
	j := i + 1
	for j < len(s) && s[j] >= '0' && s[j] <= '9' {
		j++
	}
	if j == i+1 {
		return 0, 0, "", false
	}
	c, err := strconv.Atoi(s[i+1 : j])
	if err != nil || c < 1 {
		return 0, 0, "", false
	}
	return l, c, s[j:], true
}

func expectString(name string, v Expr) (string, error) {
	s, ok := v.(*String)
	if !ok {
		return "", fmt.Errorf("%s expects a string", name)
	}
	return s.Print(), nil
}

func expectInt(name string, v Expr) (int, error) {
	n, ok := v.(Number)
	if !ok {
		return 0, fmt.Errorf("%s expects an integer", name)
	}
	val, ok := asInt64(n)
	if !ok {
		return 0, fmt.Errorf("%s expects an exact integer", name)
	}
	return int(val), nil
}

func exprToStringList(name string, v Expr) ([]string, error) {
	var out []string
	cur := v
	for cur != nil && !isNull(cur) {
		p, ok := cur.(*Pair)
		if !ok {
			return nil, fmt.Errorf("%s expects a proper list of strings", name)
		}
		s, err := expectString(name, p.car)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
		cur = p.cdr
	}
	return out, nil
}

func isNull(v Expr) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(Symbol); ok && s.content == "null" {
		return true
	}
	_, ok := v.(Nil)
	return ok
}

func editorExprEqual(a, b Expr) bool {
	if sa, ok := a.(*String); ok {
		sb, ok := b.(*String)
		return ok && sa.Print() == sb.Print()
	}
	if constEqual(a, b) {
		return true
	}
	if _, ok := a.(Nil); ok {
		_, ok2 := b.(Nil)
		return ok2
	}
	if pa, ok := a.(*Pair); ok {
		pb, ok := b.(*Pair)
		return ok && editorExprEqual(pa.car, pb.car) && editorExprEqual(pa.cdr, pb.cdr)
	}
	return false
}

func (a *EditorApp) activeViewportHeight() int {
	if w := a.session.ActiveWindow(); w != nil {
		if vh := w.ViewportHeight(a.session.ShowModeLine && !a.session.PagerMode); vh > 0 {
			return vh
		}
	}
	vh := a.session.Frame().ViewportHeight()
	if vh < 1 {
		return 1
	}
	return vh
}

func (a *EditorApp) registerPrimitives() {
	env := a.env
	okSym := Symbol{content: "ok"}

	varPrim := func(name string, f func([]Expr) (Expr, error)) {
		env.Define(name, Action{name: name, f: f})
	}

	// --- Buffer primitives ---
	primitive(env, "editor-buffer-name", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.Name()), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-buffer-path", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.Path()), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-buffer-text", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.Text()), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-buffer-len", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.Len()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-buffer-line-count", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.LineCount()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-buffer-line", 1, func(args []Expr) (Expr, error) {
		n, err := expectInt("editor-buffer-line", args[0])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.Line(n)), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-buffer-dirty?", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return truth(b.Dirty()), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-read-only?", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return truth(b.ReadOnly()), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-set-read-only!", 1, func(args []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			b.SetReadOnly(isTrue(args[0]))
		}
		return okSym, nil
	})
	primitive(env, "editor-overwrite-mode?", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return truth(b.OverwriteMode()), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-set-overwrite-mode!", 1, func(args []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			b.SetOverwriteMode(isTrue(args[0]))
		}
		return okSym, nil
	})
	varPrim("editor-insert!", func(args []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return okSym, nil
		}
		switch len(args) {
		case 1:
			text, err := expectString("editor-insert!", args[0])
			if err != nil {
				return nil, err
			}
			b.Insert(b.Point(), text)
			return okSym, nil
		case 2:
			off, err := expectInt("editor-insert!", args[0])
			if err != nil {
				return nil, err
			}
			text, err := expectString("editor-insert!", args[1])
			if err != nil {
				return nil, err
			}
			b.Insert(off, text)
			return okSym, nil
		default:
			return nil, fmt.Errorf("editor-insert! expects 1 or 2 arguments")
		}
	})
	primitive(env, "editor-insert-char!", 1, func(args []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return okSym, nil
		}
		switch v := args[0].(type) {
		case *String:
			s := v.Print()
			if r, sz := utf8.DecodeRuneInString(s); sz > 0 {
				b.InsertChar(r)
			}
			return okSym, nil
		case Character:
			b.InsertChar(rune(v))
			return okSym, nil
		default:
			return nil, fmt.Errorf("editor-insert-char! expects a string or char")
		}
	})
	varPrim("editor-delete!", func(args []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return okSym, nil
		}
		switch len(args) {
		case 1:
			length, err := expectInt("editor-delete!", args[0])
			if err != nil {
				return nil, err
			}
			b.Delete(b.Point(), length)
			return okSym, nil
		case 2:
			off, err := expectInt("editor-delete!", args[0])
			if err != nil {
				return nil, err
			}
			length, err := expectInt("editor-delete!", args[1])
			if err != nil {
				return nil, err
			}
			b.Delete(off, length)
			return okSym, nil
		default:
			return nil, fmt.Errorf("editor-delete! expects 1 or 2 arguments")
		}
	})
	primitive(env, "editor-undo!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return truth(b.Undo()), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-redo!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return truth(b.Redo()), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-open-file!", 1, func(args []Expr) (Expr, error) {
		path, err := expectString("editor-open-file!", args[0])
		if err != nil {
			return nil, err
		}
		path = editor.ExpandUserPath(path)
		buf, err := a.session.OpenFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				name := filepath.Base(path)
				if name == "" || name == "." || name == string(filepath.Separator) {
					name = path
				}
				buf = editor.NewBuffer(name, "")
				buf.SetPath(path)
				a.session.AddBuffer(buf)
				a.fileStamps[buf] = editor.StatFileStamp(path)
				a.lspNotifyOpen(buf)
				return newString(buf.Name()), nil
			}
			return nil, err
		}
		a.fileStamps[buf] = editor.StatFileStamp(buf.Path())
		a.lspNotifyOpen(buf)
		return newString(buf.Name()), nil
	})
	varPrim("editor-save-buffer!", func(args []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return Boolean(false), nil
		}
		switch len(args) {
		case 0:
			if err := a.session.SaveActiveBuffer(); err != nil {
				return nil, err
			}
			a.fileStamps[b] = editor.StatFileStamp(b.Path())
			a.lspNotifySave(b)
			return Boolean(true), nil
		case 1:
			path, err := expectString("editor-save-buffer!", args[0])
			if err != nil {
				return nil, err
			}
			path = editor.ExpandUserPath(path)
			if err := b.SaveFile(path); err != nil {
				return nil, err
			}
			a.fileStamps[b] = editor.StatFileStamp(b.Path())
			a.lspNotifySave(b)
			return Boolean(true), nil
		default:
			return nil, fmt.Errorf("editor-save-buffer! expects 0 or 1 arguments")
		}
	})
	primitive(env, "editor-switch-buffer!", 1, func(args []Expr) (Expr, error) {
		name, err := expectString("editor-switch-buffer!", args[0])
		if err != nil {
			return nil, err
		}
		return truth(a.session.SwitchBuffer(name)), nil
	})
	varPrim("editor-kill-buffer!", func(args []Expr) (Expr, error) {
		var name string
		switch len(args) {
		case 0:
			if b := a.session.ActiveBuffer(); b != nil {
				name = b.Name()
			}
		case 1:
			var err error
			name, err = expectString("editor-kill-buffer!", args[0])
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("editor-kill-buffer! expects 0 or 1 arguments")
		}
		if name == "" {
			return Boolean(false), nil
		}
		if target := a.session.FindBuffer(name); target != nil {
			a.cleanupBufferState(target)
		}
		return truth(a.session.KillBuffer(name)), nil
	})
	primitive(env, "editor-next-buffer!", 0, func(_ []Expr) (Expr, error) {
		bufs := a.session.Buffers()
		if len(bufs) == 0 {
			return newString(""), nil
		}
		cur := a.session.ActiveBuffer()
		idx := 0
		for i, b := range bufs {
			if b == cur {
				idx = i
				break
			}
		}
		next := (idx + 1) % len(bufs)
		a.session.SwitchBufferByIndex(next)
		return newString(bufs[next].Name()), nil
	})
	primitive(env, "editor-prev-buffer!", 0, func(_ []Expr) (Expr, error) {
		bufs := a.session.Buffers()
		if len(bufs) == 0 {
			return newString(""), nil
		}
		cur := a.session.ActiveBuffer()
		idx := 0
		for i, b := range bufs {
			if b == cur {
				idx = i
				break
			}
		}
		prev := (idx - 1 + len(bufs)) % len(bufs)
		a.session.SwitchBufferByIndex(prev)
		return newString(bufs[prev].Name()), nil
	})
	primitive(env, "editor-list-buffers", 0, func(_ []Expr) (Expr, error) {
		bufs := a.session.Buffers()
		items := make([]Expr, len(bufs))
		for i, b := range bufs {
			items[i] = newString(b.Name())
		}
		return makeList(items...), nil
	})
	primitive(env, "editor-buffer-info", 0, func(_ []Expr) (Expr, error) {
		bufs := a.session.Buffers()
		items := make([]Expr, len(bufs))
		for i, b := range bufs {
			items[i] = makeList(
				newString(b.Name()),
				truth(b.Dirty()),
				truth(b.ReadOnly()),
				integer(b.Len()),
				newString(b.Path()),
			)
		}
		return makeList(items...), nil
	})
	varPrim("editor-new-buffer!", func(args []Expr) (Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-new-buffer! expects 1 or 2 arguments")
		}
		name, err := expectString("editor-new-buffer!", args[0])
		if err != nil {
			return nil, err
		}
		content := ""
		if len(args) == 2 {
			content, err = expectString("editor-new-buffer!", args[1])
			if err != nil {
				return nil, err
			}
		}
		buf := editor.NewBuffer(name, content)
		a.session.AddBuffer(buf)
		return newString(buf.Name()), nil
	})

	// --- Point / Mark / Extended Buffer ops ---
	primitive(env, "editor-point", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.Point()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-set-point!", 1, func(args []Expr) (Expr, error) {
		off, err := expectInt("editor-set-point!", args[0])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			b.SetPoint(off)
			if w := a.session.ActiveWindow(); w != nil && w.Buffer == b {
				w.Point = b.Point()
			}
			return integer(b.Point()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-point-line-col", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			line, col := b.OffsetToLineCol(b.Point())
			return makeList(integer(line), integer(col)), nil
		}
		return makeList(integer(0), integer(0)), nil
	})
	primitive(env, "editor-line-col->offset", 2, func(args []Expr) (Expr, error) {
		line, err := expectInt("editor-line-col->offset", args[0])
		if err != nil {
			return nil, err
		}
		col, err := expectInt("editor-line-col->offset", args[1])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.LineColToOffset(line, col)), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-read-at", 2, func(args []Expr) (Expr, error) {
		off, err := expectInt("editor-read-at", args[0])
		if err != nil {
			return nil, err
		}
		length, err := expectInt("editor-read-at", args[1])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.ReadAt(off, length)), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-move-char!", 1, func(args []Expr) (Expr, error) {
		delta, err := expectInt("editor-move-char!", args[0])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.MoveChar(delta)), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-move-line!", 1, func(args []Expr) (Expr, error) {
		delta, err := expectInt("editor-move-line!", args[0])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.MoveLine(delta)), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-line-start!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.LineStart()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-line-end!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.LineEnd()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-forward-word!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.ForwardWord()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-backward-word!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.BackwardWord()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-kill-word!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.KillWord()), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-backward-kill-word!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.BackwardKillWord()), nil
		}
		return newString(""), nil
	})
	varPrim("editor-mark-word!", func(args []Expr) (Expr, error) {
		n := 1
		forceExtend := false
		if len(args) > 2 {
			return nil, fmt.Errorf("editor-mark-word! expects 0 to 2 arguments")
		}
		if len(args) >= 1 {
			v, err := expectInt("editor-mark-word!", args[0])
			if err != nil {
				return nil, err
			}
			n = v
		}
		if len(args) == 2 {
			forceExtend = isTrue(args[1])
		}
		if b := a.session.ActiveBuffer(); b != nil {
			s, e := b.MarkWordN(n, forceExtend)
			return &Pair{car: integer(s), cdr: integer(e)}, nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-kill-whole-line!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.KillWholeLine()), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-back-to-indentation!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.BackToIndentation()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-buffer-start!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.BufferStart()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-buffer-end!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return integer(b.BufferEnd()), nil
		}
		return integer(0), nil
	})
	primitive(env, "editor-upcase-range!", 2, func(args []Expr) (Expr, error) {
		start, err := expectInt("editor-upcase-range!", args[0])
		if err != nil {
			return nil, err
		}
		end, err := expectInt("editor-upcase-range!", args[1])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return truth(b.UpcaseRange(start, end)), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-downcase-range!", 2, func(args []Expr) (Expr, error) {
		start, err := expectInt("editor-downcase-range!", args[0])
		if err != nil {
			return nil, err
		}
		end, err := expectInt("editor-downcase-range!", args[1])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return truth(b.DowncaseRange(start, end)), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-capitalize-range!", 2, func(args []Expr) (Expr, error) {
		start, err := expectInt("editor-capitalize-range!", args[0])
		if err != nil {
			return nil, err
		}
		end, err := expectInt("editor-capitalize-range!", args[1])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return truth(b.CapitalizeRange(start, end)), nil
		}
		return Boolean(false), nil
	})
	varPrim("editor-count-lines", func(args []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return integer(0), nil
		}
		switch len(args) {
		case 0:
			return integer(b.LineCount()), nil
		case 2:
			start, err := expectInt("editor-count-lines", args[0])
			if err != nil {
				return nil, err
			}
			end, err := expectInt("editor-count-lines", args[1])
			if err != nil {
				return nil, err
			}
			return integer(b.CountLinesInRange(start, end)), nil
		default:
			return nil, fmt.Errorf("editor-count-lines expects 0 or 2 arguments")
		}
	})
	varPrim("editor-set-mark!", func(args []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return integer(0), nil
		}
		switch len(args) {
		case 0:
			pos := b.Point()
			b.SetMark(pos)
			return integer(pos), nil
		case 1:
			pos, err := expectInt("editor-set-mark!", args[0])
			if err != nil {
				return nil, err
			}
			b.SetMark(pos)
			return integer(pos), nil
		default:
			return nil, fmt.Errorf("editor-set-mark! expects 0 or 1 arguments")
		}
	})
	primitive(env, "editor-clear-mark!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			b.ClearMark()
		}
		return okSym, nil
	})
	primitive(env, "editor-mark-active?", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return truth(b.MarkActive()), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-region-bounds", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			start, end, ok := b.Region()
			if ok {
				return &Pair{car: integer(start), cdr: integer(end)}, nil
			}
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-exchange-point-and-mark!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			if mk, ok := b.Mark(); ok {
				pt := b.Point()
				b.SetMark(pt)
				b.SetPoint(mk)
				return Boolean(true), nil
			}
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-region-text", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.RegionText()), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-kill-line!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.KillLine()), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-delete-forward!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.DeleteForwardChar()), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-delete-backward!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.DeleteBackwardChar()), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-kill-ring-push!", 1, func(args []Expr) (Expr, error) {
		text, err := expectString("editor-kill-ring-push!", args[0])
		if err != nil {
			return nil, err
		}
		if text != "" {
			a.killRing = append(a.killRing, text)
			if len(a.killRing) > 64 {
				a.killRing = a.killRing[len(a.killRing)-64:]
			}
		}
		return okSym, nil
	})
	primitive(env, "editor-kill-ring-append!", 1, func(args []Expr) (Expr, error) {
		text, err := expectString("editor-kill-ring-append!", args[0])
		if err != nil {
			return nil, err
		}
		if text != "" {
			if len(a.killRing) == 0 {
				a.killRing = append(a.killRing, text)
			} else {
				a.killRing[len(a.killRing)-1] += text
			}
		}
		return okSym, nil
	})
	primitive(env, "editor-kill-ring-top", 0, func(_ []Expr) (Expr, error) {
		if len(a.killRing) == 0 {
			return newString(""), nil
		}
		return newString(a.killRing[len(a.killRing)-1]), nil
	})
	primitive(env, "editor-kill-ring-len", 0, func(_ []Expr) (Expr, error) {
		return integer(len(a.killRing)), nil
	})
	primitive(env, "editor-kill-ring-ref", 1, func(args []Expr) (Expr, error) {
		idx, err := expectInt("editor-kill-ring-ref", args[0])
		if err != nil {
			return nil, err
		}
		n := len(a.killRing)
		if n == 0 {
			return newString(""), nil
		}
		idx = ((idx % n) + n) % n
		// Index 0 = most recent (top of stack).
		return newString(a.killRing[n-1-idx]), nil
	})

	// --- Multi-window & Viewport ops ---
	primitive(env, "editor-split-below!", 0, func(_ []Expr) (Expr, error) {
		return truth(a.session.SplitWindowBelow() != nil), nil
	})
	primitive(env, "editor-split-right!", 0, func(_ []Expr) (Expr, error) {
		return truth(a.session.SplitWindowRight() != nil), nil
	})
	varPrim("editor-other-window!", func(args []Expr) (Expr, error) {
		delta := 1
		if len(args) == 1 {
			var err error
			delta, err = expectInt("editor-other-window!", args[0])
			if err != nil {
				return nil, err
			}
		} else if len(args) > 1 {
			return nil, fmt.Errorf("editor-other-window! expects 0 or 1 arguments")
		}
		a.session.OtherWindow(delta)
		if b := a.session.ActiveBuffer(); b != nil {
			return newString(b.Name()), nil
		}
		return newString(""), nil
	})
	primitive(env, "editor-delete-window!", 0, func(_ []Expr) (Expr, error) {
		return truth(a.session.DeleteWindow()), nil
	})
	primitive(env, "editor-delete-other-windows!", 0, func(_ []Expr) (Expr, error) {
		a.session.DeleteOtherWindows()
		return okSym, nil
	})
	primitive(env, "editor-swap-windows!", 0, func(_ []Expr) (Expr, error) {
		return truth(a.session.SwapWindows()), nil
	})
	primitive(env, "editor-window-count", 0, func(_ []Expr) (Expr, error) {
		return integer(len(a.session.Windows())), nil
	})
	primitive(env, "editor-scroll-lines!", 1, func(args []Expr) (Expr, error) {
		delta, err := expectInt("editor-scroll-lines!", args[0])
		if err != nil {
			return nil, err
		}
		w := a.session.ActiveWindow()
		b := a.session.ActiveBuffer()
		if w == nil || b == nil {
			return integer(0), nil
		}
		maxLine := max(0, b.LineCount()-1)
		newTop := w.ScrollTop + delta
		if newTop < 0 {
			newTop = 0
		}
		if newTop > maxLine {
			newTop = maxLine
		}
		w.ScrollTop = newTop
		vh := a.activeViewportHeight()
		curLine, curCol := b.OffsetToLineCol(b.Point())
		if curLine < newTop {
			curLine = newTop
		} else if curLine >= newTop+vh {
			curLine = min(maxLine, newTop+vh-1)
		}
		pt := b.LineColToOffset(curLine, curCol)
		b.SetPoint(pt)
		w.Point = pt
		a.session.Frame().ScrollLine = w.ScrollTop
		return integer(w.ScrollTop), nil
	})
	primitive(env, "editor-scroll-pages!", 1, func(args []Expr) (Expr, error) {
		pages, err := expectInt("editor-scroll-pages!", args[0])
		if err != nil {
			return nil, err
		}
		w := a.session.ActiveWindow()
		b := a.session.ActiveBuffer()
		if w == nil || b == nil {
			return integer(0), nil
		}
		vh := a.activeViewportHeight()
		step := vh - 2
		if step < 1 {
			step = vh
		}
		delta := pages * step
		maxLine := max(0, b.LineCount()-1)
		newTop := w.ScrollTop + delta
		if newTop < 0 {
			newTop = 0
		}
		if newTop > maxLine {
			newTop = maxLine
		}
		w.ScrollTop = newTop
		b.MoveLine(delta)
		w.Point = b.Point()
		a.session.Frame().ScrollLine = w.ScrollTop
		return integer(b.Point()), nil
	})
	varPrim("editor-recenter!", func(args []Expr) (Expr, error) {
		pos := "center"
		if len(args) == 1 {
			switch v := args[0].(type) {
			case Symbol:
				pos = v.content
			case *String:
				pos = v.Print()
			default:
				return nil, fmt.Errorf("editor-recenter! expects 'center, 'top, or 'bottom")
			}
		} else if len(args) > 1 {
			return nil, fmt.Errorf("editor-recenter! expects 0 or 1 arguments")
		}
		w := a.session.ActiveWindow()
		b := a.session.ActiveBuffer()
		if w == nil || b == nil {
			return integer(0), nil
		}
		curLine := b.OffsetToLine(b.Point())
		vh := a.activeViewportHeight()
		maxLine := max(0, b.LineCount()-1)
		var top int
		switch pos {
		case "top":
			top = curLine
		case "bottom":
			top = curLine - (vh - 1)
		default:
			top = curLine - vh/2
		}
		if top < 0 {
			top = 0
		}
		if top > maxLine {
			top = maxLine
		}
		w.ScrollTop = top
		a.session.Frame().ScrollLine = top
		return integer(top), nil
	})
	primitive(env, "editor-viewport-bounds", 0, func(_ []Expr) (Expr, error) {
		w := a.session.ActiveWindow()
		b := a.session.ActiveBuffer()
		if w == nil || b == nil {
			return &Pair{car: integer(0), cdr: integer(0)}, nil
		}
		vh := a.activeViewportHeight()
		top := w.ScrollTop
		if top < 0 {
			top = 0
		}
		bottom := top + vh
		if lc := b.LineCount(); bottom > lc {
			bottom = lc
		}
		return &Pair{car: integer(top), cdr: integer(bottom)}, nil
	})

	// --- Display, Pager & Clipboard primitives ---
	primitive(env, "editor-pager-mode?", 0, func(_ []Expr) (Expr, error) {
		return truth(a.session.PagerMode), nil
	})
	primitive(env, "editor-set-pager-mode!", 1, func(args []Expr) (Expr, error) {
		a.session.SetPagerMode(isTrue(args[0]))
		return okSym, nil
	})
	primitive(env, "editor-show-modeline?", 0, func(_ []Expr) (Expr, error) {
		return truth(a.session.ShowModeLine), nil
	})
	primitive(env, "editor-set-show-modeline!", 1, func(args []Expr) (Expr, error) {
		a.session.SetShowModeLine(isTrue(args[0]))
		return okSym, nil
	})
	primitive(env, "editor-show-linum?", 0, func(_ []Expr) (Expr, error) {
		return truth(a.session.ShowLineNumbers), nil
	})
	primitive(env, "editor-set-show-linum!", 1, func(args []Expr) (Expr, error) {
		a.session.SetShowLineNumbers(isTrue(args[0]))
		return okSym, nil
	})
	primitive(env, "editor-truncate-lines?", 0, func(_ []Expr) (Expr, error) {
		return truth(a.session.TruncateLines), nil
	})
	primitive(env, "editor-set-truncate-lines!", 1, func(args []Expr) (Expr, error) {
		a.session.SetTruncateLines(isTrue(args[0]))
		return okSym, nil
	})
	primitive(env, "editor-word-wrap?", 0, func(_ []Expr) (Expr, error) {
		return truth(a.session.WordWrap), nil
	})
	primitive(env, "editor-set-word-wrap!", 1, func(args []Expr) (Expr, error) {
		a.session.SetWordWrap(isTrue(args[0]))
		return okSym, nil
	})
	primitive(env, "editor-tab-width", 0, func(_ []Expr) (Expr, error) {
		return integer(a.session.TabWidth), nil
	})
	primitive(env, "editor-set-tab-width!", 1, func(args []Expr) (Expr, error) {
		tw, err := expectInt("editor-set-tab-width!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.SetTabWidth(tw)
		return okSym, nil
	})
	primitive(env, "editor-set-clipboard!", 1, func(args []Expr) (Expr, error) {
		text, err := expectString("editor-set-clipboard!", args[0])
		if err != nil {
			return nil, err
		}
		a.copyToClipboard(text)
		return okSym, nil
	})
	primitive(env, "editor-last-clipboard", 0, func(_ []Expr) (Expr, error) {
		return newString(a.lastClipboard), nil
	})

	// --- Search, Replace, Occur & Flash primitives ---
	primitive(env, "editor-search-forward", 6, func(args []Expr) (Expr, error) {
		query, err := expectString("editor-search-forward", args[0])
		if err != nil {
			return nil, err
		}
		from, err := expectInt("editor-search-forward", args[1])
		if err != nil {
			return nil, err
		}
		opts := editor.SearchOptions{
			CaseFold:  isTrue(args[2]),
			Regexp:    isTrue(args[3]),
			WholeWord: isTrue(args[4]),
		}
		wrap := isTrue(args[5])
		buf := a.session.ActiveBuffer()
		if buf == nil || query == "" {
			return Boolean(false), nil
		}
		if wrap {
			m, ok, wrapped, err := editor.SearchForwardWrap(buf, query, from, opts)
			if err != nil || !ok {
				return Boolean(false), nil
			}
			return makeList(integer(m.Start), integer(m.End), integer(m.Line), integer(m.Col), truth(wrapped)), nil
		}
		m, ok, err := editor.SearchForward(buf, query, from, opts)
		if err != nil || !ok {
			return Boolean(false), nil
		}
		return makeList(integer(m.Start), integer(m.End), integer(m.Line), integer(m.Col), Boolean(false)), nil
	})
	primitive(env, "editor-search-backward", 6, func(args []Expr) (Expr, error) {
		query, err := expectString("editor-search-backward", args[0])
		if err != nil {
			return nil, err
		}
		from, err := expectInt("editor-search-backward", args[1])
		if err != nil {
			return nil, err
		}
		opts := editor.SearchOptions{
			CaseFold:  isTrue(args[2]),
			Regexp:    isTrue(args[3]),
			WholeWord: isTrue(args[4]),
		}
		wrap := isTrue(args[5])
		buf := a.session.ActiveBuffer()
		if buf == nil || query == "" {
			return Boolean(false), nil
		}
		if wrap {
			m, ok, wrapped, err := editor.SearchBackwardWrap(buf, query, from, opts)
			if err != nil || !ok {
				return Boolean(false), nil
			}
			return makeList(integer(m.Start), integer(m.End), integer(m.Line), integer(m.Col), truth(wrapped)), nil
		}
		m, ok, err := editor.SearchBackward(buf, query, from, opts)
		if err != nil || !ok {
			return Boolean(false), nil
		}
		return makeList(integer(m.Start), integer(m.End), integer(m.Line), integer(m.Col), Boolean(false)), nil
	})
	primitive(env, "editor-search-highlight!", 7, func(args []Expr) (Expr, error) {
		query, err := expectString("editor-search-highlight!", args[0])
		if err != nil {
			return nil, err
		}
		curStart, err := expectInt("editor-search-highlight!", args[1])
		if err != nil {
			return nil, err
		}
		curEnd, err := expectInt("editor-search-highlight!", args[2])
		if err != nil {
			return nil, err
		}
		opts := editor.SearchOptions{
			CaseFold:  isTrue(args[3]),
			Regexp:    isTrue(args[4]),
			WholeWord: isTrue(args[5]),
		}
		flash := isTrue(args[6])

		buf := a.session.ActiveBuffer()
		w := a.session.ActiveWindow()
		if buf == nil || w == nil || query == "" {
			a.session.SetSearchSpans(nil)
			a.session.SetOverlays(nil)
			return Nil{}, nil
		}
		// In Flash mode, stay locked to the current viewport instead of scrolling away.
		if !flash {
			w.Point = buf.Point()
			w.EnsureCursorVisible(a.session.ShowModeLine, a.session.PagerMode)
			a.session.Frame().ScrollLine = w.ScrollTop
		}

		topLine, endLine := w.VisibleLineRange(a.session.ShowModeLine, a.session.PagerMode)
		matches, err := editor.FindMatchesInLines(buf, query, topLine, endLine, opts)
		if err != nil {
			a.session.SetSearchSpans(nil)
			a.session.SetOverlays(nil)
			return Nil{}, nil
		}

		visibleMatches := make([]editor.SearchMatch, 0, len(matches))
		for _, m := range matches {
			if w.IsOffsetVisible(m.Line, m.Start, a.session.ShowModeLine, a.session.PagerMode) {
				visibleMatches = append(visibleMatches, m)
			}
		}

		theme := editor.DraculaTheme
		curMatchBG := editor.Hex(0xffb86c) // Dracula orange for active match
		spansByLine := make(map[int][]editor.Span)
		for _, m := range visibleMatches {
			isCur := m.Start == curStart && m.End == curEnd
			bg := theme.Yellow
			if isCur {
				bg = curMatchBG
			}
			// Handle single-line and multi-line matches cleanly.
			startLine := buf.OffsetToLine(m.Start)
			endOff := m.End
			if endOff > m.Start {
				endOff--
			}
			lastLine := buf.OffsetToLine(endOff)
			for ln := startLine; ln <= lastLine; ln++ {
				ls, le := buf.LineBounds(ln)
				s := max(m.Start, ls) - ls
				e := min(m.End, le) - ls
				if e > s {
					spansByLine[ln] = append(spansByLine[ln], editor.Span{
						Start: s,
						End:   e,
						FG:    theme.BG,
						BG:    bg,
						Attr:  editor.AttrBold,
					})
				}
			}
		}
		a.session.SetSearchSpans(spansByLine)

		if !flash || len(visibleMatches) == 0 {
			a.session.SetOverlays(nil)
			return Nil{}, nil
		}

		flashLabels := editor.ComputeFlashLabelsFrom(buf, visibleMatches, buf.Point())
		overlays := make([]editor.OverlayCell, 0, len(flashLabels))
		pairs := make([]Expr, 0, len(flashLabels))
		for _, fl := range flashLabels {
			lineStart, _ := buf.LineBounds(fl.Line)
			runeCol := utf8.RuneCountInString(buf.ReadAt(lineStart, fl.ReplaceByteCol))
			overlays = append(overlays, editor.OverlayCell{
				Line: fl.Line,
				Col:  runeCol,
				Rune: fl.Label,
				FG:   theme.Chrome,
				BG:   theme.Red,
				Attr: editor.AttrBold,
			})
			pairs = append(pairs, &Pair{
				car: newString(string(fl.Label)),
				cdr: integer(fl.Match.Start),
			})
		}
		a.session.SetOverlays(overlays)
		return makeList(pairs...), nil
	})
	primitive(env, "editor-search-clear-overlays!", 0, func(_ []Expr) (Expr, error) {
		a.session.SetSearchSpans(nil)
		a.session.SetOverlays(nil)
		return okSym, nil
	})
	primitive(env, "editor-count-matches", 4, func(args []Expr) (Expr, error) {
		query, err := expectString("editor-count-matches", args[0])
		if err != nil {
			return nil, err
		}
		opts := editor.SearchOptions{
			CaseFold:  isTrue(args[1]),
			Regexp:    isTrue(args[2]),
			WholeWord: isTrue(args[3]),
		}
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return integer(0), nil
		}
		count, err := editor.CountMatches(buf, query, opts)
		if err != nil {
			return nil, err
		}
		return integer(count), nil
	})
	primitive(env, "editor-replace-range!", 3, func(args []Expr) (Expr, error) {
		start, err := expectInt("editor-replace-range!", args[0])
		if err != nil {
			return nil, err
		}
		end, err := expectInt("editor-replace-range!", args[1])
		if err != nil {
			return nil, err
		}
		repl, err := expectString("editor-replace-range!", args[2])
		if err != nil {
			return nil, err
		}
		buf := a.session.ActiveBuffer()
		if buf == nil || buf.ReadOnly() {
			return integer(0), nil
		}
		buf.BeginUndoGroup()
		if end > start {
			buf.Delete(start, end-start)
		}
		if len(repl) > 0 {
			buf.Insert(start, repl)
		}
		buf.EndUndoGroup()
		newPt := start + len(repl)
		buf.SetPoint(newPt)
		return integer(newPt), nil
	})
	primitive(env, "editor-replace-all!", 6, func(args []Expr) (Expr, error) {
		query, err := expectString("editor-replace-all!", args[0])
		if err != nil {
			return nil, err
		}
		repl, err := expectString("editor-replace-all!", args[1])
		if err != nil {
			return nil, err
		}
		from, err := expectInt("editor-replace-all!", args[2])
		if err != nil {
			return nil, err
		}
		opts := editor.SearchOptions{
			CaseFold:  isTrue(args[3]),
			Regexp:    isTrue(args[4]),
			WholeWord: isTrue(args[5]),
		}
		buf := a.session.ActiveBuffer()
		if buf == nil || buf.ReadOnly() {
			return integer(0), nil
		}
		count, err := editor.ReplaceAll(buf, query, repl, from, opts)
		if err != nil {
			return nil, err
		}
		return integer(count), nil
	})
	primitive(env, "editor-occur-lines", 4, func(args []Expr) (Expr, error) {
		query, err := expectString("editor-occur-lines", args[0])
		if err != nil {
			return nil, err
		}
		opts := editor.SearchOptions{
			CaseFold:  isTrue(args[1]),
			Regexp:    isTrue(args[2]),
			WholeWord: isTrue(args[3]),
		}
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return Nil{}, nil
		}
		entries, err := editor.OccurLines(buf, query, opts)
		if err != nil {
			return nil, err
		}
		items := make([]Expr, len(entries))
		for i, e := range entries {
			items[i] = makeList(integer(e.Line), newString(e.Text))
		}
		return makeList(items...), nil
	})
	primitive(env, "editor-delete-matching-lines!", 5, func(args []Expr) (Expr, error) {
		query, err := expectString("editor-delete-matching-lines!", args[0])
		if err != nil {
			return nil, err
		}
		keepMatching := isTrue(args[1])
		opts := editor.SearchOptions{
			CaseFold:  isTrue(args[2]),
			Regexp:    isTrue(args[3]),
			WholeWord: isTrue(args[4]),
		}
		buf := a.session.ActiveBuffer()
		if buf == nil || buf.ReadOnly() {
			return integer(0), nil
		}
		count, err := editor.DeleteLinesMatching(buf, query, keepMatching, opts)
		if err != nil {
			return nil, err
		}
		return integer(count), nil
	})

	// --- UI / Minibuffer & Ido / Filesystem primitives ---
	primitive(env, "editor-message!", 1, func(args []Expr) (Expr, error) {
		msg, err := expectString("editor-message!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.SetMessage(msg)
		return okSym, nil
	})
	primitive(env, "editor-status!", 1, func(args []Expr) (Expr, error) {
		text, err := expectString("editor-status!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.SetStatusText(text)
		return okSym, nil
	})
	primitive(env, "editor-mode-name!", 1, func(args []Expr) (Expr, error) {
		name, err := expectString("editor-mode-name!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.SetModeName(name)
		if b := a.session.ActiveBuffer(); b != nil {
			if _, ok := a.highlighters[b]; !ok {
				lower := strings.ToLower(name)
				if lower == "scheme" || lower == "scheme-mode" {
					a.setBufferSyntaxMode(b, "scheme-mode")
				} else if lower == "text" || lower == "text-mode" {
					a.setBufferSyntaxMode(b, "text-mode")
				}
			}
		}
		return okSym, nil
	})
	primitive(env, "editor-viewport-height", 0, func(_ []Expr) (Expr, error) {
		return integer(a.activeViewportHeight()), nil
	})
	primitive(env, "editor-quit!", 0, func(_ []Expr) (Expr, error) {
		a.session.Quit()
		return okSym, nil
	})
	primitive(env, "editor-zoom!", 1, func(args []Expr) (Expr, error) {
		delta, err := expectInt("editor-zoom!", args[0])
		if err != nil {
			return nil, err
		}
		if a.session.OnZoom == nil {
			return Boolean(false), nil
		}
		if delta == 0 {
			a.session.OnZoom(0, true)
		} else {
			a.session.OnZoom(delta, false)
		}
		return Boolean(true), nil
	})
	varPrim("editor-minibuffer-start!", func(args []Expr) (Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-minibuffer-start! expects 1 or 2 arguments")
		}
		prompt, err := expectString("editor-minibuffer-start!", args[0])
		if err != nil {
			return nil, err
		}
		initial := ""
		if len(args) == 2 {
			initial, err = expectString("editor-minibuffer-start!", args[1])
			if err != nil {
				return nil, err
			}
		}
		a.session.StartMinibuffer(prompt, initial, nil, nil)
		return okSym, nil
	})
	primitive(env, "editor-minibuffer-cancel!", 0, func(_ []Expr) (Expr, error) {
		a.session.CancelMinibuffer()
		return okSym, nil
	})
	primitive(env, "editor-minibuffer-active?", 0, func(_ []Expr) (Expr, error) {
		return truth(a.session.Minibuffer().Active), nil
	})
	primitive(env, "editor-minibuffer-text", 0, func(_ []Expr) (Expr, error) {
		return newString(a.session.Minibuffer().Input), nil
	})
	varPrim("editor-minibuffer-set-text!", func(args []Expr) (Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-minibuffer-set-text! expects 1 or 2 arguments")
		}
		text, err := expectString("editor-minibuffer-set-text!", args[0])
		if err != nil {
			return nil, err
		}
		mb := a.session.Minibuffer()
		mb.Input = text
		if len(args) == 2 {
			runeOff, err := expectInt("editor-minibuffer-set-text!", args[1])
			if err != nil {
				return nil, err
			}
			mb.Cursor = runeOffsetToByteOffset(text, runeOff)
		} else {
			mb.Cursor = len(text)
		}
		return okSym, nil
	})
	primitive(env, "editor-minibuffer-cursor", 0, func(_ []Expr) (Expr, error) {
		mb := a.session.Minibuffer()
		return integer(byteOffsetToRuneOffset(mb.Input, mb.Cursor)), nil
	})
	primitive(env, "editor-minibuffer-set-cursor!", 1, func(args []Expr) (Expr, error) {
		runeOff, err := expectInt("editor-minibuffer-set-cursor!", args[0])
		if err != nil {
			return nil, err
		}
		mb := a.session.Minibuffer()
		mb.Cursor = runeOffsetToByteOffset(mb.Input, runeOff)
		return okSym, nil
	})
	primitive(env, "editor-minibuffer-prompt", 0, func(_ []Expr) (Expr, error) {
		return newString(a.session.Minibuffer().Prompt), nil
	})
	primitive(env, "editor-minibuffer-set-prompt!", 1, func(args []Expr) (Expr, error) {
		prompt, err := expectString("editor-minibuffer-set-prompt!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.Minibuffer().Prompt = prompt
		return okSym, nil
	})
	varPrim("editor-minibuffer-set-ido!", func(args []Expr) (Expr, error) {
		if len(args) < 3 || len(args) > 4 {
			return nil, fmt.Errorf("editor-minibuffer-set-ido! expects 3 or 4 arguments")
		}
		cands, err := exprToStringList("editor-minibuffer-set-ido!", args[0])
		if err != nil {
			return nil, err
		}
		activeIdx, err := expectInt("editor-minibuffer-set-ido!", args[1])
		if err != nil {
			return nil, err
		}
		exact := isTrue(args[2])
		suffix := ""
		if len(args) == 4 {
			suffix, err = expectString("editor-minibuffer-set-ido!", args[3])
			if err != nil {
				return nil, err
			}
		}
		mb := a.session.Minibuffer()
		mb.Candidates = cands
		mb.ActiveCandidate = activeIdx
		mb.ExactMatch = exact
		mb.Suffix = suffix
		mb.SuffixSpans = nil
		return okSym, nil
	})
	primitive(env, "editor-list-dir", 1, func(args []Expr) (Expr, error) {
		dir, err := expectString("editor-list-dir", args[0])
		if err != nil {
			return nil, err
		}
		entries, err := editor.ListDir(dir)
		if err != nil {
			return Nil{}, nil
		}
		items := make([]Expr, len(entries))
		for i, e := range entries {
			items[i] = newString(e.Name)
		}
		return makeList(items...), nil
	})
	primitive(env, "editor-expand-path", 1, func(args []Expr) (Expr, error) {
		p, err := expectString("editor-expand-path", args[0])
		if err != nil {
			return nil, err
		}
		return newString(editor.ExpandUserPath(p)), nil
	})
	primitive(env, "editor-cwd", 0, func(_ []Expr) (Expr, error) {
		wd, err := os.Getwd()
		if err != nil {
			return newString("."), nil
		}
		return newString(wd), nil
	})
	primitive(env, "editor-path-dir", 1, func(args []Expr) (Expr, error) {
		p, err := expectString("editor-path-dir", args[0])
		if err != nil {
			return nil, err
		}
		return newString(filepath.Dir(p)), nil
	})
	primitive(env, "editor-path-base", 1, func(args []Expr) (Expr, error) {
		p, err := expectString("editor-path-base", args[0])
		if err != nil {
			return nil, err
		}
		return newString(filepath.Base(p)), nil
	})
	primitive(env, "editor-path-is-dir?", 1, func(args []Expr) (Expr, error) {
		p, err := expectString("editor-path-is-dir?", args[0])
		if err != nil {
			return nil, err
		}
		fi, err := os.Stat(editor.ExpandUserPath(p))
		return truth(err == nil && fi.IsDir()), nil
	})
	varPrim("editor-load-init-file!", func(args []Expr) (Expr, error) {
		path := ""
		if len(args) == 1 {
			var err error
			path, err = expectString("editor-load-init-file!", args[0])
			if err != nil {
				return nil, err
			}
		} else if len(args) > 1 {
			return nil, fmt.Errorf("editor-load-init-file! expects 0 or 1 arguments")
		}
		resolved := path
		if resolved == "" {
			resolved = defaultInitFilePath()
		} else {
			resolved = editor.ExpandUserPath(resolved)
		}
		if err := a.LoadInitFile(path); err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		return makeList(Symbol{content: "ok"}, newString(resolved)), nil
	})

	// --- Fast VM Eval & Live Typed Scheme Diagnostics ---
	varPrim("editor-eval-vm", func(args []Expr) (Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-eval-vm expects 1 or 2 arguments")
		}
		source, err := expectString("editor-eval-vm", args[0])
		if err != nil {
			return nil, err
		}
		budget := a.stepBudget
		if len(args) == 2 {
			budget, err = expectInt("editor-eval-vm", args[1])
			if err != nil {
				return nil, err
			}
		}
		return a.evalVMSource(source, budget), nil
	})
	primitive(env, "editor-type-check-buffer", 0, func(_ []Expr) (Expr, error) {
		return a.typeCheckActiveBuffer(), nil
	})
	primitive(env, "ed-assoc", 2, func(args []Expr) (Expr, error) {
		key := args[0]
		cur := args[1]
		for {
			p, ok := cur.(*Pair)
			if !ok {
				return Boolean(false), nil
			}
			entry, ok := p.car.(*Pair)
			if !ok {
				cur = p.cdr
				continue
			}
			if editorExprEqual(entry.car, key) {
				return entry, nil
			}
			cur = p.cdr
		}
	})
	primitive(env, "ed-reverse", 1, func(args []Expr) (Expr, error) {
		var acc Expr = Nil{}
		cur := args[0]
		for {
			p, ok := cur.(*Pair)
			if !ok {
				if _, isNil := cur.(Nil); isNil {
					return acc, nil
				}
				return nil, fmt.Errorf("ed-reverse expects a proper list")
			}
			acc = &Pair{car: p.car, cdr: acc}
			cur = p.cdr
		}
	})

	// --- Styling, Multi-Language Syntax Highlighting & Show-Paren ---
	varPrim("editor-detect-mode", func(args []Expr) (Expr, error) {
		switch len(args) {
		case 0:
			return newString(a.detectBufferMode(a.session.ActiveBuffer())), nil
		case 3:
			name, err := expectString("editor-detect-mode", args[0])
			if err != nil {
				return nil, err
			}
			path, err := expectString("editor-detect-mode", args[1])
			if err != nil {
				return nil, err
			}
			firstLine, err := expectString("editor-detect-mode", args[2])
			if err != nil {
				return nil, err
			}
			return newString(editor.DetectMode(name, path, firstLine)), nil
		default:
			return nil, fmt.Errorf("editor-detect-mode expects 0 or 3 arguments")
		}
	})
	primitive(env, "editor-set-syntax-mode!", 1, func(args []Expr) (Expr, error) {
		var mode string
		switch v := args[0].(type) {
		case *String:
			mode = v.Print()
		case Symbol:
			mode = v.content
		default:
			return nil, fmt.Errorf("editor-set-syntax-mode! expects a string or symbol")
		}
		if b := a.session.ActiveBuffer(); b != nil {
			a.setBufferSyntaxMode(b, mode)
		}
		a.refreshParenHighlights()
		return okSym, nil
	})
	primitive(env, "editor-set-style!", 2, func(args []Expr) (Expr, error) {
		var role string
		switch v := args[0].(type) {
		case *String:
			role = v.Print()
		case Symbol:
			role = v.content
		default:
			return nil, fmt.Errorf("editor-set-style! expects a string or symbol role")
		}
		hex, err := expectString("editor-set-style!", args[1])
		if err != nil {
			return nil, err
		}
		if err := a.styles.SetColor(role, hex); err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		a.session.Screen().Invalidate()
		a.refreshParenHighlights()
		return makeList(okSym, newString(role), newString(hex)), nil
	})
	primitive(env, "editor-refresh-paren!", 0, func(_ []Expr) (Expr, error) {
		a.refreshParenHighlights()
		return okSym, nil
	})
	primitive(env, "editor-drain-events!", 0, func(_ []Expr) (Expr, error) {
		return integer(a.session.DrainEvents()), nil
	})

	// --- Compile / Grep / Shell / Diff primitives ---
	varPrim("editor-compile-start!", func(args []Expr) (Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-compile-start! expects 1 or 2 arguments")
		}
		cmd, err := expectString("editor-compile-start!", args[0])
		if err != nil {
			return nil, err
		}
		dir := ""
		if len(args) == 2 {
			dir, err = expectString("editor-compile-start!", args[1])
			if err != nil {
				return nil, err
			}
		}
		if err := a.startCompileOrGrep("*compilation*", "Compilation", cmd, dir); err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		return okSym, nil
	})
	primitive(env, "editor-compile-kill!", 0, func(_ []Expr) (Expr, error) {
		a.compileMu.Lock()
		p := a.compileProc
		a.compileMu.Unlock()
		if p != nil && p.Running() {
			p.Kill()
			return Boolean(true), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-compile-running?", 0, func(_ []Expr) (Expr, error) {
		a.compileMu.Lock()
		p := a.compileProc
		a.compileMu.Unlock()
		return truth(p != nil && p.Running()), nil
	})
	primitive(env, "editor-compile-last-cmd", 0, func(_ []Expr) (Expr, error) {
		a.compileMu.Lock()
		cmd := a.lastCompileCmd
		a.compileMu.Unlock()
		return newString(cmd), nil
	})
	varPrim("editor-compile-wait!", func(args []Expr) (Expr, error) {
		if len(args) > 1 {
			return nil, fmt.Errorf("editor-compile-wait! expects 0 or 1 arguments")
		}
		a.compileMu.Lock()
		p := a.compileProc
		a.compileMu.Unlock()
		if p == nil {
			a.session.DrainEvents()
			return Boolean(false), nil
		}
		exitCode, _ := p.Wait()
		a.session.DrainEvents()
		return integer(exitCode), nil
	})
	varPrim("editor-grep-start!", func(args []Expr) (Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-grep-start! expects 1 or 2 arguments")
		}
		cmd, err := expectString("editor-grep-start!", args[0])
		if err != nil {
			return nil, err
		}
		dir := ""
		if len(args) == 2 {
			dir, err = expectString("editor-grep-start!", args[1])
			if err != nil {
				return nil, err
			}
		}
		if err := a.startCompileOrGrep("*grep*", "Grep", cmd, dir); err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		return okSym, nil
	})
	varPrim("editor-parse-errors", func(args []Expr) (Expr, error) {
		bufName := ""
		if len(args) == 1 {
			var err error
			bufName, err = expectString("editor-parse-errors", args[0])
			if err != nil {
				return nil, err
			}
		} else if len(args) > 1 {
			return nil, fmt.Errorf("editor-parse-errors expects 0 or 1 arguments")
		}
		buf, dir := a.resolveErrorBuffer(bufName)
		if buf == nil {
			return Nil{}, nil
		}
		locs := editor.ParseErrorLocations(buf, dir)
		items := make([]Expr, len(locs))
		for i, loc := range locs {
			items[i] = makeList(
				integer(loc.CompileLine),
				newString(loc.File),
				integer(loc.Line),
				integer(loc.Col),
				newString(loc.Message),
			)
		}
		return makeList(items...), nil
	})
	primitive(env, "editor-error-at-line", 1, func(args []Expr) (Expr, error) {
		line, err := expectInt("editor-error-at-line", args[0])
		if err != nil {
			return nil, err
		}
		buf, dir := a.resolveErrorBuffer("")
		if buf == nil {
			return Boolean(false), nil
		}
		locs := editor.ParseErrorLocations(buf, dir)
		loc, idx, ok := editor.ErrorAtLine(locs, line)
		if !ok {
			return Boolean(false), nil
		}
		a.compileMu.Lock()
		a.compileErrIdx = idx
		a.compileMu.Unlock()
		return makeList(
			newString(loc.File),
			integer(loc.Line),
			integer(loc.Col),
			newString(loc.Message),
			integer(idx),
		), nil
	})
	primitive(env, "editor-next-error!", 0, func(_ []Expr) (Expr, error) {
		buf, dir := a.resolveErrorBuffer("")
		if buf == nil {
			return Boolean(false), nil
		}
		locs := editor.ParseErrorLocations(buf, dir)
		a.compileMu.Lock()
		curIdx := a.compileErrIdx
		a.compileMu.Unlock()
		loc, idx, ok := editor.NextError(locs, curIdx)
		if !ok {
			return Boolean(false), nil
		}
		a.compileMu.Lock()
		a.compileErrIdx = idx
		a.compileMu.Unlock()
		return makeList(
			newString(loc.File),
			integer(loc.Line),
			integer(loc.Col),
			newString(loc.Message),
			integer(idx),
		), nil
	})
	primitive(env, "editor-prev-error!", 0, func(_ []Expr) (Expr, error) {
		buf, dir := a.resolveErrorBuffer("")
		if buf == nil {
			return Boolean(false), nil
		}
		locs := editor.ParseErrorLocations(buf, dir)
		a.compileMu.Lock()
		curIdx := a.compileErrIdx
		a.compileMu.Unlock()
		loc, idx, ok := editor.PrevError(locs, curIdx)
		if !ok {
			return Boolean(false), nil
		}
		a.compileMu.Lock()
		a.compileErrIdx = idx
		a.compileMu.Unlock()
		return makeList(
			newString(loc.File),
			integer(loc.Line),
			integer(loc.Col),
			newString(loc.Message),
			integer(idx),
		), nil
	})
	varPrim("editor-shell-command", func(args []Expr) (Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-shell-command expects 1 or 2 arguments")
		}
		cmd, err := expectString("editor-shell-command", args[0])
		if err != nil {
			return nil, err
		}
		dir := ""
		if len(args) == 2 {
			dir, err = expectString("editor-shell-command", args[1])
			if err != nil {
				return nil, err
			}
		}
		dir = a.resolveCommandDir(dir)
		out, exitCode, runErr := editor.RunShellCommand(dir, cmd, 30*time.Second)
		var errVal Expr = Boolean(false)
		if runErr != nil {
			errVal = newString(runErr.Error())
		}
		return makeList(integer(exitCode), newString(out), errVal), nil
	})
	primitive(env, "editor-diff-buffer-with-file", 0, func(_ []Expr) (Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return makeList(Symbol{content: "error"}, newString("No active buffer")), nil
		}
		path := buf.Path()
		if path == "" {
			return makeList(Symbol{content: "error"}, newString("Buffer is not visiting a file")), nil
		}
		diskData, err := os.ReadFile(path)
		if err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		diff := editor.UnifiedDiff(path+" (disk)", string(diskData), buf.Name()+" (buffer)", buf.Text(), 3)
		return makeList(okSym, newString(diff)), nil
	})

	// --- Eshell primitives ---
	varPrim("eshell-init!", func(args []Expr) (Expr, error) {
		if len(args) > 1 {
			return nil, fmt.Errorf("eshell-init! expects 0 or 1 arguments")
		}
		dir := ""
		if len(args) == 1 {
			var err error
			dir, err = expectString("eshell-init!", args[0])
			if err != nil {
				return nil, err
			}
		}
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return newString(""), nil
		}
		es := a.getOrCreateEshell(buf, dir)
		return newString(es.Cwd()), nil
	})
	primitive(env, "eshell-cwd", 0, func(_ []Expr) (Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return newString(""), nil
		}
		return newString(es.Cwd()), nil
	})
	primitive(env, "eshell-prompt", 0, func(_ []Expr) (Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return newString("$ "), nil
		}
		return newString(es.Prompt()), nil
	})
	primitive(env, "eshell-prompt-offset", 0, func(_ []Expr) (Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return integer(0), nil
		}
		return integer(es.PromptOffset()), nil
	})
	primitive(env, "eshell-set-prompt-offset!", 1, func(args []Expr) (Expr, error) {
		off, err := expectInt("eshell-set-prompt-offset!", args[0])
		if err != nil {
			return nil, err
		}
		if es := a.getOrCreateEshell(a.session.ActiveBuffer(), ""); es != nil {
			es.SetPromptOffset(off)
		}
		return okSym, nil
	})
	primitive(env, "eshell-add-history!", 1, func(args []Expr) (Expr, error) {
		cmd, err := expectString("eshell-add-history!", args[0])
		if err != nil {
			return nil, err
		}
		if es := a.getOrCreateEshell(a.session.ActiveBuffer(), ""); es != nil {
			es.AddHistory(cmd)
		}
		return okSym, nil
	})
	primitive(env, "eshell-history-prev", 1, func(args []Expr) (Expr, error) {
		cur, err := expectString("eshell-history-prev", args[0])
		if err != nil {
			return nil, err
		}
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return Boolean(false), nil
		}
		if val, ok := es.HistoryPrev(cur); ok {
			return newString(val), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "eshell-history-next", 0, func(_ []Expr) (Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return Boolean(false), nil
		}
		if val, ok := es.HistoryNext(); ok {
			return newString(val), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "eshell-reset-history!", 0, func(_ []Expr) (Expr, error) {
		if es := a.getOrCreateEshell(a.session.ActiveBuffer(), ""); es != nil {
			es.ResetHistoryCursor()
		}
		return okSym, nil
	})
	primitive(env, "eshell-run-builtin", 1, func(args []Expr) (Expr, error) {
		cmd, err := expectString("eshell-run-builtin", args[0])
		if err != nil {
			return nil, err
		}
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return makeList(Boolean(false), newString(""), Boolean(false), Boolean(false), Boolean(false)), nil
		}
		handled, out, clearBuf, quitBuf, runErr := es.RunBuiltin(cmd)
		var errVal Expr = Boolean(false)
		if runErr != nil {
			errVal = newString(runErr.Error())
		}
		return makeList(truth(handled), newString(out), truth(clearBuf), truth(quitBuf), errVal), nil
	})
	primitive(env, "eshell-run-async!", 1, func(args []Expr) (Expr, error) {
		cmd, err := expectString("eshell-run-async!", args[0])
		if err != nil {
			return nil, err
		}
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return makeList(Symbol{content: "error"}, newString("No active buffer")), nil
		}
		es := a.getOrCreateEshell(buf, "")
		a.eshellMu.Lock()
		a.eshellNextID++
		procID := a.eshellNextID
		a.eshellMu.Unlock()

		proc, err := editor.StartProcess(procID, es.Cwd(), cmd, func(ev editor.ProcessEvent) {
			a.session.PostEvent(func() {
				if len(ev.Chunk) > 0 {
					editor.AppendANSIOutput(buf, ev.Chunk)
					buf.SetPoint(buf.Len())
					if w := a.session.ActiveWindow(); w != nil && w.Buffer == buf {
						w.Point = buf.Point()
					}
				}
				if ev.Done {
					if buf.Len() > 0 && buf.ReadAt(buf.Len()-1, 1) != "\n" {
						editor.AppendANSIOutput(buf, []byte("\n"))
					}
					if ev.Err != nil && ev.ExitCode != 0 {
						low := strings.ToLower(ev.Err.Error())
						if strings.Contains(low, "killed") || strings.Contains(low, "signal") || strings.Contains(low, "interrupt") {
							editor.AppendANSIOutput(buf, []byte("[interrupted]\n"))
						}
					}
					prompt := es.Prompt()
					editor.AppendANSIOutput(buf, []byte(prompt))
					es.SetPromptOffset(buf.Len())
					buf.SetPoint(buf.Len())
					if w := a.session.ActiveWindow(); w != nil && w.Buffer == buf {
						w.Point = buf.Point()
					}
				}
			})
		})
		if err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		es.SetActiveProcess(proc)
		return Boolean(true), nil
	})
	primitive(env, "eshell-interrupt!", 0, func(_ []Expr) (Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return Boolean(false), nil
		}
		return truth(es.Interrupt()), nil
	})
	primitive(env, "eshell-running?", 0, func(_ []Expr) (Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return Boolean(false), nil
		}
		p := es.ActiveProcess()
		return truth(p != nil && p.Running()), nil
	})
	primitive(env, "eshell-complete", 1, func(args []Expr) (Expr, error) {
		input, err := expectString("eshell-complete", args[0])
		if err != nil {
			return nil, err
		}
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return makeList(newString(""), Nil{}), nil
		}
		prefix, cands := es.CompleteToken(input)
		items := make([]Expr, len(cands))
		for i, c := range cands {
			items[i] = newString(c)
		}
		return makeList(newString(prefix), makeList(items...)), nil
	})
	varPrim("eshell-wait!", func(args []Expr) (Expr, error) {
		if len(args) > 1 {
			return nil, fmt.Errorf("eshell-wait! expects 0 or 1 arguments")
		}
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			a.session.DrainEvents()
			return Boolean(false), nil
		}
		p := es.ActiveProcess()
		if p == nil {
			a.session.DrainEvents()
			return Boolean(false), nil
		}
		p.Wait()
		a.session.DrainEvents()
		return Boolean(true), nil
	})

	// --- Dired primitives ---
	varPrim("editor-dired-read", func(args []Expr) (Expr, error) {
		if len(args) < 1 || len(args) > 3 {
			return nil, fmt.Errorf("editor-dired-read expects 1 to 3 arguments")
		}
		dir, err := expectString("editor-dired-read", args[0])
		if err != nil {
			return nil, err
		}
		sortBy := editor.DiredSortName
		if len(args) >= 2 {
			sortBy, err = expectString("editor-dired-read", args[1])
			if err != nil {
				return nil, err
			}
		}
		marks := make(map[string]rune)
		if len(args) == 3 {
			cur := args[2]
			for cur != nil && !isNull(cur) {
				pair, ok := cur.(*Pair)
				if !ok {
					break
				}
				if entry, ok := pair.car.(*Pair); ok {
					k, err1 := expectString("editor-dired-read", entry.car)
					v, err2 := expectString("editor-dired-read", entry.cdr)
					if err1 == nil && err2 == nil && len(v) > 0 {
						marks[k] = rune(v[0])
					}
				}
				cur = pair.cdr
			}
		}
		absDir, entries, err := editor.ReadDiredEntries(dir, sortBy)
		if err != nil {
			return nil, err
		}
		for i := range entries {
			if m, ok := marks[entries[i].Path]; ok {
				entries[i].Mark = m
			}
		}
		text, lineToEntry := editor.FormatDiredBuffer(absDir, entries, sortBy)

		lineKeys := make([]int, 0, len(lineToEntry))
		for ln := range lineToEntry {
			lineKeys = append(lineKeys, ln)
		}
		sort.Ints(lineKeys)
		linePairs := make([]Expr, len(lineKeys))
		for i, ln := range lineKeys {
			linePairs[i] = &Pair{car: integer(ln), cdr: integer(lineToEntry[ln])}
		}

		entryPairs := make([]Expr, len(entries))
		for i, e := range entries {
			entryPairs[i] = &Pair{
				car: integer(i),
				cdr: makeList(newString(e.Name), newString(e.Path), truth(e.IsDir)),
			}
		}
		return makeList(
			newString(absDir),
			newString(text),
			makeList(linePairs...),
			makeList(entryPairs...),
		), nil
	})
	primitive(env, "editor-dired-delete!", 1, func(args []Expr) (Expr, error) {
		p, err := expectString("editor-dired-delete!", args[0])
		if err != nil {
			return nil, err
		}
		if err := editor.DiredDelete(p); err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		return makeList(okSym), nil
	})
	primitive(env, "editor-dired-copy!", 2, func(args []Expr) (Expr, error) {
		src, err := expectString("editor-dired-copy!", args[0])
		if err != nil {
			return nil, err
		}
		dst, err := expectString("editor-dired-copy!", args[1])
		if err != nil {
			return nil, err
		}
		if err := editor.DiredCopy(src, dst); err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		return makeList(okSym), nil
	})
	primitive(env, "editor-dired-rename!", 2, func(args []Expr) (Expr, error) {
		src, err := expectString("editor-dired-rename!", args[0])
		if err != nil {
			return nil, err
		}
		dst, err := expectString("editor-dired-rename!", args[1])
		if err != nil {
			return nil, err
		}
		if err := editor.DiredRename(src, dst); err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		return makeList(okSym), nil
	})
	primitive(env, "editor-dired-mkdir!", 1, func(args []Expr) (Expr, error) {
		p, err := expectString("editor-dired-mkdir!", args[0])
		if err != nil {
			return nil, err
		}
		if err := editor.DiredMkdir(p); err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		return makeList(okSym), nil
	})

	// --- Org / Auto-Pair / Auto-Indent / File / Window / Popup primitives ---
	primitive(env, "editor-org-next-heading", 0, func(_ []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return Boolean(false), nil
		}
		curLine := b.OffsetToLine(b.Point())
		if next, ok := editor.OrgNextHeading(b, curLine); ok {
			return integer(next), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-org-prev-heading", 0, func(_ []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return Boolean(false), nil
		}
		curLine := b.OffsetToLine(b.Point())
		if prev, ok := editor.OrgPrevHeading(b, curLine); ok {
			return integer(prev), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-org-cycle-todo!", 0, func(_ []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return Boolean(false), nil
		}
		curLine := b.OffsetToLine(b.Point())
		if state, ok := editor.OrgCycleTodo(b, curLine); ok {
			return newString(state), nil
		}
		return Boolean(false), nil
	})
	primitive(env, "editor-org-promote!", 0, func(_ []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return Boolean(false), nil
		}
		return truth(editor.OrgPromoteHeading(b, b.OffsetToLine(b.Point()))), nil
	})
	primitive(env, "editor-org-demote!", 0, func(_ []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return Boolean(false), nil
		}
		return truth(editor.OrgDemoteHeading(b, b.OffsetToLine(b.Point()))), nil
	})
	primitive(env, "editor-org-insert-heading!", 0, func(_ []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return integer(0), nil
		}
		pt := editor.OrgInsertHeading(b, b.OffsetToLine(b.Point()))
		b.SetPoint(pt)
		if w := a.session.ActiveWindow(); w != nil && w.Buffer == b {
			w.Point = pt
		}
		return integer(pt), nil
	})
	primitive(env, "editor-auto-pair-insert!", 1, func(args []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return Boolean(false), nil
		}
		var r rune
		switch v := args[0].(type) {
		case *String:
			s := v.Print()
			var sz int
			r, sz = utf8.DecodeRuneInString(s)
			if sz <= 0 {
				return Boolean(false), nil
			}
		case Character:
			r = rune(v)
		default:
			return nil, fmt.Errorf("editor-auto-pair-insert! expects a string or char")
		}
		return truth(editor.AutoPairInsert(b, r)), nil
	})
	primitive(env, "editor-auto-pair-backspace!", 0, func(_ []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return Boolean(false), nil
		}
		return truth(editor.AutoPairBackspace(b)), nil
	})
	primitive(env, "editor-indent-line!", 1, func(args []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return integer(0), nil
		}
		mode, err := expectString("editor-indent-line!", args[0])
		if err != nil {
			return nil, err
		}
		useTabs := mode == "go-mode" || mode == "makefile-mode"
		curLine := b.OffsetToLine(b.Point())
		newOff := editor.IndentLine(b, mode, curLine, a.session.TabWidth, useTabs)
		b.SetPoint(newOff)
		if w := a.session.ActiveWindow(); w != nil && w.Buffer == b {
			w.Point = newOff
		}
		return integer(newOff), nil
	})
	primitive(env, "editor-indent-region!", 3, func(args []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return integer(0), nil
		}
		mode, err := expectString("editor-indent-region!", args[0])
		if err != nil {
			return nil, err
		}
		startOff, err := expectInt("editor-indent-region!", args[1])
		if err != nil {
			return nil, err
		}
		endOff, err := expectInt("editor-indent-region!", args[2])
		if err != nil {
			return nil, err
		}
		useTabs := mode == "go-mode" || mode == "makefile-mode"
		count := editor.IndentRegion(b, mode, startOff, endOff, a.session.TabWidth, useTabs)
		return integer(count), nil
	})
	varPrim("editor-enlarge-window!", func(args []Expr) (Expr, error) {
		delta := 1
		if len(args) == 1 {
			var err error
			delta, err = expectInt("editor-enlarge-window!", args[0])
			if err != nil {
				return nil, err
			}
		} else if len(args) > 1 {
			return nil, fmt.Errorf("editor-enlarge-window! expects 0 or 1 arguments")
		}
		return truth(a.session.EnlargeWindow(delta)), nil
	})
	varPrim("editor-shrink-window!", func(args []Expr) (Expr, error) {
		delta := 1
		if len(args) == 1 {
			var err error
			delta, err = expectInt("editor-shrink-window!", args[0])
			if err != nil {
				return nil, err
			}
		} else if len(args) > 1 {
			return nil, fmt.Errorf("editor-shrink-window! expects 0 or 1 arguments")
		}
		return truth(a.session.ShrinkWindow(delta)), nil
	})
	primitive(env, "editor-write-file!", 1, func(args []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return Boolean(false), nil
		}
		path, err := expectString("editor-write-file!", args[0])
		if err != nil {
			return nil, err
		}
		path = editor.ExpandUserPath(path)
		oldPath := b.Path()
		if oldPath != "" && editor.CanonicalLSPPath(oldPath) != editor.CanonicalLSPPath(path) {
			a.lspNotifyClose(b)
		}
		if err := b.SaveFile(path); err != nil {
			return nil, err
		}
		if base := filepath.Base(path); base != "" && base != "." && base != string(filepath.Separator) {
			b.SetName(base)
		}
		a.fileStamps[b] = editor.StatFileStamp(b.Path())
		a.lspNotifyOpen(b)
		a.lspNotifySave(b)
		return Boolean(true), nil
	})
	primitive(env, "editor-revert-buffer!", 0, func(_ []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return makeList(Symbol{content: "error"}, newString("No active buffer")), nil
		}
		path := b.Path()
		if path == "" {
			return makeList(Symbol{content: "error"}, newString("Buffer is not visiting a file")), nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return makeList(Symbol{content: "error"}, newString(err.Error())), nil
		}
		oldPt := b.Point()
		wasRO := b.ReadOnly()
		if wasRO {
			b.SetReadOnly(false)
		}
		b.BeginUndoGroup()
		if b.Len() > 0 {
			b.Delete(0, b.Len())
		}
		if len(data) > 0 {
			b.Insert(0, string(data))
		}
		b.EndUndoGroup()
		b.MarkSaved()
		if wasRO {
			b.SetReadOnly(true)
		}
		if oldPt > b.Len() {
			oldPt = b.Len()
		}
		b.SetPoint(oldPt)
		if w := a.session.ActiveWindow(); w != nil && w.Buffer == b {
			w.Point = oldPt
		}
		a.fileStamps[b] = editor.StatFileStamp(path)
		a.lspNotifyRevert(b)
		return okSym, nil
	})
	primitive(env, "editor-file-changed-on-disk?", 0, func(_ []Expr) (Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil || b.Path() == "" {
			return Boolean(false), nil
		}
		prev, ok := a.fileStamps[b]
		if !ok {
			return Boolean(false), nil
		}
		return truth(editor.HasFileChangedOnDisk(b.Path(), prev)), nil
	})
	primitive(env, "editor-record-file-stamp!", 0, func(_ []Expr) (Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil && b.Path() != "" {
			a.fileStamps[b] = editor.StatFileStamp(b.Path())
		}
		return okSym, nil
	})
	primitive(env, "editor-minibuffer-set-popup!", 4, func(args []Expr) (Expr, error) {
		open := isTrue(args[0])
		items, err := exprToStringList("editor-minibuffer-set-popup!", args[1])
		if err != nil {
			return nil, err
		}
		idx, err := expectInt("editor-minibuffer-set-popup!", args[2])
		if err != nil {
			return nil, err
		}
		search, err := expectString("editor-minibuffer-set-popup!", args[3])
		if err != nil {
			return nil, err
		}
		mb := a.session.Minibuffer()
		mb.PopupOpen = open
		mb.PopupItems = items
		mb.PopupIndex = idx
		mb.PopupSearch = search
		return okSym, nil
	})
	primitive(env, "editor-fuzzy-match-mru", 3, func(args []Expr) (Expr, error) {
		items, err := exprToStringList("editor-fuzzy-match-mru", args[0])
		if err != nil {
			return nil, err
		}
		query, err := expectString("editor-fuzzy-match-mru", args[1])
		if err != nil {
			return nil, err
		}
		mru, err := exprToStringList("editor-fuzzy-match-mru", args[2])
		if err != nil {
			return nil, err
		}
		ranked := fuzzyMatchMRU(items, query, mru)
		out := make([]Expr, len(ranked))
		for i, s := range ranked {
			out[i] = newString(s)
		}
		return makeList(out...), nil
	})
}

func fuzzyMatchMRU(items []string, query string, mru []string) []string {
	mruRank := make(map[string]int, len(mru))
	for i, s := range mru {
		if _, exists := mruRank[s]; !exists {
			mruRank[s] = i
		}
	}
	if query == "" {
		if len(mru) == 0 {
			return items
		}
		present := make(map[string]bool, len(items))
		for _, it := range items {
			present[it] = true
		}
		used := make(map[string]bool, len(mru))
		out := make([]string, 0, len(items))
		for _, m := range mru {
			if present[m] && !used[m] {
				out = append(out, m)
				used[m] = true
			}
		}
		for _, it := range items {
			if !used[it] {
				out = append(out, it)
			}
		}
		return out
	}

	type scored struct {
		tier int
		mru  int
		span int
		name string
	}
	qLower := strings.ToLower(query)
	qRunes := []rune(qLower)
	results := make([]scored, 0, len(items))
	for _, cand := range items {
		rank, ok := mruRank[cand]
		if !ok {
			rank = 1000000
		}
		cLower := strings.ToLower(cand)
		switch {
		case cLower == qLower:
			results = append(results, scored{0, rank, 0, cand})
		case strings.HasPrefix(cLower, qLower):
			results = append(results, scored{1, rank, 0, cand})
		default:
			if idx := strings.Index(cLower, qLower); idx >= 0 {
				results = append(results, scored{2, rank, idx, cand})
				continue
			}
			// Fuzzy subsequence match.
			cRunes := []rune(cLower)
			qi := 0
			first := -1
			for ci, r := range cRunes {
				if r == qRunes[qi] {
					if first < 0 {
						first = ci
					}
					qi++
					if qi == len(qRunes) {
						results = append(results, scored{3, rank, ci + 1 - first, cand})
						break
					}
				}
			}
		}
	}
	sort.Slice(results, func(i, j int) bool {
		a, b := results[i], results[j]
		if a.tier != b.tier {
			return a.tier < b.tier
		}
		if a.mru != b.mru {
			return a.mru < b.mru
		}
		if a.span != b.span {
			return a.span < b.span
		}
		return a.name < b.name
	})
	out := make([]string, len(results))
	for i, r := range results {
		out[i] = r.name
	}
	return out
}

func runeOffsetToByteOffset(s string, runeOff int) int {
	if runeOff <= 0 {
		return 0
	}
	count := 0
	for i := range s {
		if count == runeOff {
			return i
		}
		count++
	}
	return len(s)
}

func byteOffsetToRuneOffset(s string, byteOff int) int {
	if byteOff <= 0 {
		return 0
	}
	if byteOff > len(s) {
		byteOff = len(s)
	}
	return utf8.RuneCountInString(s[:byteOff])
}
