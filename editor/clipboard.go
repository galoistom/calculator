package editor

import (
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// OSC52 clipboard modes.
const (
	OSC52Disabled = 0
	OSC52BEL      = 1 // \x1b]52;c;<b64>\x07 (xterm / kitty standard)
	OSC52ST       = 2 // \x1b]52;c;<b64>\x1b\\ (ST terminator)
)

// MaxOSC52Bytes caps the raw UTF-8 clipboard payload before base64 encoding
// so huge kills cannot wedge a terminal emulator.
const MaxOSC52Bytes = 1 << 20 // 1 MiB

// ErrClipboardUnsupported is returned when OS clipboard commands are unavailable.
var ErrClipboardUnsupported = errors.New("editor: system clipboard unavailable")

// NormalizeClipboardText normalizes CRLF and lone CR line endings to LF.
func NormalizeClipboardText(s string) string {
	if !strings.ContainsRune(s, '\r') {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func osc52TruncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// OSC52Sequence encodes text as an OSC 52 clipboard escape sequence.
//   - mode <= 0: returns "" (disabled).
//   - mode == 1: returns "\x1b]52;c;<base64>\x07" (BEL terminator, standard xterm/kitty).
//   - mode == 2: returns "\x1b]52;c;<base64>\x1b\\" (ST terminator).
//
// Payloads larger than MaxOSC52Bytes are cleanly truncated on a UTF-8 rune boundary.
func OSC52Sequence(text string, mode int) string {
	if mode <= 0 {
		return ""
	}
	payload := osc52TruncateUTF8(text, MaxOSC52Bytes)
	b64 := base64.StdEncoding.EncodeToString([]byte(payload))
	if mode == OSC52ST {
		return "\x1b]52;c;" + b64 + "\x1b\\"
	}
	return "\x1b]52;c;" + b64 + "\x07"
}

// WriteOSC52 writes the OSC 52 clipboard sequence for text to w.
// If w is nil or mode <= 0, WriteOSC52 is a no-op and returns nil.
func WriteOSC52(w io.Writer, text string, mode int) error {
	if w == nil || mode <= 0 {
		return nil
	}
	seq := OSC52Sequence(text, mode)
	if seq == "" {
		return nil
	}
	_, err := io.WriteString(w, seq)
	return err
}

// ExpandUserPath expands a leading "~" or "~/" (or "~\") to the current user's
// home directory. Trailing path separators are preserved for directory browsing
// (e.g. ido-find-file). Unrecognized forms such as "~other/foo" are returned unchanged.
func ExpandUserPath(p string) string {
	if p == "" || p[0] != '~' {
		return p
	}
	if len(p) > 1 && p[1] != '/' && p[1] != os.PathSeparator {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if len(p) == 1 {
		return home
	}
	hasTrailingSep := p[len(p)-1] == '/' || p[len(p)-1] == os.PathSeparator
	rest := p[2:]
	if rest == "" {
		if strings.HasSuffix(home, string(os.PathSeparator)) || strings.HasSuffix(home, "/") {
			return home
		}
		return home + string(os.PathSeparator)
	}
	joined := filepath.Join(home, rest)
	if hasTrailingSep && !strings.HasSuffix(joined, string(os.PathSeparator)) && !strings.HasSuffix(joined, "/") {
		joined += string(os.PathSeparator)
	}
	return joined
}

// DirEntry describes a single entry returned by ListDir.
// Directories include a trailing "/" in Name and have IsDir set to true.
type DirEntry struct {
	Name  string
	IsDir bool
}

// ListDir returns the entries of dir sorted for ido-find-file: directories first
// (with trailing "/" and IsDir: true), then regular files, each group sorted
// case-insensitively with exact-case tie-breaking. Leading "~" is expanded via
// ExpandUserPath.
func ListDir(dir string) ([]DirEntry, error) {
	if dir == "" {
		dir = "."
	}
	expanded := ExpandUserPath(dir)
	rawEntries, err := os.ReadDir(expanded)
	if err != nil {
		return nil, err
	}
	entries := make([]DirEntry, 0, len(rawEntries))
	for _, e := range rawEntries {
		name := e.Name()
		isDir := e.IsDir()
		if !isDir && e.Type()&os.ModeSymlink != 0 {
			if fi, statErr := os.Stat(filepath.Join(expanded, name)); statErr == nil && fi.IsDir() {
				isDir = true
			}
		}
		if isDir {
			name += "/"
		}
		entries = append(entries, DirEntry{
			Name:  name,
			IsDir: isDir,
		})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		li := strings.ToLower(entries[i].Name)
		lj := strings.ToLower(entries[j].Name)
		if li != lj {
			return li < lj
		}
		return entries[i].Name < entries[j].Name
	})
	return entries, nil
}
