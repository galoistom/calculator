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
	"strings"
	"time"
	"unsafe"

	"calculator/editor"
)

const sdlScaleModeLinear sdlScaleMode = 1

type imageCacheKey struct {
	path    string
	targetW int
	targetH int
	fgHex   string
}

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
	entries map[imageCacheKey]*cachedImage
}

func defaultSVGFGHex() string {
	fg := editor.DraculaTheme.FG
	return fmt.Sprintf("#%02x%02x%02x", fg.R, fg.G, fg.B)
}

func cacheKeyForImage(path string, targetW, targetH int, fgHex string) imageCacheKey {
	if !editor.IsSVGFile(path) {
		return imageCacheKey{path: path}
	}
	if targetW < 0 {
		targetW = 0
	}
	if targetH < 0 {
		targetH = 0
	}
	fg := strings.ToLower(strings.TrimSpace(fgHex))
	if fg == "" {
		fg = defaultSVGFGHex()
	}
	return imageCacheKey{
		path:    path,
		targetW: targetW,
		targetH: targetH,
		fgHex:   fg,
	}
}

// decodeImageRGBA decodes a PNG, JPEG, GIF, or SVG file into tightly packed
// 4-byte-per-pixel RGBA bytes (R, G, B, A byte order matching sdlPixelFormatRGBA32).
func decodeImageRGBA(path string) (pix []byte, w, h int, err error) {
	return decodeImageRGBAForTarget(path, 0, 0, "")
}

func decodeImageRGBAForTarget(path string, targetW, targetH int, fgHex string) (pix []byte, w, h int, err error) {
	if editor.IsSVGFile(path) {
		return decodeSVGImageRGBA(path, targetW, targetH, fgHex)
	}
	return decodeRasterImageRGBA(path)
}

func decodeSVGImageRGBA(path string, targetW, targetH int, fgHex string) (pix []byte, w, h int, err error) {
	if _, err := os.Stat(path); err != nil {
		return nil, 0, 0, err
	}
	if strings.TrimSpace(fgHex) == "" {
		fgHex = defaultSVGFGHex()
	}
	tmpFile, err := os.CreateTemp("", "calc-gui-svg-*.png")
	if err != nil {
		return nil, 0, 0, fmt.Errorf("create temp png for svg: %w", err)
	}
	tmpPNG := tmpFile.Name()
	_ = tmpFile.Close()
	defer os.Remove(tmpPNG)

	if _, _, err := editor.RasterizeSVGToPNG(path, tmpPNG, targetW, targetH, fgHex); err != nil {
		return nil, 0, 0, err
	}
	return decodeRasterImageRGBA(tmpPNG)
}

func decodeRasterImageRGBA(path string) (pix []byte, w, h int, err error) {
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
	return c.getOrLoadForTarget(ren, path, 0, 0, "", frame)
}

func (c *imageCache) getOrLoadForTarget(ren *sdlRenderer, path string, targetW, targetH int, fgHex string, frame uint64) (*cachedImage, bool) {
	if ren == nil || path == "" {
		return nil, false
	}
	if c.entries == nil {
		c.entries = make(map[imageCacheKey]*cachedImage)
	}

	key := cacheKeyForImage(path, targetW, targetH, fgHex)

	info, statErr := os.Stat(path)
	if statErr != nil {
		if entry, ok := c.entries[key]; ok {
			if entry.tex != nil {
				sdlDestroyTexture(entry.tex)
				entry.tex = nil
			}
			entry.err = statErr
			entry.lastFrame = frame
			entry.errFrame = frame
			return nil, false
		}
		c.entries[key] = &cachedImage{
			lastFrame: frame,
			errFrame:  frame,
			err:       statErr,
		}
		return nil, false
	}

	modTime := info.ModTime()
	if entry, ok := c.entries[key]; ok {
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

	pix, w, h, err := decodeImageRGBAForTarget(path, key.targetW, key.targetH, key.fgHex)
	if err != nil {
		c.entries[key] = &cachedImage{
			modTime:   modTime,
			lastFrame: frame,
			errFrame:  frame,
			err:       err,
		}
		return nil, false
	}

	tex := sdlCreateTexture(ren, sdlPixelFormatRGBA32, sdlTextureAccessStatic, int32(w), int32(h))
	if tex == nil {
		c.entries[key] = &cachedImage{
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
		c.entries[key] = &cachedImage{
			modTime:   modTime,
			lastFrame: frame,
			errFrame:  frame,
			err:       err,
		}
		return nil, false
	}

	// Evict outdated target-size entries for the same path when not active recently.
	for k, existing := range c.entries {
		if k.path == path && k != key && frame > existing.lastFrame+1 {
			if existing.tex != nil {
				sdlDestroyTexture(existing.tex)
				existing.tex = nil
			}
			delete(c.entries, k)
		}
	}

	entry := &cachedImage{
		tex:       tex,
		w:         w,
		h:         h,
		modTime:   modTime,
		lastFrame: frame,
	}
	c.entries[key] = entry
	return entry, true
}

func (c *imageCache) evictStale(frame uint64, maxAge uint64) {
	for key, entry := range c.entries {
		if frame > entry.lastFrame && frame-entry.lastFrame > maxAge {
			if entry.tex != nil {
				sdlDestroyTexture(entry.tex)
				entry.tex = nil
			}
			delete(c.entries, key)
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
	return clipImageSrcDst(imgW, imgH, dstX0, dstY0, drawW, drawH, clipRect)
}

// computeExactImageSrcDst places an image at exact pixel dimensions pixelW x pixelH
// (falling back to imgW x imgH when <= 0), scaling down uniformly only when larger than
// targetRect (never upscaling). When centered is true, dst is horizontally centered within
// targetRect; otherwise it aligns at targetRect.X. When baseline is in (0, 1] and baselinePx > 0,
// the formula's baseline aligns with targetRect.Y + baselinePx; otherwise dst centers vertically.
func computeExactImageSrcDst(imgW, imgH, pixelW, pixelH, offsetX, offsetY int, baseline float64, baselinePx int, centered bool, targetRect, clipRect sdlFRect) (src, dst sdlFRect, visible bool) {
	if imgW <= 0 || imgH <= 0 || targetRect.W <= 0 || targetRect.H <= 0 || clipRect.W <= 0 || clipRect.H <= 0 {
		return sdlFRect{}, sdlFRect{}, false
	}
	drawW := float64(pixelW)
	if drawW <= 0 {
		drawW = float64(imgW)
	}
	drawH := float64(pixelH)
	if drawH <= 0 {
		drawH = float64(imgH)
	}
	if drawW <= 0 || drawH <= 0 {
		return sdlFRect{}, sdlFRect{}, false
	}

	scale := 1.0
	if drawW > float64(targetRect.W) {
		if s := float64(targetRect.W) / drawW; s < scale {
			scale = s
		}
	}
	if drawH > float64(targetRect.H) {
		if s := float64(targetRect.H) / drawH; s < scale {
			scale = s
		}
	}
	drawW *= scale
	drawH *= scale

	dstX0 := float64(targetRect.X) + float64(offsetX)
	if centered {
		dstX0 = float64(targetRect.X) + (float64(targetRect.W)-drawW)/2.0 + float64(offsetX)
	}

	var dstY0 float64
	if baseline > 0 && baseline <= 1.0 && !math.IsNaN(baseline) && baselinePx > 0 {
		dstY0 = float64(targetRect.Y) + float64(baselinePx) - drawH*baseline + float64(offsetY)
	} else {
		dstY0 = float64(targetRect.Y) + (float64(targetRect.H)-drawH)/2.0 + float64(offsetY)
	}
	return clipImageSrcDst(imgW, imgH, dstX0, dstY0, drawW, drawH, clipRect)
}

func placementTargetSize(img editor.ImagePlacement, cellW, cellH int) (targetW, targetH int) {
	if img.ExactFit {
		if img.PixelW > 0 {
			targetW = img.PixelW
		}
		if img.PixelH > 0 {
			targetH = img.PixelH
		}
		return targetW, targetH
	}
	if img.CellW > 0 && cellW > 0 {
		targetW = img.CellW * cellW
	}
	if img.CellH > 0 && cellH > 0 {
		targetH = img.CellH * cellH
	}
	return targetW, targetH
}

func computePlacementSrcDst(img editor.ImagePlacement, imgW, imgH, cellW, cellH, baselinePx int) (src, dst sdlFRect, visible bool) {
	targetRect := sdlFRect{
		X: float32(img.CellX * cellW),
		Y: float32(img.CellY * cellH),
		W: float32(img.CellW * cellW),
		H: float32(img.CellH * cellH),
	}
	clipRect := sdlFRect{
		X: float32(img.ClipX * cellW),
		Y: float32(img.ClipY * cellH),
		W: float32(img.ClipW * cellW),
		H: float32(img.ClipH * cellH),
	}
	if img.ExactFit {
		return computeExactImageSrcDst(
			imgW, imgH,
			img.PixelW, img.PixelH,
			img.OffsetX, img.OffsetY,
			img.Baseline, baselinePx,
			img.Centered,
			targetRect, clipRect,
		)
	}
	return computeImageSrcDst(imgW, imgH, targetRect, clipRect, img.Zoom, img.PanX, img.PanY, cellW, cellH)
}

func clipImageSrcDst(imgW, imgH int, dstX0, dstY0, drawW, drawH float64, clipRect sdlFRect) (src, dst sdlFRect, visible bool) {
	if drawW <= 0 || drawH <= 0 {
		return sdlFRect{}, sdlFRect{}, false
	}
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

func anyRectOverlapsImages(ax0, ay0, ax1, ay1 float32, imgs []sdlFRect) bool {
	if ax1 <= ax0 || ay1 <= ay0 || len(imgs) == 0 {
		return false
	}
	for _, img := range imgs {
		if img.W <= 0 || img.H <= 0 {
			continue
		}
		if ax0 < img.X+img.W && ax1 > img.X && ay0 < img.Y+img.H && ay1 > img.Y {
			return true
		}
	}
	return false
}

// cursorOverlapsRenderedImage reports whether cur intersects any positive-area rendered image rect.
func cursorOverlapsRenderedImage(cur CursorRect, imgs []sdlFRect) bool {
	if cur.W <= 0 || cur.H <= 0 {
		return false
	}
	return anyRectOverlapsImages(
		float32(cur.X), float32(cur.Y),
		float32(cur.X+cur.W), float32(cur.Y+cur.H),
		imgs,
	)
}

// trailOverlapsRenderedImage reports whether the bounding box of quad intersects any rendered image rect.
func trailOverlapsRenderedImage(quad TrailQuad, imgs []sdlFRect) bool {
	if len(imgs) == 0 {
		return false
	}
	minX, maxX := quad[0].X, quad[0].X
	minY, maxY := quad[0].Y, quad[0].Y
	for i := 1; i < len(quad); i++ {
		if quad[i].X < minX {
			minX = quad[i].X
		}
		if quad[i].X > maxX {
			maxX = quad[i].X
		}
		if quad[i].Y < minY {
			minY = quad[i].Y
		}
		if quad[i].Y > maxY {
			maxY = quad[i].Y
		}
	}
	return anyRectOverlapsImages(minX, minY, maxX, maxY, imgs)
}

// overlayCursorIndicatorRects computes the non-occluding 1px outline and thin left vertical bar
// used when the focused cursor overlaps a rendered image or math overlay.
func overlayCursorIndicatorRects(cur CursorRect, cellW int) (outline, bar sdlFRect) {
	outline = sdlFRect{
		X: float32(cur.X),
		Y: float32(cur.Y),
		W: float32(cur.W),
		H: float32(cur.H),
	}
	barW := cellW / 5
	if barW < 2 {
		barW = 2
	}
	if cur.W > 0 && barW > cur.W {
		barW = cur.W
	}
	bar = sdlFRect{
		X: float32(cur.X),
		Y: float32(cur.Y),
		W: float32(barW),
		H: float32(cur.H),
	}
	return outline, bar
}
