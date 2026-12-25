//go:build !gui && (!js || !wasm)

package editorapp

import "fmt"

// HasGUI reports whether this binary includes the SDL3 GUI frontend.
const HasGUI = false

// RunGUI reports that the TUI-only slim build does not include the SDL3 GUI.
func RunGUI(_ EditorOptions) error {
	return fmt.Errorf("GUI mode requires building with -tags gui (use -nw / slim TUI build for terminal mode)")
}
