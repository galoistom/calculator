//go:build gui && (linux || darwin || freebsd)

package gui

import (
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"calculator/editor"
)

func makeTestImage4x2() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	colors := [][]color.NRGBA{
		{
			{R: 255, G: 0, B: 0, A: 255},
			{R: 0, G: 255, B: 0, A: 255},
			{R: 0, G: 0, B: 255, A: 255},
			{R: 255, G: 255, B: 0, A: 128},
		},
		{
			{R: 255, G: 0, B: 255, A: 255},
			{R: 0, G: 255, B: 255, A: 255},
			{R: 255, G: 255, B: 255, A: 255},
			{R: 10, G: 20, B: 30, A: 255},
		},
	}
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			img.SetNRGBA(x, y, colors[y][x])
		}
	}
	return img
}

func TestDecodeImageRGBA_PNG_JPEG_GIF(t *testing.T) {
	dir := t.TempDir()
	srcImg := makeTestImage4x2()

	// 1. PNG (exact lossless RGBA)
	pngPath := filepath.Join(dir, "test.png")
	f, err := os.Create(pngPath)
	if err != nil {
		t.Fatalf("create png: %v", err)
	}
	if err := png.Encode(f, srcImg); err != nil {
		f.Close()
		t.Fatalf("encode png: %v", err)
	}
	f.Close()

	pix, w, h, err := decodeImageRGBA(pngPath)
	if err != nil {
		t.Fatalf("decodeImageRGBA(png): %v", err)
	}
	if w != 4 || h != 2 || len(pix) != 4*2*4 {
		t.Fatalf("png dims/len: got %dx%d len=%d, want 4x2 len=32", w, h, len(pix))
	}
	// Check (0,0) red and (3,0) semi-transparent yellow
	if pix[0] != 255 || pix[1] != 0 || pix[2] != 0 || pix[3] != 255 {
		t.Fatalf("png pixel (0,0): got %v, want [255 0 0 255]", pix[0:4])
	}
	off30 := 3 * 4
	if pix[off30] != 255 || pix[off30+1] != 255 || pix[off30+2] != 0 || pix[off30+3] != 128 {
		t.Fatalf("png pixel (3,0): got %v, want [255 255 0 128]", pix[off30:off30+4])
	}

	// 2. JPEG (lossy RGB, alpha=255)
	jpgPath := filepath.Join(dir, "test.jpg")
	fj, err := os.Create(jpgPath)
	if err != nil {
		t.Fatalf("create jpg: %v", err)
	}
	if err := jpeg.Encode(fj, srcImg, &jpeg.Options{Quality: 100}); err != nil {
		fj.Close()
		t.Fatalf("encode jpg: %v", err)
	}
	fj.Close()

	jpix, jw, jh, err := decodeImageRGBA(jpgPath)
	if err != nil {
		t.Fatalf("decodeImageRGBA(jpg): %v", err)
	}
	if jw != 4 || jh != 2 || len(jpix) != 32 {
		t.Fatalf("jpg dims/len: got %dx%d len=%d, want 4x2 len=32", jw, jh, len(jpix))
	}
	if jpix[3] != 255 {
		t.Fatalf("jpg pixel (0,0) alpha: got %d, want 255", jpix[3])
	}

	// 3. GIF (paletted)
	gifPath := filepath.Join(dir, "test.gif")
	fg, err := os.Create(gifPath)
	if err != nil {
		t.Fatalf("create gif: %v", err)
	}
	if err := gif.Encode(fg, srcImg, nil); err != nil {
		fg.Close()
		t.Fatalf("encode gif: %v", err)
	}
	fg.Close()

	gpix, gw, gh, err := decodeImageRGBA(gifPath)
	if err != nil {
		t.Fatalf("decodeImageRGBA(gif): %v", err)
	}
	if gw != 4 || gh != 2 || len(gpix) != 32 {
		t.Fatalf("gif dims/len: got %dx%d len=%d, want 4x2 len=32", gw, gh, len(gpix))
	}
	if gpix[3] != 255 {
		t.Fatalf("gif pixel (0,0) alpha: got %d, want 255", gpix[3])
	}
}

func assertFRectNear(t *testing.T, name string, got, want sdlFRect) {
	t.Helper()
	const eps = 1e-3
	if math.Abs(float64(got.X-want.X)) > eps ||
		math.Abs(float64(got.Y-want.Y)) > eps ||
		math.Abs(float64(got.W-want.W)) > eps ||
		math.Abs(float64(got.H-want.H)) > eps {
		t.Fatalf("%s: got %+v, want %+v", name, got, want)
	}
}

func TestComputeImageSrcDst(t *testing.T) {
	t.Run("aspect_fit_centered", func(t *testing.T) {
		// 200x100 image in 200x200 target -> 200x100 centered at y=50
		target := sdlFRect{X: 0, Y: 0, W: 200, H: 200}
		clip := sdlFRect{X: 0, Y: 0, W: 200, H: 200}
		src, dst, vis := computeImageSrcDst(200, 100, target, clip, 1.0, 0, 0, 10, 20)
		if !vis {
			t.Fatal("expected visible=true")
		}
		assertFRectNear(t, "src", src, sdlFRect{X: 0, Y: 0, W: 200, H: 100})
		assertFRectNear(t, "dst", dst, sdlFRect{X: 0, Y: 50, W: 200, H: 100})
	})

	t.Run("zoom_2x_clipped", func(t *testing.T) {
		// 100x100 image in 100x100 target, zoom=2.0 -> 200x200 centered at (50,50) => [-50,150]x[-50,150]
		// Clipped to [0,100]x[0,100] -> dst=[0,0,100,100], src=[25,25,50,50]
		target := sdlFRect{X: 0, Y: 0, W: 100, H: 100}
		clip := sdlFRect{X: 0, Y: 0, W: 100, H: 100}
		src, dst, vis := computeImageSrcDst(100, 100, target, clip, 2.0, 0, 0, 10, 20)
		if !vis {
			t.Fatal("expected visible=true")
		}
		assertFRectNear(t, "src", src, sdlFRect{X: 25, Y: 25, W: 50, H: 50})
		assertFRectNear(t, "dst", dst, sdlFRect{X: 0, Y: 0, W: 100, H: 100})
	})

	t.Run("pan_shift", func(t *testing.T) {
		// 100x100 image in 100x100 target, zoom=1.0, panX=2 (cellW=10 -> +20px), panY=-1 (cellH=20 -> -20px)
		// dst unclipped: X=20..120, Y=-20..80. Clipped to [0,100]x[0,100] -> dst=[20,0,80,80], src=[0,20,80,80]
		target := sdlFRect{X: 0, Y: 0, W: 100, H: 100}
		clip := sdlFRect{X: 0, Y: 0, W: 100, H: 100}
		src, dst, vis := computeImageSrcDst(100, 100, target, clip, 1.0, 2, -1, 10, 20)
		if !vis {
			t.Fatal("expected visible=true")
		}
		assertFRectNear(t, "src", src, sdlFRect{X: 0, Y: 20, W: 80, H: 80})
		assertFRectNear(t, "dst", dst, sdlFRect{X: 20, Y: 0, W: 80, H: 80})
	})

	t.Run("top_partial_clip", func(t *testing.T) {
		// Inline image scrolled partially off top: target Y=-20, H=100; clip Y=0, H=200
		target := sdlFRect{X: 10, Y: -20, W: 100, H: 100}
		clip := sdlFRect{X: 0, Y: 0, W: 300, H: 200}
		src, dst, vis := computeImageSrcDst(100, 100, target, clip, 1.0, 0, 0, 10, 20)
		if !vis {
			t.Fatal("expected visible=true")
		}
		assertFRectNear(t, "src", src, sdlFRect{X: 0, Y: 20, W: 100, H: 80})
		assertFRectNear(t, "dst", dst, sdlFRect{X: 10, Y: 0, W: 100, H: 80})
	})

	t.Run("bottom_partial_clip", func(t *testing.T) {
		// Inline image scrolled partially off bottom: target Y=160, H=100; clip Y=0, H=200
		target := sdlFRect{X: 10, Y: 160, W: 100, H: 100}
		clip := sdlFRect{X: 0, Y: 0, W: 300, H: 200}
		src, dst, vis := computeImageSrcDst(100, 100, target, clip, 1.0, 0, 0, 10, 20)
		if !vis {
			t.Fatal("expected visible=true")
		}
		assertFRectNear(t, "src", src, sdlFRect{X: 0, Y: 0, W: 100, H: 40})
		assertFRectNear(t, "dst", dst, sdlFRect{X: 10, Y: 160, W: 100, H: 40})
	})

	t.Run("completely_clipped_out", func(t *testing.T) {
		target := sdlFRect{X: 0, Y: 250, W: 100, H: 100}
		clip := sdlFRect{X: 0, Y: 0, W: 300, H: 200}
		_, _, vis := computeImageSrcDst(100, 100, target, clip, 1.0, 0, 0, 10, 20)
		if vis {
			t.Fatal("expected visible=false")
		}
	})
}

func TestDecodeImageRGBA_SVG(t *testing.T) {
	if _, err := os.Stat("/usr/bin/rsvg-convert"); err != nil {
		if _, err2 := exec.LookPath("rsvg-convert"); err2 != nil {
			if _, err3 := exec.LookPath("magick"); err3 != nil {
				t.Skip("neither rsvg-convert nor magick installed")
			}
		}
	}
	dir := t.TempDir()
	svgPath := filepath.Join(dir, "formula.svg")
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="20" height="10" viewBox="0 0 20 10"><rect x="4" y="2" width="12" height="6" fill="currentColor"/></svg>`
	if err := os.WriteFile(svgPath, []byte(svg), 0o644); err != nil {
		t.Fatal(err)
	}

	pix, w, h, err := decodeImageRGBA(svgPath)
	if err != nil {
		t.Fatalf("decodeImageRGBA(svg): %v", err)
	}
	if w != 20 || h != 10 || len(pix) != 20*10*4 {
		t.Fatalf("svg dims/len: got %dx%d len=%d, want 20x10 len=800", w, h, len(pix))
	}
	// Corner (0,0) transparent
	if pix[3] != 0 {
		t.Fatalf("expected transparent corner pixel, got alpha=%d", pix[3])
	}
	// Center (10,5) filled with Dracula FG #f8f8f2
	off := (5*20 + 10) * 4
	if pix[off] != 0xf8 || pix[off+1] != 0xf8 || pix[off+2] != 0xf2 || pix[off+3] != 0xff {
		t.Fatalf("center pixel = %v, want [248 248 242 255]", pix[off:off+4])
	}

	// Scaled target size
	pix2, w2, h2, err := decodeImageRGBAForTarget(svgPath, 40, 20, "#50fa7b")
	if err != nil {
		t.Fatalf("decodeImageRGBAForTarget(svg): %v", err)
	}
	if w2 != 40 || h2 != 20 || len(pix2) != 40*20*4 {
		t.Fatalf("scaled svg dims: got %dx%d, want 40x20", w2, h2)
	}
	off2 := (10*40 + 20) * 4
	if pix2[off2] != 0x50 || pix2[off2+1] != 0xfa || pix2[off2+2] != 0x7b || pix2[off2+3] != 0xff {
		t.Fatalf("scaled center pixel = %v, want [80 250 123 255]", pix2[off2:off2+4])
	}
}

func TestCacheKeyForImage(t *testing.T) {
	k1 := cacheKeyForImage("/tmp/a.png", 100, 50, "#ffffff")
	k2 := cacheKeyForImage("/tmp/a.png", 400, 200, "#000000")
	if k1 != k2 {
		t.Fatalf("expected raster cache keys to ignore target/fg: %+v vs %+v", k1, k2)
	}
	s1 := cacheKeyForImage("/tmp/eq.svg", 100, 50, "#f8f8f2")
	s2 := cacheKeyForImage("/tmp/eq.svg", 200, 100, "#f8f8f2")
	if s1 == s2 {
		t.Fatalf("expected SVG cache keys to distinguish target size: %+v vs %+v", s1, s2)
	}
}

func TestComputeExactImageSrcDst(t *testing.T) {
	t.Run("inline_no_upscale", func(t *testing.T) {
		// 42x15 formula inside 45x19 cell box: keep 42x15, left-aligned, vertically centered.
		target := sdlFRect{X: 90, Y: 38, W: 45, H: 19}
		clip := sdlFRect{X: 0, Y: 0, W: 400, H: 400}
		src, dst, vis := computeExactImageSrcDst(42, 15, 42, 15, 0, 0, 0, 0, false, target, clip)
		if !vis {
			t.Fatal("expected visible=true")
		}
		assertFRectNear(t, "src", src, sdlFRect{X: 0, Y: 0, W: 42, H: 15})
		assertFRectNear(t, "dst", dst, sdlFRect{X: 90, Y: 40, W: 42, H: 15})
	})

	t.Run("inline_baseline_and_offset", func(t *testing.T) {
		// Formula 30x12 with baseline=0.75 (9px from top), cell baselinePx=14, offsetX=2, offsetY=-1:
		// dstY0 = 38 + 14 - 9 - 1 = 42.
		target := sdlFRect{X: 90, Y: 38, W: 36, H: 19}
		clip := sdlFRect{X: 0, Y: 0, W: 400, H: 400}
		_, dst, vis := computeExactImageSrcDst(30, 12, 30, 12, 2, -1, 0.75, 14, false, target, clip)
		if !vis {
			t.Fatal("expected visible=true")
		}
		assertFRectNear(t, "dst", dst, sdlFRect{X: 92, Y: 42, W: 30, H: 12})
	})

	t.Run("centered_display_block", func(t *testing.T) {
		// 120x32 block inside 500x38 pane rect starting at X=36, Y=57 -> X=36+(500-120)/2=226, Y=57+(38-32)/2=60.
		target := sdlFRect{X: 36, Y: 57, W: 500, H: 38}
		clip := sdlFRect{X: 36, Y: 0, W: 500, H: 300}
		src, dst, vis := computeExactImageSrcDst(120, 32, 120, 32, 0, 0, 0, 0, true, target, clip)
		if !vis {
			t.Fatal("expected visible=true")
		}
		assertFRectNear(t, "src", src, sdlFRect{X: 0, Y: 0, W: 120, H: 32})
		assertFRectNear(t, "dst", dst, sdlFRect{X: 226, Y: 60, W: 120, H: 32})
	})

	t.Run("fit_down_when_wider_than_target", func(t *testing.T) {
		// 400x40 block inside 200x40 target -> scales down 0.5x to 200x20, centered at Y=10.
		target := sdlFRect{X: 0, Y: 0, W: 200, H: 40}
		clip := sdlFRect{X: 0, Y: 0, W: 200, H: 40}
		src, dst, vis := computeExactImageSrcDst(400, 40, 400, 40, 0, 0, 0, 0, true, target, clip)
		if !vis {
			t.Fatal("expected visible=true")
		}
		assertFRectNear(t, "src", src, sdlFRect{X: 0, Y: 0, W: 400, H: 40})
		assertFRectNear(t, "dst", dst, sdlFRect{X: 0, Y: 10, W: 200, H: 20})
	})

	t.Run("partial_clip", func(t *testing.T) {
		target := sdlFRect{X: 10, Y: -10, W: 100, H: 20}
		clip := sdlFRect{X: 0, Y: 0, W: 200, H: 100}
		src, dst, vis := computeExactImageSrcDst(100, 20, 100, 20, 0, 0, 0, 0, false, target, clip)
		if !vis {
			t.Fatal("expected visible=true")
		}
		assertFRectNear(t, "src", src, sdlFRect{X: 0, Y: 10, W: 100, H: 10})
		assertFRectNear(t, "dst", dst, sdlFRect{X: 10, Y: 0, W: 100, H: 10})
	})
}

func TestComputePlacementSrcDstAndTargetSize(t *testing.T) {
	// 1. Inline ExactFit formula placement
	inlineP := editor.ImagePlacement{
		Path:     "/tmp/f.png",
		CellX:    10,
		CellY:    2,
		CellW:    5,
		CellH:    1,
		ClipX:    4,
		ClipY:    0,
		ClipW:    80,
		ClipH:    20,
		IsInline: true,
		PixelW:   41,
		PixelH:   15,
		OffsetX:  1,
		OffsetY:  -1,
		ExactFit: true,
	}
	tw, th := placementTargetSize(inlineP, 9, 19)
	if tw != 41 || th != 15 {
		t.Fatalf("inline placementTargetSize = %dx%d, want 41x15", tw, th)
	}
	src, dst, vis := computePlacementSrcDst(inlineP, 41, 15, 9, 19, 14)
	if !vis {
		t.Fatal("expected inline ExactFit visible=true")
	}
	assertFRectNear(t, "inline src", src, sdlFRect{X: 0, Y: 0, W: 41, H: 15})
	// CellX*9 + OffsetX = 91; CellY*19 + (19-15)/2 + OffsetY = 38 + 2 - 1 = 39
	assertFRectNear(t, "inline dst", dst, sdlFRect{X: 91, Y: 39, W: 41, H: 15})

	// 2. Centered block ExactFit formula placement
	blockP := editor.ImagePlacement{
		Path:     "/tmp/block.png",
		CellX:    4,
		CellY:    5,
		CellW:    60,
		CellH:    2,
		ClipX:    4,
		ClipY:    0,
		ClipW:    60,
		ClipH:    20,
		IsInline: true,
		PixelW:   120,
		PixelH:   30,
		Centered: true,
		ExactFit: true,
	}
	tw, th = placementTargetSize(blockP, 9, 19)
	if tw != 120 || th != 30 {
		t.Fatalf("block placementTargetSize = %dx%d, want 120x30", tw, th)
	}
	_, bdst, bvis := computePlacementSrcDst(blockP, 120, 30, 9, 19, 14)
	if !bvis {
		t.Fatal("expected block ExactFit visible=true")
	}
	// targetX = 36, targetW = 540 -> centered X = 36 + (540-120)/2 = 246; targetY = 95, targetH = 38 -> centered Y = 95 + (38-30)/2 = 99
	assertFRectNear(t, "block dst", bdst, sdlFRect{X: 246, Y: 99, W: 120, H: 30})

	// 3. Legacy standalone / float / below-line placement (ExactFit: false)
	legacyP := editor.ImagePlacement{
		Path:  "/tmp/pic.svg",
		CellX: 0,
		CellY: 0,
		CellW: 40,
		CellH: 20,
		ClipX: 0,
		ClipY: 0,
		ClipW: 40,
		ClipH: 20,
		Zoom:  1.0,
	}
	tw, th = placementTargetSize(legacyP, 9, 19)
	if tw != 360 || th != 380 {
		t.Fatalf("legacy placementTargetSize = %dx%d, want 360x380", tw, th)
	}
	_, ldst, lvis := computePlacementSrcDst(legacyP, 360, 180, 9, 19, 14)
	if !lvis {
		t.Fatal("expected legacy visible=true")
	}
	assertFRectNear(t, "legacy dst", ldst, sdlFRect{X: 0, Y: 100, W: 360, H: 180})
}
