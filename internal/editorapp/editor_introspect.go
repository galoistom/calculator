package editorapp

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"calculator/editor"
	"calculator/internal/scheme"
)

type introspectTypeSpec struct {
	Signature string
	Accepts   string
}

type schemeDefLoc struct {
	File string
	Line int
	Doc  string
}

var (
	stdlibTypeOnce sync.Once
	stdlibTypeMap  map[string]introspectTypeSpec
	stdlibDefOnce  sync.Once
	stdlibDefIndex map[string]schemeDefLoc
)

var builtinEditorTypeSpecs = map[string]introspectTypeSpec{
	"editor-insert!":                {"(-> (U String (Pair Integer String)) Symbol)", "text: String (or offset: Integer, text: String); returns 'ok"},
	"editor-insert-char!":           {"(-> (U String Char) Symbol)", "ch: String or Char; returns 'ok"},
	"editor-delete!":                {"(-> (U Integer (Pair Integer Integer)) Symbol)", "length: Integer (or offset: Integer, length: Integer); returns 'ok"},
	"editor-replace-range!":         {"(-> Integer Integer String Integer)", "start: Integer, end: Integer, repl: String; returns new point offset Integer"},
	"editor-point":                  {"(-> Integer)", "no arguments; returns current byte offset Integer"},
	"editor-set-point!":             {"(-> Integer Integer)", "offset: Integer; returns clamped byte offset Integer"},
	"editor-move-char!":             {"(-> Integer Integer)", "delta: Integer (runes); returns new byte offset Integer"},
	"editor-move-line!":             {"(-> Integer Integer)", "delta: Integer (lines); returns new byte offset Integer"},
	"editor-forward-sexp!":          {"(-> Integer)", "no arguments; moves point forward across one balanced S-expression"},
	"editor-backward-sexp!":         {"(-> Integer)", "no arguments; moves point backward across one balanced S-expression"},
	"editor-read-at":                {"(-> Integer Integer String)", "offset: Integer, length: Integer; returns String"},
	"editor-buffer-name":            {"(-> String)", "no arguments; returns active buffer name String"},
	"editor-buffer-path":            {"(-> String)", "no arguments; returns active buffer file path String"},
	"editor-default-directory":      {"(-> String)", "no arguments; returns active buffer default-directory String"},
	"editor-set-default-directory!": {"(-> String Symbol)", "dir: String; sets active buffer default-directory"},
	"editor-buffer-text":            {"(-> String)", "no arguments; returns full buffer text String"},
	"editor-buffer-len":             {"(-> Integer)", "no arguments; returns buffer byte length Integer"},
	"editor-buffer-line":            {"(-> Integer String)", "line: Integer (0-based); returns line text String"},
	"editor-buffer-line-count":      {"(-> Integer)", "no arguments; returns line count Integer"},
	"editor-buffer-revision":        {"(-> Integer)", "no arguments; returns buffer revision Integer"},
	"editor-read-only?":             {"(-> Boolean)", "no arguments; returns Boolean"},
	"editor-open-file!":             {"(-> String Boolean)", "path: String; returns Boolean"},
	"editor-switch-buffer!":         {"(-> String Boolean)", "name: String; returns Boolean"},
	"editor-new-buffer!":            {"(-> String String String)", "name: String, text: String; returns buffer name String"},
	"editor-kill-buffer!":           {"(-> String Boolean)", "name: String; returns Boolean"},
	"editor-list-buffers":           {"(-> (List String))", "no arguments; returns list of buffer name Strings"},
	"editor-message!":               {"(-> String Symbol)", "msg: String; returns 'ok"},
	"editor-begin-undo-group!":      {"(-> Symbol)", "no arguments; returns 'ok"},
	"editor-end-undo-group!":        {"(-> Symbol)", "no arguments; returns 'ok"},
	"editor-float-buffer-open!":     {"(-> String [String] Boolean)", "buf-name: String, optional title: String; returns Boolean"},
	"editor-float-buffer-close!":    {"(-> Boolean)", "no arguments; returns Boolean"},
	"editor-float-buffer-visible?":  {"(-> Boolean)", "no arguments; returns Boolean"},
	"editor-process-start":          {"(-> String String String Procedure [Procedure] (U Integer False))", "name: String, dir: String, cmd: String, on-line: Procedure(line), optional on-exit: Procedure(code); returns proc-id Integer or #f"},
	"editor-process-send!":          {"(-> Integer String Boolean)", "proc-id: Integer, data: String; returns Boolean"},
	"editor-process-eof!":           {"(-> Integer Boolean)", "proc-id: Integer; returns Boolean"},
	"editor-process-alive?":         {"(-> Integer Boolean)", "proc-id: Integer; returns Boolean"},
	"editor-process-kill!":          {"(-> Integer Boolean)", "proc-id: Integer; returns Boolean"},
	"editor-run-after":              {"(-> Integer Procedure (U Integer False))", "delay-ms: Integer, callback: Procedure(); returns timer-id Integer or #f"},
	"editor-cancel-timer!":          {"(-> Integer Boolean)", "timer-id: Integer; returns Boolean"},
	"editor-json-encode":            {"(-> Any String)", "val: Any (alist/list/vector/string/number/boolean/null); returns JSON String"},
	"editor-json-decode":            {"(-> String [Any] Any)", "json: String, optional default: Any; returns decoded Scheme value"},
	"editor-svg-dimensions-bytes":   {"(-> String (U (List Integer Integer) False))", "svg: String; returns (width height) or #f"},
	"editor-svg-rasterize-bytes":    {"(-> String String Integer Integer [String] (U (List Integer Integer) False))", "svg: String, out-png: String, target-w: Integer, target-h: Integer, optional fg-hex: String; returns (width height) or #f"},
	"editor-math-scan":              {"(-> [Integer Integer] (List Alist))", "optional beg: Integer, end: Integer; returns list of formula span alists"},
	"editor-math-formula-at":        {"(-> [Integer] (U Alist False))", "optional offset: Integer; returns formula span alist or #f"},
	"editor-math-overlay-at":        {"(-> [Integer] (U Alist False))", "optional offset: Integer; returns MathOverlay alist or #f"},
	"editor-math-overlay-remove!":   {"(-> (U Integer String) Boolean)", "offset: Integer or overlay-id: String; returns Boolean"},
	"editor-math-overlay-clear!":    {"(-> Integer)", "no arguments; returns cleared count Integer"},
	"editor-math-reveal-at-point!":  {"(-> Boolean Boolean)", "enabled: Boolean; returns Boolean"},
	"editor-env-functions":          {"(-> (List String))", "no arguments; returns sorted list of all callable symbol names"},
	"editor-describe-function":      {"(-> (U String Symbol) Alist)", "name: String or Symbol; returns function metadata alist"},
	"editor-symbol-at-point":        {"(-> (U String False))", "no arguments; returns identifier String at point or #f"},
	"editor-merge-sorted-strings":   {"(-> (List String)... (List String))", "lists: List of String...; merges, deduplicates, and sorts strings"},
	"editor-prioritize-string":      {"(-> (List String) (U String False) (List String))", "items: List of String, sym: String or #f; moves sym to front if present"},
	"editor-goto-source!":           {"(-> String Integer Boolean)", "file: String, line: Integer (1-based); opens file/stdlib buffer at line"},
	"editor-scheme-typed-header?":   {"(-> Boolean)", "no arguments; returns #t if active buffer starts with a #typed header"},
	"editor-register-highlighter!":  {"(-> (U String Symbol) (U Procedure False) Symbol)", "mode: String or Symbol, proc: Procedure(line-text) returning ((start end role [attrs]) ...) with rune offsets, or #f to remove; returns 'ok"},
	"eshell-cwd":                    {"(-> String)", "no arguments; returns active eshell buffer working directory or empty string"},
	"cons":                          {"(-> Any Any Pair)", "car: Any, cdr: Any; returns Pair"},
	"car":                           {"(-> Pair Any)", "pair: Pair; returns Any"},
	"cdr":                           {"(-> Pair Any)", "pair: Pair; returns Any"},
	"list":                          {"(-> Any... (List Any))", "args: Any...; returns List"},
	"append":                        {"(-> (List Any)... (List Any))", "lists: List...; returns List"},
	"length":                        {"(-> (List Any) Integer)", "xs: List; returns Integer"},
	"reverse":                       {"(-> (List Any) (List Any))", "xs: List; returns reversed List"},
	"map":                           {"(-> Procedure (List Any)... (List Any))", "proc: Procedure, lists: List...; returns List"},
	"for-each":                      {"(-> Procedure (List Any)... Any)", "proc: Procedure, lists: List...; applies proc for side effects"},
	"filter":                        {"(-> Procedure (List Any) (List Any))", "pred: Procedure, xs: List; returns filtered List"},
	"fold":                          {"(-> Procedure Any (List Any) Any)", "proc: Procedure, init: Any, xs: List; returns folded value"},
	"apply":                         {"(-> Procedure Any... (List Any) Any)", "proc: Procedure, args..., tail-list: List; returns Any"},
	"substring":                     {"(-> String Integer Integer String)", "s: String, start: Integer, end: Integer (rune indices); returns String"},
	"string-ref":                    {"(-> String Integer Char)", "s: String, idx: Integer; returns Char"},
	"string-set!":                   {"(-> String Integer Char Symbol)", "s: String, idx: Integer, ch: Char; mutates string"},
	"string->number":                {"(-> String [Integer] (U Number False))", "s: String, optional radix: Integer; returns Number or #f"},
	"number->string":                {"(-> Number [Integer] String)", "n: Number, optional radix: Integer; returns String"},
	"symbol->string":                {"(-> Symbol String)", "sym: Symbol; returns String"},
	"string->symbol":                {"(-> String Symbol)", "s: String; returns Symbol"},
	"not":                           {"(-> Any Boolean)", "val: Any; returns #t iff val is #f"},
	"eq?":                           {"(-> Any Any Boolean)", "a: Any, b: Any; returns Boolean"},
	"eqv?":                          {"(-> Any Any Boolean)", "a: Any, b: Any; returns Boolean"},
	"equal?":                        {"(-> Any Any Boolean)", "a: Any, b: Any; returns Boolean"},
	"pair?":                         {"(-> Any Boolean)", "val: Any; returns Boolean"},
	"null?":                         {"(-> Any Boolean)", "val: Any; returns Boolean"},
	"list?":                         {"(-> Any Boolean)", "val: Any; returns Boolean"},
	"error":                         {"(-> Any... Bottom)", "args: Any...; raises a runtime error"},
}

func formatSchemeTypeExpr(expr scheme.Expr) (string, string) {
	p, ok := expr.(*scheme.Pair)
	if !ok {
		s := expr.Print()
		return s, "value of type " + s
	}
	var parts []string
	cur := scheme.Expr(p)
	for {
		pair, ok := cur.(*scheme.Pair)
		if !ok {
			break
		}
		parts = append(parts, formatTypeNode(pair.Car()))
		cur = pair.Cdr()
	}
	if len(parts) >= 2 && parts[0] == "->" {
		args := parts[1 : len(parts)-1]
		ret := parts[len(parts)-1]
		sig := fmt.Sprintf("(-> %s)", strings.Join(parts[1:], " "))
		if len(args) == 0 {
			return sig, fmt.Sprintf("no arguments; returns %s", ret)
		}
		return sig, fmt.Sprintf("accepts (%s); returns %s", strings.Join(args, ", "), ret)
	}
	sig := "(" + strings.Join(parts, " ") + ")"
	return sig, "type " + sig
}

func formatTypeNode(expr scheme.Expr) string {
	switch v := expr.(type) {
	case scheme.Symbol:
		return v.Name()
	case *scheme.Pair:
		var elems []string
		cur := expr
		for {
			p, ok := cur.(*scheme.Pair)
			if !ok {
				break
			}
			elems = append(elems, formatTypeNode(p.Car()))
			cur = p.Cdr()
		}
		return "(" + strings.Join(elems, " ") + ")"
	default:
		return expr.Print()
	}
}

func loadStdlibTypeSpecs() map[string]introspectTypeSpec {
	stdlibTypeOnce.Do(func() {
		stdlibTypeMap = make(map[string]introspectTypeSpec, len(builtinEditorTypeSpecs)+64)
		for k, v := range builtinEditorTypeSpecs {
			stdlibTypeMap[k] = v
		}
		// Parse primitive-types from stdlib/types/infer.scm.
		if data, err := scheme.ReadStdlibFile("stdlib/types/infer.scm"); err == nil {
			if forms, err := scheme.ParseAll("stdlib/types/infer.scm", string(data)); err == nil {
				for _, form := range forms {
					p, ok := form.(*scheme.Pair)
					if !ok || p.Car().Print() != "define" {
						continue
					}
					rest, ok := p.Cdr().(*scheme.Pair)
					if !ok || rest.Car().Print() != "primitive-types" {
						continue
					}
					valPair, ok := rest.Cdr().(*scheme.Pair)
					if !ok {
						continue
					}
					qPair, ok := valPair.Car().(*scheme.Pair)
					if !ok || qPair.Car().Print() != "quote" {
						continue
					}
					qArg, ok := qPair.Cdr().(*scheme.Pair)
					if !ok {
						continue
					}
					cur := qArg.Car()
					for {
						item, ok := cur.(*scheme.Pair)
						if !ok {
							break
						}
						if entry, ok := item.Car().(*scheme.Pair); ok {
							name := entry.Car().Print()
							sig, acc := formatSchemeTypeExpr(entry.Cdr())
							if _, exists := stdlibTypeMap[name]; !exists {
								stdlibTypeMap[name] = introspectTypeSpec{Signature: sig, Accepts: acc}
							}
						}
						cur = item.Cdr()
					}
				}
			}
		}
		// Parse (declare name type) / (: name type) from stdlib/interfaces.scm.
		if data, err := scheme.ReadStdlibFile("stdlib/interfaces.scm"); err == nil {
			if forms, err := scheme.ParseAll("stdlib/interfaces.scm", string(data)); err == nil {
				var walk func(e scheme.Expr)
				walk = func(e scheme.Expr) {
					p, ok := e.(*scheme.Pair)
					if !ok {
						return
					}
					head := p.Car().Print()
					if head == ":" || head == "declare" {
						if r1, ok := p.Cdr().(*scheme.Pair); ok {
							name := r1.Car().Print()
							if r2, ok := r1.Cdr().(*scheme.Pair); ok {
								sig, acc := formatSchemeTypeExpr(r2.Car())
								if _, exists := stdlibTypeMap[name]; !exists {
									stdlibTypeMap[name] = introspectTypeSpec{Signature: sig, Accepts: acc}
								}
							}
						}
					}
					cur := e
					for {
						pair, ok := cur.(*scheme.Pair)
						if !ok {
							break
						}
						walk(pair.Car())
						cur = pair.Cdr()
					}
				}
				for _, form := range forms {
					walk(form)
				}
			}
		}
	})
	return stdlibTypeMap
}

func readSourceForIntrospect(sourceFile string) string {
	if sourceFile == "" {
		return ""
	}
	if strings.HasPrefix(sourceFile, "stdlib/") {
		if data, err := scheme.ReadStdlibFile(sourceFile); err == nil {
			return string(data)
		}
	}
	resolved := editor.ExpandUserPath(sourceFile)
	if data, err := os.ReadFile(resolved); err == nil {
		return string(data)
	}
	return ""
}

func extractPrecedingComments(lines []string, defIdx int) string {
	var docLines []string
	for j := defIdx - 1; j >= 0; j-- {
		t := strings.TrimSpace(lines[j])
		if !strings.HasPrefix(t, ";") {
			break
		}
		clean := strings.TrimSpace(strings.TrimLeft(t, ";"))
		if clean == "" || strings.Trim(clean, "-=") == "" {
			if len(docLines) > 0 {
				break
			}
			continue
		}
		docLines = append(docLines, clean)
	}
	for l, r := 0, len(docLines)-1; l < r; l, r = l+1, r-1 {
		docLines[l], docLines[r] = docLines[r], docLines[l]
	}
	return strings.Join(docLines, " ")
}

func extractDefinedNameFromLine(trimmed string) string {
	for _, pfx := range []string{"(define-command '", "(define-syntax (", "(define-syntax "} {
		if strings.HasPrefix(trimmed, pfx) {
			rest := strings.TrimSpace(trimmed[len(pfx):])
			end := strings.IndexAny(rest, " \t\r\n()")
			if end < 0 {
				end = len(rest)
			}
			if end > 0 {
				return rest[:end]
			}
			return ""
		}
	}
	if strings.HasPrefix(trimmed, "(define ") || strings.HasPrefix(trimmed, "(define\t") {
		rest := strings.TrimSpace(trimmed[len("(define"):])
		if strings.HasPrefix(rest, "(") {
			rest = strings.TrimSpace(rest[1:])
		}
		end := strings.IndexAny(rest, " \t\r\n()")
		if end < 0 {
			end = len(rest)
		}
		if end > 0 {
			return rest[:end]
		}
	}
	return ""
}

func loadStdlibDefIndex() map[string]schemeDefLoc {
	stdlibDefOnce.Do(func() {
		stdlibDefIndex = make(map[string]schemeDefLoc, 1024)
		files := scheme.ListStdlibSCMFiles()
		// Scan non-editor stdlib files first, then stdlib/editor/* in EditorSources order
		// so editor definitions win when names overlap.
		ordered := make([]string, 0, len(files))
		seen := make(map[string]bool, len(files))
		for _, f := range files {
			if !strings.HasPrefix(f, "stdlib/editor/") {
				ordered = append(ordered, f)
				seen[f] = true
			}
		}
		for _, f := range scheme.EditorSources {
			if !seen[f] {
				ordered = append(ordered, f)
				seen[f] = true
			}
		}
		for _, f := range files {
			if !seen[f] {
				ordered = append(ordered, f)
			}
		}
		for _, f := range ordered {
			data, err := scheme.ReadStdlibFile(f)
			if err != nil {
				continue
			}
			lines := strings.Split(string(data), "\n")
			for i, line := range lines {
				trimmed := strings.TrimLeft(line, " \t")
				if !strings.HasPrefix(trimmed, "(define") {
					continue
				}
				name := extractDefinedNameFromLine(trimmed)
				if name == "" {
					continue
				}
				stdlibDefIndex[name] = schemeDefLoc{
					File: f,
					Line: i + 1,
					Doc:  extractPrecedingComments(lines, i),
				}
			}
		}
	})
	return stdlibDefIndex
}

func findDefinitionInText(src, name string) (lineNum int, doc string) {
	if src == "" || name == "" {
		return 0, ""
	}
	lines := strings.Split(src, "\n")
	prefixes := []string{
		"(define (" + name + " ",
		"(define (" + name + ")",
		"(define (" + name + "\t",
		"(define " + name + " ",
		"(define " + name + "\t",
		"(define-command '" + name + " ",
		"(define-syntax (" + name + " ",
		"(define-syntax " + name + " ",
	}
	for i, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		matched := false
		for _, pfx := range prefixes {
			if strings.HasPrefix(trimmed, pfx) {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		return i + 1, extractPrecedingComments(lines, i)
	}
	return 0, ""
}

func findDefinitionInSource(sourceFile, name string) (lineNum int, doc string) {
	return findDefinitionInText(readSourceForIntrospect(sourceFile), name)
}

func resolveFunctionLocation(a *EditorApp, info scheme.BindingInfo) (file string, line int, doc string) {
	if info.SourceFile != "" {
		file = info.SourceFile
		line = info.SourceLine
		if line <= 0 {
			line, doc = findDefinitionInSource(file, info.Name)
		}
		return file, line, doc
	}
	if a != nil && a.session != nil {
		for _, buf := range a.session.Buffers() {
			if buf == nil {
				continue
			}
			bName := buf.Name()
			bPath := buf.Path()
			if !strings.HasSuffix(bName, ".scm") && !strings.HasSuffix(bPath, ".scm") {
				continue
			}
			if l, d := findDefinitionInText(buf.Text(), info.Name); l > 0 {
				if bPath != "" {
					return bPath, l, d
				}
				return bName, l, d
			}
		}
	}
	initPath := editor.ExpandUserPath("~/.config/calc-emacs/init.scm")
	if data, err := os.ReadFile(initPath); err == nil {
		if l, d := findDefinitionInText(string(data), info.Name); l > 0 {
			return initPath, l, d
		}
	}
	if loc, ok := loadStdlibDefIndex()[info.Name]; ok {
		return loc.File, loc.Line, loc.Doc
	}
	if info.Kind == "special form" {
		return "internal/scheme/eval.go", 1, ""
	}
	return "", 0, ""
}

func findRepoRootFrom(startDir string) string {
	dir := startDir
	for dir != "" {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func resolveDiskSourcePath(a *EditorApp, sourceFile string) string {
	if sourceFile == "" {
		return ""
	}
	expanded := editor.ExpandUserPath(sourceFile)
	if filepath.IsAbs(expanded) {
		if st, err := os.Stat(expanded); err == nil && !st.IsDir() {
			return expanded
		}
	}
	var roots []string
	if a != nil && a.session != nil {
		if b := a.session.ActiveBuffer(); b != nil && b.Path() != "" {
			if r := findRepoRootFrom(filepath.Dir(b.Path())); r != "" {
				roots = append(roots, r)
			}
		}
	}
	if wd, err := os.Getwd(); err == nil {
		roots = append(roots, wd)
		if r := findRepoRootFrom(wd); r != "" {
			roots = append(roots, r)
		}
	}
	for _, root := range roots {
		cand := filepath.Join(root, filepath.FromSlash(sourceFile))
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			return cand
		}
	}
	return ""
}

func formatCallSignature(info scheme.BindingInfo) string {
	if !info.Callable {
		return info.Name
	}
	if len(info.Params) == 0 {
		if info.HasRest {
			return "(" + info.Name + " . args)"
		}
		if info.Arity == 0 {
			return "(" + info.Name + ")"
		}
		return "(" + info.Name + " ...)"
	}
	if info.HasRest && len(info.Params) >= 1 {
		if len(info.Params) == 1 {
			return "(" + info.Name + " . " + info.Params[0] + ")"
		}
		fixed := strings.Join(info.Params[:len(info.Params)-1], " ")
		return "(" + info.Name + " " + fixed + " . " + info.Params[len(info.Params)-1] + ")"
	}
	return "(" + info.Name + " " + strings.Join(info.Params, " ") + ")"
}

func isSchemeIdentRune(r rune) bool {
	if unicode.IsLetter(r) || unicode.IsDigit(r) {
		return true
	}
	switch r {
	case '-', '_', '!', '?', '*', '+', '/', '=', '<', '>', ':', '.', '$', '%', '&':
		return true
	default:
		return false
	}
}

func extractSymbolAtPoint(buf *editor.Buffer) string {
	if buf == nil {
		return ""
	}
	lineIdx, _ := buf.OffsetToLineCol(buf.Point())
	lineStart, lineEnd := buf.LineBounds(lineIdx)
	if lineEnd <= lineStart {
		return ""
	}
	lineText := buf.ReadAt(lineStart, lineEnd-lineStart)
	rel := buf.Point() - lineStart
	if rel < 0 {
		rel = 0
	}
	if rel > len(lineText) {
		rel = len(lineText)
	}
	// If point sits just after an identifier (e.g. "(foo|)" or "foo| "), step back one rune.
	if rel == len(lineText) || (rel < len(lineText) && func() bool {
		r, _ := utf8.DecodeRuneInString(lineText[rel:])
		return !isSchemeIdentRune(r)
	}()) {
		if rel > 0 {
			_, sz := utf8.DecodeLastRuneInString(lineText[:rel])
			if rPrev, _ := utf8.DecodeLastRuneInString(lineText[:rel]); isSchemeIdentRune(rPrev) {
				rel -= sz
			} else {
				return ""
			}
		} else {
			return ""
		}
	}
	start := rel
	for start > 0 {
		r, sz := utf8.DecodeLastRuneInString(lineText[:start])
		if !isSchemeIdentRune(r) {
			break
		}
		start -= sz
	}
	end := rel
	for end < len(lineText) {
		r, sz := utf8.DecodeRuneInString(lineText[end:])
		if !isSchemeIdentRune(r) {
			break
		}
		end += sz
	}
	if start >= end {
		return ""
	}
	return lineText[start:end]
}

func (a *EditorApp) registerIntrospectPrimitives() {
	env := a.env

	scheme.Primitive(env, "editor-env-functions", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		names := scheme.ListCallableNames(a.env)
		elems := make([]scheme.Expr, 0, len(names))
		for _, n := range names {
			elems = append(elems, scheme.NewString(n))
		}
		return scheme.MakeList(elems...), nil
	})

	scheme.Primitive(env, "editor-symbol-at-point", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		sym := extractSymbolAtPoint(a.session.ActiveBuffer())
		if sym == "" {
			return scheme.Boolean(false), nil
		}
		return scheme.NewString(sym), nil
	})

	env.Define("editor-merge-sorted-strings", scheme.NewAction("editor-merge-sorted-strings", func(args []scheme.Expr) (scheme.Expr, error) {
		seen := make(map[string]struct{})
		merged := make([]string, 0, 256)
		for _, arg := range args {
			items, err := exprToStringList("editor-merge-sorted-strings", arg)
			if err != nil {
				return nil, err
			}
			for _, s := range items {
				if _, ok := seen[s]; !ok {
					seen[s] = struct{}{}
					merged = append(merged, s)
				}
			}
		}
		slices.Sort(merged)
		out := make([]scheme.Expr, len(merged))
		for i, s := range merged {
			out[i] = scheme.NewString(s)
		}
		return scheme.MakeList(out...), nil
	}))

	scheme.Primitive(env, "editor-prioritize-string", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		items, err := exprToStringList("editor-prioritize-string", args[0])
		if err != nil {
			return nil, err
		}
		sym := ""
		if s, ok := args[1].(*scheme.String); ok {
			sym = string(s.Chars())
		}
		if sym == "" {
			return args[0], nil
		}
		idx := -1
		for i, item := range items {
			if item == sym {
				idx = i
				break
			}
		}
		if idx <= 0 {
			return args[0], nil
		}
		out := make([]scheme.Expr, 0, len(items))
		out = append(out, scheme.NewString(sym))
		for i, item := range items {
			if i != idx {
				out = append(out, scheme.NewString(item))
			}
		}
		return scheme.MakeList(out...), nil
	})

	scheme.Primitive(env, "editor-describe-function", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		name, err := expectString("editor-describe-function", args[0])
		if err != nil {
			if sym, ok := args[0].(scheme.Symbol); ok {
				name = sym.Name()
			} else {
				return nil, err
			}
		}
		info := scheme.InspectBinding(a.env, name)
		typeMap := loadStdlibTypeSpecs()

		typeStr := "Dynamic (untyped Scheme; accepts any Scheme values)"
		acceptsStr := "Dynamic (no static type constraint; accepts any Scheme values)"
		if spec, ok := typeMap[name]; ok {
			typeStr = spec.Signature
			acceptsStr = spec.Accepts
		} else if info.InferredSig != "" {
			typeStr = info.InferredSig + " (inferred from bytecode)"
			acceptsStr = "Inferred signature " + info.InferredSig
		} else if info.Kind == "built-in primitive" && info.Arity >= 0 {
			acceptsStr = fmt.Sprintf("Dynamic Scheme values (%d fixed argument(s))", info.Arity)
		} else if info.Kind == "built-in primitive" {
			acceptsStr = "Dynamic / variadic Scheme values"
		}

		sourceFile, lineNum, docStr := resolveFunctionLocation(a, info)
		sourceStr := sourceFile
		if sourceFile != "" && lineNum > 0 {
			sourceStr = sourceFile + ":" + strconv.Itoa(lineNum)
		}

		paramExprs := make([]scheme.Expr, 0, len(info.Params))
		for _, p := range info.Params {
			paramExprs = append(paramExprs, scheme.NewString(p))
		}

		return scheme.MakeList(
			scheme.Cons(scheme.NewSymbol("name"), scheme.NewString(info.Name)),
			scheme.Cons(scheme.NewSymbol("kind"), scheme.NewString(info.Kind)),
			scheme.Cons(scheme.NewSymbol("callable"), scheme.Truth(info.Callable)),
			scheme.Cons(scheme.NewSymbol("signature"), scheme.NewString(formatCallSignature(info))),
			scheme.Cons(scheme.NewSymbol("params"), scheme.MakeList(paramExprs...)),
			scheme.Cons(scheme.NewSymbol("arity"), scheme.Integer(info.Arity)),
			scheme.Cons(scheme.NewSymbol("has-rest"), scheme.Truth(info.HasRest)),
			scheme.Cons(scheme.NewSymbol("type"), scheme.NewString(typeStr)),
			scheme.Cons(scheme.NewSymbol("accepts"), scheme.NewString(acceptsStr)),
			scheme.Cons(scheme.NewSymbol("source"), scheme.NewString(sourceStr)),
			scheme.Cons(scheme.NewSymbol("source-file"), scheme.NewString(sourceFile)),
			scheme.Cons(scheme.NewSymbol("source-line"), scheme.Integer(lineNum)),
			scheme.Cons(scheme.NewSymbol("doc"), scheme.NewString(docStr)),
		), nil
	})

	scheme.Primitive(env, "editor-goto-source!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		file, err := expectString("editor-goto-source!", args[0])
		if err != nil {
			return nil, err
		}
		line, err := expectInt("editor-goto-source!", args[1])
		if err != nil {
			return nil, err
		}
		if file == "" {
			a.session.SetMessage("No source file available")
			return scheme.Boolean(false), nil
		}
		if a.session.FloatBufferVisible() {
			a.session.CloseFloatBuffer()
		}

		var targetBuf *editor.Buffer
		// 1. Check already-open buffers matching exact name or path.
		for _, b := range a.session.Buffers() {
			if b != nil && (b.Name() == file || b.Path() == file || b.Name() == "*stdlib:"+file+"*") {
				a.session.SwitchBuffer(b.Name())
				_, _ = a.callSchemeFunc("editor-init-mode!", nil, a.stepBudget)
				targetBuf = b
				break
			}
		}
		// 2. Try opening from disk if present.
		if targetBuf == nil {
			if diskPath := resolveDiskSourcePath(a, file); diskPath != "" {
				if opened, openErr := a.findOrOpenBuffer(diskPath); openErr == nil {
					targetBuf = opened
				}
			}
		}
		// 3. Fallback to embedded stdlib read-only buffer.
		if targetBuf == nil && strings.HasPrefix(file, "stdlib/") {
			if data, readErr := scheme.ReadStdlibFile(file); readErr == nil {
				bufName := "*stdlib:" + file + "*"
				b := editor.NewBuffer(bufName, string(data))
				b.SetReadOnly(true)
				a.session.AddBuffer(b)
				_, _ = a.callSchemeFunc("editor-init-mode!", nil, a.stepBudget)
				a.setBufferSyntaxMode(b, a.detectBufferMode(b))
				targetBuf = b
			}
		}
		if targetBuf == nil {
			a.session.SetMessage("Source file not found: " + file)
			return scheme.Boolean(false), nil
		}

		a.setBufferSyntaxMode(targetBuf, a.detectBufferMode(targetBuf))
		if line < 1 {
			line = 1
		}
		lineIdx := line - 1
		if lc := targetBuf.LineCount(); lc > 0 && lineIdx >= lc {
			lineIdx = lc - 1
		}
		off := targetBuf.LineStartOffset(lineIdx)
		targetBuf.SetPoint(off)
		if w := a.session.ActiveWindow(); w != nil && w.Buffer == targetBuf {
			w.Point = off
		}
		a.refreshParenHighlights()
		a.recenterActiveWindow(targetBuf)
		a.session.SetMessage(fmt.Sprintf("Jumped to %s:%d", file, line))
		return scheme.Boolean(true), nil
	})
}
