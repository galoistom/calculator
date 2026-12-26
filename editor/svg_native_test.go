//go:build !js || !wasm

package editor

import (
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestRasterizeSVGBytesAndFile(t *testing.T) {
	if _, err := lookupRsvgConvert(); err != nil {
		if _, err2 := lookupMagick(); err2 != nil {
			t.Skip("neither rsvg-convert nor magick installed")
		}
	}

	mathSVG := `<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20" viewBox="0 0 40 20">
  <g stroke="currentColor" fill="currentColor">
    <rect x="4" y="4" width="12" height="12"/>
  </g>
  <rect x="24" y="4" width="12" height="12" fill="#50fa7b"/>
</svg>`

	dir := t.TempDir()
	outPNG := filepath.Join(dir, "nested", "math.png")
	w, h, err := RasterizeSVGBytes([]byte(mathSVG), outPNG, 80, 40, "#f8f8f2")
	if err != nil {
		t.Fatalf("RasterizeSVGBytes failed: %v", err)
	}
	if w != 80 || h != 40 {
		t.Fatalf("rasterized size = %dx%d, want 80x40", w, h)
	}

	f, err := os.Open(outPNG)
	if err != nil {
		t.Fatalf("open output png: %v", err)
	}
	img, err := png.Decode(f)
	f.Close()
	if err != nil {
		t.Fatalf("decode output png: %v", err)
	}
	// Corner (0,0) should be transparent.
	_, _, _, a0 := img.At(0, 0).RGBA()
	if a0 != 0 {
		t.Fatalf("expected transparent background at (0,0), got alpha=%d", a0)
	}
	// Scaled left rect (x in [8..32], y in [8..32]) should be #f8f8f2.
	r1, g1, b1, a1 := img.At(20, 20).RGBA()
	if r1>>8 != 0xf8 || g1>>8 != 0xf8 || b1>>8 != 0xf2 || a1>>8 != 0xff {
		t.Fatalf("expected currentColor #f8f8f2 at (20,20), got rgba=(%02x,%02x,%02x,%02x)", r1>>8, g1>>8, b1>>8, a1>>8)
	}
	// Explicit right rect (x in [48..72], y in [8..32]) should remain #50fa7b.
	r2, g2, b2, a2 := img.At(60, 20).RGBA()
	if r2>>8 != 0x50 || g2>>8 != 0xfa || b2>>8 != 0x7b || a2>>8 != 0xff {
		t.Fatalf("expected explicit #50fa7b at (60,20), got rgba=(%02x,%02x,%02x,%02x)", r2>>8, g2>>8, b2>>8, a2>>8)
	}

	// Verify RasterizeSVGToPNG with intrinsic size (targetW=0, targetH=0).
	svgPath := filepath.Join(dir, "in.svg")
	if err := os.WriteFile(svgPath, []byte(mathSVG), 0o644); err != nil {
		t.Fatal(err)
	}
	out2 := filepath.Join(dir, "intrinsic.png")
	w2, h2, err := RasterizeSVGToPNG(svgPath, out2, 0, 0, "#ff79c6")
	if err != nil {
		t.Fatalf("RasterizeSVGToPNG failed: %v", err)
	}
	if w2 != 40 || h2 != 20 {
		t.Fatalf("intrinsic size = %dx%d, want 40x20", w2, h2)
	}
}

func TestRasterizeSVGFallbackMagick(t *testing.T) {
	if _, err := findMagick(); err != nil {
		t.Skip("magick not installed")
	}
	origRsvg := lookupRsvgConvert
	lookupRsvgConvert = func() (string, error) { return "", exec.ErrNotFound }
	defer func() { lookupRsvgConvert = origRsvg }()

	dir := t.TempDir()
	outPNG := filepath.Join(dir, "magick.png")
	svg := `<svg xmlns="http://www.w3.org/2000/svg" width="40" height="20" viewBox="0 0 40 20"><rect x="4" y="4" width="32" height="12" fill="currentColor"/></svg>`
	w, h, err := RasterizeSVGBytes([]byte(svg), outPNG, 80, 40, "#8be9fd")
	if err != nil {
		t.Fatalf("magick fallback failed: %v", err)
	}
	if w != 80 || h != 40 {
		t.Fatalf("magick size = %dx%d, want 80x40", w, h)
	}

	f, err := os.Open(outPNG)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, a0 := img.At(0, 0).RGBA()
	if a0 != 0 {
		t.Fatalf("expected transparent background at (0,0), got alpha=%d", a0)
	}
	r1, g1, b1, a1 := img.At(40, 20).RGBA()
	if r1>>8 != 0x8b || g1>>8 != 0xe9 || b1>>8 != 0xfd || a1>>8 != 0xff {
		t.Fatalf("expected currentColor #8be9fd at (40,20), got rgba=(%02x,%02x,%02x,%02x)", r1>>8, g1>>8, b1>>8, a1>>8)
	}
}

func TestRasterizeSVGInvalidInputs(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := RasterizeSVGBytes(nil, filepath.Join(dir, "a.png"), 10, 10, ""); err == nil {
		t.Fatal("expected error for empty svgData")
	}
	if _, _, err := RasterizeSVGBytes([]byte(`<svg/>`), "", 10, 10, ""); err == nil {
		t.Fatal("expected error for empty outPNGPath")
	}
	if _, _, err := RasterizeSVGBytes([]byte(`<svg/>`), filepath.Join(dir, "a.png"), 10, 10, "not-a-color"); err == nil {
		t.Fatal("expected error for invalid fgHex")
	}
}
