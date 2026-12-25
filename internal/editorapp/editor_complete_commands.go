package editorapp

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"calculator/editor"
	"calculator/internal/scheme"
)

func isManualCompletionKey(key string) bool {
	switch key {
	case "TAB", "M-/", "M-TAB", "C-M-i":
		return true
	default:
		return false
	}
}

func isShellAutoCompleteTriggerKey(key string) bool {
	if isAutoCompleteTriggerKey(key) {
		return true
	}
	switch key {
	case "/", "$", ".", "-", "_", "@", ":", "+", "=", "~", "{":
		return true
	default:
		return false
	}
}

func (a *EditorApp) canCompleteActiveBuffer(buf *editor.Buffer) bool {
	if buf == nil || buf.ReadOnly() {
		return false
	}
	if a.session.FloatBufferVisible() {
		return a.detectBufferMode(buf) == "eshell-mode"
	}
	return true
}

func (a *EditorApp) simpleMinibufferCategory() string {
	if a.env == nil {
		return ""
	}
	v, err := a.env.Lookup("editor-simple-mb-category")
	if err != nil {
		return ""
	}
	if sym, ok := v.(scheme.Symbol); ok {
		return strings.TrimPrefix(sym.Print(), "'")
	}
	return ""
}

func (a *EditorApp) minibufferHistory(cat string) []string {
	if a.env == nil || cat == "" {
		return nil
	}
	v, err := a.env.Lookup("editor-minibuffer-histories")
	if err != nil {
		return nil
	}
	target := scheme.NewSymbol(cat)
	cur := v
	for {
		pair, ok := cur.(*scheme.Pair)
		if !ok || pair == nil {
			break
		}
		if entry, ok := pair.Car().(*scheme.Pair); ok && entry != nil && entry.Car() == target {
			var out []string
			hcur := entry.Cdr()
			for {
				hp, ok := hcur.(*scheme.Pair)
				if !ok || hp == nil {
					break
				}
				if s, ok := hp.Car().(*scheme.String); ok && s != nil {
					if str := s.Print(); str != "" {
						out = append(out, str)
					}
				}
				hcur = hp.Cdr()
			}
			return out
		}
		cur = pair.Cdr()
	}
	return nil
}

func completionInsertText(item editor.LSPCompletionItem) string {
	if item.InsertText != "" {
		return item.InsertText
	}
	return item.Label
}

func longestCommonCompletionPrefix(items []editor.LSPCompletionItem) string {
	if len(items) == 0 {
		return ""
	}
	lcp := completionInsertText(items[0])
	for _, it := range items[1:] {
		cand := completionInsertText(it)
		n := len(lcp)
		if len(cand) < n {
			n = len(cand)
		}
		i := 0
		for i < n && lcp[i] == cand[i] {
			i++
		}
		for i > 0 && !utf8.RuneStart(lcp[i-1]) && !utf8.ValidString(lcp[:i]) {
			i--
		}
		for i > 0 && !utf8.ValidString(lcp[:i]) {
			i--
		}
		lcp = lcp[:i]
		if lcp == "" {
			return ""
		}
	}
	return lcp
}

func replaceBufferRange(sess *editor.Session, buf *editor.Buffer, start, end int, rep string) int {
	if buf == nil {
		return start
	}
	if start < 0 {
		start = 0
	}
	if end < start {
		end = start
	}
	if end > buf.Len() {
		end = buf.Len()
	}
	if end > start {
		buf.Delete(start, end-start)
	}
	if rep != "" {
		buf.Insert(start, rep)
	}
	newPt := start + len(rep)
	buf.SetPoint(newPt)
	if w := sess.ActiveWindow(); w != nil && w.Buffer == buf {
		w.Point = newPt
	}
	return newPt
}

// eshellInlineSchemePrefix checks if the trailing part of eshell input is inside
// an unclosed Scheme '(' S-expression, returning its start offset and symbol prefix.
func eshellInlineSchemePrefix(input string) (relStart int, prefix string, ok bool) {
	depth := 0
	inStr := false
	escaped := false
	for i := 0; i < len(input); i++ {
		ch := input[i]
		if inStr {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inStr = false
			}
			continue
		}
		switch ch {
		case '"':
			inStr = true
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		}
	}
	if depth <= 0 || inStr {
		return 0, "", false
	}
	relStart, prefix = completionPrefixAtText(input, len(input), true)
	return relStart, prefix, true
}

func (a *EditorApp) finishBufferCompletion(buf *editor.Buffer, pt, prefixStart int, prefix string, items []editor.LSPCompletionItem, auto bool) {
	if len(items) == 0 {
		if !auto {
			a.session.SetMessage("No completions")
		}
		a.autoCompClose()
		return
	}
	if auto && len(items) == 1 && completionInsertText(items[0]) == prefix {
		a.autoCompClose()
		return
	}
	if !auto && len(items) == 1 {
		replaceBufferRange(a.session, buf, prefixStart, pt, completionInsertText(items[0]))
		a.autoCompClose()
		return
	}
	if !auto && len(items) > 1 {
		lcp := longestCommonCompletionPrefix(items)
		if len(lcp) > len(prefix) && strings.HasPrefix(lcp, prefix) {
			pt = replaceBufferRange(a.session, buf, prefixStart, pt, lcp)
			prefix = lcp
		}
	}
	a.autoComp = &autoCompleteState{
		active:      true,
		manual:      !auto,
		navigated:   false,
		buf:         buf,
		prefixStart: prefixStart,
		prefix:      prefix,
		items:       items,
		selected:    0,
	}
	a.autoCompRefreshFloat()
}

func (a *EditorApp) completeEshellAtPoint(buf *editor.Buffer, auto bool) {
	es := a.getOrCreateEshell(buf, "")
	if es == nil {
		a.autoCompClose()
		return
	}
	pt := buf.Point()
	promptOff := es.PromptOffset()
	if pt < promptOff || pt > buf.Len() {
		a.autoCompClose()
		return
	}
	input := buf.ReadAt(promptOff, pt-promptOff)

	if relStart, pfx, ok := eshellInlineSchemePrefix(input); ok {
		if auto && utf8.RuneCountInString(pfx) < 2 {
			a.autoCompClose()
			return
		}
		items := a.gatherLocalCompletions(buf, pt, pfx, "scheme-mode", !auto)
		a.finishBufferCompletion(buf, pt, promptOff+relStart, pfx, items, auto)
		return
	}

	pfx, items := es.CompleteTokenRich(input)
	if !strings.ContainsAny(input, " \t;|&") && !strings.ContainsAny(pfx, `/\$`) && (!auto || utf8.RuneCountInString(pfx) >= 2) {
		seen := make(map[string]struct{}, len(items)+8)
		for _, it := range items {
			seen[it.Label] = struct{}{}
		}
		var histItems []editor.LSPCompletionItem
		for _, h := range es.HistoryNewestFirst() {
			if strings.HasPrefix(h, input) {
				if _, dup := seen[h]; !dup {
					seen[h] = struct{}{}
					histItems = append(histItems, editor.LSPCompletionItem{
						Label:  h,
						Detail: "history",
						Kind:   1,
					})
					if len(histItems) >= 8 {
						break
					}
				}
			}
		}
		if len(histItems) > 0 {
			items = append(histItems, items...)
		}
	}

	if auto {
		triggerEnv := strings.HasPrefix(pfx, "$")
		triggerPath := strings.ContainsAny(pfx, `/\`) || strings.HasPrefix(pfx, ".")
		if !triggerEnv && !triggerPath && utf8.RuneCountInString(pfx) < 2 {
			a.autoCompClose()
			return
		}
	}

	prefixStart := pt - len(pfx)
	if prefixStart < promptOff {
		prefixStart = promptOff
	}
	a.finishBufferCompletion(buf, pt, prefixStart, pfx, items, auto)
}

func (a *EditorApp) completeCommandMinibuffer(cat, input string, cursor int, auto bool) (prefixStart int, prefix string, items []editor.LSPCompletionItem) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(input) {
		cursor = len(input)
	}
	head := input[:cursor]
	lastBreak := strings.LastIndexAny(head, " \t;|&")
	isFirstCmd := false
	tokenStart := 0
	if lastBreak < 0 {
		tokenStart = 0
		prefix = head
		isFirstCmd = true
	} else {
		tokenStart = lastBreak + 1
		prefix = head[tokenStart:]
		before := strings.TrimSpace(head[:tokenStart])
		isFirstCmd = before == "" || strings.HasSuffix(before, "|") || strings.HasSuffix(before, ";") || strings.HasSuffix(before, "&")
	}

	if auto {
		triggerEnv := strings.HasPrefix(prefix, "$")
		triggerPath := strings.ContainsAny(prefix, `/\`) || strings.HasPrefix(prefix, ".")
		if !triggerEnv && !triggerPath && utf8.RuneCountInString(prefix) < 2 {
			return tokenStart, prefix, nil
		}
	}

	projDir := a.projectRoot()
	bufDir := a.resolveCommandDir("")

	seen := make(map[string]struct{}, 64)
	addItem := func(item editor.LSPCompletionItem) {
		if item.Label == "" {
			return
		}
		if _, dup := seen[item.Label]; dup {
			return
		}
		seen[item.Label] = struct{}{}
		items = append(items, item)
	}

	// 1. Minibuffer history matching current input prefix.
	for _, h := range a.minibufferHistory(cat) {
		if tokenStart == 0 {
			if strings.HasPrefix(h, prefix) {
				addItem(editor.LSPCompletionItem{Label: h, Detail: "history", Kind: 1})
			}
		} else if strings.HasPrefix(h, head) && len(h) >= tokenStart {
			tail := h[tokenStart:]
			if strings.HasPrefix(tail, prefix) && tail != "" {
				addItem(editor.LSPCompletionItem{Label: tail, Detail: "history", Kind: 1})
			}
		}
	}

	// 2. Build / grep / shell presets at command position.
	if isFirstCmd && !strings.ContainsAny(prefix, `/\$`) {
		for _, preset := range commandPresetsForProject(cat, projDir) {
			if strings.HasPrefix(preset.Label, prefix) {
				addItem(preset)
			}
		}
	}

	// 3. Environment variable completion ($VAR or ${VAR}).
	if strings.HasPrefix(prefix, "$") {
		for _, it := range editor.CompleteEnvVars(prefix) {
			addItem(it)
		}
	} else {
		// 4. Tool subcommands, targets, and common flags after first word.
		if !isFirstCmd {
			cmdName := extractSegmentCommand(head)
			for _, sub := range commandArgCompletions(cmdName, projDir, bufDir, prefix) {
				if strings.HasPrefix(sub.Label, prefix) {
					addItem(sub)
				}
			}
		}

		// 5. Files & directories relative to project root (and buffer dir if distinct).
		if projDir != "" {
			for _, it := range editor.CompleteDirPaths(projDir, prefix) {
				addItem(it)
			}
		}
		if bufDir != "" && bufDir != projDir {
			for _, it := range editor.CompleteDirPaths(bufDir, prefix) {
				addItem(it)
			}
		}

		// 6. Executable binaries from $PATH at command position.
		if isFirstCmd && !strings.ContainsAny(prefix, `/\`) {
			for _, cmd := range editor.EshellPathCommands() {
				if strings.HasPrefix(cmd, prefix) {
					addItem(editor.LSPCompletionItem{Label: cmd, Detail: "$PATH", Kind: 3})
				}
			}
		}
	}

	if auto && len(items) == 1 && completionInsertText(items[0]) == prefix {
		return tokenStart, prefix, nil
	}

	if !auto && len(items) > 1 {
		lcp := longestCommonCompletionPrefix(items)
		if len(lcp) > len(prefix) && strings.HasPrefix(lcp, prefix) {
			mb := a.session.Minibuffer()
			mb.Input = mb.Input[:tokenStart] + lcp + mb.Input[cursor:]
			mb.Cursor = tokenStart + len(lcp)
			prefix = lcp
		}
	}

	return tokenStart, prefix, items
}

func extractSegmentCommand(head string) string {
	segStart := strings.LastIndexAny(head, ";|&")
	if segStart >= 0 {
		head = head[segStart+1:]
	}
	fields := strings.Fields(head)
	if len(fields) == 0 {
		return ""
	}
	return filepath.Base(fields[0])
}

func commandPresetsForProject(cat, projDir string) []editor.LSPCompletionItem {
	switch cat {
	case "grep":
		return []editor.LSPCompletionItem{
			{Label: "rg -n ", Detail: "grep", Kind: 3},
			{Label: "grep -nH -e ", Detail: "grep", Kind: 3},
			{Label: "git grep -n ", Detail: "grep", Kind: 3},
		}
	case "shell":
		var items []editor.LSPCompletionItem
		for _, preset := range commandPresetsForProject("compile", projDir) {
			items = append(items, preset)
		}
		return items
	}

	var items []editor.LSPCompletionItem
	if projDir == "" {
		return items
	}
	for _, tgt := range readMakefileTargets(projDir) {
		items = append(items, editor.LSPCompletionItem{
			Label:  "make " + tgt,
			Detail: "Makefile",
			Kind:   3,
		})
	}
	if fileExists(filepath.Join(projDir, "go.mod")) || fileExists(filepath.Join(projDir, "go.work")) {
		items = append(items,
			editor.LSPCompletionItem{Label: "go test ./...", Detail: "Go", Kind: 3},
			editor.LSPCompletionItem{Label: "go test -v ./...", Detail: "Go", Kind: 3},
			editor.LSPCompletionItem{Label: "go build ./...", Detail: "Go", Kind: 3},
			editor.LSPCompletionItem{Label: "go vet ./...", Detail: "Go", Kind: 3},
		)
	}
	for _, script := range readPackageJSONScripts(projDir) {
		items = append(items, editor.LSPCompletionItem{
			Label:  "npm run " + script,
			Detail: "npm script",
			Kind:   3,
		})
	}
	if fileExists(filepath.Join(projDir, "Cargo.toml")) {
		items = append(items,
			editor.LSPCompletionItem{Label: "cargo test", Detail: "Cargo", Kind: 3},
			editor.LSPCompletionItem{Label: "cargo build", Detail: "Cargo", Kind: 3},
			editor.LSPCompletionItem{Label: "cargo check", Detail: "Cargo", Kind: 3},
			editor.LSPCompletionItem{Label: "cargo clippy", Detail: "Cargo", Kind: 3},
		)
	}
	if fileExists(filepath.Join(projDir, "pyproject.toml")) {
		items = append(items,
			editor.LSPCompletionItem{Label: "pytest", Detail: "Python", Kind: 3},
			editor.LSPCompletionItem{Label: "uv run pytest", Detail: "Python", Kind: 3},
		)
	}
	if fileExists(filepath.Join(projDir, "CMakeLists.txt")) {
		items = append(items,
			editor.LSPCompletionItem{Label: "cmake --build build", Detail: "CMake", Kind: 3},
		)
	}
	return items
}

func commandArgCompletions(cmdName, projDir, bufDir, prefix string) []editor.LSPCompletionItem {
	var items []editor.LSPCompletionItem
	switch cmdName {
	case "make", "gmake", "bmake":
		for _, tgt := range readMakefileTargets(projDir) {
			items = append(items, editor.LSPCompletionItem{Label: tgt, Detail: "Makefile target", Kind: 12})
		}
		if bufDir != "" && bufDir != projDir {
			for _, tgt := range readMakefileTargets(bufDir) {
				items = append(items, editor.LSPCompletionItem{Label: tgt, Detail: "Makefile target", Kind: 12})
			}
		}
		if strings.HasPrefix(prefix, "-") {
			for _, fl := range []string{"-k", "-j", "-n", "-B", "-C"} {
				items = append(items, editor.LSPCompletionItem{Label: fl, Detail: "flag", Kind: 14})
			}
		}
	case "go":
		for _, sub := range []string{"test", "build", "run", "vet", "fmt", "mod", "generate", "doc", "tool", "install"} {
			items = append(items, editor.LSPCompletionItem{Label: sub, Detail: "go subcmd", Kind: 3})
		}
		if strings.HasPrefix(prefix, "-") {
			for _, fl := range []string{"-v", "-race", "-count=1", "-run", "-tags", "-o", "-mod=readonly"} {
				items = append(items, editor.LSPCompletionItem{Label: fl, Detail: "flag", Kind: 14})
			}
		}
		items = append(items, editor.LSPCompletionItem{Label: "./...", Detail: "Go pkgs", Kind: 19})
	case "npm", "pnpm", "yarn", "bun":
		for _, sub := range []string{"run", "test", "build", "install", "exec"} {
			items = append(items, editor.LSPCompletionItem{Label: sub, Detail: cmdName, Kind: 3})
		}
		for _, script := range readPackageJSONScripts(projDir) {
			items = append(items, editor.LSPCompletionItem{Label: script, Detail: "script", Kind: 12})
		}
	case "cargo":
		for _, sub := range []string{"test", "build", "check", "run", "clippy", "fmt", "doc", "clean"} {
			items = append(items, editor.LSPCompletionItem{Label: sub, Detail: "cargo", Kind: 3})
		}
		if strings.HasPrefix(prefix, "-") {
			for _, fl := range []string{"--release", "--all-targets", "--workspace", "-p"} {
				items = append(items, editor.LSPCompletionItem{Label: fl, Detail: "flag", Kind: 14})
			}
		}
	case "git":
		for _, sub := range []string{"status", "diff", "log", "grep", "show", "branch", "rev-parse"} {
			items = append(items, editor.LSPCompletionItem{Label: sub, Detail: "git", Kind: 3})
		}
	case "rg", "grep", "ag":
		if strings.HasPrefix(prefix, "-") {
			for _, fl := range []string{"-n", "-i", "-H", "-r", "-e", "-l", "-F", "--type"} {
				items = append(items, editor.LSPCompletionItem{Label: fl, Detail: "flag", Kind: 14})
			}
		}
	}
	return items
}

func readMakefileTargets(dir string) []string {
	if dir == "" {
		return nil
	}
	for _, name := range []string{"GNUmakefile", "Makefile", "makefile"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		seen := make(map[string]struct{})
		var targets []string
		sc := bufio.NewScanner(strings.NewReader(string(data)))
		for sc.Scan() {
			line := sc.Text()
			if line == "" || line[0] == '\t' || line[0] == '#' || line[0] == '.' {
				continue
			}
			colon := strings.IndexByte(line, ':')
			if colon <= 0 {
				continue
			}
			// Ignore variable assignments like FOO := bar.
			if colon+1 < len(line) && line[colon+1] == '=' {
				continue
			}
			lhs := strings.TrimSpace(line[:colon])
			if lhs == "" || strings.ContainsAny(lhs, "$=%()") {
				continue
			}
			for _, tok := range strings.Fields(lhs) {
				if tok == "" || strings.HasPrefix(tok, ".") || strings.ContainsAny(tok, "$%()") {
					continue
				}
				if _, dup := seen[tok]; !dup {
					seen[tok] = struct{}{}
					targets = append(targets, tok)
				}
			}
		}
		sort.Strings(targets)
		return targets
	}
	return nil
}

func readPackageJSONScripts(dir string) []string {
	if dir == "" {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		return nil
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil || len(pkg.Scripts) == 0 {
		return nil
	}
	scripts := make([]string, 0, len(pkg.Scripts))
	for name := range pkg.Scripts {
		if name != "" {
			scripts = append(scripts, name)
		}
	}
	sort.Strings(scripts)
	return scripts
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
