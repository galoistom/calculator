package editor

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

var (
	// ErrLSPUnsupported is returned on platforms without subprocess support (e.g. js/wasm).
	ErrLSPUnsupported = errors.New("LSP is not supported on this platform")
	// ErrLSPNoServer is returned when no LSP server is registered for a buffer's mode.
	ErrLSPNoServer = errors.New("no LSP server configured for this mode")
	// ErrLSPNotInstalled is returned when the configured LSP executable cannot be found on PATH.
	ErrLSPNotInstalled = errors.New("LSP server executable not found")
	// ErrLSPNotReady is returned when a request is issued before initialization completes.
	ErrLSPNotReady = errors.New("LSP server is not ready")
)

// LSPServerConfig configures an LSP server command for a major mode.
type LSPServerConfig struct {
	Mode        string
	LanguageID  string
	Command     string
	Args        []string
	RootMarkers []string
}

// DefaultLSPServerConfigs returns the built-in LSP server configurations.
func DefaultLSPServerConfigs() []LSPServerConfig {
	return []LSPServerConfig{
		{
			Mode:        "go-mode",
			LanguageID:  "go",
			Command:     "gopls",
			RootMarkers: []string{"go.work", "go.mod", ".git"},
		},
		{
			Mode:        "rust-mode",
			LanguageID:  "rust",
			Command:     "rust-analyzer",
			RootMarkers: []string{"Cargo.toml", ".git"},
		},
		{
			Mode:        "python-mode",
			LanguageID:  "python",
			Command:     "pyright-langserver",
			Args:        []string{"--stdio"},
			RootMarkers: []string{"pyproject.toml", "setup.py", "pyrightconfig.json", ".git"},
		},
		{
			Mode:        "js-mode",
			LanguageID:  "javascript",
			Command:     "typescript-language-server",
			Args:        []string{"--stdio"},
			RootMarkers: []string{"package.json", "jsconfig.json", "tsconfig.json", ".git"},
		},
		{
			Mode:        "ts-mode",
			LanguageID:  "typescript",
			Command:     "typescript-language-server",
			Args:        []string{"--stdio"},
			RootMarkers: []string{"tsconfig.json", "package.json", ".git"},
		},
		{
			Mode:        "c-mode",
			LanguageID:  "c",
			Command:     "clangd",
			RootMarkers: []string{"compile_commands.json", "CMakeLists.txt", ".git"},
		},
		{
			Mode:        "cpp-mode",
			LanguageID:  "cpp",
			Command:     "clangd",
			RootMarkers: []string{"compile_commands.json", "CMakeLists.txt", ".git"},
		},
		{
			Mode:        "lua-mode",
			LanguageID:  "lua",
			Command:     "lua-language-server",
			RootMarkers: []string{".luarc.json", ".git"},
		},
	}
}

// LSPPosition is a 0-based line and character offset in the negotiated position encoding.
type LSPPosition struct {
	Line      int `json:"line"`
	Character int `json:"character"`
}

// LSPRange is a half-open range [Start, End) in a text document.
type LSPRange struct {
	Start LSPPosition `json:"start"`
	End   LSPPosition `json:"end"`
}

// LSPLocation identifies a range within a document URI.
type LSPLocation struct {
	URI   string   `json:"uri"`
	Range LSPRange `json:"range"`
}

// LSPDiagnostic represents a compiler/linter diagnostic reported by an LSP server.
// Severity uses LSP values: 1=Error, 2=Warning, 3=Information, 4=Hint.
type LSPDiagnostic struct {
	Range    LSPRange `json:"range"`
	Severity int      `json:"severity"`
	Source   string   `json:"source,omitempty"`
	Code     string   `json:"code,omitempty"`
	Message  string   `json:"message"`
}

// UnmarshalJSON accepts LSP diagnostic code values encoded as either JSON string or number.
func (d *LSPDiagnostic) UnmarshalJSON(data []byte) error {
	var raw struct {
		Range    LSPRange        `json:"range"`
		Severity int             `json:"severity"`
		Source   string          `json:"source"`
		Code     json.RawMessage `json:"code"`
		Message  string          `json:"message"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	d.Range = raw.Range
	d.Severity = raw.Severity
	d.Source = raw.Source
	d.Message = raw.Message
	d.Code = ""
	if len(raw.Code) > 0 && string(raw.Code) != "null" {
		var s string
		if err := json.Unmarshal(raw.Code, &s); err == nil {
			d.Code = s
		} else {
			d.Code = strings.TrimSpace(string(raw.Code))
		}
	}
	return nil
}

// LSPTextEdit replaces Range with NewText in a text document.
type LSPTextEdit struct {
	Range   LSPRange `json:"range"`
	NewText string   `json:"newText"`
}

// LSPCompletionItem is a normalized completion entry from textDocument/completion.
type LSPCompletionItem struct {
	Label               string
	Detail              string
	Documentation       string
	InsertText          string
	FilterText          string
	SortText            string
	Kind                int
	InsertTextFormat    int
	TextEdit            *LSPTextEdit
	AdditionalTextEdits []LSPTextEdit
}

// LSPHover holds normalized hover text and an optional target range.
type LSPHover struct {
	Contents string
	Range    *LSPRange
}

// LSPDocumentSymbol represents a symbol entry returned by textDocument/documentSymbol.
type LSPDocumentSymbol struct {
	Name           string
	Detail         string
	Kind           int
	Range          LSPRange
	SelectionRange LSPRange
}

// LSPWorkspaceEdit holds per-URI text edits normalized across changes and documentChanges.
type LSPWorkspaceEdit struct {
	Changes map[string][]LSPTextEdit
}

// LSPCodeAction represents a code action or command returned by textDocument/codeAction.
type LSPCodeAction struct {
	Title       string
	Kind        string
	Edit        *LSPWorkspaceEdit
	Command     string
	CommandArgs []json.RawMessage
	IsPreferred bool
}

// LSPParameterInfo describes a parameter within an LSPSignatureInfo.
type LSPParameterInfo struct {
	Label         string
	Documentation string
}

// LSPSignatureInfo describes a callable signature returned by textDocument/signatureHelp.
type LSPSignatureInfo struct {
	Label         string
	Documentation string
	Parameters    []LSPParameterInfo
}

// LSPSignatureHelp holds signature help results from textDocument/signatureHelp.
type LSPSignatureHelp struct {
	Signatures      []LSPSignatureInfo
	ActiveSignature int
	ActiveParameter int
}

// LSPWorkspaceSymbol represents a symbol entry returned by workspace/symbol.
type LSPWorkspaceSymbol struct {
	Name          string
	ContainerName string
	Kind          int
	Location      LSPLocation
}

// LSPSemanticToken represents a decoded semantic token from textDocument/semanticTokens/full.
type LSPSemanticToken struct {
	Line      int
	StartChar int
	Length    int
	Type      string
	Modifiers int
}

// LSPEvent reports asynchronous notifications from an LSP client to the editor UI.
type LSPEvent struct {
	Kind        string // "diagnostics", "status", "message", "exit"
	Mode        string
	RootDir     string
	URI         string
	Path        string
	Message     string
	Diagnostics []LSPDiagnostic
	Err         error
}

// LSPClientStatus summarizes the state of an active LSP client.
type LSPClientStatus struct {
	Mode       string
	Command    string
	RootDir    string
	State      string
	Encoding   string
	LastError  string
	OpenDocs   int
	ErrorCount int
	WarnCount  int
}

// ParseLSPHover parses null, MarkupContent, MarkedString, or []MarkedString hover results.
func ParseLSPHover(raw json.RawMessage) (*LSPHover, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var env struct {
		Contents json.RawMessage `json:"contents"`
		Range    *LSPRange       `json:"range"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, err
	}
	text := parseHoverContents(env.Contents)
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	return &LSPHover{Contents: text, Range: env.Range}, nil
}

func parseHoverContents(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var markup struct {
		Kind     string `json:"kind"`
		Language string `json:"language"`
		Value    string `json:"value"`
	}
	if err := json.Unmarshal(raw, &markup); err == nil && (markup.Value != "" || markup.Kind != "" || markup.Language != "") {
		if markup.Language != "" && markup.Kind == "" {
			return fmt.Sprintf("```%s\n%s\n```", markup.Language, markup.Value)
		}
		return markup.Value
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		parts := make([]string, 0, len(arr))
		for _, item := range arr {
			if part := strings.TrimSpace(parseHoverContents(item)); part != "" {
				parts = append(parts, part)
			}
		}
		return strings.Join(parts, "\n\n")
	}
	return ""
}

// ParseLSPLocations parses null, Location, []Location, or []LocationLink responses.
func ParseLSPLocations(raw json.RawMessage) ([]LSPLocation, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	if strings.HasPrefix(trimmed, "{") {
		var loc LSPLocation
		if err := json.Unmarshal(raw, &loc); err != nil {
			return nil, err
		}
		if loc.URI == "" {
			return nil, nil
		}
		return []LSPLocation{loc}, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, err
	}
	locs := make([]LSPLocation, 0, len(items))
	for _, item := range items {
		var rawLoc struct {
			URI                  string    `json:"uri"`
			Range                *LSPRange `json:"range"`
			TargetURI            string    `json:"targetUri"`
			TargetRange          *LSPRange `json:"targetRange"`
			TargetSelectionRange *LSPRange `json:"targetSelectionRange"`
		}
		if err := json.Unmarshal(item, &rawLoc); err != nil {
			return nil, err
		}
		if rawLoc.TargetURI != "" {
			rng := LSPRange{}
			if rawLoc.TargetSelectionRange != nil && !isZeroLSPRange(*rawLoc.TargetSelectionRange) {
				rng = *rawLoc.TargetSelectionRange
			} else if rawLoc.TargetRange != nil {
				rng = *rawLoc.TargetRange
			}
			locs = append(locs, LSPLocation{URI: rawLoc.TargetURI, Range: rng})
		} else if rawLoc.URI != "" {
			rng := LSPRange{}
			if rawLoc.Range != nil {
				rng = *rawLoc.Range
			}
			locs = append(locs, LSPLocation{URI: rawLoc.URI, Range: rng})
		}
	}
	return locs, nil
}

func isZeroLSPRange(r LSPRange) bool {
	return r.Start.Line == 0 && r.Start.Character == 0 && r.End.Line == 0 && r.End.Character == 0
}

// ParseLSPCompletionItems parses null, []CompletionItem, or CompletionList responses.
func ParseLSPCompletionItems(raw json.RawMessage) ([]LSPCompletionItem, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var rawItems []json.RawMessage
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal(raw, &rawItems); err != nil {
			return nil, err
		}
	} else {
		var list struct {
			IsIncomplete bool              `json:"isIncomplete"`
			Items        []json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, err
		}
		rawItems = list.Items
	}
	out := make([]LSPCompletionItem, 0, len(rawItems))
	for _, ri := range rawItems {
		var dto struct {
			Label               string          `json:"label"`
			Kind                int             `json:"kind"`
			Detail              string          `json:"detail"`
			Documentation       json.RawMessage `json:"documentation"`
			InsertText          string          `json:"insertText"`
			InsertTextFormat    int             `json:"insertTextFormat"`
			FilterText          string          `json:"filterText"`
			SortText            string          `json:"sortText"`
			TextEdit            json.RawMessage `json:"textEdit"`
			AdditionalTextEdits []LSPTextEdit   `json:"additionalTextEdits"`
		}
		if err := json.Unmarshal(ri, &dto); err != nil {
			return nil, err
		}
		item := LSPCompletionItem{
			Label:               dto.Label,
			Kind:                dto.Kind,
			Detail:              dto.Detail,
			Documentation:       parseHoverContents(dto.Documentation),
			InsertText:          dto.InsertText,
			InsertTextFormat:    dto.InsertTextFormat,
			FilterText:          dto.FilterText,
			SortText:            dto.SortText,
			AdditionalTextEdits: dto.AdditionalTextEdits,
		}
		if te := parseCompletionTextEdit(dto.TextEdit); te != nil {
			item.TextEdit = te
		}
		out = append(out, item)
	}
	return out, nil
}

func parseCompletionTextEdit(raw json.RawMessage) *LSPTextEdit {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	var te struct {
		Range   *LSPRange `json:"range"`
		Insert  *LSPRange `json:"insert"`
		Replace *LSPRange `json:"replace"`
		NewText string    `json:"newText"`
	}
	if err := json.Unmarshal(raw, &te); err != nil {
		return nil
	}
	switch {
	case te.Range != nil:
		return &LSPTextEdit{Range: *te.Range, NewText: te.NewText}
	case te.Insert != nil:
		return &LSPTextEdit{Range: *te.Insert, NewText: te.NewText}
	case te.Replace != nil:
		return &LSPTextEdit{Range: *te.Replace, NewText: te.NewText}
	default:
		return nil
	}
}

// ParseLSPDocumentSymbols parses null, hierarchical []DocumentSymbol, or flat []SymbolInformation.
func ParseLSPDocumentSymbols(raw json.RawMessage) ([]LSPDocumentSymbol, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return nil, err
	}
	var out []LSPDocumentSymbol
	for _, ri := range rawItems {
		flattenDocumentSymbol(ri, "", &out)
	}
	return out, nil
}

func flattenDocumentSymbol(raw json.RawMessage, prefix string, out *[]LSPDocumentSymbol) {
	var dto struct {
		Name           string            `json:"name"`
		Detail         string            `json:"detail"`
		Kind           int               `json:"kind"`
		Range          *LSPRange         `json:"range"`
		SelectionRange *LSPRange         `json:"selectionRange"`
		Children       []json.RawMessage `json:"children"`
		Location       *LSPLocation      `json:"location"`
		ContainerName  string            `json:"containerName"`
	}
	if err := json.Unmarshal(raw, &dto); err != nil || dto.Name == "" {
		return
	}
	fullName := dto.Name
	if prefix != "" {
		fullName = prefix + "." + dto.Name
	} else if dto.ContainerName != "" && dto.Location != nil {
		fullName = dto.ContainerName + "." + dto.Name
	}
	var rng, sel LSPRange
	switch {
	case dto.SelectionRange != nil:
		sel = *dto.SelectionRange
		if dto.Range != nil {
			rng = *dto.Range
		} else {
			rng = sel
		}
	case dto.Range != nil:
		rng = *dto.Range
		sel = rng
	case dto.Location != nil:
		rng = dto.Location.Range
		sel = dto.Location.Range
	}
	*out = append(*out, LSPDocumentSymbol{
		Name:           fullName,
		Detail:         dto.Detail,
		Kind:           dto.Kind,
		Range:          rng,
		SelectionRange: sel,
	})
	for _, ch := range dto.Children {
		flattenDocumentSymbol(ch, fullName, out)
	}
}

// ParseLSPWorkspaceEdit normalizes WorkspaceEdit responses across both changes and documentChanges.
func ParseLSPWorkspaceEdit(raw json.RawMessage) (*LSPWorkspaceEdit, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return &LSPWorkspaceEdit{Changes: map[string][]LSPTextEdit{}}, nil
	}
	var dto struct {
		Changes         map[string][]LSPTextEdit `json:"changes"`
		DocumentChanges []json.RawMessage        `json:"documentChanges"`
	}
	if err := json.Unmarshal(raw, &dto); err != nil {
		return nil, err
	}
	out := &LSPWorkspaceEdit{Changes: make(map[string][]LSPTextEdit)}
	for uri, edits := range dto.Changes {
		if len(edits) > 0 {
			out.Changes[uri] = append(out.Changes[uri], edits...)
		}
	}
	for _, dc := range dto.DocumentChanges {
		var tde struct {
			TextDocument struct {
				URI string `json:"uri"`
			} `json:"textDocument"`
			Edits []LSPTextEdit `json:"edits"`
		}
		if err := json.Unmarshal(dc, &tde); err == nil && tde.TextDocument.URI != "" && len(tde.Edits) > 0 {
			out.Changes[tde.TextDocument.URI] = append(out.Changes[tde.TextDocument.URI], tde.Edits...)
		}
	}
	return out, nil
}

// ParseLSPCodeActions parses null or [](CodeAction | Command) responses from textDocument/codeAction.
func ParseLSPCodeActions(raw json.RawMessage) ([]LSPCodeAction, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return nil, err
	}
	out := make([]LSPCodeAction, 0, len(rawItems))
	for _, ri := range rawItems {
		var dto struct {
			Title       string            `json:"title"`
			Kind        string            `json:"kind"`
			Edit        json.RawMessage   `json:"edit"`
			Command     json.RawMessage   `json:"command"`
			Arguments   []json.RawMessage `json:"arguments"`
			IsPreferred bool              `json:"isPreferred"`
		}
		if err := json.Unmarshal(ri, &dto); err != nil {
			return nil, err
		}
		if dto.Title == "" {
			continue
		}
		action := LSPCodeAction{
			Title:       dto.Title,
			Kind:        dto.Kind,
			IsPreferred: dto.IsPreferred,
		}
		if editTrimmed := strings.TrimSpace(string(dto.Edit)); editTrimmed != "" && editTrimmed != "null" {
			we, err := ParseLSPWorkspaceEdit(dto.Edit)
			if err != nil {
				return nil, err
			}
			if len(we.Changes) > 0 {
				action.Edit = we
			}
		}
		cmdTrimmed := strings.TrimSpace(string(dto.Command))
		if cmdTrimmed != "" && cmdTrimmed != "null" {
			if strings.HasPrefix(cmdTrimmed, "\"") {
				var cmdName string
				if err := json.Unmarshal(dto.Command, &cmdName); err == nil {
					action.Command = cmdName
					action.CommandArgs = dto.Arguments
				}
			} else if strings.HasPrefix(cmdTrimmed, "{") {
				var nested struct {
					Command   string            `json:"command"`
					Arguments []json.RawMessage `json:"arguments"`
				}
				if err := json.Unmarshal(dto.Command, &nested); err == nil {
					action.Command = nested.Command
					action.CommandArgs = nested.Arguments
				}
			}
		}
		out = append(out, action)
	}
	return out, nil
}

// ParseLSPSignatureHelp parses null or SignatureHelp responses from textDocument/signatureHelp.
func ParseLSPSignatureHelp(raw json.RawMessage) (*LSPSignatureHelp, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var dto struct {
		Signatures []struct {
			Label         string          `json:"label"`
			Documentation json.RawMessage `json:"documentation"`
			Parameters    []struct {
				Label         json.RawMessage `json:"label"`
				Documentation json.RawMessage `json:"documentation"`
			} `json:"parameters"`
		} `json:"signatures"`
		ActiveSignature int `json:"activeSignature"`
		ActiveParameter int `json:"activeParameter"`
	}
	if err := json.Unmarshal(raw, &dto); err != nil {
		return nil, err
	}
	if len(dto.Signatures) == 0 {
		return nil, nil
	}
	out := &LSPSignatureHelp{
		Signatures:      make([]LSPSignatureInfo, 0, len(dto.Signatures)),
		ActiveSignature: dto.ActiveSignature,
		ActiveParameter: dto.ActiveParameter,
	}
	for _, s := range dto.Signatures {
		params := make([]LSPParameterInfo, 0, len(s.Parameters))
		for _, p := range s.Parameters {
			pLabel := parseParameterLabel(s.Label, p.Label)
			params = append(params, LSPParameterInfo{
				Label:         pLabel,
				Documentation: parseHoverContents(p.Documentation),
			})
		}
		out.Signatures = append(out.Signatures, LSPSignatureInfo{
			Label:         s.Label,
			Documentation: parseHoverContents(s.Documentation),
			Parameters:    params,
		})
	}
	return out, nil
}

func parseParameterLabel(sigLabel string, raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return ""
	}
	if strings.HasPrefix(trimmed, "\"") {
		var s string
		if err := json.Unmarshal(raw, &s); err == nil {
			return s
		}
		return ""
	}
	var span [2]int
	if err := json.Unmarshal(raw, &span); err == nil && span[0] >= 0 && span[1] >= span[0] {
		runes := []rune(sigLabel)
		if span[1] <= len(runes) {
			return string(runes[span[0]:span[1]])
		}
	}
	return ""
}

// FormatLSPSignatureHelp formats the active signature and optional documentation concisely.
func FormatLSPSignatureHelp(sh *LSPSignatureHelp) string {
	if sh == nil || len(sh.Signatures) == 0 {
		return ""
	}
	sigIdx := sh.ActiveSignature
	if sigIdx < 0 || sigIdx >= len(sh.Signatures) {
		sigIdx = 0
	}
	sig := sh.Signatures[sigIdx]
	label := strings.TrimSpace(sig.Label)
	doc := ""
	if sh.ActiveParameter >= 0 && sh.ActiveParameter < len(sig.Parameters) {
		doc = strings.TrimSpace(sig.Parameters[sh.ActiveParameter].Documentation)
	}
	if doc == "" {
		doc = strings.TrimSpace(sig.Documentation)
	}
	if doc == "" {
		return label
	}
	if label == "" {
		return doc
	}
	return label + "\n" + doc
}

// ParseLSPWorkspaceSymbols parses null or [](SymbolInformation | WorkspaceSymbol) responses.
func ParseLSPWorkspaceSymbols(raw json.RawMessage) ([]LSPWorkspaceSymbol, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var rawItems []json.RawMessage
	if err := json.Unmarshal(raw, &rawItems); err != nil {
		return nil, err
	}
	out := make([]LSPWorkspaceSymbol, 0, len(rawItems))
	for _, ri := range rawItems {
		var dto struct {
			Name          string      `json:"name"`
			ContainerName string      `json:"containerName"`
			Kind          int         `json:"kind"`
			Location      LSPLocation `json:"location"`
		}
		if err := json.Unmarshal(ri, &dto); err != nil {
			return nil, err
		}
		if dto.Name == "" || dto.Location.URI == "" {
			continue
		}
		out = append(out, LSPWorkspaceSymbol{
			Name:          dto.Name,
			ContainerName: dto.ContainerName,
			Kind:          dto.Kind,
			Location:      dto.Location,
		})
	}
	return out, nil
}

// DecodeLSPSemanticTokens decodes LSP delta-encoded semantic token quintuplets
// (deltaLine, deltaStartChar, length, tokenTypeIdx, tokenModifiers).
func DecodeLSPSemanticTokens(data []int, tokenTypes []string) []LSPSemanticToken {
	n := len(data) / 5
	if n == 0 {
		return nil
	}
	out := make([]LSPSemanticToken, 0, n)
	line := 0
	col := 0
	for i := 0; i+4 < len(data); i += 5 {
		deltaLine := data[i]
		deltaChar := data[i+1]
		length := data[i+2]
		typeIdx := data[i+3]
		mods := data[i+4]
		if deltaLine > 0 {
			line += deltaLine
			col = deltaChar
		} else {
			col += deltaChar
		}
		tokType := ""
		if typeIdx >= 0 && typeIdx < len(tokenTypes) {
			tokType = tokenTypes[typeIdx]
		}
		out = append(out, LSPSemanticToken{
			Line:      line,
			StartChar: col,
			Length:    length,
			Type:      tokType,
			Modifiers: mods,
		})
	}
	return out
}

// StripLSPSnippet removes simple LSP snippet placeholders ($0, $1, ${1:default}, escaped \$).
func StripLSPSnippet(s string) string {
	if !strings.ContainsRune(s, '$') && !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\\' && i+1 < len(s) {
			next := s[i+1]
			if next == '$' || next == '}' || next == '\\' {
				b.WriteByte(next)
				i += 2
				continue
			}
		}
		if s[i] == '$' && i+1 < len(s) {
			if s[i+1] == '{' {
				j := i + 2
				for j < len(s) && s[j] >= '0' && s[j] <= '9' {
					j++
				}
				if j > i+2 && j < len(s) {
					if s[j] == '}' {
						i = j + 1
						continue
					}
					if s[j] == ':' {
						contentStart := j + 1
						depth := 1
						k := contentStart
						for k < len(s) && depth > 0 {
							if s[k] == '\\' && k+1 < len(s) {
								k += 2
								continue
							}
							if s[k] == '$' && k+1 < len(s) && s[k+1] == '{' {
								depth++
								k += 2
								continue
							}
							if s[k] == '}' {
								depth--
								if depth == 0 {
									break
								}
							}
							k++
						}
						if depth == 0 {
							b.WriteString(StripLSPSnippet(s[contentStart:k]))
							i = k + 1
							continue
						}
					}
				}
			} else if s[i+1] >= '0' && s[i+1] <= '9' {
				j := i + 1
				for j < len(s) && s[j] >= '0' && s[j] <= '9' {
					j++
				}
				i = j
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// CanonicalLSPPath expands "~", resolves an absolute path, and evaluates symlinks
// (falling back to the parent directory when the target file does not yet exist).
func CanonicalLSPPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	path = ExpandUserPath(path)
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	if resolvedDir, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Clean(filepath.Join(resolvedDir, base))
	}
	return filepath.Clean(path)
}

// PathToFileURI converts a local filesystem path into a canonical RFC 8089 file:// URI.
func PathToFileURI(path string) string {
	if path == "" {
		return ""
	}
	canon := CanonicalLSPPath(path)
	slashed := filepath.ToSlash(canon)
	if len(slashed) >= 2 && isASCIIAlpha(slashed[0]) && slashed[1] == ':' {
		slashed = "/" + slashed
	} else if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := &url.URL{Scheme: "file", Path: slashed}
	return u.String()
}

// FileURIToPath converts a file:// URI into a canonical local filesystem path.
func FileURIToPath(uri string) string {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return ""
	}
	u, err := url.Parse(uri)
	if err != nil {
		return ""
	}
	if !strings.EqualFold(u.Scheme, "file") {
		if u.Scheme == "" {
			return CanonicalLSPPath(uri)
		}
		return ""
	}
	p := u.Path
	if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
		p = "//" + u.Host + p
	} else if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && isASCIIAlpha(p[1]) && p[2] == ':' {
		p = p[1:]
	}
	return CanonicalLSPPath(filepath.FromSlash(p))
}

// FindProjectRoot locates the project root directory for filePath by walking upward
// for each marker in priority order (so e.g. go.work takes precedence over go.mod and .git).
func FindProjectRoot(filePath string, markers []string) string {
	canon := CanonicalLSPPath(filePath)
	if canon == "" {
		if wd, err := os.Getwd(); err == nil {
			return CanonicalLSPPath(wd)
		}
		return "."
	}
	dir := canon
	if info, err := os.Stat(canon); err != nil || !info.IsDir() {
		dir = filepath.Dir(canon)
	}
	for _, marker := range markers {
		if marker == "" {
			continue
		}
		cur := dir
		for {
			if _, err := os.Stat(filepath.Join(cur, marker)); err == nil {
				return cur
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	return dir
}

func normalizeLSPEncoding(encoding string) string {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "utf-8", "utf8":
		return "utf-8"
	case "utf-32", "utf32":
		return "utf-32"
	default:
		return "utf-16"
	}
}

// LineByteOffsetToLSPCol converts a byte offset within lineText into a column offset
// in the negotiated LSP encoding (utf-16 default, utf-8, or utf-32).
func LineByteOffsetToLSPCol(lineText string, byteOff int, encoding string) int {
	if byteOff <= 0 {
		return 0
	}
	if byteOff > len(lineText) {
		byteOff = len(lineText)
	}
	switch normalizeLSPEncoding(encoding) {
	case "utf-8":
		return byteOff
	case "utf-32":
		return utf8.RuneCountInString(lineText[:byteOff])
	default:
		units := 0
		for _, r := range lineText[:byteOff] {
			units += utf16.RuneLen(r)
		}
		return units
	}
}

// LineLSPColToByteOffset converts an LSP column offset within lineText into a valid
// UTF-8 byte offset clamped to [0, len(lineText)].
func LineLSPColToByteOffset(lineText string, col int, encoding string) int {
	if col <= 0 || len(lineText) == 0 {
		return 0
	}
	switch normalizeLSPEncoding(encoding) {
	case "utf-8":
		if col >= len(lineText) {
			return len(lineText)
		}
		// Ensure valid UTF-8 boundary without splitting a multi-byte rune.
		off := col
		for off > 0 && !utf8.RuneStart(lineText[off]) {
			off--
		}
		return off
	case "utf-32":
		count := 0
		for i := range lineText {
			if count >= col {
				return i
			}
			count++
		}
		return len(lineText)
	default:
		units := 0
		for i, r := range lineText {
			if units >= col {
				return i
			}
			units += utf16.RuneLen(r)
			if units > col {
				return i
			}
		}
		return len(lineText)
	}
}

// BufferOffsetToLSPPosition converts a byte offset in buf into a 0-based LSPPosition.
func BufferOffsetToLSPPosition(buf *Buffer, byteOff int, encoding string) LSPPosition {
	if buf == nil {
		return LSPPosition{}
	}
	byteOff = clampOffset(byteOff, buf.Len())
	line := buf.OffsetToLine(byteOff)
	lineStart, lineEnd := buf.LineBounds(line)
	rel := byteOff - lineStart
	if rel <= 0 {
		return LSPPosition{Line: line, Character: 0}
	}
	lineText := buf.ReadAt(lineStart, lineEnd-lineStart)
	return LSPPosition{
		Line:      line,
		Character: LineByteOffsetToLSPCol(lineText, rel, encoding),
	}
}

// LSPPositionToBufferOffset converts a 0-based LSPPosition into a clamped byte offset in buf.
func LSPPositionToBufferOffset(buf *Buffer, pos LSPPosition, encoding string) int {
	if buf == nil {
		return 0
	}
	totalLines := buf.LineCount()
	if pos.Line < 0 {
		return 0
	}
	if pos.Line >= totalLines {
		return buf.Len()
	}
	lineStart, lineEnd := buf.LineBounds(pos.Line)
	lineText := buf.ReadAt(lineStart, lineEnd-lineStart)
	return lineStart + LineLSPColToByteOffset(lineText, pos.Character, encoding)
}

type resolvedLSPEdit struct {
	start   int
	end     int
	newText string
}

// ApplyLSPTextEdits resolves all edits against the initial buffer, sorts them in
// reverse order, and applies them atomically in a single undo group.
func ApplyLSPTextEdits(buf *Buffer, edits []LSPTextEdit, encoding string) int {
	if buf == nil || buf.ReadOnly() || len(edits) == 0 {
		return 0
	}
	resolved := make([]resolvedLSPEdit, 0, len(edits))
	for _, ed := range edits {
		s := LSPPositionToBufferOffset(buf, ed.Range.Start, encoding)
		e := LSPPositionToBufferOffset(buf, ed.Range.End, encoding)
		if e < s {
			s, e = e, s
		}
		resolved = append(resolved, resolvedLSPEdit{start: s, end: e, newText: ed.NewText})
	}
	sort.SliceStable(resolved, func(i, j int) bool {
		if resolved[i].start != resolved[j].start {
			return resolved[i].start > resolved[j].start
		}
		return resolved[i].end > resolved[j].end
	})
	buf.BeginUndoGroup()
	defer buf.EndUndoGroup()
	for _, ed := range resolved {
		if ed.end > ed.start {
			buf.Delete(ed.start, ed.end-ed.start)
		}
		if len(ed.newText) > 0 {
			buf.Insert(ed.start, ed.newText)
		}
	}
	return len(resolved)
}

// ApplyLSPTextEditsToString applies LSP text edits to an in-memory string (used for closed files).
func ApplyLSPTextEditsToString(src string, edits []LSPTextEdit, encoding string) string {
	if len(edits) == 0 {
		return src
	}
	tmp := NewBuffer("", src)
	ApplyLSPTextEdits(tmp, edits, encoding)
	return tmp.Text()
}

func isLSPIdentRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// ApplyLSPCompletionItem applies item (primary TextEdit or word-prefix replacement plus
// any AdditionalTextEdits such as auto-imports) in a single undo group and positions the
// buffer cursor right after the inserted completion text.
func ApplyLSPCompletionItem(buf *Buffer, point int, item LSPCompletionItem, encoding string) (int, bool) {
	if buf == nil || buf.ReadOnly() {
		return point, false
	}
	point = clampOffset(point, buf.Len())

	var primary resolvedLSPEdit
	if item.TextEdit != nil {
		s := LSPPositionToBufferOffset(buf, item.TextEdit.Range.Start, encoding)
		e := LSPPositionToBufferOffset(buf, item.TextEdit.Range.End, encoding)
		if e < s {
			s, e = e, s
		}
		nt := item.TextEdit.NewText
		if item.InsertTextFormat == 2 {
			nt = StripLSPSnippet(nt)
		}
		primary = resolvedLSPEdit{start: s, end: e, newText: nt}
	} else {
		// Replace the identifier prefix immediately before point.
		line := buf.OffsetToLine(point)
		lineStart, _ := buf.LineBounds(line)
		prefix := buf.ReadAt(lineStart, point-lineStart)
		wordStart := len(prefix)
		for wordStart > 0 {
			r, sz := utf8.DecodeLastRuneInString(prefix[:wordStart])
			if !isLSPIdentRune(r) {
				break
			}
			wordStart -= sz
		}
		nt := item.InsertText
		if nt == "" {
			nt = item.Label
		}
		if item.InsertTextFormat == 2 {
			nt = StripLSPSnippet(nt)
		}
		primary = resolvedLSPEdit{
			start:   lineStart + wordStart,
			end:     point,
			newText: nt,
		}
	}

	all := make([]resolvedLSPEdit, 0, 1+len(item.AdditionalTextEdits))
	all = append(all, primary)
	deltaBefore := 0
	for _, add := range item.AdditionalTextEdits {
		s := LSPPositionToBufferOffset(buf, add.Range.Start, encoding)
		e := LSPPositionToBufferOffset(buf, add.Range.End, encoding)
		if e < s {
			s, e = e, s
		}
		all = append(all, resolvedLSPEdit{start: s, end: e, newText: add.NewText})
		if e <= primary.start {
			deltaBefore += len(add.NewText) - (e - s)
		}
	}

	sort.SliceStable(all, func(i, j int) bool {
		if all[i].start != all[j].start {
			return all[i].start > all[j].start
		}
		return all[i].end > all[j].end
	})

	buf.BeginUndoGroup()
	for _, ed := range all {
		if ed.end > ed.start {
			buf.Delete(ed.start, ed.end-ed.start)
		}
		if len(ed.newText) > 0 {
			buf.Insert(ed.start, ed.newText)
		}
	}
	newPoint := clampOffset(primary.start+len(primary.newText)+deltaBefore, buf.Len())
	buf.SetPoint(newPoint)
	buf.EndUndoGroup()
	return newPoint, true
}

func lspSeverityRank(sev int) int {
	if sev <= 0 {
		return 1 // treat unspecified severity as Error
	}
	return sev
}

func lspSeverityColor(sev int, theme Theme) Color {
	switch lspSeverityRank(sev) {
	case 1:
		return theme.Red
	case 2:
		return theme.Yellow
	default:
		return theme.Cyan
	}
}

// DiagnosticSpansForLine produces sorted, non-overlapping underline Spans for all
// diagnostics intersecting 0-based line, keeping the highest severity on overlaps.
func DiagnosticSpansForLine(buf *Buffer, line int, text string, diags []LSPDiagnostic, encoding string, theme Theme) []Span {
	if len(diags) == 0 || line < 0 {
		return nil
	}
	type seg struct {
		start int
		end   int
		sev   int
	}
	var segs []seg
	for _, d := range diags {
		if d.Range.Start.Line > line || d.Range.End.Line < line {
			continue
		}
		start := 0
		if d.Range.Start.Line == line {
			start = LineLSPColToByteOffset(text, d.Range.Start.Character, encoding)
		}
		end := len(text)
		if d.Range.End.Line == line {
			end = LineLSPColToByteOffset(text, d.Range.End.Character, encoding)
		}
		if end < start {
			start, end = end, start
		}
		if start == end {
			if start < len(text) {
				_, sz := utf8.DecodeRuneInString(text[start:])
				end = start + sz
			} else {
				continue
			}
		}
		if end > len(text) {
			end = len(text)
		}
		if start < end {
			segs = append(segs, seg{start: start, end: end, sev: lspSeverityRank(d.Severity)})
		}
	}
	if len(segs) == 0 {
		return nil
	}
	points := make([]int, 0, len(segs)*2)
	for _, s := range segs {
		points = append(points, s.start, s.end)
	}
	points = uniqueSortedInts(points)
	out := make([]Span, 0, len(points))
	for i := 0; i+1 < len(points); i++ {
		lo, hi := points[i], points[i+1]
		if lo >= hi {
			continue
		}
		bestSev := 0
		for _, s := range segs {
			if s.start <= lo && hi <= s.end {
				if bestSev == 0 || s.sev < bestSev {
					bestSev = s.sev
				}
			}
		}
		if bestSev == 0 {
			continue
		}
		sp := Span{
			Start: lo,
			End:   hi,
			FG:    lspSeverityColor(bestSev, theme),
			Attr:  AttrUnderline,
		}
		if n := len(out); n > 0 && out[n-1].End == sp.Start && out[n-1].FG == sp.FG && out[n-1].BG == sp.BG && out[n-1].Attr == sp.Attr {
			out[n-1].End = sp.End
		} else {
			out = append(out, sp)
		}
	}
	_ = buf
	return out
}

// MergeOverlaySpans merges overlay spans on top of base syntax spans. Overlay FG/BG
// override base when Set, and overlay Attr flags are ORed onto base Attr.
func MergeOverlaySpans(base, overlay []Span) []Span {
	if len(overlay) == 0 {
		return base
	}
	if len(base) == 0 {
		return overlay
	}
	points := make([]int, 0, (len(base)+len(overlay))*2)
	for _, s := range base {
		if s.End > s.Start {
			points = append(points, s.Start, s.End)
		}
	}
	for _, s := range overlay {
		if s.End > s.Start {
			points = append(points, s.Start, s.End)
		}
	}
	if len(points) == 0 {
		return nil
	}
	points = uniqueSortedInts(points)
	out := make([]Span, 0, len(points))
	bi, oi := 0, 0
	for i := 0; i+1 < len(points); i++ {
		lo, hi := points[i], points[i+1]
		if lo >= hi {
			continue
		}
		for bi < len(base) && base[bi].End <= lo {
			bi++
		}
		for oi < len(overlay) && overlay[oi].End <= lo {
			oi++
		}
		hasBase := bi < len(base) && base[bi].Start <= lo && hi <= base[bi].End
		hasOv := oi < len(overlay) && overlay[oi].Start <= lo && hi <= overlay[oi].End
		if !hasBase && !hasOv {
			continue
		}
		var merged Span
		merged.Start = lo
		merged.End = hi
		if hasBase {
			merged.FG = base[bi].FG
			merged.BG = base[bi].BG
			merged.Attr = base[bi].Attr
		}
		if hasOv {
			ov := overlay[oi]
			if ov.FG.Set {
				merged.FG = ov.FG
			}
			if ov.BG.Set && !ov.BG.Transparent {
				merged.BG = ov.BG
			}
			merged.Attr |= ov.Attr
		}
		if n := len(out); n > 0 && out[n-1].End == merged.Start && out[n-1].FG == merged.FG && out[n-1].BG == merged.BG && out[n-1].Attr == merged.Attr {
			out[n-1].End = merged.End
		} else {
			out = append(out, merged)
		}
	}
	return out
}

func uniqueSortedInts(nums []int) []int {
	if len(nums) <= 1 {
		return nums
	}
	sort.Ints(nums)
	w := 1
	for i := 1; i < len(nums); i++ {
		if nums[i] != nums[w-1] {
			nums[w] = nums[i]
			w++
		}
	}
	return nums[:w]
}

// LSPDiagnosticSeverityLabel returns a short display label for an LSP diagnostic severity.
func LSPDiagnosticSeverityLabel(sev int) string {
	switch lspSeverityRank(sev) {
	case 1:
		return "Error"
	case 2:
		return "Warning"
	case 3:
		return "Info"
	case 4:
		return "Hint"
	default:
		return "Error"
	}
}

// FormatLSPDiagnosticSummary formats a single diagnostic line with optional source/code.
func FormatLSPDiagnosticSummary(d LSPDiagnostic) string {
	label := LSPDiagnosticSeverityLabel(d.Severity)
	meta := d.Source
	if d.Code != "" {
		if meta != "" {
			meta += " " + d.Code
		} else {
			meta = d.Code
		}
	}
	msg := strings.TrimSpace(d.Message)
	if meta != "" {
		return fmt.Sprintf("[%s] %s (%s)", label, msg, meta)
	}
	return fmt.Sprintf("[%s] %s", label, msg)
}

// FormatLSPLineCol converts a 0-based LSP position to a 1-based "line:col" string.
func FormatLSPLineCol(pos LSPPosition) string {
	return strconv.Itoa(pos.Line+1) + ":" + strconv.Itoa(pos.Character+1)
}
