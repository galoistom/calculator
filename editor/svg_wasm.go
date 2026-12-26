//go:build js && wasm

package editor

// RasterizeSVGBytes returns ErrSVGUnsupported on js/wasm.
func RasterizeSVGBytes(_ []byte, _ string, _, _ int, _ string) (int, int, error) {
	return 0, 0, ErrSVGUnsupported
}

// RasterizeSVGToPNG returns ErrSVGUnsupported on js/wasm.
func RasterizeSVGToPNG(_, _ string, _, _ int, _ string) (int, int, error) {
	return 0, 0, ErrSVGUnsupported
}
