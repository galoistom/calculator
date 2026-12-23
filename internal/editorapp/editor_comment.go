package editorapp

import (
	"calculator/editor"
	"calculator/internal/scheme"
)

func (a *EditorApp) registerCommentPrimitives() {
	env := a.env

	toggle := func(selection bool) (scheme.Expr, error) {
		buf := a.session.ActiveBuffer()
		if buf == nil {
			return scheme.Integer(0), nil
		}
		mode := a.detectBufferMode(buf)
		syntax, ok := editor.CommentSyntaxForMode(mode)
		if !ok {
			return scheme.Integer(0), nil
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
		return scheme.Integer(n), nil
	}

	scheme.Primitive(env, "editor-comment-dwim!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return toggle(true)
	})
	scheme.Primitive(env, "editor-comment-line!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return toggle(false)
	})
}
