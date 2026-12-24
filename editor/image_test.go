package editor

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsImageFile(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"photo.png", true},
		{"photo.PNG", true},
		{"/tmp/dir/image.jpg", true},
		{"image.JPEG", true},
		{"anim.gif", true},
		{"anim.Gif", true},
		{"readme.md", false},
		{"notes.org", false},
		{"noext", false},
		{"", false},
		{"file.png.txt", false},
	}
	for _, tc := range cases {
		if got := IsImageFile(tc.path); got != tc.want {
			t.Errorf("IsImageFile(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestNewImageBuffer(t *testing.T) {
	buf := NewImageBuffer("pic.png", "/tmp/pic.png", 320, 240)
	if !buf.ReadOnly() {
		t.Fatalf("expected image buffer to be read-only")
	}
	if buf.Name() != "pic.png" || buf.Path() != "/tmp/pic.png" {
		t.Fatalf("unexpected name/path: %q / %q", buf.Name(), buf.Path())
	}
	if buf.ImageView == nil {
		t.Fatalf("expected ImageView to be non-nil")
	}
	if buf.ImageView.Zoom != 1.0 {
		t.Fatalf("expected Zoom 1.0, got %v", buf.ImageView.Zoom)
	}
	if buf.ImageView.ImgWidth != 320 || buf.ImageView.ImgHeight != 240 {
		t.Fatalf("unexpected dimensions: %dx%d", buf.ImageView.ImgWidth, buf.ImageView.ImgHeight)
	}
	// Read-only buffer ignores edits.
	buf.Insert(0, "hello")
	if buf.Len() != 0 {
		t.Fatalf("expected read-only image buffer to remain empty, got len %d", buf.Len())
	}
}

func TestScanInlineImagesAndHelpers(t *testing.T) {
	content := strings.Join([]string{
		"# Heading",
		"Org file link: [[file:assets/a.png]]",
		"Org bare link: [[b.JPG][desc]]",
		"Markdown link: ![alt](sub/c.gif)",
		"Markdown titled: ![alt2](/abs/d.jpeg \"title\")",
		"Not an image: [[file:notes.org]] ![x](doc.pdf)",
	}, "\n")
	buf := newBufferFromBytes("doc.org", "/workspace/docs/doc.org", []byte(content))
	count := buf.ScanInlineImages()
	if count != 4 {
		t.Fatalf("ScanInlineImages() = %d, want 4", count)
	}

	want := map[int]string{
		1: filepath.Join("/workspace/docs", "assets/a.png"),
		2: filepath.Join("/workspace/docs", "b.JPG"),
		3: filepath.Join("/workspace/docs", "sub/c.gif"),
		4: "/abs/d.jpeg",
	}
	for line, wantPath := range want {
		img, ok := buf.InlineImageAt(line)
		if !ok {
			t.Fatalf("expected inline image at line %d", line)
		}
		if img.Path != wantPath {
			t.Errorf("line %d path = %q, want %q", line, img.Path, wantPath)
		}
		if img.Rows != 8 {
			t.Errorf("line %d rows = %d, want 8", line, img.Rows)
		}
	}
	if _, ok := buf.InlineImageAt(5); ok {
		t.Errorf("did not expect inline image at line 5")
	}

	buf.SetInlineImage(0, "/custom/top.png", 0)
	if img, ok := buf.InlineImageAt(0); !ok || img.Rows != 8 || img.Path != "/custom/top.png" {
		t.Errorf("SetInlineImage default rows failed: %+v, ok=%v", img, ok)
	}
	buf.RemoveInlineImage(0)
	if _, ok := buf.InlineImageAt(0); ok {
		t.Errorf("expected line 0 inline image to be removed")
	}
	buf.ClearInlineImages()
	if len(buf.InlineImages) != 0 {
		t.Errorf("expected ClearInlineImages to empty map")
	}
}

func TestRenderWindowPaneInlineImagesAndCursorOffset(t *testing.T) {
	for _, truncate := range []bool{true, false} {
		name := "truncate"
		if !truncate {
			name = "wrap"
		}
		t.Run(name, func(t *testing.T) {
			buf := NewBuffer("test.org", "line0\n[[file:pic.png]]\nline2\nline3")
			buf.InlineImagesEnabled = true
			buf.SetInlineImage(1, "/tmp/pic.png", 4)
			// Place point at start of line 2 ("line2").
			off2 := buf.LineColToOffset(2, 0)
			buf.SetPoint(off2)

			scr := NewScreen(40, 12)
			win := &Window{
				ID:              1,
				Buffer:          buf,
				Point:           off2,
				ShowLineNumbers: false,
				TruncateLines:   truncate,
				X:               0,
				Y:               0,
				Width:           40,
				Height:          11, // vh = 10 with mode line
			}
			var placements []ImagePlacement
			cfg := renderConfig{
				theme:        DraculaTheme,
				showModeLine: true,
				images:       &placements,
			}
			cx, cy, cvis := renderWindowPane(scr, win, true, "test.org", "Org", &cfg)
			if !cvis {
				t.Fatalf("expected cursor to be visible")
			}
			// Row 0: line0
			// Row 1: [[file:pic.png]]
			// Rows 2..5: 4 reserved inline image rows
			// Row 6: line2 (cursor should be at cy=6, cx=0!)
			if cy != 6 || cx != 0 {
				t.Fatalf("expected cursor at (0, 6), got (%d, %d)", cx, cy)
			}
			if got := screenRowText(scr, 2); !strings.Contains(got, "[img: pic.png]") {
				t.Errorf("expected TUI fallback on row 2, got %q", got)
			}
			if got := screenRowText(scr, 6); !strings.HasPrefix(got, "line2") {
				t.Errorf("expected line2 on row 6, got %q", got)
			}
			if len(placements) != 1 {
				t.Fatalf("expected 1 ImagePlacement, got %d", len(placements))
			}
			p := placements[0]
			if !p.IsInline || p.CellX != 0 || p.CellY != 2 || p.CellW != 40 || p.CellH != 4 || p.ClipY != 0 || p.ClipH != 10 {
				t.Errorf("unexpected ImagePlacement: %+v", p)
			}

			// Verify PosToOffset maps row 6 back to line 2.
			clickOff, ok := win.PosToOffset(2, 6, true, false)
			if !ok {
				t.Fatalf("PosToOffset failed")
			}
			if gotLine := buf.OffsetToLine(clickOff); gotLine != 2 {
				t.Errorf("PosToOffset row 6 -> line %d, want 2", gotLine)
			}
		})
	}
}

func TestRenderWindowPaneInlineImagePartialClip(t *testing.T) {
	buf := NewBuffer("clip.org", "a\nb\nc\nd\ne")
	buf.InlineImagesEnabled = true
	buf.SetInlineImage(3, "/tmp/bottom.png", 8)

	scr := NewScreen(30, 8)
	win := &Window{
		ID:            1,
		Buffer:        buf,
		TruncateLines: true,
		X:             0,
		Y:             0,
		Width:         30,
		Height:        7, // vh = 6
	}
	var placements []ImagePlacement
	cfg := renderConfig{
		theme:        DraculaTheme,
		showModeLine: true,
		images:       &placements,
	}
	renderWindowPane(scr, win, true, "clip.org", "Org", &cfg)
	if len(placements) != 1 {
		t.Fatalf("expected 1 placement, got %d", len(placements))
	}
	p := placements[0]
	// Line 3 is at row 3, so inline image starts at row 4 with CellH=8 (extends past vh=6),
	// clipped to ClipY=0, ClipH=6.
	if p.CellY != 4 || p.CellH != 8 || p.ClipY != 0 || p.ClipH != 6 {
		t.Errorf("unexpected partial clip placement: %+v", p)
	}
}

func TestRenderWindowPaneStandaloneImage(t *testing.T) {
	buf := NewImageBuffer("logo.png", "/tmp/logo.png", 100, 50)
	buf.ImageView.Zoom = 1.5
	buf.ImageView.PanX = 2.0
	buf.ImageView.PanY = -1.0

	scr := NewScreen(50, 20)
	win := &Window{
		ID:     1,
		Buffer: buf,
		X:      0,
		Y:      0,
		Width:  50,
		Height: 19, // vh = 18
	}
	var placements []ImagePlacement
	cfg := renderConfig{
		theme:        DraculaTheme,
		showModeLine: true,
		images:       &placements,
	}
	_, _, cvis := renderWindowPane(scr, win, true, "logo.png", "Image", &cfg)
	if cvis {
		t.Errorf("expected cursorVisible=false in image-mode buffer")
	}
	if got := screenRowText(scr, 0); !strings.Contains(got, "[Image: logo.png (Zoom: 150%)]") {
		t.Errorf("unexpected TUI fallback: %q", got)
	}
	if len(placements) != 1 {
		t.Fatalf("expected 1 placement, got %d", len(placements))
	}
	p := placements[0]
	if p.IsInline || p.CellW != 50 || p.CellH != 18 || p.Zoom != 1.5 || p.PanX != 2.0 || p.PanY != -1.0 {
		t.Errorf("unexpected standalone placement: %+v", p)
	}
}

func TestFloatWindowImagePreview(t *testing.T) {
	fw := &FloatWindow{
		Title:     "Preview",
		Anchor:    FloatAnchorCenter,
		Border:    true,
		ImagePath: "/tmp/preview.png",
		ImageZoom: 1.0,
	}
	_, _, w, h := ComputeFloatRect(80, 24, fw)
	if w != 40 || h != 16 {
		t.Fatalf("ComputeFloatRect image default = %dx%d, want 40x16", w, h)
	}

	sess := NewSession(80, 24, nil)
	sess.Float = fw
	sess.Render()

	if len(sess.Images()) != 1 {
		t.Fatalf("expected 1 float ImagePlacement, got %d", len(sess.Images()))
	}
	p := sess.Images()[0]
	ix, iy, iw, ih := ComputeFloatInnerRect(80, 24, fw)
	if p.Path != "/tmp/preview.png" || p.CellX != ix || p.CellY != iy || p.CellW != iw || p.CellH != ih || p.IsInline {
		t.Errorf("unexpected float ImagePlacement: %+v (inner %d,%d %dx%d)", p, ix, iy, iw, ih)
	}
	if got := screenRowText(sess.Screen(), iy); !strings.Contains(got, "[Image: preview.png]") {
		t.Errorf("expected float TUI fallback, got %q", got)
	}
}

func TestSessionOpenFilePNGAndImageHelpers(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "tiny.png")

	img := image.NewRGBA(image.Rect(0, 0, 12, 7))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	f, err := os.Create(pngPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	sess := NewSession(80, 24, nil)
	buf, err := sess.OpenFile(pngPath)
	if err != nil {
		t.Fatalf("OpenFile(%q) failed: %v", pngPath, err)
	}
	if buf.ImageView == nil {
		t.Fatalf("expected ImageView on opened PNG buffer")
	}
	if buf.ImageView.ImgWidth != 12 || buf.ImageView.ImgHeight != 7 {
		t.Errorf("decoded PNG dimensions = %dx%d, want 12x7", buf.ImageView.ImgWidth, buf.ImageView.ImgHeight)
	}

	if z := sess.ZoomImage(1.5); z != 1.5 {
		t.Errorf("ZoomImage(1.5) = %v, want 1.5", z)
	}
	sess.PanImage(3, -2)
	if buf.ImageView.PanX != 3 || buf.ImageView.PanY != -2 {
		t.Errorf("PanImage failed: (%v, %v)", buf.ImageView.PanX, buf.ImageView.PanY)
	}
	sess.ResetImage()
	if buf.ImageView.Zoom != 1.0 || buf.ImageView.PanX != 0 || buf.ImageView.PanY != 0 {
		t.Errorf("ResetImage failed: %+v", buf.ImageView)
	}

	sess.Render()
	if imgs := sess.Images(); len(imgs) != 1 || imgs[0].Path != pngPath {
		t.Errorf("Session.Images() = %+v, want 1 placement for %q", imgs, pngPath)
	}
}
