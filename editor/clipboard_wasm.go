//go:build js && wasm

package editor

// WriteSystemClipboard returns ErrClipboardUnsupported on js/wasm.
func WriteSystemClipboard(_ string) error {
	return ErrClipboardUnsupported
}

// ReadSystemClipboard returns ErrClipboardUnsupported on js/wasm.
func ReadSystemClipboard() (string, error) {
	return "", ErrClipboardUnsupported
}
