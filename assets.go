package main

import (
	"embed"

	"calculator/internal/scheme"
)

//go:embed stdlib/*.scm stdlib/types/*.scm stdlib/expander/*.scm stdlib/editor/*.scm stdlib/editor/*.sbc
var stdlibFS embed.FS

func init() {
	scheme.SetStdlibFS(stdlibFS)
	scheme.SetReadable(readable)
}
