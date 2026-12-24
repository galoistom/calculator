//go:build gui && (linux || darwin || freebsd)

package gui

import (
	"fmt"
	"math"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"unsafe"

	"calculator/editor"

	"github.com/ebitengine/purego"
)

const sdlBlendModeNone sdlBlendMode = 0

var (
	mpvCallbackOnce sync.Once
	mpvUpdateCB     uintptr
	mpvWakeupCB     uintptr

	mpvPlayersMu sync.RWMutex
	mpvPlayers   = make(map[uintptr]*mpvPlayer)
	mpvNextID    atomic.Uintptr
)

func initMPVCallbacks() {
	mpvCallbackOnce.Do(func() {
		mpvUpdateCB = purego.NewCallback(func(cbCtx uintptr) {
			mpvPlayersMu.RLock()
			p := mpvPlayers[cbCtx]
			mpvPlayersMu.RUnlock()
			if p == nil {
				return
			}
			p.frameDirty.Store(true)
			p.wakeUI()
		})
		mpvWakeupCB = purego.NewCallback(func(cbCtx uintptr) {
			mpvPlayersMu.RLock()
			p := mpvPlayers[cbCtx]
			mpvPlayersMu.RUnlock()
			if p == nil {
				return
			}
			p.eventsDirty.Store(true)
			p.wakeUI()
		})
	})
}

type mpvPlayer struct {
	mu      sync.Mutex
	session *editor.Session
	onWake  func()

	cbID   uintptr
	handle *mpvHandle
	rctx   *mpvRenderContext

	frameDirty  atomic.Bool
	eventsDirty atomic.Bool

	state editor.VideoState

	tex      *sdlTexture
	texW     int
	texH     int
	buf      []byte
	hasFrame bool
}

func newVideoRenderer(session *editor.Session) *mpvPlayer {
	p := &mpvPlayer{
		session: session,
		state: editor.VideoState{
			Volume: 100,
			Speed:  1,
		},
	}
	if session != nil {
		p.onWake = func() {
			session.PostEvent(func() {})
		}
	}
	return p
}

func (p *mpvPlayer) wakeUI() {
	if p.onWake != nil {
		p.onWake()
	}
}

func (p *mpvPlayer) hasActive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.handle != nil || p.tex != nil || p.state.Path != ""
}

func (p *mpvPlayer) ensureInitLocked() error {
	if p.handle != nil && p.rctx != nil {
		return nil
	}
	if err := loadLibmpv(); err != nil {
		return err
	}
	initMPVCallbacks()

	h := mpvCreate()
	if h == nil {
		return fmt.Errorf("mpv_create returned nil")
	}

	_ = mpvSetOptionString(h, "vo", "libmpv")
	_ = mpvSetOptionString(h, "keep-open", "yes")
	_ = mpvSetOptionString(h, "ytdl", "no")
	_ = mpvSetOptionString(h, "terminal", "no")
	_ = mpvSetOptionString(h, "hwdec", "no")
	_ = mpvSetOptionString(h, "video-timing-offset", "0")

	if rc := mpvInitialize(h); rc < 0 {
		mpvDestroy(h)
		return mpvErr(rc)
	}

	_ = mpvObserveProperty(h, 0, "pause", mpvFormatFlag)
	_ = mpvObserveProperty(h, 0, "time-pos", mpvFormatDouble)
	_ = mpvObserveProperty(h, 0, "duration", mpvFormatDouble)
	_ = mpvObserveProperty(h, 0, "volume", mpvFormatDouble)
	_ = mpvObserveProperty(h, 0, "speed", mpvFormatDouble)
	_ = mpvObserveProperty(h, 0, "width", mpvFormatInt64)
	_ = mpvObserveProperty(h, 0, "height", mpvFormatInt64)

	apiType := []byte("sw\x00")
	adv := int32(1)
	params := []mpvRenderParam{
		{Type: mpvRenderParamAPIType, Data: unsafe.Pointer(&apiType[0])},
		{Type: mpvRenderParamAdvancedControl, Data: unsafe.Pointer(&adv)},
		{Type: mpvRenderParamInvalid, Data: nil},
	}
	var rctx *mpvRenderContext
	rc := mpvRenderContextCreate(&rctx, h, &params[0])
	runtime.KeepAlive(apiType)
	runtime.KeepAlive(adv)
	runtime.KeepAlive(params)
	if rc < 0 || rctx == nil {
		mpvDestroy(h)
		if rc < 0 {
			return mpvErr(rc)
		}
		return fmt.Errorf("mpv_render_context_create returned nil")
	}

	id := mpvNextID.Add(1)
	mpvPlayersMu.Lock()
	mpvPlayers[id] = p
	mpvPlayersMu.Unlock()

	p.cbID = id
	p.handle = h
	p.rctx = rctx
	mpvRenderContextSetUpdateCallback(rctx, mpvUpdateCB, id)
	mpvSetWakeupCallback(h, mpvWakeupCB, id)
	return nil
}

func (p *mpvPlayer) Open(path string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if path == "" {
		return fmt.Errorf("empty video path")
	}
	if err := p.ensureInitLocked(); err != nil {
		p.state.Error = err.Error()
		return err
	}

	cmd := []byte("loadfile\x00")
	arg := append([]byte(path), 0)
	args := [3]*byte{&cmd[0], &arg[0], nil}
	rc := mpvCommand(p.handle, &args[0])
	runtime.KeepAlive(cmd)
	runtime.KeepAlive(arg)
	runtime.KeepAlive(args)
	if rc < 0 {
		err := mpvErr(rc)
		p.state.Error = err.Error()
		return err
	}

	pauseFlag := int32(0)
	_ = mpvSetProperty(p.handle, "pause", mpvFormatFlag, unsafe.Pointer(&pauseFlag))

	p.state.Path = path
	p.state.Paused = false
	p.state.Position = 0
	p.state.Error = ""
	p.hasFrame = false
	p.frameDirty.Store(true)
	return nil
}

func (p *mpvPlayer) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closeLocked()
}

func (p *mpvPlayer) destroy() {
	p.Close()
}

func (p *mpvPlayer) releaseTexture() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.tex != nil {
		sdlDestroyTexture(p.tex)
		p.tex = nil
	}
	p.texW = 0
	p.texH = 0
	p.hasFrame = false
}

func (p *mpvPlayer) closeLocked() {
	if p.cbID != 0 {
		mpvPlayersMu.Lock()
		delete(mpvPlayers, p.cbID)
		mpvPlayersMu.Unlock()
	}
	if p.rctx != nil {
		mpvRenderContextSetUpdateCallback(p.rctx, 0, 0)
		mpvRenderContextFree(p.rctx)
		p.rctx = nil
	}
	if p.handle != nil {
		mpvSetWakeupCallback(p.handle, 0, 0)
		mpvTerminateDestroy(p.handle)
		p.handle = nil
	}
	if p.tex != nil {
		sdlDestroyTexture(p.tex)
		p.tex = nil
	}
	p.cbID = 0
	p.texW = 0
	p.texH = 0
	p.buf = nil
	p.hasFrame = false
	p.frameDirty.Store(false)
	p.eventsDirty.Store(false)
	p.state = editor.VideoState{
		Volume: 100,
		Speed:  1,
	}
}

func (p *mpvPlayer) TogglePause() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.handle == nil {
		return p.state.Paused
	}
	next := !p.state.Paused
	var flag int32
	if next {
		flag = 1
	}
	if rc := mpvSetProperty(p.handle, "pause", mpvFormatFlag, unsafe.Pointer(&flag)); rc >= 0 {
		p.state.Paused = next
	}
	return p.state.Paused
}

func (p *mpvPlayer) Seek(deltaSec float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.handle == nil {
		return
	}
	cmd := []byte("seek\x00")
	val := append([]byte(strconv.FormatFloat(deltaSec, 'f', 3, 64)), 0)
	mode := []byte("relative\x00")
	args := [4]*byte{&cmd[0], &val[0], &mode[0], nil}
	_ = mpvCommand(p.handle, &args[0])
	runtime.KeepAlive(cmd)
	runtime.KeepAlive(val)
	runtime.KeepAlive(mode)
	runtime.KeepAlive(args)
}

func (p *mpvPlayer) SetVolume(vol float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if math.IsNaN(vol) || math.IsInf(vol, 0) {
		return
	}
	if vol < 0 {
		vol = 0
	}
	if vol > 150 {
		vol = 150
	}
	if p.handle != nil {
		v := vol
		if rc := mpvSetProperty(p.handle, "volume", mpvFormatDouble, unsafe.Pointer(&v)); rc >= 0 {
			p.state.Volume = vol
		}
	} else {
		p.state.Volume = vol
	}
}

func (p *mpvPlayer) SetSpeed(speed float64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if math.IsNaN(speed) || math.IsInf(speed, 0) {
		return
	}
	if speed < 0.25 {
		speed = 0.25
	}
	if speed > 4.0 {
		speed = 4.0
	}
	if p.handle != nil {
		s := speed
		if rc := mpvSetProperty(p.handle, "speed", mpvFormatDouble, unsafe.Pointer(&s)); rc >= 0 {
			p.state.Speed = speed
		}
	} else {
		p.state.Speed = speed
	}
}

func (p *mpvPlayer) State() editor.VideoState {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.drainEventsLocked()
	return p.state
}

func (p *mpvPlayer) drainEventsLocked() {
	if p.handle == nil {
		return
	}
	p.eventsDirty.Store(false)
	for {
		ev := mpvWaitEvent(p.handle, 0)
		if ev == nil || ev.EventID == mpvEventNone {
			break
		}
		switch ev.EventID {
		case mpvEventFileLoaded, mpvEventVideoReconfig:
			p.refreshPropsLocked()
		case mpvEventEndFile:
			if ev.Data != nil {
				ef := (*mpvEventEndFileData)(ev.Data)
				if ef.Reason == mpvEndFileReasonError && ef.Error < 0 {
					p.state.Error = mpvErr(ef.Error).Error()
				}
			}
		case mpvEventPropertyChange:
			if ev.Data == nil {
				continue
			}
			prop := (*mpvEventProperty)(ev.Data)
			name := cString(prop.Name)
			switch name {
			case "pause":
				if prop.Format == mpvFormatFlag && prop.Data != nil {
					p.state.Paused = *(*int32)(prop.Data) != 0
				}
			case "time-pos":
				if prop.Format == mpvFormatDouble && prop.Data != nil {
					p.state.Position = *(*float64)(prop.Data)
				}
			case "duration":
				if prop.Format == mpvFormatDouble && prop.Data != nil {
					p.state.Duration = *(*float64)(prop.Data)
				}
			case "volume":
				if prop.Format == mpvFormatDouble && prop.Data != nil {
					p.state.Volume = *(*float64)(prop.Data)
				}
			case "speed":
				if prop.Format == mpvFormatDouble && prop.Data != nil {
					p.state.Speed = *(*float64)(prop.Data)
				}
			case "width":
				if prop.Format == mpvFormatInt64 && prop.Data != nil {
					p.state.Width = int(*(*int64)(prop.Data))
				}
			case "height":
				if prop.Format == mpvFormatInt64 && prop.Data != nil {
					p.state.Height = int(*(*int64)(prop.Data))
				}
			}
		}
	}
}

func (p *mpvPlayer) refreshPropsLocked() {
	if p.handle == nil {
		return
	}
	var w, h int64
	if mpvGetProperty(p.handle, "width", mpvFormatInt64, unsafe.Pointer(&w)) >= 0 {
		p.state.Width = int(w)
	}
	if mpvGetProperty(p.handle, "height", mpvFormatInt64, unsafe.Pointer(&h)) >= 0 {
		p.state.Height = int(h)
	}
	var dur float64
	if mpvGetProperty(p.handle, "duration", mpvFormatDouble, unsafe.Pointer(&dur)) >= 0 {
		p.state.Duration = dur
	}
}

func (p *mpvPlayer) renderToBufferLocked(w, h int) bool {
	if p.rctx == nil || w <= 0 || h <= 0 {
		return false
	}
	needSize := w * h * 4
	if cap(p.buf) < needSize {
		p.buf = make([]byte, needSize)
	} else {
		p.buf = p.buf[:needSize]
	}

	swSize := [2]int32{int32(w), int32(h)}
	swFmt := []byte("rgb0\x00")
	swStride := uintptr(w * 4)
	params := []mpvRenderParam{
		{Type: mpvRenderParamSWSize, Data: unsafe.Pointer(&swSize[0])},
		{Type: mpvRenderParamSWFormat, Data: unsafe.Pointer(&swFmt[0])},
		{Type: mpvRenderParamSWStride, Data: unsafe.Pointer(&swStride)},
		{Type: mpvRenderParamSWPointer, Data: unsafe.Pointer(&p.buf[0])},
		{Type: mpvRenderParamInvalid, Data: nil},
	}
	rc := mpvRenderContextRender(p.rctx, &params[0])
	runtime.KeepAlive(swSize)
	runtime.KeepAlive(swFmt)
	runtime.KeepAlive(swStride)
	runtime.KeepAlive(params)
	return rc >= 0
}

func (p *mpvPlayer) renderVideoFrame(ren *sdlRenderer, vp editor.VideoPlacement, cellW, cellH int) (*sdlTexture, sdlFRect, sdlFRect, bool) {
	if ren == nil || vp.Path == "" || vp.CellW <= 0 || vp.CellH <= 0 || vp.ClipW <= 0 || vp.ClipH <= 0 || cellW <= 0 || cellH <= 0 {
		return nil, sdlFRect{}, sdlFRect{}, false
	}

	p.mu.Lock()
	defer p.mu.Unlock()

	if p.state.Path != vp.Path || p.handle == nil || p.rctx == nil {
		p.mu.Unlock()
		err := p.Open(vp.Path)
		p.mu.Lock()
		if err != nil {
			return nil, sdlFRect{}, sdlFRect{}, false
		}
	}

	p.drainEventsLocked()

	targetW := vp.CellW * cellW
	targetH := vp.CellH * cellH
	if targetW < 16 {
		targetW = 16
	}
	if targetH < 16 {
		targetH = 16
	}

	sizeChanged := false
	if p.tex == nil || p.texW != targetW || p.texH != targetH {
		if p.tex != nil {
			sdlDestroyTexture(p.tex)
			p.tex = nil
		}
		tex := sdlCreateTexture(ren, sdlPixelFormatRGBA32, sdlTextureAccessStreaming, int32(targetW), int32(targetH))
		if tex == nil {
			return nil, sdlFRect{}, sdlFRect{}, false
		}
		sdlSetTextureBlendMode(tex, sdlBlendModeNone)
		sdlSetTextureScaleMode(tex, sdlScaleModeLinear)
		p.tex = tex
		p.texW = targetW
		p.texH = targetH
		sizeChanged = true
	}

	if p.frameDirty.Swap(false) || sizeChanged || !p.hasFrame {
		flags := mpvRenderContextUpdate(p.rctx)
		if (flags&mpvRenderUpdateFrame) != 0 || sizeChanged || !p.hasFrame {
			if p.renderToBufferLocked(targetW, targetH) {
				if sdlUpdateTexture(p.tex, nil, unsafe.Pointer(&p.buf[0]), int32(targetW*4)) {
					p.hasFrame = true
				}
			}
		}
	}

	if !p.hasFrame || p.tex == nil {
		return nil, sdlFRect{}, sdlFRect{}, false
	}

	targetRect := sdlFRect{
		X: float32(vp.CellX * cellW),
		Y: float32(vp.CellY * cellH),
		W: float32(vp.CellW * cellW),
		H: float32(vp.CellH * cellH),
	}
	clipRect := sdlFRect{
		X: float32(vp.ClipX * cellW),
		Y: float32(vp.ClipY * cellH),
		W: float32(vp.ClipW * cellW),
		H: float32(vp.ClipH * cellH),
	}
	src, dst, ok := computeClippedVideoRects(p.texW, p.texH, targetRect, clipRect)
	if !ok {
		return nil, sdlFRect{}, sdlFRect{}, false
	}
	return p.tex, src, dst, true
}

func computeClippedVideoRects(texW, texH int, targetRect, clipRect sdlFRect) (src, dst sdlFRect, ok bool) {
	if texW <= 0 || texH <= 0 || targetRect.W <= 0 || targetRect.H <= 0 || clipRect.W <= 0 || clipRect.H <= 0 {
		return sdlFRect{}, sdlFRect{}, false
	}
	ix0 := targetRect.X
	if clipRect.X > ix0 {
		ix0 = clipRect.X
	}
	iy0 := targetRect.Y
	if clipRect.Y > iy0 {
		iy0 = clipRect.Y
	}
	ix1 := targetRect.X + targetRect.W
	if clipRect.X+clipRect.W < ix1 {
		ix1 = clipRect.X + clipRect.W
	}
	iy1 := targetRect.Y + targetRect.H
	if clipRect.Y+clipRect.H < iy1 {
		iy1 = clipRect.Y + clipRect.H
	}
	if ix1 <= ix0 || iy1 <= iy0 {
		return sdlFRect{}, sdlFRect{}, false
	}

	srcX0 := (ix0 - targetRect.X) / targetRect.W * float32(texW)
	srcY0 := (iy0 - targetRect.Y) / targetRect.H * float32(texH)
	srcX1 := (ix1 - targetRect.X) / targetRect.W * float32(texW)
	srcY1 := (iy1 - targetRect.Y) / targetRect.H * float32(texH)

	src = sdlFRect{X: srcX0, Y: srcY0, W: srcX1 - srcX0, H: srcY1 - srcY0}
	dst = sdlFRect{X: ix0, Y: iy0, W: ix1 - ix0, H: iy1 - iy0}
	if src.W <= 0 || src.H <= 0 || dst.W <= 0 || dst.H <= 0 {
		return sdlFRect{}, sdlFRect{}, false
	}
	return src, dst, true
}
