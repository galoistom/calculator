//go:build !js || !wasm

package editor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxLSPMessageBytes = 32 << 20 // 32 MiB safety cap
	maxLSPLogBytes     = 16 << 10 // 16 KiB bounded log per client
)

type lspClientKey struct {
	mode    string
	rootDir string
}

type lspOpenDoc struct {
	uri        string
	path       string
	languageID string
	text       string
	version    int
	opened     bool
	dirty      bool
	timer      *time.Timer
}

// LSPManager manages language server clients keyed by (mode, project root).
type LSPManager struct {
	onEvent func(LSPEvent)

	mu          sync.Mutex
	configs     map[string]LSPServerConfig
	clients     map[lspClientKey]*lspClient
	diagnostics map[string][]LSPDiagnostic // keyed by CanonicalLSPPath
	logBuf      bytes.Buffer
}

// NewLSPManager creates an LSPManager preconfigured with DefaultLSPServerConfigs().
func NewLSPManager(onEvent func(LSPEvent)) *LSPManager {
	m := &LSPManager{
		onEvent:     onEvent,
		configs:     make(map[string]LSPServerConfig),
		clients:     make(map[lspClientKey]*lspClient),
		diagnostics: make(map[string][]LSPDiagnostic),
	}
	for _, cfg := range DefaultLSPServerConfigs() {
		m.RegisterServer(cfg)
	}
	return m
}

// RegisterServer registers or replaces the LSP configuration for cfg.Mode.
func (m *LSPManager) RegisterServer(cfg LSPServerConfig) {
	if m == nil || cfg.Mode == "" || cfg.Command == "" {
		return
	}
	copied := LSPServerConfig{
		Mode:        cfg.Mode,
		LanguageID:  cfg.LanguageID,
		Command:     cfg.Command,
		Args:        append([]string(nil), cfg.Args...),
		RootMarkers: append([]string(nil), cfg.RootMarkers...),
	}
	m.mu.Lock()
	m.configs[cfg.Mode] = copied
	m.mu.Unlock()
}

// ServerConfig returns the registered LSP configuration for mode, if any.
func (m *LSPManager) ServerConfig(mode string) (LSPServerConfig, bool) {
	if m == nil {
		return LSPServerConfig{}, false
	}
	m.mu.Lock()
	cfg, ok := m.configs[mode]
	m.mu.Unlock()
	if !ok {
		return LSPServerConfig{}, false
	}
	cfg.Args = append([]string(nil), cfg.Args...)
	cfg.RootMarkers = append([]string(nil), cfg.RootMarkers...)
	return cfg, true
}

func (m *LSPManager) emit(ev LSPEvent) {
	if m != nil && m.onEvent != nil {
		m.onEvent(ev)
	}
}

func (m *LSPManager) appendLog(line string) {
	if m == nil || line == "" {
		return
	}
	if !strings.HasSuffix(line, "\n") {
		line += "\n"
	}
	m.mu.Lock()
	m.logBuf.WriteString(line)
	if m.logBuf.Len() > maxLSPLogBytes*2 {
		b := m.logBuf.Bytes()
		keep := append([]byte(nil), b[len(b)-maxLSPLogBytes:]...)
		m.logBuf.Reset()
		m.logBuf.Write(keep)
	}
	m.mu.Unlock()
}

func (m *LSPManager) resolveKey(mode, filePath string) (lspClientKey, LSPServerConfig, error) {
	cfg, ok := m.ServerConfig(mode)
	if !ok {
		return lspClientKey{}, LSPServerConfig{}, ErrLSPNoServer
	}
	root := FindProjectRoot(filePath, cfg.RootMarkers)
	return lspClientKey{mode: mode, rootDir: CanonicalLSPPath(root)}, cfg, nil
}

func (m *LSPManager) getClient(mode, filePath string) (*lspClient, lspClientKey, bool) {
	cfg, ok := m.ServerConfig(mode)
	if !ok {
		return nil, lspClientKey{}, false
	}
	root := FindProjectRoot(filePath, cfg.RootMarkers)
	key := lspClientKey{mode: mode, rootDir: CanonicalLSPPath(root)}
	m.mu.Lock()
	c, exists := m.clients[key]
	m.mu.Unlock()
	return c, key, exists
}

// EnsureStarted starts an LSP server for (mode, rootDir) if one is not already
// starting or ready. Returns ErrLSPNoServer or ErrLSPNotInstalled if unavailable.
func (m *LSPManager) EnsureStarted(mode, filePath string) error {
	return m.ensureClient(mode, filePath, false)
}

// Start starts (or replaces an exited/failed) LSP server for (mode, rootDir).
func (m *LSPManager) Start(mode, filePath string) error {
	return m.ensureClient(mode, filePath, false)
}

func (m *LSPManager) ensureClient(mode, filePath string, forceRestart bool) error {
	key, cfg, err := m.resolveKey(mode, filePath)
	if err != nil {
		return err
	}
	if _, lookErr := exec.LookPath(cfg.Command); lookErr != nil {
		return fmt.Errorf("%w: %s", ErrLSPNotInstalled, cfg.Command)
	}

	var old *lspClient
	m.mu.Lock()
	if existing, ok := m.clients[key]; ok {
		st := existing.getState()
		if !forceRestart && (st == "starting" || st == "ready") {
			m.mu.Unlock()
			return nil
		}
		old = existing
		delete(m.clients, key)
	}
	m.mu.Unlock()

	if old != nil {
		old.Shutdown()
	}

	client, err := spawnLSPClient(m, key, cfg)
	if err != nil {
		return err
	}

	m.mu.Lock()
	if existing, ok := m.clients[key]; ok && (existing.getState() == "starting" || existing.getState() == "ready") {
		m.mu.Unlock()
		client.Shutdown()
		return nil
	}
	m.clients[key] = client
	m.mu.Unlock()

	m.emit(LSPEvent{Kind: "status", Mode: key.mode, RootDir: key.rootDir, Message: "starting"})
	go client.initialize()
	return nil
}

// Restart stops any existing LSP client for (mode, rootDir) and starts a fresh one.
func (m *LSPManager) Restart(mode, filePath string) error {
	return m.ensureClient(mode, filePath, true)
}

// Stop shuts down the LSP client for (mode, rootDir) and clears its diagnostics.
func (m *LSPManager) Stop(mode, filePath string) bool {
	c, key, ok := m.getClient(mode, filePath)
	if !ok || c == nil {
		return false
	}
	m.mu.Lock()
	if m.clients[key] == c {
		delete(m.clients, key)
	}
	c.clearDiagnosticsFromManagerLocked(m)
	m.mu.Unlock()
	c.Shutdown()
	m.emit(LSPEvent{Kind: "status", Mode: key.mode, RootDir: key.rootDir, Message: "stopped"})
	return true
}

// StopAll shuts down all active LSP clients cleanly.
func (m *LSPManager) StopAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	clients := make([]*lspClient, 0, len(m.clients))
	for _, c := range m.clients {
		clients = append(clients, c)
	}
	m.clients = make(map[lspClientKey]*lspClient)
	m.mu.Unlock()

	for _, c := range clients {
		c.Shutdown()
	}
}

// DidOpen registers an open buffer with the active LSP client (or queues it until ready).
func (m *LSPManager) DidOpen(mode, filePath, text string) {
	if m == nil || filePath == "" {
		return
	}
	c, _, ok := m.getClient(mode, filePath)
	if !ok || c == nil {
		return
	}
	c.didOpen(filePath, text)
}

// DidChange updates the document text for filePath and schedules or flushes didChange.
func (m *LSPManager) DidChange(mode, filePath, text string, debounce time.Duration) {
	if m == nil || filePath == "" {
		return
	}
	c, _, ok := m.getClient(mode, filePath)
	if !ok || c == nil {
		return
	}
	c.didChange(filePath, text, debounce)
}

// FlushDidChange immediately sends any pending debounced didChange notification for filePath.
func (m *LSPManager) FlushDidChange(mode, filePath string) {
	if m == nil || filePath == "" {
		return
	}
	c, _, ok := m.getClient(mode, filePath)
	if !ok || c == nil {
		return
	}
	c.flushDidChange(filePath)
}

// DidSave flushes any pending didChange and sends textDocument/didSave.
func (m *LSPManager) DidSave(mode, filePath, text string) {
	if m == nil || filePath == "" {
		return
	}
	c, _, ok := m.getClient(mode, filePath)
	if !ok || c == nil {
		return
	}
	c.didSave(filePath, text)
}

// DidClose notifies the LSP server that filePath was closed and clears its cached diagnostics.
func (m *LSPManager) DidClose(mode, filePath string) {
	if m == nil || filePath == "" {
		return
	}
	c, key, ok := m.getClient(mode, filePath)
	canon := CanonicalLSPPath(filePath)
	m.mu.Lock()
	delete(m.diagnostics, canon)
	m.mu.Unlock()
	if ok && c != nil {
		c.didClose(filePath)
		m.emit(LSPEvent{Kind: "diagnostics", Mode: key.mode, RootDir: key.rootDir, Path: canon})
	}
}

// NotifyFilesChanged sends workspace/didChangeWatchedFiles (Changed) for the given paths.
func (m *LSPManager) NotifyFilesChanged(mode, filePath string, changedPaths []string) {
	if m == nil || filePath == "" || len(changedPaths) == 0 {
		return
	}
	c, _, ok := m.getClient(mode, filePath)
	if !ok || c == nil {
		return
	}
	c.didChangeWatchedFiles(changedPaths)
}

// DiagnosticsForPath returns a copy of the cached diagnostics for filePath.
func (m *LSPManager) DiagnosticsForPath(filePath string) []LSPDiagnostic {
	if m == nil || filePath == "" {
		return nil
	}
	canon := CanonicalLSPPath(filePath)
	m.mu.Lock()
	src := m.diagnostics[canon]
	if len(src) == 0 {
		m.mu.Unlock()
		return nil
	}
	out := make([]LSPDiagnostic, len(src))
	copy(out, src)
	m.mu.Unlock()
	return out
}

// AllDiagnostics returns a deep copy of all cached diagnostics keyed by canonical path.
func (m *LSPManager) AllDiagnostics() map[string][]LSPDiagnostic {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string][]LSPDiagnostic, len(m.diagnostics))
	for k, v := range m.diagnostics {
		if len(v) > 0 {
			cp := make([]LSPDiagnostic, len(v))
			copy(cp, v)
			out[k] = cp
		}
	}
	return out
}

// PositionEncoding returns the negotiated position encoding for (mode, filePath), defaulting to utf-16.
func (m *LSPManager) PositionEncoding(mode, filePath string) string {
	c, _, ok := m.getClient(mode, filePath)
	if !ok || c == nil {
		return "utf-16"
	}
	return c.getEncoding()
}

// BufferStatus returns a compact mode-line status badge for (mode, filePath), or "" if inactive.
func (m *LSPManager) BufferStatus(mode, filePath string) string {
	if m == nil || filePath == "" {
		return ""
	}
	c, _, ok := m.getClient(mode, filePath)
	if !ok || c == nil {
		return ""
	}
	switch c.getState() {
	case "starting":
		return "LSP..."
	case "failed", "exited":
		return "LSP!"
	case "ready":
		canon := CanonicalLSPPath(filePath)
		m.mu.Lock()
		diags := m.diagnostics[canon]
		errCnt, warnCnt := countDiagSeverities(diags)
		m.mu.Unlock()
		switch {
		case errCnt > 0 && warnCnt > 0:
			return fmt.Sprintf("LSP %dE %dW", errCnt, warnCnt)
		case errCnt > 0:
			return fmt.Sprintf("LSP %dE", errCnt)
		case warnCnt > 0:
			return fmt.Sprintf("LSP %dW", warnCnt)
		default:
			return "LSP"
		}
	default:
		return ""
	}
}

func countDiagSeverities(diags []LSPDiagnostic) (errs, warns int) {
	for _, d := range diags {
		switch lspSeverityRank(d.Severity) {
		case 1:
			errs++
		case 2:
			warns++
		}
	}
	return errs, warns
}

// Statuses returns a snapshot of all tracked LSP clients.
func (m *LSPManager) Statuses() []LSPClientStatus {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	clients := make([]*lspClient, 0, len(m.clients))
	for _, c := range m.clients {
		clients = append(clients, c)
	}
	allDiags := make(map[string][]LSPDiagnostic, len(m.diagnostics))
	for k, v := range m.diagnostics {
		allDiags[k] = v
	}
	m.mu.Unlock()

	out := make([]LSPClientStatus, 0, len(clients))
	for _, c := range clients {
		st := c.status()
		rootPrefix := st.RootDir + string(os.PathSeparator)
		for p, diags := range allDiags {
			if p == st.RootDir || strings.HasPrefix(p, rootPrefix) {
				e, w := countDiagSeverities(diags)
				st.ErrorCount += e
				st.WarnCount += w
			}
		}
		out = append(out, st)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Mode != out[j].Mode {
			return out[i].Mode < out[j].Mode
		}
		return out[i].RootDir < out[j].RootDir
	})
	return out
}

// LogText returns accumulated LSP lifecycle, logMessage, and stderr lines.
func (m *LSPManager) LogText() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	s := m.logBuf.String()
	m.mu.Unlock()
	return s
}

// WaitReady blocks until the LSP client for (mode, filePath) finishes initialization or ctx cancels.
func (m *LSPManager) WaitReady(ctx context.Context, mode, filePath string) error {
	c, _, ok := m.getClient(mode, filePath)
	if !ok || c == nil {
		return ErrLSPNotReady
	}
	return c.waitReady(ctx)
}

func (m *LSPManager) readyClientForRequest(ctx context.Context, mode, filePath string) (*lspClient, string, error) {
	c, _, ok := m.getClient(mode, filePath)
	if !ok || c == nil {
		return nil, "", ErrLSPNotReady
	}
	if err := c.waitReady(ctx); err != nil {
		return nil, "", err
	}
	c.flushDidChange(filePath)
	return c, PathToFileURI(filePath), nil
}

// Hover queries textDocument/hover at pos in filePath.
func (m *LSPManager) Hover(ctx context.Context, mode, filePath string, pos LSPPosition) (*LSPHover, error) {
	c, uri, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
	}
	raw, err := c.call(ctx, "textDocument/hover", params)
	if err != nil {
		return nil, err
	}
	return ParseLSPHover(raw)
}

// Definition queries textDocument/definition at pos in filePath.
func (m *LSPManager) Definition(ctx context.Context, mode, filePath string, pos LSPPosition) ([]LSPLocation, error) {
	c, uri, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
	}
	raw, err := c.call(ctx, "textDocument/definition", params)
	if err != nil {
		return nil, err
	}
	return ParseLSPLocations(raw)
}

// References queries textDocument/references at pos in filePath.
func (m *LSPManager) References(ctx context.Context, mode, filePath string, pos LSPPosition, includeDecl bool) ([]LSPLocation, error) {
	c, uri, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
		"context":      map[string]any{"includeDeclaration": includeDecl},
	}
	raw, err := c.call(ctx, "textDocument/references", params)
	if err != nil {
		return nil, err
	}
	return ParseLSPLocations(raw)
}

// Completion queries textDocument/completion at pos in filePath.
func (m *LSPManager) Completion(ctx context.Context, mode, filePath string, pos LSPPosition) ([]LSPCompletionItem, error) {
	c, uri, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
	}
	raw, err := c.call(ctx, "textDocument/completion", params)
	if err != nil {
		return nil, err
	}
	return ParseLSPCompletionItems(raw)
}

// Format queries textDocument/formatting for filePath.
func (m *LSPManager) Format(ctx context.Context, mode, filePath string, tabSize int, insertSpaces bool) ([]LSPTextEdit, error) {
	c, uri, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	if tabSize <= 0 {
		tabSize = 4
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"options": map[string]any{
			"tabSize":      tabSize,
			"insertSpaces": insertSpaces,
		},
	}
	raw, err := c.call(ctx, "textDocument/formatting", params)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var edits []LSPTextEdit
	if err := json.Unmarshal(raw, &edits); err != nil {
		return nil, err
	}
	return edits, nil
}

// Rename queries textDocument/rename at pos in filePath.
func (m *LSPManager) Rename(ctx context.Context, mode, filePath string, pos LSPPosition, newName string) (*LSPWorkspaceEdit, error) {
	c, uri, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
		"newName":      newName,
	}
	raw, err := c.call(ctx, "textDocument/rename", params)
	if err != nil {
		return nil, err
	}
	return ParseLSPWorkspaceEdit(raw)
}

// DocumentSymbols queries textDocument/documentSymbol for filePath.
func (m *LSPManager) DocumentSymbols(ctx context.Context, mode, filePath string) ([]LSPDocumentSymbol, error) {
	c, uri, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
	}
	raw, err := c.call(ctx, "textDocument/documentSymbol", params)
	if err != nil {
		return nil, err
	}
	return ParseLSPDocumentSymbols(raw)
}

// CodeActions queries textDocument/codeAction for rng and diagnostics in filePath.
func (m *LSPManager) CodeActions(ctx context.Context, mode, filePath string, rng LSPRange, diags []LSPDiagnostic) ([]LSPCodeAction, error) {
	c, uri, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	if diags == nil {
		diags = []LSPDiagnostic{}
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"range":        rng,
		"context": map[string]any{
			"diagnostics": diags,
		},
	}
	raw, err := c.call(ctx, "textDocument/codeAction", params)
	if err != nil {
		return nil, err
	}
	return ParseLSPCodeActions(raw)
}

// SignatureHelp queries textDocument/signatureHelp at pos in filePath.
func (m *LSPManager) SignatureHelp(ctx context.Context, mode, filePath string, pos LSPPosition) (*LSPSignatureHelp, error) {
	c, uri, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position":     pos,
	}
	raw, err := c.call(ctx, "textDocument/signatureHelp", params)
	if err != nil {
		return nil, err
	}
	return ParseLSPSignatureHelp(raw)
}

// WorkspaceSymbols queries workspace/symbol with the given search query.
func (m *LSPManager) WorkspaceSymbols(ctx context.Context, mode, filePath, query string) ([]LSPWorkspaceSymbol, error) {
	c, _, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"query": query,
	}
	raw, err := c.call(ctx, "workspace/symbol", params)
	if err != nil {
		return nil, err
	}
	return ParseLSPWorkspaceSymbols(raw)
}

// SemanticTokensFull queries textDocument/semanticTokens/full and decodes tokens using
// the server's semanticTokensProvider.legend.tokenTypes captured during initialization.
func (m *LSPManager) SemanticTokensFull(ctx context.Context, mode, filePath string) ([]LSPSemanticToken, error) {
	c, uri, err := m.readyClientForRequest(ctx, mode, filePath)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"textDocument": map[string]any{"uri": uri},
	}
	raw, err := c.call(ctx, "textDocument/semanticTokens/full", params)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var resp struct {
		Data []int `json:"data"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	return DecodeLSPSemanticTokens(resp.Data, c.getTokenTypes()), nil
}

// --- JSON-RPC 2.0 Framing ---

func readLSPMessage(r *bufio.Reader) ([]byte, error) {
	contentLength := -1
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			break
		}
		if colon := strings.IndexByte(line, ':'); colon > 0 {
			name := strings.ToLower(strings.TrimSpace(line[:colon]))
			if name == "content-length" {
				val := strings.TrimSpace(line[colon+1:])
				n, parseErr := strconv.Atoi(val)
				if parseErr != nil || n < 0 || n > maxLSPMessageBytes {
					return nil, fmt.Errorf("invalid Content-Length: %q", val)
				}
				contentLength = n
			}
		}
	}
	if contentLength < 0 {
		return nil, errors.New("missing Content-Length header")
	}
	body := make([]byte, contentLength)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}

func writeLSPMessage(w io.Writer, body []byte) error {
	var hdr bytes.Buffer
	fmt.Fprintf(&hdr, "Content-Length: %d\r\n\r\n", len(body))
	if _, err := w.Write(hdr.Bytes()); err != nil {
		return err
	}
	_, err := w.Write(body)
	return err
}

// --- lspClient ---

type lspRPCResult struct {
	result json.RawMessage
	err    error
}

type lspClient struct {
	mgr *LSPManager
	key lspClientKey
	cfg LSPServerConfig

	cmd    *exec.Cmd
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr io.ReadCloser

	writeMu sync.Mutex
	nextID  atomic.Int64

	pendMu  sync.Mutex
	pending map[int64]chan lspRPCResult

	stateMu    sync.Mutex
	state      string // "starting", "ready", "failed", "exited"
	encoding   string
	tokenTypes []string
	lastError  string
	initErr    error
	readyCh    chan struct{}
	readyOnce  sync.Once
	closed     bool
	openDocs   map[string]*lspOpenDoc // keyed by CanonicalLSPPath
	docPaths   map[string]bool        // tracks paths that emitted diagnostics

	shutdownOnce sync.Once
	waitDone     chan struct{}
}

func spawnLSPClient(mgr *LSPManager, key lspClientKey, cfg LSPServerConfig) (*lspClient, error) {
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Dir = key.rootDir
	cmd.Env = processEnvWithTerm(os.Environ())
	configureUnixProcessGroup(cmd)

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

	c := &lspClient{
		mgr:      mgr,
		key:      key,
		cfg:      cfg,
		cmd:      cmd,
		stdin:    stdin,
		stdout:   stdout,
		stderr:   stderr,
		pending:  make(map[int64]chan lspRPCResult),
		state:    "starting",
		encoding: "utf-16",
		readyCh:  make(chan struct{}),
		openDocs: make(map[string]*lspOpenDoc),
		docPaths: make(map[string]bool),
		waitDone: make(chan struct{}),
	}

	mgr.appendLog(fmt.Sprintf("[lsp] started %s (%s) root=%s pid=%d", cfg.Command, key.mode, key.rootDir, cmd.Process.Pid))

	go c.drainStderr()
	go c.readLoop()
	go c.watchExit()
	return c, nil
}

func (c *lspClient) drainStderr() {
	sc := bufio.NewScanner(c.stderr)
	sc.Buffer(make([]byte, 4096), 64*1024)
	for sc.Scan() {
		line := sc.Text()
		if line != "" {
			c.mgr.appendLog(fmt.Sprintf("[%s stderr] %s", c.cfg.Command, line))
		}
	}
}

func (c *lspClient) watchExit() {
	err := c.cmd.Wait()
	close(c.waitDone)

	c.stateMu.Lock()
	wasClosed := c.closed
	if c.state == "starting" || c.state == "ready" {
		if !wasClosed {
			c.state = "exited"
			if err != nil {
				c.lastError = err.Error()
				c.initErr = err
			} else if c.initErr == nil && c.state == "exited" {
				c.initErr = errors.New("LSP server exited")
			}
		} else {
			c.state = "exited"
		}
	}
	c.stopDocTimersLocked()
	c.closeReadyLocked()
	c.stateMu.Unlock()

	c.failAllPending(errors.New("LSP server exited"))
	if !wasClosed {
		msg := "exited"
		if err != nil {
			msg = "exited: " + err.Error()
		}
		c.mgr.appendLog(fmt.Sprintf("[lsp] %s (%s) %s", c.cfg.Command, c.key.rootDir, msg))
		c.mgr.emit(LSPEvent{Kind: "exit", Mode: c.key.mode, RootDir: c.key.rootDir, Message: msg, Err: err})
	}
}

func (c *lspClient) closeReadyLocked() {
	c.readyOnce.Do(func() {
		close(c.readyCh)
	})
}

func (c *lspClient) stopDocTimersLocked() {
	for _, doc := range c.openDocs {
		if doc.timer != nil {
			doc.timer.Stop()
			doc.timer = nil
		}
	}
}

func (c *lspClient) getState() string {
	c.stateMu.Lock()
	st := c.state
	c.stateMu.Unlock()
	return st
}

func (c *lspClient) getEncoding() string {
	c.stateMu.Lock()
	enc := c.encoding
	c.stateMu.Unlock()
	if enc == "" {
		return "utf-16"
	}
	return enc
}

func (c *lspClient) getTokenTypes() []string {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if len(c.tokenTypes) == 0 {
		return nil
	}
	out := make([]string, len(c.tokenTypes))
	copy(out, c.tokenTypes)
	return out
}

func (c *lspClient) status() LSPClientStatus {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	return LSPClientStatus{
		Mode:      c.key.mode,
		Command:   c.cfg.Command,
		RootDir:   c.key.rootDir,
		State:     c.state,
		Encoding:  c.encoding,
		LastError: c.lastError,
		OpenDocs:  len(c.openDocs),
	}
}

func (c *lspClient) waitReady(ctx context.Context) error {
	select {
	case <-c.readyCh:
		c.stateMu.Lock()
		st, err := c.state, c.initErr
		c.stateMu.Unlock()
		if st == "ready" {
			return nil
		}
		if err != nil {
			return err
		}
		return ErrLSPNotReady
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *lspClient) clearDiagnosticsFromManagerLocked(mgr *LSPManager) {
	c.stateMu.Lock()
	paths := make([]string, 0, len(c.docPaths)+len(c.openDocs))
	for p := range c.docPaths {
		paths = append(paths, p)
	}
	for p := range c.openDocs {
		paths = append(paths, p)
	}
	c.stateMu.Unlock()
	for _, p := range paths {
		delete(mgr.diagnostics, p)
	}
}

func (c *lspClient) initialize() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rootURI := PathToFileURI(c.key.rootDir)
	params := map[string]any{
		"processId": os.Getpid(),
		"clientInfo": map[string]any{
			"name":    "calculator-emacs",
			"version": "1.0",
		},
		"rootUri": rootURI,
		"workspaceFolders": []map[string]any{
			{
				"uri":  rootURI,
				"name": c.key.rootDir,
			},
		},
		"capabilities": map[string]any{
			"general": map[string]any{
				"positionEncodings": []string{"utf-16"},
			},
			"textDocument": map[string]any{
				"synchronization": map[string]any{
					"didSave":             true,
					"dynamicRegistration": false,
				},
				"completion": map[string]any{
					"completionItem": map[string]any{
						"snippetSupport": false,
					},
				},
				"hover": map[string]any{
					"contentFormat": []string{"markdown", "plaintext"},
				},
				"definition": map[string]any{
					"linkSupport": true,
				},
				"references": map[string]any{},
				"documentSymbol": map[string]any{
					"hierarchicalDocumentSymbolSupport": true,
				},
				"formatting":    map[string]any{},
				"rename":        map[string]any{},
				"codeAction":    map[string]any{},
				"signatureHelp": map[string]any{},
				"semanticTokens": map[string]any{
					"requests": map[string]any{
						"full": true,
					},
				},
				"publishDiagnostics": map[string]any{
					"relatedInformation": false,
				},
			},
			"workspace": map[string]any{
				"workspaceFolders": true,
				"didChangeWatchedFiles": map[string]any{
					"dynamicRegistration": false,
				},
			},
		},
	}

	raw, err := c.call(ctx, "initialize", params)
	if err != nil {
		c.stateMu.Lock()
		c.state = "failed"
		c.initErr = err
		c.lastError = err.Error()
		c.closeReadyLocked()
		c.stateMu.Unlock()
		c.mgr.appendLog(fmt.Sprintf("[lsp] initialize failed for %s (%s): %v", c.cfg.Command, c.key.rootDir, err))
		c.mgr.emit(LSPEvent{Kind: "status", Mode: c.key.mode, RootDir: c.key.rootDir, Message: "failed: " + err.Error(), Err: err})
		return
	}

	var initResp struct {
		Capabilities struct {
			PositionEncoding       string `json:"positionEncoding"`
			SemanticTokensProvider struct {
				Legend struct {
					TokenTypes []string `json:"tokenTypes"`
				} `json:"legend"`
			} `json:"semanticTokensProvider"`
		} `json:"capabilities"`
	}
	_ = json.Unmarshal(raw, &initResp)
	enc := normalizeLSPEncoding(initResp.Capabilities.PositionEncoding)
	tokenTypes := append([]string(nil), initResp.Capabilities.SemanticTokensProvider.Legend.TokenTypes...)

	if err := c.notify("initialized", map[string]any{}); err != nil {
		c.stateMu.Lock()
		c.state = "failed"
		c.initErr = err
		c.lastError = err.Error()
		c.closeReadyLocked()
		c.stateMu.Unlock()
		return
	}

	type pendingOpen struct {
		uri, lang, text string
		version         int
	}
	var toOpen []pendingOpen

	c.stateMu.Lock()
	if c.closed || c.state == "exited" {
		c.closeReadyLocked()
		c.stateMu.Unlock()
		return
	}
	c.encoding = enc
	c.tokenTypes = tokenTypes
	c.state = "ready"
	for _, doc := range c.openDocs {
		if !doc.opened {
			doc.opened = true
			doc.dirty = false
			toOpen = append(toOpen, pendingOpen{
				uri:     doc.uri,
				lang:    doc.languageID,
				text:    doc.text,
				version: doc.version,
			})
		}
	}
	c.closeReadyLocked()
	c.stateMu.Unlock()

	for _, op := range toOpen {
		_ = c.notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{
				"uri":        op.uri,
				"languageId": op.lang,
				"version":    op.version,
				"text":       op.text,
			},
		})
	}

	c.mgr.appendLog(fmt.Sprintf("[lsp] ready %s (%s) encoding=%s", c.cfg.Command, c.key.rootDir, enc))
	c.mgr.emit(LSPEvent{Kind: "status", Mode: c.key.mode, RootDir: c.key.rootDir, Message: "ready"})
}

func (c *lspClient) didOpen(filePath, text string) {
	canon := CanonicalLSPPath(filePath)
	uri := PathToFileURI(canon)
	var sendNow bool
	var lang string
	var version int

	c.stateMu.Lock()
	if doc, ok := c.openDocs[canon]; ok {
		doc.text = text
		doc.dirty = doc.opened
		sendNow = false
		c.stateMu.Unlock()
		if doc.opened {
			c.flushDidChange(canon)
		}
		return
	}
	lang = c.cfg.LanguageID
	if lang == "" {
		lang = strings.TrimSuffix(c.cfg.Mode, "-mode")
	}
	version = 1
	doc := &lspOpenDoc{
		uri:        uri,
		path:       canon,
		languageID: lang,
		text:       text,
		version:    version,
		opened:     c.state == "ready",
	}
	c.openDocs[canon] = doc
	sendNow = doc.opened
	c.stateMu.Unlock()

	if sendNow {
		_ = c.notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": lang,
				"version":    version,
				"text":       text,
			},
		})
	}
}

func (c *lspClient) didChange(filePath, text string, debounce time.Duration) {
	canon := CanonicalLSPPath(filePath)

	c.stateMu.Lock()
	doc, ok := c.openDocs[canon]
	if !ok {
		c.stateMu.Unlock()
		c.didOpen(canon, text)
		return
	}
	doc.text = text
	if !doc.opened {
		c.stateMu.Unlock()
		return
	}
	doc.dirty = true
	if doc.timer != nil {
		doc.timer.Stop()
		doc.timer = nil
	}
	if debounce <= 0 {
		c.stateMu.Unlock()
		c.flushDidChange(canon)
		return
	}
	doc.timer = time.AfterFunc(debounce, func() {
		c.flushDidChange(canon)
	})
	c.stateMu.Unlock()
}

func (c *lspClient) flushDidChange(filePath string) {
	canon := CanonicalLSPPath(filePath)
	c.stateMu.Lock()
	doc, ok := c.openDocs[canon]
	if !ok || !doc.opened || !doc.dirty || c.state != "ready" {
		c.stateMu.Unlock()
		return
	}
	if doc.timer != nil {
		doc.timer.Stop()
		doc.timer = nil
	}
	doc.version++
	doc.dirty = false
	uri := doc.uri
	version := doc.version
	text := doc.text
	c.stateMu.Unlock()

	_ = c.notify("textDocument/didChange", map[string]any{
		"textDocument": map[string]any{
			"uri":     uri,
			"version": version,
		},
		"contentChanges": []map[string]any{
			{"text": text},
		},
	})
}

func (c *lspClient) didSave(filePath, text string) {
	canon := CanonicalLSPPath(filePath)
	c.didChange(canon, text, 0)
	c.stateMu.Lock()
	doc, ok := c.openDocs[canon]
	ready := c.state == "ready"
	var uri string
	if ok {
		uri = doc.uri
	}
	c.stateMu.Unlock()
	if !ok || !ready {
		return
	}
	_ = c.notify("textDocument/didSave", map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"text":         text,
	})
}

func (c *lspClient) didClose(filePath string) {
	canon := CanonicalLSPPath(filePath)
	c.stateMu.Lock()
	doc, ok := c.openDocs[canon]
	var uri string
	var send bool
	if ok {
		if doc.timer != nil {
			doc.timer.Stop()
			doc.timer = nil
		}
		uri = doc.uri
		send = doc.opened && c.state == "ready"
		delete(c.openDocs, canon)
	}
	delete(c.docPaths, canon)
	c.stateMu.Unlock()

	if send {
		_ = c.notify("textDocument/didClose", map[string]any{
			"textDocument": map[string]any{"uri": uri},
		})
	}
}

func (c *lspClient) didChangeWatchedFiles(paths []string) {
	c.stateMu.Lock()
	ready := c.state == "ready"
	c.stateMu.Unlock()
	if !ready || len(paths) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(paths))
	changes := make([]map[string]any, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		canon := CanonicalLSPPath(p)
		if canon == "" {
			continue
		}
		if _, dup := seen[canon]; dup {
			continue
		}
		seen[canon] = struct{}{}
		changes = append(changes, map[string]any{
			"uri":  PathToFileURI(canon),
			"type": 2,
		})
	}
	if len(changes) == 0 {
		return
	}
	_ = c.notify("workspace/didChangeWatchedFiles", map[string]any{
		"changes": changes,
	})
}

func (c *lspClient) sendJSON(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	err = writeLSPMessage(c.stdin, body)
	c.writeMu.Unlock()
	return err
}

func (c *lspClient) notify(method string, params any) error {
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
		"params":  params,
	}
	return c.sendJSON(msg)
}

func (c *lspClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan lspRPCResult, 1)

	c.pendMu.Lock()
	c.pending[id] = ch
	c.pendMu.Unlock()

	msg := map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}
	if err := c.sendJSON(msg); err != nil {
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return nil, err
	}

	select {
	case res := <-ch:
		return res.result, res.err
	case <-ctx.Done():
		c.pendMu.Lock()
		delete(c.pending, id)
		c.pendMu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *lspClient) failAllPending(err error) {
	c.pendMu.Lock()
	pend := c.pending
	c.pending = make(map[int64]chan lspRPCResult)
	c.pendMu.Unlock()
	for _, ch := range pend {
		ch <- lspRPCResult{err: err}
	}
}

func (c *lspClient) readLoop() {
	br := bufio.NewReaderSize(c.stdout, 64*1024)
	for {
		body, err := readLSPMessage(br)
		if err != nil {
			return
		}
		var env struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(body, &env); err != nil {
			continue
		}
		hasID := len(bytes.TrimSpace(env.ID)) > 0 && string(bytes.TrimSpace(env.ID)) != "null"
		switch {
		case env.Method != "" && hasID:
			go c.handleServerRequest(env.ID, env.Method, env.Params)
		case env.Method != "":
			c.handleNotification(env.Method, env.Params)
		case hasID:
			var id int64
			if err := json.Unmarshal(env.ID, &id); err != nil {
				continue
			}
			c.pendMu.Lock()
			ch, ok := c.pending[id]
			if ok {
				delete(c.pending, id)
			}
			c.pendMu.Unlock()
			if ok {
				if env.Error != nil {
					ch <- lspRPCResult{err: fmt.Errorf("LSP error %d: %s", env.Error.Code, env.Error.Message)}
				} else {
					ch <- lspRPCResult{result: env.Result}
				}
			}
		}
	}
}

func (c *lspClient) handleServerRequest(rawID json.RawMessage, method string, params json.RawMessage) {
	var result any
	switch method {
	case "workspace/configuration":
		var p struct {
			Items []json.RawMessage `json:"items"`
		}
		_ = json.Unmarshal(params, &p)
		arr := make([]any, len(p.Items))
		result = arr
	case "window/workDoneProgress/create", "client/registerCapability", "client/unregisterCapability":
		result = nil
	default:
		result = nil
	}
	resp := map[string]any{
		"jsonrpc": "2.0",
		"id":      json.RawMessage(bytes.TrimSpace(rawID)),
		"result":  result,
	}
	_ = c.sendJSON(resp)
}

func (c *lspClient) handleNotification(method string, params json.RawMessage) {
	switch method {
	case "textDocument/publishDiagnostics":
		var p struct {
			URI         string          `json:"uri"`
			Diagnostics []LSPDiagnostic `json:"diagnostics"`
		}
		if err := json.Unmarshal(params, &p); err != nil || p.URI == "" {
			return
		}
		canon := FileURIToPath(p.URI)
		if canon == "" {
			return
		}
		c.stateMu.Lock()
		c.docPaths[canon] = true
		c.stateMu.Unlock()

		copied := make([]LSPDiagnostic, len(p.Diagnostics))
		copy(copied, p.Diagnostics)

		c.mgr.mu.Lock()
		if len(copied) == 0 {
			delete(c.mgr.diagnostics, canon)
		} else {
			c.mgr.diagnostics[canon] = copied
		}
		c.mgr.mu.Unlock()

		c.mgr.emit(LSPEvent{
			Kind:        "diagnostics",
			Mode:        c.key.mode,
			RootDir:     c.key.rootDir,
			URI:         p.URI,
			Path:        canon,
			Diagnostics: copied,
		})

	case "window/showMessage", "window/logMessage":
		var p struct {
			Type    int    `json:"type"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(params, &p); err != nil || p.Message == "" {
			return
		}
		c.mgr.appendLog(fmt.Sprintf("[%s] %s", c.cfg.Command, p.Message))
		if method == "window/showMessage" && p.Type == 1 {
			c.mgr.emit(LSPEvent{
				Kind:    "message",
				Mode:    c.key.mode,
				RootDir: c.key.rootDir,
				Message: fmt.Sprintf("[%s] %s", c.cfg.Command, p.Message),
			})
		}
	}
}

// Shutdown gracefully sends shutdown + exit, closes stdin, and terminates the process group.
func (c *lspClient) Shutdown() {
	if c == nil {
		return
	}
	c.shutdownOnce.Do(func() {
		c.stateMu.Lock()
		c.closed = true
		wasReady := c.state == "ready"
		c.stopDocTimersLocked()
		c.closeReadyLocked()
		c.stateMu.Unlock()

		c.failAllPending(errors.New("LSP client shut down"))

		if wasReady {
			ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
			_, _ = c.call(ctx, "shutdown", nil)
			cancel()
			_ = c.notify("exit", nil)
		}
		_ = c.stdin.Close()
		select {
		case <-c.waitDone:
		case <-time.After(500 * time.Millisecond):
			_ = terminateCommand(c.cmd)
			select {
			case <-c.waitDone:
			case <-time.After(500 * time.Millisecond):
			}
		}
		_ = c.stdout.Close()
		_ = c.stderr.Close()
	})
}
