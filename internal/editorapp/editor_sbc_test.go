package editorapp

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"calculator/editor"
	"calculator/internal/scheme"
)

func init() {
	scheme.SetStdlibFS(os.DirFS("../.."))
}

// Run with CALC_GEN_SBC=1 go test -count=1 -v -run '^TestGenerateEditorSBC$' ./internal/editorapp
// to regenerate all embedded stdlib/editor/*.sbc files.
func TestGenerateEditorSBC(t *testing.T) {
	if os.Getenv("CALC_GEN_SBC") != "1" {
		t.Skip("set CALC_GEN_SBC=1 to regenerate stdlib/editor/*.sbc")
	}

	evalOut := new(bytes.Buffer)
	baseEnv, err := scheme.NewEditorSessionEnvironment(evalOut, true, false)
	if err != nil {
		t.Fatalf("NewEditorSessionEnvironment: %v", err)
	}
	app := &EditorApp{
		session:        editor.NewSession(100, 32, editor.NewBuffer("*scratch*", "")),
		env:            baseEnv,
		evalOut:        evalOut,
		styles:         editor.DefaultStyleTable(),
		highlighters:   make(map[*editor.Buffer]*bufHighlighter),
		fileStamps:     make(map[*editor.Buffer]editor.FileStamp),
		noInitFile:     true,
		compileErrIdx:  -1,
		eshellSessions: make(map[*editor.Buffer]*editor.EshellSession),
	}
	app.registerPrimitives()
	app.registerLSPPrimitives()
	app.registerProjectPrimitives()
	app.registerCommentPrimitives()
	app.registerEditStructPrimitives()
	app.registerRegistryPrimitives()
	app.registerGitPrimitives()
	app.registerIntrospectPrimitives()

	totalBytes := 0
	for _, scmPath := range scheme.EditorSources {
		diskPath := filepath.Join("..", "..", scmPath)
		srcBytes, err := os.ReadFile(diskPath)
		if err != nil {
			t.Fatalf("read %s: %v", diskPath, err)
		}
		src := string(srcBytes)
		chunk, err := scheme.CompileSource(scmPath, src, app.env)
		if err != nil {
			t.Fatalf("compile %s: %v", scmPath, err)
		}
		data, err := scheme.EncodeVMChunk(chunk, scheme.HashSBCSource(src))
		if err != nil {
			t.Fatalf("encode %s: %v", scmPath, err)
		}
		sbcPath := filepath.Join("..", "..", editorSBCPath(scmPath))
		if err := os.MkdirAll(filepath.Dir(sbcPath), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", filepath.Dir(sbcPath), err)
		}
		if err := os.WriteFile(sbcPath, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", sbcPath, err)
		}
		totalBytes += len(data)
		t.Logf("generated %-32s %6d bytes (src=%6d bytes)", sbcPath, len(data), len(srcBytes))
		if _, err := scheme.NewVM(chunk, app.env).Run(); err != nil {
			t.Fatalf("run %s: %v", scmPath, err)
		}
	}
	t.Logf("total generated: %d files, %d bytes", len(scheme.EditorSources), totalBytes)
}

func TestEmbeddedEditorSBCLoadsAndMatches(t *testing.T) {
	evalOut := new(bytes.Buffer)
	baseEnv, err := scheme.NewEditorSessionEnvironment(evalOut, true, false)
	if err != nil {
		t.Fatalf("NewEditorSessionEnvironment: %v", err)
	}
	app := &EditorApp{
		session:        editor.NewSession(100, 32, editor.NewBuffer("*scratch*", "")),
		env:            baseEnv,
		evalOut:        evalOut,
		styles:         editor.DefaultStyleTable(),
		highlighters:   make(map[*editor.Buffer]*bufHighlighter),
		fileStamps:     make(map[*editor.Buffer]editor.FileStamp),
		noInitFile:     true,
		compileErrIdx:  -1,
		eshellSessions: make(map[*editor.Buffer]*editor.EshellSession),
	}
	app.registerPrimitives()
	app.registerLSPPrimitives()
	app.registerProjectPrimitives()
	app.registerCommentPrimitives()
	app.registerEditStructPrimitives()
	app.registerRegistryPrimitives()
	app.registerGitPrimitives()
	app.registerIntrospectPrimitives()

	for _, scmPath := range scheme.EditorSources {
		chunk, usedSBC, err := loadEditorChunk(app.env, scmPath)
		if err != nil {
			t.Fatalf("loadEditorChunk(%s): %v", scmPath, err)
		}
		if !usedSBC {
			t.Fatalf("expected %s to load from embedded %s (run CALC_GEN_SBC=1 go test -run TestGenerateEditorSBC ./internal/editorapp)", scmPath, editorSBCPath(scmPath))
		}
		if _, err := scheme.NewVM(chunk, app.env).Run(); err != nil {
			t.Fatalf("run %s from sbc: %v", scmPath, err)
		}
	}
}
