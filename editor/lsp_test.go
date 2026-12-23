package editor

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLSPURIConversion(t *testing.T) {
	dir := t.TempDir()
	spaced := filepath.Join(dir, "my dir", "hello 世界.go")
	if err := os.MkdirAll(filepath.Dir(spaced), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spaced, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	uri := PathToFileURI(spaced)
	if !strings.HasPrefix(uri, "file://") {
		t.Fatalf("expected file:// URI, got %q", uri)
	}
	if !strings.Contains(uri, "my%20dir") {
		t.Fatalf("expected escaped space in URI, got %q", uri)
	}
	back := FileURIToPath(uri)
	want := CanonicalLSPPath(spaced)
	if back != want {
		t.Fatalf("roundtrip mismatch: got %q, want %q", back, want)
	}

	// Non-existent file under symlinked/existing parent directory still canonicalizes cleanly.
	nonExistent := filepath.Join(dir, "future.go")
	if got := FileURIToPath(PathToFileURI(nonExistent)); got != CanonicalLSPPath(nonExistent) {
		t.Fatalf("non-existent roundtrip mismatch: got %q, want %q", got, CanonicalLSPPath(nonExistent))
	}
}

func TestFindProjectRoot(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "sub", "pkg")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(nested, "main.go")
	if err := os.WriteFile(src, []byte("package pkg\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	markers := []string{"go.work", "go.mod", ".git"}
	canonNested := CanonicalLSPPath(nested)
	if got := FindProjectRoot(src, markers); got != canonNested {
		t.Fatalf("fallback root = %q, want %q", got, canonNested)
	}

	// .git at root.
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := FindProjectRoot(src, markers); got != CanonicalLSPPath(root) {
		t.Fatalf(".git root = %q, want %q", got, CanonicalLSPPath(root))
	}

	// go.mod closer in sub/ beats .git in root.
	subDir := filepath.Join(root, "sub")
	if err := os.WriteFile(filepath.Join(subDir, "go.mod"), []byte("module example.com/sub\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := FindProjectRoot(src, markers); got != CanonicalLSPPath(subDir) {
		t.Fatalf("go.mod root = %q, want %q", got, CanonicalLSPPath(subDir))
	}

	// go.work at root takes precedence over go.mod in sub/.
	if err := os.WriteFile(filepath.Join(root, "go.work"), []byte("go 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := FindProjectRoot(src, markers); got != CanonicalLSPPath(root) {
		t.Fatalf("go.work root = %q, want %q", got, CanonicalLSPPath(root))
	}
}

func TestLSPPositionEncoding(t *testing.T) {
	// Line: "a你😀b"
	// bytes: a(0..1), 你(1..4), 😀(4..8), b(8..9)
	// utf-16: a(0), 你(1), 😀(2..4), b(4)
	// utf-32: a(0), 你(1), 😀(2), b(3)
	line := "a你😀b"
	buf := NewBuffer("pos.go", "first\n"+line+"\nlast")

	cases := []struct {
		byteOff int
		utf16   int
		utf8    int
		utf32   int
	}{
		{0, 0, 0, 0},
		{1, 1, 1, 1},
		{4, 2, 4, 2},
		{8, 4, 8, 3},
		{9, 5, 9, 4},
	}
	for _, tc := range cases {
		abs := buf.LineStartOffset(1) + tc.byteOff
		if got := BufferOffsetToLSPPosition(buf, abs, "utf-16"); got != (LSPPosition{Line: 1, Character: tc.utf16}) {
			t.Errorf("utf-16 offset %d -> %+v, want char %d", tc.byteOff, got, tc.utf16)
		}
		if got := LSPPositionToBufferOffset(buf, LSPPosition{Line: 1, Character: tc.utf16}, "utf-16"); got != abs {
			t.Errorf("utf-16 char %d -> %d, want %d", tc.utf16, got, abs)
		}
		if got := BufferOffsetToLSPPosition(buf, abs, "utf-8"); got != (LSPPosition{Line: 1, Character: tc.utf8}) {
			t.Errorf("utf-8 offset %d -> %+v, want char %d", tc.byteOff, got, tc.utf8)
		}
		if got := LSPPositionToBufferOffset(buf, LSPPosition{Line: 1, Character: tc.utf8}, "utf-8"); got != abs {
			t.Errorf("utf-8 char %d -> %d, want %d", tc.utf8, got, abs)
		}
		if got := BufferOffsetToLSPPosition(buf, abs, "utf-32"); got != (LSPPosition{Line: 1, Character: tc.utf32}) {
			t.Errorf("utf-32 offset %d -> %+v, want char %d", tc.byteOff, got, tc.utf32)
		}
		if got := LSPPositionToBufferOffset(buf, LSPPosition{Line: 1, Character: tc.utf32}, "utf-32"); got != abs {
			t.Errorf("utf-32 char %d -> %d, want %d", tc.utf32, got, abs)
		}
	}

	// Splitting a surrogate pair in UTF-16 clamps cleanly to rune start (offset 4).
	if got := LineLSPColToByteOffset(line, 3, "utf-16"); got != 4 {
		t.Errorf("mid-surrogate utf-16 col 3 -> %d, want 4", got)
	}
	// Splitting a UTF-8 byte sequence clamps cleanly to rune start (offset 1).
	if got := LineLSPColToByteOffset(line, 2, "utf-8"); got != 1 {
		t.Errorf("mid-rune utf-8 col 2 -> %d, want 1", got)
	}
}

func TestApplyLSPTextEditsAndCompletion(t *testing.T) {
	// 1. Multi-edit reverse application in a single undo group.
	buf := NewBuffer("edit.go", "package main\n\nfunc main() {\n\tfoo()\n\tbar()\n}\n")
	edits := []LSPTextEdit{
		{Range: LSPRange{Start: LSPPosition{Line: 3, Character: 1}, End: LSPPosition{Line: 3, Character: 4}}, NewText: "alpha"},
		{Range: LSPRange{Start: LSPPosition{Line: 4, Character: 1}, End: LSPPosition{Line: 4, Character: 4}}, NewText: "betaLong"},
	}
	if n := ApplyLSPTextEdits(buf, edits, "utf-16"); n != 2 {
		t.Fatalf("ApplyLSPTextEdits returned %d, want 2", n)
	}
	want := "package main\n\nfunc main() {\n\talpha()\n\tbetaLong()\n}\n"
	if got := buf.Text(); got != want {
		t.Fatalf("after edits:\n%q\nwant:\n%q", got, want)
	}
	if !buf.Undo() {
		t.Fatal("expected undo to revert edit group")
	}
	if got := buf.Text(); got != "package main\n\nfunc main() {\n\tfoo()\n\tbar()\n}\n" {
		t.Fatalf("expected single undo to restore original, got %q", got)
	}

	// 2. Completion with TextEdit + auto-import AdditionalTextEdits adjusts cursor accurately.
	cbuf := NewBuffer("comp.go", "package main\n\nfunc main() {\n\tfmt.Pr\n}\n")
	pt := cbuf.LineStartOffset(3) + len("\tfmt.Pr")
	cbuf.SetPoint(pt)
	item := LSPCompletionItem{
		Label:            "Println",
		InsertTextFormat: 2,
		TextEdit: &LSPTextEdit{
			Range:   LSPRange{Start: LSPPosition{Line: 3, Character: 5}, End: LSPPosition{Line: 3, Character: 7}},
			NewText: "Println(${1:a})$0",
		},
		AdditionalTextEdits: []LSPTextEdit{
			{
				Range:   LSPRange{Start: LSPPosition{Line: 1, Character: 0}, End: LSPPosition{Line: 1, Character: 0}},
				NewText: "\nimport \"fmt\"\n",
			},
		},
	}
	newPt, ok := ApplyLSPCompletionItem(cbuf, pt, item, "utf-16")
	if !ok {
		t.Fatal("expected completion item applied")
	}
	wantComp := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(a)\n}\n"
	if got := cbuf.Text(); got != wantComp {
		t.Fatalf("completion text mismatch:\n%q\nwant:\n%q", got, wantComp)
	}
	wantPt := strings.Index(wantComp, "Println(a)") + len("Println(a)")
	if newPt != wantPt {
		t.Fatalf("completion newPoint=%d, want %d (after=%q)", newPt, wantPt, cbuf.Text()[newPt:])
	}

	// 3. StripLSPSnippet handles nested placeholders and escaped dollars.
	if got := StripLSPSnippet(`foo(${1:bar(${2:baz})}, \$x)$0`); got != "foo(bar(baz), $x)" {
		t.Fatalf("StripLSPSnippet = %q, want %q", got, "foo(bar(baz), $x)")
	}
}

func TestDiagnosticSpansAndMergeOverlay(t *testing.T) {
	theme := DraculaTheme
	text := "hello world!"
	diags := []LSPDiagnostic{
		{Range: LSPRange{Start: LSPPosition{Line: 0, Character: 0}, End: LSPPosition{Line: 0, Character: 10}}, Severity: 2, Message: "warn"},
		{Range: LSPRange{Start: LSPPosition{Line: 0, Character: 4}, End: LSPPosition{Line: 0, Character: 8}}, Severity: 1, Message: "err"},
		// Zero-width diagnostic expands by 1 rune.
		{Range: LSPRange{Start: LSPPosition{Line: 0, Character: 11}, End: LSPPosition{Line: 0, Character: 11}}, Severity: 3, Message: "hint"},
	}
	ov := DiagnosticSpansForLine(nil, 0, text, diags, "utf-16", theme)
	if len(ov) != 4 {
		t.Fatalf("expected 4 diagnostic spans, got %+v", ov)
	}
	if ov[0].Start != 0 || ov[0].End != 4 || ov[0].FG != theme.Yellow || ov[0].Attr != AttrUnderline {
		t.Errorf("ov[0] = %+v", ov[0])
	}
	if ov[1].Start != 4 || ov[1].End != 8 || ov[1].FG != theme.Red || ov[1].Attr != AttrUnderline {
		t.Errorf("ov[1] (overlap should pick Error) = %+v", ov[1])
	}
	if ov[2].Start != 8 || ov[2].End != 10 || ov[2].FG != theme.Yellow || ov[2].Attr != AttrUnderline {
		t.Errorf("ov[2] = %+v", ov[2])
	}
	if ov[3].Start != 11 || ov[3].End != 12 || ov[3].FG != theme.Cyan || ov[3].Attr != AttrUnderline {
		t.Errorf("ov[3] (zero-width hint) = %+v", ov[3])
	}

	// Merging over base syntax spans preserves bold/italic and adds underline.
	base := []Span{
		{Start: 0, End: 6, FG: theme.Purple, Attr: AttrBold},
		{Start: 6, End: 12, FG: theme.Green, Attr: AttrItalic},
	}
	merged := MergeOverlaySpans(base, ov)
	for i := 1; i < len(merged); i++ {
		if merged[i].Start < merged[i-1].End {
			t.Fatalf("merged spans overlap: %+v", merged)
		}
	}
	// At [4,6): base Purple+Bold + overlay Red+Underline => Red + Bold|Underline.
	found := false
	for _, s := range merged {
		if s.Start == 4 && s.End == 6 {
			found = true
			if s.FG != theme.Red || s.Attr != (AttrBold|AttrUnderline) {
				t.Fatalf("merged [4,6) = %+v, want Red + Bold|Underline", s)
			}
		}
	}
	if !found {
		t.Fatalf("expected merged span [4,6) in %+v", merged)
	}
}

func TestLSPFramingAndProtocolParsers(t *testing.T) {
	// 1. Content-Length framing.
	var wire bytes.Buffer
	payload := []byte(`{"jsonrpc":"2.0","id":1,"result":{}}`)
	if err := writeLSPMessage(&wire, payload); err != nil {
		t.Fatal(err)
	}
	gotBody, err := readLSPMessage(bufio.NewReader(&wire))
	if err != nil || !bytes.Equal(gotBody, payload) {
		t.Fatalf("framing roundtrip err=%v body=%q", err, gotBody)
	}

	// 2. Hover parser (MarkupContent, MarkedString, []MarkedString).
	hv, err := ParseLSPHover(json.RawMessage(`{"contents":{"kind":"markdown","value":"func Foo()"}}`))
	if err != nil || hv == nil || hv.Contents != "func Foo()" {
		t.Fatalf("hover markup = %+v err=%v", hv, err)
	}
	hv2, err := ParseLSPHover(json.RawMessage(`{"contents":[{"language":"go","value":"var x int"},"plain doc"]}`))
	if err != nil || hv2 == nil || !strings.Contains(hv2.Contents, "var x int") || !strings.Contains(hv2.Contents, "plain doc") {
		t.Fatalf("hover array = %+v err=%v", hv2, err)
	}

	// 3. Locations parser (single Location & LocationLink).
	locs, err := ParseLSPLocations(json.RawMessage(`[{"targetUri":"file:///a.go","targetRange":{"start":{"line":1,"character":0},"end":{"line":5,"character":0}},"targetSelectionRange":{"start":{"line":1,"character":5},"end":{"line":1,"character":8}}}]`))
	if err != nil || len(locs) != 1 || locs[0].Range.Start.Line != 1 || locs[0].Range.Start.Character != 5 {
		t.Fatalf("locationLink = %+v err=%v", locs, err)
	}

	// 4. Completion parser (CompletionList + InsertReplaceEdit + MarkupContent doc).
	items, err := ParseLSPCompletionItems(json.RawMessage(`{"isIncomplete":true,"items":[{"label":"Println","detail":"func","documentation":{"kind":"markdown","value":"prints"},"textEdit":{"newText":"Println","insert":{"start":{"line":0,"character":4},"end":{"line":0,"character":6}},"replace":{"start":{"line":0,"character":4},"end":{"line":0,"character":8}}}}]}`))
	if err != nil || len(items) != 1 || items[0].TextEdit == nil || items[0].TextEdit.Range.End.Character != 6 || items[0].Documentation != "prints" {
		t.Fatalf("completion list = %+v err=%v", items, err)
	}

	// 5. DocumentSymbol parser (hierarchical + flat).
	syms, err := ParseLSPDocumentSymbols(json.RawMessage(`[{"name":"Server","kind":23,"range":{"start":{"line":1,"character":0},"end":{"line":5,"character":1}},"selectionRange":{"start":{"line":1,"character":5},"end":{"line":1,"character":11}},"children":[{"name":"Run","kind":6,"range":{"start":{"line":2,"character":1},"end":{"line":4,"character":2}},"selectionRange":{"start":{"line":2,"character":6},"end":{"line":2,"character":9}}}]}]`))
	if err != nil || len(syms) != 2 || syms[1].Name != "Server.Run" {
		t.Fatalf("document symbols = %+v err=%v", syms, err)
	}

	// 6. WorkspaceEdit parser (changes + documentChanges).
	we, err := ParseLSPWorkspaceEdit(json.RawMessage(`{"changes":{"file:///a.go":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":1}},"newText":"X"}]},"documentChanges":[{"textDocument":{"uri":"file:///b.go","version":1},"edits":[{"range":{"start":{"line":1,"character":0},"end":{"line":1,"character":2}},"newText":"YY"}]}]}`))
	if err != nil || len(we.Changes["file:///a.go"]) != 1 || len(we.Changes["file:///b.go"]) != 1 {
		t.Fatalf("workspace edit = %+v err=%v", we, err)
	}
}

func TestLSPManagerGoplsEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls not installed")
	}
	dir := t.TempDir()
	goMod := "module example.com/lsptest\n\ngo 1.24\n"
	helperSrc := "package main\n\n// Helper greets a user.\nfunc Helper(name string) string {\n\treturn \"hi \" + name\n}\n"
	mainSrc := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(Helper(\"world\"))\n}\n"

	helperPath := filepath.Join(dir, "helper.go")
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(helperPath, []byte(helperSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	diagCh := make(chan LSPEvent, 32)
	mgr := NewLSPManager(func(ev LSPEvent) {
		if ev.Kind == "diagnostics" {
			select {
			case diagCh <- ev:
			default:
			}
		}
	})
	defer mgr.StopAll()

	if err := mgr.EnsureStarted("go-mode", mainPath); err != nil {
		t.Fatalf("EnsureStarted gopls failed: %v", err)
	}
	mgr.DidOpen("go-mode", mainPath, mainSrc)
	mgr.DidOpen("go-mode", helperPath, helperSrc)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := mgr.WaitReady(ctx, "go-mode", mainPath); err != nil {
		t.Fatalf("WaitReady gopls failed: %v\nlog:\n%s", err, mgr.LogText())
	}

	helperPos := LSPPosition{Line: 5, Character: 14} // on "Helper"

	// Hover
	hv, err := mgr.Hover(ctx, "go-mode", mainPath, helperPos)
	if err != nil || hv == nil || !strings.Contains(hv.Contents, "func Helper") {
		t.Fatalf("Hover got %+v err=%v", hv, err)
	}

	// Definition
	defs, err := mgr.Definition(ctx, "go-mode", mainPath, helperPos)
	if err != nil || len(defs) == 0 || FileURIToPath(defs[0].URI) != CanonicalLSPPath(helperPath) {
		t.Fatalf("Definition got %+v err=%v", defs, err)
	}

	// References
	refs, err := mgr.References(ctx, "go-mode", mainPath, helperPos, true)
	if err != nil || len(refs) < 2 {
		t.Fatalf("References got %+v err=%v", refs, err)
	}

	// Completion
	compSrc := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Pr\n}\n"
	mgr.DidChange("go-mode", mainPath, compSrc, 0)
	items, err := mgr.Completion(ctx, "go-mode", mainPath, LSPPosition{Line: 5, Character: 7})
	if err != nil {
		t.Fatalf("Completion error: %v", err)
	}
	foundPrintln := false
	for _, it := range items {
		if it.Label == "Println" {
			foundPrintln = true
			break
		}
	}
	if !foundPrintln {
		t.Fatalf("expected Println in completions, got %d items", len(items))
	}

	// Format
	unfmt := "package main\n\nimport \"fmt\"\n\nfunc main() {\nfmt.Println(  Helper(\"world\"))\n}\n"
	mgr.DidChange("go-mode", mainPath, unfmt, 0)
	fmtEdits, err := mgr.Format(ctx, "go-mode", mainPath, 4, false)
	if err != nil || len(fmtEdits) == 0 {
		t.Fatalf("Format got %+v err=%v", fmtEdits, err)
	}

	// Restore clean mainSrc and check DocumentSymbols & Rename across files.
	mgr.DidChange("go-mode", mainPath, mainSrc, 0)
	syms, err := mgr.DocumentSymbols(ctx, "go-mode", mainPath)
	if err != nil || len(syms) == 0 || syms[0].Name != "main" {
		t.Fatalf("DocumentSymbols got %+v err=%v", syms, err)
	}
	wsEdit, err := mgr.Rename(ctx, "go-mode", mainPath, helperPos, "Greet")
	if err != nil || wsEdit == nil || len(wsEdit.Changes) < 2 {
		t.Fatalf("Rename got %+v err=%v", wsEdit, err)
	}

	// Live Diagnostics: introduce undefined symbol, expect error; fix it, expect clear.
	broken := "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(noSuchSym)\n}\n"
	mgr.DidChange("go-mode", mainPath, broken, 0)
	waitDiag := func(wantErr bool) bool {
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			diags := mgr.DiagnosticsForPath(mainPath)
			hasErr := false
			for _, d := range diags {
				if lspSeverityRank(d.Severity) == 1 {
					hasErr = true
				}
			}
			if hasErr == wantErr {
				return true
			}
			select {
			case <-diagCh:
			case <-time.After(100 * time.Millisecond):
			}
		}
		return false
	}
	if !waitDiag(true) {
		t.Fatalf("expected error diagnostic for undefined symbol, got %+v", mgr.DiagnosticsForPath(mainPath))
	}
	mgr.DidChange("go-mode", mainPath, mainSrc, 0)
	if !waitDiag(false) {
		t.Fatalf("expected diagnostics to clear after fix, got %+v", mgr.DiagnosticsForPath(mainPath))
	}
}

func TestLSPDefaultServerConfigs(t *testing.T) {
	cfgs := DefaultLSPServerConfigs()
	if len(cfgs) < 8 {
		t.Fatalf("expected at least 8 server presets, got %d", len(cfgs))
	}
	if cfgs[0].Mode != "go-mode" || cfgs[0].Command != "gopls" {
		t.Fatalf("expected go-mode/gopls first, got %+v", cfgs[0])
	}
	want := map[string]string{
		"go-mode":     "gopls",
		"rust-mode":   "rust-analyzer",
		"python-mode": "pyright-langserver",
		"js-mode":     "typescript-language-server",
		"ts-mode":     "typescript-language-server",
		"c-mode":      "clangd",
		"cpp-mode":    "clangd",
		"lua-mode":    "lua-language-server",
	}
	got := make(map[string]string, len(cfgs))
	for _, c := range cfgs {
		got[c.Mode] = c.Command
	}
	for mode, cmd := range want {
		if got[mode] != cmd {
			t.Errorf("mode %q: got command %q, want %q", mode, got[mode], cmd)
		}
	}
}

func TestLSPAdvancedParsers(t *testing.T) {
	// 1. CodeActions: null, bare Command, and CodeAction with WorkspaceEdit + nested command.
	if acts, err := ParseLSPCodeActions(json.RawMessage(`null`)); err != nil || len(acts) != 0 {
		t.Fatalf("null code actions = %+v err=%v", acts, err)
	}
	actsRaw := json.RawMessage(`[
		{"title":"Organize Imports","kind":"source.organizeImports","isPreferred":true,"edit":{"changes":{"file:///a.go":[{"range":{"start":{"line":0,"character":0},"end":{"line":0,"character":0}},"newText":"// ok\n"}]}}},
		{"title":"Run Fix","command":"server.fix","arguments":[1,"two"]},
		{"title":"Nested Cmd","kind":"quickfix","command":{"title":"Inner","command":"inner.cmd","arguments":[true]}}
	]`)
	acts, err := ParseLSPCodeActions(actsRaw)
	if err != nil || len(acts) != 3 {
		t.Fatalf("ParseLSPCodeActions got %+v err=%v", acts, err)
	}
	if !acts[0].IsPreferred || acts[0].Kind != "source.organizeImports" || acts[0].Edit == nil || len(acts[0].Edit.Changes["file:///a.go"]) != 1 {
		t.Fatalf("unexpected action[0]: %+v", acts[0])
	}
	if acts[1].Command != "server.fix" || len(acts[1].CommandArgs) != 2 {
		t.Fatalf("unexpected action[1]: %+v", acts[1])
	}
	if acts[2].Command != "inner.cmd" || len(acts[2].CommandArgs) != 1 {
		t.Fatalf("unexpected action[2]: %+v", acts[2])
	}

	// 2. SignatureHelp: null, string & [start,end] parameter labels, and formatter.
	if sh, err := ParseLSPSignatureHelp(json.RawMessage(`null`)); err != nil || sh != nil {
		t.Fatalf("null signature help = %+v err=%v", sh, err)
	}
	shRaw := json.RawMessage(`{
		"activeSignature": 0,
		"activeParameter": 1,
		"signatures": [{
			"label": "func Foo(a int, b string) error",
			"documentation": {"kind":"markdown","value":"Foo docs"},
			"parameters": [
				{"label": "a int"},
				{"label": [16, 24], "documentation": "second arg"}
			]
		}]
	}`)
	sh, err := ParseLSPSignatureHelp(shRaw)
	if err != nil || sh == nil || len(sh.Signatures) != 1 {
		t.Fatalf("ParseLSPSignatureHelp got %+v err=%v", sh, err)
	}
	if got := sh.Signatures[0].Parameters[0].Label; got != "a int" {
		t.Errorf("param[0].Label = %q, want %q", got, "a int")
	}
	if got := sh.Signatures[0].Parameters[1].Label; got != "b string" {
		t.Errorf("param[1].Label = %q, want %q", got, "b string")
	}
	formatted := FormatLSPSignatureHelp(sh)
	if !strings.Contains(formatted, "func Foo(a int, b string) error") || !strings.Contains(formatted, "second arg") {
		t.Fatalf("FormatLSPSignatureHelp = %q", formatted)
	}
	if got := FormatLSPSignatureHelp(nil); got != "" {
		t.Errorf("FormatLSPSignatureHelp(nil) = %q, want empty", got)
	}

	// 3. WorkspaceSymbols: null and array.
	if syms, err := ParseLSPWorkspaceSymbols(json.RawMessage(`null`)); err != nil || len(syms) != 0 {
		t.Fatalf("null workspace symbols = %+v err=%v", syms, err)
	}
	wsRaw := json.RawMessage(`[
		{"name":"Serve","containerName":"Server","kind":6,"location":{"uri":"file:///srv.go","range":{"start":{"line":10,"character":5},"end":{"line":10,"character":10}}}}
	]`)
	wsSyms, err := ParseLSPWorkspaceSymbols(wsRaw)
	if err != nil || len(wsSyms) != 1 || wsSyms[0].Name != "Serve" || wsSyms[0].ContainerName != "Server" || wsSyms[0].Location.Range.Start.Line != 10 {
		t.Fatalf("ParseLSPWorkspaceSymbols got %+v err=%v", wsSyms, err)
	}

	// 4. SemanticTokens: delta-line, delta-char, out-of-range type, trailing incomplete tuple.
	legend := []string{"namespace", "type", "function"}
	data := []int{
		0, 5, 3, 2, 1, // line 0, col 5, len 3, function, mod 1
		0, 4, 2, 1, 0, // line 0, col 9, len 2, type, mod 0
		2, 3, 4, 9, 2, // line 2, col 3, len 4, unknown(""), mod 2
		1, 2, // incomplete trailing tuple ignored
	}
	toks := DecodeLSPSemanticTokens(data, legend)
	if len(toks) != 3 {
		t.Fatalf("expected 3 tokens, got %+v", toks)
	}
	if toks[0] != (LSPSemanticToken{Line: 0, StartChar: 5, Length: 3, Type: "function", Modifiers: 1}) {
		t.Errorf("toks[0] = %+v", toks[0])
	}
	if toks[1] != (LSPSemanticToken{Line: 0, StartChar: 9, Length: 2, Type: "type", Modifiers: 0}) {
		t.Errorf("toks[1] = %+v", toks[1])
	}
	if toks[2] != (LSPSemanticToken{Line: 2, StartChar: 3, Length: 4, Type: "", Modifiers: 2}) {
		t.Errorf("toks[2] = %+v", toks[2])
	}
}
