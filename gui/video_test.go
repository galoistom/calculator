//go:build gui && (linux || darwin || freebsd)

package gui

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestMPVRenderSWFrame(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skipf("ffmpeg not available: %v", err)
	}

	tmpDir := t.TempDir()
	videoPath := filepath.Join(tmpDir, "testsrc.mp4")
	cmd := exec.Command(ffmpegPath,
		"-y",
		"-f", "lavfi",
		"-i", "testsrc=duration=0.3:size=64x48:rate=10",
		"-pix_fmt", "yuv420p",
		videoPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg failed: %v\n%s", err, out)
	}

	p := newVideoRenderer(nil)
	wakeCh := make(chan struct{}, 32)
	p.onWake = func() {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
	defer p.Close()

	if err := p.Open(videoPath); err != nil {
		t.Fatalf("Open(%q) failed: %v", videoPath, err)
	}

	const w, h = 64, 48
	var renderedNonZero bool
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		p.drainEventsLocked()
		flags := mpvRenderContextUpdate(p.rctx)
		if (flags&mpvRenderUpdateFrame) != 0 || p.frameDirty.Swap(false) {
			if p.renderToBufferLocked(w, h) {
				for i := 0; i+2 < len(p.buf); i += 4 {
					if p.buf[i] != 0 || p.buf[i+1] != 0 || p.buf[i+2] != 0 {
						renderedNonZero = true
						break
					}
				}
			}
		}
		p.mu.Unlock()
		if renderedNonZero {
			break
		}
		select {
		case <-wakeCh:
		case <-time.After(20 * time.Millisecond):
		}
	}
	if !renderedNonZero {
		t.Fatalf("expected non-zero RGB pixels from mpv SW render, got all zeros (state=%+v)", p.State())
	}

	if !p.TogglePause() {
		t.Fatalf("expected TogglePause() to pause playback")
	}
	p.Seek(0.1)
	p.SetVolume(55)
	p.SetSpeed(1.5)
	st := p.State()
	if st.Path != videoPath {
		t.Fatalf("State().Path = %q, want %q", st.Path, videoPath)
	}
	if !st.Paused {
		t.Fatalf("State().Paused = false, want true")
	}
	if st.Volume != 55 {
		t.Fatalf("State().Volume = %v, want 55", st.Volume)
	}
	if st.Speed != 1.5 {
		t.Fatalf("State().Speed = %v, want 1.5", st.Speed)
	}
}

func TestComputeClippedVideoRects(t *testing.T) {
	target := sdlFRect{X: 100, Y: 50, W: 200, H: 100}
	clip := sdlFRect{X: 150, Y: 50, W: 100, H: 80}
	src, dst, ok := computeClippedVideoRects(400, 200, target, clip)
	if !ok {
		t.Fatal("expected visible clipped rects")
	}
	if dst != (sdlFRect{X: 150, Y: 50, W: 100, H: 80}) {
		t.Fatalf("dst = %+v, want {X:150 Y:50 W:100 H:80}", dst)
	}
	if src != (sdlFRect{X: 100, Y: 0, W: 200, H: 160}) {
		t.Fatalf("src = %+v, want {X:100 Y:0 W:200 H:160}", src)
	}

	// Disjoint clip should return ok=false.
	_, _, ok = computeClippedVideoRects(400, 200, target, sdlFRect{X: 400, Y: 50, W: 50, H: 50})
	if ok {
		t.Fatal("expected disjoint clip to return ok=false")
	}
}
