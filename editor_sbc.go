package main

import (
	"fmt"
	"strings"
)

// editorSBCPath returns the embedded precompiled .sbc path corresponding to a .scm path.
func editorSBCPath(scmPath string) string {
	return strings.TrimSuffix(scmPath, ".scm") + ".sbc"
}

// loadEditorChunk loads the precompiled embedded .sbc bytecode chunk for scmPath
// when present and matching the embedded .scm source hash and SBC format version.
// Otherwise it cleanly falls back to compiling the .scm source.
// The boolean return value is true when the embedded .sbc chunk was used.
func loadEditorChunk(env *Environment, scmPath string) (*VMChunk, bool, error) {
	src, err := editorLibrarySource(scmPath)
	if err != nil {
		return nil, false, fmt.Errorf("load %s: %w", scmPath, err)
	}
	wantHash := HashSBCSource(src)
	sbcPath := editorSBCPath(scmPath)
	if sbcData, readErr := library.ReadFile(sbcPath); readErr == nil {
		if chunk, decErr := DecodeVMChunk(sbcData, wantHash); decErr == nil {
			return chunk, true, nil
		}
	}
	chunk, err := CompileSource(scmPath, src, env)
	if err != nil {
		return nil, false, fmt.Errorf("compile %s: %w", scmPath, err)
	}
	return chunk, false, nil
}
