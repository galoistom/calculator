package editorapp

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"testing"

	"calculator/editor"
	"calculator/internal/scheme"
)

type mockVideoBackend struct {
	state      editor.VideoState
	openErr    error
	openCalls  int
	closeCalls int
}

func newMockVideoBackend() *mockVideoBackend {
	return &mockVideoBackend{
		state: editor.VideoState{
			Volume: 50,
			Speed:  1.0,
		},
	}
}

func (m *mockVideoBackend) Open(path string) error {
	m.openCalls++
	if m.openErr != nil {
		m.state.Error = m.openErr.Error()
		return m.openErr
	}
	m.state.Path = path
	m.state.Paused = false
	m.state.Position = 0
	m.state.Duration = 120.0
	m.state.Width = 1280
	m.state.Height = 720
	m.state.Error = ""
	if m.state.Speed == 0 {
		m.state.Speed = 1.0
	}
	return nil
}

func (m *mockVideoBackend) Close() {
	m.closeCalls++
	m.state.Path = ""
	m.state.Paused = false
	m.state.Position = 0
	m.state.Duration = 0
	m.state.Width = 0
	m.state.Height = 0
}

func (m *mockVideoBackend) TogglePause() bool {
	m.state.Paused = !m.state.Paused
	return m.state.Paused
}

func (m *mockVideoBackend) Seek(deltaSec float64) {
	m.state.Position += deltaSec
	if m.state.Position < 0 {
		m.state.Position = 0
	}
}

func (m *mockVideoBackend) SetVolume(vol float64) {
	m.state.Volume = vol
}

func (m *mockVideoBackend) SetSpeed(speed float64) {
	m.state.Speed = speed
}

func (m *mockVideoBackend) State() editor.VideoState {
	return m.state
}

func TestEditorFloatVideoExtensions(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "hello")
	sess := app.Session()

	// editor-float-open! with 'video opt
	evalFloatExpr(t, app, `(editor-float-open! '("video") (list (cons 'video "/tmp/clip.mp4") (cons 'title "Clip")))`)
	fw := sess.GetFloat()
	if fw == nil {
		t.Fatalf("expected active float")
	}
	if fw.VideoPath != "/tmp/clip.mp4" {
		t.Fatalf("VideoPath = %q, want /tmp/clip.mp4", fw.VideoPath)
	}
	if fw.Title != "Clip" {
		t.Fatalf("Title = %q, want Clip", fw.Title)
	}

	// editor-float-open-video! defaults: anchor='center, border=#t, width=48, height=18
	evalFloatExpr(t, app, `(editor-float-open-video! "/tmp/movie.mkv")`)
	fw = sess.GetFloat()
	if fw == nil {
		t.Fatalf("expected active float from editor-float-open-video!")
	}
	if fw.VideoPath != "/tmp/movie.mkv" {
		t.Fatalf("VideoPath = %q, want /tmp/movie.mkv", fw.VideoPath)
	}
	if fw.Anchor != editor.FloatAnchorCenter || !fw.Border || fw.Width != 48 || fw.Height != 18 || fw.AutoCursor {
		t.Fatalf("unexpected defaults: anchor=%v border=%v w=%d h=%d autoCursor=%v", fw.Anchor, fw.Border, fw.Width, fw.Height, fw.AutoCursor)
	}

	// editor-float-open-video! with custom opts
	evalFloatExpr(t, app, `(editor-float-open-video! "/tmp/demo.webm" (list (cons 'row 2) (cons 'col 4) (cons 'width 60) (cons 'height 20) (cons 'title "Demo")))`)
	fw = sess.GetFloat()
	if fw == nil || fw.Row != 2 || fw.Col != 4 || fw.Width != 60 || fw.Height != 20 || fw.Title != "Demo" || fw.AutoCursor {
		t.Fatalf("unexpected custom float video: %+v", fw)
	}

	// Invalid arg checks
	evalFloatExpectErr(t, app, `(editor-float-open! '() (list (cons 'video 123)))`)
	evalFloatExpectErr(t, app, `(editor-float-open-video!)`)
	evalFloatExpectErr(t, app, `(editor-float-open-video! 42)`)
	evalFloatExpectErr(t, app, `(editor-float-open-video! "/tmp/a.mp4" (list (cons 'unknown 1)))`)
}

func TestEditorVideoPrimitivesAndMode(t *testing.T) {
	dir := t.TempDir()
	videoPath := filepath.Join(dir, "sample.mp4")
	if err := os.WriteFile(videoPath, []byte("fake-mp4"), 0o644); err != nil {
		t.Fatalf("write video file: %v", err)
	}

	app := newTestEditorApp(t, "*scratch*", "hello")
	sess := app.Session()
	mock := newMockVideoBackend()
	sess.SetVideoBackend(mock)

	// Text buffer: not a video buffer
	if got := evalFloatExpr(t, app, `(editor-video-buffer?)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("editor-video-buffer? on text = %v, want #f", got)
	}

	// Direct primitives
	slashPath := filepath.ToSlash(videoPath)
	evalFloatExpr(t, app, `(editor-video-play! "`+slashPath+`")`)
	if mock.openCalls != 1 || mock.state.Path != videoPath {
		t.Fatalf("after play: openCalls=%d path=%q", mock.openCalls, mock.state.Path)
	}

	if got := evalFloatExpr(t, app, `(editor-video-toggle-pause!)`); !editorExprEqual(got, scheme.Boolean(true)) {
		t.Fatalf("first toggle-pause = %v, want #t", got)
	}
	evalFloatExpr(t, app, `(editor-video-seek! 12.5)`)
	evalFloatExpr(t, app, `(editor-video-set-volume! 75)`)
	evalFloatExpr(t, app, `(editor-video-set-speed! 1.5)`)

	if got := evalFloatExpr(t, app, `(alist-get (editor-video-info) 'path)`); !editorExprEqual(got, scheme.NewString(videoPath)) {
		t.Fatalf("info path = %v, want %q", got, videoPath)
	}
	if got := evalFloatExpr(t, app, `(alist-get (editor-video-info) 'paused)`); !editorExprEqual(got, scheme.Boolean(true)) {
		t.Fatalf("info paused = %v, want #t", got)
	}
	if got := evalFloatExpr(t, app, `(alist-get (editor-video-info) 'width)`); !editorExprEqual(got, scheme.Integer(1280)) {
		t.Fatalf("info width = %v, want 1280", got)
	}
	if got := evalFloatExpr(t, app, `(alist-get (editor-video-info) 'height)`); !editorExprEqual(got, scheme.Integer(720)) {
		t.Fatalf("info height = %v, want 720", got)
	}
	if math.Abs(mock.state.Position-12.5) > 1e-6 || math.Abs(mock.state.Volume-75) > 1e-6 || math.Abs(mock.state.Speed-1.5) > 1e-6 {
		t.Fatalf("unexpected state after primitives: %+v", mock.state)
	}

	evalFloatExpr(t, app, `(editor-video-stop!)`)
	if mock.closeCalls != 1 || mock.state.Path != "" {
		t.Fatalf("after stop: closeCalls=%d path=%q", mock.closeCalls, mock.state.Path)
	}

	// Error propagation from backend Open
	mock.openErr = errors.New("decode failed")
	evalFloatExpectErr(t, app, `(editor-video-play! "`+slashPath+`")`)
	mock.openErr = nil

	// Invalid primitive args
	evalFloatExpectErr(t, app, `(editor-video-play! 123)`)
	evalFloatExpectErr(t, app, `(editor-video-seek! "bad")`)
	evalFloatExpectErr(t, app, `(editor-video-set-volume! "bad")`)
	evalFloatExpectErr(t, app, `(editor-video-set-speed! "bad")`)

	// Open video file into a buffer and initialize video-mode
	evalFloatExpr(t, app, `(begin (editor-open-file! "`+slashPath+`") (editor-init-mode!))`)
	if got := evalFloatExpr(t, app, `(editor-video-buffer?)`); !editorExprEqual(got, scheme.Boolean(true)) {
		t.Fatalf("editor-video-buffer? on mp4 = %v, want #t", got)
	}
	if got := evalFloatExpr(t, app, `editor-current-mode`); !editorExprEqual(got, scheme.NewSymbol("video-mode")) {
		t.Fatalf("editor-current-mode = %v, want video-mode", got)
	}

	// Reset mock state for keybinding tests
	mock.state.Paused = false
	mock.state.Position = 20.0
	mock.state.Volume = 50.0
	mock.state.Speed = 1.0
	prevClose := mock.closeCalls

	sendKeys(app, "SPC")
	if !mock.state.Paused {
		t.Fatalf("after SPC: expected Paused=true")
	}
	sendKeys(app, "p")
	if mock.state.Paused {
		t.Fatalf("after p: expected Paused=false")
	}

	sendKeys(app, "RIGHT", "l", "LEFT")
	if math.Abs(mock.state.Position-25.0) > 1e-6 {
		t.Fatalf("after RIGHT/l/LEFT: Position=%v, want 25.0", mock.state.Position)
	}
	sendKeys(app, "h")
	if math.Abs(mock.state.Position-20.0) > 1e-6 {
		t.Fatalf("after h: Position=%v, want 20.0", mock.state.Position)
	}

	sendKeys(app, "UP", "+", "DOWN")
	if math.Abs(mock.state.Volume-55.0) > 1e-6 {
		t.Fatalf("after UP/+/DOWN: Volume=%v, want 55.0", mock.state.Volume)
	}
	sendKeys(app, "-")
	if math.Abs(mock.state.Volume-50.0) > 1e-6 {
		t.Fatalf("after -: Volume=%v, want 50.0", mock.state.Volume)
	}

	sendKeys(app, "]", "]", "[")
	if math.Abs(mock.state.Speed-1.25) > 1e-6 {
		t.Fatalf("after ]/]/[: Speed=%v, want 1.25", mock.state.Speed)
	}

	// 'q' stops playback and kills buffer
	sendKeys(app, "q")
	if mock.closeCalls != prevClose+1 {
		t.Fatalf("after q: closeCalls=%d, want %d", mock.closeCalls, prevClose+1)
	}
	if sess.ActiveBuffer().Name() != "*scratch*" {
		t.Fatalf("after q: active buffer = %q, want *scratch*", sess.ActiveBuffer().Name())
	}
}

func TestEditorVideoPopupCommands(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "hello")
	sess := app.Session()
	mock := newMockVideoBackend()
	sess.SetVideoBackend(mock)

	// Open popup via C-c v v -> type path -> RET
	sendKeys(app, "C-c", "v", "v")
	for _, r := range "/tmp/popup.mp4" {
		sendKeys(app, string(r))
	}
	sendKeys(app, "RET")

	fw := sess.GetFloat()
	if fw == nil || fw.VideoPath != "/tmp/popup.mp4" {
		t.Fatalf("expected floating video popup for /tmp/popup.mp4, got %+v", fw)
	}
	if mock.openCalls != 1 || mock.state.Path != "/tmp/popup.mp4" {
		t.Fatalf("expected backend Open(/tmp/popup.mp4), got calls=%d path=%q", mock.openCalls, mock.state.Path)
	}

	// Popup special handler controls
	sendKeys(app, "SPC")
	if !mock.state.Paused {
		t.Fatalf("expected popup SPC to pause")
	}

	// Quit popup via 'q'
	sendKeys(app, "q")
	if sess.FloatVisible() {
		t.Fatalf("expected float to be closed after popup quit")
	}
	if mock.closeCalls != 1 {
		t.Fatalf("expected CloseVideo() on popup quit, closeCalls=%d", mock.closeCalls)
	}
}
