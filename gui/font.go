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

// FontSet manages a primary monospace font, optional bold and italic faces,
// Nerd Font / Unicode symbol fallbacks, and a CJK fallback font using pure Go
// OpenType/TrueType parsing, HarfBuzz-compatible shaping, and rasterization.
type FontSet struct {
	primaryPath string
	boldPath    string
	italicPath  string
	cjkPath     string

	boldLoaded     bool
	italicLoaded   bool
	cjkLoaded      bool
	fallbackLoaded bool

	primaryFont   *sfnt.Font
	boldFont      *sfnt.Font
	italicFont    *sfnt.Font
	cjkFont       *sfnt.Font
	fallbackFonts []*sfnt.Font

	primaryTT *ttfont.Face
	boldTT    *ttfont.Face
	italicTT  *ttfont.Face

	primaryFace   font.Face
	boldFace      font.Face
	italicFace    font.Face
	cjkFace       font.Face
	fallbackFaces []font.Face

	shaper   shaping.HarfbuzzShaper
	size     float64
	cellW    int
	cellH    int
	ascent   int
	baseline int
	glyphBuf sfnt.Buffer
}

func isNerdFontRune(r rune) bool {
	return (r >= 0xE000 && r <= 0xF8FF) ||
		(r >= 0xF0000 && r <= 0x10FFFD) ||
		(r >= 0x23FB && r <= 0x23FE) ||
		r == 0x2B58
}

func isPowerlineFillRune(r rune) bool {
	return r >= 0xE0B0 && r <= 0xE0D7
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

	// Linux / BSD: prefer local Cascadia Code/Mono paths first to avoid spawning fc-match
	// on cold start; fall back to fc-match only when local candidates are absent.
	if primary == "" {
		var cascadiaCands []string
		if home != "" {
			cascadiaCands = append(cascadiaCands,
				filepath.Join(home, ".local/share/fonts/c/CascadiaCode.ttf"),
				filepath.Join(home, ".local/share/fonts/CascadiaCode.ttf"),
				filepath.Join(home, ".local/share/fonts/c/CascadiaCodeNF.ttf"),
				filepath.Join(home, ".local/share/fonts/c/CascadiaMono.ttf"),
				filepath.Join(home, ".local/share/fonts/CascadiaMono.ttf"),
				filepath.Join(home, ".local/share/fonts/c/CascadiaMonoNF.ttf"),
			)
		}
		cascadiaCands = append(cascadiaCands,
			"/usr/share/fonts/TTF/CascadiaCode.ttf",
			"/usr/share/fonts/truetype/cascadia/CascadiaCode.ttf",
			"/usr/share/fonts/cascadia-code/CascadiaCode.ttf",
			"/usr/share/fonts/TTF/CascadiaMono.ttf",
			"/usr/share/fonts/truetype/cascadia/CascadiaMono.ttf",
			"/usr/share/fonts/cascadia-mono/CascadiaMono.ttf",
		)
		primary = firstExisting(cascadiaCands...)
	}
	if primary == "" {
		cand := fcMatch("Cascadia Code,Cascadia Mono,monospace:style=Regular")
		if isScalableFont(cand) {
			primary = cand
		}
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
	if primary == "" {
		cand := fcMatch("monospace")
		if isScalableFont(cand) {
			primary = cand
		}
	}
	if !customPrimary {
		italic = siblingItalicFont(primary)
		if italic == "" && !strings.Contains(strings.ToLower(primary), "cascadia") {
			cand := fcMatch("Cascadia Code,Cascadia Mono,monospace:slant=italic")
			if isScalableFont(cand) && cand != primary {
				italic = cand
			}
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
		if bold == "" {
			cand := fcMatch("monospace:weight=bold")
			if isScalableFont(cand) && (cand != primary || strings.HasSuffix(strings.ToLower(cand), ".ttc")) {
				bold = cand
			}
		}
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

func appendUniqueFontPath(dst []string, seen map[string]struct{}, cand string) []string {
	if !isScalableFont(cand) {
		return dst
	}
	clean := filepath.Clean(cand)
	if _, ok := seen[clean]; ok {
		return dst
	}
	seen[clean] = struct{}{}
	return append(dst, clean)
}

// DiscoverFallbackFonts locates Nerd Font icon and Unicode symbol fallback fonts
// on Linux and macOS, excluding already-selected primary and CJK paths.
func DiscoverFallbackFonts(primaryPath, cjkPath string) []string {
	seen := make(map[string]struct{})
	if primaryPath != "" {
		seen[filepath.Clean(primaryPath)] = struct{}{}
	}
	if cjkPath != "" {
		seen[filepath.Clean(cjkPath)] = struct{}{}
	}

	home, _ := os.UserHomeDir()
	var out []string

	if runtime.GOOS == "darwin" {
		var nfCands []string
		if home != "" {
			nfCands = append(nfCands,
				filepath.Join(home, "Library/Fonts/SymbolsNerdFontMono-Regular.ttf"),
				filepath.Join(home, "Library/Fonts/SymbolsNerdFont-Regular.ttf"),
				filepath.Join(home, "Library/Fonts/NFM.ttf"),
				filepath.Join(home, "Library/Fonts/CaskaydiaMonoNerdFontMono-Regular.ttf"),
				filepath.Join(home, "Library/Fonts/CaskaydiaMonoNerdFont-Regular.ttf"),
				filepath.Join(home, "Library/Fonts/CaskaydiaCoveNerdFontMono-Regular.ttf"),
				filepath.Join(home, "Library/Fonts/CascadiaMonoNF.ttf"),
				filepath.Join(home, "Library/Fonts/CascadiaCodeNF.ttf"),
				filepath.Join(home, "Library/Fonts/HackNerdFontMono-Regular.ttf"),
				filepath.Join(home, "Library/Fonts/HackNerdFont-Regular.ttf"),
				filepath.Join(home, "Library/Fonts/MesloLGSNerdFontMono-Regular.ttf"),
				filepath.Join(home, "Library/Fonts/MesloLGS NF Regular.ttf"),
				filepath.Join(home, "Library/Fonts/JetBrainsMonoNerdFontMono-Regular.ttf"),
			)
		}
		nfCands = append(nfCands,
			"/Library/Fonts/SymbolsNerdFontMono-Regular.ttf",
			"/Library/Fonts/SymbolsNerdFont-Regular.ttf",
			"/Library/Fonts/CaskaydiaMonoNerdFontMono-Regular.ttf",
			"/Library/Fonts/CascadiaMonoNF.ttf",
			"/Library/Fonts/HackNerdFontMono-Regular.ttf",
		)
		out = appendUniqueFontPath(out, seen, firstExisting(nfCands...))
		out = appendUniqueFontPath(out, seen, "/System/Library/Fonts/Apple Symbols.ttf")
		return out
	}

	// Linux / BSD: prefer dedicated Symbols Nerd Font Mono first, then patched NF mono fonts,
	// then standard Unicode symbol fonts.
	var symNF []string
	if home != "" {
		symNF = append(symNF,
			filepath.Join(home, ".local/share/fonts/NFM.ttf"),
			filepath.Join(home, ".local/share/fonts/SymbolsNerdFontMono-Regular.ttf"),
			filepath.Join(home, ".local/share/fonts/SymbolsNerdFont-Regular.ttf"),
			filepath.Join(home, ".local/share/fonts/nerd-fonts/SymbolsNerdFontMono-Regular.ttf"),
		)
	}
	symNF = append(symNF,
		"/usr/share/fonts/TTF/SymbolsNerdFontMono-Regular.ttf",
		"/usr/share/fonts/nerd-fonts/SymbolsNerdFontMono-Regular.ttf",
		"/usr/share/fonts/truetype/nerd-fonts/SymbolsNerdFontMono-Regular.ttf",
		"/usr/share/fonts/TTF/SymbolsNerdFont-Regular.ttf",
	)
	if p := firstExisting(symNF...); p != "" {
		out = appendUniqueFontPath(out, seen, p)
	} else {
		out = appendUniqueFontPath(out, seen, fcMatch("Symbols Nerd Font Mono"))
		out = appendUniqueFontPath(out, seen, fcMatch("Symbols Nerd Font"))
	}

	var patchedNF []string
	if home != "" {
		patchedNF = append(patchedNF,
			filepath.Join(home, ".local/share/fonts/c/CascadiaMonoNF.ttf"),
			filepath.Join(home, ".local/share/fonts/c/CascadiaCodeNF.ttf"),
			filepath.Join(home, ".local/share/fonts/CascadiaMonoNF.ttf"),
		)
	}
	patchedNF = append(patchedNF,
		"/usr/share/fonts/TTF/HackNerdFontMono-Regular.ttf",
		"/usr/share/fonts/TTF/HackNerdFont-Regular.ttf",
		"/usr/share/fonts/TTF/CaskaydiaMonoNerdFontMono-Regular.ttf",
		"/usr/share/fonts/TTF/JetBrainsMonoNerdFontMono-Regular.ttf",
	)
	if p := firstExisting(patchedNF...); p != "" {
		out = appendUniqueFontPath(out, seen, p)
	} else if len(out) == 0 {
		out = appendUniqueFontPath(out, seen, fcMatch("CaskaydiaMono Nerd Font Mono"))
		out = appendUniqueFontPath(out, seen, fcMatch("Hack Nerd Font Mono"))
	}

	symUnicode := firstExisting(
		"/usr/share/fonts/noto/NotoSansSymbols2-Regular.ttf",
		"/usr/share/fonts/truetype/noto/NotoSansSymbols2-Regular.ttf",
		"/usr/share/fonts/noto/NotoSansSymbols-Regular.ttf",
		"/usr/share/fonts/truetype/noto/NotoSansSymbols-Regular.ttf",
	)
	if symUnicode != "" {
		out = appendUniqueFontPath(out, seen, symUnicode)
	} else {
		out = appendUniqueFontPath(out, seen, fcMatch("Noto Sans Symbols 2"))
	}
	return out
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

type preloadedFont struct {
	primaryPath, boldPath, italicPath, cjkPath string
	primary                                    *sfnt.Font
	primaryTT                                  *ttfont.Face
	err                                        error
}

func preloadPrimaryFont(fontPath, cjkPath string) preloadedFont {
	p, b, it, c := DiscoverFonts(fontPath, cjkPath)
	if p == "" {
		return preloadedFont{err: fmt.Errorf("no monospace font found (pass --font /path/to/font.ttf)")}
	}
	pf, ptt, perr := loadSFNT(p, false)
	if perr != nil {
		return preloadedFont{err: fmt.Errorf("load primary font %s: %w", p, perr)}
	}
	return preloadedFont{
		primaryPath: p,
		boldPath:    b,
		italicPath:  it,
		cjkPath:     c,
		primary:     pf,
		primaryTT:   ptt,
	}
}

func newFontSetFromPrimary(pre preloadedFont, pxSize float64) (*FontSet, error) {
	if pre.err != nil {
		return nil, pre.err
	}
	if pre.primary == nil {
		return nil, fmt.Errorf("no primary font parsed")
	}
	fs := &FontSet{
		primaryPath: pre.primaryPath,
		boldPath:    pre.boldPath,
		italicPath:  pre.italicPath,
		cjkPath:     pre.cjkPath,
		primaryFont: pre.primary,
		primaryTT:   pre.primaryTT,
	}
	if err := fs.SetSize(pxSize); err != nil {
		fs.Close()
		return nil, err
	}
	return fs, nil
}

// NewFontSet loads the primary font immediately and configures optional bold, italic,
// CJK, and Nerd Font / Unicode symbol fallbacks for lazy on-demand loading.
func NewFontSet(primaryPath, boldPath, italicPath, cjkPath string, pxSize float64) (*FontSet, error) {
	if primaryPath == "" {
		return nil, fmt.Errorf("no monospace font found (pass --font /path/to/font.ttf)")
	}
	primary, primaryTT, err := loadSFNT(primaryPath, false)
	if err != nil {
		return nil, fmt.Errorf("load primary font %s: %w", primaryPath, err)
	}
	return newFontSetFromPrimary(preloadedFont{
		primaryPath: primaryPath,
		boldPath:    boldPath,
		italicPath:  italicPath,
		cjkPath:     cjkPath,
		primary:     primary,
		primaryTT:   primaryTT,
	}, pxSize)
}

func (fs *FontSet) faceOpts(pxSize float64) *opentype.FaceOptions {
	return &opentype.FaceOptions{
		Size:    pxSize,
		DPI:     72,
		Hinting: font.HintingFull,
	}
}

func (fs *FontSet) ensureBold() {
	if fs.boldLoaded {
		return
	}
	fs.boldLoaded = true
	if fs.boldPath == "" {
		return
	}
	if bf, btt, err := loadSFNT(fs.boldPath, true); err == nil {
		fs.boldFont = bf
		fs.boldTT = btt
		if fs.size > 0 {
			if f, ferr := opentype.NewFace(bf, fs.faceOpts(fs.size)); ferr == nil {
				fs.boldFace = f
			}
		}
	}
}

func (fs *FontSet) ensureItalic() {
	if fs.italicLoaded {
		return
	}
	fs.italicLoaded = true
	if fs.italicPath == "" {
		return
	}
	if itf, itt, err := loadSFNT(fs.italicPath, false); err == nil {
		fs.italicFont = itf
		fs.italicTT = itt
		if fs.size > 0 {
			if f, ferr := opentype.NewFace(itf, fs.faceOpts(fs.size)); ferr == nil {
				fs.italicFace = f
			}
		}
	}
}

func (fs *FontSet) ensureCJK() {
	if fs.cjkLoaded {
		return
	}
	fs.cjkLoaded = true
	if fs.cjkPath == "" {
		return
	}
	if cf, _, err := loadSFNT(fs.cjkPath, false); err == nil {
		fs.cjkFont = cf
		if fs.size > 0 {
			if f, ferr := opentype.NewFace(cf, fs.faceOpts(fs.size)); ferr == nil {
				fs.cjkFace = f
			}
		}
	}
}

func (fs *FontSet) ensureFallbacks() {
	if fs.fallbackLoaded {
		return
	}
	fs.fallbackLoaded = true
	paths := DiscoverFallbackFonts(fs.primaryPath, fs.cjkPath)
	if len(paths) == 0 {
		return
	}
	opts := fs.faceOpts(fs.size)
	for _, fp := range paths {
		if ff, _, ferr := loadSFNT(fp, false); ferr == nil && ff != nil {
			fs.fallbackFonts = append(fs.fallbackFonts, ff)
			var face font.Face
			if fs.size > 0 {
				if f, err := opentype.NewFace(ff, opts); err == nil {
					face = f
				}
			}
			fs.fallbackFaces = append(fs.fallbackFaces, face)
		}
	}
}

// SetSize recreates faces for the given pixel height and recomputes cell metrics.
func (fs *FontSet) SetSize(pxSize float64) error {
	if pxSize < 6 {
		pxSize = 6
	}
	if pxSize > 96 {
		pxSize = 96
	}
	opts := fs.faceOpts(pxSize)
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
	var fbFaces []font.Face
	if len(fs.fallbackFonts) > 0 {
		fbFaces = make([]font.Face, len(fs.fallbackFonts))
		for i, ff := range fs.fallbackFonts {
			if f, ferr := opentype.NewFace(ff, opts); ferr == nil {
				fbFaces[i] = f
			}
		}
	}

	fs.closeFaces()
	fs.primaryFace = pf
	fs.boldFace = bf
	fs.italicFace = itf
	fs.cjkFace = cf
	fs.fallbackFaces = fbFaces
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
	for i, f := range fs.fallbackFaces {
		if f != nil {
			_ = f.Close()
			fs.fallbackFaces[i] = nil
		}
	}
	fs.fallbackFaces = nil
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

func alphaMaskToRGBA(mask *image.Alpha, w, h int) []byte {
	if mask == nil || w <= 0 || h <= 0 {
		return nil
	}
	anyNonZero := false
	for _, a := range mask.Pix {
		if a != 0 {
			anyNonZero = true
			break
		}
	}
	if !anyNonZero {
		return nil
	}
	rgba := make([]byte, w*h*4)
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
	return rgba
}

func (fs *FontSet) selectFontForRune(r rune, style GlyphStyle) (chosenFont *sfnt.Font, chosenFace font.Face, usedDedicatedBold bool) {
	bold := (style & GlyphBold) != 0
	italic := (style & GlyphItalic) != 0
	if italic {
		fs.ensureItalic()
		if fs.italicFace != nil && fs.hasGlyph(fs.italicFont, r) {
			return fs.italicFont, fs.italicFace, false
		}
	}
	if bold {
		fs.ensureBold()
		if fs.boldFace != nil && fs.hasGlyph(fs.boldFont, r) {
			return fs.boldFont, fs.boldFace, true
		}
	}
	if fs.hasGlyph(fs.primaryFont, r) {
		return fs.primaryFont, fs.primaryFace, false
	}
	if isNerdFontRune(r) {
		fs.ensureFallbacks()
		for i, ff := range fs.fallbackFonts {
			if i < len(fs.fallbackFaces) && fs.fallbackFaces[i] != nil && fs.hasGlyph(ff, r) {
				return ff, fs.fallbackFaces[i], false
			}
		}
		return nil, fs.primaryFace, false
	}
	if r > 0x7F && (editor.RuneWidth(r) == 2 || (r >= 0x2E80 && r <= 0x9FFF) || (r >= 0x3000 && r <= 0x30FF) || (r >= 0xAC00 && r <= 0xD7AF)) {
		fs.ensureCJK()
		if fs.cjkFace != nil && fs.hasGlyph(fs.cjkFont, r) {
			return fs.cjkFont, fs.cjkFace, false
		}
	}
	fs.ensureFallbacks()
	for i, ff := range fs.fallbackFonts {
		if i < len(fs.fallbackFaces) && fs.fallbackFaces[i] != nil && fs.hasGlyph(ff, r) {
			return ff, fs.fallbackFaces[i], false
		}
	}
	fs.ensureCJK()
	if fs.cjkFace != nil && fs.hasGlyph(fs.cjkFont, r) {
		return fs.cjkFont, fs.cjkFace, false
	}
	return nil, fs.primaryFace, false
}

func (fs *FontSet) rasterizeFittedGlyph(f *sfnt.Font, r rune, w, h int, stretchToCell, bold bool) []byte {
	if f == nil || w <= 0 || h <= 0 {
		return nil
	}
	gid, err := f.GlyphIndex(&fs.glyphBuf, r)
	if err != nil || gid == 0 {
		return nil
	}
	ppem := fixed.Int26_6(math.Round(fs.size * 64))
	segs, err := f.LoadGlyph(&fs.glyphBuf, gid, ppem, nil)
	if err != nil || len(segs) == 0 {
		return nil
	}
	bbox := segs.Bounds()
	minX := float32(bbox.Min.X) / 64
	minY := float32(bbox.Min.Y) / 64
	maxX := float32(bbox.Max.X) / 64
	maxY := float32(bbox.Max.Y) / 64
	glyphW := maxX - minX
	glyphH := maxY - minY
	if glyphW <= 0 || glyphH <= 0 {
		return nil
	}

	var scaleX, scaleY, tx, ty float32
	if stretchToCell {
		scaleX = float32(w) / glyphW
		scaleY = float32(h) / glyphH
		tx = -minX * scaleX
		ty = -minY * scaleY
	} else {
		scale := float32(1.0)
		if glyphW > float32(w) {
			if s := float32(w) / glyphW; s < scale {
				scale = s
			}
		}
		if glyphH > float32(h) {
			if s := float32(h) / glyphH; s < scale {
				scale = s
			}
		}
		scaleX, scaleY = scale, scale
		drawW := glyphW * scale
		drawH := glyphH * scale
		tx = (float32(w)-drawW)/2 - minX*scale
		if scale < 1.0 {
			centerY := float32(fs.baseline) - float32(fs.ascent)*0.38
			ty = centerY - ((minY+maxY)*0.5)*scale
		} else {
			ty = float32(fs.baseline)
		}
		if minY*scale+ty < 0 {
			ty = -minY * scale
		}
		if maxY*scale+ty > float32(h) {
			ty = float32(h) - maxY*scale
		}
		if drawH >= float32(h)-0.5 {
			ty = -minY * scale
		}
	}

	ras := vector.NewRasterizer(w, h)
	emit := func(dx float32) {
		for _, seg := range segs {
			switch seg.Op {
			case sfnt.SegmentOpMoveTo:
				ras.MoveTo(tx+dx+float32(seg.Args[0].X)/64*scaleX, ty+float32(seg.Args[0].Y)/64*scaleY)
			case sfnt.SegmentOpLineTo:
				ras.LineTo(tx+dx+float32(seg.Args[0].X)/64*scaleX, ty+float32(seg.Args[0].Y)/64*scaleY)
			case sfnt.SegmentOpQuadTo:
				ras.QuadTo(
					tx+dx+float32(seg.Args[0].X)/64*scaleX, ty+float32(seg.Args[0].Y)/64*scaleY,
					tx+dx+float32(seg.Args[1].X)/64*scaleX, ty+float32(seg.Args[1].Y)/64*scaleY,
				)
			case sfnt.SegmentOpCubeTo:
				ras.CubeTo(
					tx+dx+float32(seg.Args[0].X)/64*scaleX, ty+float32(seg.Args[0].Y)/64*scaleY,
					tx+dx+float32(seg.Args[1].X)/64*scaleX, ty+float32(seg.Args[1].Y)/64*scaleY,
					tx+dx+float32(seg.Args[2].X)/64*scaleX, ty+float32(seg.Args[2].Y)/64*scaleY,
				)
			}
		}
	}
	emit(0)
	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	ras.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})
	return alphaMaskToRGBA(mask, w, h)
}

func fallbackGlyphOverflowsCell(face font.Face, r rune, w, h, baseline int) bool {
	if face == nil {
		return false
	}
	bounds, _, ok := face.GlyphBounds(r)
	if !ok {
		return false
	}
	gw := (bounds.Max.X - bounds.Min.X).Ceil()
	gh := (bounds.Max.Y - bounds.Min.Y).Ceil()
	top := baseline + bounds.Min.Y.Floor()
	bottom := baseline + bounds.Max.Y.Ceil()
	return gw > w || gh > h || top < 0 || bottom > h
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
	chosenFont, chosenFace, usedDedicatedBold := fs.selectFontForRune(r, style)
	if chosenFont != nil {
		isFallback := chosenFont != fs.primaryFont && chosenFont != fs.boldFont && chosenFont != fs.italicFont
		if isNerdFontRune(r) {
			if out := fs.rasterizeFittedGlyph(chosenFont, r, w, h, isPowerlineFillRune(r), false); len(out) > 0 {
				return out, w, h, wide
			}
		} else if isFallback && fallbackGlyphOverflowsCell(chosenFace, r, w, h, fs.baseline) {
			if out := fs.rasterizeFittedGlyph(chosenFont, r, w, h, false, bold && !usedDedicatedBold); len(out) > 0 {
				return out, w, h, wide
			}
		}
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

	_ = bold
	_ = usedDedicatedBold
	_ = draw.Over
	return alphaMaskToRGBA(mask, w, h), w, h, wide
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

	if italic {
		fs.ensureItalic()
	}
	if bold {
		fs.ensureBold()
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
		Text:         runes,
		RunStart:     0,
		RunEnd:       len(runes),
		Direction:    di.DirectionLTR,
		Face:         tt,
		Size:         fixed.Int26_6(math.Round(fs.size * 64)),
		Script:       language.Latin,
		FontFeatures: defaultLigatureFeatures,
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

	_ = bold
	mask := image.NewAlpha(image.Rect(0, 0, w, h))
	ras.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})
	return alphaMaskToRGBA(mask, w, h), w, h
}
