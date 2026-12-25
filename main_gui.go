//go:build gui && (!js || !wasm)

package main

import (
	"runtime"

	"calculator/internal/editorapp"
)

func init() {
	// Lock the main goroutine onto OS thread M0 before any initialization or
	// Scheme/LSP goroutines can migrate it; macOS Cocoa/SDL3 requires video
	// initialization and event polling on M0.
	runtime.LockOSThread()
}

func runEditorGUI(args []string, opt, bootstrap bool) error {
	opts, err := editorapp.ParseEditorCLIArgs(args)
	if err != nil {
		return err
	}
	if opt {
		opts.Opt = true
	}
	if bootstrap {
		opts.Bootstrap = true
	}
	return editorapp.RunGUI(opts)
}
