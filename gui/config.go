//go:build gui && (!js || !wasm)

package gui

import "calculator/editor"

// Options configures the zero-CGO SDL3 GUI frontend.
type Options struct {
	Title                string
	Width                int
	Height               int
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
	if o.Width <= 0 {
		o.Width = 1280
	}
	if o.Height <= 0 {
		o.Height = 800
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
