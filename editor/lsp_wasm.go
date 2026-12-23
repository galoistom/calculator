//go:build js && wasm

package editor

import (
	"context"
	"sync"
	"time"
)

// LSPManager is a no-op stub on js/wasm where subprocess LSP servers are unavailable.
type LSPManager struct {
	mu      sync.Mutex
	configs map[string]LSPServerConfig
}

// NewLSPManager creates a stub LSPManager on js/wasm.
func NewLSPManager(_ func(LSPEvent)) *LSPManager {
	m := &LSPManager{configs: make(map[string]LSPServerConfig)}
	for _, cfg := range DefaultLSPServerConfigs() {
		m.RegisterServer(cfg)
	}
	return m
}

func (m *LSPManager) RegisterServer(cfg LSPServerConfig) {
	if m == nil || cfg.Mode == "" || cfg.Command == "" {
		return
	}
	m.mu.Lock()
	m.configs[cfg.Mode] = cfg
	m.mu.Unlock()
}

func (m *LSPManager) ServerConfig(mode string) (LSPServerConfig, bool) {
	if m == nil {
		return LSPServerConfig{}, false
	}
	m.mu.Lock()
	cfg, ok := m.configs[mode]
	m.mu.Unlock()
	return cfg, ok
}

func (*LSPManager) EnsureStarted(_, _ string) error                { return ErrLSPUnsupported }
func (*LSPManager) Start(_, _ string) error                        { return ErrLSPUnsupported }
func (*LSPManager) Restart(_, _ string) error                      { return ErrLSPUnsupported }
func (*LSPManager) Stop(_, _ string) bool                          { return false }
func (*LSPManager) StopAll()                                       {}
func (*LSPManager) DidOpen(_, _, _ string)                         {}
func (*LSPManager) DidChange(_, _, _ string, _ time.Duration)      {}
func (*LSPManager) FlushDidChange(_, _ string)                     {}
func (*LSPManager) DidSave(_, _, _ string)                         {}
func (*LSPManager) DidClose(_, _ string)                           {}
func (*LSPManager) NotifyFilesChanged(_, _ string, _ []string)     {}
func (*LSPManager) DiagnosticsForPath(_ string) []LSPDiagnostic    { return nil }
func (*LSPManager) AllDiagnostics() map[string][]LSPDiagnostic     { return nil }
func (*LSPManager) PositionEncoding(_, _ string) string            { return "utf-16" }
func (*LSPManager) BufferStatus(_, _ string) string                { return "" }
func (*LSPManager) Statuses() []LSPClientStatus                    { return nil }
func (*LSPManager) LogText() string                                { return "" }
func (*LSPManager) WaitReady(_ context.Context, _, _ string) error { return ErrLSPUnsupported }

func (*LSPManager) Hover(_ context.Context, _, _ string, _ LSPPosition) (*LSPHover, error) {
	return nil, ErrLSPUnsupported
}

func (*LSPManager) Definition(_ context.Context, _, _ string, _ LSPPosition) ([]LSPLocation, error) {
	return nil, ErrLSPUnsupported
}

func (*LSPManager) References(_ context.Context, _, _ string, _ LSPPosition, _ bool) ([]LSPLocation, error) {
	return nil, ErrLSPUnsupported
}

func (*LSPManager) Completion(_ context.Context, _, _ string, _ LSPPosition) ([]LSPCompletionItem, error) {
	return nil, ErrLSPUnsupported
}

func (*LSPManager) Format(_ context.Context, _, _ string, _ int, _ bool) ([]LSPTextEdit, error) {
	return nil, ErrLSPUnsupported
}

func (*LSPManager) Rename(_ context.Context, _, _ string, _ LSPPosition, _ string) (*LSPWorkspaceEdit, error) {
	return nil, ErrLSPUnsupported
}

func (*LSPManager) DocumentSymbols(_ context.Context, _, _ string) ([]LSPDocumentSymbol, error) {
	return nil, ErrLSPUnsupported
}

func (*LSPManager) CodeActions(_ context.Context, _, _ string, _ LSPRange, _ []LSPDiagnostic) ([]LSPCodeAction, error) {
	return nil, ErrLSPUnsupported
}

func (*LSPManager) SignatureHelp(_ context.Context, _, _ string, _ LSPPosition) (*LSPSignatureHelp, error) {
	return nil, ErrLSPUnsupported
}

func (*LSPManager) WorkspaceSymbols(_ context.Context, _, _, _ string) ([]LSPWorkspaceSymbol, error) {
	return nil, ErrLSPUnsupported
}

func (*LSPManager) SemanticTokensFull(_ context.Context, _, _ string) ([]LSPSemanticToken, error) {
	return nil, ErrLSPUnsupported
}
