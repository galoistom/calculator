package stdlib

import (
	"embed"
	"io/fs"
	"strings"
)

//go:embed *.scm types/*.scm expander/*.scm editor/*.scm editor/*.sbc
var embeddedFS embed.FS

type prefixedFS struct {
	inner fs.FS
}

func stripStdlibPrefix(name string) string {
	return strings.TrimPrefix(name, "stdlib/")
}

func (p prefixedFS) Open(name string) (fs.File, error) {
	return p.inner.Open(stripStdlibPrefix(name))
}

func (p prefixedFS) ReadFile(name string) ([]byte, error) {
	return fs.ReadFile(p.inner, stripStdlibPrefix(name))
}

// FS returns an fs.FS serving embedded stdlib/* files at "stdlib/..." paths.
func FS() fs.FS {
	return prefixedFS{inner: embeddedFS}
}
