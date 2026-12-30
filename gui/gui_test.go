//go:build gui && (!js || !wasm)

package gui

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestDiscoverFontsAndRasterize(t *testing.T) {
	primary, bold, italic, cjk := DiscoverFonts("", "")
	if primary == "" {
		t.Skip("no system monospace font available in test environment")
	}
	t.Logf("discovered fonts: primary=%q bold=%q italic=%q cjk=%q", primary, bold, italic, cjk)

	fs, err := NewFontSet(primary, bold, italic, cjk, 16)
	if err != nil {
		t.Fatalf("NewFontSet(%q, %q, %q, %q) failed: %v", primary, bold, italic, cjk, err)
	}
	defer fs.Close()

	cellW, cellH := fs.CellSize()
	if cellW <= 0 || cellH <= 0 {
		t.Fatalf("invalid cell size: %dx%d", cellW, cellH)
	}

	rgbaA, wA, hA, wideA := fs.Rasterize('A', GlyphRegular)
	if wideA || wA != cellW || hA != cellH || len(rgbaA) != wA*hA*4 {
		t.Fatalf("Rasterize('A'): wide=%v size=%dx%d bytes=%d (cell=%dx%d)", wideA, wA, hA, len(rgbaA), cellW, cellH)
	}
	if !hasVisibleAlpha(rgbaA) {
		t.Fatal("expected visible pixels for 'A'")
	}

	rgbaBold, _, _, _ := fs.Rasterize('A', GlyphBold)
	if !hasVisibleAlpha(rgbaBold) {
		t.Fatal("expected visible pixels for bold 'A'")
	}

	rgbaItalic, _, _, _ := fs.Rasterize('A', GlyphItalic)
	if !hasVisibleAlpha(rgbaItalic) {
		t.Fatal("expected visible pixels for italic 'A'")
	}

	if rgbaSp, _, _, _ := fs.Rasterize(' ', GlyphRegular); len(rgbaSp) != 0 {
		t.Fatalf("expected empty rasterization for space, got %d bytes", len(rgbaSp))
	}

	if cjk != "" {
		rgbaCJK, wCJK, hCJK, wideCJK := fs.Rasterize('你', GlyphRegular)
		if !wideCJK || wCJK != cellW*2 || hCJK != cellH {
			t.Fatalf("Rasterize('你'): wide=%v size=%dx%d, want true %dx%d", wideCJK, wCJK, hCJK, cellW*2, cellH)
		}
		if len(rgbaCJK) != wCJK*hCJK*4 || !hasVisibleAlpha(rgbaCJK) {
			t.Fatalf("expected visible CJK pixels for '你' using %q", cjk)
		}
	}
}

func hasVisibleAlpha(rgba []byte) bool {
	for i := 3; i < len(rgba); i += 4 {
		if rgba[i] != 0 {
			return true
		}
	}
	return false
}

func TestGlyphAtlasCacheAndReset(t *testing.T) {
	primary, bold, italic, cjk := DiscoverFonts("", "")
	if primary == "" {
		t.Skip("no system monospace font available in test environment")
	}
	fs, err := NewFontSet(primary, bold, italic, cjk, 15)
	if err != nil {
		t.Fatalf("NewFontSet failed: %v", err)
	}
	defer fs.Close()

	uploads := 0
	atlas := NewGlyphAtlas(512, 512, fs, func(x, y, w, h int, rgba []byte, pitch int) error {
		if x < 0 || y < 0 || x+w > 512 || y+h > 512 {
			t.Fatalf("upload rect out of bounds: (%d,%d %dx%d)", x, y, w, h)
		}
		if pitch != w*4 || len(rgba) != h*pitch {
			t.Fatalf("unexpected upload buffer pitch=%d len=%d for %dx%d", pitch, len(rgba), w, h)
		}
		uploads++
		return nil
	})

	s1, err := atlas.Lookup('A', GlyphRegular)
	if err != nil || s1.Empty {
		t.Fatalf("first Lookup('A') failed: slot=%+v err=%v", s1, err)
	}
	if uploads != 1 {
		t.Fatalf("expected 1 upload, got %d", uploads)
	}

	s2, err := atlas.Lookup('A', GlyphRegular)
	if err != nil || s2 != s1 {
		t.Fatalf("cache hit mismatch: %+v vs %+v (err=%v)", s2, s1, err)
	}
	if uploads != 1 {
		t.Fatalf("expected cache hit with 1 total upload, got %d", uploads)
	}

	// Italic style caches separately from regular style.
	si, err := atlas.Lookup('A', GlyphItalic)
	if err != nil || si.Empty || uploads != 2 {
		t.Fatalf("italic Lookup('A') failed: slot=%+v uploads=%d err=%v", si, uploads, err)
	}

	sp, err := atlas.Lookup(' ', GlyphRegular)
	if err != nil || !sp.Empty || uploads != 2 {
		t.Fatalf("space lookup: slot=%+v uploads=%d err=%v", sp, uploads, err)
	}

	sb, err := atlas.Lookup('B', GlyphRegular)
	if err != nil || sb.Empty {
		t.Fatalf("Lookup('B') failed: slot=%+v err=%v", sb, err)
	}
	if sb.X < si.X+si.W+1 {
		t.Fatalf("expected 'B' packed after italic 'A' with padding: Ai=%+v B=%+v", si, sb)
	}

	if cjk != "" {
		sc, err := atlas.Lookup('你', GlyphRegular)
		if err != nil || sc.Empty || !sc.Wide || sc.W != fs.cellW*2 {
			t.Fatalf("Lookup('你') failed: slot=%+v err=%v", sc, err)
		}
	}

	atlas.Reset()
	if atlas.Len() != 0 {
		t.Fatalf("expected empty atlas after Reset, got len=%d", atlas.Len())
	}
	if _, err := atlas.Lookup('A', GlyphRegular); err != nil {
		t.Fatalf("Lookup('A') after Reset failed: %v", err)
	}
	if uploads == 2 {
		t.Fatal("expected re-upload after Reset")
	}
}

func TestCursorTrailConvergenceAndGeometry(t *testing.T) {
	var tr CursorTrail
	t0 := time.Unix(1000, 0)

	// First target always snaps without activating animation.
	tr.Track(CursorRect{X: 0, Y: 0, W: 10, H: 20}, 180, 2)
	if tr.Active() {
		t.Fatal("expected first Track to snap")
	}

	// Small move below threshold snaps.
	tr.Track(CursorRect{X: 10, Y: 0, W: 10, H: 20}, 180, 2)
	if tr.Active() {
		t.Fatal("expected 1-cell move below threshold 2 to snap")
	}

	// Jump >= threshold activates exponential trail.
	tr.Track(CursorRect{X: 210, Y: 100, W: 10, H: 20}, 180, 2)
	if !tr.Active() {
		t.Fatal("expected jump to activate trail")
	}
	if !tr.Advance(t0, 180) {
		t.Fatal("expected trail still active after initial Advance")
	}
	q := tr.Quad()
	// Moving right+down: leading corner BR (index 2) must advance ahead of trailing corner TL (index 0).
	if q[2].X <= q[0].X+10 {
		t.Fatalf("expected leading BR corner ahead of trailing TL corner: TL=%+v BR=%+v", q[0], q[2])
	}
	tris := tr.Triangulate()
	for i, p := range tris {
		if math.IsNaN(float64(p.X)) || math.IsNaN(float64(p.Y)) || math.IsInf(float64(p.X), 0) || math.IsInf(float64(p.Y), 0) {
			t.Fatalf("non-finite vertex %d: %+v", i, p)
		}
	}

	// Converges cleanly within ~300ms (16ms frames).
	stillActive := true
	now := t0
	for i := 0; i < 30; i++ {
		now = now.Add(16 * time.Millisecond)
		if !tr.Advance(now, 180) {
			stillActive = false
			break
		}
	}
	if stillActive || tr.Active() {
		t.Fatalf("expected trail to converge within 480ms, quad=%+v", tr.Quad())
	}

	// durationMs == 0 disables trail.
	tr.Track(CursorRect{X: 0, Y: 0, W: 10, H: 20}, 0, 1)
	if tr.Active() {
		t.Fatal("expected durationMs=0 to disable trail")
	}

	// Cancel & Snap deactivate trail.
	tr.Track(CursorRect{X: 100, Y: 0, W: 10, H: 20}, 180, 1)
	if !tr.Active() {
		t.Fatal("expected trail active before Snap")
	}
	tr.Snap()
	if tr.Active() {
		t.Fatal("expected Snap to deactivate trail")
	}
	tr.Track(CursorRect{X: 200, Y: 0, W: 10, H: 20}, 180, 1)
	if !tr.Active() {
		t.Fatal("expected trail active before Cancel")
	}
	tr.Cancel()
	if tr.Active() {
		t.Fatal("expected Cancel to deactivate trail")
	}
}

func TestTranslateKeyLinuxAndMac(t *testing.T) {
	tests := []struct {
		name         string
		scan         Scancode
		key          Keycode
		mods         Keymod
		isMac        bool
		macCmdAsMeta bool
		wantKey      string
		wantChord    byte
		wantAction   SpecialAction
	}{
		{"linux C-x", ScancodeX, 0, KmodLCtrl, false, false, "C-x", 'x', ActionNone},
		{"linux C-SPC", ScancodeSpace, 0, KmodLCtrl, false, false, "C-SPC", ' ', ActionNone},
		{"linux C-@", Scancode2, 0, KmodLCtrl | KmodLShift, false, false, "C-@", '@', ActionNone},
		{"linux C-/", ScancodeSlash, 0, KmodLCtrl, false, false, "C-/", '/', ActionNone},
		{"linux C-_", ScancodeMinus, 0, KmodLCtrl | KmodLShift, false, false, "C-_", '_', ActionNone},
		{"linux C-.", ScancodePeriod, 0, KmodLCtrl, false, false, "C-.", '.', ActionNone},
		{"linux M-x", ScancodeX, 0, KmodLAlt, false, false, "M-x", 'x', ActionNone},
		{"linux M-e", ScancodeE, 0, KmodLAlt, false, false, "M-e", 'e', ActionNone},
		{"linux M-%", Scancode5, 0, KmodLAlt | KmodLShift, false, false, "M-%", '%', ActionNone},
		{"linux M-<", ScancodeComma, 0, KmodLAlt | KmodLShift, false, false, "M-<", '<', ActionNone},
		{"linux M->", ScancodePeriod, 0, KmodLAlt | KmodLShift, false, false, "M->", '>', ActionNone},
		{"linux M-!", Scancode1, 0, KmodLAlt | KmodLShift, false, false, "M-!", '!', ActionNone},
		{"linux M-:", ScancodeSemicolon, 0, KmodLAlt | KmodLShift, false, false, "M-:", ':', ActionNone},
		{"linux M-RET", ScancodeReturn, 0, KmodLAlt, false, false, "M-RET", 0, ActionNone},
		{"linux M-BS", ScancodeBackspace, 0, KmodLAlt, false, false, "M-DEL", 0, ActionNone},
		{"linux C-BS", ScancodeBackspace, 0, KmodLCtrl, false, false, "C-DEL", 0, ActionNone},
		{"linux M-LEFT", ScancodeLeft, 0, KmodLAlt, false, false, "M-LEFT", 0, ActionNone},
		{"linux C-RIGHT", ScancodeRight, 0, KmodLCtrl, false, false, "C-RIGHT", 0, ActionNone},
		{"linux S-UP", ScancodeUp, 0, KmodLShift, false, false, "S-UP", 0, ActionNone},
		{"linux AltGr passthrough", ScancodeE, 0, KmodRAlt | KmodMode, false, false, "", 0, ActionNone},
		{"linux Ctrl+Shift+C copy", ScancodeC, 0, KmodLCtrl | KmodLShift, false, false, "", 0, ActionCopy},
		{"linux Ctrl+Shift+V paste", ScancodeV, 0, KmodLCtrl | KmodLShift, false, false, "", 0, ActionPaste},
		{"linux Ctrl+= zoom in", ScancodeEquals, 0, KmodLCtrl, false, false, "", 0, ActionZoomIn},
		{"linux Ctrl+- zoom out", ScancodeMinus, 0, KmodLCtrl, false, false, "", 0, ActionZoomOut},
		{"linux Ctrl+0 zoom reset", Scancode0, 0, KmodLCtrl, false, false, "", 0, ActionZoomReset},
		{"linux plain letter defers to TEXT_INPUT", ScancodeA, 0, 0, false, false, "", 0, ActionNone},
		{"mac Opt+x -> M-x (no swap opt-out)", ScancodeX, 0, KmodLAlt, true, false, "M-x", 'x', ActionNone},
		{"mac Cmd+C copy (no swap opt-out)", ScancodeC, 0, KmodLGUI, true, false, "", 0, ActionCopy},
		{"mac Cmd+V paste (no swap opt-out)", ScancodeV, 0, KmodLGUI, true, false, "", 0, ActionPaste},
		{"mac Cmd+Q quit (no swap opt-out)", ScancodeQ, 0, KmodLGUI, true, false, "", 0, ActionQuit},
		{"mac Cmd+- zoom out (no swap opt-out)", ScancodeMinus, 0, KmodLGUI, true, false, "", 0, ActionZoomOut},
		{"mac Cmd+0 zoom reset (no swap opt-out)", Scancode0, 0, KmodLGUI, true, false, "", 0, ActionZoomReset},
		{"mac LCmd+x -> M-x (default swap)", ScancodeX, 0, KmodLGUI, true, true, "M-x", 'x', ActionNone},
		{"mac LCmd+e -> M-e (default swap)", ScancodeE, 0, KmodLGUI, true, true, "M-e", 'e', ActionNone},
		{"mac LCmd+- -> M-- (default swap)", ScancodeMinus, 0, KmodLGUI, true, true, "M--", '-', ActionNone},
		{"mac LOpt+c -> copy (default swap)", ScancodeC, 0, KmodLAlt, true, true, "", 0, ActionCopy},
		{"mac LOpt+v -> paste (default swap)", ScancodeV, 0, KmodLAlt, true, true, "", 0, ActionPaste},
		{"mac LOpt+q -> quit (default swap)", ScancodeQ, 0, KmodLAlt, true, true, "", 0, ActionQuit},
		{"mac LOpt+- -> zoom out (default swap)", ScancodeMinus, 0, KmodLAlt, true, true, "", 0, ActionZoomOut},
		{"mac RCmd+c -> copy (default swap)", ScancodeC, 0, KmodRGUI, true, true, "", 0, ActionCopy},
		{"mac ROpt+e -> M-e (default swap)", ScancodeE, 0, KmodRAlt, true, true, "M-e", 'e', ActionNone},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ev, chord, act := TranslateKey(tc.scan, tc.key, tc.mods, tc.isMac, tc.macCmdAsMeta)
			if act != tc.wantAction || ev.Key != tc.wantKey || chord != tc.wantChord {
				t.Fatalf("got (key=%q chord=%q act=%v), want (key=%q chord=%q act=%v)",
					ev.Key, chord, act, tc.wantKey, tc.wantChord, tc.wantAction)
			}
		})
	}
}

func TestIsZoomMod(t *testing.T) {
	if IsZoomMod(KmodLGUI, true, true) {
		t.Fatal("macOS LGUI (Meta when swapped) must not trigger zoom")
	}
	if !IsZoomMod(KmodLAlt, true, true) {
		t.Fatal("macOS LAlt (Cmd when swapped) should trigger zoom")
	}
	if !IsZoomMod(KmodRGUI, true, true) {
		t.Fatal("macOS RGUI (Cmd when swapped) should trigger zoom")
	}
	if !IsZoomMod(KmodLCtrl, true, true) {
		t.Fatal("macOS LCtrl should trigger zoom")
	}
	if IsZoomMod(KmodLAlt, false, false) {
		t.Fatal("Linux LAlt (Meta) must not trigger zoom")
	}
	if !IsZoomMod(KmodLCtrl, false, false) {
		t.Fatal("Linux LCtrl should trigger zoom")
	}
}

func TestResolveWheelYAndAccumulator(t *testing.T) {
	// Natural scroll (flipped=true) must NOT be negated again by ResolveWheelY.
	if got := ResolveWheelY(-2.0, true, false); got != -2.0 {
		t.Fatalf("ResolveWheelY(-2, flipped=true, invert=false) = %v, want -2", got)
	}
	if got := ResolveWheelY(1.0, false, false); got != 1.0 {
		t.Fatalf("ResolveWheelY(1, flipped=false, invert=false) = %v, want 1", got)
	}
	if got := ResolveWheelY(-2.0, true, true); got != 2.0 {
		t.Fatalf("ResolveWheelY(-2, flipped=true, invert=true) = %v, want 2", got)
	}

	var acc WheelAccumulator
	if s := acc.Add(1.0); s != 1 {
		t.Fatalf("discrete +1.0 = %d, want 1", s)
	}
	if s := acc.Add(-1.0); s != -1 {
		t.Fatalf("discrete -1.0 = %d, want -1", s)
	}
	if s := acc.Add(0.3); s != 0 {
		t.Fatalf("fractional 0.3 = %d, want 0", s)
	}
	if s := acc.Add(0.3); s != 0 {
		t.Fatalf("fractional 0.6 = %d, want 0", s)
	}
	if s := acc.Add(0.4); s != 1 {
		t.Fatalf("fractional 1.0 = %d, want 1", s)
	}
	// Direction reversal resets residual.
	if s := acc.Add(0.8); s != 0 {
		t.Fatalf("fractional 0.8 = %d, want 0", s)
	}
	if s := acc.Add(-0.5); s != 0 {
		t.Fatalf("reversal -0.5 = %d, want 0", s)
	}
	if s := acc.Add(-0.5); s != -1 {
		t.Fatalf("reversed sum -1.0 = %d, want -1", s)
	}
}

func TestPixelToCell(t *testing.T) {
	if c, r := PixelToCell(0, 0, 10, 20, 80, 24); c != 0 || r != 0 {
		t.Fatalf("origin = (%d,%d), want (0,0)", c, r)
	}
	if c, r := PixelToCell(35, 65, 10, 20, 80, 24); c != 3 || r != 3 {
		t.Fatalf("(35,65) = (%d,%d), want (3,3)", c, r)
	}
	if c, r := PixelToCell(-5, -10, 10, 20, 80, 24); c != 0 || r != 0 {
		t.Fatalf("negative clamp = (%d,%d), want (0,0)", c, r)
	}
	if c, r := PixelToCell(9999, 9999, 10, 20, 80, 24); c != 79 || r != 23 {
		t.Fatalf("upper clamp = (%d,%d), want (79,23)", c, r)
	}
}

func TestLoadSDL3DirectPurego(t *testing.T) {
	start := time.Now()
	if err := loadSDL3(); err != nil {
		t.Skipf("SDL3 runtime library unavailable: %v", err)
	}
	t.Logf("loadSDL3() loaded in %v", time.Since(start))
}

func TestLigatureShapingAndAtlasCluster(t *testing.T) {
	primary, bold, italic, cjk := DiscoverFonts("", "")
	if primary == "" {
		t.Skip("no system monospace font available in test environment")
	}
	fs, err := NewFontSet(primary, bold, italic, cjk, 16)
	if err != nil {
		t.Fatalf("NewFontSet failed: %v", err)
	}
	defer fs.Close()

	runes := []rune("a->b!=c")
	clusters := fs.ShapeRun(runes, GlyphRegular)
	if len(clusters) == 0 {
		t.Fatalf("ShapeRun returned no clusters for %q", string(runes))
	}

	uploads := 0
	atlas := NewGlyphAtlas(512, 512, fs, func(x, y, w, h int, rgba []byte, pitch int) error {
		uploads++
		return nil
	})
	cellW, cellH := fs.CellSize()

	for _, cl := range clusters {
		slot, err := atlas.LookupCluster(cl, GlyphRegular)
		if err != nil {
			t.Fatalf("LookupCluster(%q) failed: %v", cl.Text, err)
		}
		if !slot.Empty && (slot.W < cellW*cl.CellSpan || slot.H != cellH) {
			t.Fatalf("LookupCluster(%q) slot=%+v, want width>=%d height=%d", cl.Text, slot, cellW*cl.CellSpan, cellH)
		}
	}

	// Verify ligature substitution actually produces distinct glyph IDs when a ligature font (e.g. CascadiaCode) is active.
	if strings.Contains(strings.ToLower(primary), "cascadiacode") {
		plain := fs.ShapeRun([]rune("- > = !"), GlyphRegular)
		lig := fs.ShapeRun([]rune("->"), GlyphRegular)
		if len(plain) < 4 || len(lig) == 0 {
			t.Fatalf("unexpected shaping output plain=%d lig=%d", len(plain), len(lig))
		}
		if len(lig) == 2 && lig[0].Glyphs[0].GlyphID == plain[0].Glyphs[0].GlyphID && lig[1].Glyphs[0].GlyphID == plain[2].Glyphs[0].GlyphID {
			t.Fatalf("expected CascadiaCode '->' to substitute ligature glyphs, got plain=%+v lig=%+v", plain, lig)
		}
	}
}

func TestOptionsFontSizeDefaultsAndClamp(t *testing.T) {
	if got := (Options{}).withDefaults().FontSize; got != 15 {
		t.Fatalf("default FontSize = %d, want 15", got)
	}
	if got := (Options{FontSize: 32}).withDefaults().FontSize; got != 32 {
		t.Fatalf("explicit FontSize=32 -> %d, want 32", got)
	}
	if got := (Options{FontSize: 4}).withDefaults().FontSize; got != 8 {
		t.Fatalf("min clamp FontSize=4 -> %d, want 8", got)
	}
	if got := (Options{FontSize: 80}).withDefaults().FontSize; got != 42 {
		t.Fatalf("max clamp FontSize=80 -> %d, want 42", got)
	}
}

func TestNerdFontFallbackFitAndPowerlineCoverage(t *testing.T) {
	primary, bold, italic, cjk := DiscoverFonts("", "")
	if primary == "" {
		t.Skip("no system monospace font available in test environment")
	}
	fallbacks := DiscoverFallbackFonts(primary, cjk)
	if len(fallbacks) == 0 {
		t.Skip("no Nerd Font fallback installed in test environment")
	}
	t.Logf("primary=%q fallbacks=%v", primary, fallbacks)

	for _, sz := range []float64{17, 32} {
		fs, err := NewFontSet(primary, bold, italic, cjk, sz)
		if err != nil {
			t.Fatalf("NewFontSet(sz=%.0f) failed: %v", sz, err)
		}
		cellW, cellH := fs.CellSize()

		icons := []rune{
			'\ue0a0',     // pl-branch
			'\ue0b0',     // pl-left_hard_divider
			'\ue5fa',     // custom-folder_npm
			'\ue702',     // dev-git
			'\uea60',     // cod-add
			'\uf07c',     // fa-folder_open
			'\uf120',     // fa-terminal
			'\U000f024b', // md-folder (Nerd Font v3 supplementary PUA)
		}
		rendered := make(map[rune][]byte, len(icons))
		for _, r := range icons {
			rgba, w, h, wide := fs.Rasterize(r, GlyphRegular)
			if wide || w != cellW || h != cellH {
				fs.Close()
				t.Fatalf("sz=%.0f rune %U: got (%dx%d wide=%v), want (%dx%d wide=false)", sz, r, w, h, wide, cellW, cellH)
			}
			if len(rgba) != w*h*4 {
				fs.Close()
				t.Fatalf("sz=%.0f rune %U: len(rgba)=%d (no fallback glyph?), want %d", sz, r, len(rgba), w*h*4)
			}
			rendered[r] = rgba
		}

		// Icons must not collapse to identical .notdef tofu boxes.
		if string(rendered['\ue702']) == string(rendered['\uf07c']) ||
			string(rendered['\uf07c']) == string(rendered['\U000f024b']) {
			fs.Close()
			t.Fatalf("sz=%.0f Nerd Font icons produced identical pixels (tofu fallback?)", sz)
		}

		// Powerline U+E0B0 hard divider must fill cell height top-to-bottom on left edge,
		// reach the right edge at mid-height, and leave top-right/bottom-right corners transparent.
		pl := rendered['\ue0b0']
		topLeftAlpha := pl[3]
		midLeftAlpha := pl[((cellH/2)*cellW)*4+3]
		botLeftAlpha := pl[((cellH-1)*cellW)*4+3]
		midRightAlpha := pl[((cellH/2)*cellW+cellW-1)*4+3]
		topRightAlpha := pl[(cellW-1)*4+3]
		botRightAlpha := pl[((cellH-1)*cellW+cellW-1)*4+3]
		if topLeftAlpha == 0 || midLeftAlpha == 0 || botLeftAlpha == 0 || midRightAlpha == 0 || topRightAlpha != 0 || botRightAlpha != 0 {
			fs.Close()
			t.Fatalf("sz=%.0f U+E0B0 triangle geometry wrong: topL=%d midL=%d botL=%d midR=%d topR=%d botR=%d",
				sz, topLeftAlpha, midLeftAlpha, botLeftAlpha, midRightAlpha, topRightAlpha, botRightAlpha)
		}

		// Bold variant of Nerd Font icon renders cleanly inside cell bounds.
		bRgba, bw, bh, _ := fs.Rasterize('\uf120', GlyphBold)
		if len(bRgba) != bw*bh*4 || bw != cellW || bh != cellH {
			fs.Close()
			t.Fatalf("sz=%.0f bold Nerd Font icon failed: len=%d (%dx%d)", sz, len(bRgba), bw, bh)
		}
		fs.Close()
	}

	// Verify explicit NF primary font (when present) also works cleanly without clipping.
	for _, fb := range fallbacks {
		if strings.Contains(strings.ToLower(fb), "cascadiamononf") {
			fsNF, err := NewFontSet(fb, "", "", cjk, 17)
			if err != nil {
				t.Fatalf("NewFontSet(%q) failed: %v", fb, err)
			}
			cw, ch := fsNF.CellSize()
			for _, r := range []rune{'\ue0b0', '\uf07c', '\U000f024b'} {
				rgba, w, h, wide := fsNF.Rasterize(r, GlyphRegular)
				if wide || w != cw || h != ch || len(rgba) != w*h*4 {
					fsNF.Close()
					t.Fatalf("explicit NF primary %q rune %U failed: %dx%d wide=%v len=%d", fb, r, w, h, wide, len(rgba))
				}
			}
			fsNF.Close()
			break
		}
	}
}

func TestComputeAdaptiveWindowSize(t *testing.T) {
	// 1. Small 1366x768 laptop screen stays inside usable bounds without overflowing height.
	w, h, x, y := ComputeAdaptiveWindowSize(ScreenRect{X: 0, Y: 28, W: 1366, H: 740}, 9, 19, 1.0, 0, 0)
	if w <= 900 || w > 1366 || h <= 500 || h > 740 {
		t.Fatalf("small screen size out of range: %dx%d at (%d,%d)", w, h, x, y)
	}
	if w%9 != 0 || h%19 != 0 {
		t.Fatalf("expected cell-aligned small screen size, got %dx%d", w, h)
	}

	// 2. Large 4K 1x screen caps comfortable column width at <=160 cols for 15pt, but scales up for 32pt font.
	w15, h15, _, _ := ComputeAdaptiveWindowSize(ScreenRect{X: 0, Y: 0, W: 3840, H: 2110}, 9, 19, 1.0, 0, 0)
	if w15 > 160*9 || h15 > 56*19 {
		t.Fatalf("4K 15pt exceeded comfortable grid cap: %dx%d", w15, h15)
	}
	w32, h32, _, _ := ComputeAdaptiveWindowSize(ScreenRect{X: 0, Y: 0, W: 3840, H: 2110}, 19, 40, 1.0, 0, 0)
	if w32 <= w15 || h32 <= h15 {
		t.Fatalf("32pt on 4K should expand window compared to 15pt: 15pt=%dx%d, 32pt=%dx%d", w15, h15, w32, h32)
	}

	// 3. Retina 2x display (usable 1512x944 logical, physical cell 18x38) centers and respects logical units.
	wr, hr, xr, yr := ComputeAdaptiveWindowSize(ScreenRect{X: 0, Y: 25, W: 1512, H: 919}, 18, 38, 2.0, 0, 0)
	if wr > 1512 || hr > 919 || wr < 900 || hr < 600 {
		t.Fatalf("retina size out of range: %dx%d", wr, hr)
	}
	if xr <= 0 || yr <= 25 {
		t.Fatalf("expected centered window on retina, got (%d,%d)", xr, yr)
	}

	// 4. Explicit Width/Height still clamped to screen bounds if larger than display.
	wc, hc, _, _ := ComputeAdaptiveWindowSize(ScreenRect{X: 0, Y: 0, W: 1024, H: 600}, 9, 19, 1.0, 1280, 800)
	if wc != 1024 || hc != 600 {
		t.Fatalf("expected explicit size clamped to usable bounds, got %dx%d", wc, hc)
	}
}

func TestFontSetLazyLoadingAndResize(t *testing.T) {
	primary, bold, italic, cjk := DiscoverFonts("", "")
	if primary == "" {
		t.Skip("no system monospace font available")
	}
	fs, err := NewFontSet(primary, bold, italic, cjk, 16)
	if err != nil {
		t.Fatalf("NewFontSet failed: %v", err)
	}
	defer fs.Close()

	if fs.cjkLoaded || fs.fallbackLoaded || fs.boldLoaded || fs.italicLoaded {
		t.Fatalf("expected secondary fonts to remain lazy after NewFontSet, got cjk=%v fb=%v bold=%v italic=%v",
			fs.cjkLoaded, fs.fallbackLoaded, fs.boldLoaded, fs.italicLoaded)
	}

	// Plain ASCII regular rendering does not trigger CJK or Nerd Font fallback parsing.
	if rgba, _, _, _ := fs.Rasterize('A', GlyphRegular); !hasVisibleAlpha(rgba) {
		t.Fatal("expected visible ASCII 'A'")
	}
	if fs.cjkLoaded || fs.fallbackLoaded {
		t.Fatalf("expected ASCII rendering not to trigger secondary loads (cjk=%v fb=%v)", fs.cjkLoaded, fs.fallbackLoaded)
	}

	// Resize before secondary load, then trigger CJK and resize again.
	if err := fs.SetSize(24); err != nil {
		t.Fatalf("SetSize(24) failed: %v", err)
	}
	if cjk != "" {
		cw, ch := fs.CellSize()
		rgba, w, h, wide := fs.Rasterize('中', GlyphRegular)
		if !fs.cjkLoaded || !wide || w != cw*2 || h != ch || !hasVisibleAlpha(rgba) {
			t.Fatalf("lazy CJK after resize failed: loaded=%v wide=%v %dx%d (cell=%dx%d)", fs.cjkLoaded, wide, w, h, cw, ch)
		}
		if err := fs.SetSize(18); err != nil {
			t.Fatalf("SetSize(18) failed: %v", err)
		}
		cw2, ch2 := fs.CellSize()
		rgba2, w2, h2, wide2 := fs.Rasterize('文', GlyphRegular)
		if !wide2 || w2 != cw2*2 || h2 != ch2 || !hasVisibleAlpha(rgba2) {
			t.Fatalf("CJK after second resize failed: wide=%v %dx%d (cell=%dx%d)", wide2, w2, h2, cw2, ch2)
		}
	}
}
