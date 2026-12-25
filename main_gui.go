//go:build gui && (!js || !wasm)

package main

import (
	"runtime"

	"calculator/editor"
	"calculator/gui"
	"calculator/internal/editorapp"
	"calculator/internal/scheme"
)

func init() {
	// Lock the main goroutine onto OS thread M0 before any initialization or
	// Scheme/LSP goroutines can migrate it; macOS Cocoa/SDL3 requires video
	// initialization and event polling on M0.
	runtime.LockOSThread()
}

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
