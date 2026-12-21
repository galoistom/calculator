//go:build gui && (!js || !wasm)

package gui

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"calculator/editor"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
)

// FontSet manages a primary monospace font, optional bold face, and CJK fallback font
// using pure Go OpenType/TrueType parsing and rasterization.
type FontSet struct {
	primaryFont *sfnt.Font
	boldFont    *sfnt.Font
	cjkFont     *sfnt.Font

	primaryFace font.Face
	boldFace    font.Face
	cjkFace     font.Face

	size     float64
	cellW    int
	cellH    int
	ascent   int
	baseline int
	glyphBuf sfnt.Buffer
}

// DiscoverFonts locates primary monospace, bold monospace, and CJK fallback font files
// on Linux and macOS, honoring explicit overrides when provided.
func DiscoverFonts(primaryOverride, cjkOverride string) (primary, bold, cjk string) {
	if primaryOverride != "" && fileExists(primaryOverride) {
		primary = primaryOverride
	}
	if cjkOverride != "" && fileExists(cjkOverride) {
		cjk = cjkOverride
	}

	if runtime.GOOS == "darwin" {
		if primary == "" {
			primary = firstExisting(
				"/System/Library/Fonts/SFNSMono.ttf",
				"/System/Library/Fonts/Menlo.ttc",
				"/System/Library/Fonts/Monaco.ttf",
				"/System/Library/Fonts/Supplemental/Courier New.ttf",
				"/Library/Fonts/Menlo.ttc",
			)
		}
		if bold == "" {
			bold = firstExisting(
				"/System/Library/Fonts/Supplemental/Courier New Bold.ttf",
			)
			if bold == "" && strings.HasSuffix(strings.ToLower(primary), ".ttc") {
				bold = primary
			}
		}
		if cjk == "" {
			cjk = firstExisting(
				"/System/Library/Fonts/PingFang.ttc",
				"/System/Library/Fonts/Hiragino Sans GB.ttc",
				"/System/Library/Fonts/STHeiti Light.ttc",
				"/System/Library/Fonts/Supplemental/Arial Unicode.ttf",
				"/Library/Fonts/Arial Unicode.ttf",
			)
		}
		return primary, bold, cjk
	}

	// Linux / BSD: prefer fontconfig, then well-known system paths.
	if primary == "" {
		primary = fcMatch("monospace")
	}
	if primary == "" {
		primary = firstExisting(
			"/usr/share/fonts/noto/NotoSansMono-Regular.ttf",
			"/usr/share/fonts/truetype/noto/NotoSansMono-Regular.ttf",
			"/usr/share/fonts/TTF/DejaVuSansMono.ttf",
			"/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf",
			"/usr/share/fonts/liberation/LiberationMono-Regular.ttf",
			"/usr/share/fonts/truetype/liberation/LiberationMono-Regular.ttf",
			"/usr/share/fonts/sarasa-gothic/Sarasa-Regular.ttc",
		)
	}
	if bold == "" {
		cand := fcMatch("monospace:weight=bold")
		if cand != "" && (cand != primary || strings.HasSuffix(strings.ToLower(cand), ".ttc")) {
			bold = cand
		}
	}
	if bold == "" {
		bold = firstExisting(
			"/usr/share/fonts/noto/NotoSansMono-Bold.ttf",
			"/usr/share/fonts/truetype/noto/NotoSansMono-Bold.ttf",
			"/usr/share/fonts/TTF/DejaVuSansMono-Bold.ttf",
			"/usr/share/fonts/truetype/dejavu/DejaVuSansMono-Bold.ttf",
			"/usr/share/fonts/liberation/LiberationMono-Bold.ttf",
			"/usr/share/fonts/truetype/liberation/LiberationMono-Bold.ttf",
		)
	}
	if cjk == "" {
		// Prefer real CJK monospace/sans fonts over NotoSans-Regular.
		cjk = firstExisting(
			"/usr/share/fonts/noto-cjk/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
			"/usr/share/fonts/sarasa-gothic/Sarasa-Regular.ttc",
			"/usr/share/fonts/wenquanyi/wqy-zenhei/wqy-zenhei.ttc",
			"/usr/share/fonts/wenquanyi/wqy-microhei/wqy-microhei.ttc",
			"/usr/share/fonts/droid/DroidSansFallbackLegacy.ttf",
		)
	}
	if cjk == "" {
		cjk = fcMatch("sans-serif:lang=zh")
	}
	return primary, bold, cjk
}

func fcMatch(pattern string) string {
	out, err := exec.Command("fc-match", "-f", "%{file}", pattern).Output()
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(string(out))
	if fileExists(p) {
		return p
	}
	return ""
}

func fileExists(path string) bool {
	if path == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func firstExisting(paths ...string) string {
	for _, p := range paths {
		if fileExists(p) {
			return p
		}
	}
	return ""
}

func loadSFNT(path string, preferBold bool) (*sfnt.Font, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".ttc") || strings.HasSuffix(lower, ".otc") {
		col, err := opentype.ParseCollection(data)
		if err != nil {
			return nil, err
		}
		if col.NumFonts() == 0 {
			return nil, fmt.Errorf("empty font collection: %s", path)
		}
		if preferBold {
			var buf sfnt.Buffer
			for i := 0; i < col.NumFonts(); i++ {
				f, ferr := col.Font(i)
				if ferr != nil {
					continue
				}
				sub, nerr := f.Name(&buf, sfnt.NameIDSubfamily)
				if nerr == nil && strings.Contains(strings.ToLower(sub), "bold") {
					return f, nil
				}
			}
			// Do not reuse regular face 0 as a fake dedicated bold font.
			return nil, fmt.Errorf("no bold face in collection: %s", path)
		}
		return col.Font(0)
	}
	return opentype.Parse(data)
}

// NewFontSet loads primary, optional bold, and optional CJK fallback fonts and sizes them to pxSize.
func NewFontSet(primaryPath, boldPath, cjkPath string, pxSize float64) (*FontSet, error) {
	if primaryPath == "" {
		return nil, fmt.Errorf("no monospace font found (pass --font /path/to/font.ttf)")
	}
	primary, err := loadSFNT(primaryPath, false)
	if err != nil {
		return nil, fmt.Errorf("load primary font %s: %w", primaryPath, err)
	}
	fs := &FontSet{
		primaryFont: primary,
	}
	if boldPath != "" {
		if bf, berr := loadSFNT(boldPath, true); berr == nil {
			fs.boldFont = bf
		}
	}
	if cjkPath != "" {
		if cf, cerr := loadSFNT(cjkPath, false); cerr == nil {
			fs.cjkFont = cf
		}
	}
	if err := fs.SetSize(pxSize); err != nil {
		fs.Close()
		return nil, err
	}
	return fs, nil
}

// SetSize recreates faces for the given pixel height and recomputes cell metrics.
func (fs *FontSet) SetSize(pxSize float64) error {
	if pxSize < 6 {
		pxSize = 6
	}
	if pxSize > 96 {
		pxSize = 96
	}
	opts := &opentype.FaceOptions{
		Size:    pxSize,
		DPI:     72,
		Hinting: font.HintingFull,
	}
	pf, err := opentype.NewFace(fs.primaryFont, opts)
	if err != nil {
		return fmt.Errorf("create primary face: %w", err)
	}
	var bf font.Face
	if fs.boldFont != nil {
		if f, berr := opentype.NewFace(fs.boldFont, opts); berr == nil {
			bf = f
		}
	}
	var cf font.Face
	if fs.cjkFont != nil {
		if f, cerr := opentype.NewFace(fs.cjkFont, opts); cerr == nil {
			cf = f
		}
	}

	fs.closeFaces()
	fs.primaryFace = pf
	fs.boldFace = bf
	fs.cjkFace = cf
	fs.size = pxSize

	m := pf.Metrics()
	ascent := m.Ascent.Ceil()
	descent := m.Descent.Ceil()
	if ascent < 1 {
		ascent = int(math.Ceil(pxSize * 0.8))
	}
	if descent < 1 {
		descent = int(math.Ceil(pxSize * 0.2))
	}
	baseH := ascent + descent
	pad := int(math.Ceil(float64(baseH) * 0.16))
	if pad < 2 {
		pad = 2
	}
	cellH := baseH + pad
	if cellH < int(math.Ceil(pxSize*1.2)) {
		cellH = int(math.Ceil(pxSize * 1.2))
	}

	cellW := int(math.Ceil(pxSize * 0.6))
	if adv, ok := pf.GlyphAdvance('M'); ok && adv > 0 {
		cellW = adv.Ceil()
	}
	if cellW < 1 {
		cellW = 1
	}

	fs.cellW = cellW
	fs.cellH = cellH
	fs.ascent = ascent
	fs.baseline = ascent + (cellH-baseH)/2
	return nil
}

func (fs *FontSet) closeFaces() {
	if fs.primaryFace != nil {
		_ = fs.primaryFace.Close()
		fs.primaryFace = nil
	}
	if fs.boldFace != nil {
		_ = fs.boldFace.Close()
		fs.boldFace = nil
	}
	if fs.cjkFace != nil {
		_ = fs.cjkFace.Close()
		fs.cjkFace = nil
	}
}

// Close releases all open font faces.
func (fs *FontSet) Close() {
	fs.closeFaces()
}

// CellSize returns the pixel dimensions of one monospace cell.
func (fs *FontSet) CellSize() (w, h int) { return fs.cellW, fs.cellH }

// Size returns the current pixel font size.
func (fs *FontSet) Size() float64 { return fs.size }

func (fs *FontSet) hasGlyph(f *sfnt.Font, r rune) bool {
	if f == nil {
		return false
	}
	idx, err := f.GlyphIndex(&fs.glyphBuf, r)
	return err == nil && idx != 0
}

// Rasterize renders r into a white-RGB alpha-masked RGBA buffer sized to 1 or 2 monospace cells.
// Wide glyphs (e.g. CJK) return wide=true and w=2*cellW.
func (fs *FontSet) Rasterize(r rune, bold bool) (rgba []byte, w, h int, wide bool) {
	wide = editor.RuneWidth(r) == 2
	w = fs.cellW
	if wide {
		w = fs.cellW * 2
	}
	h = fs.cellH
	if w <= 0 || h <= 0 || r == 0 || r == ' ' {
		return nil, w, h, wide
	}

	var chosenFace font.Face
	usedDedicatedBold := false
	if bold && fs.boldFace != nil && fs.hasGlyph(fs.boldFont, r) {
		chosenFace = fs.boldFace
		usedDedicatedBold = true
	} else if fs.hasGlyph(fs.primaryFont, r) {
		chosenFace = fs.primaryFace
	} else if fs.cjkFace != nil && fs.hasGlyph(fs.cjkFont, r) {
		chosenFace = fs.cjkFace
	} else {
		chosenFace = fs.primaryFace
	}

	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	drawer := font.Drawer{
		Dst:  mask,
		Src:  image.NewUniform(color.Alpha{A: 255}),
		Face: chosenFace,
	}

	text := string(r)
	adv := drawer.MeasureString(text).Ceil()
	dotX := 0
	if adv > 0 && adv < w {
		dotX = (w - adv) / 2
	}
	drawer.Dot = fixed.P(dotX, fs.baseline)
	drawer.DrawString(text)

	if bold && !usedDedicatedBold {
		drawer.Dot = fixed.P(dotX+1, fs.baseline)
		drawer.DrawString(text)
	}

	// Check if glyph produced any visible pixels.
	anyNonZero := false
	for _, a := range mask.Pix {
		if a != 0 {
			anyNonZero = true
			break
		}
	}
	if !anyNonZero {
		return nil, w, h, wide
	}

	// Emit white RGBA (255, 255, 255, alpha) so one cached glyph serves any FG via SetColorMod.
	rgba = make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		srcRow := y * mask.Stride
		dstRow := y * w * 4
		for x := 0; x < w; x++ {
			a := mask.Pix[srcRow+x]
			if a != 0 {
				i := dstRow + x*4
				rgba[i] = 255
				rgba[i+1] = 255
				rgba[i+2] = 255
				rgba[i+3] = a
			}
		}
	}
	// Ensure draw package isn't unused if we keep clean compositing helpers.
	_ = draw.Over
	return rgba, w, h, wide
}
