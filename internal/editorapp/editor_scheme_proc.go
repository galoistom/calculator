//go:build !js || !wasm

package editorapp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"calculator/internal/scheme"
)

const schemeProcWaitGrace = 200 * time.Millisecond

type schemeProc struct {
	id       int
	name     string
	dir      string
	command  string
	ctx      context.Context
	cancel   context.CancelFunc
	onLineCB scheme.Expr
	onExitCB scheme.Expr

	writeMu     sync.Mutex
	stdin       *os.File
	stdinClosed bool

	mu       sync.Mutex
	alive    bool
	killed   bool
	exitCode int
	doneCh   chan struct{}
}

type schemeProcManager struct {
	mu     sync.Mutex
	nextID int
	procs  map[int]*schemeProc
	closed bool
}

var (
	schemeProcManagersMu sync.RWMutex
	schemeProcManagers   = make(map[*EditorApp]*schemeProcManager)
)

func getSchemeProcManager(a *EditorApp) *schemeProcManager {
	if a == nil {
		return nil
	}
	schemeProcManagersMu.RLock()
	pm, ok := schemeProcManagers[a]
	schemeProcManagersMu.RUnlock()
	if ok {
		return pm
	}
	schemeProcManagersMu.Lock()
	defer schemeProcManagersMu.Unlock()
	if pm, ok = schemeProcManagers[a]; ok {
		return pm
	}
	pm = &schemeProcManager{
		procs: make(map[int]*schemeProc),
	}
	schemeProcManagers[a] = pm
	return pm
}

func (pm *schemeProcManager) isClosed() bool {
	if pm == nil {
		return true
	}
	pm.mu.Lock()
	c := pm.closed
	pm.mu.Unlock()
	return c
}

func (p *schemeProc) isKilled() bool {
	p.mu.Lock()
	k := p.killed
	p.mu.Unlock()
	return k
}

func (p *schemeProc) isAlive() bool {
	p.mu.Lock()
	a := p.alive && !p.killed
	p.mu.Unlock()
	return a
}

func (p *schemeProc) closeStdin() bool {
	if p == nil {
		return false
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.stdin == nil || p.stdinClosed {
		return false
	}
	p.stdinClosed = true
	err := p.stdin.Close()
	p.stdin = nil
	return err == nil
}

func (p *schemeProc) send(data string) bool {
	if !p.isAlive() {
		return false
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.stdin == nil || p.stdinClosed {
		return false
	}
	for len(data) > 0 {
		n, err := io.WriteString(p.stdin, data)
		if err != nil {
			return false
		}
		data = data[n:]
	}
	return true
}

func (p *schemeProc) kill() {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.killed = true
	p.alive = false
	p.mu.Unlock()
	p.closeStdin()
	if p.cancel != nil {
		p.cancel()
	}
}

func (a *EditorApp) closeSchemeProcs() {
	if a == nil {
		return
	}
	schemeProcManagersMu.Lock()
	pm, ok := schemeProcManagers[a]
	if ok {
		delete(schemeProcManagers, a)
	}
	schemeProcManagersMu.Unlock()
	if !ok || pm == nil {
		return
	}

	pm.mu.Lock()
	pm.closed = true
	procs := make([]*schemeProc, 0, len(pm.procs))
	for _, p := range pm.procs {
		procs = append(procs, p)
	}
	pm.procs = make(map[int]*schemeProc)
	pm.mu.Unlock()

	for _, p := range procs {
		p.kill()
	}
	for _, p := range procs {
		select {
		case <-p.doneCh:
		case <-time.After(time.Second):
		}
	}
}

func (a *EditorApp) waitSchemeProcs(timeout time.Duration) bool {
	pm := getSchemeProcManager(a)
	if pm == nil {
		return true
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		pm.mu.Lock()
		var chs []chan struct{}
		for _, p := range pm.procs {
			if p.isAlive() {
				chs = append(chs, p.doneCh)
			}
		}
		pm.mu.Unlock()
		if len(chs) == 0 {
			a.session.DrainEvents()
			return true
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			a.session.DrainEvents()
			return false
		}
		select {
		case <-chs[0]:
		case <-time.After(min(rem, 20*time.Millisecond)):
		}
	}
}

func validateSchemeCallable(name string, v scheme.Expr) error {
	if v == nil {
		return fmt.Errorf("%s expects a procedure", name)
	}
	switch v.(type) {
	case scheme.Boolean, scheme.Number, *scheme.String, scheme.Symbol, scheme.Nil, *scheme.Pair, *scheme.Vector, scheme.Character:
		return fmt.Errorf("%s expects a procedure, got %s", name, scheme.Print(v))
	default:
		return nil
	}
}

func (a *EditorApp) callSchemeExpr(fn scheme.Expr, args []scheme.Expr) (scheme.Expr, error) {
	if a == nil || fn == nil {
		return scheme.Boolean(false), nil
	}
	if c, ok := fn.(*scheme.VMClosure); ok {
		return runVMClosureBudget(c, args, a.env, a.stepBudget)
	}
	quoted := make([]scheme.Expr, 0, len(args)+1)
	quoted = append(quoted, scheme.MakeList(scheme.NewSymbol("quote"), fn))
	for _, arg := range args {
		quoted = append(quoted, scheme.MakeList(scheme.NewSymbol("quote"), arg))
	}
	chunk, err := scheme.CompileExpr(scheme.MakeList(quoted...), a.env)
	if err != nil {
		return nil, err
	}
	return runVMWithBudget(scheme.NewVM(chunk, a.env), a.stepBudget)
}

func configureSchemeUnixProcessGroup(cmd *exec.Cmd) {
	attr := &syscall.SysProcAttr{}
	v := reflect.ValueOf(attr).Elem()
	if f := v.FieldByName("Setsid"); f.IsValid() && f.CanSet() && f.Kind() == reflect.Bool {
		f.SetBool(true)
	} else if f := v.FieldByName("Setpgid"); f.IsValid() && f.CanSet() && f.Kind() == reflect.Bool {
		f.SetBool(true)
	}
	cmd.SysProcAttr = attr
}

func terminateSchemeCommand(cmd *exec.Cmd) error {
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

func drainSchemePipeOrCancel(ctx context.Context, pr *os.File, readDone <-chan struct{}) {
	select {
	case <-readDone:
		return
	default:
	}
	select {
	case <-readDone:
		return
	case <-ctx.Done():
		timer := time.NewTimer(schemeProcWaitGrace)
		select {
		case <-readDone:
			timer.Stop()
		case <-timer.C:
			_ = pr.Close()
			<-readDone
		}
	}
}

func classifySchemeExit(ctxErr, waitErr error) int {
	if waitErr == nil && ctxErr == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		return exitErr.ExitCode()
	}
	return -1
}

func (a *EditorApp) startSchemeProcess(name, dir, command string, onLineCB, onExitCB scheme.Expr) (int, bool) {
	if strings.TrimSpace(command) == "" {
		return 0, false
	}
	pm := getSchemeProcManager(a)
	if pm == nil || pm.isClosed() {
		return 0, false
	}

	resolvedDir := a.resolveCommandDir(dir)
	ctx, cancel := context.WithCancel(context.Background())

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "cmd", "/C", command)
	} else {
		cmd = exec.CommandContext(ctx, "sh", "-c", command)
		configureSchemeUnixProcessGroup(cmd)
	}
	if resolvedDir != "" {
		cmd.Dir = resolvedDir
	}
	cmd.Cancel = func() error {
		return terminateSchemeCommand(cmd)
	}
	cmd.WaitDelay = schemeProcWaitGrace

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		cancel()
		return 0, false
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		cancel()
		return 0, false
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		cancel()
		return 0, false
	}

	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		cancel()
		return 0, false
	}
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()

	pm.mu.Lock()
	if pm.closed {
		pm.mu.Unlock()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stderrR.Close()
		cancel()
		_ = cmd.Wait()
		return 0, false
	}
	pm.nextID++
	id := pm.nextID
	p := &schemeProc{
		id:       id,
		name:     name,
		dir:      resolvedDir,
		command:  command,
		ctx:      ctx,
		cancel:   cancel,
		onLineCB: onLineCB,
		onExitCB: onExitCB,
		stdin:    stdinW,
		alive:    true,
		doneCh:   make(chan struct{}),
	}
	pm.procs[id] = p
	pm.mu.Unlock()

	go a.runSchemeProcess(pm, p, cmd, stdoutR, stderrR)
	return id, true
}

func (a *EditorApp) runSchemeProcess(pm *schemeProcManager, p *schemeProc, cmd *exec.Cmd, stdoutR, stderrR *os.File) {
	defer close(p.doneCh)
	defer p.cancel()

	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(io.Discard, stderrR)
	}()

	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		reader := bufio.NewReaderSize(stdoutR, 64*1024)
		for {
			lineBytes, err := reader.ReadBytes('\n')
			if len(lineBytes) > 0 {
				line := strings.TrimSuffix(string(lineBytes), "\n")
				line = strings.TrimSuffix(line, "\r")
				if !pm.isClosed() && !p.isKilled() {
					a.session.PostEvent(func() {
						if pm.isClosed() || p.isKilled() {
							return
						}
						if _, callErr := a.callSchemeExpr(p.onLineCB, []scheme.Expr{scheme.NewString(line)}); callErr != nil {
							a.session.SetMessage("Process callback error (" + p.name + "): " + callErr.Error())
						}
					})
				}
			}
			if err != nil {
				return
			}
		}
	}()

	waitCh := make(chan error, 1)
	go func() {
		waitCh <- cmd.Wait()
	}()

	var waitErr error
	select {
	case <-stdoutDone:
		waitErr = <-waitCh
	case waitErr = <-waitCh:
		drainSchemePipeOrCancel(p.ctx, stdoutR, stdoutDone)
	}
	drainSchemePipeOrCancel(p.ctx, stderrR, stderrDone)
	_ = stdoutR.Close()
	_ = stderrR.Close()
	p.closeStdin()

	exitCode := classifySchemeExit(p.ctx.Err(), waitErr)
	p.mu.Lock()
	p.alive = false
	p.exitCode = exitCode
	p.mu.Unlock()

	if p.onExitCB != nil && !pm.isClosed() {
		a.session.PostEvent(func() {
			if pm.isClosed() {
				return
			}
			if _, callErr := a.callSchemeExpr(p.onExitCB, []scheme.Expr{scheme.Integer(exitCode)}); callErr != nil {
				a.session.SetMessage("Process exit callback error (" + p.name + "): " + callErr.Error())
			}
		})
	}
}

func (a *EditorApp) lookupSchemeProc(id int) *schemeProc {
	pm := getSchemeProcManager(a)
	if pm == nil {
		return nil
	}
	pm.mu.Lock()
	p := pm.procs[id]
	pm.mu.Unlock()
	return p
}

func (a *EditorApp) registerSchemeProcPrimitives() {
	env := a.env
	varPrim := func(name string, f func([]scheme.Expr) (scheme.Expr, error)) {
		env.Define(name, scheme.NewAction(name, f))
	}

	varPrim("editor-process-start", func(args []scheme.Expr) (scheme.Expr, error) {
		if len(args) < 4 || len(args) > 5 {
			return nil, fmt.Errorf("editor-process-start expects 4 or 5 arguments")
		}
		name := editorRegistryExprToString(args[0])
		if _, ok := args[0].(*scheme.String); !ok {
			if _, okSym := args[0].(scheme.Symbol); !okSym {
				return nil, fmt.Errorf("editor-process-start expects a string or symbol name")
			}
		}
		dir, err := expectString("editor-process-start dir", args[1])
		if err != nil {
			return nil, err
		}
		cmd, err := expectString("editor-process-start cmd", args[2])
		if err != nil {
			return nil, err
		}
		if err := validateSchemeCallable("editor-process-start on-line-cb", args[3]); err != nil {
			return nil, err
		}
		var onExit scheme.Expr
		if len(args) == 5 && scheme.IsTrue(args[4]) {
			if err := validateSchemeCallable("editor-process-start on-exit-cb", args[4]); err != nil {
				return nil, err
			}
			onExit = args[4]
		}
		id, ok := a.startSchemeProcess(name, dir, cmd, args[3], onExit)
		if !ok {
			return scheme.Boolean(false), nil
		}
		return scheme.Integer(id), nil
	})

	scheme.Primitive(env, "editor-process-send!", 2, func(args []scheme.Expr) (scheme.Expr, error) {
		id, err := expectInt("editor-process-send! proc-id", args[0])
		if err != nil {
			return nil, err
		}
		data, err := expectString("editor-process-send! data", args[1])
		if err != nil {
			return nil, err
		}
		p := a.lookupSchemeProc(id)
		return scheme.Truth(p != nil && p.send(data)), nil
	})

	scheme.Primitive(env, "editor-process-eof!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		id, err := expectInt("editor-process-eof! proc-id", args[0])
		if err != nil {
			return nil, err
		}
		p := a.lookupSchemeProc(id)
		return scheme.Truth(p != nil && p.closeStdin()), nil
	})

	scheme.Primitive(env, "editor-process-alive?", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		id, err := expectInt("editor-process-alive? proc-id", args[0])
		if err != nil {
			return nil, err
		}
		p := a.lookupSchemeProc(id)
		return scheme.Truth(p != nil && p.isAlive()), nil
	})

	scheme.Primitive(env, "editor-process-kill!", 1, func(args []scheme.Expr) (scheme.Expr, error) {
		id, err := expectInt("editor-process-kill! proc-id", args[0])
		if err != nil {
			return nil, err
		}
		p := a.lookupSchemeProc(id)
		if p == nil {
			return scheme.Boolean(false), nil
		}
		p.kill()
		return scheme.Boolean(true), nil
	})

	a.registerTimerAndJSONPrimitives()
}
