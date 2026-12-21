//go:build gui && (!js || !wasm)

package gui

import (
	"testing"
	"time"
)

func TestDiscoverFontsAndRasterize(t *testing.T) {
	primary, bold, cjk := DiscoverFonts("", "")
	if primary == "" {
		t.Skip("no system monospace font available in test environment")
	}
	fs, err := NewFontSet(primary, bold, cjk, 16)
	if err != nil {
		t.Fatalf("NewFontSet(%q, %q, %q) failed: %v", primary, bold, cjk, err)
	}
	defer fs.Close()

	cellW, cellH := fs.CellSize()
	if cellW <= 0 || cellH <= 0 {
		t.Fatalf("invalid cell size: %dx%d", cellW, cellH)
	}

	rgbaA, wA, hA, wideA := fs.Rasterize('A', false)
	if wideA || wA != cellW || hA != cellH || len(rgbaA) != wA*hA*4 {
		t.Fatalf("Rasterize('A'): wide=%v size=%dx%d bytes=%d (cell=%dx%d)", wideA, wA, hA, len(rgbaA), cellW, cellH)
	}
	if !hasVisibleAlpha(rgbaA) {
		t.Fatal("expected visible pixels for 'A'")
	}

	rgbaBold, _, _, _ := fs.Rasterize('A', true)
	if !hasVisibleAlpha(rgbaBold) {
		t.Fatal("expected visible pixels for bold 'A'")
	}

	if rgbaSp, _, _, _ := fs.Rasterize(' ', false); len(rgbaSp) != 0 {
		t.Fatalf("expected empty rasterization for space, got %d bytes", len(rgbaSp))
	}

	if cjk != "" {
		rgbaCJK, wCJK, hCJK, wideCJK := fs.Rasterize('你', false)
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
	primary, bold, cjk := DiscoverFonts("", "")
	if primary == "" {
		t.Skip("no system monospace font available in test environment")
	}
	fs, err := NewFontSet(primary, bold, cjk, 15)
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

	s1, err := atlas.Lookup('A', false)
	if err != nil || s1.Empty {
		t.Fatalf("first Lookup('A') failed: slot=%+v err=%v", s1, err)
	}
	if uploads != 1 {
		t.Fatalf("expected 1 upload, got %d", uploads)
	}

	s2, err := atlas.Lookup('A', false)
	if err != nil || s2 != s1 {
		t.Fatalf("cache hit mismatch: %+v vs %+v (err=%v)", s2, s1, err)
	}
	if uploads != 1 {
		t.Fatalf("expected cache hit with 1 total upload, got %d", uploads)
	}

	sp, err := atlas.Lookup(' ', false)
	if err != nil || !sp.Empty || uploads != 1 {
		t.Fatalf("space lookup: slot=%+v uploads=%d err=%v", sp, uploads, err)
	}

	sb, err := atlas.Lookup('B', false)
	if err != nil || sb.Empty {
		t.Fatalf("Lookup('B') failed: slot=%+v err=%v", sb, err)
	}
	if sb.X < s1.X+s1.W+1 {
		t.Fatalf("expected 'B' packed after 'A' with padding: A=%+v B=%+v", s1, sb)
	}

	if cjk != "" {
		sc, err := atlas.Lookup('你', false)
		if err != nil || sc.Empty || !sc.Wide || sc.W != fs.cellW*2 {
			t.Fatalf("Lookup('你') failed: slot=%+v err=%v", sc, err)
		}
	}

	atlas.Reset()
	if atlas.Len() != 0 {
		t.Fatalf("expected empty atlas after Reset, got len=%d", atlas.Len())
	}
	if _, err := atlas.Lookup('A', false); err != nil {
		t.Fatalf("Lookup('A') after Reset failed: %v", err)
	}
	if uploads == 1 {
		t.Fatal("expected re-upload after Reset")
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
		{"mac Cmd+C copy (default)", ScancodeC, 0, KmodLGUI, true, false, "", 0, ActionCopy},
		{"mac Cmd+V paste (default)", ScancodeV, 0, KmodLGUI, true, false, "", 0, ActionPaste},
		{"mac Cmd+Q quit (default)", ScancodeQ, 0, KmodLGUI, true, false, "", 0, ActionQuit},
		{"mac Cmd+- zoom out (default)", ScancodeMinus, 0, KmodLGUI, true, false, "", 0, ActionZoomOut},
		{"mac Cmd+0 zoom reset (default)", Scancode0, 0, KmodLGUI, true, false, "", 0, ActionZoomReset},
		{"mac Opt+x -> M-x (default)", ScancodeX, 0, KmodLAlt, true, false, "M-x", 'x', ActionNone},
		{"mac Cmd+x -> M-x (macCmdAsMeta)", ScancodeX, 0, KmodLGUI, true, true, "M-x", 'x', ActionNone},
		{"mac LAlt+c -> copy (macCmdAsMeta)", ScancodeC, 0, KmodLAlt, true, true, "", 0, ActionCopy},
		{"mac RAlt+e -> M-e (macCmdAsMeta)", ScancodeE, 0, KmodRAlt, true, true, "M-e", 'e', ActionNone},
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
	t.Logf("loadSDL3() bound 34 symbols in %v", time.Since(start))
}
