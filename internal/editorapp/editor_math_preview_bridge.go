package editorapp

import (
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"

	"calculator/editor"
	"calculator/internal/scheme"
)

func mathSpanToExpr(sp MathSpan) scheme.Expr {
	return scheme.MakeList(
		scheme.Cons(scheme.NewSymbol("start"), scheme.Integer(sp.Start)),
		scheme.Cons(scheme.NewSymbol("end"), scheme.Integer(sp.End)),
		scheme.Cons(scheme.NewSymbol("formula"), scheme.NewString(sp.Formula)),
		scheme.Cons(scheme.NewSymbol("raw"), scheme.NewString(sp.Raw)),
		scheme.Cons(scheme.NewSymbol("inline"), scheme.Truth(sp.Inline)),
		scheme.Cons(scheme.NewSymbol("centered"), scheme.Truth(sp.Centered)),
		scheme.Cons(scheme.NewSymbol("kind"), scheme.NewSymbol(string(sp.Kind))),
	)
}

func mathOverlayToExpr(ov editor.MathOverlay) scheme.Expr {
	return scheme.MakeList(
		scheme.Cons(scheme.NewSymbol("id"), scheme.NewString(ov.ID)),
		scheme.Cons(scheme.NewSymbol("start"), scheme.Integer(ov.Start)),
		scheme.Cons(scheme.NewSymbol("end"), scheme.Integer(ov.End)),
		scheme.Cons(scheme.NewSymbol("path"), scheme.NewString(ov.Path)),
		scheme.Cons(scheme.NewSymbol("img-w"), scheme.Integer(ov.ImgW)),
		scheme.Cons(scheme.NewSymbol("img-h"), scheme.Integer(ov.ImgH)),
		scheme.Cons(scheme.NewSymbol("inline"), scheme.Truth(ov.Inline)),
		scheme.Cons(scheme.NewSymbol("centered"), scheme.Truth(ov.Centered)),
		scheme.Cons(scheme.NewSymbol("formula"), scheme.NewString(ov.Formula)),
		scheme.Cons(scheme.NewSymbol("dirty"), scheme.Truth(ov.Dirty)),
		scheme.Cons(scheme.NewSymbol("revealed"), scheme.Truth(ov.Revealed)),
		scheme.Cons(scheme.NewSymbol("offset-y"), scheme.Integer(ov.OffsetY)),
		scheme.Cons(scheme.NewSymbol("baseline"), floatToScheme(ov.Baseline)),
	)
}

func applyMathOverlayAlist(name string, ov *editor.MathOverlay, alist scheme.Expr) error {
	cur := alist
	for cur != nil && !isNull(cur) {
		p, ok := cur.(*scheme.Pair)
		if !ok {
			return fmt.Errorf("%s: overlay spec must be a proper alist", name)
		}
		entry, ok := p.Car().(*scheme.Pair)
		if !ok {
			return fmt.Errorf("%s: overlay entry must be a pair", name)
		}
		var key string
		switch k := entry.Car().(type) {
		case scheme.Symbol:
			key = k.Name()
		case *scheme.String:
			key = k.Print()
		default:
			return fmt.Errorf("%s: overlay key must be a symbol or string", name)
		}
		val := entry.Cdr()
		switch key {
		case "id":
			s, err := expectString(name+" id", val)
			if err != nil {
				return err
			}
			ov.ID = s
		case "start":
			n, err := expectInt(name+" start", val)
			if err != nil {
				return err
			}
			ov.Start = n
		case "end":
			n, err := expectInt(name+" end", val)
			if err != nil {
				return err
			}
			ov.End = n
		case "path":
			s, err := expectString(name+" path", val)
			if err != nil {
				return err
			}
			if s != "" {
				s = editor.ExpandUserPath(s)
			}
			ov.Path = s
		case "img-w":
			n, err := expectInt(name+" img-w", val)
			if err != nil {
				return err
			}
			ov.ImgW = n
		case "img-h":
			n, err := expectInt(name+" img-h", val)
			if err != nil {
				return err
			}
			ov.ImgH = n
		case "inline":
			ov.Inline = scheme.IsTrue(val)
		case "centered":
			ov.Centered = scheme.IsTrue(val)
		case "formula":
			s, err := expectString(name+" formula", val)
			if err != nil {
				return err
			}
			ov.Formula = s
		case "dirty":
			ov.Dirty = scheme.IsTrue(val)
		case "revealed":
			ov.Revealed = scheme.IsTrue(val)
		case "offset-y":
			n, err := expectInt(name+" offset-y", val)
			if err != nil {
				return err
			}
			ov.OffsetY = n
		case "baseline":
			f, err := expectFloat(name+" baseline", val)
			if err != nil {
				return err
			}
			ov.Baseline = f
		default:
			return fmt.Errorf("%s: unknown overlay option %q", name, key)
		}
		cur = p.Cdr()
	}
	return nil
}

func parseMathOverlayArgs(name string, args []scheme.Expr) (editor.MathOverlay, error) {
	if len(args) == 1 {
		var ov editor.MathOverlay
		if err := applyMathOverlayAlist(name, &ov, args[0]); err != nil {
			return editor.MathOverlay{}, err
		}
		return ov, nil
	}
	if len(args) < 9 || len(args) > 10 {
		return editor.MathOverlay{}, fmt.Errorf("%s expects 1 alist or 9-10 positional arguments", name)
	}
	id, err := expectString(name+" id", args[0])
	if err != nil {
		return editor.MathOverlay{}, err
	}
	start, err := expectInt(name+" start", args[1])
	if err != nil {
		return editor.MathOverlay{}, err
	}
	end, err := expectInt(name+" end", args[2])
	if err != nil {
		return editor.MathOverlay{}, err
	}
	path, err := expectString(name+" path", args[3])
	if err != nil {
		return editor.MathOverlay{}, err
	}
	if path != "" {
		path = editor.ExpandUserPath(path)
	}
	imgW, err := expectInt(name+" img-w", args[4])
	if err != nil {
		return editor.MathOverlay{}, err
	}
	imgH, err := expectInt(name+" img-h", args[5])
	if err != nil {
		return editor.MathOverlay{}, err
	}
	inline := scheme.IsTrue(args[6])
	centered := scheme.IsTrue(args[7])
	formula, err := expectString(name+" formula", args[8])
	if err != nil {
		return editor.MathOverlay{}, err
	}
	ov := editor.MathOverlay{
		ID:       id,
		Start:    start,
		End:      end,
		Path:     path,
		ImgW:     imgW,
		ImgH:     imgH,
		Inline:   inline,
		Centered: centered,
		Formula:  formula,
	}
	if len(args) == 10 && !isNull(args[9]) && args[9] != scheme.Boolean(false) {
		if err := applyMathOverlayAlist(name, &ov, args[9]); err != nil {
			return editor.MathOverlay{}, err
		}
	}
	return ov, nil
}

func (a *EditorApp) registerMathPreviewPrimitives() {
	env := a.env
	varPrim := func(name string, f func([]scheme.Expr) (scheme.Expr, error)) {
		env.Define(name, scheme.NewAction(name, f))
	}

	varPrim("editor-svg-rasterize-bytes", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 4 || len(args) > 5 {
			return nil, fmt.Errorf("editor-svg-rasterize-bytes expects 4 or 5 arguments")
		}
		svgStr, err := expectString("editor-svg-rasterize-bytes svg", args[0])
		if err != nil {
			return nil, err
		}
		outPNG, err := expectString("editor-svg-rasterize-bytes out-png", args[1])
		if err != nil {
			return nil, err
		}
		targetW, err := expectInt("editor-svg-rasterize-bytes target-w", args[2])
		if err != nil {
			return nil, err
		}
		targetH, err := expectInt("editor-svg-rasterize-bytes target-h", args[3])
		if err != nil {
			return nil, err
		}
		fgHex := ""
		if len(args) == 5 && args[4] != scheme.Boolean(false) {
			fgHex, err = expectString("editor-svg-rasterize-bytes fg-hex", args[4])
			if err != nil {
				return nil, err
			}
		}
		resolvedOut := editor.ExpandUserPath(outPNG)
		w, h, rErr := editor.RasterizeSVGBytes([]byte(svgStr), resolvedOut, targetW, targetH, fgHex)
		if rErr != nil || w <= 0 || h <= 0 {
			return scheme.Boolean(false), nil
		}
		return scheme.MakeList(scheme.Integer(w), scheme.Integer(h)), nil
	})

	scheme.Primitive(env, "editor-svg-dimensions-bytes", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		svgStr, err := expectString("editor-svg-dimensions-bytes", args[0])
		if err != nil {
			return nil, err
		}
		if svgStr == "" {
			return scheme.Boolean(false), nil
		}
		cfg, decErr := editor.DecodeSVGConfigBytes([]byte(svgStr))
		if decErr != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			return scheme.Boolean(false), nil
		}
		return scheme.MakeList(scheme.Integer(cfg.Width), scheme.Integer(cfg.Height)), nil
	})

	scheme.Primitive(env, "editor-sha256", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		s, err := expectString("editor-sha256", args[0])
		if err != nil {
			return nil, err
		}
		return scheme.NewString(sha256Hex(s)), nil
	})

	scheme.Primitive(env, "editor-cache-dir", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.NewString(editorCacheBaseDir()), nil
	})

	scheme.Primitive(env, "editor-mkdir-p", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		dir, err := expectString("editor-mkdir-p", args[0])
		if err != nil {
			return nil, err
		}
		if dir == "" {
			return scheme.Boolean(false), nil
		}
		resolved := editor.ExpandUserPath(dir)
		if mkErr := os.MkdirAll(resolved, 0o755); mkErr != nil {
			return scheme.Boolean(false), nil
		}
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-file-exists?", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		p, err := expectString("editor-file-exists?", args[0])
		if err != nil {
			return nil, err
		}
		if p == "" {
			return scheme.Boolean(false), nil
		}
		_, statErr := os.Stat(editor.ExpandUserPath(p))
		return scheme.Truth(statErr == nil), nil
	})

	scheme.Primitive(env, "editor-read-file-string", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		p, err := expectString("editor-read-file-string", args[0])
		if err != nil {
			return nil, err
		}
		if p == "" {
			return scheme.Boolean(false), nil
		}
		data, readErr := os.ReadFile(editor.ExpandUserPath(p))
		if readErr != nil {
			return scheme.Boolean(false), nil
		}
		return scheme.NewString(string(data)), nil
	})

	scheme.Primitive(env, "editor-write-file-string!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		p, err := expectString("editor-write-file-string! path", args[0])
		if err != nil {
			return nil, err
		}
		content, err := expectString("editor-write-file-string! content", args[1])
		if err != nil {
			return nil, err
		}
		if p == "" {
			return scheme.Boolean(false), nil
		}
		resolved := editor.ExpandUserPath(p)
		if mkErr := os.MkdirAll(filepath.Dir(resolved), 0o755); mkErr != nil {
			return scheme.Boolean(false), nil
		}
		tmp, tmpErr := os.CreateTemp(filepath.Dir(resolved), ".tmp-*")
		if tmpErr != nil {
			return scheme.Boolean(false), nil
		}
		tmpName := tmp.Name()
		if _, wErr := tmp.WriteString(content); wErr != nil {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
			return scheme.Boolean(false), nil
		}
		if cErr := tmp.Close(); cErr != nil {
			_ = os.Remove(tmpName)
			return scheme.Boolean(false), nil
		}
		if rErr := os.Rename(tmpName, resolved); rErr != nil {
			_ = os.Remove(tmpName)
			return scheme.Boolean(false), nil
		}
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-image-dimensions", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		p, err := expectString("editor-image-dimensions", args[0])
		if err != nil {
			return nil, err
		}
		if p == "" {
			return scheme.Boolean(false), nil
		}
		resolved := editor.ExpandUserPath(p)
		if editor.IsSVGFile(resolved) {
			cfg, decErr := editor.DecodeSVGConfigFile(resolved)
			if decErr != nil || cfg.Width <= 0 || cfg.Height <= 0 {
				return scheme.Boolean(false), nil
			}
			return scheme.MakeList(scheme.Integer(cfg.Width), scheme.Integer(cfg.Height)), nil
		}
		f, openErr := os.Open(resolved)
		if openErr != nil {
			return scheme.Boolean(false), nil
		}
		defer f.Close()
		cfg, _, decErr := image.DecodeConfig(f)
		if decErr != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			return scheme.Boolean(false), nil
		}
		return scheme.MakeList(scheme.Integer(cfg.Width), scheme.Integer(cfg.Height)), nil
	})

	scheme.Primitive(env, "editor-which", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		cmd, err := expectString("editor-which", args[0])
		if err != nil {
			return nil, err
		}
		resolved := WhichCommand(cmd)
		if resolved == "" {
			return scheme.Boolean(false), nil
		}
		return scheme.NewString(resolved), nil
	})

	scheme.Primitive(env, "editor-style-hex", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		var role string
		switch v := args[0].(type) {
		case scheme.Symbol:
			role = v.Name()
		case *scheme.String:
			role = v.Print()
		default:
			return nil, fmt.Errorf("editor-style-hex expects a symbol or string role")
		}
		return scheme.NewString(resolveStyleHex(a, role)), nil
	})

	scheme.Primitive(env, "editor-buffer-revision", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Integer(0), nil
		}
		return scheme.Integer(int(b.Revision())), nil
	})

	scheme.Primitive(env, "editor-cell-pixel-size", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		w, h := a.session.CellPixelSize()
		return scheme.MakeList(scheme.Integer(w), scheme.Integer(h)), nil
	})

	varPrim("editor-math-overlay-set!", func(args []scheme.Expr) (scheme.Expr, error) {
		ov, err := parseMathOverlayArgs("editor-math-overlay-set!", args)
		if err != nil {
			return nil, err
		}
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		b.UpsertMathOverlay(ov)
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-math-overlays-replace!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		elems, err := unwrapProperSchemeList(args[0])
		if err != nil {
			return nil, fmt.Errorf("editor-math-overlays-replace!: %w", err)
		}
		overlays := make([]editor.MathOverlay, 0, len(elems))
		for _, el := range elems {
			var ov editor.MathOverlay
			if err := applyMathOverlayAlist("editor-math-overlays-replace!", &ov, el); err != nil {
				return nil, err
			}
			overlays = append(overlays, ov)
		}
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		b.SetMathOverlays(overlays)
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-math-overlay-remove!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		switch v := args[0].(type) {
		case *scheme.String:
			targetID := v.Print()
			if targetID == "" {
				return scheme.Boolean(false), nil
			}
			removed := false
			for _, ov := range b.MathOverlays() {
				if ov.ID == targetID {
					if b.ClearMathOverlayAt(ov.Start) {
						removed = true
					}
				}
			}
			return scheme.Truth(removed), nil
		default:
			off, err := expectInt("editor-math-overlay-remove!", args[0])
			if err != nil {
				return nil, err
			}
			return scheme.Truth(b.ClearMathOverlayAt(off)), nil
		}
	})

	scheme.Primitive(env, "editor-math-overlay-clear!", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		b.ClearMathOverlays()
		return scheme.Boolean(true), nil
	})

	scheme.Primitive(env, "editor-math-overlay-clear-range!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		start, err := expectInt("editor-math-overlay-clear-range! start", args[0])
		if err != nil {
			return nil, err
		}
		end, err := expectInt("editor-math-overlay-clear-range! end", args[1])
		if err != nil {
			return nil, err
		}
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Integer(0), nil
		}
		return scheme.Integer(b.ClearMathOverlaysInRange(start, end)), nil
	})

	varPrim("editor-math-overlay-at", func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		offset := b.Point()
		switch len(args) {
		case 0:
		case 1:
			var err error
			offset, err = expectInt("editor-math-overlay-at offset", args[0])
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("editor-math-overlay-at expects 0 or 1 arguments")
		}
		ov, ok := b.MathOverlayAt(offset)
		if !ok {
			return scheme.Boolean(false), nil
		}
		return mathOverlayToExpr(ov), nil
	})

	scheme.Primitive(env, "editor-math-overlays", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Nil{}, nil
		}
		overlays := b.MathOverlays()
		items := make([]scheme.Expr, len(overlays))
		for i, ov := range overlays {
			items[i] = mathOverlayToExpr(ov)
		}
		return scheme.MakeList(items...), nil
	})

	varPrim("editor-math-reveal-at-point!", func(args []scheme.Expr) (scheme.Expr, error) {
		var next bool
		switch len(args) {
		case 0:
			next = !a.session.MathRevealAtPoint
		case 1:
			next = scheme.IsTrue(args[0])
		default:
			return nil, fmt.Errorf("editor-math-reveal-at-point! expects 0 or 1 arguments")
		}
		a.session.SetMathRevealAtPoint(next)
		return scheme.Truth(next), nil
	})

	scheme.Primitive(env, "editor-math-reveal-at-point?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.session.MathRevealAtPoint), nil
	})

	scheme.Primitive(env, "editor-math-overlay-set-revealed!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		offset, err := expectInt("editor-math-overlay-set-revealed! offset", args[0])
		if err != nil {
			return nil, err
		}
		revealed := scheme.IsTrue(args[1])
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		return scheme.Truth(b.SetMathOverlayRevealed(offset, revealed)), nil
	})

	varPrim("editor-math-scan", func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Nil{}, nil
		}
		var spans []MathSpan
		switch len(args) {
		case 0:
			spans = ScanMathFormulas(b.Text())
		case 2:
			beg, err := expectInt("editor-math-scan beg", args[0])
			if err != nil {
				return nil, err
			}
			end, err := expectInt("editor-math-scan end", args[1])
			if err != nil {
				return nil, err
			}
			spans = ScanMathFormulasInRange(b.Text(), beg, end)
		default:
			return nil, fmt.Errorf("editor-math-scan expects 0 or 2 arguments")
		}
		items := make([]scheme.Expr, len(spans))
		for i, sp := range spans {
			items[i] = mathSpanToExpr(sp)
		}
		return scheme.MakeList(items...), nil
	})

	varPrim("editor-math-formula-at", func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		offset := b.Point()
		switch len(args) {
		case 0:
		case 1:
			var err error
			offset, err = expectInt("editor-math-formula-at offset", args[0])
			if err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("editor-math-formula-at expects 0 or 1 arguments")
		}
		sp, ok := FindMathFormulaAt(b.Text(), offset)
		if !ok {
			return scheme.Boolean(false), nil
		}
		return mathSpanToExpr(sp), nil
	})

	scheme.Primitive(env, "editor-math-cache-key", 8, func(args []scheme.Expr) (scheme.Expr, error) {
		formula, err := expectString("editor-math-cache-key formula", args[0])
		if err != nil {
			return nil, err
		}
		inline := scheme.IsTrue(args[1])
		scale, err := expectFloat("editor-math-cache-key scale", args[2])
		if err != nil {
			return nil, err
		}
		fgHex, err := expectString("editor-math-cache-key fgHex", args[3])
		if err != nil {
			return nil, err
		}
		em, err := expectFloat("editor-math-cache-key em", args[4])
		if err != nil {
			return nil, err
		}
		ex, err := expectFloat("editor-math-cache-key ex", args[5])
		if err != nil {
			return nil, err
		}
		cellW, err := expectInt("editor-math-cache-key cellW", args[6])
		if err != nil {
			return nil, err
		}
		cellH, err := expectInt("editor-math-cache-key cellH", args[7])
		if err != nil {
			return nil, err
		}
		return scheme.NewString(MathCacheKey(formula, inline, scale, fgHex, em, ex, cellW, cellH)), nil
	})

	scheme.Primitive(env, "editor-math-preview-enabled?", 0, func(_ []scheme.Expr) (scheme.Expr, error) {
		return scheme.Truth(a.isMathPreviewEnabled(a.session.ActiveBuffer())), nil
	})

	scheme.Primitive(env, "editor-math-preview-enable!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		b := a.session.ActiveBuffer()
		if b == nil {
			return scheme.Boolean(false), nil
		}
		return scheme.Truth(a.setMathPreviewEnabled(b, scheme.IsTrue(args[0]))), nil
	})
}
