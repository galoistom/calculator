package editorapp

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"calculator/editor"
	"calculator/internal/scheme"
)

const (
	diredPreviewMaxBytes   = 64 << 10
	diredPreviewMaxLines   = 400
	diredPreviewMaxEntries = 250
)

func (a *EditorApp) registerDiredPreviewPrimitives() {
	env := a.env
	scheme.Primitive(env, "editor-dired-preview!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		rawPath, err := expectString("editor-dired-preview!", args[0])
		if err != nil {
			return nil, err
		}
		kind := a.openDiredPreviewFloat(rawPath)
		return scheme.NewSymbol(kind), nil
	})
}

func (a *EditorApp) diredPreviewRectSize() (int, int) {
	screenW, screenH := a.session.Screen().Size()
	if screenW <= 0 || screenH <= 0 {
		screenW = a.session.Frame().Width
		screenH = a.session.Frame().Height
	}
	availH := screenH
	if screenH > 1 {
		availH = screenH - 1
	}
	w := (screenW * 78) / 100
	if screenW >= 56 && w < 48 {
		w = 48
	}
	if screenW >= 12 && w > screenW-4 {
		w = screenW - 4
	}
	if w < 1 {
		w = screenW
	}
	h := (availH * 75) / 100
	if availH >= 16 && h < 12 {
		h = 12
	}
	if availH >= 6 && h > availH-2 {
		h = availH - 2
	}
	if h < 1 {
		h = availH
	}
	return w, h
}

func humanByteSize(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	val := float64(n) / 1024.0
	for i, u := range units {
		if val < 1024.0 || i == len(units)-1 {
			return fmt.Sprintf("%.1f %s", val, u)
		}
		val /= 1024.0
	}
	return fmt.Sprintf("%d B", n)
}

func looksBinaryPreview(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return true
	}
	ctrl := 0
	for _, b := range raw {
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			ctrl++
		}
	}
	return ctrl*20 > len(raw) // >5% control bytes
}

func trimTrailingPartialUTF8(b []byte) []byte {
	n := len(b)
	for i := 1; i <= 3 && i <= n; i++ {
		if utf8.RuneStart(b[n-i]) {
			if !utf8.FullRune(b[n-i:]) {
				return b[:n-i]
			}
			break
		}
	}
	return b
}

func (a *EditorApp) openDiredPreviewFloat(rawPath string) string {
	path := editor.ExpandUserPath(rawPath)
	base := filepath.Base(path)
	if base == "" || base == "." || base == string(filepath.Separator) {
		base = path
	}
	w, h := a.diredPreviewRectSize()
	theme := editor.DraculaTheme

	info, err := os.Stat(path)
	if err != nil {
		msg := fmt.Sprintf("Cannot preview %s: %v", base, err)
		a.session.CloseVideo()
		a.session.SetFloat(&editor.FloatWindow{
			Title:     base,
			Lines:     []string{msg},
			LineSpans: [][]editor.Span{{{Start: 0, End: len(msg), FG: theme.Red}}},
			Anchor:    editor.FloatAnchorCenter,
			Border:    true,
			Width:     w,
			Height:    h,
			PadX:      1,
		})
		return "error"
	}

	if info.IsDir() {
		a.session.CloseVideo()
		entries, listErr := editor.ListDir(path)
		if listErr != nil {
			msg := fmt.Sprintf("Cannot read directory %s: %v", base, listErr)
			a.session.SetFloat(&editor.FloatWindow{
				Title:     base + "/",
				Lines:     []string{msg},
				LineSpans: [][]editor.Span{{{Start: 0, End: len(msg), FG: theme.Red}}},
				Anchor:    editor.FloatAnchorCenter,
				Border:    true,
				Width:     w,
				Height:    h,
				PadX:      1,
			})
			return "error"
		}
		var lines []string
		var spans [][]editor.Span
		if len(entries) == 0 {
			msg := "(empty directory)"
			lines = []string{msg}
			spans = [][]editor.Span{{{Start: 0, End: len(msg), FG: theme.Comment, Attr: editor.AttrItalic}}}
		} else {
			limit := len(entries)
			if limit > diredPreviewMaxEntries {
				limit = diredPreviewMaxEntries
			}
			for i := 0; i < limit; i++ {
				e := entries[i]
				lines = append(lines, e.Name)
				if e.IsDir {
					spans = append(spans, []editor.Span{{Start: 0, End: len(e.Name), FG: theme.Cyan, Attr: editor.AttrBold}})
				} else {
					spans = append(spans, nil)
				}
			}
			if len(entries) > limit {
				more := fmt.Sprintf("... (%d more entries)", len(entries)-limit)
				lines = append(lines, more)
				spans = append(spans, []editor.Span{{Start: 0, End: len(more), FG: theme.Comment, Attr: editor.AttrItalic}})
			}
		}
		a.session.SetFloat(&editor.FloatWindow{
			Title:     fmt.Sprintf("%s/ (%d)", base, len(entries)),
			Lines:     lines,
			LineSpans: spans,
			Anchor:    editor.FloatAnchorCenter,
			Border:    true,
			Width:     w,
			Height:    h,
			PadX:      1,
		})
		return "dir"
	}

	if editor.IsImageFile(path) {
		a.session.CloseVideo()
		a.session.SetFloat(&editor.FloatWindow{
			Title:     fmt.Sprintf("%s  [%s]", base, humanByteSize(info.Size())),
			Lines:     []string{},
			ImagePath: path,
			Anchor:    editor.FloatAnchorCenter,
			Border:    true,
			Width:     w,
			Height:    h,
			PadX:      1,
		})
		return "image"
	}

	if editor.IsVideoFile(path) {
		a.session.SetFloat(&editor.FloatWindow{
			Title:     fmt.Sprintf("%s  [%s]", base, humanByteSize(info.Size())),
			Lines:     []string{},
			VideoPath: path,
			Anchor:    editor.FloatAnchorCenter,
			Border:    true,
			Width:     w,
			Height:    h,
			PadX:      1,
		})
		_ = a.session.OpenVideo(path)
		return "video"
	}

	a.session.CloseVideo()
	f, openErr := os.Open(path)
	if openErr != nil {
		msg := fmt.Sprintf("Cannot open %s: %v", base, openErr)
		a.session.SetFloat(&editor.FloatWindow{
			Title:     base,
			Lines:     []string{msg},
			LineSpans: [][]editor.Span{{{Start: 0, End: len(msg), FG: theme.Red}}},
			Anchor:    editor.FloatAnchorCenter,
			Border:    true,
			Width:     w,
			Height:    h,
			PadX:      1,
		})
		return "error"
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, diredPreviewMaxBytes+1))
	_ = f.Close()
	if readErr != nil {
		msg := fmt.Sprintf("Cannot read %s: %v", base, readErr)
		a.session.SetFloat(&editor.FloatWindow{
			Title:     base,
			Lines:     []string{msg},
			LineSpans: [][]editor.Span{{{Start: 0, End: len(msg), FG: theme.Red}}},
			Anchor:    editor.FloatAnchorCenter,
			Border:    true,
			Width:     w,
			Height:    h,
			PadX:      1,
		})
		return "error"
	}

	byteTruncated := len(raw) > diredPreviewMaxBytes
	if byteTruncated {
		raw = trimTrailingPartialUTF8(raw[:diredPreviewMaxBytes])
	}

	if looksBinaryPreview(raw) {
		hdr := fmt.Sprintf("[Binary file: %s]", base)
		sz := fmt.Sprintf("Size: %s (%d bytes)", humanByteSize(info.Size()), info.Size())
		mod := fmt.Sprintf("Modified: %s", info.ModTime().Format("2006-01-02 15:04:05"))
		perm := fmt.Sprintf("Mode: %s", info.Mode().String())
		a.session.SetFloat(&editor.FloatWindow{
			Title: base,
			Lines: []string{hdr, "", sz, mod, perm},
			LineSpans: [][]editor.Span{
				{{Start: 0, End: len(hdr), FG: theme.Yellow, Attr: editor.AttrBold}},
				nil,
				{{Start: 0, End: 5, FG: theme.Cyan}},
				{{Start: 0, End: 9, FG: theme.Cyan}},
				{{Start: 0, End: 5, FG: theme.Cyan}},
			},
			Anchor: editor.FloatAnchorCenter,
			Border: true,
			Width:  w,
			Height: h,
			PadX:   1,
		})
		return "binary"
	}

	text := editor.NormalizeClipboardText(string(raw))
	rawLines := strings.Split(text, "\n")
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" && !byteTruncated {
		rawLines = rawLines[:len(rawLines)-1]
	}
	lineTruncated := false
	if len(rawLines) > diredPreviewMaxLines {
		rawLines = rawLines[:diredPreviewMaxLines]
		lineTruncated = true
	}

	for i, ln := range rawLines {
		if strings.ContainsRune(ln, '\t') {
			rawLines[i] = strings.ReplaceAll(ln, "\t", "    ")
		}
	}

	var spans [][]editor.Span
	if len(rawLines) == 0 {
		msg := "(empty file)"
		rawLines = []string{msg}
		spans = [][]editor.Span{{{Start: 0, End: len(msg), FG: theme.Comment, Attr: editor.AttrItalic}}}
	} else {
		tmpBuf := editor.NewBuffer(base, strings.Join(rawLines, "\n"))
		tmpBuf.SetPath(path)
		mode := resolveSyntaxMode(tmpBuf, a.detectBufferMode(tmpBuf))
		var hl *editor.SyntaxHighlighter
		if mode != "" && mode != "text-mode" {
			hl = editor.NewSyntaxHighlighter(mode, a.styles)
		}
		spans = make([][]editor.Span, len(rawLines))
		if hl != nil {
			for i, ln := range rawLines {
				spans[i] = hl.HighlightLine(tmpBuf, i, ln)
			}
		}
		if byteTruncated || lineTruncated {
			note := fmt.Sprintf("... (preview truncated, total %s)", humanByteSize(info.Size()))
			rawLines = append(rawLines, note)
			spans = append(spans, []editor.Span{{Start: 0, End: len(note), FG: theme.Comment, Attr: editor.AttrItalic}})
		}
	}

	a.session.SetFloat(&editor.FloatWindow{
		Title:     fmt.Sprintf("%s  [%s]", base, humanByteSize(info.Size())),
		Lines:     rawLines,
		LineSpans: spans,
		Anchor:    editor.FloatAnchorCenter,
		Border:    true,
		Width:     w,
		Height:    h,
		PadX:      1,
	})
	return "text"
}
