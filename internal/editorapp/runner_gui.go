//go:build gui && (!js || !wasm)

package editorapp

import (
	"calculator/editor"
	"calculator/gui"
)

// HasGUI reports whether this binary includes the SDL3 GUI frontend.
const HasGUI = true

// RunGUI launches the SDL3 desktop GUI editor with opts.
func RunGUI(opts EditorOptions) error {
	opts.ClipboardWriter = nil

	var initial *editor.Buffer
	if opts.Path == "" && len(opts.ExtraPaths) == 0 {
		initial = editor.NewBuffer("*scratch*", DefaultScratchContent)
	}

	app, err := initEditorApp(100, 32, initial, opts)
	if err != nil {
		return err
	}
	defer app.Close()

	fontSize := opts.FontSize
	if fontSize <= 0 && app.Session().FontSize > 0 {
		fontSize = app.Session().FontSize
	} else if opts.FontSize > 0 {
		app.Session().FontSize = editor.ClampFontSize(opts.FontSize)
	}

	guiOpts := gui.Options{
		Title:                "Calculator Emacs",
		Width:                1280,
		Height:               800,
		FontPath:             opts.FontPath,
		CJKFontPath:          opts.CJKFontPath,
		FontSize:             fontSize,
		MacNoSwapCmdOpt:      opts.MacNoSwapCmdOpt,
		InvertScroll:         opts.InvertScroll,
		CursorTrailMs:        opts.CursorTrailMs,
		CursorTrailThreshold: opts.CursorTrailThreshold,
		OnOpenFile:           app.OpenFile,
		OnClipboardReady: func(fn func(string)) {
			app.SetClipboardHandler(fn)
		},
		OnClipboardReadReady: func(fn func() (string, error)) {
			app.SetClipboardGetter(fn)
		},
		OnClipboardCopy: func(text string) {
			app.RecordClipboardCopy(text)
		},
	}
	return gui.Run(app.Session(), guiOpts)
}
