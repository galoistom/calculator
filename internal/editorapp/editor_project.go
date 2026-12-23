package editorapp

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"calculator/editor"
	"calculator/internal/scheme"
)

const (
	projectGrepBufName    = "*grep*"
	projectDefaultMaxFile = 10000
	projectDefaultMaxHits = 500
	projectMaxPreviewSize = 512 * 1024 // 512 KB
)

func (a *EditorApp) projectRoot() string {
	path := ""
	if buf := a.session.ActiveBuffer(); buf != nil && buf.Path() != "" {
		path = buf.Path()
	}
	if path == "" {
		path = a.resolveCommandDir("")
	}
	return editor.FindProjectRoot(path, editor.DefaultProjectMarkers)
}

func (a *EditorApp) openProjectGrepBuffer(root, query string, matches []editor.ProjectMatch) *editor.Buffer {
	var b strings.Builder
	fmt.Fprintf(&b, "-*- mode: compilation; default-directory: %q -*-\n", root)
	fmt.Fprintf(&b, "Project grep started: %q (%d match%s)\n\n", query, len(matches), pluralES(len(matches)))
	for _, m := range matches {
		fmt.Fprintf(&b, "%s:%d:%d: %s\n", m.AbsPath, m.Line, m.Col, m.Text)
	}
	if len(matches) == 0 {
		b.WriteString("No matches found.\n")
	}

	cur := a.session.ActiveBuffer()
	if cur == nil || cur.Name() != projectGrepBufName {
		if len(a.session.Windows()) == 1 {
			a.session.SplitWindowBelow()
			a.session.OtherWindow(1)
		} else {
			switched := false
			for _, w := range a.session.Windows() {
				if w.Buffer != nil && w.Buffer.Name() == projectGrepBufName {
					a.session.SetActiveWindow(w)
					switched = true
					break
				}
			}
			if !switched {
				a.session.OtherWindow(1)
			}
		}
	}

	if old := a.session.FindBuffer(projectGrepBufName); old != nil {
		a.cleanupBufferState(old)
		a.session.KillBuffer(projectGrepBufName)
	}

	compBuf := editor.NewBuffer(projectGrepBufName, b.String())
	compBuf.SetReadOnly(true)
	compBuf.SetPoint(0)
	a.session.AddBuffer(compBuf)
	a.setBufferSyntaxMode(compBuf, "compilation-mode")

	a.compileMu.Lock()
	a.compileDir = root
	a.compileBufName = projectGrepBufName
	a.compileMu.Unlock()

	_, _ = a.callSchemeFunc("editor-init-mode!", nil, a.stepBudget)
	return compBuf
}

func pluralES(n int) string {
	if n == 1 {
		return ""
	}
	return "es"
}

func readFilePreview(absPath string, maxLines int) (string, error) {
	if maxLines <= 0 {
		maxLines = 20
	}
	info, err := os.Stat(absPath)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return "", fmt.Errorf("is a directory: %s", absPath)
	}
	if info.Size() > projectMaxPreviewSize {
		f, err := os.Open(absPath)
		if err != nil {
			return "", err
		}
		defer f.Close()
		buf := make([]byte, 64*1024)
		n, _ := f.Read(buf)
		data := buf[:n]
		if bytes.IndexByte(data[:min(n, 1024)], 0) >= 0 {
			return "[binary file]", nil
		}
		return takeFirstLines(string(data), maxLines), nil
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return "", err
	}
	if bytes.IndexByte(data[:min(len(data), 1024)], 0) >= 0 {
		return "[binary file]", nil
	}
	return takeFirstLines(string(data), maxLines), nil
}

func takeFirstLines(s string, maxLines int) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if len(lines) > maxLines {
		lines = lines[:maxLines]
	}
	return strings.Join(lines, "\n")
}

func (a *EditorApp) registerProjectPrimitives() {
	env := a.env

	scheme.Primitive(env, "project-root", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.NewString(a.projectRoot()), nil
	})

	scheme.Primitive(env, "project-files", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		root := a.projectRoot()
		files, err := editor.ListProjectFiles(root, projectDefaultMaxFile)
		if err != nil {
			return nil, err
		}
		items := make([]scheme.Expr, len(files))
		for i, f := range files {
			items[i] = scheme.NewString(f)
		}
		return scheme.MakeList(items...), nil
	})

	scheme.Primitive(env, "project-grep!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		query, err := expectString("project-grep!", args[0])
		if err != nil {
			return nil, err
		}
		root := a.projectRoot()
		matches, err := editor.SearchProjectFiles(root, query, false, projectDefaultMaxHits)
		if err != nil {
			return nil, err
		}
		a.openProjectGrepBuffer(root, query, matches)
		return scheme.Integer(len(matches)), nil
	})

	scheme.Primitive(env, "project-open-file!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		relPath, err := expectString("project-open-file!", args[0])
		if err != nil {
			return nil, err
		}
		target := relPath
		if !filepath.IsAbs(target) {
			target = filepath.Join(a.projectRoot(), filepath.FromSlash(relPath))
		}
		buf, err := a.findOrOpenBuffer(target)
		if err != nil {
			return nil, err
		}
		return scheme.NewString(buf.Name()), nil
	})

	scheme.Primitive(env, "project-file-preview", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		relPath, err := expectString("project-file-preview", args[0])
		if err != nil {
			return nil, err
		}
		maxLines, err := expectInt("project-file-preview", args[1])
		if err != nil {
			return nil, err
		}
		target := relPath
		if !filepath.IsAbs(target) {
			target = filepath.Join(a.projectRoot(), filepath.FromSlash(relPath))
		}
		preview, err := readFilePreview(target, maxLines)
		if err != nil {
			return scheme.NewString(""), nil
		}
		return scheme.NewString(preview), nil
	})
}
