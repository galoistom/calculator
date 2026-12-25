//go:build (!linux && !darwin) || js || wasm

package editor

import (
	"io"
	"os"
	"os/exec"
)

const ptySupported = false

func openPTY(_, _ int) (*os.File, *os.File, error) {
	return nil, nil, os.ErrInvalid
}

func configurePTYCommand(_ *exec.Cmd, _ *os.File) {}

func isPTYEOF(err error) bool { return err == io.EOF }

type ptyProbeResponder struct{}

func (*ptyProbeResponder) handleChunk(_ *os.File, _ []byte) {}
