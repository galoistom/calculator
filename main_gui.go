//go:build gui && (!js || !wasm)

package main

import (
	"fmt"
	"os"
	"path/filepath"

	"calculator/editor"
	"calculator/gui"
)

func runEditorGUI(args []string, opt, bootstrap bool) error {
	opts, err := parseEditorCLIArgs(args)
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
		initial = editor.NewBuffer("*scratch*", DefaultScratchContent)
	}

	var app *EditorApp
	if opts.Bootstrap {
		app, err = NewEditorAppWithEnvOptions(environment, 100, 32, initial, opts)
	} else {
		app, err = NewEditorAppWithOptions(100, 32, initial, opts)
		if err == nil && opts.Opt {
			if std := findCompilerEnv(app.Env()); std != nil && std.compiler != nil {
				std.compiler.opt = true
			}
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
		OnOpenFile: func(path string) error {
			path = editor.ExpandUserPath(path)
			buf, openErr := editor.LoadFile(path)
			if openErr != nil {
				if os.IsNotExist(openErr) {
					name := filepath.Base(path)
					if name == "" || name == "." || name == string(filepath.Separator) {
						name = path
					}
					buf = editor.NewBuffer(name, "")
					buf.SetPath(path)
				} else {
					return openErr
				}
			}
			app.session.AddBuffer(buf)
			if buf.Path() != "" {
				app.fileStamps[buf] = editor.StatFileStamp(buf.Path())
			}
			_, err := app.callSchemeFunc("editor-init-mode!", nil, app.stepBudget)
			if err != nil {
				return fmt.Errorf("init mode for %s: %w", path, err)
			}
			app.lspNotifyOpen(buf)
			return nil
		},
		OnClipboardReady: func(fn func(string)) {
			app.SetClipboardHandler(fn)
		},
	}
	return gui.Run(app.Session(), guiOpts)
}
