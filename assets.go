package main

import (
	"calculator/internal/scheme"
	"calculator/stdlib"
)

func init() {
	scheme.SetStdlibFS(stdlib.FS())
	scheme.SetReadable(readable)
}
