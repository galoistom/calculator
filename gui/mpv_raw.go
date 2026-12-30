//go:build gui && (linux || darwin || freebsd)

package gui

import (
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

type (
	mpvHandle        struct{}
	mpvRenderContext struct{}

	mpvFormat          int32
	mpvRenderParamType int32
	mpvEventID         int32
	mpvEndFileReason   int32

	mpvRenderParam struct {
		Type mpvRenderParamType
		Data unsafe.Pointer
	}

	mpvEvent struct {
		EventID       mpvEventID
		Error         int32
		ReplyUserdata uint64
		Data          unsafe.Pointer
	}

	mpvEventProperty struct {
		Name   *byte
		Format mpvFormat
		Data   unsafe.Pointer
	}

	mpvEventEndFileData struct {
		Reason                   mpvEndFileReason
		Error                    int32
		PlaylistEntryID          int64
		PlaylistInsertID         int64
		PlaylistInsertNumEntries int32
	}
)

const (
	mpvFormatNone   mpvFormat = 0
	mpvFormatString mpvFormat = 1
	mpvFormatFlag   mpvFormat = 3
	mpvFormatInt64  mpvFormat = 4
	mpvFormatDouble mpvFormat = 5

	mpvRenderParamInvalid         mpvRenderParamType = 0
	mpvRenderParamAPIType         mpvRenderParamType = 1
	mpvRenderParamAdvancedControl mpvRenderParamType = 10
	mpvRenderParamSWSize          mpvRenderParamType = 17
	mpvRenderParamSWFormat        mpvRenderParamType = 18
	mpvRenderParamSWStride        mpvRenderParamType = 19
	mpvRenderParamSWPointer       mpvRenderParamType = 20

	mpvRenderUpdateFrame uint64 = 1 << 0

	mpvEventNone            mpvEventID = 0
	mpvEventShutdown        mpvEventID = 1
	mpvEventEndFile         mpvEventID = 7
	mpvEventFileLoaded      mpvEventID = 8
	mpvEventVideoReconfig   mpvEventID = 17
	mpvEventPlaybackRestart mpvEventID = 21
	mpvEventPropertyChange  mpvEventID = 22

	mpvEndFileReasonError mpvEndFileReason = 4
)

var (
	mpvLoadMu sync.Mutex
	mpvLoaded bool

	mpvCreate                         func() *mpvHandle
	mpvInitialize                     func(ctx *mpvHandle) int32
	mpvDestroy                        func(ctx *mpvHandle)
	mpvTerminateDestroy               func(ctx *mpvHandle)
	mpvErrorString                    func(err int32) string
	mpvFree                           func(data unsafe.Pointer)
	mpvSetOptionString                func(ctx *mpvHandle, name, data string) int32
	mpvSetProperty                    func(ctx *mpvHandle, name string, format mpvFormat, data unsafe.Pointer) int32
	mpvSetPropertyString              func(ctx *mpvHandle, name, data string) int32
	mpvGetProperty                    func(ctx *mpvHandle, name string, format mpvFormat, data unsafe.Pointer) int32
	mpvObserveProperty                func(ctx *mpvHandle, replyUserdata uint64, name string, format mpvFormat) int32
	mpvCommand                        func(ctx *mpvHandle, args **byte) int32
	mpvWaitEvent                      func(ctx *mpvHandle, timeout float64) *mpvEvent
	mpvSetWakeupCallback              func(ctx *mpvHandle, cb uintptr, d uintptr)
	mpvRenderContextCreate            func(res **mpvRenderContext, mpv *mpvHandle, params *mpvRenderParam) int32
	mpvRenderContextSetUpdateCallback func(ctx *mpvRenderContext, cb uintptr, cbCtx uintptr)
	mpvRenderContextUpdate            func(ctx *mpvRenderContext) uint64
	mpvRenderContextRender            func(ctx *mpvRenderContext, params *mpvRenderParam) int32
	mpvRenderContextFree              func(ctx *mpvRenderContext)
)

func mpvErr(code int32) error {
	if code >= 0 {
		return nil
	}
	if mpvErrorString != nil {
		if msg := mpvErrorString(code); msg != "" {
			return fmt.Errorf("mpv: %s (%d)", msg, code)
		}
	}
	return fmt.Errorf("mpv error %d", code)
}

func loadLibmpv() error {
	mpvLoadMu.Lock()
	defer mpvLoadMu.Unlock()
	if mpvLoaded {
		return nil
	}

	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = append(candidates, bundledLibraryCandidates("libmpv.dylib", "libmpv.2.dylib")...)
		candidates = append(candidates,
			"libmpv.dylib",
			"libmpv.2.dylib",
			"/opt/homebrew/lib/libmpv.dylib",
			"/usr/local/lib/libmpv.dylib",
			"/opt/local/lib/libmpv.dylib",
		)
	default:
		candidates = append(candidates, bundledLibraryCandidates("libmpv.so.2", "libmpv.so")...)
		candidates = append(candidates,
			"libmpv.so.2",
			"libmpv.so",
			"/usr/lib/libmpv.so.2",
			"/usr/lib/libmpv.so",
			"/usr/lib64/libmpv.so.2",
			"/usr/local/lib/libmpv.so.2",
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
		hint := "install libmpv (Linux: apt install libmpv2 / pacman -S mpv; macOS: brew install mpv)"
		if lastErr != nil {
			return fmt.Errorf("failed to load libmpv library (%w); %s", lastErr, hint)
		}
		return fmt.Errorf("failed to locate libmpv library; %s", hint)
	}

	bindings := []struct {
		name string
		fptr any
	}{
		{"mpv_create", &mpvCreate},
		{"mpv_initialize", &mpvInitialize},
		{"mpv_destroy", &mpvDestroy},
		{"mpv_terminate_destroy", &mpvTerminateDestroy},
		{"mpv_error_string", &mpvErrorString},
		{"mpv_free", &mpvFree},
		{"mpv_set_option_string", &mpvSetOptionString},
		{"mpv_set_property", &mpvSetProperty},
		{"mpv_set_property_string", &mpvSetPropertyString},
		{"mpv_get_property", &mpvGetProperty},
		{"mpv_observe_property", &mpvObserveProperty},
		{"mpv_command", &mpvCommand},
		{"mpv_wait_event", &mpvWaitEvent},
		{"mpv_set_wakeup_callback", &mpvSetWakeupCallback},
		{"mpv_render_context_create", &mpvRenderContextCreate},
		{"mpv_render_context_set_update_callback", &mpvRenderContextSetUpdateCallback},
		{"mpv_render_context_update", &mpvRenderContextUpdate},
		{"mpv_render_context_render", &mpvRenderContextRender},
		{"mpv_render_context_free", &mpvRenderContextFree},
	}
	for _, b := range bindings {
		if err := bindSym(handle, b.name, b.fptr); err != nil {
			_ = purego.Dlclose(handle)
			return err
		}
	}

	mpvLoaded = true
	return nil
}
