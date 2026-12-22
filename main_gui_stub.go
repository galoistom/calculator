//go:build !gui && (!js || !wasm)

package main

import "fmt"

func runEditorGUI(_ []string, _, _ bool) error {
	return fmt.Errorf("GUI mode requires building with -tags gui (e.g., go build -tags gui -o calculator-gui .)")
}
