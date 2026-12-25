//go:build !js || !wasm

package editor

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

// AsyncProcess represents a background shell command streaming merged stdout+stderr.
type AsyncProcess struct {
	id      int
	dir     string
	command string

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	running  bool
	exitCode int
	err      error

	doneCh chan struct{}
	events chan ProcessEvent
}

// StartProcess launches command via the platform shell ("sh -c" on Unix, "cmd /C"
// on Windows) in dir with merged stdout+stderr streaming. Chunks and the final
// completion ProcessEvent are delivered in order to onEvent (if non-nil) and the
// channel returned by Events().
func StartProcess(id int, dir, command string, onEvent func(ProcessEvent)) (*AsyncProcess, error) {
	ctx, cancel := context.WithCancel(context.Background())

	cmd, resolvedDir := buildShellCommand(ctx, dir, command)

	pr, pw, err := os.Pipe()
	if err != nil {
		cancel()
		return nil, err
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	startTime := time.Now()
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		cancel()
		return nil, err
	}
	// Close the write end in the parent so EOF arrives as soon as the child process group exits.
	_ = pw.Close()

	p := &AsyncProcess{
		id:      id,
		dir:     resolvedDir,
		command: command,
		ctx:     ctx,
		cancel:  cancel,
		running: true,
		doneCh:  make(chan struct{}),
		events:  make(chan ProcessEvent, 256),
	}

	go p.run(cmd, pr, startTime, onEvent)
	return p, nil
}

func (p *AsyncProcess) run(cmd *exec.Cmd, pr *os.File, startTime time.Time, onEvent func(ProcessEvent)) {
	defer close(p.doneCh)
	defer close(p.events)
	defer p.cancel()

	// Wait for process exit in parallel so that if a detached grandchild keeps the
	// pipe open after cancellation, we can close pr after a short grace window.
	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	// Stream merged stdout+stderr chunks until EOF.
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		buf := make([]byte, 4096)
		for {
			n, rErr := pr.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				ev := ProcessEvent{
					ID:    p.id,
					Chunk: chunk,
				}
				p.emitEvent(ev, onEvent, false)
			}
			if rErr != nil {
				return
			}
		}
	}()

	var waitErr error
	select {
	case <-readDone:
		waitErr = <-waitCh
	case waitErr = <-waitCh:
		drainPipeOrCancel(p.ctx, pr, readDone)
	}
	_ = pr.Close()

	exitCode, finalErr := classifyWaitResult(p.ctx.Err(), waitErr)
	dur := time.Since(startTime)

	p.mu.Lock()
	p.running = false
	p.exitCode = exitCode
	p.err = finalErr
	p.mu.Unlock()

	p.emitEvent(ProcessEvent{
		ID:       p.id,
		Done:     true,
		ExitCode: exitCode,
		Err:      finalErr,
		Duration: dur,
	}, onEvent, true)
}

func (p *AsyncProcess) emitEvent(ev ProcessEvent, onEvent func(ProcessEvent), isFinal bool) {
	if onEvent != nil {
		onEvent(ev)
		select {
		case p.events <- ev:
		default:
			if isFinal {
				// Make room so any consumer awaiting Done on Events() still receives it.
				select {
				case <-p.events:
				default:
				}
				select {
				case p.events <- ev:
				default:
				}
			}
		}
		return
	}
	if isFinal {
		select {
		case p.events <- ev:
		default:
			select {
			case <-p.events:
			default:
			}
			select {
			case p.events <- ev:
			default:
			}
		}
		return
	}
	select {
	case p.events <- ev:
	case <-p.ctx.Done():
	}
}

// ID returns the caller-assigned process identifier.
func (p *AsyncProcess) ID() int {
	if p == nil {
		return 0
	}
	return p.id
}

// Command returns the command string passed to StartProcess.
func (p *AsyncProcess) Command() string {
	if p == nil {
		return ""
	}
	return p.command
}

// Dir returns the working directory used by the process.
func (p *AsyncProcess) Dir() string {
	if p == nil {
		return ""
	}
	return p.dir
}

// Running reports whether the process is still running.
func (p *AsyncProcess) Running() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	r := p.running
	p.mu.Unlock()
	return r
}

// Kill cancels the process context and terminates the child process (and its
// process group on Unix) so child pipelines do not hang.
func (p *AsyncProcess) Kill() {
	if p == nil {
		return
	}
	p.cancel()
}

// Wait blocks until the process exits and all event callbacks have returned, then
// returns the exit code and error.
func (p *AsyncProcess) Wait() (int, error) {
	if p == nil {
		return -1, os.ErrInvalid
	}
	<-p.doneCh
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.exitCode, p.err
}

// Events returns the read-only channel of streamed ProcessEvents. It is closed after
// the final Done event.
func (p *AsyncProcess) Events() <-chan ProcessEvent {
	if p == nil {
		return nil
	}
	return p.events
}

// RunShellCommand executes command synchronously in dir with merged stdout+stderr and
// an optional timeout (timeout <= 0 means no timeout).
func RunShellCommand(dir, command string, timeout time.Duration) (output string, exitCode int, err error) {
	ctx := context.Background()
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd, _ := buildShellCommand(ctx, dir, command)

	pr, pw, err := os.Pipe()
	if err != nil {
		return "", -1, err
	}
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		return "", -1, err
	}
	_ = pw.Close()

	var buf bytes.Buffer
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		_, _ = io.Copy(&buf, pr)
	}()

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	select {
	case <-readDone:
		waitErr = <-waitCh
	case waitErr = <-waitCh:
		drainPipeOrCancel(ctx, pr, readDone)
	}
	_ = pr.Close()

	exitCode, finalErr := classifyWaitResult(ctx.Err(), waitErr)
	return buf.String(), exitCode, finalErr
}

// drainPipeOrCancel waits for pipe EOF after cmd.Wait() returns, while still
// honoring subsequent context cancellation or timeout (e.g. if a background
// child outlives the shell and keeps stdout/stderr open).
func drainPipeOrCancel(ctx context.Context, pr *os.File, readDone <-chan struct{}) {
	select {
	case <-readDone:
		return
	default:
	}
	select {
	case <-readDone:
		return
	case <-ctx.Done():
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-readDone:
			timer.Stop()
		case <-timer.C:
			_ = pr.Close()
			<-readDone
		}
	}
}

func buildShellCommand(ctx context.Context, dir, command string) (*exec.Cmd, string) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
		configureUnixProcessGroup(cmd)
	}

	resolvedDir := ""
	if dir != "" {
		resolvedDir = ExpandUserPath(dir)
		cmd.Dir = resolvedDir
	}

	cmd.Env = processEnvWithTerm(os.Environ())
	cmd.Cancel = func() error {
		return terminateCommand(cmd)
	}
	cmd.WaitDelay = 200 * time.Millisecond
	return cmd, resolvedDir
}

func processEnvWithTerm(base []string) []string {
	for _, kv := range base {
		if strings.HasPrefix(kv, "TERM=") && len(kv) > len("TERM=") {
			return base
		}
	}
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if !strings.HasPrefix(kv, "TERM=") {
			out = append(out, kv)
		}
	}
	out = append(out, "TERM=xterm-256color")
	return out
}

// configureUnixProcessGroup starts the child in a new session so it becomes its
// own process group leader (for group kill via -pid) and detaches from the editor's
// controlling /dev/tty, preventing background-group SIGTTIN/SIGTTOU stops when
// tools like fastfetch probe the terminal. Uses reflection so this file compiles
// cleanly across both Unix and Windows under a single !js || !wasm tag.
func configureUnixProcessGroup(cmd *exec.Cmd) {
	attr := &syscall.SysProcAttr{}
	v := reflect.ValueOf(attr).Elem()
	if f := v.FieldByName("Setsid"); f.IsValid() && f.CanSet() && f.Kind() == reflect.Bool {
		f.SetBool(true)
	} else if f := v.FieldByName("Setpgid"); f.IsValid() && f.CanSet() && f.Kind() == reflect.Bool {
		f.SetBool(true)
	}
	cmd.SysProcAttr = attr
}

func terminateCommand(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if runtime.GOOS != "windows" {
		pid := cmd.Process.Pid
		if pid > 1 {
			if pg, err := os.FindProcess(-pid); err == nil {
				if sigErr := pg.Signal(os.Kill); sigErr == nil || errors.Is(sigErr, os.ErrProcessDone) {
					return nil
				}
			}
		}
	}
	err := cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func classifyWaitResult(ctxErr, waitErr error) (exitCode int, err error) {
	if waitErr == nil && ctxErr == nil {
		return 0, nil
	}
	exitCode = -1
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		exitCode = exitErr.ExitCode()
	}
	if ctxErr != nil {
		if waitErr != nil {
			return exitCode, errors.Join(ctxErr, waitErr)
		}
		return exitCode, ctxErr
	}
	return exitCode, waitErr
}

type eshellCmdCacheEntry struct {
	exists bool
	at     time.Time
}

var (
	eshellCmdCacheMu sync.Mutex
	eshellCmdCache   = make(map[string]eshellCmdCacheEntry)
)

func eshellCommandExists(cmd string) bool {
	if cmd == "" || strings.ContainsAny(cmd, " \t\r\n") {
		return false
	}
	now := time.Now()
	eshellCmdCacheMu.Lock()
	if ent, ok := eshellCmdCache[cmd]; ok && now.Sub(ent.at) < 5*time.Second {
		eshellCmdCacheMu.Unlock()
		return ent.exists
	}
	eshellCmdCacheMu.Unlock()

	_, err := exec.LookPath(cmd)
	exists := err == nil

	eshellCmdCacheMu.Lock()
	if len(eshellCmdCache) > 512 {
		clear(eshellCmdCache)
	}
	eshellCmdCache[cmd] = eshellCmdCacheEntry{exists: exists, at: now}
	eshellCmdCacheMu.Unlock()
	return exists
}

var (
	eshellPathCacheMu  sync.Mutex
	eshellPathCacheVal struct {
		pathEnv string
		at      time.Time
		cmds    []string
	}
)

// eshellPathCommands returns cached deduplicated executable names from $PATH.
func eshellPathCommands() []string {
	pathEnv := os.Getenv("PATH")
	now := time.Now()
	eshellPathCacheMu.Lock()
	if eshellPathCacheVal.pathEnv == pathEnv && !eshellPathCacheVal.at.IsZero() && now.Sub(eshellPathCacheVal.at) < 10*time.Second {
		out := append([]string(nil), eshellPathCacheVal.cmds...)
		eshellPathCacheMu.Unlock()
		return out
	}
	eshellPathCacheMu.Unlock()

	seen := make(map[string]struct{}, 512)
	var cmds []string
	for _, dir := range filepath.SplitList(pathEnv) {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if name == "" {
				continue
			}
			if _, ok := seen[name]; ok {
				continue
			}
			if entry.IsDir() {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			// Resolve symlink target before checking directory/executable bits.
			if info.Mode()&os.ModeSymlink != 0 {
				statInfo, err := os.Stat(filepath.Join(dir, name))
				if err != nil || statInfo.IsDir() {
					continue
				}
				info = statInfo
			}
			if info.IsDir() {
				continue
			}
			if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
				continue
			}
			seen[name] = struct{}{}
			cmds = append(cmds, name)
		}
	}

	eshellPathCacheMu.Lock()
	eshellPathCacheVal.pathEnv = pathEnv
	eshellPathCacheVal.at = time.Now()
	eshellPathCacheVal.cmds = cmds
	out := append([]string(nil), cmds...)
	eshellPathCacheMu.Unlock()
	return out
}

// eshellEnvNames returns deduplicated environment variable names from os.Environ().
func eshellEnvNames() []string {
	environ := os.Environ()
	seen := make(map[string]struct{}, len(environ))
	names := make([]string, 0, len(environ))
	for _, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if !ok || k == "" {
			continue
		}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		names = append(names, k)
	}
	return names
}
