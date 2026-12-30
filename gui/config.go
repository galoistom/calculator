//go:build gui && (!js || !wasm)

package gui

import (
	"math"

	"calculator/editor"
)

// ScreenRect represents a display bounds rectangle in SDL screen coordinates.
type ScreenRect struct {
	X, Y, W, H int
}

// Options configures the zero-CGO SDL3 GUI frontend.
type Options struct {
	Title                string
	Width                int // <= 0 adapts automatically to display usable bounds and font size
	Height               int // <= 0 adapts automatically to display usable bounds and font size
	FontPath             string
	CJKFontPath          string
	FontSize             int
	MacNoSwapCmdOpt      bool // false (default) swaps Left Command <-> Left Option on macOS
	InvertScroll         bool // true flips vertical mouse/trackpad scroll direction
	CursorTrailMs        int  // <0 uses default (480ms); 0 disables cursor trail
	CursorTrailThreshold int  // <0 uses default (1 cell)
	OnOpenFile           func(path string) error
	OnClipboardReady     func(setter func(text string))
	OnClipboardReadReady func(getter func() (string, error))
	OnClipboardCopy      func(text string)
}

func (o Options) withDefaults() Options {
	if o.Title == "" {
		o.Title = "Calculator Emacs"
	}
	if o.FontSize <= 0 {
		o.FontSize = editor.DefaultFontSize
	} else {
		o.FontSize = editor.ClampFontSize(o.FontSize)
	}
	if o.CursorTrailMs < 0 {
		o.CursorTrailMs = 480
	}
	if o.CursorTrailThreshold < 0 {
		o.CursorTrailThreshold = 1
	}
	return o
}

// ComputeAdaptiveWindowSize computes an Emacs-style initial window geometry (w, h, x, y)
// in SDL logical window coordinates tailored to the usable display area and character cell metrics.
// Explicit reqW/reqH values (> 0) are honored while staying within usable bounds when available.
func ComputeAdaptiveWindowSize(usable ScreenRect, cellW, cellH int, pixelDensity float32, reqW, reqH int) (w, h, x, y int) {
	d := float64(pixelDensity)
	if d <= 0 {
		d = 1
	}
	lcW := float64(cellW) / d
	if lcW < 4 {
		lcW = 9
	}
	lcH := float64(cellH) / d
	if lcH < 8 {
		lcH = 19
	}

	autoW := reqW <= 0
	autoH := reqH <= 0

	if usable.W <= 0 || usable.H <= 0 {
		w = reqW
		h = reqH
		if autoW {
			w = int(math.Round(120 * lcW))
			if w < 1024 {
				w = 1024
			}
		}
		if autoH {
			h = int(math.Round(38 * lcH))
			if h < 700 {
				h = 700
			}
		}
		return w, h, 0, 0
	}

	maxBoundW := int(math.Round(float64(usable.W) * 0.90))
	if usable.W > 60 && maxBoundW > usable.W-24 {
		maxBoundW = usable.W - 24
	}
	if maxBoundW < 320 {
		maxBoundW = usable.W
	}
	maxBoundH := int(math.Round(float64(usable.H) * 0.88))
	if usable.H > 60 && maxBoundH > usable.H-24 {
		maxBoundH = usable.H - 24
	}
	if maxBoundH < 240 {
		maxBoundH = usable.H
	}

	if autoW {
		minComfortW := int(math.Round(108 * lcW))
		maxComfortW := int(math.Round(160 * lcW))
		propW := int(math.Round(float64(usable.W) * 0.72))
		w = propW
		if minComfortW > w {
			w = minComfortW
		}
		if maxComfortW > 0 && w > maxComfortW {
			w = maxComfortW
		}
		if w > maxBoundW {
			w = maxBoundW
		}
		// Snap to whole character cells so no partial-cell sliver remains.
		cols := int(float64(w) / lcW)
		if cols < 20 {
			cols = 20
		}
		for cols > 20 && int(math.Round(float64(cols)*lcW)) > maxBoundW {
			cols--
		}
		w = int(math.Round(float64(cols) * lcW))
		if w > usable.W {
			w = usable.W
		}
	} else {
		w = reqW
		if w > usable.W {
			w = usable.W
		}
	}

	if autoH {
		minComfortH := int(math.Round(36 * lcH))
		maxComfortH := int(math.Round(56 * lcH))
		propH := int(math.Round(float64(usable.H) * 0.80))
		h = propH
		if minComfortH > h {
			h = minComfortH
		}
		if maxComfortH > 0 && h > maxComfortH {
			h = maxComfortH
		}
		if h > maxBoundH {
			h = maxBoundH
		}
		rows := int(float64(h) / lcH)
		if rows < 6 {
			rows = 6
		}
		for rows > 6 && int(math.Round(float64(rows)*lcH)) > maxBoundH {
			rows--
		}
		h = int(math.Round(float64(rows) * lcH))
		if h > usable.H {
			h = usable.H
		}
	} else {
		h = reqH
		if h > usable.H {
			h = usable.H
		}
	}

	x = usable.X + (usable.W-w)/2
	y = usable.Y + (usable.H-h)/2
	if x < usable.X {
		x = usable.X
	}
	if y < usable.Y {
		y = usable.Y
	}
	return w, h, x, y
}
