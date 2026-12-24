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
	"path/filepath"
	"testing"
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
