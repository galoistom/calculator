//go:build (linux || darwin || freebsd || openbsd || netbsd) && !js && !wasm

package editorapp

import (
	"os"

	"golang.org/x/sys/unix"
)

func isClosedEmptyPipe(f *os.File) bool {
	if f == nil {
		return false
	}
	pfd := []unix.PollFd{{Fd: int32(f.Fd()), Events: unix.POLLIN}}
	n, err := unix.Poll(pfd, 0)
	if err != nil || n <= 0 {
		return false
	}
	return (pfd[0].Revents&unix.POLLIN) == 0 && (pfd[0].Revents&(unix.POLLHUP|unix.POLLERR)) != 0
}
