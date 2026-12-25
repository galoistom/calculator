//go:build (linux || darwin) && !js && !wasm

package editor

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/unix"
)

const ptySupported = true

func configurePTYCommand(cmd *exec.Cmd, slave *os.File) {
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid:  true,
		Setctty: true,
		Ctty:    0,
	}
}

func isPTYEOF(err error) bool {
	return err != nil && (errors.Is(err, io.EOF) || errors.Is(err, syscall.EIO) || errors.Is(err, unix.EIO))
}

type ptyProbeResponder struct {
	dsrCount int
	daCount  int
	oscCount int
}

// handleChunk answers common terminal queries (DSR ESC[6n, DA ESC[c, OSC 10/11 theme probes)
// on the PTY master so tools like fastfetch/bat do not stall waiting for responses.
func (r *ptyProbeResponder) handleChunk(master *os.File, chunk []byte) {
	if master == nil || !bytes.ContainsRune(chunk, 0x1b) {
		return
	}
	if r.dsrCount < 16 {
		if bytes.Contains(chunk, []byte("\x1b[6n")) {
			_, _ = master.Write([]byte("\x1b[24;1R"))
			r.dsrCount++
		}
		if bytes.Contains(chunk, []byte("\x1b[5n")) {
			_, _ = master.Write([]byte("\x1b[0n"))
			r.dsrCount++
		}
	}
	if r.daCount < 8 {
		if bytes.Contains(chunk, []byte("\x1b[>c")) || bytes.Contains(chunk, []byte("\x1b[>0c")) {
			_, _ = master.Write([]byte("\x1b[>1;10;0c"))
			r.daCount++
		}
		if bytes.Contains(chunk, []byte("\x1b[c")) || bytes.Contains(chunk, []byte("\x1b[0c")) {
			_, _ = master.Write([]byte("\x1b[?64;1c"))
			r.daCount++
		}
	}
	if r.oscCount < 8 {
		if bytes.Contains(chunk, []byte("\x1b]10;?")) {
			_, _ = master.Write([]byte("\x1b]10;rgb:f8f8/f8f8/f2f2\x07"))
			r.oscCount++
		}
		if bytes.Contains(chunk, []byte("\x1b]11;?")) {
			_, _ = master.Write([]byte("\x1b]11;rgb:2828/2a2a/3636\x07"))
			r.oscCount++
		}
	}
}
