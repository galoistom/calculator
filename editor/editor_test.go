package editor

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSessionHooksAndEditing(t *testing.T) {
	buf := NewBuffer("init.scm", "(+ 1 2)\n(+ 3 4)")
	sess := NewSession(60, 12, buf)
	sess.SetModeName("Scheme")

	var intercepted []string
	sess.OnKey = func(key string) bool {
		if key == "M-x" {
			intercepted = append(intercepted, key)
			sess.StartMinibuffer("M-x ", "", func(cmd string) {
				sess.SetMessage("Ran: " + cmd)
			}, nil)
			return true
		}
		return false
	}

	sess.HighlightLine = func(line int, text string) []Span {
		if idx := strings.Index(text, "+"); idx >= 0 {
			return []Span{{Start: idx, End: idx + 1, FG: DraculaTheme.Pink, Attr: AttrBold}}
		}
		return nil
	}

	// Trigger M-x via raw bytes, type command name, press RET.
	sess.HandleBytes([]byte{0x1b, 'x'})
	if !sess.Minibuffer().Active {
		t.Fatal("expected minibuffer active after M-x")
	}
	sess.HandleBytes([]byte("eval-buffer\r"))
	if sess.Minibuffer().Active {
		t.Fatal("expected minibuffer closed after RET")
	}
	if sess.Message() != "Ran: eval-buffer" {
		t.Fatalf("Message = %q, want 'Ran: eval-buffer'", sess.Message())
	}
	if len(intercepted) != 1 || intercepted[0] != "M-x" {
		t.Fatalf("intercepted = %v", intercepted)
	}

	// Default buffer editing fallback (C-e, RET, type, C-p, C-k).
	sess.HandleBytes([]byte{0x05, 0x0d}) // C-e, RET
	sess.HandleBytes([]byte("hello"))
	if got := buf.Line(1); got != "hello" {
		t.Fatalf("Line(1) = %q, want hello", got)
	}

	// Render headlessly to bytes.Buffer and check syntax span color on line 0 ('+').
	var out bytes.Buffer
	n, err := sess.RenderTo(&out)
	if err != nil || n == 0 {
		t.Fatalf("RenderTo failed: n=%d err=%v", n, err)
	}
	gw := sess.Frame().GutterWidth(buf)
	plusCell := sess.Screen().CellAt(gw+1, 0)
	if plusCell.Rune != '+' || plusCell.FG != DraculaTheme.Pink || plusCell.Attr != AttrBold {
		t.Fatalf("highlight span not applied to '+': %+v", plusCell)
	}

	// Second RenderTo with no edits must emit 0 bytes.
	out.Reset()
	n2, err := sess.RenderTo(&out)
	if err != nil || n2 != 0 {
		t.Fatalf("expected 0 diff bytes on idle RenderTo, got %d (err=%v)", n2, err)
	}
}

func TestSessionMultiBufferAndFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "foo.scm")
	if err := os.WriteFile(p, []byte("(list 1 2 3)\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sess := NewSession(80, 24, nil)
	if sess.ActiveBuffer().Name() != "*scratch*" {
		t.Fatalf("default buffer = %q, want *scratch*", sess.ActiveBuffer().Name())
	}

	opened, err := sess.OpenFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if sess.ActiveBuffer() != opened || len(sess.Buffers()) != 2 {
		t.Fatalf("expected opened buffer active, count=%d", len(sess.Buffers()))
	}
	if !sess.SwitchBuffer("*scratch*") || sess.ActiveBuffer().Name() != "*scratch*" {
		t.Fatal("SwitchBuffer failed")
	}
	if !sess.KillBuffer("foo.scm") || len(sess.Buffers()) != 1 {
		t.Fatalf("KillBuffer failed, remaining=%d", len(sess.Buffers()))
	}
	// Killing the last buffer recreates *scratch*.
	if !sess.KillBuffer("*scratch*") || sess.ActiveBuffer() == nil || sess.ActiveBuffer().Name() != "*scratch*" {
		t.Fatal("killing last buffer should leave a fresh *scratch*")
	}
}

func TestSessionViewportScrollAndMinibufferCancel(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 50; i++ {
		sb.WriteString("line content here\n")
	}
	sess := NewSession(40, 10, NewBuffer("many", sb.String()))
	// Move down 20 lines; ScrollLine should advance so cursor stays inside viewport.
	for i := 0; i < 20; i++ {
		sess.HandleBytes([]byte{0x0e}) // C-n
	}
	sess.Render()
	if sess.Frame().ScrollLine == 0 {
		t.Fatal("expected ScrollLine > 0 after moving down 20 lines in 10-row terminal")
	}
	_, cy, vis := sess.Screen().Cursor()
	if !vis || cy < 0 || cy >= sess.Frame().ViewportHeight() {
		t.Fatalf("cursor outside viewport: cy=%d vh=%d vis=%v", cy, sess.Frame().ViewportHeight(), vis)
	}

	canceled := false
	sess.StartMinibuffer("Find file: ", "ab", nil, func() { canceled = true })
	sess.HandleBytes([]byte{0x7f, 0x07}) // DEL then C-g
	if !canceled || sess.Minibuffer().Active {
		t.Fatalf("expected minibuffer canceled, canceled=%v active=%v", canceled, sess.Minibuffer().Active)
	}
}

func TestTTYNonTerminalSafety(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()

	tty := NewTTY(r, w)
	if tty.IsTerminal() {
		t.Fatal("pipe should not report IsTerminal() == true")
	}
	if err := tty.Restore(); err != nil {
		t.Fatalf("Restore on non-raw TTY should be no-op, got %v", err)
	}
	ch, stop := tty.WatchResize()
	stop()
	// Channel must close promptly after stop.
	for range ch {
	}
}

func TestSessionEnlargeShrinkParenSpansEventsAndPopup(t *testing.T) {
	sess := NewSession(80, 24, NewBuffer("demo.scm", "(+ 1 2)\n"))

	// 1. Enlarge/Shrink window on single window returns false; on split adjusts layout.
	if sess.EnlargeWindow(1) || sess.ShrinkWindow(1) {
		t.Fatal("expected EnlargeWindow/ShrinkWindow false on sole window")
	}
	sess.SplitWindowRight()
	sess.Render()
	w0Before := sess.ActiveWindow().Width
	if !sess.EnlargeWindow(2) {
		t.Fatal("expected EnlargeWindow true on split window")
	}
	if sess.ActiveWindow().Width <= w0Before {
		t.Fatalf("expected active window width to grow: before=%d after=%d", w0Before, sess.ActiveWindow().Width)
	}
	w0Grown := sess.ActiveWindow().Width
	if !sess.ShrinkWindow(4) {
		t.Fatal("expected ShrinkWindow true on split window")
	}
	if sess.ActiveWindow().Width >= w0Grown {
		t.Fatalf("expected active window width to shrink: grown=%d after=%d", w0Grown, sess.ActiveWindow().Width)
	}
	// Clamping test: excessive shrink/enlarge must stay bounded (width >= 1).
	for i := 0; i < 30; i++ {
		sess.ShrinkWindow(5)
	}
	if sess.ActiveWindow().Width < 5 {
		t.Fatalf("expected ratio clamped >= 0.15, got width=%d", sess.ActiveWindow().Width)
	}
	sess.DeleteOtherWindows()

	// 2. Thread-safe PostEvent / DrainEvents.
	done := make(chan struct{})
	count := 0
	go func() {
		for i := 0; i < 20; i++ {
			sess.PostEvent(func() { count++ })
		}
		close(done)
	}()
	<-done
	drained := sess.DrainEvents()
	if drained != 20 || count != 20 {
		t.Fatalf("drained=%d count=%d, want 20/20", drained, count)
	}

	// 3. ParenSpans render above syntax highlight.
	sess.SetParenSpans(map[int][]Span{
		0: {
			{Start: 0, End: 1, FG: DraculaTheme.BG, BG: DraculaTheme.Cyan, Attr: AttrBold},
			{Start: 6, End: 7, FG: DraculaTheme.BG, BG: DraculaTheme.Cyan, Attr: AttrBold},
		},
	})
	sess.Render()
	gw := sess.ActiveWindow().GutterWidth(false)
	openCell := sess.Screen().CellAt(gw, 0)
	if openCell.Rune != '(' || openCell.BG != DraculaTheme.Cyan || openCell.Attr != AttrBold {
		t.Fatalf("expected paren highlight on '(', got %+v", openCell)
	}

	// 4. Minibuffer popup rendering above minibuffer row.
	sess.StartMinibuffer("M-x ", "foo", nil, nil)
	mb := sess.Minibuffer()
	mb.PopupOpen = true
	mb.PopupItems = []string{"foo-alpha", "foo-beta", "foo-gamma"}
	mb.PopupIndex = 1
	mb.PopupSearch = "foo"
	sess.Render()

	// Popup occupies rows above row 23: 1 header + 3 items -> rows 19..22, with selected item "foo-beta" on row 21.
	var selRow strings.Builder
	for x := 0; x < 80; x++ {
		selRow.WriteRune(sess.Screen().CellAt(x, 21).Rune)
	}
	if !strings.Contains(selRow.String(), "> foo-beta") {
		t.Fatalf("expected selected popup item '> foo-beta' on row 21, got %q", selRow.String())
	}
	if sess.Screen().CellAt(4, 21).BG != DraculaTheme.Selection {
		t.Fatalf("expected Dracula Selection BG on selected popup row, got %+v", sess.Screen().CellAt(4, 21).BG)
	}
}
