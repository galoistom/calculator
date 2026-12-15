//go:build !linux

package main

import "os"

// Without a platform poller, only report buffered data and finite files.
func readable(*os.File) bool { return false }
