package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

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

// EditorApp connects the zero-CGO editor.Session TUI with a live Scheme environment
// running stdlib/editor.scm on the Core bytecode VM.
type EditorApp struct {
	session    *editor.Session
	env        *Environment
	evalOut    *bytes.Buffer
	killRing   []string
	stepBudget int
}

// NewEditorApp creates a headless or interactive EditorApp with its own isolated Scheme
// environment layered on top of the standard library.
func NewEditorApp(width, height int, initial *editor.Buffer) (*EditorApp, error) {
	evalOut := new(bytes.Buffer)
	ioState := &ports{
		in:  &Port{reader: bufio.NewReader(strings.NewReader("")), ready: true},
		out: &Port{writer: evalOut},
	}
	baseEnv, err := sessionEnvironment(ioState, true)
	if err != nil {
		return nil, err
	}
	return newEditorApp(baseEnv, evalOut, width, height, initial)
}

// NewEditorAppWithEnv creates an EditorApp whose child environment sits on top of baseEnv.
func NewEditorAppWithEnv(baseEnv *Environment, width, height int, initial *editor.Buffer) (*EditorApp, error) {
	if baseEnv == nil {
		return NewEditorApp(width, height, initial)
	}
	return newEditorApp(baseEnv, nil, width, height, initial)
}

func newEditorApp(baseEnv *Environment, evalOut *bytes.Buffer, width, height int, initial *editor.Buffer) (*EditorApp, error) {
	app := &EditorApp{
		session:    editor.NewSession(width, height, initial),
		env:        NewEnvironment(baseEnv),
		evalOut:    evalOut,
		stepBudget: DefaultEditorStepBudget,
	}
	app.registerPrimitives()

	src, err := editorLibrarySource()
	if err != nil {
		return nil, fmt.Errorf("load stdlib/editor.scm: %w", err)
	}
	chunk, err := CompileSource("stdlib/editor.scm", src, app.env)
	if err != nil {
		return nil, fmt.Errorf("compile stdlib/editor.scm: %w", err)
	}
	if _, err := NewVM(chunk, app.env).Run(); err != nil {
		return nil, fmt.Errorf("init stdlib/editor.scm: %w", err)
	}

	app.session.OnKey = app.dispatchKey

	// Initialize buffer mode & syntax highlighter from Scheme.
	if _, err := app.callSchemeFunc("editor-init-mode!", nil, app.stepBudget); err != nil {
		return nil, fmt.Errorf("editor-init-mode!: %w", err)
	}
	return app, nil
}

// Session returns the underlying editor.Session.
func (a *EditorApp) Session() *editor.Session { return a.session }

// Env returns the live Scheme environment hosting stdlib/editor.scm and user evaluations.
func (a *EditorApp) Env() *Environment { return a.env }

// OpenInitialFile opens path in the editor session (creating a fresh buffer with that path
// if the file does not yet exist) and initializes its Scheme mode.
func (a *EditorApp) OpenInitialFile(path string) error {
	if path == "" {
		return nil
	}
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
	if a.session.FindBuffer("*scratch*") != nil && len(a.session.Buffers()) > 1 {
		a.session.KillBuffer("*scratch*")
	}
	_, err = a.callSchemeFunc("editor-init-mode!", nil, a.stepBudget)
	return err
}

func (a *EditorApp) dispatchKey(key string) bool {
	res, err := a.callSchemeFunc("editor-dispatch-key", []Expr{newString(key)}, a.stepBudget)
	if err != nil {
		a.session.SetMessage("Error: " + err.Error())
		return true
	}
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
		stack:       make([]Expr, 64),
		frames:      make([]vmFrame, 32),
		cacheChunk:  c.proto.chunk,
		globalCache: make([]vmGlobalEntry, len(c.proto.chunk.globals)),
	}
	vm.ensureStack(len(args) + c.proto.numLocals + 16)
	vm.stack[0] = c
	copy(vm.stack[1:], args)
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
				return newString(buf.Name()), nil
			}
			return nil, err
		}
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
			return Boolean(true), nil
		case 1:
			path, err := expectString("editor-save-buffer!", args[0])
			if err != nil {
				return nil, err
			}
			if err := b.SaveFile(path); err != nil {
				return nil, err
			}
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
	primitive(env, "editor-list-buffers", 0, func(_ []Expr) (Expr, error) {
		bufs := a.session.Buffers()
		items := make([]Expr, len(bufs))
		for i, b := range bufs {
			items[i] = newString(b.Name())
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

	// --- Point / Mark / Edit primitives ---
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
	primitive(env, "editor-kill-ring-top", 0, func(_ []Expr) (Expr, error) {
		if len(a.killRing) == 0 {
			return newString(""), nil
		}
		return newString(a.killRing[len(a.killRing)-1]), nil
	})

	// --- UI / Minibuffer primitives ---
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
		lower := strings.ToLower(name)
		if lower == "scheme" || lower == "scheme-mode" {
			a.session.HighlightLine = HighlightSchemeLine
		} else {
			a.session.HighlightLine = nil
		}
		return okSym, nil
	})
	primitive(env, "editor-viewport-height", 0, func(_ []Expr) (Expr, error) {
		vh := a.session.Frame().ViewportHeight()
		if vh < 1 {
			vh = 1
		}
		return integer(vh), nil
	})
	primitive(env, "editor-quit!", 0, func(_ []Expr) (Expr, error) {
		a.session.Quit()
		return okSym, nil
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
	primitive(env, "editor-minibuffer-set-text!", 1, func(args []Expr) (Expr, error) {
		text, err := expectString("editor-minibuffer-set-text!", args[0])
		if err != nil {
			return nil, err
		}
		mb := a.session.Minibuffer()
		mb.Input = text
		mb.Cursor = len(text)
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
}
