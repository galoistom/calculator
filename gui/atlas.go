//go:build gui && (!js || !wasm)

package gui

import "fmt"

// AtlasKey uniquely identifies a cached glyph entry in the GPU glyph atlas.
type AtlasKey struct {
	Rune  rune
	Style GlyphStyle
}

// GlyphSlot records a glyph's rectangle inside the RGBA texture atlas.
type GlyphSlot struct {
	X     int
	Y     int
	W     int
	H     int
	Wide  bool
	Empty bool
}

// UploadFunc uploads an RGBA sub-rectangle (row pitch in bytes) into the backing texture.
type UploadFunc func(x, y, w, h int, rgba []byte, pitch int) error

// GlyphAtlas packs rasterized white-RGBA glyphs into a single shelf-allocated texture sheet.
type GlyphAtlas struct {
	sheetW int
	sheetH int
	pad    int
	fonts  *FontSet
	upload UploadFunc

	curX   int
	curY   int
	shelfH int
	slots  map[AtlasKey]GlyphSlot
}

// NewGlyphAtlas creates a shelf-packed GlyphAtlas backed by fonts and upload.
func NewGlyphAtlas(sheetW, sheetH int, fonts *FontSet, upload UploadFunc) *GlyphAtlas {
	if sheetW <= 0 {
		sheetW = 2048
	}
	if sheetH <= 0 {
		sheetH = 2048
	}
	return &GlyphAtlas{
		sheetW: sheetW,
		sheetH: sheetH,
		pad:    1,
		fonts:  fonts,
		upload: upload,
		curX:   1,
		curY:   1,
		slots:  make(map[AtlasKey]GlyphSlot, 512),
	}
}

// Size returns the pixel dimensions of the backing atlas sheet.
func (a *GlyphAtlas) Size() (w, h int) { return a.sheetW, a.sheetH }

// Reset discards all cached glyph slots and resets shelf packing cursors.
func (a *GlyphAtlas) Reset() {
	clear(a.slots)
	a.curX = a.pad
	a.curY = a.pad
	a.shelfH = 0
}

// Len returns the number of cached glyph entries.
func (a *GlyphAtlas) Len() int { return len(a.slots) }

// Lookup returns the cached GlyphSlot for (r, style), rasterizing and uploading on a cache miss.
func (a *GlyphAtlas) Lookup(r rune, style GlyphStyle) (GlyphSlot, error) {
	key := AtlasKey{Rune: r, Style: style}
	if slot, ok := a.slots[key]; ok {
		return slot, nil
	}
	if a.fonts == nil {
		return GlyphSlot{Empty: true}, fmt.Errorf("glyph atlas has no font set")
	}

	rgba, w, h, wide := a.fonts.Rasterize(r, style)
	if len(rgba) == 0 || w <= 0 || h <= 0 {
		slot := GlyphSlot{W: w, H: h, Wide: wide, Empty: true}
		a.slots[key] = slot
		return slot, nil
	}
	if w+a.pad*2 > a.sheetW || h+a.pad*2 > a.sheetH {
		return GlyphSlot{}, fmt.Errorf("glyph %q (%dx%d) exceeds atlas size %dx%d", r, w, h, a.sheetW, a.sheetH)
	}

	x, y, ok := a.alloc(w, h)
	if !ok {
		a.Reset()
		x, y, ok = a.alloc(w, h)
		if !ok {
			return GlyphSlot{}, fmt.Errorf("failed to allocate glyph %q (%dx%d) in atlas", r, w, h)
		}
	}

	if a.upload != nil {
		if err := a.upload(x, y, w, h, rgba, w*4); err != nil {
			return GlyphSlot{}, err
		}
	}

	slot := GlyphSlot{X: x, Y: y, W: w, H: h, Wide: wide}
	a.slots[key] = slot
	return slot, nil
}

func (a *GlyphAtlas) alloc(w, h int) (x, y int, ok bool) {
	if a.curX+w+a.pad > a.sheetW {
		a.curX = a.pad
		a.curY += a.shelfH + a.pad
		a.shelfH = 0
	}
	if a.curY+h+a.pad > a.sheetH {
		return 0, 0, false
	}
	x, y = a.curX, a.curY
	a.curX += w + a.pad
	if h > a.shelfH {
		a.shelfH = h
	}
	return x, y, true
}
