//go:build js && wasm

package editorapp

import "context"

// WhichCommand always returns empty string on js/wasm.
func WhichCommand(_ string) string { return "" }

// ResolveMathPreviewBinary always returns empty string on js/wasm.
func ResolveMathPreviewBinary() string { return "" }

// MathPreviewDaemon is a clean stub on js/wasm where subprocess execution is unavailable.
type MathPreviewDaemon struct{}

// NewMathPreviewDaemon returns a stub daemon on js/wasm.
func NewMathPreviewDaemon(_ MathPreviewDaemonConfig) *MathPreviewDaemon {
	return &MathPreviewDaemon{}
}

// Restarts returns 0 on js/wasm.
func (*MathPreviewDaemon) Restarts() int { return 0 }

// Alive returns false on js/wasm.
func (*MathPreviewDaemon) Alive() bool { return false }

// Close is a no-op on js/wasm.
func (*MathPreviewDaemon) Close() error { return nil }

// RenderSVG returns ErrMathPreviewUnsupported on js/wasm.
func (*MathPreviewDaemon) RenderSVG(_ context.Context, _ MathPreviewRequest) (string, error) {
	return "", ErrMathPreviewUnsupported
}
