package editorapp

import (
	"fmt"
	"strings"

	"calculator/internal/scheme"
)

// editorSBCPath returns the embedded precompiled .sbc path corresponding to a .scm path.
func editorSBCPath(scmPath string) string {
	return strings.TrimSuffix(scmPath, ".scm") + ".sbc"
}

// loadEditorChunk loads the precompiled embedded .sbc bytecode chunk for scmPath
// when present and matching the embedded .scm source hash and SBC format version.
// Otherwise it cleanly falls back to compiling the .scm source.
// The boolean return value is true when the embedded .sbc chunk was used.
func loadEditorChunk(env *scheme.Environment, scmPath string) (*scheme.VMChunk, bool, error) {
	src, err := scheme.EditorLibrarySource(scmPath)
	if err != nil {
		return nil, false, fmt.Errorf("load %s: %w", scmPath, err)
	}
	wantHash := scheme.HashSBCSource(src)
	sbcPath := editorSBCPath(scmPath)
	if sbcData, readErr := scheme.ReadStdlibFile(sbcPath); readErr == nil {
		if chunk, decErr := scheme.DecodeVMChunk(sbcData, wantHash); decErr == nil {
			return chunk, true, nil
		}
	}
	chunk, err := scheme.CompileSource(scmPath, src, env)
	if err != nil {
		return nil, false, fmt.Errorf("compile %s: %w", scmPath, err)
	}
	return chunk, false, nil
}
