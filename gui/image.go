//go:build gui && (linux || darwin || freebsd)

package gui

import (
	"fmt"
	"image"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"math"
	"os"
	"time"
	"unsafe"
)

const sdlScaleModeLinear sdlScaleMode = 1

type cachedImage struct {
	tex       *sdlTexture
	w         int
	h         int
	modTime   time.Time
	lastFrame uint64
	errFrame  uint64
	err       error
}

type imageCache struct {
	entries map[string]*cachedImage
}

// decodeImageRGBA decodes a PNG, JPEG, or GIF file into tightly packed
// 4-byte-per-pixel RGBA bytes (R, G, B, A byte order matching sdlPixelFormatRGBA32).
func decodeImageRGBA(path string) (pix []byte, w, h int, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, 0, err
	}
	defer f.Close()

	img, _, err := image.Decode(f)
	if err != nil {
		return nil, 0, 0, err
	}

	b := img.Bounds()
	w = b.Dx()
	h = b.Dy()
	if w <= 0 || h <= 0 {
		return nil, 0, 0, fmt.Errorf("invalid image dimensions %dx%d for %q", w, h, path)
	}

	if nrgba, ok := img.(*image.NRGBA); ok && b.Min.X == 0 && b.Min.Y == 0 && nrgba.Stride == w*4 && len(nrgba.Pix) >= w*h*4 {
		out := make([]byte, w*h*4)
		copy(out, nrgba.Pix[:w*h*4])
		return out, w, h, nil
	}

	nrgba := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(nrgba, nrgba.Bounds(), img, b.Min, draw.Src)
	return nrgba.Pix, w, h, nil
}

const imageErrorRetryFrames = 300

func (c *imageCache) getOrLoad(ren *sdlRenderer, path string, frame uint64) (*cachedImage, bool) {
	if ren == nil || path == "" {
		return nil, false
	}
	if c.entries == nil {
		c.entries = make(map[string]*cachedImage)
	}

	info, statErr := os.Stat(path)
	if statErr != nil {
		if entry, ok := c.entries[path]; ok {
			if entry.tex != nil {
				sdlDestroyTexture(entry.tex)
				entry.tex = nil
			}
			entry.err = statErr
			entry.lastFrame = frame
			entry.errFrame = frame
			return nil, false
		}
		c.entries[path] = &cachedImage{
			lastFrame: frame,
			errFrame:  frame,
			err:       statErr,
		}
		return nil, false
	}

	modTime := info.ModTime()
	if entry, ok := c.entries[path]; ok {
		entry.lastFrame = frame
		if entry.modTime.Equal(modTime) {
			if entry.err == nil && entry.tex != nil {
				return entry, true
			}
			if entry.err != nil && frame >= entry.errFrame && frame-entry.errFrame < imageErrorRetryFrames {
				return nil, false
			}
		}
		if entry.tex != nil {
			sdlDestroyTexture(entry.tex)
			entry.tex = nil
		}
	}

	pix, w, h, err := decodeImageRGBA(path)
	if err != nil {
		c.entries[path] = &cachedImage{
			modTime:   modTime,
			lastFrame: frame,
			errFrame:  frame,
			err:       err,
		}
		return nil, false
	}

	tex := sdlCreateTexture(ren, sdlPixelFormatRGBA32, sdlTextureAccessStatic, int32(w), int32(h))
	if tex == nil {
		c.entries[path] = &cachedImage{
			modTime:   modTime,
			lastFrame: frame,
			errFrame:  frame,
			err:       sdlLastErr(),
		}
		return nil, false
	}
	sdlSetTextureBlendMode(tex, sdlBlendModeBlend)
	sdlSetTextureScaleMode(tex, sdlScaleModeLinear)
	if !sdlUpdateTexture(tex, nil, unsafe.Pointer(&pix[0]), int32(w*4)) {
		err := sdlLastErr()
		sdlDestroyTexture(tex)
		c.entries[path] = &cachedImage{
			modTime:   modTime,
			lastFrame: frame,
			errFrame:  frame,
			err:       err,
		}
		return nil, false
	}

	entry := &cachedImage{
		tex:       tex,
		w:         w,
		h:         h,
		modTime:   modTime,
		lastFrame: frame,
	}
	c.entries[path] = entry
	return entry, true
}

func (c *imageCache) evictStale(frame uint64, maxAge uint64) {
	for path, entry := range c.entries {
		if frame > entry.lastFrame && frame-entry.lastFrame > maxAge {
			if entry.tex != nil {
				sdlDestroyTexture(entry.tex)
				entry.tex = nil
			}
			delete(c.entries, path)
		}
	}
}

func (c *imageCache) destroyAll() {
	for _, entry := range c.entries {
		if entry.tex != nil {
			sdlDestroyTexture(entry.tex)
			entry.tex = nil
		}
	}
	c.entries = nil
}

// computeImageSrcDst computes the aspect-fit destination rectangle inside targetRect
// (centered, scaled by zoom, shifted by panX*cellW and panY*cellH), clips it against
// clipRect, and proportionally adjusts src in image pixel coordinates.
func computeImageSrcDst(imgW, imgH int, targetRect, clipRect sdlFRect, zoom, panX, panY float64, cellW, cellH int) (src, dst sdlFRect, visible bool) {
	if imgW <= 0 || imgH <= 0 || targetRect.W <= 0 || targetRect.H <= 0 || clipRect.W <= 0 || clipRect.H <= 0 {
		return sdlFRect{}, sdlFRect{}, false
	}
	if zoom <= 0 || math.IsNaN(zoom) || math.IsInf(zoom, 0) {
		zoom = 1.0
	}
	if math.IsNaN(panX) || math.IsInf(panX, 0) {
		panX = 0
	}
	if math.IsNaN(panY) || math.IsInf(panY, 0) {
		panY = 0
	}

	imgAspect := float64(imgW) / float64(imgH)
	targetAspect := float64(targetRect.W) / float64(targetRect.H)
	var fitW, fitH float64
	if imgAspect > targetAspect {
		fitW = float64(targetRect.W)
		fitH = fitW / imgAspect
	} else {
		fitH = float64(targetRect.H)
		fitW = fitH * imgAspect
	}

	drawW := fitW * zoom
	drawH := fitH * zoom
	if drawW <= 0 || drawH <= 0 {
		return sdlFRect{}, sdlFRect{}, false
	}

	cx := float64(targetRect.X) + float64(targetRect.W)/2.0 + panX*float64(cellW)
	cy := float64(targetRect.Y) + float64(targetRect.H)/2.0 + panY*float64(cellH)
	dstX0 := cx - drawW/2.0
	dstY0 := cy - drawH/2.0
	dstX1 := dstX0 + drawW
	dstY1 := dstY0 + drawH

	clipX0 := float64(clipRect.X)
	clipY0 := float64(clipRect.Y)
	clipX1 := clipX0 + float64(clipRect.W)
	clipY1 := clipY0 + float64(clipRect.H)

	ix0 := math.Max(dstX0, clipX0)
	iy0 := math.Max(dstY0, clipY0)
	ix1 := math.Min(dstX1, clipX1)
	iy1 := math.Min(dstY1, clipY1)

	if ix1 <= ix0 || iy1 <= iy0 {
		return sdlFRect{}, sdlFRect{}, false
	}

	srcX0 := (ix0 - dstX0) / drawW * float64(imgW)
	srcY0 := (iy0 - dstY0) / drawH * float64(imgH)
	srcX1 := (ix1 - dstX0) / drawW * float64(imgW)
	srcY1 := (iy1 - dstY0) / drawH * float64(imgH)

	srcX0 = math.Max(0, math.Min(float64(imgW), srcX0))
	srcX1 = math.Max(0, math.Min(float64(imgW), srcX1))
	srcY0 = math.Max(0, math.Min(float64(imgH), srcY0))
	srcY1 = math.Max(0, math.Min(float64(imgH), srcY1))

	src = sdlFRect{
		X: float32(srcX0),
		Y: float32(srcY0),
		W: float32(srcX1 - srcX0),
		H: float32(srcY1 - srcY0),
	}
	dst = sdlFRect{
		X: float32(ix0),
		Y: float32(iy0),
		W: float32(ix1 - ix0),
		H: float32(iy1 - iy0),
	}
	if src.W <= 0 || src.H <= 0 || dst.W <= 0 || dst.H <= 0 {
		return sdlFRect{}, sdlFRect{}, false
	}
	return src, dst, true
}
