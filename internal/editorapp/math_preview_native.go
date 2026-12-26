//go:build !js || !wasm

package editorapp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// WhichCommand resolves cmd from PATH (or expands ~/ paths and checks file existence).
func WhichCommand(cmd string) string {
	cmd = strings.TrimSpace(cmd)
	if cmd == "" {
		return ""
	}
	if strings.HasPrefix(cmd, "~/") || cmd == "~" {
		cmd = expandHomePath(cmd)
	}
	if strings.ContainsAny(cmd, `/\`) {
		info, err := os.Stat(cmd)
		if err != nil || info.IsDir() {
			return ""
		}
		if runtime.GOOS != "windows" && info.Mode()&0o111 == 0 {
			return ""
		}
		return cmd
	}
	resolved, err := exec.LookPath(cmd)
	if err != nil {
		return ""
	}
	return resolved
}

func expandHomePath(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// ResolveMathPreviewBinary locates the math-preview executable via MATH_PREVIEW_BIN,
// PATH, or ~/.npm-global/bin/math-preview.
func ResolveMathPreviewBinary() string {
	if env := strings.TrimSpace(os.Getenv("MATH_PREVIEW_BIN")); env != "" {
		if p := WhichCommand(env); p != "" {
			return p
		}
	}
	if p := WhichCommand("math-preview"); p != "" {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidate := filepath.Join(home, ".npm-global", "bin", "math-preview")
		if p := WhichCommand(candidate); p != "" {
			return p
		}
	}
	return ""
}

type mathDaemonProc struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  io.ReadCloser
	writeMu sync.Mutex
	doneCh  chan struct{}
}

// MathPreviewDaemon manages a persistent math-preview JSON v5 subprocess with
// request/response correlation and automatic restart on crash or EOF.
type MathPreviewDaemon struct {
	cfg MathPreviewDaemonConfig

	mu       sync.Mutex
	closed   bool
	nextID   int64
	restarts int
	proc     *mathDaemonProc
	pending  map[int64]chan mathDaemonResult
}

type mathDaemonResult struct {
	resp MathPreviewResponse
	err  error
}

// NewMathPreviewDaemon creates a persistent MathPreviewDaemon using cfg (or default binary resolution).
func NewMathPreviewDaemon(cfg MathPreviewDaemonConfig) *MathPreviewDaemon {
	return &MathPreviewDaemon{
		cfg:     cfg,
		pending: make(map[int64]chan mathDaemonResult),
	}
}

// Restarts reports how many times the daemon restarted after an unexpected exit/EOF.
func (d *MathPreviewDaemon) Restarts() int {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	r := d.restarts
	d.mu.Unlock()
	return r
}

// Alive reports whether a subprocess is currently running.
func (d *MathPreviewDaemon) Alive() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	alive := !d.closed && d.proc != nil
	d.mu.Unlock()
	return alive
}

// Close shuts down the persistent subprocess cleanly and fails any pending requests.
func (d *MathPreviewDaemon) Close() error {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	p := d.proc
	d.proc = nil
	pending := d.pending
	d.pending = make(map[int64]chan mathDaemonResult)
	d.mu.Unlock()

	for _, ch := range pending {
		ch <- mathDaemonResult{err: ErrMathPreviewClosed}
	}
	if p != nil {
		p.writeMu.Lock()
		_ = p.stdin.Close()
		p.writeMu.Unlock()
		_ = terminateSchemeCommand(p.cmd)
		<-p.doneCh
	}
	return nil
}

// RenderSVG sends one JSON v5 request to the persistent daemon and returns the SVG payload.
// If the daemon exited unexpectedly before or during the request, it restarts once automatically.
func (d *MathPreviewDaemon) RenderSVG(ctx context.Context, req MathPreviewRequest) (string, error) {
	if d == nil {
		return "", ErrMathPreviewClosed
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if req.Version == 0 {
		req.Version = MathPreviewProtocolVersion
	}
	if req.From == "" {
		req.From = "tex"
	}
	if req.To == "" {
		req.To = "svg"
	}
	if req.Scale == 0 {
		req.Scale = 1.0
	}
	if req.EM == 0 {
		req.EM = 16
	}
	if req.EX == 0 {
		req.EX = 8
	}
	if req.ContainerWidth == 0 {
		req.ContainerWidth = 800
	}
	if req.LineWidth == 0 {
		req.LineWidth = 80
	}

	for attempt := 0; attempt < 2; attempt++ {
		resp, err := d.roundTrip(ctx, req)
		if err == nil {
			if resp.Type == "error" {
				return "", fmt.Errorf("math-preview error: %s", resp.Payload)
			}
			if resp.Type != "svg" {
				return "", fmt.Errorf("math-preview unexpected response type %q", resp.Type)
			}
			return resp.Payload, nil
		}
		if attempt == 0 && isDaemonRestartableErr(err) && ctx.Err() == nil {
			d.mu.Lock()
			closed := d.closed
			if !closed {
				d.restarts++
			}
			d.mu.Unlock()
			if !closed {
				continue
			}
		}
		return "", err
	}
	return "", ErrMathPreviewClosed
}

var errDaemonBroken = errors.New("math-preview process terminated")

func isDaemonRestartableErr(err error) bool {
	return errors.Is(err, errDaemonBroken) || errors.Is(err, io.EOF)
}

func (d *MathPreviewDaemon) roundTrip(ctx context.Context, req MathPreviewRequest) (MathPreviewResponse, error) {
	p, id, ch, err := d.ensureProcAndRegister()
	if err != nil {
		return MathPreviewResponse{}, err
	}
	req.ID = id
	line, err := json.Marshal(req)
	if err != nil {
		d.removePending(id)
		return MathPreviewResponse{}, err
	}
	line = append(line, '\n')

	p.writeMu.Lock()
	_, wErr := p.stdin.Write(line)
	p.writeMu.Unlock()
	if wErr != nil {
		d.removePending(id)
		d.dropProc(p)
		return MathPreviewResponse{}, fmt.Errorf("%w: %v", errDaemonBroken, wErr)
	}

	select {
	case res := <-ch:
		return res.resp, res.err
	case <-ctx.Done():
		d.removePending(id)
		return MathPreviewResponse{}, ctx.Err()
	}
}

func (d *MathPreviewDaemon) removePending(id int64) {
	d.mu.Lock()
	delete(d.pending, id)
	d.mu.Unlock()
}

func (d *MathPreviewDaemon) dropProc(p *mathDaemonProc) {
	d.mu.Lock()
	if d.proc == p {
		d.proc = nil
	}
	d.mu.Unlock()
}

func (d *MathPreviewDaemon) ensureProcAndRegister() (*mathDaemonProc, int64, chan mathDaemonResult, error) {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil, 0, nil, ErrMathPreviewClosed
	}
	if d.proc == nil {
		p, err := d.spawnLocked()
		if err != nil {
			d.mu.Unlock()
			return nil, 0, nil, err
		}
		d.proc = p
	}
	d.nextID++
	id := d.nextID
	ch := make(chan mathDaemonResult, 1)
	d.pending[id] = ch
	p := d.proc
	d.mu.Unlock()
	return p, id, ch, nil
}

func (d *MathPreviewDaemon) spawnLocked() (*mathDaemonProc, error) {
	bin := strings.TrimSpace(d.cfg.Command)
	if bin == "" {
		bin = ResolveMathPreviewBinary()
		if bin == "" {
			return nil, ErrMathPreviewUnavailable
		}
	}
	cmd := exec.Command(bin, d.cfg.Args...)
	if d.cfg.Dir != "" {
		cmd.Dir = d.cfg.Dir
	}
	if runtime.GOOS != "windows" {
		configureSchemeUnixProcessGroup(cmd)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, err
	}
	p := &mathDaemonProc{
		cmd:    cmd,
		stdin:  stdin,
		stdout: stdout,
		stderr: stderr,
		doneCh: make(chan struct{}),
	}
	go d.readLoop(p)
	return p, nil
}

func (d *MathPreviewDaemon) readLoop(p *mathDaemonProc) {
	defer close(p.doneCh)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(io.Discard, p.stderr)
	}()

	reader := bufio.NewReaderSize(p.stdout, 64*1024)
	for {
		lineBytes, err := reader.ReadBytes('\n')
		if len(lineBytes) > 0 {
			var resp MathPreviewResponse
			if jsonErr := json.Unmarshal(lineBytes, &resp); jsonErr == nil {
				d.mu.Lock()
				ch := d.pending[resp.ID]
				if ch != nil {
					delete(d.pending, resp.ID)
				}
				d.mu.Unlock()
				if ch != nil {
					ch <- mathDaemonResult{resp: resp}
				}
			}
		}
		if err != nil {
			break
		}
	}

	<-stderrDone
	_ = p.cmd.Wait()

	d.mu.Lock()
	if d.proc == p {
		d.proc = nil
	}
	closed := d.closed
	var failChans []chan mathDaemonResult
	for id, ch := range d.pending {
		failChans = append(failChans, ch)
		delete(d.pending, id)
	}
	d.mu.Unlock()

	errVal := errDaemonBroken
	if closed {
		errVal = ErrMathPreviewClosed
	}
	for _, ch := range failChans {
		ch <- mathDaemonResult{err: errVal}
	}
}
