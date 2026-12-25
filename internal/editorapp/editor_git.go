package editorapp

import (
	"fmt"
	"path/filepath"
	"strings"

	"calculator/editor"
	"calculator/internal/scheme"
)

func formatGitStatusBuffer(info *editor.GitStatusInfo, expanded map[string]bool) (string, []scheme.Expr) {
	var sb strings.Builder
	var lineMap []scheme.Expr
	lineNo := 0

	addLine := func(s string) {
		sb.WriteString(s)
		sb.WriteByte('\n')
		lineNo++
	}

	headDisp := info.Branch
	if headDisp == "" || headDisp == "(detached)" {
		headDisp = "HEAD (detached)"
	}
	if info.HeadLine != "" {
		addLine(fmt.Sprintf("Head:     %s  %s", headDisp, info.HeadLine))
	} else {
		addLine(fmt.Sprintf("Head:     %s", headDisp))
	}
	if info.Upstream != "" {
		ab := ""
		if info.Ahead > 0 || info.Behind > 0 {
			ab = fmt.Sprintf(" (+%d/-%d)", info.Ahead, info.Behind)
		}
		addLine(fmt.Sprintf("Upstream: %s%s", info.Upstream, ab))
	}
	addLine(fmt.Sprintf("Repo:     %s", info.RepoRoot))
	addLine("")

	emitFileSection := func(title string, entries []editor.GitFileEntry) {
		if len(entries) == 0 {
			return
		}
		addLine(fmt.Sprintf("%s (%d)", title, len(entries)))
		for _, e := range entries {
			displayPath := e.Path
			if e.OrigPath != "" {
				displayPath = e.OrigPath + " -> " + e.Path
			}
			lineMap = append(lineMap, scheme.Cons(
				scheme.Integer(lineNo),
				scheme.MakeList(scheme.NewSymbol("file"), scheme.NewString(e.Section), scheme.NewString(e.Path)),
			))
			addLine(fmt.Sprintf("  %-10s %s", e.Status, displayPath))

			key := e.Section + "\x00" + e.Path
			if expanded[key] && e.Section != "untracked" {
				if diffText, err := editor.GitDiff(info.RepoRoot, e.Path, e.Section == "staged"); err == nil && diffText != "" {
					for _, dline := range strings.Split(strings.TrimRight(diffText, "\n"), "\n") {
						addLine("  " + dline)
					}
				}
			}
		}
		addLine("")
	}

	emitFileSection("Untracked files", info.Untracked)
	emitFileSection("Unstaged changes", info.Unstaged)
	emitFileSection("Staged changes", info.Staged)

	if len(info.Untracked) == 0 && len(info.Unstaged) == 0 && len(info.Staged) == 0 {
		addLine("Working tree clean")
		addLine("")
	}

	if len(info.Recent) > 0 {
		addLine("Recent commits")
		for _, c := range info.Recent {
			lineMap = append(lineMap, scheme.Cons(
				scheme.Integer(lineNo),
				scheme.MakeList(scheme.NewSymbol("commit"), scheme.NewString("recent"), scheme.NewString(c.Hash)),
			))
			addLine(fmt.Sprintf("  %s %s", c.Hash, c.Summary))
		}
	}

	return sb.String(), lineMap
}

func (a *EditorApp) registerGitPrimitives() {
	env := a.env
	varPrim := func(name string, f func([]scheme.Expr) (scheme.Expr, error)) {
		env.Define(name, scheme.NewAction(name, f))
	}

	okSym := scheme.NewSymbol("ok")
	gitErrExpr := func(err error) scheme.Expr {
		return scheme.MakeList(scheme.NewSymbol("error"), scheme.NewString(err.Error()))
	}

	varPrim("editor-git-status", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 1 || len(args) > 2 {
			return nil, fmt.Errorf("editor-git-status expects 1 or 2 arguments")
		}
		dir, err := expectString("editor-git-status", args[0])
		if err != nil {
			return nil, err
		}
		expanded := make(map[string]bool)
		if len(args) == 2 {
			cur := args[1]
			for cur != nil && !isNull(cur) {
				pair, ok := cur.(*scheme.Pair)
				if !ok {
					break
				}
				if entry, ok := pair.Car().(*scheme.Pair); ok {
					sec, err1 := expectString("editor-git-status", entry.Car())
					pth, err2 := expectString("editor-git-status", entry.Cdr())
					if err1 == nil && err2 == nil {
						expanded[sec+"\x00"+pth] = true
					}
				}
				cur = pair.Cdr()
			}
		}
		info, err := editor.GitStatus(dir)
		if err != nil {
			return gitErrExpr(err), nil
		}
		text, lineMap := formatGitStatusBuffer(info, expanded)
		bufName := fmt.Sprintf("*magit: %s*", filepath.Base(info.RepoRoot))
		return scheme.MakeList(
			okSym,
			scheme.NewString(info.RepoRoot),
			scheme.NewString(bufName),
			scheme.NewString(text),
			scheme.MakeList(lineMap...),
		), nil
	})

	scheme.Primitive(env, "editor-git-stage!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-stage! root", args[0])
		if err != nil {
			return nil, err
		}
		path, err := expectString("editor-git-stage! path", args[1])
		if err != nil {
			return nil, err
		}
		if path == "" {
			err = editor.GitStageAll(root)
		} else {
			err = editor.GitStageFile(root, path)
		}
		if err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym), nil
	})

	scheme.Primitive(env, "editor-git-unstage!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-unstage! root", args[0])
		if err != nil {
			return nil, err
		}
		path, err := expectString("editor-git-unstage! path", args[1])
		if err != nil {
			return nil, err
		}
		if path == "" {
			err = editor.GitUnstageAll(root)
		} else {
			err = editor.GitUnstageFile(root, path)
		}
		if err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym), nil
	})

	scheme.Primitive(env, "editor-git-discard!", 3, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-discard! root", args[0])
		if err != nil {
			return nil, err
		}
		path, err := expectString("editor-git-discard! path", args[1])
		if err != nil {
			return nil, err
		}
		if err := editor.GitDiscardFile(root, path, scheme.IsTrue(args[2])); err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym), nil
	})

	scheme.Primitive(env, "editor-git-commit!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-commit! root", args[0])
		if err != nil {
			return nil, err
		}
		msg, err := expectString("editor-git-commit! msg", args[1])
		if err != nil {
			return nil, err
		}
		out, err := editor.GitCommit(root, msg)
		if err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym, scheme.NewString(out)), nil
	})

	scheme.Primitive(env, "editor-git-amend!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-amend! root", args[0])
		if err != nil {
			return nil, err
		}
		msg, err := expectString("editor-git-amend! msg", args[1])
		if err != nil {
			return nil, err
		}
		out, err := editor.GitCommitAmend(root, msg)
		if err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym, scheme.NewString(out)), nil
	})

	scheme.Primitive(env, "editor-git-diff", 3, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-diff root", args[0])
		if err != nil {
			return nil, err
		}
		path, err := expectString("editor-git-diff path", args[1])
		if err != nil {
			return nil, err
		}
		out, err := editor.GitDiff(root, path, scheme.IsTrue(args[2]))
		if err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym, scheme.NewString(out)), nil
	})

	scheme.Primitive(env, "editor-git-show", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-show root", args[0])
		if err != nil {
			return nil, err
		}
		hash, err := expectString("editor-git-show hash", args[1])
		if err != nil {
			return nil, err
		}
		out, err := editor.GitShow(root, hash)
		if err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym, scheme.NewString(out)), nil
	})

	scheme.Primitive(env, "editor-git-log", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-log root", args[0])
		if err != nil {
			return nil, err
		}
		limit, err := expectInt("editor-git-log limit", args[1])
		if err != nil {
			return nil, err
		}
		out, err := editor.GitLog(root, limit)
		if err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym, scheme.NewString(out)), nil
	})

	scheme.Primitive(env, "editor-git-branches", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-branches", args[0])
		if err != nil {
			return nil, err
		}
		branches, err := editor.GitBranches(root)
		if err != nil {
			return scheme.MakeList(), nil
		}
		exprs := make([]scheme.Expr, len(branches))
		for i, b := range branches {
			exprs[i] = scheme.NewString(b)
		}
		return scheme.MakeList(exprs...), nil
	})

	scheme.Primitive(env, "editor-git-checkout!", 3, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-checkout! root", args[0])
		if err != nil {
			return nil, err
		}
		branch, err := expectString("editor-git-checkout! branch", args[1])
		if err != nil {
			return nil, err
		}
		out, err := editor.GitCheckout(root, branch, scheme.IsTrue(args[2]))
		if err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym, scheme.NewString(out)), nil
	})

	scheme.Primitive(env, "editor-git-pull!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-pull!", args[0])
		if err != nil {
			return nil, err
		}
		out, err := editor.GitPull(root)
		if err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym, scheme.NewString(out)), nil
	})

	scheme.Primitive(env, "editor-git-push!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		root, err := expectString("editor-git-push!", args[0])
		if err != nil {
			return nil, err
		}
		out, err := editor.GitPush(root)
		if err != nil {
			return gitErrExpr(err), nil
		}
		return scheme.MakeList(okSym, scheme.NewString(out)), nil
	})
}
