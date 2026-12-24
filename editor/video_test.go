package editor

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type mockVideoBackend struct {
	openPath    string
	openErr     error
	closedCount int
	paused      bool
	seekDeltas  []float64
	volume      float64
	speed       float64
	state       VideoState
}

func (m *mockVideoBackend) Open(path string) error {
	m.openPath = path
	if m.openErr != nil {
		return m.openErr
	}
	m.state.Path = path
	return nil
}

func (m *mockVideoBackend) Close() {
	m.closedCount++
}

func (m *mockVideoBackend) TogglePause() bool {
	m.paused = !m.paused
	m.state.Paused = m.paused
	return m.paused
}

func (m *mockVideoBackend) Seek(deltaSec float64) {
	m.seekDeltas = append(m.seekDeltas, deltaSec)
	m.state.Position += deltaSec
}

func (m *mockVideoBackend) SetVolume(vol float64) {
	m.volume = vol
	m.state.Volume = vol
}

func (m *mockVideoBackend) SetSpeed(speed float64) {
	m.speed = speed
	m.state.Speed = speed
}

func (m *mockVideoBackend) State() VideoState {
	return m.state
}

func TestIsVideoFile(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"movie.mp4", true},
		{"movie.MP4", true},
		{"/tmp/dir/clip.mkv", true},
		{"clip.WebM", true},
		{"clip.mov", true},
		{"clip.AVI", true},
		{"clip.m4v", true},
		{"clip.flv", true},
		{"clip.wmv", true},
		{"stream.ts", true},
		{"stream.TS", true},
		{"photo.png", false},
		{"readme.md", false},
		{"noext", false},
		{"", false},
		{"movie.mp4.txt", false},
	}
	for _, tc := range cases {
		if got := IsVideoFile(tc.path); got != tc.want {
			t.Errorf("IsVideoFile(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestNewVideoBuffer(t *testing.T) {
	buf := NewVideoBuffer("clip.mp4", "/tmp/clip.mp4")
	if !buf.ReadOnly() {
		t.Fatalf("expected video buffer to be read-only")
	}
	if buf.Name() != "clip.mp4" || buf.Path() != "/tmp/clip.mp4" {
		t.Fatalf("unexpected name/path: %q / %q", buf.Name(), buf.Path())
	}
	if buf.ModeName() != "Video" {
		t.Fatalf("expected ModeName Video, got %q", buf.ModeName())
	}
	if buf.VideoView == nil || buf.VideoView.Path != "/tmp/clip.mp4" {
		t.Fatalf("unexpected VideoView: %+v", buf.VideoView)
	}
	buf.Insert(0, "hello")
	if buf.Len() != 0 {
		t.Fatalf("expected read-only video buffer to remain empty, got len %d", buf.Len())
	}
}

func TestRenderWindowPaneStandaloneVideo(t *testing.T) {
	buf := NewVideoBuffer("demo.mp4", "/tmp/demo.mp4")

	scr := NewScreen(60, 20)
	win := &Window{
		ID:     1,
		Buffer: buf,
		X:      0,
		Y:      0,
		Width:  60,
		Height: 19, // vh = 18 with mode line
	}
	var placements []VideoPlacement
	cfg := renderConfig{
		theme:        DraculaTheme,
		showModeLine: true,
		videos:       &placements,
	}
	_, _, cvis := renderWindowPane(scr, win, true, "demo.mp4", "Video", &cfg)
	if cvis {
		t.Errorf("expected cursorVisible=false in video-mode buffer")
	}
	if got := screenRowText(scr, 0); !strings.Contains(got, "[Video: demo.mp4]") {
		t.Errorf("unexpected TUI fallback: %q", got)
	}
	if len(placements) != 1 {
		t.Fatalf("expected 1 VideoPlacement, got %d", len(placements))
	}
	p := placements[0]
	if p.IsFloat || p.Path != "/tmp/demo.mp4" || p.CellX != 0 || p.CellY != 0 || p.CellW != 60 || p.CellH != 18 ||
		p.ClipX != 0 || p.ClipY != 0 || p.ClipW != 60 || p.ClipH != 18 {
		t.Errorf("unexpected standalone video placement: %+v", p)
	}
}

func TestFloatWindowVideoPreview(t *testing.T) {
	fw := &FloatWindow{
		Title:     "Video",
		Anchor:    FloatAnchorCenter,
		Border:    true,
		VideoPath: "/tmp/trailer.mkv",
	}
	_, _, w, h := ComputeFloatRect(80, 24, fw)
	if w != 48 || h != 18 {
		t.Fatalf("ComputeFloatRect video default = %dx%d, want 48x18", w, h)
	}

	// Clamps on small screen.
	_, _, sw, sh := ComputeFloatRect(30, 12, fw)
	if sw != 30 || sh != 11 {
		t.Fatalf("ComputeFloatRect small screen = %dx%d, want 30x11", sw, sh)
	}

	sess := NewSession(80, 24, nil)
	sess.Float = fw
	sess.Render()

	if len(sess.Videos()) != 1 {
		t.Fatalf("expected 1 float VideoPlacement, got %d", len(sess.Videos()))
	}
	p := sess.Videos()[0]
	ix, iy, iw, ih := ComputeFloatInnerRect(80, 24, fw)
	if p.Path != "/tmp/trailer.mkv" || p.CellX != ix || p.CellY != iy || p.CellW != iw || p.CellH != ih ||
		p.ClipX != ix || p.ClipY != iy || p.ClipW != iw || p.ClipH != ih || !p.IsFloat {
		t.Errorf("unexpected float VideoPlacement: %+v (inner %d,%d %dx%d)", p, ix, iy, iw, ih)
	}
	if got := screenRowText(sess.Screen(), iy); !strings.Contains(got, "[Video: trailer.mkv]") {
		t.Errorf("expected float TUI fallback, got %q", got)
	}
}

func TestSessionOpenFileMP4(t *testing.T) {
	dir := t.TempDir()
	mp4Path := filepath.Join(dir, "sample.mp4")
	// Write non-UTF-8 binary bytes to ensure OpenFile does not load it as text.
	if err := os.WriteFile(mp4Path, []byte{0x00, 0xff, 0xfe, 0x01, 'f', 't', 'y', 'p'}, 0o644); err != nil {
		t.Fatal(err)
	}

	sess := NewSession(80, 24, nil)

	// Missing video file returns error.
	if _, err := sess.OpenFile(filepath.Join(dir, "missing.mp4")); err == nil {
		t.Fatalf("expected error for missing video file")
	}

	buf, err := sess.OpenFile(mp4Path)
	if err != nil {
		t.Fatalf("OpenFile(%q) failed: %v", mp4Path, err)
	}
	if buf.VideoView == nil || buf.VideoView.Path != mp4Path {
		t.Fatalf("expected VideoView with path %q, got %+v", mp4Path, buf.VideoView)
	}
	if buf.Len() != 0 {
		t.Errorf("expected video buffer to have no text bytes, got len %d", buf.Len())
	}

	sess.Render()
	vids := sess.Videos()
	if len(vids) != 1 || vids[0].Path != mp4Path || vids[0].IsFloat {
		t.Errorf("Session.Videos() = %+v, want 1 non-float placement for %q", vids, mp4Path)
	}
}

func TestSessionVideoBackendDelegation(t *testing.T) {
	sess := NewSession(80, 24, nil)

	// Safe no-ops when backend is nil.
	if err := sess.OpenVideo("/tmp/a.mp4"); err != nil {
		t.Fatalf("OpenVideo with nil backend returned %v", err)
	}
	if sess.VideoTogglePause() {
		t.Fatalf("VideoTogglePause with nil backend should return false")
	}
	sess.VideoSeek(5.0)
	sess.VideoSetVolume(80)
	sess.VideoSetSpeed(1.5)
	if st := sess.VideoState(); st != (VideoState{}) {
		t.Fatalf("VideoState with nil backend = %+v, want zero", st)
	}
	sess.CloseVideo()

	mock := &mockVideoBackend{
		state: VideoState{
			Duration: 120.0,
			Volume:   100.0,
			Speed:    1.0,
			Width:    1920,
			Height:   1080,
		},
	}
	sess.SetVideoBackend(mock)

	if err := sess.OpenVideo("/tmp/test.mp4"); err != nil {
		t.Fatalf("OpenVideo failed: %v", err)
	}
	if mock.openPath != "/tmp/test.mp4" {
		t.Errorf("mock.openPath = %q, want /tmp/test.mp4", mock.openPath)
	}

	if paused := sess.VideoTogglePause(); !paused {
		t.Errorf("expected first VideoTogglePause to return true")
	}
	sess.VideoSeek(10.5)
	sess.VideoSetVolume(65.0)
	sess.VideoSetSpeed(1.25)

	st := sess.VideoState()
	if st.Path != "/tmp/test.mp4" || !st.Paused || st.Position != 10.5 || st.Volume != 65.0 || st.Speed != 1.25 || st.Width != 1920 || st.Height != 1080 {
		t.Errorf("unexpected VideoState: %+v", st)
	}

	mock.openErr = errors.New("decode failed")
	if err := sess.OpenVideo("/tmp/bad.mp4"); err == nil {
		t.Errorf("expected OpenVideo error to propagate")
	}

	sess.Quit()
	if mock.closedCount != 1 {
		t.Errorf("expected Quit() to call CloseVideo() once, got %d", mock.closedCount)
	}
}
