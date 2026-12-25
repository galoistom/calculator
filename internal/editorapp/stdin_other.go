//go:build (!linux && !darwin && !freebsd && !openbsd && !netbsd) || js || wasm

package editorapp

import "os"

func isClosedEmptyPipe(_ *os.File) bool { return false }
