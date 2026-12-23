package main

import "calculator/editor"

func (a *EditorApp) registerCommentPrimitives() {
	env := a.env

	toggle := func(selection bool) (Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return integer(0), nil
		}
		mode := a.detectBufferMode(buf)
		syntax, ok := editor.CommentSyntaxForMode(mode)
		if !ok {
			return integer(0), nil
		}
		w := a.session.ActiveWindow()
		if w != nil {
			buf.SetPoint(w.Point)
		}
		var n int
		if selection {
			n = editor.ToggleCommentSelectionOrLine(buf, syntax)
		} else {
			n = editor.ToggleCommentCurrentLine(buf, syntax)
		}
		if n > 0 {
			if w != nil {
				w.Point = buf.Point()
			}
			a.lspSyncBufferNow(buf)
		}
		return integer(n), nil
	}

	primitive(env, "editor-comment-dwim!", 0, func(_ []Expr) (Expr, error) {
		return toggle(true)
	})
	primitive(env, "editor-comment-line!", 0, func(_ []Expr) (Expr, error) {
		return toggle(false)
	})
}
