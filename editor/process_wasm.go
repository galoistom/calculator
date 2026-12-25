//go:build js && wasm

package editor

import "time"

// AsyncProcess is a stub on js/wasm where subprocess execution is unavailable.
type AsyncProcess struct {
	id      int
	dir     string
	command string
}

// StartProcess returns ErrProcessUnsupported on js/wasm.
func StartProcess(id int, dir, command string, onEvent func(ProcessEvent)) (*AsyncProcess, error) {
	return nil, ErrProcessUnsupported
}

// ID returns the process identifier.
func (p *AsyncProcess) ID() int {
	if p == nil {
		return 0
	}
	return p.id
}

// Command returns the command string.
func (p *AsyncProcess) Command() string {
	if p == nil {
		return ""
	}
	return p.command
}

// Dir returns the working directory.
func (p *AsyncProcess) Dir() string {
	if p == nil {
		return ""
	}
	return p.dir
}

// Running always returns false on js/wasm.
func (p *AsyncProcess) Running() bool { return false }

// Kill is a no-op on js/wasm.
func (p *AsyncProcess) Kill() {}

// Wait returns ErrProcessUnsupported on js/wasm.
func (p *AsyncProcess) Wait() (int, error) { return -1, ErrProcessUnsupported }

// Events returns nil on js/wasm.
func (p *AsyncProcess) Events() <-chan ProcessEvent { return nil }

// RunShellCommand returns ErrProcessUnsupported on js/wasm.
func RunShellCommand(dir, command string, timeout time.Duration) (output string, exitCode int, err error) {
	return "", -1, ErrProcessUnsupported
}

func eshellCommandExists(string) bool { return false }

func eshellPathCommands() []string { return nil }

func eshellEnvNames() []string { return nil }

func prepareEshellCommand(cmd string) string { return cmd }

// StartEshellProcess delegates to StartProcess on WASM builds.
func StartEshellProcess(id int, dir, command string, onEvent func(ProcessEvent)) (*AsyncProcess, error) {
	return StartProcess(id, dir, command, onEvent)
}

// StartEshellProcessWithSize delegates to StartProcess on WASM builds.
func StartEshellProcessWithSize(id, _, _ int, dir, command string, onEvent func(ProcessEvent)) (*AsyncProcess, error) {
	return StartProcess(id, dir, command, onEvent)
}
