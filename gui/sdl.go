//go:build gui && (linux || darwin || freebsd)

package gui

import (
	"fmt"
	"math"
	"runtime"
	"time"
	"unsafe"

	"calculator/editor"
)

const atlasSheetSize = 2048

type guiState struct {
	session  *editor.Session
	opts     Options
	window   *sdlWindow
	renderer *sdlRenderer
	fonts    *FontSet
	atlas    *GlyphAtlas
	atlasTex *sdlTexture

	baseFontSize float64
	pixelDensity float32
	displayScale float32
	pixW         int
	pixH         int
	cols         int
	rows         int

	preedit       string
	preeditCursor int32
	chordAscii    byte

	focused     bool
	trail       CursorTrail
	trailActive bool
	wheelAccum  WheelAccumulator
	zoomAccum   WheelAccumulator

	lastIMEArea sdlRect
	hasIMEArea  bool
	runBuf      []rune
	imgDsts     []sdlFRect

	images     imageCache
	video      *mpvPlayer
	frameCount uint64
}

func cellGlyphStyle(attr editor.Attr) GlyphStyle {
	var st GlyphStyle
	if (attr & editor.AttrBold) != 0 {
		st |= GlyphBold
	}
	if (attr & editor.AttrItalic) != 0 {
		st |= GlyphItalic
	}
	return st
}

// Run starts the event-driven SDL3 GUI loop for session using minimal zero-CGO purego bindings
// and a pure Go OpenType glyph atlas.
func Run(session *editor.Session, opts Options) error {
	runtime.LockOSThread()
	opts = opts.withDefaults()

	fontCh := make(chan preloadedFont, 1)
	go func() {
		fontCh <- preloadPrimaryFont(opts.FontPath, opts.CJKFontPath)
	}()

	if err := loadSDL3(); err != nil {
		return err
	}
	sdlSetHint(sdlHintRenderVSync, "1")
	if !sdlInit(sdlInitVideo) {
		return fmt.Errorf("sdl init: %w", sdlLastErr())
	}
	defer sdlQuit()

	initW, initH := int32(opts.Width), int32(opts.Height)
	if initW <= 0 || initH <= 0 {
		usable := queryDisplayUsableBounds(0)
		if usable.W > 0 && usable.H > 0 {
			if initW <= 0 {
				initW = int32(math.Round(float64(usable.W) * 0.72))
			}
			if initH <= 0 {
				initH = int32(math.Round(float64(usable.H) * 0.80))
			}
		} else {
			if initW <= 0 {
				initW = 1120
			}
			if initH <= 0 {
				initH = 740
			}
		}
	}

	var window *sdlWindow
	var renderer *sdlRenderer
	if !sdlCreateWindowAndRenderer(
		opts.Title,
		initW,
		initH,
		sdlWindowHidden|sdlWindowResizable|sdlWindowHighPixelDensity,
		&window,
		&renderer,
	) {
		return fmt.Errorf("create SDL3 window: %w", sdlLastErr())
	}
	defer sdlDestroyWindow(window)
	defer sdlDestroyRenderer(renderer)

	sdlSetRenderVSync(renderer, 1)
	sdlSetRenderDrawBlendMode(renderer, sdlBlendModeBlend)
	sdlStartTextInput(window)
	defer sdlStopTextInput(window)

	pre := <-fontCh
	density, dispScale := queryWindowScales(window)
	initPxFont := float64(opts.FontSize) * float64(dispScale)
	fonts, err := newFontSetFromPrimary(pre, initPxFont)
	if err != nil {
		return err
	}
	defer fonts.Close()

	// Size and center the initial frame to match the host display usable bounds and cell metrics.
	usable := queryDisplayUsableBounds(sdlGetDisplayForWindow(window))
	cw, ch := fonts.CellSize()
	targetW, targetH, targetX, targetY := ComputeAdaptiveWindowSize(usable, cw, ch, density, opts.Width, opts.Height)
	if targetW > 0 && targetH > 0 {
		sdlSetWindowSize(window, int32(targetW), int32(targetH))
	}
	if opts.Width <= 0 && opts.Height <= 0 && usable.W > 0 && usable.H > 0 {
		sdlSetWindowPosition(window, int32(targetX), int32(targetY))
	}
	sdlShowWindow(window)

	st := &guiState{
		session:      session,
		opts:         opts,
		window:       window,
		renderer:     renderer,
		fonts:        fonts,
		baseFontSize: float64(opts.FontSize),
		pixelDensity: density,
		displayScale: dispScale,
		focused:      true,
	}
	st.video = newVideoRenderer(st.session)
	st.session.SetVideoBackend(st.video)
	if err := st.recreateAtlas(); err != nil {
		st.session.SetVideoBackend(nil)
		st.video.destroy()
		return err
	}
	defer func() {
		st.session.SetVideoBackend(nil)
		if st.video != nil {
			st.video.destroy()
		}
		st.images.destroyAll()
		if st.atlasTex != nil {
			sdlDestroyTexture(st.atlasTex)
		}
	}()

	st.syncMetrics(true)
	if st.session != nil {
		st.session.FontSize = opts.FontSize
	}

	if opts.OnClipboardReady != nil {
		opts.OnClipboardReady(func(text string) {
			if text != "" {
				sdlSetClipboardText(text)
			}
		})
	}
	if opts.OnClipboardReadReady != nil {
		opts.OnClipboardReadReady(sdlGetClipboardText)
	}
	session.OnZoom = func(delta int, reset bool) {
		st.adjustFontSize(float64(delta), reset)
	}
	session.OnFontSize = func(pt int) {
		target := pt
		if target <= 0 {
			target = editor.DefaultFontSize
		} else {
			target = editor.ClampFontSize(target)
		}
		st.opts.FontSize = target
		st.baseFontSize = float64(target)
		if st.session != nil {
			st.session.FontSize = target
		}
		st.syncMetrics(true)
		if st.session != nil {
			st.session.SetMessage(fmt.Sprintf("Font size: %dpt", target))
		}
	}

	// Bridge async session.PostEvent notifications into SDL_WaitEvent for ~0% idle CPU.
	doneCh := make(chan struct{})
	eventNotify := session.EventNotify()
	go func() {
		for {
			select {
			case <-doneCh:
				return
			case <-eventNotify:
				wake := sdlEvent{Type: sdlEventUser}
				sdlPushEvent(&wake)
			}
		}
	}()
	defer close(doneCh)

	session.DrainEvents()
	session.SetRunning(true)
	if err := st.render(); err != nil {
		return err
	}

	isMac := runtime.GOOS == "darwin"
	var ev sdlEvent
	for session.Running() {
		dirty := false
		if st.trailActive {
			if sdlWaitEventTimeout(&ev, 8) {
				if st.handleEvent(&ev, isMac) {
					dirty = true
				}
			}
			dirty = true
		} else {
			if !sdlWaitEvent(&ev) {
				continue
			}
			dirty = st.handleEvent(&ev, isMac)
		}
		// Drain queued events before presenting to coalesce burst input/output.
		for session.Running() && sdlPollEvent(&ev) {
			if st.handleEvent(&ev, isMac) {
				dirty = true
			}
		}
		if session.DrainEvents() > 0 {
			dirty = true
		}
		if dirty && session.Running() {
			if err := st.render(); err != nil {
				return err
			}
		}
	}
	return nil
}

func (st *guiState) recreateAtlas() error {
	st.trail.Cancel()
	st.trailActive = false
	if st.atlasTex != nil {
		sdlDestroyTexture(st.atlasTex)
		st.atlasTex = nil
	}
	tex := sdlCreateTexture(st.renderer, sdlPixelFormatRGBA32, sdlTextureAccessStatic, atlasSheetSize, atlasSheetSize)
	if tex == nil {
		return fmt.Errorf("create glyph atlas texture: %w", sdlLastErr())
	}
	sdlSetTextureBlendMode(tex, sdlBlendModeBlend)
	sdlSetTextureScaleMode(tex, sdlScaleModeNearest)
	st.atlasTex = tex
	st.atlas = NewGlyphAtlas(atlasSheetSize, atlasSheetSize, st.fonts, func(x, y, w, h int, rgba []byte, pitch int) error {
		rect := sdlRect{X: int32(x), Y: int32(y), W: int32(w), H: int32(h)}
		if !sdlUpdateTexture(st.atlasTex, &rect, unsafe.Pointer(&rgba[0]), int32(pitch)) {
			return sdlLastErr()
		}
		return nil
	})
	return nil
}

func queryDisplayUsableBounds(disp sdlDisplayID) ScreenRect {
	if disp == 0 && sdlGetPrimaryDisplay != nil {
		disp = sdlGetPrimaryDisplay()
	}
	if disp == 0 {
		return ScreenRect{}
	}
	var r sdlRect
	if sdlGetDisplayUsableBounds != nil && sdlGetDisplayUsableBounds(disp, &r) && r.W > 0 && r.H > 0 {
		return ScreenRect{X: int(r.X), Y: int(r.Y), W: int(r.W), H: int(r.H)}
	}
	if sdlGetDisplayBounds != nil && sdlGetDisplayBounds(disp, &r) && r.W > 0 && r.H > 0 {
		return ScreenRect{X: int(r.X), Y: int(r.Y), W: int(r.W), H: int(r.H)}
	}
	return ScreenRect{}
}

func queryWindowScales(win *sdlWindow) (density, dispScale float32) {
	density = 1
	if win == nil {
		return 1, 1
	}
	var pw, ph, ww, wh int32
	if sdlGetWindowSizeInPixels != nil && sdlGetWindowSize != nil &&
		sdlGetWindowSizeInPixels(win, &pw, &ph) && sdlGetWindowSize(win, &ww, &wh) && ww > 0 && pw > 0 {
		density = float32(pw) / float32(ww)
	} else if sdlGetWindowPixelDensity != nil {
		if d := sdlGetWindowPixelDensity(win); d > 0 {
			density = d
		}
	}
	if density < 0.5 {
		density = 1
	}

	dispScale = density
	if sdlGetWindowDisplayScale != nil {
		if s := sdlGetWindowDisplayScale(win); s > 0.25 {
			dispScale = s
		}
	} else if sdlGetDisplayForWindow != nil && sdlGetDisplayContentScale != nil {
		if disp := sdlGetDisplayForWindow(win); disp != 0 {
			if cs := sdlGetDisplayContentScale(disp); cs > 0.25 {
				dispScale = density * cs
			}
		}
	}
	if dispScale < 0.5 {
		dispScale = 1
	}
	return density, dispScale
}

func (st *guiState) syncMetrics(forceFont bool) bool {
	var pw, ph int32
	if !sdlGetWindowSizeInPixels(st.window, &pw, &ph) || pw <= 0 || ph <= 0 {
		var ww, wh int32
		if sdlGetWindowSize(st.window, &ww, &wh) && ww > 0 && wh > 0 {
			pw, ph = ww, wh
		} else {
			return false
		}
	}
	density, dispScale := queryWindowScales(st.window)

	changed := false
	densityChanged := math.Abs(float64(density-st.pixelDensity)) > 0.01
	scaleChanged := math.Abs(float64(dispScale-st.displayScale)) > 0.01
	if forceFont || densityChanged || scaleChanged {
		st.pixelDensity = density
		st.displayScale = dispScale
		pxSize := st.baseFontSize * float64(dispScale)
		if err := st.fonts.SetSize(pxSize); err == nil {
			st.atlas.Reset()
			st.trail.Cancel()
			st.trailActive = false
			changed = true
		}
	}

	cellW, cellH := st.fonts.CellSize()
	if st.session != nil && cellW > 0 && cellH > 0 {
		prevW, prevH := st.session.CellPixelSize()
		if prevW != cellW || prevH != cellH {
			st.session.SetCellPixelSize(cellW, cellH)
			changed = true
		}
	}
	cols := int(pw) / cellW
	rows := int(ph) / cellH
	if cols < 10 {
		cols = 10
	}
	if rows < 3 {
		rows = 3
	}

	if int(pw) != st.pixW || int(ph) != st.pixH || cols != st.cols || rows != st.rows {
		st.pixW = int(pw)
		st.pixH = int(ph)
		st.cols = cols
		st.rows = rows
		st.trail.Cancel()
		st.trailActive = false
		st.session.Resize(cols, rows)
		changed = true
	}
	return changed
}

func (st *guiState) adjustFontSize(delta float64, reset bool) {
	if reset {
		st.baseFontSize = float64(st.opts.FontSize)
	} else {
		st.baseFontSize += delta
	}
	clamped := editor.ClampFontSize(int(math.Round(st.baseFontSize)))
	st.baseFontSize = float64(clamped)
	if st.session != nil {
		st.session.FontSize = clamped
	}
	st.syncMetrics(true)
	if reset {
		st.session.SetMessage(fmt.Sprintf("Font size reset: %.0fpt", st.baseFontSize))
	} else {
		st.session.SetMessage(fmt.Sprintf("Font size: %.0fpt", st.baseFontSize))
	}
}

func (st *guiState) handleEvent(ev *sdlEvent, isMac bool) bool {
	switch ev.Type {
	case sdlEventQuit, sdlEventWindowCloseRequested:
		st.session.Quit()
		return false

	case sdlEventUser:
		return st.session.DrainEvents() > 0

	case sdlEventWindowResized, sdlEventWindowPixelSizeChanged, sdlEventWindowDisplayScaleChanged, sdlEventWindowDisplayChanged:
		return st.syncMetrics(false)

	case sdlEventRenderDeviceReset, sdlEventRenderTargetsReset:
		_ = st.recreateAtlas()
		if st.video != nil {
			st.video.releaseTexture()
		}
		return true

	case sdlEventWindowFocusGained:
		st.focused = true
		return true

	case sdlEventWindowFocusLost:
		st.focused = false
		st.trail.Snap()
		st.trailActive = false
		st.wheelAccum.Reset()
		st.zoomAccum.Reset()
		st.preedit = ""
		st.preeditCursor = 0
		return true

	case sdlEventTextEditing:
		te := ev.textEditing()
		st.preedit = te.Text
		st.preeditCursor = te.Start
		st.chordAscii = 0
		return true

	case sdlEventTextInput:
		text := ev.textInput()
		if text == "" {
			st.chordAscii = 0
			return false
		}
		// Deduplicate single ASCII byte emitted alongside a Ctrl/Meta chord; never drop Unicode/IME commits.
		if st.preedit == "" && len(text) == 1 && st.chordAscii != 0 && text[0] == st.chordAscii {
			st.chordAscii = 0
			return false
		}
		st.chordAscii = 0
		st.preedit = ""
		st.preeditCursor = 0
		handled := false
		for _, r := range text {
			st.session.HandleKey(editor.KeyEvent{Key: string(r), Rune: r})
			handled = true
		}
		return handled

	case sdlEventKeyDown:
		ke := ev.keyboard()
		if !ke.Down {
			return false
		}
		st.chordAscii = 0
		evKey, chordAscii, action := TranslateKey(ke.Scancode, ke.Key, ke.Mod, isMac, !st.opts.MacNoSwapCmdOpt)
		if action != ActionNone {
			st.preedit = ""
			st.preeditCursor = 0
			return st.handleSpecialAction(action)
		}
		// While IME composition is active, let plain keys (Enter, Backspace, arrows) belong to the IME.
		if st.preedit != "" && !evKey.Ctrl && !evKey.Meta {
			return false
		}
		if evKey.Ctrl || evKey.Meta {
			st.preedit = ""
			st.preeditCursor = 0
		}
		if evKey.Key == "" {
			return false
		}
		st.chordAscii = chordAscii
		st.session.HandleKey(evKey)
		return true

	case sdlEventMouseButtonDown, sdlEventMouseButtonUp:
		mb := ev.mouseButton()
		btn := -1
		switch sdlMouseButtonFlags(mb.Button) {
		case sdlButtonLeft:
			btn = 0
		case sdlButtonMiddle:
			btn = 1
		case sdlButtonRight:
			btn = 2
		default:
			return false
		}
		if ev.Type == sdlEventMouseButtonDown {
			st.preedit = ""
			st.preeditCursor = 0
		}
		col, row := st.winPosToCell(mb.X, mb.Y)
		st.session.HandleKey(editor.KeyEvent{
			Key: "MOUSE",
			Mouse: &editor.MouseEvent{
				Button:  btn,
				Col:     col,
				Row:     row,
				Press:   ev.Type == sdlEventMouseButtonDown,
				Release: ev.Type == sdlEventMouseButtonUp,
			},
		})
		return true

	case sdlEventMouseMotion:
		mm := ev.mouseMotion()
		if (mm.State & sdlButtonLMask) == 0 {
			return false
		}
		col, row := st.winPosToCell(mm.X, mm.Y)
		st.session.HandleKey(editor.KeyEvent{
			Key: "MOUSE",
			Mouse: &editor.MouseEvent{
				Button: 0,
				Col:    col,
				Row:    row,
				Drag:   true,
			},
		})
		return true

	case sdlEventMouseWheel:
		mw := ev.mouseWheel()
		if mw.Y == 0 {
			return false
		}
		y := ResolveWheelY(mw.Y, mw.Direction == sdlMouseWheelFlipped, st.opts.InvertScroll)
		if IsZoomMod(sdlGetModState(), isMac, !st.opts.MacNoSwapCmdOpt) {
			steps := st.zoomAccum.Add(y)
			if steps == 0 {
				return false
			}
			st.adjustFontSize(float64(steps), false)
			return true
		}
		steps := st.wheelAccum.Add(y)
		if steps == 0 {
			return false
		}
		wheelUp := steps > 0
		count := steps
		if count < 0 {
			count = -count
		}
		col, row := st.winPosToCell(mw.MouseX, mw.MouseY)
		for i := 0; i < count; i++ {
			st.session.HandleKey(editor.KeyEvent{
				Key: "MOUSE",
				Mouse: &editor.MouseEvent{
					Button:    64,
					Col:       col,
					Row:       row,
					Press:     true,
					WheelUp:   wheelUp,
					WheelDown: !wheelUp,
				},
			})
		}
		return true

	case sdlEventDropFile:
		path := ev.dropFile()
		if path == "" {
			return false
		}
		if st.opts.OnOpenFile != nil {
			if err := st.opts.OnOpenFile(path); err != nil {
				st.session.SetMessage("Open error: " + err.Error())
			}
		} else {
			if _, err := st.session.OpenFile(path); err != nil {
				st.session.SetMessage("Open error: " + err.Error())
			}
		}
		return true
	}
	return false
}

func (st *guiState) handleSpecialAction(action SpecialAction) bool {
	switch action {
	case ActionQuit:
		st.session.Quit()
		return false
	case ActionCopy:
		if buf := st.session.ActiveBuffer(); buf != nil {
			if text := buf.RegionText(); text != "" {
				if st.opts.OnClipboardCopy != nil {
					st.opts.OnClipboardCopy(text)
				} else {
					sdlSetClipboardText(text)
				}
				st.session.SetMessage("Copied to clipboard")
				return true
			}
		}
		return false
	case ActionPaste:
		text, err := sdlGetClipboardText()
		if err != nil || text == "" {
			return false
		}
		return st.session.HandleKey(editor.KeyEvent{Key: "PASTE", Paste: text})
	case ActionZoomIn:
		st.adjustFontSize(1, false)
		return true
	case ActionZoomOut:
		st.adjustFontSize(-1, false)
		return true
	case ActionZoomReset:
		st.adjustFontSize(0, true)
		return true
	}
	return false
}

func (st *guiState) winPosToCell(wx, wy float32) (col, row int) {
	cellW, cellH := st.fonts.CellSize()
	px := int(math.Round(float64(wx * st.pixelDensity)))
	py := int(math.Round(float64(wy * st.pixelDensity)))
	return PixelToCell(px, py, cellW, cellH, st.cols, st.rows)
}

func resolveColor(c editor.Color, fallback editor.Color) (r, g, b uint8) {
	if c.Set && !c.Transparent {
		return c.R, c.G, c.B
	}
	return fallback.R, fallback.G, fallback.B
}

func (st *guiState) render() error {
	st.session.Render()
	scr := st.session.Screen()
	w, h := scr.Size()
	cellW, cellH := st.fonts.CellSize()

	bgR, bgG, bgB := resolveColor(editor.DraculaTheme.BG, editor.DraculaTheme.BG)
	sdlSetRenderDrawColor(st.renderer, bgR, bgG, bgB, 255)
	sdlRenderClear(st.renderer)

	// Pass 1: Coalesced horizontal background runs.
	for row := 0; row < h; row++ {
		y := float32(row * cellH)
		col := 0
		for col < w {
			c := scr.CellAt(col, row)
			cr, cg, cb := resolveColor(c.BG, editor.DraculaTheme.BG)
			if (c.Attr & editor.AttrReverse) != 0 {
				cr, cg, cb = resolveColor(c.FG, editor.DraculaTheme.FG)
			}
			end := col + 1
			for end < w {
				nc := scr.CellAt(end, row)
				nr, ng, nb := resolveColor(nc.BG, editor.DraculaTheme.BG)
				if (nc.Attr & editor.AttrReverse) != 0 {
					nr, ng, nb = resolveColor(nc.FG, editor.DraculaTheme.FG)
				}
				if nr != cr || ng != cg || nb != cb {
					break
				}
				end++
			}
			if cr != bgR || cg != bgG || cb != bgB {
				sdlSetRenderDrawColor(st.renderer, cr, cg, cb, 255)
				rect := sdlFRect{
					X: float32(col * cellW),
					Y: y,
					W: float32((end - col) * cellW),
					H: float32(cellH),
				}
				sdlRenderFillRect(st.renderer, &rect)
			}
			col = end
		}
	}

	// Pass 2: Glyphs, ligature clusters, split dividers, and underlines.
	for row := 0; row < h; row++ {
		y := float32(row * cellH)
		for col := 0; col < w; {
			c := scr.CellAt(col, row)
			if c.Rune == 0 {
				col++
				continue
			}
			fgR, fgG, fgB := resolveColor(c.FG, editor.DraculaTheme.FG)
			if (c.Attr & editor.AttrReverse) != 0 {
				fgR, fgG, fgB = resolveColor(c.BG, editor.DraculaTheme.BG)
			}
			alpha := uint8(255)
			if (c.Attr & editor.AttrDim) != 0 {
				alpha = 165
			}

			if c.Rune == '│' {
				sdlSetRenderDrawColor(st.renderer, fgR, fgG, fgB, alpha)
				rect := sdlFRect{X: float32(col*cellW + cellW/2), Y: y, W: 1, H: float32(cellH)}
				sdlRenderFillRect(st.renderer, &rect)
				col++
				continue
			}

			if c.Rune == ' ' {
				if (c.Attr & editor.AttrUnderline) != 0 {
					sdlSetRenderDrawColor(st.renderer, fgR, fgG, fgB, alpha)
					rect := sdlFRect{X: float32(col * cellW), Y: y + float32(cellH-2), W: float32(cellW), H: 1}
					sdlRenderFillRect(st.renderer, &rect)
				}
				col++
				continue
			}

			style := cellGlyphStyle(c.Attr)
			rw := editor.RuneWidth(c.Rune)
			if rw != 1 || isNerdFontRune(c.Rune) {
				slot, err := st.atlas.Lookup(c.Rune, style)
				if err == nil && !slot.Empty {
					sdlSetTextureColorMod(st.atlasTex, fgR, fgG, fgB)
					sdlSetTextureAlphaMod(st.atlasTex, alpha)
					src := sdlFRect{X: float32(slot.X), Y: float32(slot.Y), W: float32(slot.W), H: float32(slot.H)}
					dst := sdlFRect{X: float32(col * cellW), Y: y, W: float32(slot.W), H: float32(slot.H)}
					sdlRenderTexture(st.renderer, st.atlasTex, &src, &dst)
				}
				if (c.Attr & editor.AttrUnderline) != 0 {
					spanCols := rw
					if spanCols < 1 {
						spanCols = 1
					}
					sdlSetRenderDrawColor(st.renderer, fgR, fgG, fgB, alpha)
					rect := sdlFRect{X: float32(col * cellW), Y: y + float32(cellH-2), W: float32(cellW * spanCols), H: 1}
					sdlRenderFillRect(st.renderer, &rect)
				}
				col++
				continue
			}

			// Collect contiguous single-cell runes sharing identical FG, BG, and Attr for OpenType shaping.
			runStart := col
			st.runBuf = append(st.runBuf[:0], c.Rune)
			col++
			for col < w {
				nc := scr.CellAt(col, row)
				if nc.Rune == 0 || nc.Rune == ' ' || nc.Rune == '│' ||
					nc.FG != c.FG || nc.BG != c.BG || nc.Attr != c.Attr ||
					editor.RuneWidth(nc.Rune) != 1 || isNerdFontRune(nc.Rune) {
					break
				}
				st.runBuf = append(st.runBuf, nc.Rune)
				col++
			}

			drawSlot := func(cellCol, spanCells int, slot GlyphSlot, err error) {
				if err == nil && !slot.Empty {
					sdlSetTextureColorMod(st.atlasTex, fgR, fgG, fgB)
					sdlSetTextureAlphaMod(st.atlasTex, alpha)
					src := sdlFRect{X: float32(slot.X), Y: float32(slot.Y), W: float32(slot.W), H: float32(slot.H)}
					dst := sdlFRect{X: float32(cellCol * cellW), Y: y, W: float32(slot.W), H: float32(slot.H)}
					sdlRenderTexture(st.renderer, st.atlasTex, &src, &dst)
				}
				if (c.Attr & editor.AttrUnderline) != 0 {
					sdlSetRenderDrawColor(st.renderer, fgR, fgG, fgB, alpha)
					rect := sdlFRect{X: float32(cellCol * cellW), Y: y + float32(cellH-2), W: float32(spanCells * cellW), H: 1}
					sdlRenderFillRect(st.renderer, &rect)
				}
			}

			if len(st.runBuf) == 1 {
				slot, err := st.atlas.Lookup(st.runBuf[0], style)
				drawSlot(runStart, 1, slot, err)
				continue
			}

			clusters := st.fonts.ShapeRun(st.runBuf, style)
			if len(clusters) == 0 {
				for i, r := range st.runBuf {
					slot, err := st.atlas.Lookup(r, style)
					drawSlot(runStart+i, 1, slot, err)
				}
				continue
			}

			for _, cl := range clusters {
				slot, err := st.atlas.LookupCluster(cl, style)
				drawSlot(runStart+cl.RuneOffset, cl.CellSpan, slot, err)
			}
		}
	}

	// Pass 2.5: Images (standalone image-mode, floating previews, inline images, and math overlays).
	st.frameCount++
	st.imgDsts = st.imgDsts[:0]
	if imgs := st.session.Images(); len(imgs) > 0 {
		fgColor := editor.DraculaTheme.FG
		if f := st.session.Frame(); f != nil && f.Theme.FG.Set && !f.Theme.FG.Transparent {
			fgColor = f.Theme.FG
		}
		fgHex := fmt.Sprintf("#%02x%02x%02x", fgColor.R, fgColor.G, fgColor.B)
		baselinePx := 0
		if st.fonts != nil {
			baselinePx = st.fonts.baseline
		}
		for _, img := range imgs {
			targetW, targetH := placementTargetSize(img, cellW, cellH)
			entry, ok := st.images.getOrLoadForTarget(st.renderer, img.Path, targetW, targetH, fgHex, st.frameCount)
			if !ok {
				continue
			}
			src, dst, imgVisible := computePlacementSrcDst(img, entry.w, entry.h, cellW, cellH, baselinePx)
			if imgVisible {
				sdlRenderTexture(st.renderer, entry.tex, &src, &dst)
				st.imgDsts = append(st.imgDsts, dst)
			}
		}
	}
	if st.frameCount%60 == 0 {
		st.images.evictStale(st.frameCount, 600)
	}

	if st.video != nil {
		videos := st.session.Videos()
		if len(videos) == 0 {
			if st.video.hasActive() {
				st.video.Close()
			}
		} else {
			for _, vp := range videos {
				if tex, src, dst, ok := st.video.renderVideoFrame(st.renderer, vp, cellW, cellH); ok {
					sdlRenderTexture(st.renderer, tex, &src, &dst)
				}
			}
		}
	}

	// Pass 3: Cursor trail, cursor block/outline, and inline IME preedit overlay.
	cx, cy, visible := scr.Cursor()
	imeX := cx * cellW
	imeY := cy * cellH
	if visible && cx >= 0 && cy >= 0 && cx < w && cy < h {
		curCell := scr.CellAt(cx, cy)
		curW := cellW
		if editor.RuneWidth(curCell.Rune) == 2 {
			curW = cellW * 2
		}
		trailMs := st.opts.CursorTrailMs
		if st.session != nil && st.session.CursorTrailMs >= 0 {
			trailMs = st.session.CursorTrailMs
		}
		trailThreshold := st.opts.CursorTrailThreshold
		if st.session != nil && st.session.CursorTrailThreshold >= 0 {
			trailThreshold = st.session.CursorTrailThreshold
		}
		curRect := CursorRect{X: cx * cellW, Y: cy * cellH, W: curW, H: cellH}
		cursorOverlaps := st.focused && cursorOverlapsRenderedImage(curRect, st.imgDsts)
		st.trail.Track(curRect, trailMs, trailThreshold)
		if !st.focused || trailMs <= 0 || cursorOverlaps {
			st.trail.Snap()
			st.trailActive = false
		} else {
			st.trailActive = st.trail.Advance(time.Now(), trailMs)
		}

		fg := editor.DraculaTheme.FG
		accent := editor.DraculaTheme.Purple
		if f := st.session.Frame(); f != nil {
			if f.Theme.FG.Set && !f.Theme.FG.Transparent {
				fg = f.Theme.FG
			}
			if f.Theme.Purple.Set && !f.Theme.Purple.Transparent {
				accent = f.Theme.Purple
			}
		}
		if st.focused {
			if st.trailActive && !trailOverlapsRenderedImage(st.trail.Quad(), st.imgDsts) {
				tris := st.trail.Triangulate()
				trailCol := sdlFColor{
					R: float32(fg.R) / 255.0,
					G: float32(fg.G) / 255.0,
					B: float32(fg.B) / 255.0,
					A: 0.82,
				}
				var verts [6]sdlVertex
				for i, pt := range tris {
					verts[i] = sdlVertex{
						Position: sdlFPoint{X: pt.X, Y: pt.Y},
						Color:    trailCol,
					}
				}
				sdlSetRenderDrawBlendMode(st.renderer, sdlBlendModeBlend)
				sdlRenderGeometry(st.renderer, nil, &verts[0], 6, nil, 0)
			}

			if cursorOverlaps {
				// Non-occluding indicator over rendered images/SVG overlays: keep formula strokes 100% readable.
				outline, bar := overlayCursorIndicatorRects(curRect, cellW)
				sdlSetRenderDrawBlendMode(st.renderer, sdlBlendModeBlend)
				sdlSetRenderDrawColor(st.renderer, accent.R, accent.G, accent.B, 110)
				sdlRenderRect(st.renderer, &outline)
				sdlSetRenderDrawColor(st.renderer, accent.R, accent.G, accent.B, 235)
				sdlRenderFillRect(st.renderer, &bar)
			} else {
				sdlSetRenderDrawColor(st.renderer, fg.R, fg.G, fg.B, 225)
				rect := sdlFRect{X: float32(curRect.X), Y: float32(curRect.Y), W: float32(curRect.W), H: float32(curRect.H)}
				sdlRenderFillRect(st.renderer, &rect)

				if curCell.Rune != 0 && curCell.Rune != ' ' {
					if slot, err := st.atlas.Lookup(curCell.Rune, cellGlyphStyle(curCell.Attr)); err == nil && !slot.Empty {
						bg := editor.DraculaTheme.BG
						sdlSetTextureColorMod(st.atlasTex, bg.R, bg.G, bg.B)
						sdlSetTextureAlphaMod(st.atlasTex, 255)
						src := sdlFRect{X: float32(slot.X), Y: float32(slot.Y), W: float32(slot.W), H: float32(slot.H)}
						dst := sdlFRect{X: float32(curRect.X), Y: float32(curRect.Y), W: float32(slot.W), H: float32(slot.H)}
						sdlRenderTexture(st.renderer, st.atlasTex, &src, &dst)
					}
				}
			}
		} else {
			sdlSetRenderDrawColor(st.renderer, fg.R, fg.G, fg.B, 160)
			rect := sdlFRect{X: float32(curRect.X), Y: float32(curRect.Y), W: float32(curRect.W), H: float32(curRect.H)}
			sdlRenderRect(st.renderer, &rect)
		}
	} else {
		st.trail.Cancel()
		st.trailActive = false
	}

	if st.preedit != "" && cy >= 0 && cy < h {
		drawX := cx * cellW
		drawY := cy * cellH
		bg := editor.DraculaTheme.Selection
		fg := editor.DraculaTheme.Yellow
		runes := []rune(st.preedit)
		totalW := 0
		for _, r := range runes {
			rw := editor.RuneWidth(r)
			if rw < 1 {
				rw = 1
			}
			totalW += rw * cellW
		}
		bgRect := sdlFRect{X: float32(drawX), Y: float32(drawY), W: float32(totalW), H: float32(cellH)}
		sdlSetRenderDrawColor(st.renderer, bg.R, bg.G, bg.B, 255)
		sdlRenderFillRect(st.renderer, &bgRect)
		sdlSetRenderDrawColor(st.renderer, fg.R, fg.G, fg.B, 255)
		ulRect := sdlFRect{X: float32(drawX), Y: float32(drawY + cellH - 2), W: float32(totalW), H: 2}
		sdlRenderFillRect(st.renderer, &ulRect)

		curPx := drawX
		for idx, r := range runes {
			rw := editor.RuneWidth(r)
			if rw < 1 {
				rw = 1
			}
			if int32(idx) == st.preeditCursor {
				imeX = curPx
			}
			if slot, err := st.atlas.Lookup(r, GlyphRegular); err == nil && !slot.Empty {
				sdlSetTextureColorMod(st.atlasTex, fg.R, fg.G, fg.B)
				sdlSetTextureAlphaMod(st.atlasTex, 255)
				src := sdlFRect{X: float32(slot.X), Y: float32(slot.Y), W: float32(slot.W), H: float32(slot.H)}
				dst := sdlFRect{X: float32(curPx), Y: float32(drawY), W: float32(slot.W), H: float32(slot.H)}
				sdlRenderTexture(st.renderer, st.atlasTex, &src, &dst)
			}
			curPx += rw * cellW
		}
		if st.preeditCursor >= int32(len(runes)) {
			imeX = curPx
		}
	}

	// Keep OS IME candidate popup anchored to cursor in logical window coordinates.
	inv := float32(1)
	if st.pixelDensity > 0 {
		inv = 1 / st.pixelDensity
	}
	imeRect := sdlRect{
		X: int32(math.Round(float64(float32(imeX) * inv))),
		Y: int32(math.Round(float64(float32(imeY) * inv))),
		W: int32(math.Round(float64(float32(cellW) * inv))),
		H: int32(math.Round(float64(float32(cellH) * inv))),
	}
	if !st.hasIMEArea || imeRect != st.lastIMEArea {
		st.lastIMEArea = imeRect
		st.hasIMEArea = true
		sdlSetTextInputArea(st.window, &imeRect, 0)
	}

	if !sdlRenderPresent(st.renderer) {
		return sdlLastErr()
	}
	return nil
}
