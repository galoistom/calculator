package editorapp

import (
	"context"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"calculator/editor"
	"calculator/internal/scheme"
)

type autoCompleteState struct {
	active       bool
	manual       bool
	navigated    bool
	inMinibuffer bool
	buf          *editor.Buffer
	prefixStart  int
	prefix       string
	items        []editor.LSPCompletionItem
	selected     int
}

func (a *EditorApp) registerCompletionPrimitives() {
	env := a.env
	okVal := scheme.NewSymbol("ok")
	scheme.Primitive(env, "editor-complete-at-point!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.completeAtPoint(false)
		return okVal, nil
	})
	scheme.Primitive(env, "editor-set-auto-complete!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		on := scheme.IsTrue(args[0])
		a.autoCompEnabled = on
		if !on {
			a.autoCompClose()
		}
		return scheme.Truth(a.autoCompEnabled), nil
	})
	scheme.Primitive(env, "editor-auto-complete?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.autoCompEnabled), nil
	})
}

func isCompletionIdentChar(r rune, schemeMode bool) bool {
	if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
		return true
	}
	if schemeMode {
		switch r {
		case '-', '!', '?', '*', '+', '/', '<', '>', '=', ':', '.', '&', '%', '$', '@':
			return true
		}
	}
	return false
}

func isSchemeLikeMode(mode string) bool {
	return mode == "scheme-mode" || mode == "lisp-mode"
}

func isAutoCompleteExcludedMode(mode string) bool {
	switch mode {
	case "dired-mode", "magit-mode", "bufed-mode",
		"help-mode", "messages-mode", "occur-mode", "compilation-mode", "diff-mode":
		return true
	default:
		return false
	}
}

func completionPrefixAt(buf *editor.Buffer, pt int, schemeMode bool) (int, string) {
	if buf == nil || pt <= 0 {
		return pt, ""
	}
	return completionPrefixAtText(buf.Text(), pt, schemeMode)
}

func completionPrefixAtText(text string, pt int, schemeMode bool) (int, string) {
	if pt <= 0 {
		return pt, ""
	}
	if pt > len(text) {
		pt = len(text)
	}
	start := pt
	for start > 0 {
		r, sz := utf8.DecodeLastRuneInString(text[:start])
		if r == utf8.RuneError && sz == 0 {
			break
		}
		if !isCompletionIdentChar(r, schemeMode) {
			break
		}
		start -= sz
	}
	return start, text[start:pt]
}

type tokenCandidate struct {
	word string
	dist int
	src  string // "buf", "other", "scm"
}

func scanBufferTokens(text string, cursorOff int, schemeMode bool, src string, seen map[string]int, out []tokenCandidate) []tokenCandidate {
	n := len(text)
	i := 0
	for i < n {
		r, sz := utf8.DecodeRuneInString(text[i:])
		if isCompletionIdentChar(r, schemeMode) {
			start := i
			i += sz
			for i < n {
				r2, sz2 := utf8.DecodeRuneInString(text[i:])
				if !isCompletionIdentChar(r2, schemeMode) {
					break
				}
				i += sz2
			}
			word := text[start:i]
			// Skip pure numbers and single-char punctuation.
			if len(word) >= 2 && !isAllDigits(word) {
				d := start - cursorOff
				if d < 0 {
					d = -d
				}
				if prevIdx, ok := seen[word]; ok {
					if d < out[prevIdx].dist {
						out[prevIdx].dist = d
					}
				} else {
					seen[word] = len(out)
					out = append(out, tokenCandidate{word: word, dist: d, src: src})
				}
			}
		} else {
			i += sz
		}
	}
	return out
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return len(s) > 0
}

func (a *EditorApp) gatherLocalCompletions(buf *editor.Buffer, pt int, prefix, mode string, manual bool) []editor.LSPCompletionItem {
	schemeMode := isSchemeLikeMode(mode)
	seen := make(map[string]int)
	var raw []tokenCandidate

	// 1. Current buffer tokens (nearest to point first).
	if buf != nil {
		raw = scanBufferTokens(buf.Text(), pt, schemeMode, "", seen, raw)
	}

	// 2. Other open buffers.
	for _, ob := range a.session.Buffers() {
		if ob == nil || ob == buf {
			continue
		}
		name := ob.Name()
		if strings.HasPrefix(name, "*") {
			continue
		}
		raw = scanBufferTokens(ob.Text(), 1_000_000, schemeMode, name, seen, raw)
	}

	// 3. Scheme environment symbols in Scheme/Lisp modes.
	if schemeMode && a.env != nil {
		for _, sym := range a.env.BoundNames() {
			if len(sym) < 2 {
				continue
			}
			if _, ok := seen[sym]; !ok {
				seen[sym] = len(raw)
				raw = append(raw, tokenCandidate{word: sym, dist: 2_000_000, src: "scm"})
			}
		}
	}

	lowerPrefix := strings.ToLower(prefix)
	type scored struct {
		item  editor.LSPCompletionItem
		tier  int // 0=exact prefix, 1=case-insensitive prefix, 2=fuzzy
		dist  int
		label string
	}
	var matches []scored
	for _, tc := range raw {
		if tc.word == prefix {
			continue
		}
		if prefix == "" {
			if !manual {
				continue
			}
			matches = append(matches, scored{
				item:  editor.LSPCompletionItem{Label: tc.word, Detail: tc.src},
				tier:  0,
				dist:  tc.dist,
				label: tc.word,
			})
			continue
		}
		if strings.HasPrefix(tc.word, prefix) {
			matches = append(matches, scored{
				item:  editor.LSPCompletionItem{Label: tc.word, Detail: tc.src},
				tier:  0,
				dist:  tc.dist,
				label: tc.word,
			})
		} else if strings.HasPrefix(strings.ToLower(tc.word), lowerPrefix) {
			matches = append(matches, scored{
				item:  editor.LSPCompletionItem{Label: tc.word, Detail: tc.src},
				tier:  1,
				dist:  tc.dist,
				label: tc.word,
			})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].tier != matches[j].tier {
			return matches[i].tier < matches[j].tier
		}
		if matches[i].dist != matches[j].dist {
			return matches[i].dist < matches[j].dist
		}
		if len(matches[i].label) != len(matches[j].label) {
			return len(matches[i].label) < len(matches[j].label)
		}
		return matches[i].label < matches[j].label
	})

	limit := min(len(matches), 100)
	items := make([]editor.LSPCompletionItem, limit)
	for i := 0; i < limit; i++ {
		items[i] = matches[i].item
	}
	return items
}

func (a *EditorApp) completeAtPoint(auto bool) {
	buf := a.session.ActiveBuffer()
	if !a.canCompleteActiveBuffer(buf) || a.session.Minibuffer().Active {
		a.autoCompClose()
		return
	}
	mode := a.detectBufferMode(buf)
	if auto && isAutoCompleteExcludedMode(mode) {
		a.autoCompClose()
		return
	}
	if mode == "eshell-mode" {
		a.completeEshellAtPoint(buf, auto)
		return
	}
	pt := buf.Point()
	prefixStart, prefix := completionPrefixAt(buf, pt, isSchemeLikeMode(mode))
	if auto && utf8.RuneCountInString(prefix) < 2 {
		a.autoCompClose()
		return
	}
	if !auto && prefix == "" {
		// Allow manual completion with empty prefix if there are candidates.
	}

	items := a.gatherLocalCompletions(buf, pt, prefix, mode, !auto)
	hasLSP := false
	if a.lsp != nil && buf.Path() != "" {
		_, _, _, _, err := a.activeLSPTarget()
		hasLSP = (err == nil)
	}

	if len(items) == 0 && !hasLSP {
		a.autoCompClose()
		if !auto {
			a.session.SetMessage("No completions")
		}
		return
	}

	// Single immediate match on manual trigger when no LSP is augmenting it.
	if !auto && !hasLSP && len(items) == 1 {
		a.applyAutoCompletionItem(buf, prefixStart, pt, items[0], "")
		a.autoCompClose()
		return
	}

	if len(items) > 0 {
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

	if hasLSP {
		rev := buf.Revision()
		line, col := buf.OffsetToLineCol(pt)
		pos := editor.LSPPosition{Line: line, Character: col}
		path := buf.Path()
		a.launchLSPRequest("auto-complete", func(ctx context.Context) func() {
			lspItems, reqErr := a.lsp.Completion(ctx, mode, path, pos)
			enc := a.lsp.PositionEncoding(mode, path)
			return func() {
				if reqErr != nil || len(lspItems) == 0 {
					return
				}
				if a.session.ActiveBuffer() != buf || buf.Revision() != rev || buf.Point() != pt {
					return
				}
				merged := mergeCompletionItems(lspItems, items, prefix)
				if len(merged) == 0 {
					return
				}
				if !auto && len(merged) == 1 {
					a.applyAutoCompletionItem(buf, prefixStart, pt, merged[0], enc)
					a.autoCompClose()
					return
				}
				a.autoComp = &autoCompleteState{
					active:      true,
					manual:      !auto,
					navigated:   false,
					buf:         buf,
					prefixStart: prefixStart,
					prefix:      prefix,
					items:       merged,
					selected:    0,
				}
				a.autoCompRefreshFloat()
			}
		})
	}
}

func mergeCompletionItems(lspItems, localItems []editor.LSPCompletionItem, prefix string) []editor.LSPCompletionItem {
	lowerPrefix := strings.ToLower(prefix)
	seen := make(map[string]struct{}, len(lspItems)+len(localItems))
	out := make([]editor.LSPCompletionItem, 0, len(lspItems)+len(localItems))
	for _, it := range lspItems {
		if it.Label == "" || it.Label == prefix {
			continue
		}
		if prefix != "" && !strings.HasPrefix(strings.ToLower(it.Label), lowerPrefix) {
			continue
		}
		if _, ok := seen[it.Label]; !ok {
			seen[it.Label] = struct{}{}
			out = append(out, it)
		}
	}
	for _, it := range localItems {
		if _, ok := seen[it.Label]; !ok {
			seen[it.Label] = struct{}{}
			out = append(out, it)
		}
	}
	if len(out) > 100 {
		out = out[:100]
	}
	return out
}

func (a *EditorApp) autoCompRefreshFloat() {
	st := a.autoComp
	if st == nil || !st.active || len(st.items) == 0 {
		a.autoCompClose()
		return
	}
	lines := make([]string, len(st.items))
	for i, it := range st.items {
		if it.Detail != "" {
			lines[i] = it.Label + "  (" + it.Detail + ")"
		} else {
			lines[i] = it.Label
		}
	}
	if st.inMinibuffer {
		mb := a.session.Minibuffer()
		mb.PopupOpen = true
		mb.PopupItems = lines
		mb.PopupIndex = st.selected
		mb.PopupSearch = st.prefix
		return
	}
	fw := &editor.FloatWindow{
		Title:        "Completions",
		Lines:        lines,
		Anchor:       editor.FloatAnchorCursor,
		AutoCursor:   true,
		Border:       true,
		MaxWidth:     52,
		MaxHeight:    10,
		PadX:         1,
		HasSelection: true,
		Selected:     st.selected,
	}
	a.session.SetFloat(fw)
	a.session.SetFloatSelected(st.selected)
}

func (a *EditorApp) autoCompClose() {
	if a.autoComp != nil && a.autoComp.active {
		inMb := a.autoComp.inMinibuffer
		a.autoComp = nil
		if inMb {
			mb := a.session.Minibuffer()
			if mb != nil {
				mb.PopupOpen = false
				mb.PopupItems = nil
				mb.PopupIndex = 0
				mb.PopupSearch = ""
			}
		} else {
			a.session.ClearFloat()
		}
		return
	}
	a.autoComp = nil
}

func (a *EditorApp) autoCompMove(delta int) {
	st := a.autoComp
	if st == nil || !st.active || len(st.items) == 0 {
		return
	}
	n := len(st.items)
	st.selected = (st.selected + delta%n + n) % n
	st.navigated = true
	if st.inMinibuffer {
		if mb := a.session.Minibuffer(); mb != nil {
			mb.PopupIndex = st.selected
		}
		return
	}
	a.session.SetFloatSelected(st.selected)
}

func (a *EditorApp) applyAutoCompletionItem(buf *editor.Buffer, prefixStart, pt int, item editor.LSPCompletionItem, enc string) {
	if buf == nil || buf.ReadOnly() {
		return
	}
	if item.TextEdit != nil && enc != "" {
		if _, ok := editor.ApplyLSPCompletionItem(buf, pt, item, enc); ok {
			if w := a.session.ActiveWindow(); w != nil && w.Buffer == buf {
				w.Point = buf.Point()
			}
			a.lspSyncBufferNow(buf)
			return
		}
	}
	insertText := item.InsertText
	if insertText == "" {
		insertText = item.Label
	}
	buf.Delete(prefixStart, pt-prefixStart)
	buf.Insert(prefixStart, insertText)
	newPt := prefixStart + len(insertText)
	buf.SetPoint(newPt)
	if w := a.session.ActiveWindow(); w != nil && w.Buffer == buf {
		w.Point = newPt
	}
	a.lspSyncBufferNow(buf)
}

func (a *EditorApp) autoCompAccept() {
	st := a.autoComp
	if st == nil || !st.active || len(st.items) == 0 {
		a.autoCompClose()
		return
	}
	item := st.items[min(st.selected, len(st.items)-1)]
	if st.inMinibuffer {
		prefixStart := st.prefixStart
		a.autoCompClose()
		a.applyMinibufferCompletionItem(prefixStart, item)
		return
	}
	buf := st.buf
	prefixStart := st.prefixStart
	pt := buf.Point()
	enc := ""
	if a.lsp != nil && buf.Path() != "" {
		enc = a.lsp.PositionEncoding(a.detectBufferMode(buf), buf.Path())
	}
	a.autoCompClose()
	a.applyAutoCompletionItem(buf, prefixStart, pt, item, enc)
}

func (a *EditorApp) applyMinibufferCompletionItem(prefixStart int, item editor.LSPCompletionItem) {
	mb := a.session.Minibuffer()
	if mb == nil || !mb.Active {
		return
	}
	insertText := item.InsertText
	if insertText == "" {
		insertText = item.Label
	}
	cur := mb.Cursor
	if cur < prefixStart {
		cur = prefixStart
	}
	if prefixStart > len(mb.Input) {
		prefixStart = len(mb.Input)
	}
	if cur > len(mb.Input) {
		cur = len(mb.Input)
	}
	mb.Input = mb.Input[:prefixStart] + insertText + mb.Input[cur:]
	mb.Cursor = prefixStart + len(insertText)
}

func (a *EditorApp) isSimpleMinibufferActive() bool {
	if a.env == nil || !a.session.Minibuffer().Active {
		return false
	}
	v, err := a.env.Lookup("editor-simple-mb-active")
	return err == nil && scheme.IsTrue(v)
}

func (a *EditorApp) simpleMinibufferMode() string {
	switch a.simpleMinibufferCategory() {
	case "eval":
		return "scheme-mode"
	case "compile", "grep", "shell":
		return "eshell-mode"
	}
	if buf := a.session.ActiveBuffer(); buf != nil {
		return a.detectBufferMode(buf)
	}
	return "text-mode"
}

func (a *EditorApp) completeInMinibuffer(auto bool) {
	if !a.isSimpleMinibufferActive() {
		a.autoCompClose()
		return
	}
	mb := a.session.Minibuffer()
	cat := a.simpleMinibufferCategory()
	mode := a.simpleMinibufferMode()
	buf := a.session.ActiveBuffer()
	pt := 0
	if buf != nil {
		pt = buf.Point()
	}
	var prefixStart int
	var prefix string
	var items []editor.LSPCompletionItem
	if cat == "compile" || cat == "grep" || cat == "shell" {
		prefixStart, prefix, items = a.completeCommandMinibuffer(cat, mb.Input, mb.Cursor, auto)
		if len(items) == 0 {
			if !auto {
				a.session.SetMessage("No completions")
			}
			a.autoCompClose()
			return
		}
	} else {
		prefixStart, prefix = completionPrefixAtText(mb.Input, mb.Cursor, isSchemeLikeMode(mode))
		if auto && utf8.RuneCountInString(prefix) < 2 {
			a.autoCompClose()
			return
		}
		items = a.gatherLocalCompletions(buf, pt, prefix, mode, !auto)
	}
	if len(items) == 0 {
		a.autoCompClose()
		return
	}
	if !auto && len(items) == 1 {
		a.autoCompClose()
		a.applyMinibufferCompletionItem(prefixStart, items[0])
		return
	}
	a.autoComp = &autoCompleteState{
		active:       true,
		manual:       !auto,
		navigated:    false,
		inMinibuffer: true,
		buf:          buf,
		prefixStart:  prefixStart,
		prefix:       prefix,
		items:        items,
		selected:     0,
	}
	a.autoCompRefreshFloat()
}

func (a *EditorApp) autoCompHandleKey(key string) bool {
	if a.isSimpleMinibufferActive() {
		st := a.autoComp
		if st != nil && st.active && st.inMinibuffer {
			switch key {
			case "C-n":
				a.autoCompMove(1)
				return true
			case "C-p":
				a.autoCompMove(-1)
				return true
			case "TAB":
				a.autoCompAccept()
				return true
			case "RET":
				if st.navigated {
					a.autoCompAccept()
					return true
				}
				a.autoCompClose()
				return false
			case "C-g", "ESC":
				a.autoCompClose()
				return true
			}
			return false
		}
		if key == "M-/" || key == "TAB" || key == "M-TAB" || key == "C-M-i" {
			a.completeInMinibuffer(false)
			return true
		}
		return false
	}

	st := a.autoComp
	if st == nil || !st.active {
		return false
	}
	if a.session.Minibuffer().Active || a.session.ActiveBuffer() != st.buf {
		a.autoCompClose()
		return false
	}
	switch key {
	case "C-n", "DOWN":
		a.autoCompMove(1)
		return true
	case "C-p", "UP":
		a.autoCompMove(-1)
		return true
	case "TAB":
		a.autoCompAccept()
		return true
	case "RET":
		if st.navigated {
			a.autoCompAccept()
			return true
		}
		a.autoCompClose()
		return false
	case "C-g", "ESC":
		a.autoCompClose()
		return true
	}
	return false
}

func isAutoCompleteTriggerKey(key string) bool {
	if key == "DEL" || key == "BACKSPACE" {
		return true
	}
	if utf8.RuneCountInString(key) != 1 {
		return false
	}
	r, _ := utf8.DecodeRuneInString(key)
	return isCompletionIdentChar(r, true)
}

func (a *EditorApp) autoCompAfterKey(key string, preRev uint64, prePt int, preBuf *editor.Buffer, preMbActive bool, preMbInput string) {
	if !a.autoCompEnabled {
		a.autoCompClose()
		return
	}
	if isManualCompletionKey(key) {
		return
	}
	if a.session.Minibuffer().Active {
		if preMbActive && a.isSimpleMinibufferActive() {
			mb := a.session.Minibuffer()
			cat := a.simpleMinibufferCategory()
			trig := isAutoCompleteTriggerKey(key)
			if cat == "compile" || cat == "grep" || cat == "shell" {
				trig = isShellAutoCompleteTriggerKey(key)
			}
			if mb.Input != preMbInput && trig {
				a.completeInMinibuffer(true)
				return
			}
			if !trig {
				a.autoCompClose()
			}
			return
		}
		a.autoCompClose()
		return
	}
	buf := a.session.ActiveBuffer()
	if buf == nil || buf != preBuf || !a.canCompleteActiveBuffer(buf) {
		a.autoCompClose()
		return
	}
	if a.detectBufferMode(buf) == "eshell-mode" {
		if (buf.Revision() != preRev || buf.Point() != prePt) && isShellAutoCompleteTriggerKey(key) {
			a.completeAtPoint(true)
			return
		}
		if !isShellAutoCompleteTriggerKey(key) {
			a.autoCompClose()
		}
		return
	}
	if buf.Revision() == preRev {
		// Cursor moved or non-editing command ran: dismiss active completion popup
		// unless we just opened it manually via complete-at-point.
		if a.autoComp != nil && a.autoComp.active && buf.Point() != prePt {
			a.autoCompClose()
		}
		return
	}
	if !isAutoCompleteTriggerKey(key) {
		a.autoCompClose()
		return
	}
	a.completeAtPoint(true)
}
