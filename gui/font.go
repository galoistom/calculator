//go:build gui && (!js || !wasm)

package gui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"calculator/editor"

	"github.com/go-text/typesetting/di"
	ttfont "github.com/go-text/typesetting/font"
	ttot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// GlyphStyle selects font weight and slant variants in the glyph atlas.
type GlyphStyle uint8

const (
	GlyphRegular GlyphStyle = 0
	GlyphBold    GlyphStyle = 1 << iota
	GlyphItalic
)

// FontSet manages a primary monospace font, optional bold and italic faces, and CJK fallback font
// using pure Go OpenType/TrueType parsing, HarfBuzz-compatible shaping, and rasterization.
type FontSet struct {
	primaryFont *sfnt.Font
	boldFont    *sfnt.Font
	italicFont  *sfnt.Font
	cjkFont     *sfnt.Font

	primaryTT *ttfont.Face
	boldTT    *ttfont.Face
	italicTT  *ttfont.Face

	primaryFace font.Face
	boldFace    font.Face
	italicFace  font.Face
	cjkFace     font.Face

	shaper   shaping.HarfbuzzShaper
	size     float64
	cellW    int
	cellH    int
	ascent   int
	baseline int
	glyphBuf sfnt.Buffer
}

// ShapedCluster represents a single shaped output cluster (1 rune or a multi-rune ligature).
type ShapedCluster struct {
	Text              string
	RuneOffset        int
	RuneCount         int
	CellSpan          int
	Glyphs            []shaping.Glyph
	Font              *sfnt.Font
	FontTag           uint8 // 1=primary, 2=bold, 3=italic
	UsedDedicatedBold bool
}

func isScalableFont(path string) bool {
	if !fileExists(path) {
		return false
	}
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".ttf" || ext == ".otf" || ext == ".ttc" || ext == ".otc"
}

func siblingItalicFont(primary string) string {
	if primary == "" {
		return ""
	}
	ext := filepath.Ext(primary)
	base := strings.TrimSuffix(filepath.Base(primary), ext)
	if base == "CascadiaMono" || base == "CascadiaCode" || base == "CascadiaMonoNF" || base == "CascadiaCodeNF" {
		cand := filepath.Join(filepath.Dir(primary), base+"Italic"+ext)
		if isScalableFont(cand) {
			return cand
		}
	}
	return ""
}

// DiscoverFonts locates primary monospace (preferring Cascadia Mono), bold, italic,
// and CJK fallback font files on Linux and macOS, honoring explicit overrides when provided.
func DiscoverFonts(primaryOverride, cjkOverride string) (primary, bold, italic, cjk string) {
	customPrimary := false
	if primaryOverride != "" && isScalableFont(primaryOverride) {
		primary = primaryOverride
		customPrimary = true
	}
	if cjkOverride != "" && isScalableFont(cjkOverride) {
		cjk = cjkOverride
	}
	home, _ := os.UserHomeDir()

	if runtime.GOOS == "darwin" {
		if primary == "" {
			var candidates []string
			if home != "" {
				candidates = append(candidates,
					filepath.Join(home, "Library/Fonts/CascadiaCode.ttf"),
					filepath.Join(home, "Library/Fonts/CascadiaCodeNF.ttf"),
					filepath.Join(home, "Library/Fonts/CascadiaMono.ttf"),
					filepath.Join(home, "Library/Fonts/CascadiaMonoNF.ttf"),
				)
			}
			candidates = append(candidates,
				"/Library/Fonts/CascadiaCode.ttf",
				"/Library/Fonts/CascadiaCodeNF.ttf",
				"/Library/Fonts/CascadiaMono.ttf",
				"/Library/Fonts/CascadiaMonoNF.ttf",
				"/System/Library/Fonts/SFNSMono.ttf",
				"/System/Library/Fonts/Menlo.ttc",
				"/System/Library/Fonts/Monaco.ttf",
				"/System/Library/Fonts/Supplemental/Courier New.ttf",
				"/Library/Fonts/Menlo.ttc",
			)
			primary = firstExisting(candidates...)
		}
		if !customPrimary {
			italic = siblingItalicFont(primary)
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
		return primary, bold, italic, cjk
	}

	// Linux / BSD: prefer Cascadia Mono (fontconfig first, then common user/system paths).
	if primary == "" {
		cand := fcMatch("Cascadia Mono,monospace:style=Regular")
		if isScalableFont(cand) {
			primary = cand
		}
	}
	if primary == "" {
		var candidates []string
		if home != "" {
			candidates = append(candidates,
				filepath.Join(home, ".local/share/fonts/c/CascadiaMono.ttf"),
				filepath.Join(home, ".local/share/fonts/CascadiaMono.ttf"),
				filepath.Join(home, ".local/share/fonts/c/CascadiaMonoNF.ttf"),
			)
		}
		candidates = append(candidates,
			"/usr/share/fonts/TTF/CascadiaMono.ttf",
			"/usr/share/fonts/truetype/cascadia/CascadiaMono.ttf",
			"/usr/share/fonts/cascadia-mono/CascadiaMono.ttf",
			"/usr/share/fonts/noto/NotoSansMono-Regular.ttf",
			"/usr/share/fonts/truetype/noto/NotoSansMono-Regular.ttf",
			"/usr/share/fonts/TTF/DejaVuSansMono.ttf",
			"/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf",
			"/usr/share/fonts/liberation/LiberationMono-Regular.ttf",
			"/usr/share/fonts/truetype/liberation/LiberationMono-Regular.ttf",
			"/usr/share/fonts/sarasa-gothic/Sarasa-Regular.ttc",
		)
		primary = firstExisting(candidates...)
	}
	if primary == "" {
		cand := fcMatch("monospace")
		if isScalableFont(cand) {
			primary = cand
		}
	}
	if !customPrimary {
		italic = siblingItalicFont(primary)
		if italic == "" {
			cand := fcMatch("Cascadia Mono,monospace:slant=italic")
			if isScalableFont(cand) && cand != primary {
				italic = cand
			}
		}
	}
	if bold == "" {
		cand := fcMatch("Cascadia Mono,monospace:weight=bold")
		if isScalableFont(cand) && (cand != primary || strings.HasSuffix(strings.ToLower(cand), ".ttc")) {
			bold = cand
		}
	}
	if bold == "" && !strings.Contains(strings.ToLower(primary), "cascadia") {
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
		cand := fcMatch("sans-serif:lang=zh")
		if isScalableFont(cand) {
			cjk = cand
		}
	}
	return primary, bold, italic, cjk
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
		if isScalableFont(p) {
			return p
		}
	}
	return ""
}

func loadSFNT(path string, preferBold bool) (*sfnt.Font, *ttfont.Face, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".ttc") || strings.HasSuffix(lower, ".otc") {
		col, err := opentype.ParseCollection(data)
		if err != nil {
			return nil, nil, err
		}
		if col.NumFonts() == 0 {
			return nil, nil, fmt.Errorf("empty font collection: %s", path)
		}
		faceIdx := 0
		if preferBold {
			found := false
			var buf sfnt.Buffer
			for i := 0; i < col.NumFonts(); i++ {
				f, ferr := col.Font(i)
				if ferr != nil {
					continue
				}
				sub, nerr := f.Name(&buf, sfnt.NameIDSubfamily)
				if nerr == nil && strings.Contains(strings.ToLower(sub), "bold") {
					faceIdx = i
					found = true
					break
				}
			}
			if !found {
				return nil, nil, fmt.Errorf("no bold face in collection: %s", path)
			}
		}
		f, err := col.Font(faceIdx)
		if err != nil {
			return nil, nil, err
		}
		var ttf *ttfont.Face
		if ttCol, terr := ttfont.ParseTTC(bytes.NewReader(data)); terr == nil && faceIdx < len(ttCol) {
			ttf = ttCol[faceIdx]
			if ttf != nil {
				ttf.GSUB.FeatureVariations = nil
			}
		}
		return f, ttf, nil
	}
	f, err := opentype.Parse(data)
	if err != nil {
		return nil, nil, err
	}
	ttf, _ := ttfont.ParseTTF(bytes.NewReader(data))
	if ttf != nil {
		// Work around go-text/typesetting getFeatureLookupsWithVar returning nil
		// for features not listed in FeatureVariations when variationsIndex != -1.
		ttf.GSUB.FeatureVariations = nil
	}
	return f, ttf, nil
}

// NewFontSet loads primary, optional bold, optional italic, and optional CJK fallback fonts
// and sizes them to pxSize.
func NewFontSet(primaryPath, boldPath, italicPath, cjkPath string, pxSize float64) (*FontSet, error) {
	if primaryPath == "" {
		return nil, fmt.Errorf("no monospace font found (pass --font /path/to/font.ttf)")
	}
	primary, primaryTT, err := loadSFNT(primaryPath, false)
	if err != nil {
		return nil, fmt.Errorf("load primary font %s: %w", primaryPath, err)
	}
	fs := &FontSet{
		primaryFont: primary,
		primaryTT:   primaryTT,
	}
	if boldPath != "" {
		if bf, btt, berr := loadSFNT(boldPath, true); berr == nil {
			fs.boldFont = bf
			fs.boldTT = btt
		}
	}
	if italicPath != "" {
		if itf, itt, ierr := loadSFNT(italicPath, false); ierr == nil {
			fs.italicFont = itf
			fs.italicTT = itt
		}
	}
	if cjkPath != "" {
		if cf, _, cerr := loadSFNT(cjkPath, false); cerr == nil {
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
	var bf, itf, cf font.Face
	if fs.boldFont != nil {
		if f, berr := opentype.NewFace(fs.boldFont, opts); berr == nil {
			bf = f
		}
	}
	if fs.italicFont != nil {
		if f, ierr := opentype.NewFace(fs.italicFont, opts); ierr == nil {
			itf = f
		}
	}
	if fs.cjkFont != nil {
		if f, cerr := opentype.NewFace(fs.cjkFont, opts); cerr == nil {
			cf = f
		}
	}

	fs.closeFaces()
	fs.primaryFace = pf
	fs.boldFace = bf
	fs.italicFace = itf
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
	if fs.italicFace != nil {
		_ = fs.italicFace.Close()
		fs.italicFace = nil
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
func (fs *FontSet) Rasterize(r rune, style GlyphStyle) (rgba []byte, w, h int, wide bool) {
	wide = editor.RuneWidth(r) == 2
	w = fs.cellW
	if wide {
		w = fs.cellW * 2
	}
	h = fs.cellH
	if w <= 0 || h <= 0 || r == 0 || r == ' ' {
		return nil, w, h, wide
	}

	bold := (style & GlyphBold) != 0
	italic := (style & GlyphItalic) != 0

	var chosenFace font.Face
	usedDedicatedBold := false
	switch {
	case italic && fs.italicFace != nil && fs.hasGlyph(fs.italicFont, r):
		chosenFace = fs.italicFace
	case bold && fs.boldFace != nil && fs.hasGlyph(fs.boldFont, r):
		chosenFace = fs.boldFace
		usedDedicatedBold = true
	case fs.hasGlyph(fs.primaryFont, r):
		chosenFace = fs.primaryFace
	case fs.cjkFace != nil && fs.hasGlyph(fs.cjkFont, r):
		chosenFace = fs.cjkFace
	default:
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
	_ = draw.Over
	return rgba, w, h, wide
}

func (fs *FontSet) chooseShapingFont(runes []rune, style GlyphStyle) (sf *sfnt.Font, tt *ttfont.Face, tag uint8, usedDedicatedBold bool) {
	bold := (style & GlyphBold) != 0
	italic := (style & GlyphItalic) != 0

	allCovered := func(f *sfnt.Font) bool {
		if f == nil {
			return false
		}
		for _, r := range runes {
			if !fs.hasGlyph(f, r) {
				return false
			}
		}
		return true
	}

	switch {
	case italic && fs.italicTT != nil && allCovered(fs.italicFont):
		return fs.italicFont, fs.italicTT, 3, false
	case bold && fs.boldTT != nil && allCovered(fs.boldFont):
		return fs.boldFont, fs.boldTT, 2, true
	case fs.primaryTT != nil && allCovered(fs.primaryFont):
		return fs.primaryFont, fs.primaryTT, 1, false
	default:
		return nil, nil, 0, false
	}
}

var defaultLigatureFeatures = []shaping.FontFeature{
	{Tag: ttot.NewTag('c', 'a', 'l', 't'), Value: 1},
	{Tag: ttot.NewTag('l', 'i', 'g', 'a'), Value: 1},
}

// ShapeRun shapes a contiguous same-style run of single-cell runes with OpenType ligatures (calt/liga).
// If shaping is unavailable for any rune in the run, returns nil so callers fall back to per-rune lookup.
func (fs *FontSet) ShapeRun(runes []rune, style GlyphStyle) []ShapedCluster {
	if len(runes) < 2 {
		return nil
	}
	sf, tt, tag, usedDedicatedBold := fs.chooseShapingFont(runes, style)
	if sf == nil || tt == nil {
		return nil
	}

	out := fs.shaper.Shape(shaping.Input{
		Text:      runes,
		RunStart:  0,
		RunEnd:    len(runes),
		Direction: di.DirectionLTR,
		Face:      tt,
		Size:      fixed.Int26_6(math.Round(fs.size * 64)),
		Script:    language.Latin,
	})
	if len(out.Glyphs) == 0 {
		return nil
	}

	var clusters []ShapedCluster
	for i := 0; i < len(out.Glyphs); {
		g := out.Glyphs[i]
		idx := g.TextIndex()
		rc := g.RunesCount()
		if rc < 1 {
			rc = 1
		}
		j := i + 1
		for j < len(out.Glyphs) && out.Glyphs[j].TextIndex() == idx {
			j++
		}
		endIdx := idx + rc
		if endIdx > len(runes) {
			endIdx = len(runes)
		}
		span := 0
		for k := idx; k < endIdx; k++ {
			rw := editor.RuneWidth(runes[k])
			if rw < 1 {
				rw = 1
			}
			span += rw
		}
		if span < 1 {
			span = 1
		}
		clusters = append(clusters, ShapedCluster{
			Text:              string(runes[idx:endIdx]),
			RuneOffset:        idx,
			RuneCount:         endIdx - idx,
			CellSpan:          span,
			Glyphs:            out.Glyphs[i:j],
			Font:              sf,
			FontTag:           tag,
			UsedDedicatedBold: usedDedicatedBold,
		})
		i = j
	}
	return clusters
}

func rasterizeGlyphToMask(ras *vector.Rasterizer, f *sfnt.Font, buf *sfnt.Buffer, gid uint32, ppem fixed.Int26_6, ox, oy float32) {
	segs, err := f.LoadGlyph(buf, sfnt.GlyphIndex(gid), ppem, nil)
	if err != nil {
		return
	}
	for _, seg := range segs {
		switch seg.Op {
		case sfnt.SegmentOpMoveTo:
			ras.MoveTo(ox+float32(seg.Args[0].X)/64, oy+float32(seg.Args[0].Y)/64)
		case sfnt.SegmentOpLineTo:
			ras.LineTo(ox+float32(seg.Args[0].X)/64, oy+float32(seg.Args[0].Y)/64)
		case sfnt.SegmentOpQuadTo:
			ras.QuadTo(
				ox+float32(seg.Args[0].X)/64, oy+float32(seg.Args[0].Y)/64,
				ox+float32(seg.Args[1].X)/64, oy+float32(seg.Args[1].Y)/64,
			)
		case sfnt.SegmentOpCubeTo:
			ras.CubeTo(
				ox+float32(seg.Args[0].X)/64, oy+float32(seg.Args[0].Y)/64,
				ox+float32(seg.Args[1].X)/64, oy+float32(seg.Args[1].Y)/64,
				ox+float32(seg.Args[2].X)/64, oy+float32(seg.Args[2].Y)/64,
			)
		}
	}
}

// RasterizeCluster renders a shaped glyph or multi-rune ligature cluster
// into a white-RGB alpha-masked RGBA buffer.
func (fs *FontSet) RasterizeCluster(cluster ShapedCluster, style GlyphStyle) (rgba []byte, w, h int) {
	w = fs.cellW * cluster.CellSpan
	h = fs.cellH
	if w <= 0 || h <= 0 || cluster.Font == nil || len(cluster.Glyphs) == 0 {
		return nil, w, h
	}

	var totalAdv float32
	maxRight := float32(w)
	for _, g := range cluster.Glyphs {
		right := totalAdv + float32(g.XOffset+g.XBearing+g.Width)/64
		if right > maxRight {
			maxRight = right
		}
		totalAdv += float32(g.Advance) / 64
	}
	if int(math.Ceil(float64(maxRight))) > w {
		w = int(math.Ceil(float64(maxRight)))
	}

	ppem := fixed.Int26_6(math.Round(fs.size * 64))
	ras := vector.NewRasterizer(w, h)
	bold := (style & GlyphBold) != 0

	startX := float32(0)
	if len(cluster.Glyphs) == 1 && totalAdv > 0 && totalAdv < float32(w) && maxRight <= float32(fs.cellW*cluster.CellSpan) {
		startX = (float32(w) - totalAdv) / 2
	}

	drawPass := func(dx float32) {
		dotX := startX + dx
		for _, g := range cluster.Glyphs {
			gx := dotX + float32(g.XOffset)/64
			gy := float32(fs.baseline) - float32(g.YOffset)/64
			rasterizeGlyphToMask(ras, cluster.Font, &fs.glyphBuf, uint32(g.GlyphID), ppem, gx, gy)
			dotX += float32(g.Advance) / 64
		}
	}

	drawPass(0)
	if bold && !cluster.UsedDedicatedBold {
		drawPass(1)
	}

	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	ras.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})

	anyNonZero := false
	for _, a := range mask.Pix {
		if a != 0 {
			anyNonZero = true
			break
		}
	}
	if !anyNonZero {
		return nil, w, h
	}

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
	return rgba, w, h
}
