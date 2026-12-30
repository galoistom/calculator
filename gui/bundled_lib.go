//go:build gui && (linux || darwin || freebsd)

package gui

import (
	"os"
	"path/filepath"
	"runtime"
)

// bundledLibraryCandidates returns library paths next to the executable for
// packaged builds (macOS .app Contents/Frameworks and Linux AppImage lib dirs).
// They are checked before system library directories so a bundled SDL3 or
// libmpv wins over Homebrew or distro installs.
func bundledLibraryCandidates(names ...string) []string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	exeDir := filepath.Dir(exe)
	var dirs []string
	switch runtime.GOOS {
	case "darwin":
		dirs = append(dirs, filepath.Join(exeDir, "..", "Frameworks"))
	case "linux", "freebsd":
		dirs = append(dirs, filepath.Join(exeDir, "..", "lib"), exeDir)
		if appDir := os.Getenv("APPDIR"); appDir != "" {
			dirs = append(dirs, filepath.Join(appDir, "usr", "lib"))
		}
	}
	var candidates []string
	for _, dir := range dirs {
		for _, name := range names {
			candidates = append(candidates, filepath.Join(dir, name))
		}
	}
	return candidates
}
