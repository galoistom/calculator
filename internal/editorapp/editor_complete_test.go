package editorapp

import (
	"strings"
	"testing"
)

func TestAutoCompletePopupAndAccept(t *testing.T) {
	app := newTestEditorApp(t, "main.txt", "println prefixSum\n")
	defer app.Close()
	sess := app.Session()
	buf := sess.ActiveBuffer()
	buf.SetPoint(buf.Len())

	// Typing 2 identifier characters triggers the cursor-anchored completion float.
	sendText(app, "pr")
	if sess.Minibuffer().Active {
		t.Fatalf("auto-complete should not open minibuffer")
	}
	if sess.Float == nil || sess.Float.Title != "Completions" || len(sess.Float.Lines) < 2 {
		t.Fatalf("expected Completions float with >=2 items, got %+v", sess.Float)
	}

	// Navigate to second item and accept with TAB.
	sendKeys(app, "C-n")
	want := sess.Float.Lines[sess.Float.Selected]
	sendKeys(app, "TAB")
	if sess.Float != nil {
		t.Fatalf("expected float to close after TAB accept")
	}
	// Strip optional "  (detail)" suffix if present.
	label := strings.Split(want, "  (")[0]
	if !strings.HasSuffix(buf.Text(), label) {
		t.Fatalf("expected buffer to end with %q, got %q", label, buf.Text())
	}
}

func TestAutoCompleteRetWithoutNavigationInsertsNewline(t *testing.T) {
	app := newTestEditorApp(t, "main.txt", "println prefixSum\n")
	defer app.Close()
	sess := app.Session()
	buf := sess.ActiveBuffer()
	buf.SetPoint(buf.Len())

	sendText(app, "pr")
	if sess.Float == nil {
		t.Fatalf("expected Completions float")
	}
	// Pressing RET without C-n/C-p dismisses float and inserts newline normally.
	sendKeys(app, "RET")
	if sess.Float != nil {
		t.Fatalf("expected float to close on RET")
	}
	if !strings.HasSuffix(buf.Text(), "pr\n") {
		t.Fatalf("expected newline inserted after pr, got %q", buf.Text())
	}
}

func TestAutoCompleteSchemeSymbols(t *testing.T) {
	app := newTestEditorApp(t, "test.scm", "")
	defer app.Close()
	sess := app.Session()

	sendText(app, "(def")
	if sess.Float == nil || sess.Float.Title != "Completions" {
		t.Fatalf("expected Completions float in scheme-mode, got %+v", sess.Float)
	}
	joined := strings.Join(sess.Float.Lines, "\n")
	if !strings.Contains(joined, "define") {
		t.Fatalf("expected Scheme symbol 'define' in completions, got:\n%s", joined)
	}
}

func TestDabbrevSingleMatchAndToggleMode(t *testing.T) {
	app := newTestEditorApp(t, "notes.txt", "supercalifragilistic\nsuper")
	defer app.Close()
	sess := app.Session()
	buf := sess.ActiveBuffer()
	buf.SetPoint(buf.Len())

	// Toggle auto-complete-mode OFF via M-x.
	sendKeys(app, "M-x")
	sendText(app, "auto-complete-mode")
	sendKeys(app, "RET")
	if app.autoCompEnabled {
		t.Fatalf("expected auto-complete-mode to disable autoCompEnabled")
	}

	// Typing 'x' then backspace should not auto-open float when disabled.
	sendText(app, "x")
	sendKeys(app, "BACKSPACE")
	if sess.Float != nil {
		t.Fatalf("did not expect auto-popup when auto-complete-mode is disabled")
	}

	// Manual M-/ (dabbrev-expand) completes single match immediately.
	sendKeys(app, "M-/")
	if !strings.HasSuffix(buf.Text(), "supercalifragilistic") {
		t.Fatalf("expected M-/ to complete unique match, got %q", buf.Text())
	}
}

func TestMinibufferAutoCompleteAndTab(t *testing.T) {
	app := newTestEditorApp(t, "notes.txt", "alphaBeta alphaGamma uniqueZebra\n")
	defer app.Close()
	sess := app.Session()

	// 1. M-: (eval-expression) auto-pops Scheme symbol completions in minibuffer popup.
	sendKeys(app, "M-:")
	if !sess.Minibuffer().Active {
		t.Fatalf("expected M-: to activate minibuffer")
	}
	sendText(app, "(def")
	mb := sess.Minibuffer()
	if !mb.PopupOpen || len(mb.PopupItems) == 0 {
		t.Fatalf("expected minibuffer completion popup on '(def', open=%v items=%v", mb.PopupOpen, mb.PopupItems)
	}
	sendKeys(app, "C-g")
	if mb.PopupOpen || !mb.Active {
		t.Fatalf("expected first C-g to close popup while keeping minibuffer active")
	}
	sendKeys(app, "C-g")

	// 2. M-S (search-forward) supports TAB / M-/ completion from buffer words.
	sendKeys(app, "M-S")
	sendText(app, "uniqueZ")
	sendKeys(app, "TAB")
	if sess.Minibuffer().Input != "uniqueZebra" {
		t.Fatalf("expected TAB in minibuffer to complete 'uniqueZebra', got %q", sess.Minibuffer().Input)
	}
	sendKeys(app, "C-g")
}
