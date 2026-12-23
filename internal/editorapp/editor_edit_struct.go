package editorapp

import (
	"fmt"
	"sync"

	"calculator/editor"
	"calculator/internal/scheme"
)

var (
	rectKillMu    sync.Mutex
	rectKillStore = make(map[*EditorApp][]string)

	foldStateMu    sync.Mutex
	foldStateStore = make(map[*editor.Buffer]*editor.FoldState)
)

func setLastRectKill(a *EditorApp, rect []string) {
	rectKillMu.Lock()
	defer rectKillMu.Unlock()
	copied := make([]string, len(rect))
	copy(copied, rect)
	rectKillStore[a] = copied
}

func getLastRectKill(a *EditorApp) []string {
	rectKillMu.Lock()
	defer rectKillMu.Unlock()
	src := rectKillStore[a]
	if len(src) == 0 {
		return nil
	}
	copied := make([]string, len(src))
	copy(copied, src)
	return copied
}

func getFoldState(buf *editor.Buffer) *editor.FoldState {
	if buf == nil {
		return nil
	}
	foldStateMu.Lock()
	defer foldStateMu.Unlock()
	fs := foldStateStore[buf]
	if fs == nil {
		fs = editor.NewFoldState()
		foldStateStore[buf] = fs
	}
	return fs
}

func countHiddenFoldLines(buf *editor.Buffer, fs *editor.FoldState) int {
	if buf == nil || fs == nil || fs.CollapsedCount() == 0 {
		return 0
	}
	n := buf.LineCount()
	hidden := 0
	for i := 0; i < n; i++ {
		if fs.IsLineHidden(i) {
			hidden++
		}
	}
	return hidden
}

func (a *EditorApp) registerEditStructPrimitives() {
	env := a.env

	// Rectangle column editing primitives.
	scheme.Primitive(env, "rectangle-kill!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		startLine, endLine, colA, colB, ok := editor.RectangleBounds(buf)
		if !ok {
			return scheme.Integer(0), nil
		}
		deleted := editor.DeleteRectangle(buf, startLine, endLine, colA, colB)
		setLastRectKill(a, deleted)
		buf.ClearMark()
		a.session.SetMessage(fmt.Sprintf("Killed rectangle (%d lines)", len(deleted)))
		return scheme.Integer(len(deleted)), nil
	})

	scheme.Primitive(env, "rectangle-delete!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		startLine, endLine, colA, colB, ok := editor.RectangleBounds(buf)
		if !ok {
			return scheme.Integer(0), nil
		}
		deleted := editor.DeleteRectangle(buf, startLine, endLine, colA, colB)
		buf.ClearMark()
		a.session.SetMessage(fmt.Sprintf("Deleted rectangle (%d lines)", len(deleted)))
		return scheme.Integer(len(deleted)), nil
	})

	scheme.Primitive(env, "rectangle-yank!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		rect := getLastRectKill(a)
		if buf == nil || len(rect) == 0 {
			a.session.SetMessage("No killed rectangle")
			return scheme.Integer(0), nil
		}
		n := editor.YankRectangle(buf, rect)
		a.session.SetMessage(fmt.Sprintf("Yanked rectangle (%d lines)", n))
		return scheme.Integer(n), nil
	})

	scheme.Primitive(env, "rectangle-string!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		text, err := expectString("rectangle-string!", args[0])
		if err != nil {
			return nil, err
		}
		buf := a.session.ActiveBuffer()
		startLine, endLine, colA, colB, ok := editor.RectangleBounds(buf)
		if !ok {
			return scheme.Integer(0), nil
		}
		editor.StringRectangle(buf, startLine, endLine, colA, colB, text)
		buf.ClearMark()
		count := endLine - startLine + 1
		a.session.SetMessage(fmt.Sprintf("Replaced rectangle on %d lines", count))
		return scheme.Integer(count), nil
	})

	scheme.Primitive(env, "rectangle-open!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		startLine, endLine, colA, colB, ok := editor.RectangleBounds(buf)
		if !ok {
			return scheme.Integer(0), nil
		}
		editor.OpenRectangle(buf, startLine, endLine, colA, colB)
		buf.ClearMark()
		count := endLine - startLine + 1
		a.session.SetMessage(fmt.Sprintf("Opened rectangle on %d lines", count))
		return scheme.Integer(count), nil
	})

	// Code folding primitives.
	scheme.Primitive(env, "fold-toggle!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return scheme.Boolean(false), nil
		}
		mode := a.detectBufferMode(buf)
		ranges := editor.DetectFoldRanges(buf, mode)
		fs := getFoldState(buf)
		line, _ := buf.OffsetToLineCol(buf.Point())
		toggled, collapsed := fs.ToggleAt(line, ranges)
		if !toggled {
			a.session.SetMessage("No foldable block at point")
			return scheme.Boolean(false), nil
		}
		if collapsed {
			if hidden, ok := fs.FoldSummaryAt(line); ok {
				a.session.SetMessage(fmt.Sprintf("Folded ... (%d lines)", hidden))
			} else {
				a.session.SetMessage("Folded")
			}
		} else {
			a.session.SetMessage("Unfolded")
		}
		return scheme.Truth(toggled), nil
	})

	scheme.Primitive(env, "fold-collapse-all!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return scheme.Integer(0), nil
		}
		mode := a.detectBufferMode(buf)
		ranges := editor.DetectFoldRanges(buf, mode)
		fs := getFoldState(buf)
		fs.CollapseAll(ranges)
		count := fs.CollapsedCount()
		a.session.SetMessage(fmt.Sprintf("Collapsed %d blocks", count))
		return scheme.Integer(count), nil
	})

	scheme.Primitive(env, "fold-expand-all!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return scheme.Integer(0), nil
		}
		fs := getFoldState(buf)
		fs.ExpandAll()
		a.session.SetMessage("Expanded all folds")
		return scheme.Integer(0), nil
	})

	scheme.Primitive(env, "fold-status", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return scheme.MakeList(scheme.Integer(0), scheme.Integer(0)), nil
		}
		fs := getFoldState(buf)
		return scheme.MakeList(scheme.Integer(fs.CollapsedCount()), scheme.Integer(countHiddenFoldLines(buf, fs))), nil
	})
}
