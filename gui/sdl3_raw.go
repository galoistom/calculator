//go:build gui && (linux || darwin || freebsd)

package gui

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Minimal SDL3 ABI types used by the GUI frontend (zero CGO, ~34 bound symbols).
type (
	Scancode uint32
	Keycode  uint32
	Keymod   uint16

	sdlEventType        uint32
	sdlWindowID         uint32
	sdlDisplayID        uint32
	sdlKeyboardID       uint32
	sdlMouseID          uint32
	sdlMouseButtonFlags uint32
	sdlMouseWheelDir    uint32
	sdlBlendMode        uint32
	sdlScaleMode        int32
	sdlPixelFormat      uint32
	sdlTextureAccess    int32
	sdlWindowFlags      uint64
	sdlInitFlags        uint32

	sdlWindow   struct{}
	sdlRenderer struct{}
	sdlTexture  struct{}

	sdlRect struct {
		X, Y, W, H int32
	}
	sdlFRect struct {
		X, Y, W, H float32
	}
	sdlFPoint struct {
		X, Y float32
	}
	sdlFColor struct {
		R, G, B, A float32
	}
	sdlVertex struct {
		Position sdlFPoint
		Color    sdlFColor
		TexCoord sdlFPoint
	}

	sdlEvent struct {
		Type sdlEventType
		data [124]byte
	}

	sdlKeyboardEvent struct {
		Type      sdlEventType
		reserved  uint32
		Timestamp uint64
		WindowID  sdlWindowID
		Which     sdlKeyboardID
		Scancode  Scancode
		Key       Keycode
		Mod       Keymod
		Raw       uint16
		Down      bool
		Repeat    bool
	}

	sdlTextEditingEventRaw struct {
		Type      sdlEventType
		reserved  uint32
		Timestamp uint64
		WindowID  sdlWindowID
		Text      *byte
		Start     int32
		Length    int32
	}

	sdlTextEditingEvent struct {
		Text   string
		Start  int32
		Length int32
	}

	sdlTextInputEventRaw struct {
		Type      sdlEventType
		reserved  uint32
		Timestamp uint64
		WindowID  sdlWindowID
		Text      *byte
	}

	sdlMouseMotionEvent struct {
		Type      sdlEventType
		reserved  uint32
		Timestamp uint64
		WindowID  sdlWindowID
		Which     sdlMouseID
		State     sdlMouseButtonFlags
		X, Y      float32
		Xrel      float32
		Yrel      float32
	}

	sdlMouseButtonEvent struct {
		Type      sdlEventType
		reserved  uint32
		Timestamp uint64
		WindowID  sdlWindowID
		Which     sdlMouseID
		Button    uint8
		Down      bool
		Clicks    uint8
		padding   uint8
		X, Y      float32
	}

	sdlMouseWheelEvent struct {
		Type      sdlEventType
		reserved  uint32
		Timestamp uint64
		WindowID  sdlWindowID
		Which     sdlMouseID
		X, Y      float32
		Direction sdlMouseWheelDir
		MouseX    float32
		MouseY    float32
		IntegerX  int32
		IntegerY  int32
	}

	sdlDropEventRaw struct {
		Type      sdlEventType
		reserved  uint32
		Timestamp uint64
		WindowID  sdlWindowID
		X, Y      float32
		Source    *byte
		Data      *byte
	}
)

const (
	sdlInitVideo              sdlInitFlags   = 0x00000020
	sdlHintRenderVSync                       = "SDL_RENDER_VSYNC"
	sdlWindowHidden           sdlWindowFlags = 0x0000000000000008
	sdlWindowResizable        sdlWindowFlags = 0x0000000000000020
	sdlWindowHighPixelDensity sdlWindowFlags = 0x0000000000002000

	sdlPixelFormatRGBA32      sdlPixelFormat   = 376840196
	sdlTextureAccessStatic    sdlTextureAccess = 0
	sdlTextureAccessStreaming sdlTextureAccess = 1
	sdlBlendModeBlend         sdlBlendMode     = 0x00000001
	sdlScaleModeNearest       sdlScaleMode     = 0

	sdlMouseWheelFlipped sdlMouseWheelDir    = 1
	sdlButtonLeft        sdlMouseButtonFlags = 1
	sdlButtonMiddle      sdlMouseButtonFlags = 2
	sdlButtonRight       sdlMouseButtonFlags = 3
	sdlButtonLMask       sdlMouseButtonFlags = 1 << (sdlButtonLeft - 1)

	sdlEventQuit                      sdlEventType = 256
	sdlEventWindowResized             sdlEventType = 518
	sdlEventWindowPixelSizeChanged    sdlEventType = 519
	sdlEventWindowFocusGained         sdlEventType = 526
	sdlEventWindowFocusLost           sdlEventType = 527
	sdlEventWindowCloseRequested      sdlEventType = 528
	sdlEventWindowDisplayChanged      sdlEventType = 531
	sdlEventWindowDisplayScaleChanged sdlEventType = 532
	sdlEventKeyDown                   sdlEventType = 768
	sdlEventKeyUp                     sdlEventType = 769
	sdlEventTextEditing               sdlEventType = 770
	sdlEventTextInput                 sdlEventType = 771
	sdlEventMouseMotion               sdlEventType = 1024
	sdlEventMouseButtonDown           sdlEventType = 1025
	sdlEventMouseButtonUp             sdlEventType = 1026
	sdlEventMouseWheel                sdlEventType = 1027
	sdlEventDropFile                  sdlEventType = 4096
	sdlEventRenderTargetsReset        sdlEventType = 8192
	sdlEventRenderDeviceReset         sdlEventType = 8193
	sdlEventUser                      sdlEventType = 32768

	KmodLShift Keymod = 0x0001
	KmodRShift Keymod = 0x0002
	KmodLCtrl  Keymod = 0x0040
	KmodRCtrl  Keymod = 0x0080
	KmodLAlt   Keymod = 0x0100
	KmodRAlt   Keymod = 0x0200
	KmodLGUI   Keymod = 0x0400
	KmodRGUI   Keymod = 0x0800
	KmodMode   Keymod = 0x4000
	KmodCtrl   Keymod = KmodLCtrl | KmodRCtrl
	KmodShift  Keymod = KmodLShift | KmodRShift
	KmodAlt    Keymod = KmodLAlt | KmodRAlt
	KmodGUI    Keymod = KmodLGUI | KmodRGUI

	KeyPlus Keycode = 0x0000002b

	ScancodeA            Scancode = 4
	ScancodeC            Scancode = 6
	ScancodeE            Scancode = 8
	ScancodeQ            Scancode = 20
	ScancodeV            Scancode = 25
	ScancodeX            Scancode = 27
	ScancodeZ            Scancode = 29
	Scancode1            Scancode = 30
	Scancode2            Scancode = 31
	Scancode3            Scancode = 32
	Scancode4            Scancode = 33
	Scancode5            Scancode = 34
	Scancode6            Scancode = 35
	Scancode7            Scancode = 36
	Scancode8            Scancode = 37
	Scancode9            Scancode = 38
	Scancode0            Scancode = 39
	ScancodeReturn       Scancode = 40
	ScancodeEscape       Scancode = 41
	ScancodeBackspace    Scancode = 42
	ScancodeTab          Scancode = 43
	ScancodeSpace        Scancode = 44
	ScancodeMinus        Scancode = 45
	ScancodeEquals       Scancode = 46
	ScancodeLeftBracket  Scancode = 47
	ScancodeRightBracket Scancode = 48
	ScancodeBackslash    Scancode = 49
	ScancodeNonUSHash    Scancode = 50
	ScancodeSemicolon    Scancode = 51
	ScancodeApostrophe   Scancode = 52
	ScancodeGrave        Scancode = 53
	ScancodeComma        Scancode = 54
	ScancodePeriod       Scancode = 55
	ScancodeSlash        Scancode = 56
	ScancodeF1           Scancode = 58
	ScancodeF2           Scancode = 59
	ScancodeF3           Scancode = 60
	ScancodeF4           Scancode = 61
	ScancodeF5           Scancode = 62
	ScancodeF6           Scancode = 63
	ScancodeF7           Scancode = 64
	ScancodeF8           Scancode = 65
	ScancodeF9           Scancode = 66
	ScancodeF10          Scancode = 67
	ScancodeF11          Scancode = 68
	ScancodeF12          Scancode = 69
	ScancodeInsert       Scancode = 73
	ScancodeHome         Scancode = 74
	ScancodePageUp       Scancode = 75
	ScancodeDelete       Scancode = 76
	ScancodeEnd          Scancode = 77
	ScancodePageDown     Scancode = 78
	ScancodeRight        Scancode = 79
	ScancodeLeft         Scancode = 80
	ScancodeDown         Scancode = 81
	ScancodeUp           Scancode = 82
	ScancodeKPEnter      Scancode = 88
)

var (
	sdlLoadMu sync.Mutex
	sdlLoaded bool

	sdlSetHint                 func(name, value string) bool
	sdlInit                    func(flags sdlInitFlags) bool
	sdlQuit                    func()
	sdlGetError                func() string
	sdlFree                    func(mem unsafe.Pointer)
	sdlCreateWindowAndRenderer func(title string, w, h int32, flags sdlWindowFlags, win **sdlWindow, ren **sdlRenderer) bool
	sdlDestroyWindow           func(win *sdlWindow)
	sdlDestroyRenderer         func(ren *sdlRenderer)
	sdlSetRenderVSync          func(ren *sdlRenderer, vsync int32) bool
	sdlSetRenderDrawBlendMode  func(ren *sdlRenderer, mode sdlBlendMode) bool
	sdlSetRenderDrawColor      func(ren *sdlRenderer, r, g, b, a uint8) bool
	sdlRenderClear             func(ren *sdlRenderer) bool
	sdlRenderRect              func(ren *sdlRenderer, rect *sdlFRect) bool
	sdlRenderFillRect          func(ren *sdlRenderer, rect *sdlFRect) bool
	sdlRenderGeometry          func(ren *sdlRenderer, tex *sdlTexture, verts *sdlVertex, numVerts int32, indices *int32, numIndices int32) bool
	sdlRenderTexture           func(ren *sdlRenderer, tex *sdlTexture, src, dst *sdlFRect) bool
	sdlRenderPresent           func(ren *sdlRenderer) bool
	sdlCreateTexture           func(ren *sdlRenderer, format sdlPixelFormat, access sdlTextureAccess, w, h int32) *sdlTexture
	sdlDestroyTexture          func(tex *sdlTexture)
	sdlSetTextureBlendMode     func(tex *sdlTexture, mode sdlBlendMode) bool
	sdlSetTextureScaleMode     func(tex *sdlTexture, mode sdlScaleMode) bool
	sdlSetTextureColorMod      func(tex *sdlTexture, r, g, b uint8) bool
	sdlSetTextureAlphaMod      func(tex *sdlTexture, alpha uint8) bool
	sdlUpdateTexture           func(tex *sdlTexture, rect *sdlRect, pixels unsafe.Pointer, pitch int32) bool
	sdlGetWindowSize           func(win *sdlWindow, w, h *int32) bool
	sdlGetWindowSizeInPixels   func(win *sdlWindow, w, h *int32) bool
	sdlGetWindowPixelDensity   func(win *sdlWindow) float32
	sdlGetWindowDisplayScale   func(win *sdlWindow) float32
	sdlGetPrimaryDisplay       func() sdlDisplayID
	sdlGetDisplayForWindow     func(win *sdlWindow) sdlDisplayID
	sdlGetDisplayUsableBounds  func(displayID sdlDisplayID, rect *sdlRect) bool
	sdlGetDisplayBounds        func(displayID sdlDisplayID, rect *sdlRect) bool
	sdlGetDisplayContentScale  func(displayID sdlDisplayID) float32
	sdlSetWindowSize           func(win *sdlWindow, w, h int32) bool
	sdlSetWindowPosition       func(win *sdlWindow, x, y int32) bool
	sdlSyncWindow              func(win *sdlWindow) bool
	sdlShowWindow              func(win *sdlWindow) bool
	sdlStartTextInput          func(win *sdlWindow) bool
	sdlStopTextInput           func(win *sdlWindow) bool
	sdlSetTextInputArea        func(win *sdlWindow, rect *sdlRect, cursor int32) bool
	sdlWaitEvent               func(ev *sdlEvent) bool
	sdlWaitEventTimeout        func(ev *sdlEvent, timeoutMS int32) bool
	sdlPollEvent               func(ev *sdlEvent) bool
	sdlPushEvent               func(ev *sdlEvent) bool
	sdlGetModState             func() Keymod
	sdlSetClipboardText        func(text string) bool
	sdlGetClipboardTextRaw     func() *byte
)

func sdlLastErr() error {
	if sdlGetError != nil {
		if msg := sdlGetError(); msg != "" {
			return errors.New(msg)
		}
	}
	return errors.New("SDL3 error")
}

func cString(p *byte) string {
	if p == nil {
		return ""
	}
	n := 0
	for *(*byte)(unsafe.Add(unsafe.Pointer(p), n)) != 0 {
		n++
	}
	if n == 0 {
		return ""
	}
	return string(unsafe.Slice(p, n))
}

func sdlGetClipboardText() (string, error) {
	p := sdlGetClipboardTextRaw()
	if p == nil {
		return "", sdlLastErr()
	}
	defer sdlFree(unsafe.Pointer(p))
	return cString(p), nil
}

func (e *sdlEvent) keyboard() *sdlKeyboardEvent {
	return (*sdlKeyboardEvent)(unsafe.Pointer(e))
}

func (e *sdlEvent) textEditing() sdlTextEditingEvent {
	raw := (*sdlTextEditingEventRaw)(unsafe.Pointer(e))
	return sdlTextEditingEvent{
		Text:   cString(raw.Text),
		Start:  raw.Start,
		Length: raw.Length,
	}
}

func (e *sdlEvent) textInput() string {
	raw := (*sdlTextInputEventRaw)(unsafe.Pointer(e))
	return cString(raw.Text)
}

func (e *sdlEvent) mouseMotion() *sdlMouseMotionEvent {
	return (*sdlMouseMotionEvent)(unsafe.Pointer(e))
}

func (e *sdlEvent) mouseButton() *sdlMouseButtonEvent {
	return (*sdlMouseButtonEvent)(unsafe.Pointer(e))
}

func (e *sdlEvent) mouseWheel() *sdlMouseWheelEvent {
	return (*sdlMouseWheelEvent)(unsafe.Pointer(e))
}

func (e *sdlEvent) dropFile() string {
	raw := (*sdlDropEventRaw)(unsafe.Pointer(e))
	return cString(raw.Data)
}

func bindSym(handle uintptr, name string, fptr any) error {
	sym, err := purego.Dlsym(handle, name)
	if err != nil {
		return fmt.Errorf("dlsym %s: %w", name, err)
	}
	purego.RegisterFunc(fptr, sym)
	return nil
}

func loadSDL3() error {
	sdlLoadMu.Lock()
	defer sdlLoadMu.Unlock()
	if sdlLoaded {
		return nil
	}

	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = append(candidates, bundledLibraryCandidates("libSDL3.dylib")...)
		candidates = append(candidates,
			"libSDL3.dylib",
			"/opt/homebrew/lib/libSDL3.dylib",
			"/usr/local/lib/libSDL3.dylib",
			"/opt/local/lib/libSDL3.dylib",
		)
	default:
		candidates = append(candidates, bundledLibraryCandidates("libSDL3.so.0", "libSDL3.so")...)
		candidates = append(candidates,
			"libSDL3.so.0",
			"/usr/lib/libSDL3.so.0",
			"/usr/lib64/libSDL3.so.0",
			"/usr/local/lib/libSDL3.so.0",
		)
	}

	var handle uintptr
	var lastErr error
	for _, p := range candidates {
		h, err := purego.Dlopen(p, purego.RTLD_NOW|purego.RTLD_GLOBAL)
		if err == nil {
			handle = h
			break
		}
		lastErr = err
	}
	if handle == 0 {
		hint := "install SDL3 (Linux: pacman -S sdl3 / apt install libsdl3-0; macOS: brew install sdl3)"
		if lastErr != nil {
			return fmt.Errorf("failed to load SDL3 library (%w); %s", lastErr, hint)
		}
		return fmt.Errorf("failed to locate SDL3 library; %s", hint)
	}

	bindings := []struct {
		name string
		fptr any
	}{
		{"SDL_SetHint", &sdlSetHint},
		{"SDL_Init", &sdlInit},
		{"SDL_Quit", &sdlQuit},
		{"SDL_GetError", &sdlGetError},
		{"SDL_free", &sdlFree},
		{"SDL_CreateWindowAndRenderer", &sdlCreateWindowAndRenderer},
		{"SDL_DestroyWindow", &sdlDestroyWindow},
		{"SDL_DestroyRenderer", &sdlDestroyRenderer},
		{"SDL_SetRenderVSync", &sdlSetRenderVSync},
		{"SDL_SetRenderDrawBlendMode", &sdlSetRenderDrawBlendMode},
		{"SDL_SetRenderDrawColor", &sdlSetRenderDrawColor},
		{"SDL_RenderClear", &sdlRenderClear},
		{"SDL_RenderRect", &sdlRenderRect},
		{"SDL_RenderFillRect", &sdlRenderFillRect},
		{"SDL_RenderGeometry", &sdlRenderGeometry},
		{"SDL_RenderTexture", &sdlRenderTexture},
		{"SDL_RenderPresent", &sdlRenderPresent},
		{"SDL_CreateTexture", &sdlCreateTexture},
		{"SDL_DestroyTexture", &sdlDestroyTexture},
		{"SDL_SetTextureBlendMode", &sdlSetTextureBlendMode},
		{"SDL_SetTextureScaleMode", &sdlSetTextureScaleMode},
		{"SDL_SetTextureColorMod", &sdlSetTextureColorMod},
		{"SDL_SetTextureAlphaMod", &sdlSetTextureAlphaMod},
		{"SDL_UpdateTexture", &sdlUpdateTexture},
		{"SDL_GetWindowSize", &sdlGetWindowSize},
		{"SDL_GetWindowSizeInPixels", &sdlGetWindowSizeInPixels},
		{"SDL_GetWindowPixelDensity", &sdlGetWindowPixelDensity},
		{"SDL_GetWindowDisplayScale", &sdlGetWindowDisplayScale},
		{"SDL_GetPrimaryDisplay", &sdlGetPrimaryDisplay},
		{"SDL_GetDisplayForWindow", &sdlGetDisplayForWindow},
		{"SDL_GetDisplayUsableBounds", &sdlGetDisplayUsableBounds},
		{"SDL_GetDisplayBounds", &sdlGetDisplayBounds},
		{"SDL_GetDisplayContentScale", &sdlGetDisplayContentScale},
		{"SDL_SetWindowSize", &sdlSetWindowSize},
		{"SDL_SetWindowPosition", &sdlSetWindowPosition},
		{"SDL_SyncWindow", &sdlSyncWindow},
		{"SDL_ShowWindow", &sdlShowWindow},
		{"SDL_StartTextInput", &sdlStartTextInput},
		{"SDL_StopTextInput", &sdlStopTextInput},
		{"SDL_SetTextInputArea", &sdlSetTextInputArea},
		{"SDL_WaitEvent", &sdlWaitEvent},
		{"SDL_WaitEventTimeout", &sdlWaitEventTimeout},
		{"SDL_PollEvent", &sdlPollEvent},
		{"SDL_PushEvent", &sdlPushEvent},
		{"SDL_GetModState", &sdlGetModState},
		{"SDL_SetClipboardText", &sdlSetClipboardText},
		{"SDL_GetClipboardText", &sdlGetClipboardTextRaw},
	}
	for _, b := range bindings {
		if err := bindSym(handle, b.name, b.fptr); err != nil {
			_ = purego.Dlclose(handle)
			return err
		}
	}

	sdlLoaded = true
	return nil
}
