//go:build linux && (!js || !wasm)

package scheme

import (
	"os"
	"strconv"
	"syscall"
)

func init() {
	SetReadable(readableLinux)
}

// A zero timeout polls a pipe or terminal without waiting for input.
func readableLinux(file *os.File) bool {
	if file == nil {
		return false
	}
	fd := int(file.Fd())
	var read syscall.FdSet
	if fd < 0 || fd/strconv.IntSize >= len(read.Bits) {
		return false
	}
	read.Bits[fd/strconv.IntSize] |= 1 << uint(fd%strconv.IntSize)
	n, err := syscall.Select(fd+1, &read, nil, nil, &syscall.Timeval{})
	return err == nil && n > 0
}
