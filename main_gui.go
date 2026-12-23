//go:build gui && (!js || !wasm)

package main

import (
	"calculator/editor"
	"calculator/gui"
	"calculator/internal/editorapp"
	"calculator/internal/scheme"
)

func runEditorGUI(args []string, opt, bootstrap bool) error {
	opts, err := editorapp.ParseEditorCLIArgs(args)
	if err != nil {
		return err
	}
	if opt {
		opts.Opt = true
	}
	if bootstrap {
		opts.Bootstrap = true
	}
	opts.ClipboardWriter = nil

	var initial *editor.Buffer
	if opts.Path == "" {
		initial = editor.NewBuffer("*scratch*", editorapp.DefaultScratchContent)
	}

	var app *editorapp.EditorApp
	if opts.Bootstrap {
		app, err = editorapp.NewEditorAppWithEnvOptions(scheme.GetEnvironment(), 100, 32, initial, opts)
	} else {
		app, err = editorapp.NewEditorAppWithOptions(100, 32, initial, opts)
		if err == nil && opts.Opt {
			scheme.SetCompilerOpt(app.Env(), true)
		}
	}
	if err != nil {
		return err
	}
	defer app.Close()
	if opts.Path != "" {
		if err := app.OpenInitialFile(opts.Path); err != nil {
			return err
		}
	}
	app.ApplyInitialPosition(opts)

	guiOpts := gui.Options{
		Title:                "Calculator Emacs",
		Width:                1280,
		Height:               800,
		FontPath:             opts.FontPath,
		CJKFontPath:          opts.CJKFontPath,
		FontSize:             opts.FontSize,
		MacNoSwapCmdOpt:      opts.MacNoSwapCmdOpt,
		InvertScroll:         opts.InvertScroll,
		CursorTrailMs:        opts.CursorTrailMs,
		CursorTrailThreshold: opts.CursorTrailThreshold,
		OnOpenFile:           app.OpenFile,
		OnClipboardReady: func(fn func(string)) {
			app.SetClipboardHandler(fn)
		},
	}
	return gui.Run(app.Session(), guiOpts)
}
