package editorapp

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"calculator/editor"
	"calculator/internal/scheme"
)

const (
	lspRefsBufName   = "*LSP References*"
	lspDiagsBufName  = "*LSP Diagnostics*"
	lspHoverBufName  = "*LSP Hover*"
	lspLogBufName    = "*LSP Log*"
	lspDefaultTimout = 10 * time.Second
)

type lspXrefEntry struct {
	path string
	line int // 0-based
	col  int // 0-based UTF-16/negotiated column or rune col? Store byte/rune col safely via line+runeCol.
}

type lspCompletionState struct {
	active   bool
	buf      *editor.Buffer
	bufRev   uint64
	point    int
	encoding string
	mode     string
	allItems []editor.LSPCompletionItem
	filtered []editor.LSPCompletionItem
	selected int
	query    string
}

func (a *EditorApp) initLSP(autoStart bool) {
	a.autoStartLSP = autoStart
	a.lspSyncedRev = make(map[*editor.Buffer]uint64)
	a.lspReqGen = make(map[string]uint64)
	a.lsp = editor.NewLSPManager(a.onLSPEvent)
	a.session.LSPStatus = a.lspBufferStatus
}

// Close shuts down active LSP servers, background compilation processes, and eshell sessions.
func (a *EditorApp) Close() {
	if a == nil {
		return
	}
	a.closeMathPreviewState()
	a.closeSchemeTimers()
	a.closeSchemeProcs()
	if a.lsp != nil {
		a.lsp.StopAll()
	}
	a.compileMu.Lock()
	cp := a.compileProc
	a.compileProc = nil
	a.compileMu.Unlock()
	if cp != nil {
		cp.Kill()
	}
	a.eshellMu.Lock()
	eshells := make([]*editor.EshellSession, 0, len(a.eshellSessions))
	for _, es := range a.eshellSessions {
		eshells = append(eshells, es)
	}
	a.eshellSessions = make(map[*editor.Buffer]*editor.EshellSession)
	a.eshellMu.Unlock()
	for _, es := range eshells {
		if es != nil {
			es.SaveHistory()
			es.Interrupt()
		}
	}
}

// WaitLSPIdle blocks until all pending async LSP requests finish and drains queued UI events.
func (a *EditorApp) WaitLSPIdle(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() {
		a.lspWG.Wait()
		close(done)
	}()
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	select {
	case <-done:
		a.session.DrainEvents()
		return true
	case <-time.After(timeout):
		a.session.DrainEvents()
		return false
	}
}

func (a *EditorApp) onLSPEvent(ev editor.LSPEvent) {
	a.session.PostEvent(func() {
		switch ev.Kind {
		case "message":
			if ev.Message != "" {
				a.session.SetMessage(ev.Message)
			}
		case "status":
			if strings.HasPrefix(ev.Message, "failed:") {
				a.session.SetMessage("LSP " + ev.Message)
			}
		case "exit":
			if ev.Err != nil {
				a.session.SetMessage("LSP exited: " + ev.Err.Error())
			}
		case "diagnostics":
			// Trigger immediate redraw via PostEvent so underline spans and mode-line counts update live.
		}
	})
}

func (a *EditorApp) lspBufferStatus(buf *editor.Buffer) string {
	if a.lsp == nil || buf == nil || buf.Path() == "" {
		return ""
	}
	mode := a.detectBufferMode(buf)
	return a.lsp.BufferStatus(mode, buf.Path())
}

func (a *EditorApp) lspAutoStartEnabled() bool {
	if !a.autoStartLSP {
		return false
	}
	if v, err := a.env.Lookup("lsp-auto-start"); err == nil {
		return scheme.IsTrue(v)
	}
	return true
}

func (a *EditorApp) lspNotifyOpen(buf *editor.Buffer) {
	if a.lsp == nil || buf == nil || buf.Path() == "" {
		return
	}
	mode := a.detectBufferMode(buf)
	if a.lspAutoStartEnabled() {
		_ = a.lsp.EnsureStarted(mode, buf.Path())
	}
	a.lsp.DidOpen(mode, buf.Path(), buf.Text())
	a.lspSyncedRev[buf] = buf.Revision()
}

func (a *EditorApp) lspCheckBufferChange(buf *editor.Buffer) {
	if a.lsp == nil || buf == nil || buf.Path() == "" {
		return
	}
	rev := buf.Revision()
	prev, seen := a.lspSyncedRev[buf]
	if seen && rev == prev {
		return
	}
	a.lspSyncedRev[buf] = rev
	mode := a.detectBufferMode(buf)
	a.lsp.DidChange(mode, buf.Path(), buf.Text(), 150*time.Millisecond)
}

func (a *EditorApp) lspSyncBufferNow(buf *editor.Buffer) {
	if a.lsp == nil || buf == nil || buf.Path() == "" {
		return
	}
	a.lspSyncedRev[buf] = buf.Revision()
	mode := a.detectBufferMode(buf)
	a.lsp.DidChange(mode, buf.Path(), buf.Text(), 0)
}

func (a *EditorApp) lspNotifySave(buf *editor.Buffer) {
	if a.lsp == nil || buf == nil || buf.Path() == "" {
		return
	}
	mode := a.detectBufferMode(buf)
	a.lspSyncedRev[buf] = buf.Revision()
	a.lsp.DidSave(mode, buf.Path(), buf.Text())
}

func (a *EditorApp) lspNotifyRevert(buf *editor.Buffer) {
	a.lspSyncBufferNow(buf)
}

func (a *EditorApp) lspNotifyClose(buf *editor.Buffer) {
	if a.lsp == nil || buf == nil || buf.Path() == "" {
		return
	}
	mode := a.detectBufferMode(buf)
	a.lsp.DidClose(mode, buf.Path())
	delete(a.lspSyncedRev, buf)
}

func (a *EditorApp) nextLSPGen(kind string) uint64 {
	a.lspMu.Lock()
	a.lspReqGen[kind]++
	gen := a.lspReqGen[kind]
	a.lspMu.Unlock()
	return gen
}

func (a *EditorApp) isLSPGenCurrent(kind string, gen uint64) bool {
	a.lspMu.Lock()
	cur := a.lspReqGen[kind]
	a.lspMu.Unlock()
	return cur == gen
}

func (a *EditorApp) activeLSPTarget() (*editor.Buffer, string, string, editor.LSPPosition, error) {
	buf := a.session.ActiveBuffer()
	if buf == nil || buf.Path() == "" {
		return nil, "", "", editor.LSPPosition{}, fmt.Errorf("Buffer is not visiting a file")
	}
	mode := a.detectBufferMode(buf)
	if _, ok := a.lsp.ServerConfig(mode); !ok {
		return nil, "", "", editor.LSPPosition{}, editor.ErrLSPNoServer
	}
	if err := a.lsp.EnsureStarted(mode, buf.Path()); err != nil {
		return nil, "", "", editor.LSPPosition{}, err
	}
	a.lsp.DidOpen(mode, buf.Path(), buf.Text())
	a.lspSyncBufferNow(buf)
	enc := a.lsp.PositionEncoding(mode, buf.Path())
	pos := editor.BufferOffsetToLSPPosition(buf, buf.Point(), enc)
	return buf, mode, buf.Path(), pos, nil
}

func (a *EditorApp) launchLSPRequest(kind string, fn func(ctx context.Context) func()) {
	gen := a.nextLSPGen(kind)
	a.lspWG.Add(1)
	go func() {
		defer a.lspWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), lspDefaultTimout)
		defer cancel()
		apply := fn(ctx)
		if apply == nil {
			return
		}
		a.session.PostEvent(func() {
			if !a.isLSPGenCurrent(kind, gen) {
				return
			}
			apply()
		})
	}()
}

func (a *EditorApp) findOrOpenBuffer(path string) (*editor.Buffer, error) {
	canon := editor.CanonicalLSPPath(path)
	for _, b := range a.session.Buffers() {
		if b.Path() != "" && editor.CanonicalLSPPath(b.Path()) == canon {
			a.session.SwitchBuffer(b.Name())
			_, _ = a.callSchemeFunc("editor-init-mode!", nil, a.stepBudget)
			a.lspNotifyOpen(b)
			return b, nil
		}
	}
	buf, err := a.session.OpenFile(canon)
	if err != nil {
		return nil, err
	}
	a.fileStamps[buf] = editor.StatFileStamp(buf.Path())
	_, _ = a.callSchemeFunc("editor-init-mode!", nil, a.stepBudget)
	a.lspNotifyOpen(buf)
	return buf, nil
}

func (a *EditorApp) recenterActiveWindow(buf *editor.Buffer) {
	if buf == nil {
		return
	}
	w := a.session.ActiveWindow()
	if w == nil || w.Buffer != buf {
		return
	}
	w.Point = buf.Point()
	curLine := buf.OffsetToLine(w.Point)
	vh := a.activeViewportHeight()
	maxTop := max(0, buf.LineCount()-vh)
	top := curLine - vh/2
	if top < 0 {
		top = 0
	}
	if top > maxTop {
		top = maxTop
	}
	w.ScrollTop = top
	w.EnsureCursorVisible(a.session.ShowModeLine, a.session.PagerMode)
	a.session.Frame().ScrollLine = w.ScrollTop
	a.session.Frame().ScrollCol = w.ScrollLeft
}

func (a *EditorApp) jumpToLSPLocation(loc editor.LSPLocation, encoding string) error {
	targetPath := editor.FileURIToPath(loc.URI)
	if targetPath == "" {
		return fmt.Errorf("invalid location URI: %s", loc.URI)
	}
	buf, err := a.findOrOpenBuffer(targetPath)
	if err != nil {
		return err
	}
	off := editor.LSPPositionToBufferOffset(buf, loc.Range.Start, encoding)
	buf.ClearMark()
	buf.SetPoint(off)
	a.recenterActiveWindow(buf)
	a.refreshParenHighlights()
	return nil
}

func (a *EditorApp) pushXrefMark(buf *editor.Buffer) {
	if buf == nil || buf.Path() == "" {
		return
	}
	line, col := buf.OffsetToLineCol(buf.Point())
	a.lspXrefStack = append(a.lspXrefStack, lspXrefEntry{
		path: editor.CanonicalLSPPath(buf.Path()),
		line: line,
		col:  col,
	})
	if len(a.lspXrefStack) > 64 {
		a.lspXrefStack = a.lspXrefStack[len(a.lspXrefStack)-64:]
	}
}

func (a *EditorApp) lspPopXrefMark() bool {
	if len(a.lspXrefStack) == 0 {
		a.session.SetMessage("Marker stack is empty")
		return false
	}
	entry := a.lspXrefStack[len(a.lspXrefStack)-1]
	a.lspXrefStack = a.lspXrefStack[:len(a.lspXrefStack)-1]
	buf, err := a.findOrOpenBuffer(entry.path)
	if err != nil {
		a.session.SetMessage("LSP pop mark error: " + err.Error())
		return false
	}
	off := buf.LineColToOffset(entry.line, entry.col)
	buf.ClearMark()
	buf.SetPoint(off)
	a.recenterActiveWindow(buf)
	a.refreshParenHighlights()
	a.session.SetMessage(fmt.Sprintf("Returned to %s:%d:%d", filepath.Base(entry.path), entry.line+1, entry.col+1))
	return true
}

func (a *EditorApp) openLSPResultBuffer(bufName, syntaxMode, content string) *editor.Buffer {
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
	b := editor.NewBuffer(bufName, content)
	b.SetReadOnly(true)
	b.SetPoint(0)
	a.session.AddBuffer(b)
	a.setBufferSyntaxMode(b, syntaxMode)
	_, _ = a.callSchemeFunc("lsp-enter-info-mode!", nil, a.stepBudget)
	return b
}

func lspFormatHoverText(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			continue
		}
		out = append(out, line)
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func (a *EditorApp) lspRequestHover() {
	_, mode, path, pos, err := a.activeLSPTarget()
	if err != nil {
		a.session.SetMessage("LSP hover: " + err.Error())
		return
	}
	a.session.SetMessage("LSP hover...")
	a.launchLSPRequest("hover", func(ctx context.Context) func() {
		hover, reqErr := a.lsp.Hover(ctx, mode, path, pos)
		return func() {
			if reqErr != nil {
				a.session.SetMessage("LSP hover error: " + reqErr.Error())
				return
			}
			if hover == nil || strings.TrimSpace(hover.Contents) == "" {
				a.session.SetMessage("No hover info")
				return
			}
			formatted := lspFormatHoverText(hover.Contents)
			lines := strings.Split(formatted, "\n")
			if len(lines) <= 2 && utf8.RuneCountInString(formatted) <= 120 {
				oneLine := strings.Join(lines, " | ")
				a.session.SetMessage(oneLine)
				return
			}
			a.openLSPResultBuffer(lspHoverBufName, "markdown-mode", formatted+"\n")
			a.session.SetMessage("Opened " + lspHoverBufName + " (q to close)")
		}
	})
}

func (a *EditorApp) formatLocationSnippet(loc editor.LSPLocation, encoding string) string {
	path := editor.FileURIToPath(loc.URI)
	if path == "" {
		return loc.URI
	}
	snippet := ""
	canon := editor.CanonicalLSPPath(path)
	for _, b := range a.session.Buffers() {
		if b.Path() != "" && editor.CanonicalLSPPath(b.Path()) == canon {
			if loc.Range.Start.Line >= 0 && loc.Range.Start.Line < b.LineCount() {
				snippet = strings.TrimSpace(b.Line(loc.Range.Start.Line))
			}
			break
		}
	}
	if snippet == "" {
		if data, err := os.ReadFile(canon); err == nil {
			lines := strings.Split(string(data), "\n")
			if loc.Range.Start.Line >= 0 && loc.Range.Start.Line < len(lines) {
				snippet = strings.TrimSpace(lines[loc.Range.Start.Line])
			}
		}
	}
	lineNum := loc.Range.Start.Line + 1
	colNum := 1
	if snippet != "" {
		// Use rune column for ParseErrorLine jump consistency.
		if dataLine, ok := a.lineTextForPath(canon, loc.Range.Start.Line); ok {
			byteOff := editor.LineLSPColToByteOffset(dataLine, loc.Range.Start.Character, encoding)
			colNum = utf8.RuneCountInString(dataLine[:byteOff]) + 1
		}
		return fmt.Sprintf("%s:%d:%d: %s", canon, lineNum, colNum, snippet)
	}
	return fmt.Sprintf("%s:%d:%d:", canon, lineNum, colNum)
}

func (a *EditorApp) lineTextForPath(canon string, lineIdx int) (string, bool) {
	if lineIdx < 0 {
		return "", false
	}
	for _, b := range a.session.Buffers() {
		if b.Path() != "" && editor.CanonicalLSPPath(b.Path()) == canon {
			if lineIdx < b.LineCount() {
				return b.Line(lineIdx), true
			}
			return "", false
		}
	}
	if data, err := os.ReadFile(canon); err == nil {
		lines := strings.Split(string(data), "\n")
		if lineIdx < len(lines) {
			return lines[lineIdx], true
		}
	}
	return "", false
}

func (a *EditorApp) lspRequestDefinition() {
	originBuf, mode, path, pos, err := a.activeLSPTarget()
	if err != nil {
		a.session.SetMessage("LSP definition: " + err.Error())
		return
	}
	a.session.SetMessage("LSP definition...")
	a.launchLSPRequest("definition", func(ctx context.Context) func() {
		locs, reqErr := a.lsp.Definition(ctx, mode, path, pos)
		enc := a.lsp.PositionEncoding(mode, path)
		return func() {
			if reqErr != nil {
				a.session.SetMessage("LSP definition error: " + reqErr.Error())
				return
			}
			if len(locs) == 0 {
				a.session.SetMessage("No definition found")
				return
			}
			a.pushXrefMark(originBuf)
			if len(locs) == 1 {
				if jErr := a.jumpToLSPLocation(locs[0], enc); jErr != nil {
					a.session.SetMessage("LSP definition jump error: " + jErr.Error())
					return
				}
				target := filepath.Base(editor.FileURIToPath(locs[0].URI))
				a.session.SetMessage(fmt.Sprintf("%s:%s", target, editor.FormatLSPLineCol(locs[0].Range.Start)))
				return
			}
			var sb strings.Builder
			sb.WriteString("LSP Definitions\n\n")
			for _, loc := range locs {
				sb.WriteString(a.formatLocationSnippet(loc, enc))
				sb.WriteByte('\n')
			}
			a.openLSPResultBuffer(lspRefsBufName, "compilation-mode", sb.String())
			a.session.SetMessage(fmt.Sprintf("%d definitions (RET to jump, q to close)", len(locs)))
		}
	})
}

func (a *EditorApp) lspRequestReferences() {
	originBuf, mode, path, pos, err := a.activeLSPTarget()
	if err != nil {
		a.session.SetMessage("LSP references: " + err.Error())
		return
	}
	a.session.SetMessage("LSP references...")
	a.launchLSPRequest("references", func(ctx context.Context) func() {
		locs, reqErr := a.lsp.References(ctx, mode, path, pos, true)
		enc := a.lsp.PositionEncoding(mode, path)
		return func() {
			if reqErr != nil {
				a.session.SetMessage("LSP references error: " + reqErr.Error())
				return
			}
			if len(locs) == 0 {
				a.session.SetMessage("No references found")
				return
			}
			a.pushXrefMark(originBuf)
			var sb strings.Builder
			fmt.Fprintf(&sb, "LSP References (%d)\n\n", len(locs))
			for _, loc := range locs {
				sb.WriteString(a.formatLocationSnippet(loc, enc))
				sb.WriteByte('\n')
			}
			b := a.openLSPResultBuffer(lspRefsBufName, "compilation-mode", sb.String())
			if b.LineCount() > 2 {
				b.SetPoint(b.LineStartOffset(2))
				if w := a.session.ActiveWindow(); w != nil && w.Buffer == b {
					w.Point = b.Point()
				}
			}
			a.session.SetMessage(fmt.Sprintf("%d references (RET to jump, q to close)", len(locs)))
		}
	})
}

func (a *EditorApp) lspRequestCompletion() {
	buf, mode, path, pos, err := a.activeLSPTarget()
	if err != nil {
		a.completeAtPoint(false)
		return
	}
	if buf.ReadOnly() {
		a.session.SetMessage("Buffer is read-only")
		return
	}
	startRev := buf.Revision()
	startPt := buf.Point()
	a.session.SetMessage("LSP completing...")
	a.launchLSPRequest("completion", func(ctx context.Context) func() {
		items, reqErr := a.lsp.Completion(ctx, mode, path, pos)
		enc := a.lsp.PositionEncoding(mode, path)
		return func() {
			if reqErr != nil {
				a.session.SetMessage("LSP complete error: " + reqErr.Error())
				return
			}
			if len(items) == 0 {
				a.session.SetMessage("No completions")
				return
			}
			if a.session.ActiveBuffer() != buf || buf.Revision() != startRev || buf.Point() != startPt {
				a.session.SetMessage("Completion canceled (buffer changed)")
				return
			}
			if len(items) == 1 {
				if _, ok := editor.ApplyLSPCompletionItem(buf, startPt, items[0], enc); ok {
					if w := a.session.ActiveWindow(); w != nil && w.Buffer == buf {
						w.Point = buf.Point()
					}
					a.lspSyncBufferNow(buf)
					a.session.SetMessage("Completed: " + items[0].Label)
				}
				return
			}
			sort.SliceStable(items, func(i, j int) bool {
				si, sj := items[i].SortText, items[j].SortText
				if si == "" {
					si = items[i].Label
				}
				if sj == "" {
					sj = items[j].Label
				}
				return si < sj
			})
			a.lspComp = &lspCompletionState{
				active:   true,
				buf:      buf,
				bufRev:   startRev,
				point:    startPt,
				encoding: enc,
				mode:     mode,
				allItems: items,
				selected: 0,
				query:    "",
			}
			a.session.StartMinibuffer("LSP Complete: ", "", nil, nil)
			a.lspCompRefreshPopup()
		}
	})
}

func (a *EditorApp) lspCompRefreshPopup() {
	st := a.lspComp
	if st == nil || !st.active {
		return
	}
	if st.query == "" {
		st.filtered = st.allItems
	} else {
		keys := make([]string, len(st.allItems))
		byKey := make(map[string][]editor.LSPCompletionItem, len(st.allItems))
		for i, it := range st.allItems {
			k := it.FilterText
			if k == "" {
				k = it.Label
			}
			keys[i] = k
			byKey[k] = append(byKey[k], it)
		}
		ranked := fuzzyMatchMRU(keys, st.query, nil)
		used := make(map[string]int, len(ranked))
		filtered := make([]editor.LSPCompletionItem, 0, len(ranked))
		for _, k := range ranked {
			bucket := byKey[k]
			idx := used[k]
			if idx < len(bucket) {
				filtered = append(filtered, bucket[idx])
				used[k] = idx + 1
			}
		}
		st.filtered = filtered
	}
	if len(st.filtered) == 0 {
		st.selected = 0
	} else if st.selected < 0 {
		st.selected = len(st.filtered) - 1
	} else if st.selected >= len(st.filtered) {
		st.selected = 0
	}

	limit := min(len(st.filtered), 200)
	labels := make([]string, limit)
	for i := 0; i < limit; i++ {
		it := st.filtered[i]
		if it.Detail != "" {
			labels[i] = it.Label + "  " + it.Detail
		} else {
			labels[i] = it.Label
		}
	}
	mb := a.session.Minibuffer()
	mb.Input = st.query
	mb.Cursor = len(st.query)
	mb.PopupOpen = len(labels) > 0
	mb.PopupItems = labels
	mb.PopupIndex = st.selected
	mb.PopupSearch = st.query
}

func (a *EditorApp) lspCompClose() {
	a.lspComp = nil
	a.session.CancelMinibuffer()
}

func (a *EditorApp) lspCompHandleKey(key string) bool {
	st := a.lspComp
	if st == nil || !st.active {
		return false
	}
	switch key {
	case "C-g", "ESC":
		a.lspCompClose()
		a.session.SetMessage("Quit")
		return true
	case "C-n", "DOWN":
		if len(st.filtered) > 0 {
			st.selected = (st.selected + 1) % min(len(st.filtered), 200)
			a.lspCompRefreshPopup()
		}
		return true
	case "C-p", "UP":
		if len(st.filtered) > 0 {
			n := min(len(st.filtered), 200)
			st.selected = (st.selected - 1 + n) % n
			a.lspCompRefreshPopup()
		}
		return true
	case "RET", "TAB":
		if len(st.filtered) == 0 {
			a.lspCompClose()
			a.session.SetMessage("No matching completion")
			return true
		}
		item := st.filtered[min(st.selected, len(st.filtered)-1)]
		buf := st.buf
		rev := st.bufRev
		pt := st.point
		enc := st.encoding
		a.lspCompClose()
		if buf == nil || buf.Revision() != rev || buf.ReadOnly() {
			a.session.SetMessage("Buffer modified; retry completion")
			return true
		}
		if _, ok := editor.ApplyLSPCompletionItem(buf, pt, item, enc); ok {
			if w := a.session.ActiveWindow(); w != nil && w.Buffer == buf {
				w.Point = buf.Point()
			}
			a.lspSyncBufferNow(buf)
			a.session.SetMessage("Completed: " + item.Label)
		}
		return true
	case "DEL", "BACKSPACE":
		if len(st.query) > 0 {
			_, sz := utf8.DecodeLastRuneInString(st.query)
			st.query = st.query[:len(st.query)-sz]
			st.selected = 0
			a.lspCompRefreshPopup()
		}
		return true
	case "C-k":
		st.query = ""
		st.selected = 0
		a.lspCompRefreshPopup()
		return true
	default:
		if utf8.RuneCountInString(key) == 1 {
			r, _ := utf8.DecodeRuneInString(key)
			if r >= 0x20 && r != 0x7f {
				st.query += key
				st.selected = 0
				a.lspCompRefreshPopup()
				return true
			}
		}
	}
	return true
}

func (a *EditorApp) lspRequestFormat() {
	buf, mode, path, _, err := a.activeLSPTarget()
	if err != nil {
		a.session.SetMessage("LSP format: " + err.Error())
		return
	}
	if buf.ReadOnly() {
		a.session.SetMessage("Buffer is read-only")
		return
	}
	startRev := buf.Revision()
	oldLine, oldCol := buf.OffsetToLineCol(buf.Point())
	tabSize := a.session.TabWidth
	if tabSize <= 0 {
		tabSize = 4
	}
	insertSpaces := mode != "go-mode" && mode != "makefile-mode"
	a.session.SetMessage("LSP formatting...")
	a.launchLSPRequest("format", func(ctx context.Context) func() {
		edits, reqErr := a.lsp.Format(ctx, mode, path, tabSize, insertSpaces)
		enc := a.lsp.PositionEncoding(mode, path)
		return func() {
			if reqErr != nil {
				a.session.SetMessage("LSP format error: " + reqErr.Error())
				return
			}
			if buf.Revision() != startRev || buf.ReadOnly() {
				a.session.SetMessage("Format skipped (buffer changed)")
				return
			}
			if len(edits) == 0 {
				a.session.SetMessage("Already formatted")
				return
			}
			n := editor.ApplyLSPTextEdits(buf, edits, enc)
			newOff := buf.LineColToOffset(oldLine, oldCol)
			buf.SetPoint(newOff)
			if w := a.session.ActiveWindow(); w != nil && w.Buffer == buf {
				w.Point = newOff
			}
			a.lspSyncBufferNow(buf)
			a.session.SetMessage(fmt.Sprintf("Formatted (%d edit(s))", n))
		}
	})
}

type lspCodeActionState struct {
	actions []editor.LSPCodeAction
	mode    string
	path    string
	enc     string
}

var (
	lspAdvMu          sync.Mutex
	lspAdvCodeActions = make(map[*EditorApp]*lspCodeActionState)
)

func (a *EditorApp) applyLSPWorkspaceEdit(wsEdit *editor.LSPWorkspaceEdit, mode, path, enc string) (int, int, error) {
	if wsEdit == nil || len(wsEdit.Changes) == 0 {
		return 0, 0, nil
	}
	type editEntry struct {
		canon   string
		edits   []editor.LSPTextEdit
		openBuf *editor.Buffer
	}
	var closedEntries, openEntries []editEntry
	for uri, edits := range wsEdit.Changes {
		if len(edits) == 0 {
			continue
		}
		canon := editor.FileURIToPath(uri)
		if canon == "" {
			continue
		}
		var openBuf *editor.Buffer
		for _, b := range a.session.Buffers() {
			if b.Path() != "" && editor.CanonicalLSPPath(b.Path()) == canon {
				openBuf = b
				break
			}
		}
		entry := editEntry{canon: canon, edits: edits, openBuf: openBuf}
		if openBuf != nil {
			openEntries = append(openEntries, entry)
		} else {
			closedEntries = append(closedEntries, entry)
		}
	}
	sort.Slice(closedEntries, func(i, j int) bool { return closedEntries[i].canon < closedEntries[j].canon })
	sort.Slice(openEntries, func(i, j int) bool { return openEntries[i].canon < openEntries[j].canon })

	fileCount, editCount := 0, 0
	var diskChanged []string
	for _, entry := range closedEntries {
		info, statErr := os.Stat(entry.canon)
		if statErr != nil {
			if len(diskChanged) > 0 {
				a.lsp.NotifyFilesChanged(mode, path, diskChanged)
			}
			return fileCount, editCount, fmt.Errorf("reading %s: %w", filepath.Base(entry.canon), statErr)
		}
		data, readErr := os.ReadFile(entry.canon)
		if readErr != nil {
			if len(diskChanged) > 0 {
				a.lsp.NotifyFilesChanged(mode, path, diskChanged)
			}
			return fileCount, editCount, fmt.Errorf("reading %s: %w", filepath.Base(entry.canon), readErr)
		}
		updated := editor.ApplyLSPTextEditsToString(string(data), entry.edits, enc)
		if writeErr := os.WriteFile(entry.canon, []byte(updated), info.Mode().Perm()); writeErr != nil {
			if len(diskChanged) > 0 {
				a.lsp.NotifyFilesChanged(mode, path, diskChanged)
			}
			return fileCount, editCount, fmt.Errorf("writing %s: %w", filepath.Base(entry.canon), writeErr)
		}
		diskChanged = append(diskChanged, entry.canon)
		fileCount++
		editCount += len(entry.edits)
	}
	if len(diskChanged) > 0 {
		a.lsp.NotifyFilesChanged(mode, path, diskChanged)
	}
	for _, entry := range openEntries {
		if entry.openBuf.ReadOnly() {
			continue
		}
		n := editor.ApplyLSPTextEdits(entry.openBuf, entry.edits, enc)
		if w := a.session.ActiveWindow(); w != nil && w.Buffer == entry.openBuf {
			w.Point = entry.openBuf.Point()
		}
		a.lspSyncBufferNow(entry.openBuf)
		fileCount++
		editCount += n
	}
	return fileCount, editCount, nil
}

func (a *EditorApp) lspRequestRename(newName string) {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		a.session.SetMessage("Cancelled")
		return
	}
	buf, mode, path, pos, err := a.activeLSPTarget()
	if err != nil {
		a.session.SetMessage("LSP rename: " + err.Error())
		return
	}
	startRev := buf.Revision()
	a.session.SetMessage("LSP renaming...")
	a.launchLSPRequest("rename", func(ctx context.Context) func() {
		wsEdit, reqErr := a.lsp.Rename(ctx, mode, path, pos, newName)
		enc := a.lsp.PositionEncoding(mode, path)
		return func() {
			if reqErr != nil {
				a.session.SetMessage("LSP rename error: " + reqErr.Error())
				return
			}
			if buf.Revision() != startRev {
				a.session.SetMessage("Rename skipped (buffer changed)")
				return
			}
			if wsEdit == nil || len(wsEdit.Changes) == 0 {
				a.session.SetMessage("No rename edits returned")
				return
			}
			fileCount, editCount, applyErr := a.applyLSPWorkspaceEdit(wsEdit, mode, path, enc)
			if applyErr != nil {
				a.session.SetMessage("LSP rename failed " + applyErr.Error())
				return
			}
			a.session.SetMessage(fmt.Sprintf("Renamed across %d file(s) (%d edit(s))", fileCount, editCount))
		}
	})
}

func (a *EditorApp) lspRequestCodeAction() {
	buf, mode, path, pos, err := a.activeLSPTarget()
	if err != nil {
		a.session.SetMessage("LSP code action: " + err.Error())
		return
	}
	enc := a.lsp.PositionEncoding(mode, path)
	rng := editor.LSPRange{Start: pos, End: pos}
	if mk, ok := buf.Mark(); ok {
		pt := buf.Point()
		lo, hi := pt, mk
		if mk < pt {
			lo, hi = mk, pt
		}
		rng = editor.LSPRange{
			Start: editor.BufferOffsetToLSPPosition(buf, lo, enc),
			End:   editor.BufferOffsetToLSPPosition(buf, hi, enc),
		}
	}
	var diags []editor.LSPDiagnostic
	for _, d := range a.lsp.DiagnosticsForPath(path) {
		if d.Range.Start.Line <= rng.End.Line && d.Range.End.Line >= rng.Start.Line {
			diags = append(diags, d)
		}
	}
	a.session.SetMessage("LSP code actions...")
	a.launchLSPRequest("codeAction", func(ctx context.Context) func() {
		actions, reqErr := a.lsp.CodeActions(ctx, mode, path, rng, diags)
		return func() {
			if reqErr != nil {
				a.session.SetMessage("LSP code action error: " + reqErr.Error())
				return
			}
			if len(actions) == 0 {
				a.session.SetMessage("No code actions available")
				return
			}
			lspAdvMu.Lock()
			lspAdvCodeActions[a] = &lspCodeActionState{
				actions: actions,
				mode:    mode,
				path:    path,
				enc:     enc,
			}
			lspAdvMu.Unlock()

			entries := make([]scheme.Expr, 0, len(actions))
			for i, act := range actions {
				label := act.Title
				if act.Kind != "" {
					label = fmt.Sprintf("%s  [%s]", label, act.Kind)
				}
				entries = append(entries, scheme.MakeList(scheme.NewString(label), scheme.Integer(i)))
			}
			if _, callErr := a.callSchemeFunc("lsp-open-action-picker!", []scheme.Expr{scheme.MakeList(entries...)}, a.stepBudget); callErr != nil {
				a.session.SetMessage("LSP code action picker error: " + callErr.Error())
			}
		}
	})
}

func (a *EditorApp) lspApplyCodeAction(idx int) {
	lspAdvMu.Lock()
	st := lspAdvCodeActions[a]
	lspAdvMu.Unlock()
	if st == nil || idx < 0 || idx >= len(st.actions) {
		a.session.SetMessage("Invalid code action")
		return
	}
	act := st.actions[idx]
	if act.Edit != nil && len(act.Edit.Changes) > 0 {
		fileCount, editCount, err := a.applyLSPWorkspaceEdit(act.Edit, st.mode, st.path, st.enc)
		if err != nil {
			a.session.SetMessage("LSP code action failed " + err.Error())
			return
		}
		a.session.SetMessage(fmt.Sprintf("Applied %q (%d file(s), %d edit(s))", act.Title, fileCount, editCount))
		return
	}
	if act.Command != "" {
		a.session.SetMessage(fmt.Sprintf("Action %q requires server command %s", act.Title, act.Command))
		return
	}
	a.session.SetMessage("Code action has no workspace edit: " + act.Title)
}

func (a *EditorApp) lspRequestSignatureHelp() {
	_, mode, path, pos, err := a.activeLSPTarget()
	if err != nil {
		a.session.SetMessage("LSP signature help: " + err.Error())
		return
	}
	a.session.SetMessage("LSP signature help...")
	a.launchLSPRequest("signatureHelp", func(ctx context.Context) func() {
		sh, reqErr := a.lsp.SignatureHelp(ctx, mode, path, pos)
		return func() {
			if reqErr != nil {
				a.session.SetMessage("LSP signature help error: " + reqErr.Error())
				return
			}
			formatted := editor.FormatLSPSignatureHelp(sh)
			if strings.TrimSpace(formatted) == "" {
				a.session.SetMessage("No signature help")
				return
			}
			lines := strings.Split(formatted, "\n")
			if len(lines) <= 2 && utf8.RuneCountInString(formatted) <= 120 {
				a.session.SetMessage(strings.Join(lines, " | "))
				return
			}
			a.openLSPResultBuffer(lspHoverBufName, "markdown-mode", formatted+"\n")
			a.session.SetMessage("Opened " + lspHoverBufName + " (q to close)")
		}
	})
}

func (a *EditorApp) lspRequestWorkspaceSymbols(query string) {
	originBuf, mode, path, _, err := a.activeLSPTarget()
	if err != nil {
		a.session.SetMessage("LSP workspace symbols: " + err.Error())
		return
	}
	query = strings.TrimSpace(query)
	a.session.SetMessage("LSP workspace symbols...")
	a.launchLSPRequest("workspaceSymbols", func(ctx context.Context) func() {
		syms, reqErr := a.lsp.WorkspaceSymbols(ctx, mode, path, query)
		enc := a.lsp.PositionEncoding(mode, path)
		return func() {
			if reqErr != nil {
				a.session.SetMessage("LSP workspace symbols error: " + reqErr.Error())
				return
			}
			if len(syms) == 0 {
				a.session.SetMessage("No workspace symbols found")
				return
			}
			a.pushXrefMark(originBuf)
			entries := make([]scheme.Expr, 0, len(syms))
			for _, sym := range syms {
				targetPath := editor.FileURIToPath(sym.Location.URI)
				base := filepath.Base(targetPath)
				if base == "" {
					base = sym.Location.URI
				}
				name := sym.Name
				if sym.ContainerName != "" {
					name = sym.ContainerName + "." + name
				}
				pos := sym.Location.Range.Start
				label := fmt.Sprintf("%s  %s:%d", name, base, pos.Line+1)
				runeCol := 0
				if lineText, ok := a.lineTextForPath(targetPath, pos.Line); ok {
					bOff := editor.LineLSPColToByteOffset(lineText, pos.Character, enc)
					runeCol = utf8.RuneCountInString(lineText[:bOff])
				}
				entries = append(entries, scheme.MakeList(scheme.NewString(label), scheme.NewString(sym.Location.URI), scheme.Integer(pos.Line), scheme.Integer(runeCol)))
			}
			if _, callErr := a.callSchemeFunc("lsp-open-workspace-symbol-picker!", []scheme.Expr{scheme.MakeList(entries...)}, a.stepBudget); callErr != nil {
				var sb strings.Builder
				fmt.Fprintf(&sb, "LSP Workspace Symbols (%d)\n\n", len(syms))
				for _, sym := range syms {
					sb.WriteString(a.formatLocationSnippet(sym.Location, enc))
					sb.WriteByte('\n')
				}
				a.openLSPResultBuffer(lspRefsBufName, "compilation-mode", sb.String())
			}
		}
	})
}

func (a *EditorApp) lspJumpToURILineCol(uri string, line, runeCol int) bool {
	targetPath := editor.FileURIToPath(uri)
	if targetPath == "" {
		a.session.SetMessage("Invalid LSP location URI")
		return false
	}
	buf, err := a.findOrOpenBuffer(targetPath)
	if err != nil {
		a.session.SetMessage("LSP jump error: " + err.Error())
		return false
	}
	off := buf.LineColToOffset(max(0, line), max(0, runeCol))
	buf.ClearMark()
	buf.SetPoint(off)
	a.recenterActiveWindow(buf)
	a.refreshParenHighlights()
	a.session.SetMessage(fmt.Sprintf("%s:%d:%d", filepath.Base(targetPath), line+1, runeCol+1))
	return true
}

func (a *EditorApp) lspRequestDocumentSymbols() {
	_, mode, path, _, err := a.activeLSPTarget()
	if err != nil {
		a.session.SetMessage("LSP symbols: " + err.Error())
		return
	}
	a.session.SetMessage("LSP symbols...")
	a.launchLSPRequest("symbols", func(ctx context.Context) func() {
		syms, reqErr := a.lsp.DocumentSymbols(ctx, mode, path)
		enc := a.lsp.PositionEncoding(mode, path)
		return func() {
			if reqErr != nil {
				a.session.SetMessage("LSP symbols error: " + reqErr.Error())
				return
			}
			if len(syms) == 0 {
				a.session.SetMessage("No symbols found")
				return
			}
			items := make([]scheme.Expr, 0, len(syms))
			for _, sym := range syms {
				pos := sym.SelectionRange.Start
				label := fmt.Sprintf("%s  :%d", sym.Name, pos.Line+1)
				lineText, ok := a.lineTextForPath(editor.CanonicalLSPPath(path), pos.Line)
				runeCol := 0
				if ok {
					bOff := editor.LineLSPColToByteOffset(lineText, pos.Character, enc)
					runeCol = utf8.RuneCountInString(lineText[:bOff])
				}
				items = append(items, scheme.MakeList(scheme.NewString(label), scheme.Integer(pos.Line), scheme.Integer(runeCol)))
			}
			if _, callErr := a.callSchemeFunc("lsp-open-symbol-picker!", []scheme.Expr{scheme.MakeList(items...)}, a.stepBudget); callErr != nil {
				// Fallback to *LSP References* style listing if Scheme picker is unavailable.
				var sb strings.Builder
				canon := editor.CanonicalLSPPath(path)
				fmt.Fprintf(&sb, "LSP Symbols (%d)\n\n", len(syms))
				for _, sym := range syms {
					pos := sym.SelectionRange.Start
					fmt.Fprintf(&sb, "%s:%d:%d: %s\n", canon, pos.Line+1, pos.Character+1, sym.Name)
				}
				a.openLSPResultBuffer(lspRefsBufName, "compilation-mode", sb.String())
			}
		}
	})
}

func sortDiagnostics(diags []editor.LSPDiagnostic) {
	sort.SliceStable(diags, func(i, j int) bool {
		if diags[i].Range.Start.Line != diags[j].Range.Start.Line {
			return diags[i].Range.Start.Line < diags[j].Range.Start.Line
		}
		return diags[i].Range.Start.Character < diags[j].Range.Start.Character
	})
}

func (a *EditorApp) lspNextDiagnostic(delta int) {
	buf := a.session.ActiveBuffer()
	if buf == nil || buf.Path() == "" {
		a.session.SetMessage("Buffer is not visiting a file")
		return
	}
	diags := a.lsp.DiagnosticsForPath(buf.Path())
	if len(diags) == 0 {
		a.session.SetMessage("No diagnostics")
		return
	}
	sortDiagnostics(diags)
	mode := a.detectBufferMode(buf)
	enc := a.lsp.PositionEncoding(mode, buf.Path())
	pt := buf.Point()

	target := 0
	if delta >= 0 {
		found := false
		for i, d := range diags {
			if editor.LSPPositionToBufferOffset(buf, d.Range.Start, enc) > pt {
				target = i
				found = true
				break
			}
		}
		if !found {
			target = 0
		}
	} else {
		found := false
		for i := len(diags) - 1; i >= 0; i-- {
			if editor.LSPPositionToBufferOffset(buf, diags[i].Range.Start, enc) < pt {
				target = i
				found = true
				break
			}
		}
		if !found {
			target = len(diags) - 1
		}
	}
	d := diags[target]
	off := editor.LSPPositionToBufferOffset(buf, d.Range.Start, enc)
	buf.ClearMark()
	buf.SetPoint(off)
	a.recenterActiveWindow(buf)
	a.refreshParenHighlights()
	a.session.SetMessage(fmt.Sprintf("%d/%d %s", target+1, len(diags), editor.FormatLSPDiagnosticSummary(d)))
}

func (a *EditorApp) lspShowDiagnosticAtPoint() {
	buf := a.session.ActiveBuffer()
	if buf == nil || buf.Path() == "" {
		a.session.SetMessage("Buffer is not visiting a file")
		return
	}
	diags := a.lsp.DiagnosticsForPath(buf.Path())
	if len(diags) == 0 {
		a.session.SetMessage("No diagnostics")
		return
	}
	line := buf.OffsetToLine(buf.Point())
	var hits []string
	for _, d := range diags {
		if d.Range.Start.Line <= line && line <= d.Range.End.Line {
			hits = append(hits, editor.FormatLSPDiagnosticSummary(d))
		}
	}
	if len(hits) == 0 {
		a.session.SetMessage("No diagnostics on this line")
		return
	}
	a.session.SetMessage(strings.Join(hits, " | "))
}

func (a *EditorApp) lspOpenDiagnosticsBuffer() {
	all := a.lsp.AllDiagnostics()
	paths := make([]string, 0, len(all))
	total := 0
	for p, ds := range all {
		if len(ds) > 0 {
			paths = append(paths, p)
			total += len(ds)
		}
	}
	sort.Strings(paths)
	var sb strings.Builder
	fmt.Fprintf(&sb, "LSP Diagnostics (%d)\n\n", total)
	if total == 0 {
		sb.WriteString("No diagnostics reported.\n")
	} else {
		for _, p := range paths {
			ds := all[p]
			sortDiagnostics(ds)
			for _, d := range ds {
				fmt.Fprintf(&sb, "%s:%d:%d: %s\n", p, d.Range.Start.Line+1, d.Range.Start.Character+1, editor.FormatLSPDiagnosticSummary(d))
			}
		}
	}
	a.openLSPResultBuffer(lspDiagsBufName, "compilation-mode", sb.String())
	a.session.SetMessage(fmt.Sprintf("%d diagnostic(s) (RET to jump, q to close)", total))
}

func (a *EditorApp) lspOpenStatusBuffer() {
	statuses := a.lsp.Statuses()
	var sb strings.Builder
	sb.WriteString("=== LSP Status ===\n\n")
	if len(statuses) == 0 {
		sb.WriteString("No active LSP clients.\n")
	} else {
		for _, st := range statuses {
			fmt.Fprintf(&sb, "%s  %s  [%s]  root=%s  docs=%d  %dE %dW  enc=%s\n",
				st.Mode, st.Command, st.State, st.RootDir, st.OpenDocs, st.ErrorCount, st.WarnCount, st.Encoding)
			if st.LastError != "" {
				fmt.Fprintf(&sb, "  last error: %s\n", st.LastError)
			}
		}
	}
	if logText := strings.TrimSpace(a.lsp.LogText()); logText != "" {
		sb.WriteString("\n=== LSP Log ===\n")
		sb.WriteString(logText)
		sb.WriteByte('\n')
	}
	a.openLSPResultBuffer(lspLogBufName, "text-mode", sb.String())
	a.session.SetMessage("Opened " + lspLogBufName + " (q to close)")
}

func (a *EditorApp) lspJumpFromResultLine(bufName string) bool {
	buf := a.session.ActiveBuffer()
	if buf == nil {
		return false
	}
	if bufName != "" && buf.Name() != bufName {
		if target := a.session.FindBuffer(bufName); target != nil {
			buf = target
		}
	}
	lineIdx := buf.OffsetToLine(buf.Point())
	lineText := buf.Line(lineIdx)
	loc, ok := editor.ParseErrorLine(lineIdx, lineText, "")
	if !ok {
		a.session.SetMessage("No location on this line")
		return false
	}
	if len(a.session.Windows()) > 1 {
		a.session.OtherWindow(1)
	}
	targetBuf, err := a.findOrOpenBuffer(loc.File)
	if err != nil {
		a.session.SetMessage("LSP jump error: " + err.Error())
		return false
	}
	off := targetBuf.LineColToOffset(max(0, loc.Line-1), max(0, loc.Col-1))
	targetBuf.ClearMark()
	targetBuf.SetPoint(off)
	a.recenterActiveWindow(targetBuf)
	a.refreshParenHighlights()
	a.session.SetMessage(fmt.Sprintf("%s:%d:%d", filepath.Base(loc.File), loc.Line, loc.Col))
	return true
}

func (a *EditorApp) lspSymbolAtPoint() string {
	buf := a.session.ActiveBuffer()
	if buf == nil {
		return ""
	}
	pt := buf.Point()
	line := buf.OffsetToLine(pt)
	ls, le := buf.LineBounds(line)
	text := buf.ReadAt(ls, le-ls)
	rel := clampOffsetInt(pt-ls, len(text))
	isIdent := func(r rune) bool {
		return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
	}
	start := rel
	for start > 0 {
		r, sz := utf8.DecodeLastRuneInString(text[:start])
		if !isIdent(r) {
			break
		}
		start -= sz
	}
	end := rel
	for end < len(text) {
		r, sz := utf8.DecodeRuneInString(text[end:])
		if !isIdent(r) {
			break
		}
		end += sz
	}
	return text[start:end]
}

func clampOffsetInt(v, hi int) int {
	if v < 0 {
		return 0
	}
	if v > hi {
		return hi
	}
	return v
}

func (a *EditorApp) registerLSPPrimitives() {
	env := a.env
	okVal := scheme.NewSymbol("ok")
	varPrim := func(name string, fn func([]scheme.Expr) (scheme.Expr, error)) {
		env.Define(name, scheme.NewAction(name, fn))
	}

	scheme.Primitive(env, "lsp-register-server!", 5, func(args []scheme.Expr) (scheme.Expr, error) {
		mode, err := expectString("lsp-register-server!", args[0])
		if err != nil {
			return nil, err
		}
		langID, err := expectString("lsp-register-server!", args[1])
		if err != nil {
			return nil, err
		}
		cmd, err := expectString("lsp-register-server!", args[2])
		if err != nil {
			return nil, err
		}
		cmdArgs, err := exprToStringList("lsp-register-server!", args[3])
		if err != nil {
			return nil, err
		}
		markers, err := exprToStringList("lsp-register-server!", args[4])
		if err != nil {
			return nil, err
		}
		a.lsp.RegisterServer(editor.LSPServerConfig{
			Mode:        mode,
			LanguageID:  langID,
			Command:     cmd,
			Args:        cmdArgs,
			RootMarkers: markers,
		})
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-start!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil || buf.Path() == "" {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString("Buffer is not visiting a file")), nil
		}
		mode := a.detectBufferMode(buf)
		if err := a.lsp.Start(mode, buf.Path()); err != nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		a.lsp.DidOpen(mode, buf.Path(), buf.Text())
		a.lspSyncedRev[buf] = buf.Revision()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-stop!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil || buf.Path() == "" {
			return scheme.Boolean(false), nil
		}
		mode := a.detectBufferMode(buf)
		return scheme.Truth(a.lsp.Stop(mode, buf.Path())), nil
	})
	scheme.Primitive(env, "lsp-restart!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil || buf.Path() == "" {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString("Buffer is not visiting a file")), nil
		}
		mode := a.detectBufferMode(buf)
		if err := a.lsp.Restart(mode, buf.Path()); err != nil {
			return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error())), nil
		}
		a.lsp.DidOpen(mode, buf.Path(), buf.Text())
		a.lspSyncedRev[buf] = buf.Revision()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-status!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspOpenStatusBuffer()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-hover!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspRequestHover()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-definition!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspRequestDefinition()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-pop-mark!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.lspPopXrefMark()), nil
	})
	scheme.Primitive(env, "lsp-references!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspRequestReferences()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-complete!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspRequestCompletion()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-format!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspRequestFormat()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-rename!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		newName, err := expectString("lsp-rename!", args[0])
		if err != nil {
			return nil, err
		}
		a.lspRequestRename(newName)
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-symbols!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspRequestDocumentSymbols()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-code-action!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspRequestCodeAction()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-apply-action!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		idx, err := expectInt("lsp-apply-action!", args[0])
		if err != nil {
			return nil, err
		}
		a.lspApplyCodeAction(idx)
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-signature-help!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspRequestSignatureHelp()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-workspace-symbols!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		query, err := expectString("lsp-workspace-symbols!", args[0])
		if err != nil {
			return nil, err
		}
		a.lspRequestWorkspaceSymbols(query)
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-jump-location!", 3, func(args []scheme.Expr) (scheme.Expr, error) {
		uri, err := expectString("lsp-jump-location!", args[0])
		if err != nil {
			return nil, err
		}
		line, err := expectInt("lsp-jump-location!", args[1])
		if err != nil {
			return nil, err
		}
		col, err := expectInt("lsp-jump-location!", args[2])
		if err != nil {
			return nil, err
		}
		return scheme.Truth(a.lspJumpToURILineCol(uri, line, col)), nil
	})
	scheme.Primitive(env, "lsp-next-diagnostic!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspNextDiagnostic(1)
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-prev-diagnostic!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspNextDiagnostic(-1)
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-show-diagnostic!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspShowDiagnosticAtPoint()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-diagnostics-buffer!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspOpenDiagnosticsBuffer()
		return okVal, nil
	})
	scheme.Primitive(env, "lsp-jump-result-line!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		name, err := expectString("lsp-jump-result-line!", args[0])
		if err != nil {
			return nil, err
		}
		return scheme.Truth(a.lspJumpFromResultLine(name)), nil
	})
	scheme.Primitive(env, "lsp-completion-active?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.lspComp != nil && a.lspComp.active), nil
	})
	scheme.Primitive(env, "lsp-completion-handle-key!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		key, err := expectString("lsp-completion-handle-key!", args[0])
		if err != nil {
			return nil, err
		}
		return scheme.Truth(a.lspCompHandleKey(key)), nil
	})
	scheme.Primitive(env, "lsp-symbol-at-point", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.NewString(a.lspSymbolAtPoint()), nil
	})
	scheme.Primitive(env, "lsp-open-buffer!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		a.lspNotifyOpen(a.session.ActiveBuffer())
		return okVal, nil
	})
	varPrim("lsp-wait-idle!", func(args []scheme.Expr) (scheme.Expr, error) {
		timeout := 10 * time.Second
		if len(args) == 1 {
			ms, err := expectInt("lsp-wait-idle!", args[0])
			if err != nil {
				return nil, err
			}
			timeout = time.Duration(ms) * time.Millisecond
		} else if len(args) > 1 {
			return nil, fmt.Errorf("lsp-wait-idle! expects 0 or 1 arguments")
		}
		return scheme.Truth(a.WaitLSPIdle(timeout)), nil
	})
}
