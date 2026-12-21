package editor

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Supported Dired sort modes.
const (
	DiredSortName = "name"
	DiredSortTime = "time"
	DiredSortSize = "size"
)

const diredHelpLine = "  [RET] open  [m/u] mark  [d] delete  [c] copy  [R] rename  [+] mkdir  [x] exec  [s] sort  [g] refresh  [^] up  [q] quit"

// DiredEntry represents a single filesystem entry displayed in a Dired buffer.
type DiredEntry struct {
	Name    string
	Path    string
	IsDir   bool
	Mode    fs.FileMode
	Size    int64
	ModTime time.Time
	Mark    rune // ' ' unmarked, '*' marked, 'D' flagged for deletion
}

// NormalizeDiredSort returns a canonical sort mode ("name", "time", or "size"),
// defaulting to "name" for empty or unrecognized values.
func NormalizeDiredSort(sortBy string) string {
	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case DiredSortTime:
		return DiredSortTime
	case DiredSortSize:
		return DiredSortSize
	default:
		return DiredSortName
	}
}

// DiredSort sorts entries in place according to sortBy ("name", "time", or "size").
// If a parent directory entry ("..") is present, it is always kept first.
func DiredSort(entries []DiredEntry, sortBy string) {
	mode := NormalizeDiredSort(sortBy)
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Name == ".." && b.Name != ".." {
			return true
		}
		if b.Name == ".." && a.Name != ".." {
			return false
		}
		switch mode {
		case DiredSortTime:
			if !a.ModTime.Equal(b.ModTime) {
				return a.ModTime.After(b.ModTime)
			}
		case DiredSortSize:
			if a.Size != b.Size {
				return a.Size > b.Size
			}
		}
		if a.IsDir != b.IsDir {
			return a.IsDir
		}
		la := strings.ToLower(a.Name)
		lb := strings.ToLower(b.Name)
		if la != lb {
			return la < lb
		}
		return a.Name < b.Name
	})
}

func diredExpandHomePath(p string) string {
	if p == "" {
		return p
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		home, err := os.UserHomeDir()
		if err == nil && home != "" {
			if p == "~" {
				return home
			}
			return filepath.Join(home, p[2:])
		}
	}
	return p
}

// ReadDiredEntries reads dir (expanding a leading "~"), includes a ".." parent entry
// unless dir is at a filesystem root, gracefully handles broken or unreadable symlinks,
// and returns the absolute directory path along with sorted DiredEntry items.
func ReadDiredEntries(dir string, sortBy string) (absDir string, entries []DiredEntry, err error) {
	if strings.TrimSpace(dir) == "" {
		dir = "."
	}
	dir = diredExpandHomePath(dir)
	absDir, err = filepath.Abs(dir)
	if err != nil {
		return "", nil, err
	}
	dirEntries, err := os.ReadDir(absDir)
	if err != nil {
		return absDir, nil, err
	}

	entries = make([]DiredEntry, 0, len(dirEntries)+1)
	parent := filepath.Dir(absDir)
	if parent != absDir {
		parentEntry := DiredEntry{
			Name:  "..",
			Path:  parent,
			IsDir: true,
			Mode:  fs.ModeDir | 0o755,
			Mark:  ' ',
		}
		if info, statErr := os.Stat(parent); statErr == nil {
			parentEntry.Mode = info.Mode()
			parentEntry.Size = info.Size()
			parentEntry.ModTime = info.ModTime()
		}
		entries = append(entries, parentEntry)
	}

	for _, de := range dirEntries {
		name := de.Name()
		fullPath := filepath.Join(absDir, name)
		entry := DiredEntry{
			Name:  name,
			Path:  fullPath,
			IsDir: de.IsDir(),
			Mode:  de.Type(),
			Mark:  ' ',
		}
		if info, infoErr := de.Info(); infoErr == nil {
			entry.Mode = info.Mode()
			entry.Size = info.Size()
			entry.ModTime = info.ModTime()
		}
		if entry.Mode&fs.ModeSymlink != 0 {
			// Follow readable symlinks only to determine if the target is a directory;
			// broken or unreadable symlinks keep IsDir=false without failing listing.
			if targetInfo, statErr := os.Stat(fullPath); statErr == nil && targetInfo.IsDir() {
				entry.IsDir = true
			}
		}
		entries = append(entries, entry)
	}

	DiredSort(entries, sortBy)
	return absDir, entries, nil
}

// FormatDiredBuffer renders a classic Emacs Dired buffer and returns the rendered text
// along with a mapping from 0-based buffer line number to entry index in entries.
func FormatDiredBuffer(absDir string, entries []DiredEntry, sortBy string) (text string, lineToEntry map[int]int) {
	mode := NormalizeDiredSort(sortBy)
	lineToEntry = make(map[int]int, len(entries))

	sizeWidth := 8
	for _, e := range entries {
		if w := len(strconv.FormatInt(e.Size, 10)); w > sizeWidth {
			sizeWidth = w
		}
	}

	lines := make([]string, 0, len(entries)+2)
	lines = append(lines, fmt.Sprintf("  %s: (sort: %s)", absDir, mode))
	lines = append(lines, diredHelpLine)

	for i, e := range entries {
		mark := e.Mark
		if mark == 0 {
			mark = ' '
		}
		timeStr := "0000-00-00 00:00"
		if !e.ModTime.IsZero() {
			timeStr = e.ModTime.Format("2006-01-02 15:04")
		}
		name := e.Name
		if e.IsDir && !strings.HasSuffix(name, "/") {
			name += "/"
		}
		line := fmt.Sprintf("%c %-10s %*d %s %s", mark, e.Mode.String(), sizeWidth, e.Size, timeStr, name)
		lineToEntry[len(lines)] = i
		lines = append(lines, line)
	}

	return strings.Join(lines, "\n"), lineToEntry
}

// DiredDelete removes path and any children it contains, refusing empty or root paths.
func DiredDelete(path string) error {
	path = diredExpandHomePath(strings.TrimSpace(path))
	if path == "" {
		return os.ErrInvalid
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	if filepath.Dir(abs) == abs {
		return errors.New("dired: refusing to delete filesystem root")
	}
	return os.RemoveAll(path)
}

func diredIsSubpath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

// DiredCopy copies a regular file, symlink, or directory tree from src to dst,
// preserving file permissions.
func DiredCopy(src, dst string) error {
	src = diredExpandHomePath(strings.TrimSpace(src))
	dst = diredExpandHomePath(strings.TrimSpace(dst))
	if src == "" || dst == "" {
		return os.ErrInvalid
	}
	absSrc, err := filepath.Abs(src)
	if err != nil {
		return err
	}
	absDst, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	if absSrc == absDst {
		return errors.New("dired: source and destination are the same path")
	}
	info, err := os.Lstat(absSrc)
	if err != nil {
		return err
	}
	if info.IsDir() && diredIsSubpath(absSrc, absDst) {
		return errors.New("dired: cannot copy directory into itself")
	}
	if !info.IsDir() && info.Mode()&fs.ModeSymlink == 0 {
		if dstInfo, statErr := os.Stat(absDst); statErr == nil && os.SameFile(info, dstInfo) {
			return errors.New("dired: source and destination are the same file")
		}
	}
	return diredCopyEntry(absSrc, absDst, info)
}

func diredCopyEntry(src, dst string, info fs.FileInfo) error {
	mode := info.Mode()
	switch {
	case mode&fs.ModeSymlink != 0:
		target, err := os.Readlink(src)
		if err != nil {
			return err
		}
		if err := os.Symlink(target, dst); err == nil {
			return nil
		} else {
			if errors.Is(err, os.ErrExist) {
				return err
			}
			// Only fall back to copying target content on permission/unsupported errors
			// (e.g., platforms without symlink creation privilege).
			if !errors.Is(err, os.ErrPermission) && !errors.Is(err, errors.ErrUnsupported) {
				return err
			}
			targetInfo, statErr := os.Stat(src)
			if statErr != nil {
				return err
			}
			resolvedSrc, evalErr := filepath.EvalSymlinks(src)
			if evalErr != nil {
				return err
			}
			resolvedSrc, absErr := filepath.Abs(resolvedSrc)
			if absErr != nil {
				return err
			}
			if targetInfo.IsDir() {
				checkDst := dst
				if parentResolved, pErr := filepath.EvalSymlinks(filepath.Dir(dst)); pErr == nil {
					checkDst = filepath.Join(parentResolved, filepath.Base(dst))
				}
				if diredIsSubpath(resolvedSrc, checkDst) {
					return errors.New("dired: cannot copy directory into itself")
				}
			}
			return diredCopyEntry(resolvedSrc, dst, targetInfo)
		}
	case info.IsDir():
		perm := mode.Perm()
		// Ensure owner write/exec while populating children, then restore exact perm.
		createPerm := perm | 0o700
		if err := os.MkdirAll(dst, createPerm); err != nil {
			return err
		}
		entries, err := os.ReadDir(src)
		if err != nil {
			return err
		}
		for _, de := range entries {
			childSrc := filepath.Join(src, de.Name())
			childDst := filepath.Join(dst, de.Name())
			childInfo, err := os.Lstat(childSrc)
			if err != nil {
				return err
			}
			if err := diredCopyEntry(childSrc, childDst, childInfo); err != nil {
				return err
			}
		}
		return os.Chmod(dst, perm)
	case mode.IsRegular():
		return diredCopyRegularFile(src, dst, mode.Perm())
	default:
		return fmt.Errorf("dired: unsupported file type for %q (%s)", src, mode.String())
	}
}

func diredCopyRegularFile(src, dst string, perm fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Chmod(dst, perm)
}

// DiredRename renames (moves) src to dst.
func DiredRename(src, dst string) error {
	src = diredExpandHomePath(strings.TrimSpace(src))
	dst = diredExpandHomePath(strings.TrimSpace(dst))
	if src == "" || dst == "" {
		return os.ErrInvalid
	}
	return os.Rename(src, dst)
}

// DiredMkdir creates directory path along with any necessary parents.
func DiredMkdir(path string) error {
	path = diredExpandHomePath(strings.TrimSpace(path))
	if path == "" {
		return os.ErrInvalid
	}
	return os.MkdirAll(path, 0o755)
}
