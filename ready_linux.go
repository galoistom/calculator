package main

import (
	"os"
	"strconv"
	"syscall"
)

// A zero timeout polls a pipe or terminal without waiting for input.
func readable(file *os.File) bool {
	fd := int(file.Fd())
	var read syscall.FdSet
	if fd < 0 || fd/strconv.IntSize >= len(read.Bits) {
		return false
	}
	read.Bits[fd/strconv.IntSize] |= 1 << uint(fd%strconv.IntSize)
	n, err := syscall.Select(fd+1, &read, nil, nil, &syscall.Timeval{})
	return err == nil && n > 0
}
