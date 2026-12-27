//go:build !js || !wasm

package editorapp

import (
	"fmt"
	"image"
	_ "image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"calculator/editor"
	"calculator/internal/scheme"
)

func requireSVGRasterizer(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("rsvg-convert"); err == nil {
		return
	}
	if _, err := exec.LookPath("magick"); err == nil {
		return
	}
	t.Skip("neither rsvg-convert nor magick found in PATH")
}

type mockMathPreviewScript struct {
	scriptPath string
	spawnFile  string
	reqLog     string
	crashFlag  string
}

func writeMockMathPreviewScript(t *testing.T, dir string) mockMathPreviewScript {
	t.Helper()
	m := mockMathPreviewScript{
		scriptPath: filepath.Join(dir, "mock-math-preview.sh"),
		spawnFile:  filepath.Join(dir, "spawn-count.txt"),
		reqLog:     filepath.Join(dir, "requests.log"),
		crashFlag:  filepath.Join(dir, "crashed-once.flag"),
	}
	script := `#!/bin/sh
count=0
if [ -f "` + m.spawnFile + `" ]; then
  count=$(cat "` + m.spawnFile + `")
fi
count=$((count + 1))
echo "$count" > "` + m.spawnFile + `"

while IFS= read -r line; do
  printf '%s\n' "$line" >> "` + m.reqLog + `"
  id=$(printf '%s\n' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  inline=$(printf '%s\n' "$line" | sed -n 's/.*"inline":\([a-z]*\).*/\1/p')
  payload=$(printf '%s\n' "$line" | sed -n 's/.*"payload":"\([^"]*\)".*/\1/p')
  case "$payload" in
    slow)
      sleep 0.08
      printf '{"id":%s,"type":"svg","payload":"<svg xmlns=\\"http://www.w3.org/2000/svg\\" width=\\"28\\" height=\\"16\\" viewBox=\\"0 0 28 16\\"><rect width=\\"28\\" height=\\"16\\" fill=\\"currentColor\\"/></svg>"}\n' "$id"
      ;;
    crash_once)
      if [ ! -f "` + m.crashFlag + `" ]; then
        touch "` + m.crashFlag + `"
        exit 1
      fi
      printf '{"id":%s,"type":"svg","payload":"<svg xmlns=\\"http://www.w3.org/2000/svg\\" width=\\"42\\" height=\\"18\\" viewBox=\\"0 0 42 18\\"><rect width=\\"42\\" height=\\"18\\" fill=\\"currentColor\\"/></svg>"}\n' "$id"
      ;;
    badtex)
      printf '{"id":%s,"type":"error","payload":"Undefined control sequence"}\n' "$id"
      ;;
    *)
      if [ "$inline" = "true" ]; then
        printf '{"id":%s,"type":"svg","payload":"<svg xmlns=\\"http://www.w3.org/2000/svg\\" width=\\"32\\" height=\\"18\\" viewBox=\\"0 0 32 18\\"><rect width=\\"32\\" height=\\"18\\" fill=\\"currentColor\\"/></svg>"}\n' "$id"
      else
        printf '{"id":%s,"type":"svg","payload":"<svg xmlns=\\"http://www.w3.org/2000/svg\\" width=\\"120\\" height=\\"44\\" viewBox=\\"0 0 120 44\\"><rect width=\\"120\\" height=\\"44\\" fill=\\"currentColor\\"/></svg>"}\n' "$id"
      fi
      ;;
  esac
done
`
	if err := os.WriteFile(m.scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock math-preview script: %v", err)
	}
	return m
}

func evalFrontendScheme(t *testing.T, app *EditorApp, src string) scheme.Expr {
	t.Helper()
	chunk, err := scheme.CompileSource("math_preview_frontend_test.scm", src, app.env)
	if err != nil {
		t.Fatalf("compile %q: %v", src, err)
	}
	val, err := runVMWithBudget(scheme.NewVM(chunk, app.env), app.stepBudget)
	if err != nil {
		t.Fatalf("eval %q: %v", src, err)
	}
	return val
}

func waitFrontendOverlays(t *testing.T, app *EditorApp, timeout time.Duration, pred func([]editor.MathOverlay) bool) []editor.MathOverlay {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		app.Session().DrainEvents()
		ovs := app.Session().ActiveBuffer().MathOverlays()
		if pred(ovs) {
			return ovs
		}
		time.Sleep(10 * time.Millisecond)
	}
	app.Session().DrainEvents()
	return app.Session().ActiveBuffer().MathOverlays()
}

func waitFrontendCondition(t *testing.T, app *EditorApp, timeout time.Duration, pred func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		app.Session().DrainEvents()
		if pred() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	app.Session().DrainEvents()
	return pred()
}

func readFileTrimmedOrEmpty(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func countNonEmptyLines(path string) int {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	count := 0
	for _, ln := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(ln) != "" {
			count++
		}
	}
	return count
}

func TestMathPreviewFrontendAllRegionPointClearAndCacheReuse(t *testing.T) {
	requireSVGRasterizer(t)

	dir := t.TempDir()
	cacheHome := filepath.Join(dir, "xdg-cache")
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	mock := writeMockMathPreviewScript(t, dir)

	doc := strings.Join([]string{
		"* Math Notes",
		"Price $5 and inline $x^2$ here.",
		"",
		"```latex",
		"$ignored_in_code$",
		"```",
		"",
		"$$",
		"y = x^2 + 1",
		"$$",
		"",
	}, "\n")

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("notes.org", doc), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	t.Cleanup(func() { app.Close() })

	if got := app.Session().ModeName(); got != "Org" {
		t.Fatalf("expected Org mode, got %q", got)
	}
	evalFrontendScheme(t, app, fmt.Sprintf(`(set! math-preview-command "%s")`, filepath.ToSlash(mock.scriptPath)))

	buf := app.Session().ActiveBuffer()
	xIdx := strings.Index(doc, "$x^2$")
	blkStart := strings.Index(doc, "$$")
	blkEnd := strings.LastIndex(doc, "$$") + 2

	// 1. math-preview-at-point renders single inline overlay.
	buf.SetPoint(xIdx + 2)
	evalFrontendScheme(t, app, `(call-command 'math-preview-at-point)`)
	ovs := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool { return len(o) == 1 })
	if len(ovs) != 1 {
		t.Fatalf("after math-preview-at-point: len=%d msg=%q", len(ovs), app.Session().Message())
	}
	if !ovs[0].Inline || ovs[0].Centered || ovs[0].Formula != "x^2" || ovs[0].ImgW != 43 || ovs[0].ImgH != 24 || ovs[0].Dirty {
		t.Fatalf("unexpected inline overlay: %+v", ovs[0])
	}
	if !strings.HasPrefix(ovs[0].Path, filepath.Join(cacheHome, "calculator", "math-preview")) {
		t.Fatalf("unexpected cache PNG path: %q", ovs[0].Path)
	}
	if _, statErr := os.Stat(ovs[0].Path); statErr != nil {
		t.Fatalf("expected PNG on disk at %q: %v", ovs[0].Path, statErr)
	}

	// 2. math-preview-clear-at-point clears only that overlay.
	evalFrontendScheme(t, app, `(call-command 'math-preview-clear-at-point)`)
	if got := len(buf.MathOverlays()); got != 0 {
		t.Fatalf("after clear-at-point: len=%d, want 0", got)
	}

	// 3. math-preview-region renders only centered display overlay inside [blkStart, blkEnd).
	buf.SetMark(blkStart)
	buf.SetPoint(blkEnd)
	evalFrontendScheme(t, app, `(call-command 'math-preview-region)`)
	ovs = waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool { return len(o) == 1 })
	if len(ovs) != 1 {
		t.Fatalf("after math-preview-region: len=%d msg=%q", len(ovs), app.Session().Message())
	}
	if ovs[0].Inline || !ovs[0].Centered || ovs[0].ImgW < 162 || ovs[0].ImgW > 163 || ovs[0].ImgH != 60 {
		t.Fatalf("unexpected centered display overlay: %+v", ovs[0])
	}

	// 4. math-preview-clear-region removes overlay in region.
	buf.SetMark(blkStart)
	buf.SetPoint(blkEnd)
	evalFrontendScheme(t, app, `(call-command 'math-preview-clear-region)`)
	if got := len(buf.MathOverlays()); got != 0 {
		t.Fatalf("after clear-region: len=%d, want 0", got)
	}

	// 5. org-mode keybinding C-c p runs math-preview-all and C-c P runs math-preview-clear-all.
	sendKeys(app, "C-c", "p")
	ovs = waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool { return len(o) == 2 })
	if len(ovs) != 2 {
		t.Fatalf("after C-c p: len=%d (%+v) msg=%q", len(ovs), ovs, app.Session().Message())
	}
	if !ovs[0].Inline || ovs[0].Centered || ovs[0].Formula != "x^2" {
		t.Fatalf("expected ovs[0] inline x^2, got %+v", ovs[0])
	}
	if ovs[1].Inline || !ovs[1].Centered || !strings.Contains(ovs[1].Formula, "y = x^2 + 1") {
		t.Fatalf("expected ovs[1] centered block, got %+v", ovs[1])
	}

	// Render check: 1 inline + 1 centered block ImagePlacement.
	app.Session().Render()
	imgs := app.Session().Images()
	if len(imgs) != 2 || imgs[0].Centered || !imgs[1].Centered {
		t.Fatalf("unexpected rendered placements: %+v", imgs)
	}

	// Verify JSON v5 request payload schema recorded by mock daemon.
	reqLogBytes, err := os.ReadFile(mock.reqLog)
	if err != nil {
		t.Fatalf("read reqLog: %v", err)
	}
	reqLogText := string(reqLogBytes)
	for _, wantFrag := range []string{
		`"version":5`,
		`"containerWidth":800`,
		`"lineWidth":800`,
		`"from":"tex"`,
		`"to":"svg"`,
	} {
		if !strings.Contains(reqLogText, wantFrag) {
			t.Fatalf("expected %s in daemon requests:\n%s", wantFrag, reqLogText)
		}
	}

	// 6. math-preview-toggle-reveal hides placement when point is inside $x^2$.
	buf.SetPoint(xIdx + 2)
	evalFrontendScheme(t, app, `(call-command 'math-preview-toggle-reveal)`)
	app.Session().Render()
	if got := len(app.Session().Images()); got != 1 {
		t.Fatalf("expected 1 rendered image when $x^2$ revealed at point, got %d", got)
	}
	evalFrontendScheme(t, app, `(call-command 'math-preview-toggle-reveal)`)
	app.Session().Render()
	if got := len(app.Session().Images()); got != 2 {
		t.Fatalf("expected 2 rendered images after reveal toggled off, got %d", got)
	}

	// 7. Cache hit skips spawning / IPC completely after C-c P clear-all.
	sendKeys(app, "C-c", "P")
	if got := len(buf.MathOverlays()); got != 0 {
		t.Fatalf("after C-c P: len=%d, want 0", got)
	}
	spawnsBefore := readFileTrimmedOrEmpty(mock.spawnFile)
	reqsBefore := countNonEmptyLines(mock.reqLog)
	evalFrontendScheme(t, app, `(math-preview-stop-daemon!)`)
	evalFrontendScheme(t, app, `(set! math-preview-command "/nonexistent/should-not-spawn")`)

	sendKeys(app, "C-c", "p")
	ovs = buf.MathOverlays()
	if len(ovs) != 2 {
		t.Fatalf("expected immediate cache hit to restore 2 overlays without daemon, got %d (msg=%q)", len(ovs), app.Session().Message())
	}
	if spawnsAfter := readFileTrimmedOrEmpty(mock.spawnFile); spawnsAfter != spawnsBefore {
		t.Fatalf("cache hit re-spawned daemon: before=%q after=%q", spawnsBefore, spawnsAfter)
	}
	if reqsAfter := countNonEmptyLines(mock.reqLog); reqsAfter != reqsBefore {
		t.Fatalf("cache hit sent IPC requests: before=%d after=%d", reqsBefore, reqsAfter)
	}
}

func TestMathPreviewFrontendLiveModeDebounceAndEdits(t *testing.T) {
	requireSVGRasterizer(t)

	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "xdg-cache"))
	mock := writeMockMathPreviewScript(t, dir)

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("notes.md", "Start $a$ end"), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	t.Cleanup(func() { app.Close() })

	if got := app.Session().ModeName(); got != "Markdown" {
		t.Fatalf("expected Markdown mode, got %q", got)
	}
	evalFrontendScheme(t, app, fmt.Sprintf(`(begin (set! math-preview-command "%s") (set! math-preview-debounce-ms 30))`, filepath.ToSlash(mock.scriptPath)))

	buf := app.Session().ActiveBuffer()

	// Enable math-preview-mode via C-c M-p.
	sendKeys(app, "C-c", "M-p")
	if got := evalFrontendScheme(t, app, `(editor-math-preview-enabled?)`); got != scheme.Boolean(true) {
		t.Fatalf("expected math-preview-mode enabled")
	}
	ovs := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool { return len(o) == 1 })
	if len(ovs) != 1 || ovs[0].Formula != "a" {
		t.Fatalf("initial live mode overlays = %+v, want [a]", ovs)
	}
	reqsAfterInit := countNonEmptyLines(mock.reqLog)

	// Interactive typing via dispatchKey triggers 'after-change -> debounce -> incremental render.
	sendKeys(app, "C-e")
	sendText(app, " + $b$")
	ovs = waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 2 && !o[0].Dirty && !o[1].Dirty
	})
	if len(ovs) != 2 || ovs[0].Formula != "a" || ovs[1].Formula != "b" {
		t.Fatalf("after typing $b$, overlays = %+v", ovs)
	}
	// Clean $a$ overlay was preserved, so only $b$ triggered a daemon request.
	if reqsAfterB := countNonEmptyLines(mock.reqLog); reqsAfterB != reqsAfterInit+1 {
		t.Fatalf("expected only 1 new daemon request for $b$, got %d -> %d", reqsAfterInit, reqsAfterB)
	}

	// Edit inside $b$ -> immediately marks overlay Dirty, then debounce updates to $b^2$.
	sendKeys(app, "BACKSPACE")
	sendText(app, "^2$")
	if cur := buf.MathOverlays(); len(cur) >= 2 && !cur[1].Dirty {
		t.Fatalf("expected edited overlay $b^2$ to be Dirty immediately before debounce, got %+v", cur[1])
	}
	ovs = waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 2 && !o[1].Dirty && o[1].Formula == "b^2"
	})
	if len(ovs) != 2 || ovs[1].Formula != "b^2" || ovs[1].Dirty {
		t.Fatalf("after editing inside formula, overlays = %+v", ovs)
	}

	// Interactive pasteText also fires 'after-change -> debounce -> overlay update.
	sendKeys(app, "C-e")
	if !app.Session().HandleKey(editor.KeyEvent{Key: "PASTE", Paste: " + $p$"}) {
		t.Fatalf("HandleKey(PASTE) returned false")
	}
	ovs = waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 3 && o[2].Formula == "p"
	})
	if len(ovs) != 3 || ovs[2].Formula != "p" {
		t.Fatalf("after paste, overlays = %+v", ovs)
	}

	// Toggle math-preview-mode off via C-c M-p: subsequent edits do not auto-preview.
	sendKeys(app, "C-c", "M-p")
	if got := evalFrontendScheme(t, app, `(editor-math-preview-enabled?)`); got != scheme.Boolean(false) {
		t.Fatalf("expected math-preview-mode disabled")
	}
	sendKeys(app, "C-e")
	sendText(app, " + $q$")
	time.Sleep(80 * time.Millisecond)
	app.Session().DrainEvents()
	if got := len(buf.MathOverlays()); got != 3 {
		t.Fatalf("expected no new overlay after disabling math-preview-mode, got %d (%+v)", got, buf.MathOverlays())
	}

	// Per-buffer isolation: another buffer starts with math-preview-mode disabled.
	evalFrontendScheme(t, app, `(editor-new-buffer! "other.org" "$z$")`)
	if got := evalFrontendScheme(t, app, `(editor-math-preview-enabled?)`); got != scheme.Boolean(false) {
		t.Fatalf("expected new buffer to have math-preview-mode disabled")
	}
}

func TestMathPreviewFrontendStaleRevisionGuardAndAutoRestart(t *testing.T) {
	requireSVGRasterizer(t)

	dir := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "xdg-cache"))
	mock := writeMockMathPreviewScript(t, dir)

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("notes.org", "$slow$"), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	defer app.Close()

	evalFrontendScheme(t, app, fmt.Sprintf(`(set! math-preview-command "%s")`, filepath.ToSlash(mock.scriptPath)))
	buf := app.Session().ActiveBuffer()

	// 1. Stale revision guard: trigger math-preview-all, mutate buffer before 80ms reply returns.
	sendKeys(app, "C-c", "p")
	buf.SetPoint(0)
	sendText(app, "prefix ")
	time.Sleep(150 * time.Millisecond)
	app.Session().DrainEvents()
	if got := len(buf.MathOverlays()); got != 0 {
		t.Fatalf("expected stale revision reply to be discarded, got overlays %+v", buf.MathOverlays())
	}

	// 2. Auto-restart after unexpected daemon crash mid-request.
	buf.Delete(0, buf.Len())
	buf.Insert(0, "$crash_once$")
	sendKeys(app, "C-c", "p")
	ovs := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool { return len(o) == 1 })
	if len(ovs) != 1 || ovs[0].Formula != "crash_once" {
		t.Fatalf("expected automatic daemon restart to render $crash_once$, got %+v (msg=%q)", ovs, app.Session().Message())
	}
	if spawns := readFileTrimmedOrEmpty(mock.spawnFile); spawns != "3" && spawns != "2" {
		// Spawn 1 handled $slow$; spawn 2 crashed on $crash_once$; spawn 3 restarted and succeeded.
		t.Fatalf("expected daemon spawn count >= 2 after restart, got %q", spawns)
	}

	// 3. Killing the daemon externally while idle also restarts automatically on next request.
	pidVal := evalFrontendScheme(t, app, `math-preview-daemon-pid`)
	if !scheme.IsTrue(pidVal) {
		t.Fatalf("expected active daemon pid, got %v", pidVal)
	}
	evalFrontendScheme(t, app, `(editor-process-kill! math-preview-daemon-pid)`)
	if !waitFrontendCondition(t, app, 2*time.Second, func() bool {
		return evalFrontendScheme(t, app, `math-preview-daemon-pid`) == scheme.Boolean(false)
	}) {
		t.Fatalf("expected exit callback to clear math-preview-daemon-pid")
	}

	buf.Delete(0, buf.Len())
	buf.Insert(0, "$after_kill$")
	sendKeys(app, "C-c", "p")
	ovs = waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool { return len(o) == 1 })
	if len(ovs) != 1 || ovs[0].Formula != "after_kill" {
		t.Fatalf("expected daemon restart after idle kill, got %+v", ovs)
	}

	// 4. Error response from daemon surfaces message cleanly without creating broken overlay.
	buf.Delete(0, buf.Len())
	buf.Insert(0, "$badtex$")
	sendKeys(app, "C-c", "p")
	if !waitFrontendCondition(t, app, 3*time.Second, func() bool {
		return strings.Contains(app.Session().Message(), "Undefined control sequence")
	}) {
		t.Fatalf("expected math-preview error message, got %q", app.Session().Message())
	}
	if got := len(buf.MathOverlays()); got != 0 {
		t.Fatalf("expected 0 overlays after badtex error, got %+v", buf.MathOverlays())
	}

	// 5. Close() cleanly terminates daemon process.
	pidExpr := evalFrontendScheme(t, app, `math-preview-daemon-pid`)
	pid, _ := scheme.AsInt64(pidExpr)
	app.Close()
	if got := evalFrontendScheme(t, app, fmt.Sprintf(`(editor-process-alive? %d)`, pid)); got != scheme.Boolean(false) {
		t.Fatalf("expected daemon pid %d to be killed on app.Close(), got %v", pid, got)
	}
}

func TestMathPreviewFrontendInitConfigAndIntrospection(t *testing.T) {
	requireSVGRasterizer(t)

	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(fakeHome, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(fakeHome, ".cache"))

	cfgDir := filepath.Join(fakeHome, ".config", "calculator")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mock := writeMockMathPreviewScript(t, fakeHome)

	orgFile := filepath.Join(fakeHome, "doc.org")
	if err := os.WriteFile(orgFile, []byte("* Demo\n$E = mc^2$\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	initSrc := fmt.Sprintf(`
(set! math-preview-command "%s")
(cc-set-key! "p" 'math-preview-all)
(cc-set-key! "P" 'math-preview-clear-all)
(cc-set-key! "M-p" 'math-preview-mode)
(define (my/math-preview-on-save)
  (if (and (eq? editor-current-mode 'org-mode)
           (math-preview-available?))
      (call-command 'math-preview-all)
      #f))
(add-hook! 'after-save my/math-preview-on-save)
`, filepath.ToSlash(mock.scriptPath))
	if err := os.WriteFile(filepath.Join(cfgDir, "init.scm"), []byte(initSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	buf, err := editor.LoadFile(orgFile)
	if err != nil {
		t.Fatal(err)
	}
	app, err := NewEditorAppWithOptions(80, 24, buf, DefaultEditorOptions())
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	t.Cleanup(func() { app.Close() })

	// Verify describe-variable & list-commands include math-preview symbols.
	for _, varName := range []string{
		"math-preview-command",
		"math-preview-scale",
		"math-preview-block-scale",
		"math-preview-debounce-ms",
		"math-preview-reveal-at-point",
		"math-preview-clear-on-space",
	} {
		if got := evalFrontendScheme(t, app, fmt.Sprintf(`(if (variable-entry '%s) #t #f)`, varName)); got != scheme.Boolean(true) {
			t.Fatalf("expected variable %s to be registered", varName)
		}
	}
	for _, cmdName := range []string{
		"math-preview-all",
		"math-preview-region",
		"math-preview-at-point",
		"math-preview-clear-all",
		"math-preview-clear-region",
		"math-preview-clear-at-point",
		"math-preview-mode",
		"math-preview-toggle-reveal",
		"math-preview-set-scale",
		"math-preview-increase-scale",
		"math-preview-decrease-scale",
		"math-preview-reset-scale",
	} {
		if got := evalFrontendScheme(t, app, fmt.Sprintf(`(if (command-proc '%s) #t #f)`, cmdName)); got != scheme.Boolean(true) {
			t.Fatalf("expected command %s to be registered", cmdName)
		}
	}

	// Saving the org buffer (C-x C-s) triggers after-save hook -> math-preview-all!
	sendKeys(app, "C-x", "C-s")
	ovs := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool { return len(o) == 1 })
	if len(ovs) != 1 || ovs[0].Formula != "E = mc^2" {
		t.Fatalf("expected after-save in org-mode to render formula, got %+v", ovs)
	}

	// Clear via C-c P.
	sendKeys(app, "C-c", "P")
	if got := len(buf.MathOverlays()); got != 0 {
		t.Fatalf("after C-c P: len=%d, want 0", got)
	}
}

func TestCLIStartupStandaloneSVGAndPNGImageMode(t *testing.T) {
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "diagram.svg")
	svgSrc := `<svg xmlns="http://www.w3.org/2000/svg" width="64" height="32" viewBox="0 0 64 32"><rect width="64" height="32" fill="currentColor"/></svg>`
	if err := os.WriteFile(svgPath, []byte(svgSrc), 0o644); err != nil {
		t.Fatalf("write svg: %v", err)
	}
	pngPath := writeTestPNG(t, dir, "chart.png", 48, 24)

	for _, tc := range []struct {
		name      string
		path      string
		wantW     int
		wantH     int
		wantMode  string
		wantImage bool
	}{
		{name: "svg", path: svgPath, wantW: 64, wantH: 32, wantMode: "image-mode", wantImage: true},
		{name: "png", path: pngPath, wantW: 48, wantH: 24, wantMode: "image-mode", wantImage: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := DefaultEditorOptions()
			opts.NoInitFile = true
			opts.Path = tc.path

			app, err := initEditorApp(80, 24, nil, opts)
			if err != nil {
				t.Fatalf("initEditorApp(%s): %v", tc.path, err)
			}
			t.Cleanup(func() { app.Close() })

			sess := app.Session()
			if sess.FindBuffer("*scratch*") != nil {
				t.Fatalf("expected *scratch* to be killed after opening %s", tc.path)
			}
			buf := sess.ActiveBuffer()
			if buf == nil || buf.ImageView == nil {
				t.Fatalf("expected ImageView buffer for %s, got %+v", tc.path, buf)
			}
			if _, ok := app.fileStamps[buf]; !ok {
				t.Fatalf("expected fileStamps entry for %s", tc.path)
			}
			if got := evalFrontendScheme(t, app, `(editor-image-buffer?)`); !editorExprEqual(got, scheme.Boolean(tc.wantImage)) {
				t.Fatalf("editor-image-buffer? = %v, want %v", got, tc.wantImage)
			}
			if got := evalFrontendScheme(t, app, `editor-current-mode`); !editorExprEqual(got, scheme.NewSymbol(tc.wantMode)) {
				t.Fatalf("editor-current-mode = %v, want %s", got, tc.wantMode)
			}
			if got := evalFrontendScheme(t, app, `(alist-get (editor-image-info) 'width)`); !editorExprEqual(got, scheme.Integer(tc.wantW)) {
				t.Fatalf("width = %v, want %d", got, tc.wantW)
			}
			if got := evalFrontendScheme(t, app, `(alist-get (editor-image-info) 'height)`); !editorExprEqual(got, scheme.Integer(tc.wantH)) {
				t.Fatalf("height = %v, want %d", got, tc.wantH)
			}
		})
	}
}

func decodePNGFileDims(t *testing.T, path string) (int, int) {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open PNG %q: %v", path, err)
	}
	defer f.Close()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		t.Fatalf("decode PNG %q: %v", path, err)
	}
	return cfg.Width, cfg.Height
}

func assertNearRatio(t *testing.T, label string, got, want, tol int) {
	t.Helper()
	if got < want-tol || got > want+tol {
		t.Fatalf("%s = %d, want %d (+/-%d)", label, got, want, tol)
	}
}

func TestMathPreviewFrontendScalingBlockScaleAndCommands(t *testing.T) {
	requireSVGRasterizer(t)

	dir := t.TempDir()
	cacheHome := filepath.Join(dir, "xdg-cache")
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	mock := writeMockMathPreviewScript(t, dir)

	doc := strings.Join([]string{
		"Inline $x^2$ text.",
		"",
		"$$",
		"a + b",
		"$$",
		"",
		`\[`,
		"c + d",
		`\]`,
		"",
		`\begin{equation}`,
		"e + f",
		`\end{equation}`,
		"",
	}, "\n")

	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(80, 40, editor.NewBuffer("scale.org", doc), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	t.Cleanup(func() { app.Close() })
	evalFrontendScheme(t, app, fmt.Sprintf(`(set! math-preview-command "%s")`, filepath.ToSlash(mock.scriptPath)))

	// 1. Verify (editor-svg-dimensions-bytes ...) on valid, ex-unit, empty, and malformed SVGs.
	if got := evalFrontendScheme(t, app, `(editor-svg-dimensions-bytes "<svg xmlns=\"http://www.w3.org/2000/svg\" width=\"6.224ex\" height=\"2.343ex\" viewBox=\"0 -750 2751.2 1035.7\"></svg>")`); !editorExprEqual(got, scheme.MakeList(scheme.Integer(38), scheme.Integer(15))) {
		t.Fatalf("editor-svg-dimensions-bytes(ex) = %v, want (38 15)", got)
	}
	if got := evalFrontendScheme(t, app, `(editor-svg-dimensions-bytes "<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0 0 120 44\"></svg>")`); !editorExprEqual(got, scheme.MakeList(scheme.Integer(120), scheme.Integer(44))) {
		t.Fatalf("editor-svg-dimensions-bytes(viewBox) = %v, want (120 44)", got)
	}
	if got := evalFrontendScheme(t, app, `(editor-svg-dimensions-bytes "")`); got != scheme.Boolean(false) {
		t.Fatalf("editor-svg-dimensions-bytes(\"\") = %v, want #f", got)
	}
	if got := evalFrontendScheme(t, app, `(editor-svg-dimensions-bytes "<not-svg>")`); got != scheme.Boolean(false) {
		t.Fatalf("editor-svg-dimensions-bytes(invalid) = %v, want #f", got)
	}

	// 2. Render at scale=1.0 with cellSize=(9, 14) -> factor = 14/14 * 1.0 = 1.0 -> exact 32x18 and 120x44!
	app.Session().SetCellPixelSize(9, 14)
	sendKeys(app, "C-c", "p")
	ovs1 := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool { return len(o) == 4 })
	if len(ovs1) != 4 {
		t.Fatalf("scale=1.0 overlays len=%d, want 4 (msg=%q)", len(ovs1), app.Session().Message())
	}
	if ovs1[0].ImgW != 32 || ovs1[0].ImgH != 18 {
		t.Fatalf("scale=1.0 inline = %dx%d, want 32x18", ovs1[0].ImgW, ovs1[0].ImgH)
	}
	for i := 1; i < 4; i++ {
		if ovs1[i].ImgW != 120 || ovs1[i].ImgH != 44 {
			t.Fatalf("scale=1.0 block[%d] = %dx%d, want 120x44", i, ovs1[i].ImgW, ovs1[i].ImgH)
		}
	}
	wDisk1, hDisk1 := decodePNGFileDims(t, ovs1[1].Path)
	if wDisk1 != 120 || hDisk1 != 44 {
		t.Fatalf("disk PNG at scale=1.0 = %dx%d, want 120x44", wDisk1, hDisk1)
	}
	app.Session().Render()
	imgs1 := app.Session().Images()
	if len(imgs1) != 4 {
		t.Fatalf("rendered images at scale=1.0 = %d, want 4", len(imgs1))
	}
	// Block height 44 with cellH=14 -> concealRows = ceil(44/14) = 4.
	if imgs1[1].CellH != 4 {
		t.Fatalf("scale=1.0 block CellH = %d, want 4", imgs1[1].CellH)
	}

	// 3. Changing math-preview-scale from 1.0 -> 2.0 via (math-preview-set-scale! 2.0) doubles PNG dimensions and block concealRows.
	if got := evalFrontendScheme(t, app, `(math-preview-set-scale! 0)`); got != scheme.Boolean(false) {
		t.Fatalf("(math-preview-set-scale! 0) = %v, want #f", got)
	}
	if got := evalFrontendScheme(t, app, `(math-preview-set-scale! -1.5)`); got != scheme.Boolean(false) {
		t.Fatalf("(math-preview-set-scale! -1.5) = %v, want #f", got)
	}
	evalFrontendScheme(t, app, `(math-preview-set-scale! 2.0)`)
	ovs2 := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[0].ImgW == 64 && o[1].ImgW == 240
	})
	if len(ovs2) != 4 || ovs2[0].ImgW != 64 || ovs2[0].ImgH != 36 {
		t.Fatalf("scale=2.0 inline = %+v, want 64x36", ovs2)
	}
	if ovs2[1].ImgW != 240 || ovs2[1].ImgH != 88 {
		t.Fatalf("scale=2.0 block = %dx%d, want 240x88", ovs2[1].ImgW, ovs2[1].ImgH)
	}
	wDisk2, hDisk2 := decodePNGFileDims(t, ovs2[1].Path)
	if wDisk2 != 240 || hDisk2 != 88 {
		t.Fatalf("disk PNG at scale=2.0 = %dx%d, want 240x88", wDisk2, hDisk2)
	}
	if ovs2[0].Path == ovs1[0].Path || ovs2[1].Path == ovs1[1].Path {
		t.Fatalf("expected distinct cache PNG paths between scale 1.0 and 2.0")
	}
	app.Session().Render()
	imgs2 := app.Session().Images()
	// Block height 88 with cellH=14 -> concealRows = ceil(88/14) = 7 (> 4).
	if len(imgs2) != 4 || imgs2[1].CellH != 7 {
		t.Fatalf("scale=2.0 block CellH = %+v, want 7", imgs2)
	}

	// 4. math-preview-block-scale scales all display blocks independently of inline without cache collisions.
	evalFrontendScheme(t, app, `(begin (math-preview-set-scale! 1.0) (set! math-preview-block-scale 1.5))`)
	// Wait for set-scale! 1.0 refresh first, then refresh with block-scale 1.5.
	evalFrontendScheme(t, app, `(call-command 'math-preview-all)`)
	ovsBlk := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[0].ImgW == 32 && o[1].ImgW == 180 && o[2].ImgW == 180 && o[3].ImgW == 180
	})
	if len(ovsBlk) != 4 || ovsBlk[0].ImgW != 32 || ovsBlk[0].ImgH != 18 {
		t.Fatalf("block-scale=1.5 should keep inline at 32x18, got %+v", ovsBlk)
	}
	for i := 1; i < 4; i++ {
		if ovsBlk[i].ImgW != 180 || ovsBlk[i].ImgH != 66 {
			t.Fatalf("block-scale=1.5 block[%d] = %dx%d, want 180x66", i, ovsBlk[i].ImgW, ovsBlk[i].ImgH)
		}
		if ovsBlk[i].Path == ovs1[i].Path {
			t.Fatalf("block[%d] collided in cache when math-preview-block-scale changed", i)
		}
	}

	// Block-scale stays relative to math-preview-scale when math-preview-scale changes (1.5 * 1.5 = 2.25 -> 270x99).
	evalFrontendScheme(t, app, `(math-preview-set-scale! 1.5)`)
	ovsRel := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[0].ImgW == 48 && o[1].ImgW == 270
	})
	if len(ovsRel) != 4 || ovsRel[0].ImgW != 48 || ovsRel[0].ImgH != 27 || ovsRel[1].ImgW != 270 || ovsRel[1].ImgH != 99 {
		t.Fatalf("scale=1.5 block-scale=1.5 overlays = %+v, want inline 48x27 & block 270x99", ovsRel)
	}

	// 5. Reset block-scale, test increase / decrease (clamped >= 0.4) / reset commands.
	evalFrontendScheme(t, app, `(set! math-preview-block-scale #f)`)
	evalFrontendScheme(t, app, `(call-command 'math-preview-reset-scale)`)
	ovsReset := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[0].ImgW == 32 && o[1].ImgW == 120
	})
	if len(ovsReset) != 4 || ovsReset[0].ImgW != 32 || ovsReset[1].ImgW != 120 {
		t.Fatalf("after reset-scale: %+v", ovsReset)
	}

	evalFrontendScheme(t, app, `(call-command 'math-preview-increase-scale)`)
	gotInc := evalFrontendScheme(t, app, `math-preview-scale`)
	if incF, ok := scheme.AsInt64(gotInc); ok || math.Abs(func() float64 {
		v := 0.0
		fmt.Sscanf(gotInc.Print(), "%f", &v)
		return v
	}()-1.2) > 1e-6 {
		_ = incF
		t.Fatalf("after increase-scale: scale = %v, want 1.2", gotInc)
	}
	ovsInc := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[0].ImgW == 38 && o[1].ImgW == 144
	})
	if len(ovsInc) != 4 || ovsInc[0].ImgW != 38 || ovsInc[1].ImgW != 144 {
		t.Fatalf("after increase-scale overlays = %+v, want inline 38x22 & block 144x53", ovsInc)
	}

	// Decrease from 1.2 -> 1.0, then repeated decreases clamp at 0.4!
	evalFrontendScheme(t, app, `(call-command 'math-preview-decrease-scale)`)
	waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[0].ImgW == 32
	})
	for i := 0; i < 8; i++ {
		evalFrontendScheme(t, app, `(call-command 'math-preview-decrease-scale)`)
	}
	var clampedVal float64
	fmt.Sscanf(evalFrontendScheme(t, app, `math-preview-scale`).Print(), "%f", &clampedVal)
	if math.Abs(clampedVal-0.4) > 1e-6 {
		t.Fatalf("after repeated decrease-scale: scale = %v, want clamped 0.4", clampedVal)
	}
	ovsMin := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[1].ImgW == 48
	})
	if len(ovsMin) != 4 || ovsMin[1].ImgW != 48 || ovsMin[1].ImgH != 18 {
		t.Fatalf("clamped 0.4 block overlays = %+v, want 48x18", ovsMin)
	}

	// 6. Interactive math-preview-set-scale via minibuffer parses decimals like "1.5", "0.8", "2" and updates active overlays.
	evalFrontendScheme(t, app, `(call-command 'math-preview-set-scale)`)
	mb := app.Session().Minibuffer()
	if !mb.Active || !strings.HasPrefix(mb.Prompt, "Math preview scale (current ") {
		t.Fatalf("expected interactive scale prompt, got active=%v prompt=%q", mb.Active, mb.Prompt)
	}
	sendText(app, "1.5")
	sendKeys(app, "RET")
	ovsMB := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[0].ImgW == 48 && o[1].ImgW == 180
	})
	if len(ovsMB) != 4 || ovsMB[0].ImgW != 48 || ovsMB[0].ImgH != 27 || ovsMB[1].ImgW != 180 || ovsMB[1].ImgH != 66 {
		t.Fatalf("after minibuffer \"1.5\": %+v", ovsMB)
	}

	// Decimal < 1 ("0.8") and integer ("2") also parse cleanly.
	evalFrontendScheme(t, app, `(call-command 'math-preview-set-scale)`)
	sendText(app, "0.8")
	sendKeys(app, "RET")
	waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[1].ImgW == 96
	})

	evalFrontendScheme(t, app, `(call-command 'math-preview-set-scale)`)
	sendText(app, "2")
	sendKeys(app, "RET")
	ovsTwo := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[1].ImgW == 240
	})
	if len(ovsTwo) != 4 || ovsTwo[1].ImgW != 240 {
		t.Fatalf("after minibuffer \"2\": %+v", ovsTwo)
	}

	// Invalid minibuffer input leaves scale untouched.
	evalFrontendScheme(t, app, `(call-command 'math-preview-set-scale)`)
	sendText(app, "not-a-number")
	sendKeys(app, "RET")
	if got := evalFrontendScheme(t, app, `math-preview-scale`).Print(); got != "2.0" {
		t.Fatalf("invalid minibuffer input mutated scale to %q", got)
	}

	// 7. Font cell-h change (e.g., 14 -> 28) doubles rendered PNG dimensions on refresh.
	evalFrontendScheme(t, app, `(call-command 'math-preview-reset-scale)`)
	waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[0].ImgW == 32
	})
	app.Session().SetCellPixelSize(18, 28)
	evalFrontendScheme(t, app, `(call-command 'math-preview-all)`)
	ovsHiDPI := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[0].ImgW == 64 && o[1].ImgW == 240
	})
	if len(ovsHiDPI) != 4 || ovsHiDPI[0].ImgW != 64 || ovsHiDPI[1].ImgW != 240 {
		t.Fatalf("cellH=28 scaling failed: %+v", ovsHiDPI)
	}
	assertNearRatio(t, "ovsHiDPI[1].ImgH", ovsHiDPI[1].ImgH, 88, 1)

	// 8. Inactive buffer (no overlays and math-preview-mode off) updates scale without spawning/sending IPC;
	// enabling math-preview-mode causes (math-preview-set-scale! ...) to render overlays even if cleared beforehand.
	evalFrontendScheme(t, app, `(call-command 'math-preview-clear-all)`)
	reqsBeforeInactive := countNonEmptyLines(mock.reqLog)
	evalFrontendScheme(t, app, `(math-preview-set-scale! 1.75)`)
	time.Sleep(40 * time.Millisecond)
	app.Session().DrainEvents()
	if got := len(app.Session().ActiveBuffer().MathOverlays()); got != 0 {
		t.Fatalf("inactive buffer unexpectedly rendered overlays: %+v", app.Session().ActiveBuffer().MathOverlays())
	}
	if reqsAfterInactive := countNonEmptyLines(mock.reqLog); reqsAfterInactive != reqsBeforeInactive {
		t.Fatalf("inactive buffer set-scale sent IPC requests: %d -> %d", reqsBeforeInactive, reqsAfterInactive)
	}

	evalFrontendScheme(t, app, `(editor-math-preview-enable! #t)`)
	evalFrontendScheme(t, app, `(math-preview-set-scale! 1.0)`)
	ovsLive := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 4 && o[0].ImgW == 64
	})
	if len(ovsLive) != 4 || ovsLive[0].ImgW != 64 {
		t.Fatalf("math-preview-mode enabled set-scale failed to refresh: %+v", ovsLive)
	}
}

func TestMathPreviewFrontendClearOneAndSpaceCancel(t *testing.T) {
	requireSVGRasterizer(t)

	dir := t.TempDir()
	cacheHome := filepath.Join(dir, "xdg-cache")
	t.Setenv("XDG_CACHE_HOME", cacheHome)
	mock := writeMockMathPreviewScript(t, dir)

	doc := "Alpha $a$ middle $b$ omega\n"
	opts := DefaultEditorOptions()
	opts.NoInitFile = true
	app, err := NewEditorAppWithOptions(80, 24, editor.NewBuffer("clear-one.org", doc), opts)
	if err != nil {
		t.Fatalf("NewEditorAppWithOptions: %v", err)
	}
	t.Cleanup(func() { app.Close() })
	evalFrontendScheme(t, app, fmt.Sprintf(`(set! math-preview-command "%s")`, filepath.ToSlash(mock.scriptPath)))

	buf := app.Session().ActiveBuffer()
	sess := app.Session()
	aStart := strings.Index(doc, "$a$")
	aEnd := aStart + len("$a$")
	bStart := strings.Index(doc, "$b$")
	bEnd := bStart + len("$b$")

	// Render both formulas.
	sendKeys(app, "C-c", "p")
	ovs := waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool { return len(o) == 2 })
	if len(ovs) != 2 || ovs[0].Formula != "a" || ovs[1].Formula != "b" {
		t.Fatalf("initial overlays = %+v, want 2 ($a$, $b$)", ovs)
	}

	// 1. (math-preview-overlay-at) checks active, non-dirty, non-revealed overlays.
	buf.SetPoint(0)
	if got := evalFrontendScheme(t, app, `(math-preview-overlay-at)`); got != scheme.Boolean(false) {
		t.Fatalf("expected #f outside overlay, got %v", got)
	}
	buf.SetPoint(aEnd)
	if got := evalFrontendScheme(t, app, `(math-preview-overlay-at)`); got != scheme.Boolean(false) {
		t.Fatalf("expected #f at ov.End (%d), got %v", aEnd, got)
	}
	buf.SetPoint(aStart)
	if got := evalFrontendScheme(t, app, fmt.Sprintf(`(alist-get (math-preview-overlay-at) 'id)`)); !editorExprEqual(got, scheme.NewString(ovs[0].ID)) {
		t.Fatalf("overlay-at at Start = %v, want %q", got, ovs[0].ID)
	}
	if got := evalFrontendScheme(t, app, fmt.Sprintf(`(alist-get (math-preview-overlay-at %d) 'id)`, bStart+1)); !editorExprEqual(got, scheme.NewString(ovs[1].ID)) {
		t.Fatalf("overlay-at(offset) = %v, want %q", got, ovs[1].ID)
	}

	// Revealed flag hides overlay from (math-preview-overlay-at).
	evalFrontendScheme(t, app, fmt.Sprintf(`(editor-math-overlay-set-revealed! %d #t)`, aStart))
	if got := evalFrontendScheme(t, app, `(math-preview-overlay-at)`); got != scheme.Boolean(false) {
		t.Fatalf("expected #f when overlay is revealed, got %v", got)
	}
	evalFrontendScheme(t, app, fmt.Sprintf(`(editor-math-overlay-set-revealed! %d #f)`, aStart))

	// reveal-at-point: Start remains active, strictly inside (Start, End) returns #f.
	evalFrontendScheme(t, app, `(set! math-preview-reveal-at-point #t)`)
	buf.SetPoint(aStart)
	if got := evalFrontendScheme(t, app, `(if (math-preview-overlay-at) #t #f)`); got != scheme.Boolean(true) {
		t.Fatalf("expected #t at ov.Start even with reveal-at-point=#t")
	}
	buf.SetPoint(aStart + 1)
	if got := evalFrontendScheme(t, app, `(math-preview-overlay-at)`); got != scheme.Boolean(false) {
		t.Fatalf("expected #f strictly inside (Start, End) when reveal-at-point=#t, got %v", got)
	}
	evalFrontendScheme(t, app, `(set! math-preview-reveal-at-point #f)`)

	// Empty path or dirty overlay returns #f from (math-preview-overlay-at).
	evalFrontendScheme(t, app, fmt.Sprintf(`(editor-math-overlay-set! (list (cons 'id "tmp-nopath") (cons 'start %d) (cons 'end %d) (cons 'path "") (cons 'img-w 10) (cons 'img-h 10) (cons 'inline #t) (cons 'centered #f) (cons 'formula "a")))`, aStart, aEnd))
	buf.SetPoint(aStart)
	if got := evalFrontendScheme(t, app, `(math-preview-overlay-at)`); got != scheme.Boolean(false) {
		t.Fatalf("expected #f for empty path overlay, got %v", got)
	}
	evalFrontendScheme(t, app, fmt.Sprintf(`(editor-math-overlay-set! (list (cons 'id "tmp-dirty") (cons 'start %d) (cons 'end %d) (cons 'path "%s") (cons 'img-w 10) (cons 'img-h 10) (cons 'inline #t) (cons 'centered #f) (cons 'formula "a") (cons 'dirty #t)))`, aStart, aEnd, filepath.ToSlash(ovs[0].Path)))
	if got := evalFrontendScheme(t, app, `(math-preview-overlay-at)`); got != scheme.Boolean(false) {
		t.Fatalf("expected #f for dirty overlay, got %v", got)
	}

	// Restore clean overlays via cache hit.
	sendKeys(app, "C-c", "p")
	ovs = buf.MathOverlays()
	if len(ovs) != 2 {
		t.Fatalf("expected 2 clean overlays restored, got %+v", ovs)
	}

	// 2. (math-preview-clear-one!) variants: 0-arg (point + End fallback), integer offset, string id, alist.
	// 2a. 0-arg at point inside $a$.
	buf.SetPoint(aStart + 1)
	if got := evalFrontendScheme(t, app, `(math-preview-clear-one!)`); got != scheme.Boolean(true) {
		t.Fatalf("(math-preview-clear-one!) = %v, want #t", got)
	}
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "b" {
		t.Fatalf("expected only $b$ to remain after 0-arg clear-one!, got %+v", cur)
	}
	if got := evalFrontendScheme(t, app, `(math-preview-clear-one!)`); got != scheme.Boolean(false) {
		t.Fatalf("second (math-preview-clear-one!) = %v, want #f", got)
	}

	// 2b. 0-arg fallback at ov.End ($b$|).
	buf.SetPoint(bEnd)
	if got := evalFrontendScheme(t, app, `(math-preview-clear-one!)`); got != scheme.Boolean(true) {
		t.Fatalf("(math-preview-clear-one!) at ov.End = %v, want #t", got)
	}
	if got := len(buf.MathOverlays()); got != 0 {
		t.Fatalf("expected 0 overlays after End fallback, got %d", got)
	}

	// Restore both overlays via cache.
	sendKeys(app, "C-c", "p")
	ovs = buf.MathOverlays()
	if len(ovs) != 2 {
		t.Fatalf("expected 2 overlays restored, got %+v", ovs)
	}

	// 2c. 1 integer offset arg: cancels only $a$, leaves $b$ rendered; ov.End offset returns #f.
	if got := evalFrontendScheme(t, app, fmt.Sprintf(`(math-preview-clear-one! %d)`, aEnd)); got != scheme.Boolean(false) {
		t.Fatalf("(math-preview-clear-one! aEnd) = %v, want #f", got)
	}
	if got := evalFrontendScheme(t, app, fmt.Sprintf(`(math-preview-clear-one! %d)`, aStart)); got != scheme.Boolean(true) {
		t.Fatalf("(math-preview-clear-one! aStart) = %v, want #t", got)
	}
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "b" {
		t.Fatalf("expected only $b$ after offset clear-one!, got %+v", cur)
	}

	// 2d. 1 string id arg: cancels only $b$.
	if got := evalFrontendScheme(t, app, `(math-preview-clear-one! "nonexistent-id")`); got != scheme.Boolean(false) {
		t.Fatalf("(math-preview-clear-one! unknown-id) = %v, want #f", got)
	}
	if got := evalFrontendScheme(t, app, fmt.Sprintf(`(math-preview-clear-one! "%s")`, ovs[1].ID)); got != scheme.Boolean(true) {
		t.Fatalf("(math-preview-clear-one! id) = %v, want #t", got)
	}
	if got := len(buf.MathOverlays()); got != 0 {
		t.Fatalf("expected 0 overlays after id clear-one!, got %d", got)
	}

	// 2e. 1 alist arg: full overlay alist ('id), minimal ('id) alist, and ('start) alist.
	sendKeys(app, "C-c", "p")
	ovs = buf.MathOverlays()
	buf.SetPoint(aStart)
	if got := evalFrontendScheme(t, app, `(math-preview-clear-one! (math-preview-overlay-at))`); got != scheme.Boolean(true) {
		t.Fatalf("(math-preview-clear-one! overlay-alist) = %v, want #t", got)
	}
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "b" {
		t.Fatalf("expected only $b$ after overlay-alist clear-one!, got %+v", cur)
	}
	if got := evalFrontendScheme(t, app, fmt.Sprintf(`(math-preview-clear-one! (list (cons 'id "%s")))`, ovs[1].ID)); got != scheme.Boolean(true) {
		t.Fatalf("(math-preview-clear-one! id-only-alist) = %v, want #t", got)
	}
	if got := len(buf.MathOverlays()); got != 0 {
		t.Fatalf("expected 0 overlays after id-only-alist clear-one!, got %d", got)
	}
	sendKeys(app, "C-c", "p")
	if got := evalFrontendScheme(t, app, fmt.Sprintf(`(math-preview-clear-one! (list (cons 'start %d)))`, bStart+1)); got != scheme.Boolean(true) {
		t.Fatalf("(math-preview-clear-one! start-alist) = %v, want #t", got)
	}
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "a" {
		t.Fatalf("expected only $a$ after start-alist clear-one!, got %+v", cur)
	}

	// 2f. math-preview-clear-at-point command echoes status and clears single overlay.
	sendKeys(app, "C-c", "p")
	buf.SetPoint(aStart + 1)
	evalFrontendScheme(t, app, `(call-command 'math-preview-clear-at-point)`)
	if sess.Message() != "Cleared math preview at point" {
		t.Fatalf("clear-at-point msg = %q, want %q", sess.Message(), "Cleared math preview at point")
	}
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "b" {
		t.Fatalf("expected only $b$ after clear-at-point, got %+v", cur)
	}
	evalFrontendScheme(t, app, `(call-command 'math-preview-clear-at-point)`)
	if sess.Message() != "No math preview at point" {
		t.Fatalf("empty clear-at-point msg = %q, want %q", sess.Message(), "No math preview at point")
	}

	// 3. Space (" " and "SPC") cancels active preview under cursor without inserting ' '.
	sendKeys(app, "C-c", "p")
	ovs = buf.MathOverlays()
	if len(ovs) != 2 {
		t.Fatalf("expected 2 overlays before Space tests, got %+v", ovs)
	}

	// 3a. Cursor at ov.Start -> pressing " " cancels ONLY $a$, leaves $b$ rendered, buffer text unchanged!
	buf.SetPoint(aStart)
	sendKeys(app, " ")
	if buf.Text() != doc {
		t.Fatalf("Space on active overlay modified buffer text: %q, want %q", buf.Text(), doc)
	}
	if buf.Point() != aStart {
		t.Fatalf("Space on active overlay moved point: %d, want %d", buf.Point(), aStart)
	}
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "b" {
		t.Fatalf("after Space on $a$, overlays = %+v, want only $b$", cur)
	}
	if sess.Message() != "Cleared math preview at point" {
		t.Fatalf("after Space message = %q, want %q", sess.Message(), "Cleared math preview at point")
	}

	// 3b. Cursor inside [Start, End) -> pressing "SPC" cancels ONLY $a$ as well.
	sendKeys(app, "C-c", "p")
	buf.SetPoint(aStart + 1)
	sendKeys(app, "SPC")
	if buf.Text() != doc {
		t.Fatalf("SPC inside overlay modified buffer text: %q, want %q", buf.Text(), doc)
	}
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "b" {
		t.Fatalf("after SPC on $a$, overlays = %+v, want only $b$", cur)
	}

	// 3c. Non-Space keys (C-f, C-b, C-c pending prefix, C-u prefix arg) still work when cursor sits on active overlay!
	sendKeys(app, "C-c", "p")
	buf.SetPoint(bStart)
	sendKeys(app, "C-f")
	if buf.Point() != bStart+1 {
		t.Fatalf("C-f on active overlay moved point to %d, want %d", buf.Point(), bStart+1)
	}
	sendKeys(app, "C-b")
	if buf.Point() != bStart {
		t.Fatalf("C-b on active overlay moved point to %d, want %d", buf.Point(), bStart)
	}
	if got := len(buf.MathOverlays()); got != 2 {
		t.Fatalf("navigation keys unexpectedly cancelled overlay: %+v", buf.MathOverlays())
	}
	// Prefix key C-c followed by Space must NOT hijack pending key handling.
	sendKeys(app, "C-c", " ")
	if got := len(buf.MathOverlays()); got != 2 || buf.Text() != doc {
		t.Fatalf("C-c SPC hijacked pending key: overlays=%+v text=%q", buf.MathOverlays(), buf.Text())
	}
	// Universal arg C-u 2 C-f moves 2 chars forward on overlay without cancelling it,
	// while C-u 2 Space invokes the bound minor-mode command (math-preview-clear-at-point)
	// and clears the prefix arg cleanly.
	buf.SetPoint(aStart)
	sendKeys(app, "C-u", "2", "C-f")
	if buf.Point() != aStart+2 {
		t.Fatalf("C-u 2 C-f on overlay moved point to %d, want %d", buf.Point(), aStart+2)
	}
	if got := len(buf.MathOverlays()); got != 2 {
		t.Fatalf("C-u 2 C-f cleared overlay: %+v", buf.MathOverlays())
	}
	buf.SetPoint(aStart)
	sendKeys(app, "C-u", "2", " ")
	if buf.Text() != doc {
		t.Fatalf("C-u 2 SPC on overlay modified buffer text: %q, want %q", buf.Text(), doc)
	}
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "b" {
		t.Fatalf("C-u 2 SPC should clear only $a$, got %+v", cur)
	}
	if got := evalFrontendScheme(t, app, `(list editor-arg-reading editor-current-arg)`); !editorExprEqual(got, scheme.MakeList(scheme.Boolean(false), scheme.Boolean(false))) {
		t.Fatalf("C-u 2 SPC left prefix arg dirty: %v", got)
	}
	sendKeys(app, "C-c", "p")
	if got := len(buf.MathOverlays()); got != 2 {
		t.Fatalf("restore after C-u 2 SPC failed: %+v", buf.MathOverlays())
	}

	// 3d. Introspection fidelity (C-h k / C-h b) + modal prompt isolation.
	// Cursor ON active preview -> C-h k + " " (and "SPC") reports math-preview-clear-at-point
	// with its docstring WITHOUT cancelling the preview.
	buf.SetPoint(bStart)
	sendKeys(app, "C-h", "k", " ")
	if !sess.FloatBufferVisible() || sess.ActiveBuffer().Name() != "*Help*" {
		t.Fatalf("C-h k SPC expected floating *Help*, got visible=%v buf=%q", sess.FloatBufferVisible(), sess.ActiveBuffer().Name())
	}
	if msg := sess.Message(); !strings.Contains(msg, "math-preview-clear-at-point") || !strings.Contains(msg, "Clear the math preview overlay at point.") {
		t.Fatalf("C-h k SPC while on overlay msg = %q, want math-preview-clear-at-point + docstring", msg)
	}
	if helpText := sess.ActiveBuffer().Text(); !strings.Contains(helpText, "math-preview-clear-at-point") || !strings.Contains(helpText, "Clear the math preview overlay at point.") {
		t.Fatalf("C-h k SPC *Help* text missing expected details:\n%s", helpText)
	}
	sendKeys(app, "q")
	if got := len(buf.MathOverlays()); got != 2 {
		t.Fatalf("C-h k SPC cleared overlay: %+v", buf.MathOverlays())
	}
	sendKeys(app, "C-h", "k", "SPC")
	if msg := sess.Message(); !strings.Contains(msg, "math-preview-clear-at-point") {
		t.Fatalf("C-h k \"SPC\" while on overlay msg = %q, want math-preview-clear-at-point", msg)
	}
	sendKeys(app, "q")
	if got := len(buf.MathOverlays()); got != 2 {
		t.Fatalf("C-h k \"SPC\" cleared overlay: %+v", buf.MathOverlays())
	}

	// C-h b while cursor sits on active preview lists Active Minor / Overlay Bindings and math-preview-clear-at-point.
	sendKeys(app, "C-h", "b")
	if !sess.FloatBufferVisible() || sess.ActiveBuffer().Name() != "*Bindings*" {
		t.Fatalf("C-h b active buffer = %q (float=%v), want floating *Bindings*", sess.ActiveBuffer().Name(), sess.FloatBufferVisible())
	}
	bindingsText := sess.ActiveBuffer().Text()
	if !strings.Contains(bindingsText, "Active Minor / Overlay Bindings") || !strings.Contains(bindingsText, "math-preview-clear-at-point") {
		t.Fatalf("*Bindings* while on active overlay missing minor-mode section:\n%s", bindingsText)
	}
	sendKeys(app, "q")
	buf = sess.ActiveBuffer()

	// Pressing " " now cancels ONLY $b$ (leaving $a$ intact) -> C-h k + " " reports self-insert-command!
	buf.SetPoint(bStart)
	sendKeys(app, " ")
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "a" {
		t.Fatalf("Space on $b$ should leave only $a$, got %+v", cur)
	}
	sendKeys(app, "C-h", "k", " ")
	if msg := sess.Message(); !strings.Contains(msg, "self-insert-command") {
		t.Fatalf("C-h k SPC after clearing overlay msg = %q, want self-insert-command", msg)
	}
	sendKeys(app, "q")
	// C-h b off overlay must NOT show Active Minor / Overlay Bindings.
	sendKeys(app, "C-h", "b")
	if strings.Contains(sess.ActiveBuffer().Text(), "Active Minor / Overlay Bindings") {
		t.Fatalf("*Bindings* off overlay unexpectedly showed Active Minor / Overlay Bindings:\n%s", sess.ActiveBuffer().Text())
	}
	sendKeys(app, "q")
	buf = sess.ActiveBuffer()

	// Restore both overlays before modal isolation checks.
	sendKeys(app, "C-c", "p")
	if got := len(buf.MathOverlays()); got != 2 {
		t.Fatalf("restore before modal isolation failed: %+v", buf.MathOverlays())
	}

	// isearch: C-s then " " inside isearch while point sits on $b$.
	buf.SetPoint(bStart)
	sendKeys(app, "C-s", " ")
	mb := sess.Minibuffer()
	if !mb.Active || mb.Input != " " {
		t.Fatalf("isearch Space while on overlay: active=%v input=%q, want active input=\" \"", mb.Active, mb.Input)
	}
	sendKeys(app, "C-g")
	if got := len(buf.MathOverlays()); got != 2 {
		t.Fatalf("isearch Space cleared overlay: %+v", buf.MathOverlays())
	}

	// Simple minibuffer (M-: eval prompt): Space types into minibuffer, not caught by math-preview-overlay.
	buf.SetPoint(bStart)
	sendKeys(app, "M-:")
	sendKeys(app, "1", " ")
	if !sess.Minibuffer().Active || sess.Minibuffer().Input != "1 " {
		t.Fatalf("minibuffer Space while on overlay: active=%v input=%q", sess.Minibuffer().Active, sess.Minibuffer().Input)
	}
	sendKeys(app, "C-g")
	if got := len(buf.MathOverlays()); got != 2 {
		t.Fatalf("minibuffer Space cleared overlay: %+v", buf.MathOverlays())
	}

	// query-replace (M-%): Space accepts replacement even when match overlaps active overlay!
	buf.SetPoint(bStart)
	sendKeys(app, "M-%")
	sendText(app, "b\r")
	sendText(app, "c\r")
	sendKeys(app, " ")
	if !strings.Contains(buf.Text(), "$c$") {
		t.Fatalf("query-replace Space while on overlay failed to replace: %q", buf.Text())
	}
	// Undo back to clean doc and re-render for remaining edge cases.
	buf.Delete(0, buf.Len())
	buf.Insert(0, doc)
	sendKeys(app, "C-c", "p")
	if got := len(buf.MathOverlays()); got != 2 {
		t.Fatalf("restore failed: %+v", buf.MathOverlays())
	}

	// 3e. Cursor right AFTER ov.End ($a$|) -> C-h k " " reports self-insert-command, and Space inserts ' ' normally without cancelling!
	buf.SetPoint(aEnd)
	sendKeys(app, "C-h", "k", " ")
	if msg := sess.Message(); !strings.Contains(msg, "self-insert-command") {
		t.Fatalf("C-h k SPC at ov.End msg = %q, want self-insert-command", msg)
	}
	sendKeys(app, "q")
	sendKeys(app, " ")
	wantAfterEnd := "Alpha $a$  middle $b$ omega\n"
	if buf.Text() != wantAfterEnd {
		t.Fatalf("Space at ov.End text = %q, want %q", buf.Text(), wantAfterEnd)
	}
	if cur := buf.MathOverlays(); len(cur) != 2 || cur[0].Dirty || cur[1].Dirty {
		t.Fatalf("Space at ov.End should keep both overlays clean, got %+v", cur)
	}
	// Restore clean doc.
	buf.Delete(0, buf.Len())
	buf.Insert(0, doc)
	sendKeys(app, "C-c", "p")

	// 3f. reveal-at-point=#t and cursor strictly inside (Start, End) -> C-h k " " reports self-insert-command and Space inserts ' ' normally!
	evalFrontendScheme(t, app, `(set! math-preview-reveal-at-point #t)`)
	buf.SetPoint(aStart + 1)
	sendKeys(app, "C-h", "k", " ")
	if msg := sess.Message(); !strings.Contains(msg, "self-insert-command") {
		t.Fatalf("C-h k SPC inside revealed overlay msg = %q, want self-insert-command", msg)
	}
	sendKeys(app, "q")
	sendKeys(app, " ")
	if !strings.Contains(buf.Text(), "$ a$") {
		t.Fatalf("Space inside revealed overlay text = %q, want $ a$", buf.Text())
	}
	evalFrontendScheme(t, app, `(set! math-preview-reveal-at-point #f)`)
	buf.Delete(0, buf.Len())
	buf.Insert(0, doc)
	sendKeys(app, "C-c", "p")

	// 3g. math-preview-clear-on-space=#f -> C-h k " " reports self-insert-command and Space inserts ' ' normally even at ov.Start!
	evalFrontendScheme(t, app, `(set! math-preview-clear-on-space #f)`)
	buf.SetPoint(aStart)
	sendKeys(app, "C-h", "k", " ")
	if msg := sess.Message(); !strings.Contains(msg, "self-insert-command") {
		t.Fatalf("C-h k SPC with clear-on-space=#f msg = %q, want self-insert-command", msg)
	}
	sendKeys(app, "q")
	sendKeys(app, " ")
	if !strings.HasPrefix(buf.Text(), "Alpha  $a$") {
		t.Fatalf("Space with clear-on-space=#f text = %q, want prefix 'Alpha  $a$'", buf.Text())
	}
	evalFrontendScheme(t, app, `(set! math-preview-clear-on-space #t)`)

	// 4. Async pending cancellation: (math-preview-clear-one!) drops in-flight $slow$ request so it won't re-apply.
	buf.Delete(0, buf.Len())
	buf.Insert(0, "$slow$ and $b$\n")
	slowStart := 0
	sendKeys(app, "C-c", "p")
	// Clear $slow$ immediately by offset while its 80ms mock response is in-flight.
	evalFrontendScheme(t, app, fmt.Sprintf(`(math-preview-clear-one! %d)`, slowStart+1))
	ovs = waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 1 && o[0].Formula == "b"
	})
	time.Sleep(150 * time.Millisecond)
	app.Session().DrainEvents()
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "b" {
		t.Fatalf("cancelled in-flight $slow$ re-appeared: %+v", cur)
	}

	// Also verify cancelling pending request by string ov-id.
	buf.Delete(0, buf.Len())
	buf.Insert(0, "$slow$ and $b$\n")
	evalFrontendScheme(t, app, `(begin (set! math-preview-scale 1.25) (call-command 'math-preview-all))`)
	slowID := evalFrontendScheme(t, app, `(let loop ((rest math-preview-pending)) (if (null? rest) "" (if (string=? (alist-get (cdr (car rest)) 'formula) "slow") (alist-get (cdr (car rest)) 'ov-id) (loop (cdr rest)))))`).Print()
	if slowID == "" {
		t.Fatalf("expected pending request for $slow$")
	}
	if got := evalFrontendScheme(t, app, fmt.Sprintf(`(math-preview-clear-one! "%s")`, slowID)); got != scheme.Boolean(false) {
		t.Fatalf("expected #f when clearing pending-only overlay by id, got %v", got)
	}
	ovs = waitFrontendOverlays(t, app, 4*time.Second, func(o []editor.MathOverlay) bool {
		return len(o) == 1 && o[0].Formula == "b"
	})
	time.Sleep(150 * time.Millisecond)
	app.Session().DrainEvents()
	if cur := buf.MathOverlays(); len(cur) != 1 || cur[0].Formula != "b" {
		t.Fatalf("cancelled by-id in-flight $slow$ re-appeared: %+v", cur)
	}
}
