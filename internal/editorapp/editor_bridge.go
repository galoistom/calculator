package editorapp

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"calculator/editor"
	"calculator/internal/scheme"
)

// DefaultEditorStepBudget caps bytecode scheme.VM execution for interactive M-: / C-x C-e / key dispatch
// so runaway expressions cannot freeze the TUI.
const DefaultEditorStepBudget = 200000

// DefaultScratchContent is loaded into *scratch* when launching `--edit` or `--gui` without a file argument.
const DefaultScratchContent = `;; *scratch* — Scheme-hosted editor (scheme-mode)
;; C-x C-e: eval-last-sexp | C-c C-t: scheme-check-types | M-x: commands | M-:: eval | C-x C-c: quit

`

var errEditorStepBudget = errors.New("interrupted: step budget exceeded")

// EditorOptions configures CLI/pager/display/clipboard/init options for EditorApp.
type EditorOptions struct {
	Path                 string
	ExtraPaths           []string
	InitialMode          string
	Funcalls             []string
	EvalExprs            []string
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
	CursorTrailMs        int  // <0 uses GUI default (480ms); 0 disables
	CursorTrailThreshold int  // <0 uses GUI default (1 cell)
	ClipboardWriter      io.Writer
	OnClipboardSet       func(string)
	OnClipboardGet       func() (string, error)
	SystemClipboard      bool // enable native OS clipboard tool fallback (pbcopy/pbpaste, wl-copy/wl-paste, xclip/xsel)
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

// ParseEditorCLIArgs parses CLI flags for --edit and --gui modes.
func ParseEditorCLIArgs(args []string) (EditorOptions, error) {
	return parseEditorCLIArgs(args)
}

// ExtractFlagValue extracts either "--flag=val" or "--flag val" at args[i].
func ExtractFlagValue(args []string, i int, name string) (string, int, error) {
	return extractFlagValue(args, i, name)
}

// ApplyEditorCLIFlag parses one shared editor flag (including +line[:col]) at args[i].
// Returns (true, nextIdx, err) if recognized, or (false, i, nil) otherwise.
func ApplyEditorCLIFlag(opts *EditorOptions, args []string, i int) (bool, int, error) {
	arg := args[i]
	parseIntArg := func(flagName string, val string) (int, error) {
		n, err := strconv.Atoi(val)
		if err != nil {
			return 0, fmt.Errorf("%s expects an integer, got %q", flagName, val)
		}
		return n, nil
	}
	switch {
	case arg == "-q" || arg == "--no-init-file":
		opts.NoInitFile = true
		return true, i, nil
	case arg == "--no-lsp":
		opts.AutoStartLSP = false
		return true, i, nil
	case arg == "--opt":
		opts.Opt = true
		return true, i, nil
	case arg == "--bootstrap":
		opts.Bootstrap = true
		return true, i, nil
	case arg == "--input-line" || strings.HasPrefix(arg, "--input-line="):
		val, nextI, err := extractFlagValue(args, i, "--input-line")
		if err != nil {
			return true, i, err
		}
		n, err := parseIntArg("--input-line", val)
		if err != nil {
			return true, i, err
		}
		opts.InputLine = n
		return true, nextI, nil
	case arg == "--cursor-line" || strings.HasPrefix(arg, "--cursor-line="):
		val, nextI, err := extractFlagValue(args, i, "--cursor-line")
		if err != nil {
			return true, i, err
		}
		n, err := parseIntArg("--cursor-line", val)
		if err != nil {
			return true, i, err
		}
		opts.CursorLine = n
		return true, nextI, nil
	case arg == "--cursor-column" || strings.HasPrefix(arg, "--cursor-column="):
		val, nextI, err := extractFlagValue(args, i, "--cursor-column")
		if err != nil {
			return true, i, err
		}
		n, err := parseIntArg("--cursor-column", val)
		if err != nil {
			return true, i, err
		}
		opts.CursorColumn = n
		return true, nextI, nil
	case arg == "--clipboard" || strings.HasPrefix(arg, "--clipboard="):
		val, nextI, err := extractFlagValue(args, i, "--clipboard")
		if err != nil {
			return true, i, err
		}
		n, err := parseIntArg("--clipboard", val)
		if err != nil {
			return true, i, err
		}
		if n < editor.OSC52Disabled || n > editor.OSC52ST {
			return true, i, fmt.Errorf("--clipboard expects 0, 1, or 2, got %d", n)
		}
		opts.ClipboardMode = n
		return true, nextI, nil
	case arg == "--mouse" || strings.HasPrefix(arg, "--mouse="):
		val, nextI, err := extractFlagValue(args, i, "--mouse")
		if err != nil {
			return true, i, err
		}
		n, err := parseIntArg("--mouse", val)
		if err != nil {
			return true, i, err
		}
		if n < editor.MouseModeOff || n > editor.MouseModeAllMotion {
			return true, i, fmt.Errorf("--mouse expects 0, 1, or 2, got %d", n)
		}
		opts.MouseMode = n
		return true, nextI, nil
	case arg == "--font" || strings.HasPrefix(arg, "--font="):
		val, nextI, err := extractFlagValue(args, i, "--font")
		if err != nil {
			return true, i, err
		}
		opts.FontPath = val
		return true, nextI, nil
	case arg == "--cjk-font" || strings.HasPrefix(arg, "--cjk-font="):
		val, nextI, err := extractFlagValue(args, i, "--cjk-font")
		if err != nil {
			return true, i, err
		}
		opts.CJKFontPath = val
		return true, nextI, nil
	case arg == "--font-size" || strings.HasPrefix(arg, "--font-size="):
		val, nextI, err := extractFlagValue(args, i, "--font-size")
		if err != nil {
			return true, i, err
		}
		n, err := parseIntArg("--font-size", val)
		if err != nil {
			return true, i, err
		}
		if n <= 0 {
			return true, i, fmt.Errorf("--font-size expects a positive integer, got %d", n)
		}
		opts.FontSize = n
		return true, nextI, nil
	case arg == "--mac-cmd-meta":
		opts.MacNoSwapCmdOpt = false
		return true, i, nil
	case arg == "--no-mac-cmd-meta":
		opts.MacNoSwapCmdOpt = true
		return true, i, nil
	case arg == "--invert-scroll":
		opts.InvertScroll = true
		return true, i, nil
	case arg == "--cursor-trail-ms" || strings.HasPrefix(arg, "--cursor-trail-ms="):
		val, nextI, err := extractFlagValue(args, i, "--cursor-trail-ms")
		if err != nil {
			return true, i, err
		}
		n, err := parseIntArg("--cursor-trail-ms", val)
		if err != nil {
			return true, i, err
		}
		if n < 0 {
			return true, i, fmt.Errorf("--cursor-trail-ms expects a non-negative integer, got %d", n)
		}
		opts.CursorTrailMs = n
		return true, nextI, nil
	case arg == "--cursor-trail-threshold" || strings.HasPrefix(arg, "--cursor-trail-threshold="):
		val, nextI, err := extractFlagValue(args, i, "--cursor-trail-threshold")
		if err != nil {
			return true, i, err
		}
		n, err := parseIntArg("--cursor-trail-threshold", val)
		if err != nil {
			return true, i, err
		}
		if n < 0 {
			return true, i, fmt.Errorf("--cursor-trail-threshold expects a non-negative integer, got %d", n)
		}
		opts.CursorTrailThreshold = n
		return true, nextI, nil
	case len(arg) > 1 && arg[0] == '+':
		line, col, ok := parsePlusLineCol(arg[1:])
		if !ok {
			return true, i, fmt.Errorf("invalid +line[:col] argument: %q", arg)
		}
		opts.GotoLine = line
		opts.GotoCol = col
		return true, i, nil
	default:
		return false, i, nil
	}
}

func parseEditorCLIArgs(args []string) (EditorOptions, error) {
	opts := DefaultEditorOptions()
	opts.AutoStartLSP = true
	stopOpts := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !stopOpts && arg == "--" {
			stopOpts = true
			continue
		}
		if !stopOpts {
			consumed, nextI, err := ApplyEditorCLIFlag(&opts, args, i)
			if err != nil {
				return opts, err
			}
			if consumed {
				i = nextI
				continue
			}
			if strings.HasPrefix(arg, "-") {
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

	customMode     string
	customGen      uint64
	customCache    map[string][]editor.Span
	customErrShown bool
}

// EditorApp connects the zero-CGO editor.Session TUI with a live Scheme environment
// running stdlib/editor/*.scm on the Core bytecode scheme.VM.
type EditorApp struct {
	session          *editor.Session
	env              *scheme.Environment
	evalOut          *bytes.Buffer
	killRing         []string
	stepBudget       int
	clipboardMode    int
	clipboardWriter  io.Writer
	onClipboardSet   func(string)
	onClipboardGet   func() (string, error)
	systemClipboard  bool
	lastClipboard    string
	lastClipboardSeq string
	noInitFile       bool

	styles             *editor.StyleTable
	highlighters       map[*editor.Buffer]*bufHighlighter
	customHighlighters map[string]scheme.Expr
	highlightGen       uint64
	fileStamps         map[*editor.Buffer]editor.FileStamp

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

	autoStartLSP    bool
	lsp             *editor.LSPManager
	lspSyncedRev    map[*editor.Buffer]uint64
	lspXrefStack    []lspXrefEntry
	lspComp         *lspCompletionState
	lspMu           sync.Mutex
	lspReqGen       map[string]uint64
	lspWG           sync.WaitGroup
	autoCompEnabled bool
	autoComp        *autoCompleteState
}

// NewEditorApp creates a headless or interactive EditorApp with default options and its
// own isolated Scheme environment layered on top of the standard library.
func NewEditorApp(width, height int, initial *editor.Buffer) (*EditorApp, error) {
	return NewEditorAppWithOptions(width, height, initial, DefaultEditorOptions())
}

// NewEditorAppWithOptions creates an EditorApp configured with opts.
func NewEditorAppWithOptions(width, height int, initial *editor.Buffer, opts EditorOptions) (*EditorApp, error) {
	evalOut := new(bytes.Buffer)
	baseEnv, err := scheme.NewEditorSessionEnvironment(evalOut, true, false)
	if err != nil {
		return nil, err
	}
	return newEditorApp(baseEnv, evalOut, width, height, initial, opts)
}

// NewEditorAppWithEnv creates an EditorApp whose child environment sits on top of baseEnv.
func NewEditorAppWithEnv(baseEnv *scheme.Environment, width, height int, initial *editor.Buffer) (*EditorApp, error) {
	return NewEditorAppWithEnvOptions(baseEnv, width, height, initial, DefaultEditorOptions())
}

// NewEditorAppWithEnvOptions creates an EditorApp on top of baseEnv with explicit opts.
func NewEditorAppWithEnvOptions(baseEnv *scheme.Environment, width, height int, initial *editor.Buffer, opts EditorOptions) (*EditorApp, error) {
	if baseEnv == nil {
		return NewEditorAppWithOptions(width, height, initial, opts)
	}
	return newEditorApp(baseEnv, nil, width, height, initial, opts)
}

func newEditorApp(baseEnv *scheme.Environment, evalOut *bytes.Buffer, width, height int, initial *editor.Buffer, opts EditorOptions) (*EditorApp, error) {
	app := &EditorApp{
		session:         editor.NewSession(width, height, initial),
		env:             scheme.NewEnvironment(baseEnv),
		evalOut:         evalOut,
		stepBudget:      DefaultEditorStepBudget,
		clipboardMode:   opts.ClipboardMode,
		clipboardWriter: opts.ClipboardWriter,
		onClipboardSet:  opts.OnClipboardSet,
		onClipboardGet:  opts.OnClipboardGet,
		systemClipboard: opts.SystemClipboard,
		noInitFile:      opts.NoInitFile,
		styles:          editor.DefaultStyleTable(),
		highlighters:    make(map[*editor.Buffer]*bufHighlighter),
		fileStamps:      make(map[*editor.Buffer]editor.FileStamp),
		compileErrIdx:   -1,
		eshellSessions:  make(map[*editor.Buffer]*editor.EshellSession),
		autoCompEnabled: true,
	}
	app.session.SetMouseMode(opts.MouseMode)
	if opts.PagerMode {
		app.session.SetPagerMode(true)
	}
	app.session.OnClipboard = app.handleSessionClipboard
	app.session.OnPaste = app.pasteText
	app.session.HighlightBufferLine = app.highlightBufferLine
	app.initLSP(opts.AutoStartLSP)

	app.registerPrimitives()
	app.registerLSPPrimitives()
	app.registerProjectPrimitives()
	app.registerCommentPrimitives()
	app.registerEditStructPrimitives()
	app.registerRegistryPrimitives()
	app.registerFloatPrimitives()
	app.registerImagePrimitives()
	app.registerVideoPrimitives()
	app.registerDiredPreviewPrimitives()
	app.registerGitPrimitives()
	app.registerCompletionPrimitives()
	app.registerSchemeProcPrimitives()
	app.registerMathPreviewPrimitives()
	app.registerIntrospectPrimitives()

	for _, path := range scheme.EditorSources {
		chunk, _, err := loadEditorChunk(app.env, path)
		if err != nil {
			return nil, err
		}
		if _, err := scheme.NewVM(chunk, app.env).Run(); err != nil {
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

	// Auto-load ~/.parenpoint.scm (or $XDG_CONFIG_HOME/parenpoint/init.scm), falling back to legacy ~/.calc-emacs.scm paths, unless -q/--no-init-file.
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
func (a *EditorApp) Env() *scheme.Environment { return a.env }

// Styles returns the live Dracula/custom StyleTable shared across syntax highlighters.
func (a *EditorApp) Styles() *editor.StyleTable { return a.styles }

func (a *EditorApp) detectBufferMode(buf *editor.Buffer) string {
	if buf == nil {
		return "text-mode"
	}
	if buf.ImageView != nil {
		return "image-mode"
	}
	if buf.VideoView != nil {
		return "video-mode"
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
	if bh != nil {
		mode := bh.hl.Mode()
		if fn, ok := a.customHighlighter(mode); ok {
			base = a.highlightLineWithScheme(bh, fn, text)
		} else if mode != "text-mode" {
			preserveANSI := false
			if mode == "eshell-mode" {
				if allANSI := buf.ANSIStyles(); line >= 0 && line < len(allANSI) && len(allANSI[line]) > 0 {
					preserveANSI = true
				}
			}
			if !preserveANSI {
				if rev := buf.Revision(); rev != bh.rev {
					bh.hl.InvalidateFrom(0)
					bh.rev = rev
				}
				base = bh.hl.HighlightLine(buf, line, text)
			}
		}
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

func (a *EditorApp) customHighlighter(mode string) (scheme.Expr, bool) {
	if a == nil || len(a.customHighlighters) == 0 {
		return nil, false
	}
	fn, ok := a.customHighlighters[mode]
	return fn, ok
}

const schemeHighlightCacheMax = 4096

// highlightLineWithScheme invokes a Scheme-registered line highlighter and caches
// results by line text (the callback is pure and receives only the line string).
func (a *EditorApp) highlightLineWithScheme(bh *bufHighlighter, fn scheme.Expr, text string) []editor.Span {
	if bh == nil || fn == nil {
		return nil
	}
	mode := bh.hl.Mode()
	if bh.customCache == nil || bh.customMode != mode || bh.customGen != a.highlightGen {
		bh.customMode = mode
		bh.customGen = a.highlightGen
		bh.customCache = make(map[string][]editor.Span)
		bh.customErrShown = false
	}
	if spans, ok := bh.customCache[text]; ok {
		return spans
	}
	result, err := a.callSchemeExpr(fn, []scheme.Expr{scheme.NewString(text)})
	var spans []editor.Span
	if err == nil {
		spans, err = a.parseSchemeHighlightSpans(text, result)
	}
	if err != nil {
		spans = nil
		if !bh.customErrShown {
			bh.customErrShown = true
			a.session.SetMessage("Syntax highlighter error: " + err.Error())
		}
	}
	if len(bh.customCache) >= schemeHighlightCacheMax {
		bh.customCache = make(map[string][]editor.Span)
	}
	bh.customCache[text] = spans
	return spans
}

func schemeHighlightStringOrSymbol(v scheme.Expr) (string, bool) {
	switch x := v.(type) {
	case *scheme.String:
		s := strings.TrimSpace(x.Print())
		return s, s != ""
	case scheme.Symbol:
		s := strings.TrimSpace(x.Name())
		return s, s != ""
	default:
		return "", false
	}
}

func parseSchemeHighlightAttrs(v scheme.Expr) (editor.Attr, error) {
	if v == nil {
		return editor.AttrNone, nil
	}
	var items []scheme.Expr
	switch v.(type) {
	case scheme.Nil:
		return editor.AttrNone, nil
	case *scheme.Pair:
		var err error
		items, err = unwrapProperSchemeList(v)
		if err != nil {
			return editor.AttrNone, fmt.Errorf("attrs must be a proper list")
		}
	default:
		items = []scheme.Expr{v}
	}
	var attr editor.Attr
	for _, item := range items {
		name, ok := schemeHighlightStringOrSymbol(item)
		if !ok {
			return editor.AttrNone, fmt.Errorf("invalid attribute %s", scheme.Print(item))
		}
		switch strings.ToLower(name) {
		case "", "none":
		case "bold":
			attr |= editor.AttrBold
		case "dim":
			attr |= editor.AttrDim
		case "italic":
			attr |= editor.AttrItalic
		case "underline":
			attr |= editor.AttrUnderline
		case "reverse":
			attr |= editor.AttrReverse
		default:
			return editor.AttrNone, fmt.Errorf("unknown attribute %q", name)
		}
	}
	return attr, nil
}

// parseSchemeHighlightSpans converts Scheme spans ((start end role [attrs]) ...)
// with rune offsets into normalized byte-offset editor.Span values.
func (a *EditorApp) parseSchemeHighlightSpans(text string, result scheme.Expr) ([]editor.Span, error) {
	if result == nil {
		return nil, nil
	}
	switch result.(type) {
	case scheme.Nil:
		return nil, nil
	case scheme.Boolean:
		if !scheme.IsTrue(result) {
			return nil, nil
		}
		return nil, fmt.Errorf("highlighter returned #t; expected a list of (start end role [attrs]) spans")
	}
	items, err := unwrapProperSchemeList(result)
	if err != nil {
		return nil, fmt.Errorf("highlighter must return a list of (start end role [attrs]) spans")
	}
	if len(items) == 0 {
		return nil, nil
	}
	offsets := make([]int, 0, utf8.RuneCountInString(text)+1)
	for i := range text {
		offsets = append(offsets, i)
	}
	offsets = append(offsets, len(text))
	runeLen := len(offsets) - 1
	spans := make([]editor.Span, 0, len(items))
	for idx, item := range items {
		fields, err := unwrapProperSchemeList(item)
		if err != nil || len(fields) < 3 || len(fields) > 4 {
			return nil, fmt.Errorf("highlighter span %d must be a list (start end role [attrs])", idx)
		}
		start, err := expectInt("highlighter span start", fields[0])
		if err != nil {
			return nil, err
		}
		end, err := expectInt("highlighter span end", fields[1])
		if err != nil {
			return nil, err
		}
		role, ok := schemeHighlightStringOrSymbol(fields[2])
		if !ok {
			return nil, fmt.Errorf("highlighter span %d has invalid role", idx)
		}
		var color editor.Color
		if strings.HasPrefix(role, "#") {
			c, err := editor.ParseHexColor(role)
			if err != nil {
				return nil, fmt.Errorf("highlighter span %d: %w", idx, err)
			}
			color = c
		} else {
			color = a.styles.Color(role)
		}
		attr := editor.AttrNone
		if len(fields) == 4 {
			attr, err = parseSchemeHighlightAttrs(fields[3])
			if err != nil {
				return nil, fmt.Errorf("highlighter span %d: %w", idx, err)
			}
		}
		if start < 0 {
			start = 0
		}
		if end > runeLen {
			end = runeLen
		}
		if start >= runeLen || start >= end {
			continue
		}
		spans = append(spans, editor.Span{
			Start: offsets[start],
			End:   offsets[end],
			FG:    color,
			Attr:  attr,
		})
	}
	if len(spans) == 0 {
		return nil, nil
	}
	sort.SliceStable(spans, func(i, j int) bool {
		if spans[i].Start != spans[j].Start {
			return spans[i].Start < spans[j].Start
		}
		return spans[i].End < spans[j].End
	})
	out := spans[:0]
	for _, sp := range spans {
		if n := len(out); n > 0 {
			prev := &out[n-1]
			if sp.Start < prev.End {
				sp.Start = prev.End
				if sp.Start >= sp.End {
					continue
				}
			}
			if prev.End == sp.Start && prev.FG == sp.FG && prev.BG == sp.BG && prev.Attr == sp.Attr {
				prev.End = sp.End
				continue
			}
		}
		out = append(out, sp)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func (a *EditorApp) cleanupBufferState(buf *editor.Buffer) {
	if buf == nil {
		return
	}
	a.lspNotifyClose(buf)
	a.cleanupMathPreviewBuffer(buf)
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

	ansiParser := editor.NewANSIStreamParser()
	proc, err := editor.StartProcess(procID, dir, cmd, func(ev editor.ProcessEvent) {
		a.session.PostEvent(func() {
			a.compileMu.Lock()
			currentID := a.compileNextID
			a.compileMu.Unlock()
			if procID != currentID {
				return
			}
			if len(ev.Chunk) > 0 {
				editor.AppendANSIStreamOutput(compBuf, ansiParser, ev.Chunk)
			}
			if ev.Done {
				editor.FlushANSIStreamOutput(compBuf, ansiParser)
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
	if !a.noInitFile {
		if cacheDir, err := os.UserCacheDir(); err == nil && cacheDir != "" {
			es.SetHistoryFile(filepath.Join(cacheDir, "calculator", "eshell_history"))
		}
	}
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

// SetClipboardGetter registers a frontend callback used to read the system clipboard.
func (a *EditorApp) SetClipboardGetter(fn func() (string, error)) {
	a.onClipboardGet = fn
}

// SetSystemClipboard enables or disables native OS clipboard tool fallback.
func (a *EditorApp) SetSystemClipboard(enabled bool) {
	a.systemClipboard = enabled
}

func (a *EditorApp) pushKillRing(text string) {
	if text == "" {
		return
	}
	a.killRing = append(a.killRing, text)
	if len(a.killRing) > 64 {
		a.killRing = a.killRing[len(a.killRing)-64:]
	}
}

func (a *EditorApp) pushKillRingIfNew(text string) {
	if text == "" {
		return
	}
	if len(a.killRing) == 0 || a.killRing[len(a.killRing)-1] != text {
		a.pushKillRing(text)
	}
}

func (a *EditorApp) readSystemClipboard() (string, bool) {
	var (
		text string
		err  error
	)
	switch {
	case a.onClipboardGet != nil:
		text, err = a.onClipboardGet()
	case a.systemClipboard:
		text, err = editor.ReadSystemClipboard()
	default:
		return "", false
	}
	if err != nil {
		return "", false
	}
	return editor.NormalizeClipboardText(text), true
}

func (a *EditorApp) syncClipboardFromSystem() string {
	text, ok := a.readSystemClipboard()
	if !ok || text == "" {
		return ""
	}
	if text != a.lastClipboard {
		a.lastClipboard = text
		a.pushKillRingIfNew(text)
	}
	return text
}

func (a *EditorApp) handleSessionClipboard(text string) {
	if text == "" {
		return
	}
	a.pushKillRingIfNew(text)
	a.copyToClipboard(text)
}

// RecordClipboardCopy records text copied by a frontend shortcut (e.g. Cmd+C)
// into both the kill ring and the system clipboard.
func (a *EditorApp) RecordClipboardCopy(text string) {
	if text == "" {
		return
	}
	a.pushKillRingIfNew(text)
	a.copyToClipboard(text)
}

func (a *EditorApp) pasteText(text string) bool {
	text = editor.NormalizeClipboardText(text)
	if text == "" {
		return false
	}
	if a.session.Minibuffer().Active {
		for _, r := range text {
			if r == '\n' {
				continue
			}
			if r == '\t' {
				r = ' '
			}
			if unicode.IsControl(r) {
				continue
			}
			a.dispatchKey(string(r))
		}
		return true
	}
	buf := a.session.ActiveBuffer()
	if buf == nil {
		return false
	}
	if buf.ReadOnly() {
		a.session.SetMessage("Buffer is read-only")
		return true
	}
	buf.BreakUndoBoundary()
	buf.Insert(buf.Point(), text)
	buf.BreakUndoBoundary()
	a.lspCheckBufferChange(buf)
	a.notifyBufferAfterChange(buf)
	a.refreshParenHighlights()
	return true
}

func (a *EditorApp) copyToClipboard(text string) {
	if text == "" {
		return
	}
	a.lastClipboard = text
	if a.onClipboardSet != nil {
		a.onClipboardSet(text)
	} else if a.systemClipboard {
		_ = editor.WriteSystemClipboard(text)
	}
	if a.clipboardWriter != nil {
		a.lastClipboardSeq = editor.OSC52Sequence(text, a.clipboardMode)
		_ = editor.WriteOSC52(a.clipboardWriter, text, a.clipboardMode)
	}
}

func defaultInitFilePath() string {
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		for _, name := range []string{".parenpoint.scm", ".calc-emacs.scm"} {
			p := filepath.Join(home, name)
			if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
				return p
			}
		}
	}
	xdg := os.Getenv("XDG_CONFIG_HOME")
	if xdg == "" && home != "" {
		xdg = filepath.Join(home, ".config")
	}
	if xdg != "" {
		for _, dir := range []string{"parenpoint", "calculator"} {
			p := filepath.Join(xdg, dir, "init.scm")
			if info, statErr := os.Stat(p); statErr == nil && !info.IsDir() {
				return p
			}
		}
	}
	return ""
}

// LoadInitFile compiles and executes a Scheme init file in the editor environment.
// If path is empty, it resolves ~/.parenpoint.scm or $XDG_CONFIG_HOME/parenpoint/init.scm
// (falling back to legacy ~/.calc-emacs.scm and $XDG_CONFIG_HOME/calculator/init.scm).
func (a *EditorApp) LoadInitFile(path string) error {
	resolved := path
	if resolved == "" {
		resolved = defaultInitFilePath()
		if resolved == "" {
			return fmt.Errorf("no init file found (~/.parenpoint.scm or ~/.calc-emacs.scm)")
		}
	} else {
		resolved = editor.ExpandUserPath(resolved)
	}
	data, err := os.ReadFile(resolved)
	if err != nil {
		return err
	}
	source := string(data)
	var chunk *scheme.VMChunk
	var cachePath string
	if cacheDir, cacheErr := os.UserCacheDir(); cacheErr == nil && cacheDir != "" {
		cachePath = filepath.Join(cacheDir, "calculator", fmt.Sprintf("init-%016x.sbc", scheme.HashSBCSource(resolved)))
		if cached, ok := scheme.LoadSBCCache(cachePath, source); ok {
			chunk = cached
		}
	}
	if chunk == nil {
		chunk, err = scheme.CompileSource(resolved, source, a.env)
		if err != nil {
			return err
		}
		if cachePath != "" {
			_ = scheme.SaveSBCCache(cachePath, source, chunk)
		}
	}
	_, err = runVMWithBudget(scheme.NewVM(chunk, a.env), a.stepBudget)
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

func normalizeEditorModeName(mode string) string {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch m {
	case "", "default":
		return ""
	case "fundamental", "fundamental-mode":
		return "text-mode"
	case "shell", "sh":
		return "sh-mode"
	case "golang":
		return "go-mode"
	case "py":
		return "python-mode"
	case "elisp", "emacs-lisp":
		return "scheme-mode"
	case "c++":
		return "cpp-mode"
	case "md":
		return "markdown-mode"
	}
	if !strings.HasSuffix(m, "-mode") {
		m += "-mode"
	}
	return m
}

// ApplyStartupDirectives runs post-load CLI startup directives (--mode, --funcall, --eval).
func (a *EditorApp) ApplyStartupDirectives(opts EditorOptions) error {
	if mode := normalizeEditorModeName(opts.InitialMode); mode != "" {
		if _, err := a.callSchemeFunc("set-editor-mode!", []scheme.Expr{scheme.NewSymbol(mode)}, a.stepBudget); err != nil {
			return fmt.Errorf("--mode %s: %w", opts.InitialMode, err)
		}
	}
	for _, fn := range opts.Funcalls {
		name := strings.TrimSpace(fn)
		if name == "" {
			continue
		}
		if _, ok := a.registryCommandProc(name); !ok {
			return fmt.Errorf("--funcall: unknown editor command %q", name)
		}
		if _, err := a.callSchemeFunc("call-command", []scheme.Expr{scheme.NewSymbol(name)}, a.stepBudget); err != nil {
			return fmt.Errorf("--funcall %s: %w", name, err)
		}
	}
	for _, expr := range opts.EvalExprs {
		if strings.TrimSpace(expr) == "" {
			continue
		}
		chunk, err := scheme.CompileSource("<cli-eval>", expr, a.env)
		if err != nil {
			return fmt.Errorf("--eval: %w", err)
		}
		if _, err := runVMWithBudget(scheme.NewVM(chunk, a.env), a.stepBudget); err != nil {
			return fmt.Errorf("--eval: %w", err)
		}
	}
	return nil
}

// OpenInitialFile opens path in the editor session (creating a fresh buffer with that path
// if the file does not yet exist) and initializes its Scheme mode.
func (a *EditorApp) OpenInitialFile(path string) error {
	if path == "" {
		return nil
	}
	path = editor.ExpandUserPath(path)
	if fi, statErr := os.Stat(path); statErr == nil && fi.IsDir() {
		absDir, absErr := filepath.Abs(path)
		if absErr != nil {
			absDir = path
		}
		if _, err := a.callSchemeFunc("dired-open-dir!", []scheme.Expr{scheme.NewString(absDir)}, a.stepBudget); err != nil {
			return err
		}
		if a.session.FindBuffer("*scratch*") != nil && len(a.session.Buffers()) > 1 {
			a.session.KillBuffer("*scratch*")
		}
		a.refreshParenHighlights()
		return nil
	}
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
		} else {
			return err
		}
	}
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
	preBuf := a.session.ActiveBuffer()
	var preRev uint64
	prePt := 0
	if preBuf != nil {
		preRev = preBuf.Revision()
		prePt = preBuf.Point()
	}
	if a.autoCompHandleKey(key) {
		curBuf := a.session.ActiveBuffer()
		a.lspCheckBufferChange(curBuf)
		if curBuf != nil && curBuf == preBuf && curBuf.Revision() != preRev {
			a.notifyBufferAfterChange(curBuf)
		}
		a.refreshParenHighlights()
		return true
	}
	preMb := a.session.Minibuffer()
	preMbActive := preMb != nil && preMb.Active
	preMbInput := ""
	if preMbActive {
		preMbInput = preMb.Input
	}
	res, err := a.callSchemeFunc("editor-dispatch-key", []scheme.Expr{scheme.NewString(key)}, a.stepBudget)
	if err != nil {
		a.session.SetMessage("Error: " + err.Error())
		a.autoCompClose()
		curBuf := a.session.ActiveBuffer()
		a.lspCheckBufferChange(curBuf)
		if curBuf != nil && curBuf == preBuf && curBuf.Revision() != preRev {
			a.notifyBufferAfterChange(curBuf)
		}
		a.refreshParenHighlights()
		return true
	}
	curBuf := a.session.ActiveBuffer()
	a.autoCompAfterKey(key, preRev, prePt, preBuf, preMbActive, preMbInput)
	a.lspCheckBufferChange(curBuf)
	if curBuf != nil && curBuf == preBuf && curBuf.Revision() != preRev {
		a.notifyBufferAfterChange(curBuf)
	}
	a.refreshParenHighlights()
	return scheme.IsTrue(res)
}

func (a *EditorApp) callSchemeFunc(name string, args []scheme.Expr, budget int) (scheme.Expr, error) {
	fn, err := a.env.Lookup(name)
	if err != nil {
		return nil, err
	}
	if c, ok := fn.(*scheme.VMClosure); ok {
		return runVMClosureBudget(c, args, a.env, budget)
	}
	// Fallback if the user rebound the function to a non-scheme.VM callable at runtime.
	quoted := make([]scheme.Expr, 0, len(args)+1)
	quoted = append(quoted, scheme.NewSymbol(name))
	for _, arg := range args {
		quoted = append(quoted, scheme.MakeList(scheme.NewSymbol("quote"), arg))
	}
	chunk, err := scheme.CompileExpr(scheme.MakeList(quoted...), a.env)
	if err != nil {
		return nil, err
	}
	return runVMWithBudget(scheme.NewVM(chunk, a.env), budget)
}

func runVMClosureBudget(c *scheme.VMClosure, args []scheme.Expr, callerEnv *scheme.Environment, budget int) (scheme.Expr, error) {
	if budget <= 0 {
		budget = DefaultEditorStepBudget
	}
	return scheme.RunVMClosureBudget(c, args, callerEnv, budget, errEditorStepBudget)
}

func runVMWithBudget(vm *scheme.VM, budget int) (scheme.Expr, error) {
	if budget <= 0 {
		budget = DefaultEditorStepBudget
	}
	if !vm.RunSteps(budget) {
		vm.Cancel()
		return nil, errEditorStepBudget
	}
	return vm.Result()
}

func isTypedDirectiveLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if strings.HasPrefix(trimmed, ";") {
		trimmed = strings.TrimSpace(strings.TrimLeft(trimmed, ";"))
	}
	return trimmed == "#typed" || strings.HasPrefix(trimmed, "#typed ") || strings.HasPrefix(trimmed, "#typed\t")
}

func hasTypedHeader(source string) bool {
	lines := strings.SplitN(source, "\n", 10)
	checked := 0
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			continue
		}
		if isTypedDirectiveLine(trimmed) {
			return true
		}
		checked++
		if !strings.HasPrefix(trimmed, ";") || checked >= 5 {
			break
		}
	}
	return false
}

func stripTypedHeaderForParse(source string) string {
	lines := strings.Split(source, "\n")
	changed := false
	checked := 0
	for i, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			continue
		}
		if isTypedDirectiveLine(trimmed) && !strings.HasPrefix(trimmed, ";") {
			lines[i] = ";" + strings.Repeat(" ", max(0, len(ln)-1))
			changed = true
			break
		}
		checked++
		if !strings.HasPrefix(trimmed, ";") || checked >= 5 {
			break
		}
	}
	if !changed {
		return source
	}
	return strings.Join(lines, "\n")
}

func (a *EditorApp) evalVMSource(source string, budget int) scheme.Expr {
	if a.evalOut != nil {
		a.evalOut.Reset()
	}
	source = stripTypedHeaderForParse(source)
	chunk, err := scheme.CompileSource("<minibuffer>", source, a.env)
	if err != nil {
		return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error()))
	}
	res, err := runVMWithBudget(scheme.NewVM(chunk, a.env), budget)
	printed := ""
	if a.evalOut != nil {
		printed = strings.TrimRight(a.evalOut.String(), "\n")
		a.evalOut.Reset()
	}
	if err != nil {
		return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error()))
	}
	resStr := ""
	if res != nil {
		text, fmtErr := scheme.FormatValue(res)
		if fmtErr != nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(fmtErr.Error()))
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
	return scheme.MakeList(scheme.NewSymbol("ok"), scheme.NewString(out))
}

func findCompilerEnv(env *scheme.Environment) *scheme.Environment {
	return scheme.FindCompilerEnv(env)
}

func (a *EditorApp) typeCheckActiveBuffer() scheme.Expr {
	buf := a.session.ActiveBuffer()
	if buf == nil {
		return scheme.MakeList(scheme.NewSymbol("ok"), scheme.NewString("Void"))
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

func (a *EditorApp) typeCheckSource(file, source string) scheme.Expr {
	source = stripTypedHeaderForParse(source)
	forms, line, col, err := scheme.ParseSequenceWithPos(file, source)
	if err != nil {
		return scheme.MakeList(scheme.NewSymbol("error"), scheme.Integer(line), scheme.Integer(col), scheme.NewString(err.Error()))
	}
	if len(forms) == 0 {
		return scheme.MakeList(scheme.NewSymbol("ok"), scheme.NewString("Void"))
	}
	stdEnv := findCompilerEnv(a.env)
	if stdEnv == nil || !stdEnv.HasCompiler() {
		return scheme.MakeList(scheme.NewSymbol("error"), scheme.Integer(1), scheme.Integer(1), scheme.NewString("type checker unavailable"))
	}
	checkEnv := scheme.NewEnvironment(stdEnv)
	code := forms[0]
	if len(forms) > 1 {
		code = scheme.Cons(scheme.NewSymbol("begin"), scheme.MakeList(forms...))
	}
	result, err := scheme.TypedCheck(stdEnv, code, checkEnv)
	if err != nil {
		line, col, msg := parseDiagnosticLocation(file, err.Error())
		return scheme.MakeList(scheme.NewSymbol("error"), scheme.Integer(line), scheme.Integer(col), scheme.NewString(msg))
	}
	if result == nil {
		return scheme.MakeList(scheme.NewSymbol("ok"), scheme.NewString("Void"))
	}
	text, err := scheme.Render(result, true)
	if err != nil {
		return scheme.MakeList(scheme.NewSymbol("error"), scheme.Integer(1), scheme.Integer(1), scheme.NewString(err.Error()))
	}
	return scheme.MakeList(scheme.NewSymbol("ok"), scheme.NewString(text))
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

func expectString(name string, v scheme.Expr) (string, error) {
	s, ok := v.(*scheme.String)
	if !ok {
		return "", fmt.Errorf("%s expects a string", name)
	}
	return s.Print(), nil
}

func expectInt(name string, v scheme.Expr) (int, error) {
	n, ok := v.(scheme.Number)
	if !ok {
		return 0, fmt.Errorf("%s expects an integer", name)
	}
	val, ok := scheme.AsInt64(n)
	if !ok {
		return 0, fmt.Errorf("%s expects an exact integer", name)
	}
	return int(val), nil
}

func expectFloat(name string, v scheme.Expr) (float64, error) {
	n, ok := v.(scheme.Number)
	if !ok {
		return 0, fmt.Errorf("%s expects a real number", name)
	}
	if iv, ok := scheme.AsInt64(n); ok {
		return float64(iv), nil
	}
	s, err := scheme.FormatValue(n)
	if err != nil {
		return 0, fmt.Errorf("%s expects a real number", name)
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f, nil
	}
	var rat big.Rat
	if _, ok := rat.SetString(s); ok {
		f, _ := rat.Float64()
		return f, nil
	}
	return 0, fmt.Errorf("%s expects a real number, got %s", name, s)
}

func floatToScheme(f float64) scheme.Expr {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return scheme.Integer(0)
	}
	s := strconv.FormatFloat(f, 'g', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	forms, err := scheme.ParseAll("", s)
	if err == nil && len(forms) == 1 {
		return forms[0]
	}
	return scheme.Integer(int(f))
}

func exprToStringList(name string, v scheme.Expr) ([]string, error) {
	var out []string
	cur := v
	for cur != nil && !isNull(cur) {
		p, ok := cur.(*scheme.Pair)
		if !ok {
			return nil, fmt.Errorf("%s expects a proper list of strings", name)
		}
		s, err := expectString(name, p.Car())
		if err != nil {
			return nil, err
		}
		out = append(out, s)
		cur = p.Cdr()
	}
	return out, nil
}

func isNull(v scheme.Expr) bool {
	if v == nil {
		return true
	}
	if s, ok := v.(scheme.Symbol); ok && s.Name() == "null" {
		return true
	}
	_, ok := v.(scheme.Nil)
	return ok
}

func editorExprEqual(a, b scheme.Expr) bool {
	if sa, ok := a.(*scheme.String); ok {
		sb, ok := b.(*scheme.String)
		return ok && sa.Print() == sb.Print()
	}
	if scheme.ConstEqual(a, b) {
		return true
	}
	if _, ok := a.(scheme.Nil); ok {
		_, ok2 := b.(scheme.Nil)
		return ok2
	}
	if pa, ok := a.(*scheme.Pair); ok {
		pb, ok := b.(*scheme.Pair)
		return ok && editorExprEqual(pa.Car(), pb.Car()) && editorExprEqual(pa.Cdr(), pb.Cdr())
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
	okSym := scheme.NewSymbol("ok")

	varPrim := func(name string, f func([]scheme.Expr) (scheme.Expr, error)) {
		_, file, line, _ := runtime.Caller(1)
		env.Define(name, scheme.NewActionAt(name, f, file, line))
	}

	// --- Buffer primitives ---
	scheme.Primitive(env, "editor-buffer-name", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.Name()), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-buffer-path", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.Path()), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-default-directory", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			a.eshellMu.Lock()
			es := a.eshellSessions[b]
			a.eshellMu.Unlock()
			if es != nil && es.Cwd() != "" {
				b.SetDefaultDir(es.Cwd())
				return scheme.NewString(es.Cwd()), nil
			}
			if d := b.DefaultDir(); d != "" {
				return scheme.NewString(d), nil
			}
			if p := b.Path(); p != "" {
				return scheme.NewString(filepath.Dir(p)), nil
			}
		}
		wd, _ := os.Getwd()
		return scheme.NewString(wd), nil
	})
	scheme.Primitive(env, "editor-set-default-directory!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		dir, err := expectString("editor-set-default-directory!", args[0])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			if dir != "" {
				dir = editor.ExpandUserPath(dir)
			}
			b.SetDefaultDir(dir)
		}
		return okSym, nil
	})
	scheme.Primitive(env, "editor-buffer-text", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.Text()), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-buffer-len", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.Len()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-buffer-line-count", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.LineCount()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-buffer-line", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		n, err := expectInt("editor-buffer-line", args[0])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.Line(n)), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-buffer-dirty?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Truth(b.Dirty()), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-read-only?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Truth(b.ReadOnly()), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-set-read-only!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			b.SetReadOnly(scheme.IsTrue(args[0]))
		}
		return okSym, nil
	})
	scheme.Primitive(env, "editor-overwrite-mode?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Truth(b.OverwriteMode()), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-set-overwrite-mode!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			b.SetOverwriteMode(scheme.IsTrue(args[0]))
		}
		return okSym, nil
	})
	varPrim("editor-insert!", func(args []scheme.Expr) (scheme.Expr, error) {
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
	scheme.Primitive(env, "editor-insert-char!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return okSym, nil
		}
		switch v := args[0].(type) {
		case *scheme.String:
			s := v.Print()
			if r, sz := utf8.DecodeRuneInString(s); sz > 0 {
				b.InsertChar(r)
			}
			return okSym, nil
		case scheme.Character:
			b.InsertChar(rune(v))
			return okSym, nil
		default:
			return nil, fmt.Errorf("editor-insert-char! expects a string or char")
		}
	})
	varPrim("editor-delete!", func(args []scheme.Expr) (scheme.Expr, error) {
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
	scheme.Primitive(env, "editor-undo!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Truth(b.Undo()), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-redo!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Truth(b.Redo()), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-begin-undo-group!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			b.BeginUndoGroup()
		}
		return okSym, nil
	})
	scheme.Primitive(env, "editor-end-undo-group!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			b.EndUndoGroup()
		}
		return okSym, nil
	})
	scheme.Primitive(env, "editor-open-file!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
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
				return scheme.NewString(buf.Name()), nil
			}
			return nil, err
		}
		a.fileStamps[buf] = editor.StatFileStamp(buf.Path())
		a.lspNotifyOpen(buf)
		return scheme.NewString(buf.Name()), nil
	})
	varPrim("editor-save-buffer!", func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		switch len(args) {
		case 0:
			if err := a.session.SaveActiveBuffer(); err != nil {
				return nil, err
			}
			a.fileStamps[b] = editor.StatFileStamp(b.Path())
			a.lspNotifySave(b)
			return scheme.Boolean(true), nil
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
			return scheme.Boolean(true), nil
		default:
			return nil, fmt.Errorf("editor-save-buffer! expects 0 or 1 arguments")
		}
	})
	scheme.Primitive(env, "editor-switch-buffer!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		name, err := expectString("editor-switch-buffer!", args[0])
		if err != nil {
			return nil, err
		}
		return scheme.Truth(a.session.SwitchBuffer(name)), nil
	})
	varPrim("editor-kill-buffer!", func(args []scheme.Expr) (scheme.Expr, error) {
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
			return scheme.Boolean(false), nil
		}
		if target := a.session.FindBuffer(name); target != nil {
			a.cleanupBufferState(target)
		}
		return scheme.Truth(a.session.KillBuffer(name)), nil
	})
	scheme.Primitive(env, "editor-next-buffer!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		bufs := a.session.Buffers()
		if len(bufs) == 0 {
			return scheme.NewString(""), nil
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
		return scheme.NewString(bufs[next].Name()), nil
	})
	scheme.Primitive(env, "editor-prev-buffer!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		bufs := a.session.Buffers()
		if len(bufs) == 0 {
			return scheme.NewString(""), nil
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
		return scheme.NewString(bufs[prev].Name()), nil
	})
	scheme.Primitive(env, "editor-list-buffers", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		bufs := a.session.Buffers()
		items := make([]scheme.Expr, len(bufs))
		for i, b := range bufs {
			items[i] = scheme.NewString(b.Name())
		}
		return scheme.MakeList(items...), nil
	})
	scheme.Primitive(env, "editor-open-messages!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.session.OpenMessagesBuffer()
		return okSym, nil
	})
	scheme.Primitive(env, "editor-messages", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		msgs := a.session.Messages()
		items := make([]scheme.Expr, len(msgs))
		for i, m := range msgs {
			items[i] = scheme.NewString(m)
		}
		return scheme.MakeList(items...), nil
	})
	scheme.Primitive(env, "editor-buffer-info", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		bufs := a.session.Buffers()
		items := make([]scheme.Expr, len(bufs))
		for i, b := range bufs {
			items[i] = scheme.MakeList(
				scheme.NewString(b.Name()),
				scheme.Truth(b.Dirty()),
				scheme.Truth(b.ReadOnly()),
				scheme.Integer(b.Len()),
				scheme.NewString(b.Path()),
			)
		}
		return scheme.MakeList(items...), nil
	})
	varPrim("editor-new-buffer!", func(args []scheme.Expr) (scheme.Expr, error) {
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
		return scheme.NewString(buf.Name()), nil
	})

	// --- Point / Mark / Extended Buffer ops ---
	scheme.Primitive(env, "editor-point", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.Point()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-set-point!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		off, err := expectInt("editor-set-point!", args[0])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			b.SetPoint(off)
			if w := a.session.ActiveWindow(); w != nil && w.Buffer == b {
				w.Point = b.Point()
			}
			return scheme.Integer(b.Point()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-point-line-col", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			line, col := b.OffsetToLineCol(b.Point())
			return scheme.MakeList(scheme.Integer(line), scheme.Integer(col)), nil
		}
		return scheme.MakeList(scheme.Integer(0), scheme.Integer(0)), nil
	})
	scheme.Primitive(env, "editor-line-col->offset", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		line, err := expectInt("editor-line-col->offset", args[0])
		if err != nil {
			return nil, err
		}
		col, err := expectInt("editor-line-col->offset", args[1])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.LineColToOffset(line, col)), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-read-at", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		off, err := expectInt("editor-read-at", args[0])
		if err != nil {
			return nil, err
		}
		length, err := expectInt("editor-read-at", args[1])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.ReadAt(off, length)), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-move-char!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		delta, err := expectInt("editor-move-char!", args[0])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.MoveChar(delta)), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-move-line!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		delta, err := expectInt("editor-move-line!", args[0])
		if err != nil {
			return nil, err
		}
		return scheme.Integer(a.session.MoveLine(delta)), nil
	})
	scheme.Primitive(env, "editor-visual-line-start!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(a.session.VisualLineStart()), nil
	})
	scheme.Primitive(env, "editor-visual-line-end!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(a.session.VisualLineEnd()), nil
	})
	scheme.Primitive(env, "editor-line-move-visual?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.LineMoveVisual), nil
	})
	scheme.Primitive(env, "editor-set-line-move-visual!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		a.session.SetLineMoveVisual(scheme.IsTrue(args[0]))
		return okSym, nil
	})
	scheme.Primitive(env, "editor-line-start!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.LineStart()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-line-end!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.LineEnd()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-forward-word!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.ForwardWord()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-backward-word!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.BackwardWord()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-forward-sexp!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Integer(0), nil
		}
		next, err := editor.ForwardSexp(b.Text(), b.Point())
		if err != nil {
			return nil, err
		}
		b.SetPoint(next)
		return scheme.Integer(next), nil
	})
	scheme.Primitive(env, "editor-backward-sexp!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Integer(0), nil
		}
		prev, err := editor.BackwardSexp(b.Text(), b.Point())
		if err != nil {
			return nil, err
		}
		b.SetPoint(prev)
		return scheme.Integer(prev), nil
	})
	scheme.Primitive(env, "editor-kill-word!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.KillWord()), nil
		}
		return scheme.NewString(""), nil
	})
	varPrim("editor-backward-kill-word!", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) > 1 {
			return nil, fmt.Errorf("editor-backward-kill-word! expects 0 or 1 arguments")
		}
		minOff := 0
		if len(args) == 1 {
			var err error
			minOff, err = expectInt("editor-backward-kill-word!", args[0])
			if err != nil {
				return nil, err
			}
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.BackwardKillWordWithin(minOff)), nil
		}
		return scheme.NewString(""), nil
	})
	varPrim("editor-mark-word!", func(args []scheme.Expr) (scheme.Expr, error) {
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
			forceExtend = scheme.IsTrue(args[1])
		}
		if b := a.session.ActiveBuffer(); b != nil {
			s, e := b.MarkWordN(n, forceExtend)
			return scheme.Cons(scheme.Integer(s), scheme.Integer(e)), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-kill-whole-line!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.KillWholeLine()), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-back-to-indentation!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.BackToIndentation()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-buffer-start!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.BufferStart()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-buffer-end!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Integer(b.BufferEnd()), nil
		}
		return scheme.Integer(0), nil
	})
	scheme.Primitive(env, "editor-upcase-range!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		start, err := expectInt("editor-upcase-range!", args[0])
		if err != nil {
			return nil, err
		}
		end, err := expectInt("editor-upcase-range!", args[1])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Truth(b.UpcaseRange(start, end)), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-downcase-range!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		start, err := expectInt("editor-downcase-range!", args[0])
		if err != nil {
			return nil, err
		}
		end, err := expectInt("editor-downcase-range!", args[1])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Truth(b.DowncaseRange(start, end)), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-capitalize-range!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		start, err := expectInt("editor-capitalize-range!", args[0])
		if err != nil {
			return nil, err
		}
		end, err := expectInt("editor-capitalize-range!", args[1])
		if err != nil {
			return nil, err
		}
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Truth(b.CapitalizeRange(start, end)), nil
		}
		return scheme.Boolean(false), nil
	})
	varPrim("editor-count-lines", func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Integer(0), nil
		}
		switch len(args) {
		case 0:
			return scheme.Integer(b.LineCount()), nil
		case 2:
			start, err := expectInt("editor-count-lines", args[0])
			if err != nil {
				return nil, err
			}
			end, err := expectInt("editor-count-lines", args[1])
			if err != nil {
				return nil, err
			}
			return scheme.Integer(b.CountLinesInRange(start, end)), nil
		default:
			return nil, fmt.Errorf("editor-count-lines expects 0 or 2 arguments")
		}
	})
	varPrim("editor-set-mark!", func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Integer(0), nil
		}
		switch len(args) {
		case 0:
			pos := b.Point()
			b.SetMark(pos)
			return scheme.Integer(pos), nil
		case 1:
			pos, err := expectInt("editor-set-mark!", args[0])
			if err != nil {
				return nil, err
			}
			b.SetMark(pos)
			return scheme.Integer(pos), nil
		default:
			return nil, fmt.Errorf("editor-set-mark! expects 0 or 1 arguments")
		}
	})
	scheme.Primitive(env, "editor-clear-mark!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			b.ClearMark()
		}
		return okSym, nil
	})
	scheme.Primitive(env, "editor-mark-active?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.Truth(b.MarkActive()), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-region-bounds", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			start, end, ok := b.Region()
			if ok {
				return scheme.Cons(scheme.Integer(start), scheme.Integer(end)), nil
			}
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-exchange-point-and-mark!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			if mk, ok := b.Mark(); ok {
				pt := b.Point()
				b.SetMark(pt)
				b.SetPoint(mk)
				return scheme.Boolean(true), nil
			}
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-region-text", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.RegionText()), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-kill-line!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.KillLine()), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-delete-forward!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.DeleteForwardChar()), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-delete-backward!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			return scheme.NewString(b.DeleteBackwardChar()), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-kill-ring-push!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		text, err := expectString("editor-kill-ring-push!", args[0])
		if err != nil {
			return nil, err
		}
		a.pushKillRing(text)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-kill-ring-append!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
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
	scheme.Primitive(env, "editor-kill-ring-top", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if len(a.killRing) == 0 {
			return scheme.NewString(""), nil
		}
		return scheme.NewString(a.killRing[len(a.killRing)-1]), nil
	})
	scheme.Primitive(env, "editor-kill-ring-len", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(len(a.killRing)), nil
	})
	scheme.Primitive(env, "editor-kill-ring-ref", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		idx, err := expectInt("editor-kill-ring-ref", args[0])
		if err != nil {
			return nil, err
		}
		n := len(a.killRing)
		if n == 0 {
			return scheme.NewString(""), nil
		}
		idx = ((idx % n) + n) % n
		// Index 0 = most recent (top of stack).
		return scheme.NewString(a.killRing[n-1-idx]), nil
	})

	// --- Multi-window & Viewport ops ---
	scheme.Primitive(env, "editor-split-below!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.SplitWindowBelow() != nil), nil
	})
	scheme.Primitive(env, "editor-split-right!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.SplitWindowRight() != nil), nil
	})
	varPrim("editor-other-window!", func(args []scheme.Expr) (scheme.Expr, error) {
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
			return scheme.NewString(b.Name()), nil
		}
		return scheme.NewString(""), nil
	})
	scheme.Primitive(env, "editor-delete-window!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.DeleteWindow()), nil
	})
	scheme.Primitive(env, "editor-delete-other-windows!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.session.DeleteOtherWindows()
		return okSym, nil
	})
	scheme.Primitive(env, "editor-swap-windows!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.SwapWindows()), nil
	})
	scheme.Primitive(env, "editor-window-count", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(len(a.session.Windows())), nil
	})
	scheme.Primitive(env, "editor-scroll-lines!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		delta, err := expectInt("editor-scroll-lines!", args[0])
		if err != nil {
			return nil, err
		}
		w := a.session.ActiveWindow()
		b := a.session.ActiveBuffer()
		if w == nil || b == nil {
			return scheme.Integer(0), nil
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
		return scheme.Integer(w.ScrollTop), nil
	})
	scheme.Primitive(env, "editor-scroll-pages!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		pages, err := expectInt("editor-scroll-pages!", args[0])
		if err != nil {
			return nil, err
		}
		w := a.session.ActiveWindow()
		b := a.session.ActiveBuffer()
		if w == nil || b == nil {
			return scheme.Integer(0), nil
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
		return scheme.Integer(b.Point()), nil
	})
	varPrim("editor-recenter!", func(args []scheme.Expr) (scheme.Expr, error) {
		pos := "center"
		if len(args) == 1 {
			switch v := args[0].(type) {
			case scheme.Symbol:
				pos = v.Name()
			case *scheme.String:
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
			return scheme.Integer(0), nil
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
		return scheme.Integer(top), nil
	})
	scheme.Primitive(env, "editor-viewport-bounds", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		w := a.session.ActiveWindow()
		b := a.session.ActiveBuffer()
		if w == nil || b == nil {
			return scheme.Cons(scheme.Integer(0), scheme.Integer(0)), nil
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
		return scheme.Cons(scheme.Integer(top), scheme.Integer(bottom)), nil
	})

	// --- Display, Pager & Clipboard primitives ---
	scheme.Primitive(env, "editor-pager-mode?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.PagerMode), nil
	})
	scheme.Primitive(env, "editor-set-pager-mode!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		a.session.SetPagerMode(scheme.IsTrue(args[0]))
		return okSym, nil
	})
	scheme.Primitive(env, "editor-show-modeline?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.ShowModeLine), nil
	})
	scheme.Primitive(env, "editor-set-show-modeline!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		a.session.SetShowModeLine(scheme.IsTrue(args[0]))
		return okSym, nil
	})
	scheme.Primitive(env, "editor-show-linum?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.ShowLineNumbers), nil
	})
	scheme.Primitive(env, "editor-set-show-linum!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		a.session.SetShowLineNumbers(scheme.IsTrue(args[0]))
		return okSym, nil
	})
	scheme.Primitive(env, "editor-truncate-lines?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.TruncateLines), nil
	})
	scheme.Primitive(env, "editor-set-truncate-lines!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		a.session.SetTruncateLines(scheme.IsTrue(args[0]))
		return okSym, nil
	})
	scheme.Primitive(env, "editor-word-wrap?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.WordWrap), nil
	})
	scheme.Primitive(env, "editor-set-word-wrap!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		a.session.SetWordWrap(scheme.IsTrue(args[0]))
		return okSym, nil
	})
	scheme.Primitive(env, "editor-tab-width", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(a.session.TabWidth), nil
	})
	scheme.Primitive(env, "editor-set-tab-width!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		tw, err := expectInt("editor-set-tab-width!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.SetTabWidth(tw)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-font-size", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(a.session.FontSize), nil
	})
	scheme.Primitive(env, "editor-set-font-size!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		pt, err := expectInt("editor-set-font-size!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.SetFontSize(pt)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-cursor-trail-ms", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(a.session.CursorTrailMs), nil
	})
	scheme.Primitive(env, "editor-set-cursor-trail-ms!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		ms, err := expectInt("editor-set-cursor-trail-ms!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.SetCursorTrailMs(ms)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-cursor-trail-threshold", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(a.session.CursorTrailThreshold), nil
	})
	scheme.Primitive(env, "editor-set-cursor-trail-threshold!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		cells, err := expectInt("editor-set-cursor-trail-threshold!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.SetCursorTrailThreshold(cells)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-set-clipboard!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		text, err := expectString("editor-set-clipboard!", args[0])
		if err != nil {
			return nil, err
		}
		a.copyToClipboard(text)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-last-clipboard", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.NewString(a.lastClipboard), nil
	})
	scheme.Primitive(env, "editor-sync-clipboard!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.NewString(a.syncClipboardFromSystem()), nil
	})
	scheme.Primitive(env, "editor-get-clipboard", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if text, ok := a.readSystemClipboard(); ok {
			return scheme.NewString(text), nil
		}
		return scheme.NewString(a.lastClipboard), nil
	})

	// --- Search, Replace, Occur & Flash primitives ---
	scheme.Primitive(env, "editor-search-forward", 6, func(args []scheme.Expr) (scheme.Expr, error) {
		query, err := expectString("editor-search-forward", args[0])
		if err != nil {
			return nil, err
		}
		from, err := expectInt("editor-search-forward", args[1])
		if err != nil {
			return nil, err
		}
		opts := editor.SearchOptions{
			CaseFold:  scheme.IsTrue(args[2]),
			Regexp:    scheme.IsTrue(args[3]),
			WholeWord: scheme.IsTrue(args[4]),
		}
		wrap := scheme.IsTrue(args[5])
		buf := a.session.ActiveBuffer()
		if buf == nil || query == "" {
			return scheme.Boolean(false), nil
		}
		if wrap {
			m, ok, wrapped, err := editor.SearchForwardWrap(buf, query, from, opts)
			if err != nil || !ok {
				return scheme.Boolean(false), nil
			}
			return scheme.MakeList(scheme.Integer(m.Start), scheme.Integer(m.End), scheme.Integer(m.Line), scheme.Integer(m.Col), scheme.Truth(wrapped)), nil
		}
		m, ok, err := editor.SearchForward(buf, query, from, opts)
		if err != nil || !ok {
			return scheme.Boolean(false), nil
		}
		return scheme.MakeList(scheme.Integer(m.Start), scheme.Integer(m.End), scheme.Integer(m.Line), scheme.Integer(m.Col), scheme.Boolean(false)), nil
	})
	scheme.Primitive(env, "editor-search-backward", 6, func(args []scheme.Expr) (scheme.Expr, error) {
		query, err := expectString("editor-search-backward", args[0])
		if err != nil {
			return nil, err
		}
		from, err := expectInt("editor-search-backward", args[1])
		if err != nil {
			return nil, err
		}
		opts := editor.SearchOptions{
			CaseFold:  scheme.IsTrue(args[2]),
			Regexp:    scheme.IsTrue(args[3]),
			WholeWord: scheme.IsTrue(args[4]),
		}
		wrap := scheme.IsTrue(args[5])
		buf := a.session.ActiveBuffer()
		if buf == nil || query == "" {
			return scheme.Boolean(false), nil
		}
		if wrap {
			m, ok, wrapped, err := editor.SearchBackwardWrap(buf, query, from, opts)
			if err != nil || !ok {
				return scheme.Boolean(false), nil
			}
			return scheme.MakeList(scheme.Integer(m.Start), scheme.Integer(m.End), scheme.Integer(m.Line), scheme.Integer(m.Col), scheme.Truth(wrapped)), nil
		}
		m, ok, err := editor.SearchBackward(buf, query, from, opts)
		if err != nil || !ok {
			return scheme.Boolean(false), nil
		}
		return scheme.MakeList(scheme.Integer(m.Start), scheme.Integer(m.End), scheme.Integer(m.Line), scheme.Integer(m.Col), scheme.Boolean(false)), nil
	})
	scheme.Primitive(env, "editor-search-highlight!", 7, func(args []scheme.Expr) (scheme.Expr, error) {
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
			CaseFold:  scheme.IsTrue(args[3]),
			Regexp:    scheme.IsTrue(args[4]),
			WholeWord: scheme.IsTrue(args[5]),
		}
		flash := scheme.IsTrue(args[6])

		buf := a.session.ActiveBuffer()
		w := a.session.ActiveWindow()
		if buf == nil || w == nil || query == "" {
			a.session.SetSearchSpans(nil)
			a.session.SetOverlays(nil)
			return scheme.Nil{}, nil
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
			return scheme.Nil{}, nil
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
			return scheme.Nil{}, nil
		}

		flashLabels := editor.ComputeFlashLabelsFrom(buf, visibleMatches, buf.Point())
		overlays := make([]editor.OverlayCell, 0, len(flashLabels))
		pairs := make([]scheme.Expr, 0, len(flashLabels))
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
			pairs = append(pairs, scheme.Cons(
				scheme.NewString(string(fl.Label)),
				scheme.Integer(fl.Match.Start),
			))
		}
		a.session.SetOverlays(overlays)
		return scheme.MakeList(pairs...), nil
	})
	scheme.Primitive(env, "editor-search-clear-overlays!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.session.SetSearchSpans(nil)
		a.session.SetOverlays(nil)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-count-matches", 4, func(args []scheme.Expr) (scheme.Expr, error) {
		query, err := expectString("editor-count-matches", args[0])
		if err != nil {
			return nil, err
		}
		opts := editor.SearchOptions{
			CaseFold:  scheme.IsTrue(args[1]),
			Regexp:    scheme.IsTrue(args[2]),
			WholeWord: scheme.IsTrue(args[3]),
		}
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return scheme.Integer(0), nil
		}
		count, err := editor.CountMatches(buf, query, opts)
		if err != nil {
			return nil, err
		}
		return scheme.Integer(count), nil
	})
	scheme.Primitive(env, "editor-replace-range!", 3, func(args []scheme.Expr) (scheme.Expr, error) {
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
			return scheme.Integer(0), nil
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
		return scheme.Integer(newPt), nil
	})
	scheme.Primitive(env, "editor-replace-all!", 6, func(args []scheme.Expr) (scheme.Expr, error) {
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
			CaseFold:  scheme.IsTrue(args[3]),
			Regexp:    scheme.IsTrue(args[4]),
			WholeWord: scheme.IsTrue(args[5]),
		}
		buf := a.session.ActiveBuffer()
		if buf == nil || buf.ReadOnly() {
			return scheme.Integer(0), nil
		}
		count, err := editor.ReplaceAll(buf, query, repl, from, opts)
		if err != nil {
			return nil, err
		}
		return scheme.Integer(count), nil
	})
	scheme.Primitive(env, "editor-occur-lines", 4, func(args []scheme.Expr) (scheme.Expr, error) {
		query, err := expectString("editor-occur-lines", args[0])
		if err != nil {
			return nil, err
		}
		opts := editor.SearchOptions{
			CaseFold:  scheme.IsTrue(args[1]),
			Regexp:    scheme.IsTrue(args[2]),
			WholeWord: scheme.IsTrue(args[3]),
		}
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return scheme.Nil{}, nil
		}
		entries, err := editor.OccurLines(buf, query, opts)
		if err != nil {
			return nil, err
		}
		items := make([]scheme.Expr, len(entries))
		for i, e := range entries {
			items[i] = scheme.MakeList(scheme.Integer(e.Line), scheme.NewString(e.Text))
		}
		return scheme.MakeList(items...), nil
	})
	scheme.Primitive(env, "editor-delete-matching-lines!", 5, func(args []scheme.Expr) (scheme.Expr, error) {
		query, err := expectString("editor-delete-matching-lines!", args[0])
		if err != nil {
			return nil, err
		}
		keepMatching := scheme.IsTrue(args[1])
		opts := editor.SearchOptions{
			CaseFold:  scheme.IsTrue(args[2]),
			Regexp:    scheme.IsTrue(args[3]),
			WholeWord: scheme.IsTrue(args[4]),
		}
		buf := a.session.ActiveBuffer()
		if buf == nil || buf.ReadOnly() {
			return scheme.Integer(0), nil
		}
		count, err := editor.DeleteLinesMatching(buf, query, keepMatching, opts)
		if err != nil {
			return nil, err
		}
		return scheme.Integer(count), nil
	})

	// --- UI / Minibuffer & Ido / Filesystem primitives ---
	scheme.Primitive(env, "editor-message!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		msg, err := expectString("editor-message!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.SetMessage(msg)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-status!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		text, err := expectString("editor-status!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.SetStatusText(text)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-mode-name!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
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
	scheme.Primitive(env, "editor-viewport-height", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(a.activeViewportHeight()), nil
	})
	scheme.Primitive(env, "editor-quit!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.session.Quit()
		return okSym, nil
	})
	scheme.Primitive(env, "editor-zoom!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		delta, err := expectInt("editor-zoom!", args[0])
		if err != nil {
			return nil, err
		}
		if a.session.OnZoom == nil {
			return scheme.Boolean(false), nil
		}
		if delta == 0 {
			a.session.OnZoom(0, true)
		} else {
			a.session.OnZoom(delta, false)
		}
		return scheme.Boolean(true), nil
	})
	varPrim("editor-minibuffer-start!", func(args []scheme.Expr) (scheme.Expr, error) {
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
	scheme.Primitive(env, "editor-minibuffer-cancel!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.session.CancelMinibuffer()
		return okSym, nil
	})
	scheme.Primitive(env, "editor-minibuffer-active?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.Minibuffer().Active), nil
	})
	scheme.Primitive(env, "editor-minibuffer-text", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.NewString(a.session.Minibuffer().Input), nil
	})
	varPrim("editor-minibuffer-set-text!", func(args []scheme.Expr) (scheme.Expr, error) {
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
	scheme.Primitive(env, "editor-minibuffer-cursor", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		mb := a.session.Minibuffer()
		return scheme.Integer(byteOffsetToRuneOffset(mb.Input, mb.Cursor)), nil
	})
	scheme.Primitive(env, "editor-minibuffer-set-cursor!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		runeOff, err := expectInt("editor-minibuffer-set-cursor!", args[0])
		if err != nil {
			return nil, err
		}
		mb := a.session.Minibuffer()
		mb.Cursor = runeOffsetToByteOffset(mb.Input, runeOff)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-minibuffer-prompt", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.NewString(a.session.Minibuffer().Prompt), nil
	})
	scheme.Primitive(env, "editor-minibuffer-set-prompt!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		prompt, err := expectString("editor-minibuffer-set-prompt!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.Minibuffer().Prompt = prompt
		return okSym, nil
	})
	varPrim("editor-minibuffer-set-ido!", func(args []scheme.Expr) (scheme.Expr, error) {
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
		exact := scheme.IsTrue(args[2])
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
	scheme.Primitive(env, "editor-list-dir", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		dir, err := expectString("editor-list-dir", args[0])
		if err != nil {
			return nil, err
		}
		entries, err := editor.ListDir(dir)
		if err != nil {
			return scheme.Nil{}, nil
		}
		items := make([]scheme.Expr, len(entries))
		for i, e := range entries {
			items[i] = scheme.NewString(e.Name)
		}
		return scheme.MakeList(items...), nil
	})
	scheme.Primitive(env, "editor-expand-path", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		p, err := expectString("editor-expand-path", args[0])
		if err != nil {
			return nil, err
		}
		return scheme.NewString(editor.ExpandUserPath(p)), nil
	})
	scheme.Primitive(env, "editor-cwd", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		wd, err := os.Getwd()
		if err != nil {
			return scheme.NewString("."), nil
		}
		return scheme.NewString(wd), nil
	})
	scheme.Primitive(env, "editor-path-dir", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		p, err := expectString("editor-path-dir", args[0])
		if err != nil {
			return nil, err
		}
		return scheme.NewString(filepath.Dir(p)), nil
	})
	scheme.Primitive(env, "editor-path-base", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		p, err := expectString("editor-path-base", args[0])
		if err != nil {
			return nil, err
		}
		return scheme.NewString(filepath.Base(p)), nil
	})
	scheme.Primitive(env, "editor-path-is-dir?", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		p, err := expectString("editor-path-is-dir?", args[0])
		if err != nil {
			return nil, err
		}
		fi, err := os.Stat(editor.ExpandUserPath(p))
		return scheme.Truth(err == nil && fi.IsDir()), nil
	})
	varPrim("editor-load-init-file!", func(args []scheme.Expr) (scheme.Expr, error) {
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
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		return scheme.MakeList(scheme.NewSymbol("ok"), scheme.NewString(resolved)), nil
	})

	// --- Fast scheme.VM Eval & Live Typed Scheme Diagnostics ---
	scheme.Primitive(env, "editor-scheme-typed-header?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		n := b.Len()
		if n > 512 {
			n = 512
		}
		return scheme.Truth(hasTypedHeader(b.ReadAt(0, n))), nil
	})
	varPrim("editor-eval-vm", func(args []scheme.Expr) (scheme.Expr, error) {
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
	scheme.Primitive(env, "editor-type-check-buffer", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return a.typeCheckActiveBuffer(), nil
	})
	scheme.Primitive(env, "editor-extract-last-sexp", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil {
			if sexp, ok := extractLastSexp(b); ok {
				return scheme.NewString(sexp), nil
			}
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "ed-assoc", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		key := args[0]
		cur := args[1]
		for {
			p, ok := cur.(*scheme.Pair)
			if !ok {
				return scheme.Boolean(false), nil
			}
			entry, ok := p.Car().(*scheme.Pair)
			if !ok {
				cur = p.Cdr()
				continue
			}
			if editorExprEqual(entry.Car(), key) {
				return entry, nil
			}
			cur = p.Cdr()
		}
	})
	scheme.Primitive(env, "ed-reverse", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		var acc scheme.Expr = scheme.Nil{}
		cur := args[0]
		for {
			p, ok := cur.(*scheme.Pair)
			if !ok {
				if _, isNil := cur.(scheme.Nil); isNil {
					return acc, nil
				}
				return nil, fmt.Errorf("ed-reverse expects a proper list")
			}
			acc = scheme.Cons(p.Car(), acc)
			cur = p.Cdr()
		}
	})

	// --- Styling, Multi-Language Syntax Highlighting & Show-Paren ---
	varPrim("editor-detect-mode", func(args []scheme.Expr) (scheme.Expr, error) {
		switch len(args) {
		case 0:
			return scheme.NewString(a.detectBufferMode(a.session.ActiveBuffer())), nil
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
			return scheme.NewString(editor.DetectMode(name, path, firstLine)), nil
		default:
			return nil, fmt.Errorf("editor-detect-mode expects 0 or 3 arguments")
		}
	})
	scheme.Primitive(env, "editor-set-syntax-mode!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		var mode string
		switch v := args[0].(type) {
		case *scheme.String:
			mode = v.Print()
		case scheme.Symbol:
			mode = v.Name()
		default:
			return nil, fmt.Errorf("editor-set-syntax-mode! expects a string or symbol")
		}
		if b := a.session.ActiveBuffer(); b != nil {
			a.setBufferSyntaxMode(b, mode)
		}
		a.refreshParenHighlights()
		return okSym, nil
	})
	scheme.Primitive(env, "editor-set-style!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		var role string
		switch v := args[0].(type) {
		case *scheme.String:
			role = v.Print()
		case scheme.Symbol:
			role = v.Name()
		default:
			return nil, fmt.Errorf("editor-set-style! expects a string or symbol role")
		}
		hex, err := expectString("editor-set-style!", args[1])
		if err != nil {
			return nil, err
		}
		if err := a.styles.SetColor(role, hex); err != nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		a.session.Screen().Invalidate()
		a.refreshParenHighlights()
		return scheme.MakeList(okSym, scheme.NewString(role), scheme.NewString(hex)), nil
	})
	scheme.Primitive(env, "editor-register-highlighter!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		mode, ok := schemeHighlightStringOrSymbol(args[0])
		if !ok {
			return nil, fmt.Errorf("editor-register-highlighter! expects a string or symbol mode")
		}
		if a.customHighlighters == nil {
			a.customHighlighters = make(map[string]scheme.Expr)
		}
		if b, isBool := args[1].(scheme.Boolean); isBool && !bool(b) {
			delete(a.customHighlighters, mode)
		} else {
			if err := validateSchemeCallable("editor-register-highlighter!", args[1]); err != nil {
				return nil, err
			}
			a.customHighlighters[mode] = args[1]
		}
		a.highlightGen++
		a.session.Screen().Invalidate()
		return okSym, nil
	})
	scheme.Primitive(env, "editor-refresh-paren!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.refreshParenHighlights()
		return okSym, nil
	})
	scheme.Primitive(env, "editor-drain-events!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Integer(a.session.DrainEvents()), nil
	})

	// --- Compile / Grep / Shell / Diff primitives ---
	varPrim("editor-compile-start!", func(args []scheme.Expr) (scheme.Expr, error) {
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
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		return okSym, nil
	})
	scheme.Primitive(env, "editor-compile-kill!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.compileMu.Lock()
		p := a.compileProc
		a.compileMu.Unlock()
		if p != nil && p.Running() {
			p.Kill()
			return scheme.Boolean(true), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-compile-running?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.compileMu.Lock()
		p := a.compileProc
		a.compileMu.Unlock()
		return scheme.Truth(p != nil && p.Running()), nil
	})
	scheme.Primitive(env, "editor-compile-last-cmd", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.compileMu.Lock()
		cmd := a.lastCompileCmd
		a.compileMu.Unlock()
		return scheme.NewString(cmd), nil
	})
	varPrim("editor-compile-wait!", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) > 1 {
			return nil, fmt.Errorf("editor-compile-wait! expects 0 or 1 arguments")
		}
		a.compileMu.Lock()
		p := a.compileProc
		a.compileMu.Unlock()
		if p == nil {
			a.session.DrainEvents()
			return scheme.Boolean(false), nil
		}
		exitCode, _ := p.Wait()
		a.session.DrainEvents()
		return scheme.Integer(exitCode), nil
	})
	varPrim("editor-grep-start!", func(args []scheme.Expr) (scheme.Expr, error) {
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
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		return okSym, nil
	})
	varPrim("editor-parse-errors", func(args []scheme.Expr) (scheme.Expr, error) {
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
			return scheme.Nil{}, nil
		}
		locs := editor.ParseErrorLocations(buf, dir)
		items := make([]scheme.Expr, len(locs))
		for i, loc := range locs {
			items[i] = scheme.MakeList(
				scheme.Integer(loc.CompileLine),
				scheme.NewString(loc.File),
				scheme.Integer(loc.Line),
				scheme.Integer(loc.Col),
				scheme.NewString(loc.Message),
			)
		}
		return scheme.MakeList(items...), nil
	})
	scheme.Primitive(env, "editor-error-at-line", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		line, err := expectInt("editor-error-at-line", args[0])
		if err != nil {
			return nil, err
		}
		buf, dir := a.resolveErrorBuffer("")
		if buf == nil {
			return scheme.Boolean(false), nil
		}
		locs := editor.ParseErrorLocations(buf, dir)
		loc, idx, ok := editor.ErrorAtLine(locs, line)
		if !ok {
			return scheme.Boolean(false), nil
		}
		a.compileMu.Lock()
		a.compileErrIdx = idx
		a.compileMu.Unlock()
		return scheme.MakeList(
			scheme.NewString(loc.File),
			scheme.Integer(loc.Line),
			scheme.Integer(loc.Col),
			scheme.NewString(loc.Message),
			scheme.Integer(idx),
		), nil
	})
	scheme.Primitive(env, "editor-next-error!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf, dir := a.resolveErrorBuffer("")
		if buf == nil {
			return scheme.Boolean(false), nil
		}
		locs := editor.ParseErrorLocations(buf, dir)
		a.compileMu.Lock()
		curIdx := a.compileErrIdx
		a.compileMu.Unlock()
		loc, idx, ok := editor.NextError(locs, curIdx)
		if !ok {
			return scheme.Boolean(false), nil
		}
		a.compileMu.Lock()
		a.compileErrIdx = idx
		a.compileMu.Unlock()
		return scheme.MakeList(
			scheme.NewString(loc.File),
			scheme.Integer(loc.Line),
			scheme.Integer(loc.Col),
			scheme.NewString(loc.Message),
			scheme.Integer(idx),
		), nil
	})
	scheme.Primitive(env, "editor-prev-error!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf, dir := a.resolveErrorBuffer("")
		if buf == nil {
			return scheme.Boolean(false), nil
		}
		locs := editor.ParseErrorLocations(buf, dir)
		a.compileMu.Lock()
		curIdx := a.compileErrIdx
		a.compileMu.Unlock()
		loc, idx, ok := editor.PrevError(locs, curIdx)
		if !ok {
			return scheme.Boolean(false), nil
		}
		a.compileMu.Lock()
		a.compileErrIdx = idx
		a.compileMu.Unlock()
		return scheme.MakeList(
			scheme.NewString(loc.File),
			scheme.Integer(loc.Line),
			scheme.Integer(loc.Col),
			scheme.NewString(loc.Message),
			scheme.Integer(idx),
		), nil
	})
	varPrim("editor-shell-command", func(args []scheme.Expr) (scheme.Expr, error) {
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
		var errVal scheme.Expr = scheme.Boolean(false)
		if runErr != nil {
			errVal = scheme.NewString(runErr.Error())
		}
		return scheme.MakeList(scheme.Integer(exitCode), scheme.NewString(out), errVal), nil
	})
	scheme.Primitive(env, "editor-diff-buffer-with-file", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString("No active buffer")), nil
		}
		path := buf.Path()
		if path == "" {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString("Buffer is not visiting a file")), nil
		}
		diskData, err := os.ReadFile(path)
		if err != nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		diff := editor.UnifiedDiff(path+" (disk)", string(diskData), buf.Name()+" (buffer)", buf.Text(), 3)
		return scheme.MakeList(okSym, scheme.NewString(diff)), nil
	})

	// --- Eshell primitives ---
	varPrim("eshell-init!", func(args []scheme.Expr) (scheme.Expr, error) {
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
			return scheme.NewString(""), nil
		}
		es := a.getOrCreateEshell(buf, dir)
		return scheme.NewString(es.Cwd()), nil
	})
	scheme.Primitive(env, "eshell-cwd", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return scheme.NewString(""), nil
		}
		return scheme.NewString(es.Cwd()), nil
	})
	scheme.Primitive(env, "eshell-prompt", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return scheme.NewString("$ "), nil
		}
		return scheme.NewString(es.Prompt()), nil
	})
	scheme.Primitive(env, "eshell-cwd", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return scheme.NewString(""), nil
		}
		a.eshellMu.Lock()
		es := a.eshellSessions[buf]
		a.eshellMu.Unlock()
		if es == nil {
			return scheme.NewString(""), nil
		}
		return scheme.NewString(es.Cwd()), nil
	})
	scheme.Primitive(env, "eshell-prompt-offset", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return scheme.Integer(0), nil
		}
		return scheme.Integer(es.PromptOffset()), nil
	})
	scheme.Primitive(env, "eshell-set-prompt-offset!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		off, err := expectInt("eshell-set-prompt-offset!", args[0])
		if err != nil {
			return nil, err
		}
		if es := a.getOrCreateEshell(a.session.ActiveBuffer(), ""); es != nil {
			es.SetPromptOffset(off)
		}
		return okSym, nil
	})
	scheme.Primitive(env, "eshell-add-history!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		cmd, err := expectString("eshell-add-history!", args[0])
		if err != nil {
			return nil, err
		}
		if es := a.getOrCreateEshell(a.session.ActiveBuffer(), ""); es != nil {
			es.AddHistory(cmd)
		}
		return okSym, nil
	})
	scheme.Primitive(env, "eshell-history-prev", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		cur, err := expectString("eshell-history-prev", args[0])
		if err != nil {
			return nil, err
		}
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return scheme.Boolean(false), nil
		}
		if val, ok := es.HistoryPrev(cur); ok {
			return scheme.NewString(val), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "eshell-history-next", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return scheme.Boolean(false), nil
		}
		if val, ok := es.HistoryNext(); ok {
			return scheme.NewString(val), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "eshell-reset-history!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if es := a.getOrCreateEshell(a.session.ActiveBuffer(), ""); es != nil {
			es.ResetHistoryCursor()
		}
		return okSym, nil
	})
	scheme.Primitive(env, "eshell-history", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return scheme.Nil{}, nil
		}
		hist := es.HistoryNewestFirst()
		items := make([]scheme.Expr, len(hist))
		for i, h := range hist {
			items[i] = scheme.NewString(h)
		}
		return scheme.MakeList(items...), nil
	})
	scheme.Primitive(env, "eshell-run-builtin", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		cmd, err := expectString("eshell-run-builtin", args[0])
		if err != nil {
			return nil, err
		}
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return scheme.MakeList(scheme.Boolean(false), scheme.NewString(""), scheme.Boolean(false), scheme.Boolean(false), scheme.Boolean(false)), nil
		}
		handled, out, clearBuf, quitBuf, runErr := es.RunBuiltin(cmd)
		var errVal scheme.Expr = scheme.Boolean(false)
		if runErr != nil {
			errVal = scheme.NewString(runErr.Error())
		}
		return scheme.MakeList(scheme.Truth(handled), scheme.NewString(out), scheme.Truth(clearBuf), scheme.Truth(quitBuf), errVal), nil
	})
	varPrim("eshell-append-ansi!", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("eshell-append-ansi! expects 1 or 2 arguments")
		}
		text, err := expectString("eshell-append-ansi!", args[0])
		if err != nil {
			return nil, err
		}
		sgr := ""
		if len(args) == 2 {
			sgr, err = expectString("eshell-append-ansi!", args[1])
			if err != nil {
				return nil, err
			}
		}
		buf := a.session.ActiveBuffer()
		if buf == nil || len(text) == 0 {
			return okSym, nil
		}
		payload := text
		if sgr != "" {
			lines := strings.SplitAfter(text, "\n")
			var b strings.Builder
			for _, ln := range lines {
				if ln == "" {
					continue
				}
				hasLF := strings.HasSuffix(ln, "\n")
				body := strings.TrimSuffix(ln, "\n")
				if body != "" {
					b.WriteString("\x1b[")
					b.WriteString(sgr)
					b.WriteByte('m')
					b.WriteString(body)
					b.WriteString("\x1b[0m")
				}
				if hasLF {
					b.WriteByte('\n')
				}
			}
			payload = b.String()
		}
		editor.AppendANSIOutput(buf, []byte(payload))
		buf.SetPoint(buf.Len())
		if w := a.session.ActiveWindow(); w != nil && w.Buffer == buf {
			w.Point = buf.Point()
		}
		return okSym, nil
	})
	scheme.Primitive(env, "eshell-run-async!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		cmd, err := expectString("eshell-run-async!", args[0])
		if err != nil {
			return nil, err
		}
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString("No active buffer")), nil
		}
		es := a.getOrCreateEshell(buf, "")
		a.eshellMu.Lock()
		a.eshellNextID++
		procID := a.eshellNextID
		a.eshellMu.Unlock()

		cols, rows := 120, 40
		if w := a.session.ActiveWindow(); w != nil && w.Width > 0 && w.Height > 0 {
			cols = w.Width
			rows = w.Height
		} else {
			fw, fh := a.session.Screen().Size()
			if fw > 0 {
				cols = fw
			}
			if fh > 0 {
				rows = fh
			}
		}

		ansiParser := editor.NewANSIStreamParser()
		proc, err := editor.StartEshellProcessWithSize(procID, cols, rows, es.Cwd(), cmd, func(ev editor.ProcessEvent) {
			a.session.PostEvent(func() {
				if len(ev.Chunk) > 0 {
					editor.AppendANSIStreamOutput(buf, ansiParser, ev.Chunk)
					buf.SetPoint(buf.Len())
					if w := a.session.ActiveWindow(); w != nil && w.Buffer == buf {
						w.Point = buf.Point()
					}
				}
				if ev.Done {
					editor.FlushANSIStreamOutput(buf, ansiParser)
					if buf.Len() > 0 && buf.ReadAt(buf.Len()-1, 1) != "\n" {
						editor.AppendANSIOutput(buf, []byte("\n"))
					}
					if ev.Err != nil && ev.ExitCode != 0 {
						low := strings.ToLower(ev.Err.Error())
						if strings.Contains(low, "killed") || strings.Contains(low, "signal") || strings.Contains(low, "interrupt") {
							editor.AppendANSIOutput(buf, []byte("\x1b[1;33m[interrupted]\x1b[0m\n"))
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
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		es.SetActiveProcess(proc)
		return scheme.Boolean(true), nil
	})
	scheme.Primitive(env, "eshell-interrupt!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return scheme.Boolean(false), nil
		}
		return scheme.Truth(es.Interrupt()), nil
	})
	scheme.Primitive(env, "eshell-running?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return scheme.Boolean(false), nil
		}
		p := es.ActiveProcess()
		return scheme.Truth(p != nil && p.Running()), nil
	})
	scheme.Primitive(env, "eshell-complete", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		input, err := expectString("eshell-complete", args[0])
		if err != nil {
			return nil, err
		}
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			return scheme.MakeList(scheme.NewString(""), scheme.Nil{}), nil
		}
		prefix, cands := es.CompleteToken(input)
		items := make([]scheme.Expr, len(cands))
		for i, c := range cands {
			items[i] = scheme.NewString(c)
		}
		return scheme.MakeList(scheme.NewString(prefix), scheme.MakeList(items...)), nil
	})
	varPrim("eshell-wait!", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) > 1 {
			return nil, fmt.Errorf("eshell-wait! expects 0 or 1 arguments")
		}
		es := a.getOrCreateEshell(a.session.ActiveBuffer(), "")
		if es == nil {
			a.session.DrainEvents()
			return scheme.Boolean(false), nil
		}
		p := es.ActiveProcess()
		if p == nil {
			a.session.DrainEvents()
			return scheme.Boolean(false), nil
		}
		p.Wait()
		a.session.DrainEvents()
		return scheme.Boolean(true), nil
	})

	// --- Dired primitives ---
	varPrim("editor-dired-read", func(args []scheme.Expr) (scheme.Expr, error) {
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
				pair, ok := cur.(*scheme.Pair)
				if !ok {
					break
				}
				if entry, ok := pair.Car().(*scheme.Pair); ok {
					k, err1 := expectString("editor-dired-read", entry.Car())
					v, err2 := expectString("editor-dired-read", entry.Cdr())
					if err1 == nil && err2 == nil && len(v) > 0 {
						marks[k] = rune(v[0])
					}
				}
				cur = pair.Cdr()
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
		linePairs := make([]scheme.Expr, len(lineKeys))
		for i, ln := range lineKeys {
			linePairs[i] = scheme.Cons(scheme.Integer(ln), scheme.Integer(lineToEntry[ln]))
		}

		entryPairs := make([]scheme.Expr, len(entries))
		for i, e := range entries {
			entryPairs[i] = scheme.Cons(
				scheme.Integer(i),
				scheme.MakeList(scheme.NewString(e.Name), scheme.NewString(e.Path), scheme.Truth(e.IsDir)),
			)
		}
		return scheme.MakeList(
			scheme.NewString(absDir),
			scheme.NewString(text),
			scheme.MakeList(linePairs...),
			scheme.MakeList(entryPairs...),
		), nil
	})
	scheme.Primitive(env, "editor-dired-delete!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		p, err := expectString("editor-dired-delete!", args[0])
		if err != nil {
			return nil, err
		}
		if err := editor.DiredDelete(p); err != nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		return scheme.MakeList(okSym), nil
	})
	scheme.Primitive(env, "editor-dired-copy!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		src, err := expectString("editor-dired-copy!", args[0])
		if err != nil {
			return nil, err
		}
		dst, err := expectString("editor-dired-copy!", args[1])
		if err != nil {
			return nil, err
		}
		if err := editor.DiredCopy(src, dst); err != nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		return scheme.MakeList(okSym), nil
	})
	scheme.Primitive(env, "editor-dired-rename!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		src, err := expectString("editor-dired-rename!", args[0])
		if err != nil {
			return nil, err
		}
		dst, err := expectString("editor-dired-rename!", args[1])
		if err != nil {
			return nil, err
		}
		if err := editor.DiredRename(src, dst); err != nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		return scheme.MakeList(okSym), nil
	})
	scheme.Primitive(env, "editor-dired-mkdir!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		p, err := expectString("editor-dired-mkdir!", args[0])
		if err != nil {
			return nil, err
		}
		if err := editor.DiredMkdir(p); err != nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		return scheme.MakeList(okSym), nil
	})

	// --- Org / Auto-scheme.Pair / Auto-Indent / File / Window / Popup primitives ---
	scheme.Primitive(env, "editor-org-next-heading", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		curLine := b.OffsetToLine(b.Point())
		if next, ok := editor.OrgNextHeading(b, curLine); ok {
			return scheme.Integer(next), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-org-prev-heading", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		curLine := b.OffsetToLine(b.Point())
		if prev, ok := editor.OrgPrevHeading(b, curLine); ok {
			return scheme.Integer(prev), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-org-cycle-todo!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		curLine := b.OffsetToLine(b.Point())
		if state, ok := editor.OrgCycleTodo(b, curLine); ok {
			return scheme.NewString(state), nil
		}
		return scheme.Boolean(false), nil
	})
	scheme.Primitive(env, "editor-org-promote!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		return scheme.Truth(editor.OrgPromoteHeading(b, b.OffsetToLine(b.Point()))), nil
	})
	scheme.Primitive(env, "editor-org-demote!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		return scheme.Truth(editor.OrgDemoteHeading(b, b.OffsetToLine(b.Point()))), nil
	})
	scheme.Primitive(env, "editor-org-insert-heading!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Integer(0), nil
		}
		pt := editor.OrgInsertHeading(b, b.OffsetToLine(b.Point()))
		b.SetPoint(pt)
		if w := a.session.ActiveWindow(); w != nil && w.Buffer == b {
			w.Point = pt
		}
		return scheme.Integer(pt), nil
	})
	extractAutoPairRune := func(prim string, arg scheme.Expr) (rune, bool, error) {
		switch v := arg.(type) {
		case *scheme.String:
			s := v.Print()
			if utf8.RuneCountInString(s) != 1 {
				return 0, false, nil
			}
			r, sz := utf8.DecodeRuneInString(s)
			return r, sz > 0, nil
		case scheme.Character:
			return rune(v), true, nil
		default:
			return 0, false, fmt.Errorf("%s expects a string or char", prim)
		}
	}
	scheme.Primitive(env, "editor-auto-pair-insert!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		r, ok, err := extractAutoPairRune("editor-auto-pair-insert!", args[0])
		if err != nil {
			return nil, err
		}
		if !ok {
			return scheme.Boolean(false), nil
		}
		return scheme.Truth(editor.AutoPairInsert(b, r)), nil
	})
	scheme.Primitive(env, "editor-auto-pair-backspace!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		return scheme.Truth(editor.AutoPairBackspace(b)), nil
	})
	scheme.Primitive(env, "editor-minibuffer-auto-pair-insert!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		mb := a.session.Minibuffer()
		if mb == nil || !mb.Active {
			return scheme.Boolean(false), nil
		}
		r, ok, err := extractAutoPairRune("editor-minibuffer-auto-pair-insert!", args[0])
		if err != nil {
			return nil, err
		}
		if !ok {
			return scheme.Boolean(false), nil
		}
		updated, cur, handled := editor.AutoPairInsertString(mb.Input, mb.Cursor, r)
		if !handled {
			return scheme.Boolean(false), nil
		}
		mb.Input = updated
		mb.Cursor = cur
		return scheme.Boolean(true), nil
	})
	scheme.Primitive(env, "editor-minibuffer-auto-pair-backspace!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		mb := a.session.Minibuffer()
		if mb == nil || !mb.Active {
			return scheme.Boolean(false), nil
		}
		updated, cur, ok := editor.AutoPairBackspaceString(mb.Input, mb.Cursor)
		if !ok {
			return scheme.Boolean(false), nil
		}
		mb.Input = updated
		mb.Cursor = cur
		return scheme.Boolean(true), nil
	})
	scheme.Primitive(env, "editor-indent-line!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Integer(0), nil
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
		return scheme.Integer(newOff), nil
	})
	scheme.Primitive(env, "editor-indent-region!", 3, func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Integer(0), nil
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
		return scheme.Integer(count), nil
	})
	varPrim("editor-enlarge-window!", func(args []scheme.Expr) (scheme.Expr, error) {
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
		return scheme.Truth(a.session.EnlargeWindow(delta)), nil
	})
	varPrim("editor-shrink-window!", func(args []scheme.Expr) (scheme.Expr, error) {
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
		return scheme.Truth(a.session.ShrinkWindow(delta)), nil
	})
	scheme.Primitive(env, "editor-write-file!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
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
		return scheme.Boolean(true), nil
	})
	scheme.Primitive(env, "editor-revert-buffer!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString("No active buffer")), nil
		}
		path := b.Path()
		if path == "" {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString("Buffer is not visiting a file")), nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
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
		a.notifyBufferAfterChange(b)
		return okSym, nil
	})
	scheme.Primitive(env, "editor-file-changed-on-disk?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil || b.Path() == "" {
			return scheme.Boolean(false), nil
		}
		prev, ok := a.fileStamps[b]
		if !ok {
			return scheme.Boolean(false), nil
		}
		return scheme.Truth(editor.HasFileChangedOnDisk(b.Path(), prev)), nil
	})
	scheme.Primitive(env, "editor-record-file-stamp!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if b := a.session.ActiveBuffer(); b != nil && b.Path() != "" {
			a.fileStamps[b] = editor.StatFileStamp(b.Path())
		}
		return okSym, nil
	})
	scheme.Primitive(env, "editor-minibuffer-set-popup!", 4, func(args []scheme.Expr) (scheme.Expr, error) {
		open := scheme.IsTrue(args[0])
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
	scheme.Primitive(env, "editor-fuzzy-match-mru", 3, func(args []scheme.Expr) (scheme.Expr, error) {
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
		out := make([]scheme.Expr, len(ranked))
		for i, s := range ranked {
			out[i] = scheme.NewString(s)
		}
		return scheme.MakeList(out...), nil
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

// OpenFile opens path in the editor session (creating a new buffer if it does not exist),
// records its file stamp, initializes its mode, and notifies LSP.
func (a *EditorApp) OpenFile(path string) error {
	path = editor.ExpandUserPath(path)
	buf, openErr := editor.LoadFile(path)
	if openErr != nil {
		if os.IsNotExist(openErr) {
			name := filepath.Base(path)
			if name == "" || name == "." || name == string(filepath.Separator) {
				name = path
			}
			buf = editor.NewBuffer(name, "")
			buf.SetPath(path)
		} else {
			return openErr
		}
	}
	a.session.AddBuffer(buf)
	if buf.Path() != "" {
		a.fileStamps[buf] = editor.StatFileStamp(buf.Path())
	}
	if _, err := a.callSchemeFunc("editor-init-mode!", nil, a.stepBudget); err != nil {
		return fmt.Errorf("init mode for %s: %w", path, err)
	}
	a.lspNotifyOpen(buf)
	return nil
}

func parseFloatAnchor(name string, v scheme.Expr) (editor.FloatAnchor, error) {
	var raw string
	switch x := v.(type) {
	case scheme.Symbol:
		raw = x.Name()
	case *scheme.String:
		raw = x.Print()
	default:
		return editor.FloatAnchorCursor, fmt.Errorf("%s: anchor expects a symbol or string", name)
	}
	switch raw {
	case "cursor":
		return editor.FloatAnchorCursor, nil
	case "bottom-right":
		return editor.FloatAnchorBottomRight, nil
	case "bottom-full":
		return editor.FloatAnchorBottomFull, nil
	case "center":
		return editor.FloatAnchorCenter, nil
	case "top-right":
		return editor.FloatAnchorTopRight, nil
	default:
		return editor.FloatAnchorCursor, fmt.Errorf("%s: unknown anchor %q", name, raw)
	}
}

func floatAnchorSymbol(anchor editor.FloatAnchor) scheme.Symbol {
	switch anchor {
	case editor.FloatAnchorBottomRight:
		return scheme.NewSymbol("bottom-right")
	case editor.FloatAnchorBottomFull:
		return scheme.NewSymbol("bottom-full")
	case editor.FloatAnchorCenter:
		return scheme.NewSymbol("center")
	case editor.FloatAnchorTopRight:
		return scheme.NewSymbol("top-right")
	default:
		return scheme.NewSymbol("cursor")
	}
}

func applyFloatOpts(name string, fw *editor.FloatWindow, opts scheme.Expr) (bool, error) {
	hasRowOrCol := false
	cur := opts
	for cur != nil && !isNull(cur) {
		p, ok := cur.(*scheme.Pair)
		if !ok {
			return false, fmt.Errorf("%s: opts must be a proper alist", name)
		}
		entry, ok := p.Car().(*scheme.Pair)
		if !ok {
			return false, fmt.Errorf("%s: opts entries must be pairs", name)
		}
		keySym, ok := entry.Car().(scheme.Symbol)
		if !ok {
			return false, fmt.Errorf("%s: option key must be a symbol", name)
		}
		key := keySym.Name()
		val := entry.Cdr()
		switch key {
		case "title":
			s, err := expectString(name+" title", val)
			if err != nil {
				return false, err
			}
			fw.Title = s
		case "anchor":
			anc, err := parseFloatAnchor(name, val)
			if err != nil {
				return false, err
			}
			fw.Anchor = anc
		case "border":
			fw.Border = scheme.IsTrue(val)
		case "ascii-border":
			fw.ASCIIBorder = scheme.IsTrue(val)
		case "width":
			n, err := expectInt(name+" width", val)
			if err != nil {
				return false, err
			}
			fw.Width = n
		case "height":
			n, err := expectInt(name+" height", val)
			if err != nil {
				return false, err
			}
			fw.Height = n
		case "max-width":
			n, err := expectInt(name+" max-width", val)
			if err != nil {
				return false, err
			}
			fw.MaxWidth = n
		case "max-height":
			n, err := expectInt(name+" max-height", val)
			if err != nil {
				return false, err
			}
			fw.MaxHeight = n
		case "scroll-top":
			n, err := expectInt(name+" scroll-top", val)
			if err != nil {
				return false, err
			}
			if n < 0 {
				n = 0
			}
			fw.ScrollTop = n
		case "row":
			n, err := expectInt(name+" row", val)
			if err != nil {
				return false, err
			}
			fw.Row = n
			hasRowOrCol = true
		case "col":
			n, err := expectInt(name+" col", val)
			if err != nil {
				return false, err
			}
			fw.Col = n
			hasRowOrCol = true
		case "pad-x":
			n, err := expectInt(name+" pad-x", val)
			if err != nil {
				return false, err
			}
			fw.PadX = n
		case "selected":
			if b, ok := val.(scheme.Boolean); ok && !bool(b) {
				fw.HasSelection = false
				fw.Selected = 0
			} else {
				n, err := expectInt(name+" selected", val)
				if err != nil {
					return false, err
				}
				if n < 0 {
					fw.HasSelection = false
					fw.Selected = 0
				} else {
					fw.HasSelection = true
					fw.Selected = n
				}
			}
		case "image":
			s, err := expectString(name+" image", val)
			if err != nil {
				return false, err
			}
			fw.ImagePath = editor.ExpandUserPath(s)
		case "image-zoom":
			z, err := expectFloat(name+" image-zoom", val)
			if err != nil {
				return false, err
			}
			fw.ImageZoom = z
		case "video":
			s, err := expectString(name+" video", val)
			if err != nil {
				return false, err
			}
			fw.VideoPath = editor.ExpandUserPath(s)
		default:
			return false, fmt.Errorf("%s: unknown option %q", name, key)
		}
		cur = p.Cdr()
	}
	return hasRowOrCol, nil
}

func (a *EditorApp) registerFloatPrimitives() {
	env := a.env

	varPrim := func(name string, f func([]scheme.Expr) (scheme.Expr, error)) {
		_, file, line, _ := runtime.Caller(1)
		env.Define(name, scheme.NewActionAt(name, f, file, line))
	}

	varPrim("editor-float-open!", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-float-open! expects 1 or 2 arguments")
		}
		lines, err := exprToStringList("editor-float-open!", args[0])
		if err != nil {
			return nil, err
		}
		if lines == nil {
			lines = []string{}
		}
		fw := &editor.FloatWindow{
			Lines:      lines,
			Anchor:     editor.FloatAnchorCursor,
			Border:     true,
			PadX:       1,
			AutoCursor: true,
		}
		hasRowOrCol := false
		if len(args) == 2 && !isNull(args[1]) {
			hasRowOrCol, err = applyFloatOpts("editor-float-open!", fw, args[1])
			if err != nil {
				return nil, err
			}
		}
		fw.AutoCursor = fw.Anchor == editor.FloatAnchorCursor && !hasRowOrCol
		if fw.HasSelection {
			if len(fw.Lines) == 0 {
				fw.HasSelection = false
				fw.Selected = 0
			} else if fw.Selected >= len(fw.Lines) {
				fw.Selected = len(fw.Lines) - 1
			}
		}
		a.session.SetFloat(fw)
		return scheme.Boolean(true), nil
	})

	varPrim("editor-float-open-image!", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-float-open-image! expects 1 or 2 arguments")
		}
		path, err := expectString("editor-float-open-image!", args[0])
		if err != nil {
			return nil, err
		}
		fw := &editor.FloatWindow{
			Lines:      []string{},
			ImagePath:  editor.ExpandUserPath(path),
			Anchor:     editor.FloatAnchorCursor,
			Border:     true,
			PadX:       1,
			AutoCursor: true,
		}
		hasRowOrCol := false
		if len(args) == 2 && !isNull(args[1]) {
			hasRowOrCol, err = applyFloatOpts("editor-float-open-image!", fw, args[1])
			if err != nil {
				return nil, err
			}
		}
		fw.AutoCursor = fw.Anchor == editor.FloatAnchorCursor && !hasRowOrCol
		a.session.SetFloat(fw)
		return scheme.Boolean(true), nil
	})

	varPrim("editor-float-open-video!", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-float-open-video! expects 1 or 2 arguments")
		}
		path, err := expectString("editor-float-open-video!", args[0])
		if err != nil {
			return nil, err
		}
		fw := &editor.FloatWindow{
			Lines:     []string{},
			VideoPath: editor.ExpandUserPath(path),
			Anchor:    editor.FloatAnchorCenter,
			Border:    true,
			Width:     48,
			Height:    18,
			PadX:      1,
		}
		hasRowOrCol := false
		if len(args) == 2 && !isNull(args[1]) {
			hasRowOrCol, err = applyFloatOpts("editor-float-open-video!", fw, args[1])
			if err != nil {
				return nil, err
			}
		}
		fw.AutoCursor = fw.Anchor == editor.FloatAnchorCursor && !hasRowOrCol
		a.session.SetFloat(fw)
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-float-close!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.session.ClearFloat()
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-float-visible?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.FloatVisible()), nil
	})

	scheme.Primitive(env, "editor-float-set-lines!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		lines, err := exprToStringList("editor-float-set-lines!", args[0])
		if err != nil {
			return nil, err
		}
		if lines == nil {
			lines = []string{}
		}
		fw := a.session.GetFloat()
		if fw == nil {
			return scheme.Boolean(false), nil
		}
		fw.Lines = lines
		if len(lines) == 0 {
			fw.HasSelection = false
			fw.Selected = 0
			fw.ScrollTop = 0
		} else if fw.HasSelection {
			if fw.Selected >= len(lines) {
				fw.Selected = len(lines) - 1
			} else if fw.Selected < 0 {
				fw.Selected = 0
			}
		}
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-float-set-title!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		title, err := expectString("editor-float-set-title!", args[0])
		if err != nil {
			return nil, err
		}
		fw := a.session.GetFloat()
		if fw == nil {
			return scheme.Boolean(false), nil
		}
		fw.Title = title
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-float-set-selected!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		if b, ok := args[0].(scheme.Boolean); ok && !bool(b) {
			a.session.SetFloatSelected(-1)
			return scheme.Boolean(false), nil
		}
		idx, err := expectInt("editor-float-set-selected!", args[0])
		if err != nil {
			return nil, err
		}
		if idx < 0 {
			a.session.SetFloatSelected(-1)
			return scheme.Boolean(false), nil
		}
		res := a.session.SetFloatSelected(idx)
		if res < 0 {
			return scheme.Boolean(false), nil
		}
		return scheme.Integer(res), nil
	})

	scheme.Primitive(env, "editor-float-get-selected", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		fw := a.session.GetFloat()
		if fw == nil || !fw.HasSelection || fw.Selected < 0 || fw.Selected >= len(fw.Lines) {
			return scheme.Boolean(false), nil
		}
		return scheme.Integer(fw.Selected), nil
	})

	scheme.Primitive(env, "editor-float-move-selected!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		delta, err := expectInt("editor-float-move-selected!", args[0])
		if err != nil {
			return nil, err
		}
		res := a.session.MoveFloatSelection(delta)
		if res < 0 {
			return scheme.Boolean(false), nil
		}
		return scheme.Integer(res), nil
	})

	scheme.Primitive(env, "editor-float-scroll!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		delta, err := expectInt("editor-float-scroll!", args[0])
		if err != nil {
			return nil, err
		}
		if !a.session.FloatVisible() {
			return scheme.Boolean(false), nil
		}
		top := a.session.ScrollFloat(delta)
		return scheme.Integer(top), nil
	})

	scheme.Primitive(env, "editor-float-selected-text", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		fw := a.session.GetFloat()
		if fw == nil || !fw.HasSelection || fw.Selected < 0 || fw.Selected >= len(fw.Lines) {
			return scheme.Boolean(false), nil
		}
		return scheme.NewString(fw.Lines[fw.Selected]), nil
	})

	scheme.Primitive(env, "editor-float-info", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		fw := a.session.GetFloat()
		if fw == nil {
			return scheme.Boolean(false), nil
		}
		x, y, w, h := a.session.FloatRect()
		var selExpr scheme.Expr = scheme.Boolean(false)
		if fw.HasSelection && fw.Selected >= 0 && fw.Selected < len(fw.Lines) {
			selExpr = scheme.Integer(fw.Selected)
		}
		return scheme.MakeList(
			scheme.Cons(scheme.NewSymbol("title"), scheme.NewString(fw.Title)),
			scheme.Cons(scheme.NewSymbol("anchor"), floatAnchorSymbol(fw.Anchor)),
			scheme.Cons(scheme.NewSymbol("x"), scheme.Integer(x)),
			scheme.Cons(scheme.NewSymbol("y"), scheme.Integer(y)),
			scheme.Cons(scheme.NewSymbol("width"), scheme.Integer(w)),
			scheme.Cons(scheme.NewSymbol("height"), scheme.Integer(h)),
			scheme.Cons(scheme.NewSymbol("scroll-top"), scheme.Integer(fw.ScrollTop)),
			scheme.Cons(scheme.NewSymbol("selected"), selExpr),
			scheme.Cons(scheme.NewSymbol("line-count"), scheme.Integer(len(fw.Lines))),
		), nil
	})

	varPrim("editor-float-buffer-open!", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-float-buffer-open! expects 1 or 2 arguments")
		}
		name, err := expectString("editor-float-buffer-open!", args[0])
		if err != nil {
			return nil, err
		}
		title := name
		if len(args) == 2 {
			title, err = expectString("editor-float-buffer-open! title", args[1])
			if err != nil {
				return nil, err
			}
		}
		buf := a.session.FindBuffer(name)
		if buf == nil {
			buf = editor.NewBuffer(name, "")
			a.session.AddBackgroundBuffer(buf)
		}
		a.session.OpenFloatBuffer(buf, title)
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-float-buffer-close!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.CloseFloatBuffer()), nil
	})

	scheme.Primitive(env, "editor-float-buffer-visible?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.FloatBufferVisible()), nil
	})

	scheme.Primitive(env, "editor-float-buffer-name", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		w := a.session.FloatBufferWindow()
		if w == nil || w.Buffer == nil {
			return scheme.Boolean(false), nil
		}
		return scheme.NewString(w.Buffer.Name()), nil
	})

	scheme.Primitive(env, "editor-float-buffer-rect", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		if !a.session.FloatBufferVisible() {
			return scheme.Boolean(false), nil
		}
		x, y, w, h := a.session.FloatBufferRect()
		return scheme.MakeList(
			scheme.Integer(x),
			scheme.Integer(y),
			scheme.Integer(w),
			scheme.Integer(h),
		), nil
	})
}

func (a *EditorApp) registerImagePrimitives() {
	env := a.env

	varPrim := func(name string, f func([]scheme.Expr) (scheme.Expr, error)) {
		_, file, line, _ := runtime.Caller(1)
		env.Define(name, scheme.NewActionAt(name, f, file, line))
	}

	scheme.Primitive(env, "editor-image-buffer?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		return scheme.Truth(b != nil && b.ImageView != nil), nil
	})

	scheme.Primitive(env, "editor-image-zoom!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		factor, err := expectFloat("editor-image-zoom!", args[0])
		if err != nil {
			return nil, err
		}
		z := a.session.ZoomImage(factor)
		return floatToScheme(z), nil
	})

	scheme.Primitive(env, "editor-image-pan!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		dx, err := expectFloat("editor-image-pan! dx", args[0])
		if err != nil {
			return nil, err
		}
		dy, err := expectFloat("editor-image-pan! dy", args[1])
		if err != nil {
			return nil, err
		}
		a.session.PanImage(dx, dy)
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-image-reset!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.session.ResetImage()
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-image-info", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil || b.ImageView == nil {
			return scheme.Boolean(false), nil
		}
		iv := b.ImageView
		return scheme.MakeList(
			scheme.Cons(scheme.NewSymbol("path"), scheme.NewString(iv.Path)),
			scheme.Cons(scheme.NewSymbol("zoom"), floatToScheme(iv.Zoom)),
			scheme.Cons(scheme.NewSymbol("pan-x"), floatToScheme(iv.PanX)),
			scheme.Cons(scheme.NewSymbol("pan-y"), floatToScheme(iv.PanY)),
			scheme.Cons(scheme.NewSymbol("width"), scheme.Integer(iv.ImgWidth)),
			scheme.Cons(scheme.NewSymbol("height"), scheme.Integer(iv.ImgHeight)),
		), nil
	})

	scheme.Primitive(env, "editor-inline-images-enable!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		enabled := scheme.IsTrue(args[0])
		b.InlineImagesEnabled = enabled
		if enabled && len(b.InlineImages) == 0 {
			b.ScanInlineImages()
		}
		return scheme.Truth(b.InlineImagesEnabled), nil
	})

	scheme.Primitive(env, "editor-inline-images-enabled?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		return scheme.Truth(b != nil && b.InlineImagesEnabled), nil
	})

	varPrim("editor-inline-image-set!", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 2 || len(args) > 3 {
			return nil, fmt.Errorf("editor-inline-image-set! expects 2 or 3 arguments")
		}
		line, err := expectInt("editor-inline-image-set! line", args[0])
		if err != nil {
			return nil, err
		}
		path, err := expectString("editor-inline-image-set! path", args[1])
		if err != nil {
			return nil, err
		}
		rows := 0
		if len(args) == 3 {
			rows, err = expectInt("editor-inline-image-set! rows", args[2])
			if err != nil {
				return nil, err
			}
		}
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		b.SetInlineImage(line, editor.ExpandUserPath(path), rows)
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-inline-image-remove!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		line, err := expectInt("editor-inline-image-remove!", args[0])
		if err != nil {
			return nil, err
		}
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		b.RemoveInlineImage(line)
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-inline-image-clear!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		b.ClearInlineImages()
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-inline-images-scan!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Integer(0), nil
		}
		return scheme.Integer(b.ScanInlineImages()), nil
	})
}

func (a *EditorApp) registerVideoPrimitives() {
	env := a.env

	scheme.Primitive(env, "editor-video-buffer?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		return scheme.Truth(b != nil && b.VideoView != nil), nil
	})

	scheme.Primitive(env, "editor-video-play!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		path, err := expectString("editor-video-play!", args[0])
		if err != nil {
			return nil, err
		}
		if err := a.session.OpenVideo(editor.ExpandUserPath(path)); err != nil {
			return nil, err
		}
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-video-toggle-pause!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.VideoTogglePause()), nil
	})

	scheme.Primitive(env, "editor-video-seek!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		delta, err := expectFloat("editor-video-seek!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.VideoSeek(delta)
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-video-set-volume!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		vol, err := expectFloat("editor-video-set-volume!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.VideoSetVolume(vol)
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-video-set-speed!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		speed, err := expectFloat("editor-video-set-speed!", args[0])
		if err != nil {
			return nil, err
		}
		a.session.VideoSetSpeed(speed)
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-video-stop!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.session.CloseVideo()
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-video-info", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		st := a.session.VideoState()
		return scheme.MakeList(
			scheme.Cons(scheme.NewSymbol("path"), scheme.NewString(st.Path)),
			scheme.Cons(scheme.NewSymbol("paused"), scheme.Truth(st.Paused)),
			scheme.Cons(scheme.NewSymbol("position"), floatToScheme(st.Position)),
			scheme.Cons(scheme.NewSymbol("duration"), floatToScheme(st.Duration)),
			scheme.Cons(scheme.NewSymbol("volume"), floatToScheme(st.Volume)),
			scheme.Cons(scheme.NewSymbol("speed"), floatToScheme(st.Speed)),
			scheme.Cons(scheme.NewSymbol("width"), scheme.Integer(st.Width)),
			scheme.Cons(scheme.NewSymbol("height"), scheme.Integer(st.Height)),
			scheme.Cons(scheme.NewSymbol("error"), scheme.NewString(st.Error)),
		), nil
	})
}

func isSexpDelim(r rune) bool {
	return unicode.IsSpace(r) || r == '(' || r == ')' || r == '[' || r == ']' ||
		r == '"' || r == ';' || r == '\'' || r == '`' || r == ','
}

func extractLastSexp(b *editor.Buffer) (string, bool) {
	if b == nil {
		return "", false
	}
	pt := b.Point()
	if pt <= 0 {
		return "", false
	}
	window := min(pt, 65536)
	startByte := pt - window
	src := b.ReadAt(startByte, window)
	n := len(src)

	var opens []int
	qstart := -1
	lastS, lastE := -1, -1

	for i := 0; i < n; {
		r, sz := utf8.DecodeRuneInString(src[i:])
		if sz == 0 {
			break
		}
		if unicode.IsSpace(r) {
			i += sz
			continue
		}
		switch r {
		case ';':
			j := i + 1
			for j < n && src[j] != '\n' {
				j++
			}
			i = j + 1
		case '\'', '`', ',':
			if qstart < 0 {
				qstart = i
			}
			if r == ',' && i+1 < n && src[i+1] == '@' {
				i += 2
			} else {
				i++
			}
		case '(', '[':
			s := i
			if qstart >= 0 {
				s = qstart
			}
			opens = append(opens, s)
			qstart = -1
			i++
		case ')', ']':
			if len(opens) == 0 {
				opens = nil
			} else {
				lastS = opens[len(opens)-1]
				lastE = i + 1
				opens = opens[:len(opens)-1]
			}
			qstart = -1
			i++
		case '"':
			s := i
			if qstart >= 0 {
				s = qstart
			}
			qstart = -1
			j := i + 1
			closed := false
			for j < n {
				c := src[j]
				if c == '\\' {
					if j+1 < n {
						_, escSz := utf8.DecodeRuneInString(src[j+1:])
						j += 1 + max(1, escSz)
					} else {
						j++
					}
					continue
				}
				if c == '"' {
					lastS = s
					lastE = j + 1
					i = j + 1
					closed = true
					break
				}
				_, rSz := utf8.DecodeRuneInString(src[j:])
				j += max(1, rSz)
			}
			if !closed {
				lastS = s
				lastE = n
				i = n
			}
		case '#':
			s := i
			if qstart >= 0 {
				s = qstart
			}
			if i+1 < n && src[i+1] == '\\' {
				j := n
				if i+2 < n {
					_, chSz := utf8.DecodeRuneInString(src[i+2:])
					j = i + 2 + max(1, chSz)
				}
				for j < n {
					nr, nsz := utf8.DecodeRuneInString(src[j:])
					if isSexpDelim(nr) {
						break
					}
					j += max(1, nsz)
				}
				lastS = s
				lastE = j
				qstart = -1
				i = j
			} else if i+1 < n && src[i+1] == '\'' {
				if qstart < 0 {
					qstart = i
				}
				i += 2
			} else if i+1 < n && src[i+1] == '(' {
				opens = append(opens, s)
				qstart = -1
				i += 2
			} else {
				j := i + 1
				for j < n {
					nr, nsz := utf8.DecodeRuneInString(src[j:])
					if isSexpDelim(nr) {
						break
					}
					j += max(1, nsz)
				}
				lastS = s
				lastE = j
				qstart = -1
				i = j
			}
		default:
			s := i
			if qstart >= 0 {
				s = qstart
			}
			qstart = -1
			j := i + sz
			for j < n {
				nr, nsz := utf8.DecodeRuneInString(src[j:])
				if isSexpDelim(nr) {
					break
				}
				j += max(1, nsz)
			}
			lastS = s
			lastE = j
			i = j
		}
	}

	if lastS >= 0 && lastE > lastS && lastE <= n {
		return src[lastS:lastE], true
	}
	return "", false
}
