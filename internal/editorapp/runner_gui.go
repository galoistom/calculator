//go:build gui && (!js || !wasm)

package editorapp

import (
	"os"
	"path/filepath"
	"strings"

	"calculator/editor"
	"calculator/gui"
)

// HasGUI reports whether this binary includes the SDL3 GUI frontend.
const HasGUI = true

// augmentGUILaunchPath appends common package-manager and user bin dirs so
// Finder-launched apps can still find gopls, git, rsvg-convert, etc.
func augmentGUILaunchPath() {
	home, _ := os.UserHomeDir()
	extra := []string{"/opt/homebrew/bin", "/usr/local/bin"}
	if home != "" {
		extra = append(extra, filepath.Join(home, ".local", "bin"))
	}
	path := os.Getenv("PATH")
	seen := map[string]bool{}
	for _, p := range filepath.SplitList(path) {
		seen[p] = true
	}
	var add []string
	for _, dir := range extra {
		if dir == "" || seen[dir] {
			continue
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		seen[dir] = true
		add = append(add, dir)
	}
	if len(add) == 0 {
		return
	}
	separator := string(os.PathListSeparator)
	if path == "" {
		_ = os.Setenv("PATH", strings.Join(add, separator))
		return
	}
	_ = os.Setenv("PATH", path+separator+strings.Join(add, separator))
}

// RunGUI launches the SDL3 desktop GUI editor with opts.
func RunGUI(opts EditorOptions) error {
	augmentGUILaunchPath()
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
		Title:                "ParenPoint",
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
