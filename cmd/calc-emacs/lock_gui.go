//go:build gui && (!js || !wasm)

package main

import "runtime"

func init() {
	// Lock the main goroutine onto OS thread M0 before any initialization or
	// Scheme/LSP goroutines can migrate it; macOS Cocoa/SDL3 requires video
	// initialization and event polling on M0.
	runtime.LockOSThread()
}
