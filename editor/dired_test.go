package editor

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDiredReadAndSort(t *testing.T) {
	dir := t.TempDir()

	// Create directories and files with deterministic sizes and mtimes.
	subZ := filepath.Join(dir, "zetaDir")
	subA := filepath.Join(dir, "AlphaDir")
	if err := os.Mkdir(subZ, 0o755); err != nil {
		t.Fatalf("mkdir zetaDir: %v", err)
	}
	if err := os.Mkdir(subA, 0o755); err != nil {
		t.Fatalf("mkdir AlphaDir: %v", err)
	}

	fileB := filepath.Join(dir, "b.txt")
	fileA := filepath.Join(dir, "A.txt")
	fileLarge := filepath.Join(dir, "large.bin")
	if err := os.WriteFile(fileB, []byte("bb"), 0o644); err != nil {
		t.Fatalf("write b.txt: %v", err)
	}
	if err := os.WriteFile(fileA, []byte("aaaaaaaaaa"), 0o644); err != nil {
		t.Fatalf("write A.txt: %v", err)
	}
	// Exceed the 4096-byte size typical of empty directories on Linux filesystems.
	if err := os.WriteFile(fileLarge, make([]byte, 16384), 0o644); err != nil {
		t.Fatalf("write large.bin: %v", err)
	}

	baseTime := time.Date(2025, 1, 10, 12, 0, 0, 0, time.UTC)
	times := map[string]time.Time{
		subZ:      baseTime.Add(1 * time.Hour),
		subA:      baseTime.Add(2 * time.Hour),
		fileA:     baseTime.Add(3 * time.Hour),
		fileLarge: baseTime.Add(4 * time.Hour),
		fileB:     baseTime.Add(5 * time.Hour), // newest
	}
	for p, tm := range times {
		if err := os.Chtimes(p, tm, tm); err != nil {
			t.Fatalf("chtimes %s: %v", p, err)
		}
	}

	// Default ("name") sort: ".." first, then dirs case-insensitive, then files case-insensitive.
	absDir, entries, err := ReadDiredEntries(dir, "")
	if err != nil {
		t.Fatalf("ReadDiredEntries(name): %v", err)
	}
	if absDir == "" {
		t.Fatal("expected non-empty absDir")
	}
	gotNames := make([]string, len(entries))
	for i, e := range entries {
		gotNames[i] = e.Name
		if e.Mark != ' ' {
			t.Errorf("entry %q mark = %q, want ' '", e.Name, e.Mark)
		}
	}
	wantNameOrder := []string{"..", "AlphaDir", "zetaDir", "A.txt", "b.txt", "large.bin"}
	if strings.Join(gotNames, ",") != strings.Join(wantNameOrder, ",") {
		t.Errorf("name sort got %v, want %v", gotNames, wantNameOrder)
	}
	if entries[0].Path != filepath.Dir(absDir) || !entries[0].IsDir {
		t.Errorf("parent entry = %+v, want dir pointing to %q", entries[0], filepath.Dir(absDir))
	}

	// Time sort: ".." stays first, then newest mtime first.
	_, timeEntries, err := ReadDiredEntries(dir, DiredSortTime)
	if err != nil {
		t.Fatalf("ReadDiredEntries(time): %v", err)
	}
	gotTime := make([]string, len(timeEntries))
	for i, e := range timeEntries {
		gotTime[i] = e.Name
	}
	wantTimeOrder := []string{"..", "b.txt", "large.bin", "A.txt", "AlphaDir", "zetaDir"}
	if strings.Join(gotTime, ",") != strings.Join(wantTimeOrder, ",") {
		t.Errorf("time sort got %v, want %v", gotTime, wantTimeOrder)
	}

	// Size sort: ".." stays first, then largest first.
	_, sizeEntries, err := ReadDiredEntries(dir, DiredSortSize)
	if err != nil {
		t.Fatalf("ReadDiredEntries(size): %v", err)
	}
	if sizeEntries[0].Name != ".." {
		t.Fatalf("size sort first entry = %q, want ..", sizeEntries[0].Name)
	}
	if sizeEntries[1].Name != "large.bin" {
		t.Errorf("size sort largest entry = %q, want large.bin", sizeEntries[1].Name)
	}
	// Verify non-increasing size among all entries after "..".
	for i := 2; i < len(sizeEntries); i++ {
		if sizeEntries[i].Size > sizeEntries[i-1].Size {
			t.Errorf("size sort not descending at %d: %s(%d) > %s(%d)",
				i, sizeEntries[i].Name, sizeEntries[i].Size, sizeEntries[i-1].Name, sizeEntries[i-1].Size)
		}
	}

	// Nonexistent directory returns an error.
	if _, _, err := ReadDiredEntries(filepath.Join(dir, "does-not-exist"), "name"); err == nil {
		t.Error("expected error for nonexistent directory")
	}
}

func TestDiredRootAndTildeAndSymlinks(t *testing.T) {
	if runtime.GOOS != "windows" {
		// Root directory should not contain a ".." entry.
		_, rootEntries, err := ReadDiredEntries("/", DiredSortName)
		if err != nil {
			t.Fatalf("ReadDiredEntries(/): %v", err)
		}
		for _, e := range rootEntries {
			if e.Name == ".." {
				t.Errorf("filesystem root should not include '..' entry")
			}
		}

		// Tilde expansion.
		fakeHome := t.TempDir()
		sub := filepath.Join(fakeHome, "proj")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatalf("mkdir proj: %v", err)
		}
		t.Setenv("HOME", fakeHome)
		abs, entries, err := ReadDiredEntries("~/proj", DiredSortName)
		if err != nil {
			t.Fatalf("ReadDiredEntries(~/proj): %v", err)
		}
		if abs != sub {
			t.Errorf("tilde absDir = %q, want %q", abs, sub)
		}
		if len(entries) != 1 || entries[0].Name != ".." {
			t.Errorf("unexpected entries in empty ~/proj: %+v", entries)
		}
	}

	// Broken symlink and valid symlink to directory should not fail ReadDiredEntries.
	dir := t.TempDir()
	targetDir := filepath.Join(dir, "realdir")
	if err := os.Mkdir(targetDir, 0o755); err != nil {
		t.Fatalf("mkdir realdir: %v", err)
	}
	brokenLink := filepath.Join(dir, "broken.lnk")
	dirLink := filepath.Join(dir, "dir.lnk")
	if err := os.Symlink(filepath.Join(dir, "nonexistent-target"), brokenLink); err != nil {
		t.Skipf("symlinks not supported in this environment: %v", err)
	}
	if err := os.Symlink(targetDir, dirLink); err != nil {
		t.Fatalf("symlink dir.lnk: %v", err)
	}

	_, entries, err := ReadDiredEntries(dir, DiredSortName)
	if err != nil {
		t.Fatalf("ReadDiredEntries with symlinks failed: %v", err)
	}
	foundBroken := false
	foundDirLink := false
	for _, e := range entries {
		switch e.Name {
		case "broken.lnk":
			foundBroken = true
			if e.IsDir {
				t.Errorf("broken symlink should have IsDir=false")
			}
		case "dir.lnk":
			foundDirLink = true
			if !e.IsDir {
				t.Errorf("symlink to directory should have IsDir=true")
			}
		}
	}
	if !foundBroken || !foundDirLink {
		t.Errorf("missing symlink entries: broken=%v dirLink=%v", foundBroken, foundDirLink)
	}
}

func TestDiredFormatBuffer(t *testing.T) {
	tm := time.Date(2025, 6, 15, 9, 30, 0, 0, time.UTC)
	entries := []DiredEntry{
		{Name: "..", Path: "/tmp", IsDir: true, Mode: fs.ModeDir | 0o755, Size: 4096, ModTime: tm, Mark: ' '},
		{Name: "src", Path: "/tmp/work/src", IsDir: true, Mode: fs.ModeDir | 0o755, Size: 4096, ModTime: tm, Mark: '*'},
		{Name: "main.go", Path: "/tmp/work/main.go", IsDir: false, Mode: 0o644, Size: 1234, ModTime: tm, Mark: 'D'},
		{Name: "zero.txt", Path: "/tmp/work/zero.txt", IsDir: false, Mode: 0o600, Size: 0, ModTime: time.Time{}, Mark: 0},
	}

	text, lineToEntry := FormatDiredBuffer("/tmp/work", entries, "time")
	lines := strings.Split(text, "\n")
	if len(lines) != 2+len(entries) {
		t.Fatalf("line count = %d, want %d\ntext:\n%s", len(lines), 2+len(entries), text)
	}
	if lines[0] != "  /tmp/work: (sort: time)" {
		t.Errorf("line 0 = %q, want %q", lines[0], "  /tmp/work: (sort: time)")
	}
	wantHelp := "  [RET] open  [m/u] mark  [d] delete  [c] copy  [R] rename  [+] mkdir  [x] exec  [s] sort  [g] refresh  [^] up  [q] quit"
	if lines[1] != wantHelp {
		t.Errorf("line 1 = %q, want %q", lines[1], wantHelp)
	}
	if _, ok := lineToEntry[0]; ok {
		t.Error("line 0 should not map to an entry")
	}
	if _, ok := lineToEntry[1]; ok {
		t.Error("line 1 should not map to an entry")
	}
	for i := range entries {
		gotIdx, ok := lineToEntry[2+i]
		if !ok || gotIdx != i {
			t.Errorf("lineToEntry[%d] = (%d, %v), want (%d, true)", 2+i, gotIdx, ok, i)
		}
	}
	if !strings.HasSuffix(lines[2], "2025-06-15 09:30 ../") {
		t.Errorf("parent line = %q, expected trailing '../'", lines[2])
	}
	if !strings.HasPrefix(lines[3], "* ") || !strings.HasSuffix(lines[3], " src/") {
		t.Errorf("marked dir line = %q", lines[3])
	}
	if !strings.HasPrefix(lines[4], "D ") || !strings.Contains(lines[4], "1234") || !strings.HasSuffix(lines[4], " main.go") {
		t.Errorf("flagged file line = %q", lines[4])
	}
	if !strings.HasPrefix(lines[5], "  ") || !strings.Contains(lines[5], "0000-00-00 00:00") || !strings.HasSuffix(lines[5], " zero.txt") {
		t.Errorf("zero-time file line = %q", lines[5])
	}

	// Empty entries returns non-nil empty map and default sort label "name".
	emptyText, emptyMap := FormatDiredBuffer("/tmp/empty", nil, "")
	if emptyMap == nil || len(emptyMap) != 0 {
		t.Errorf("emptyMap = %v, want non-nil empty map", emptyMap)
	}
	if !strings.HasPrefix(emptyText, "  /tmp/empty: (sort: name)\n") {
		t.Errorf("emptyText header = %q", emptyText)
	}
}

func TestDiredFileOperations(t *testing.T) {
	root := t.TempDir()

	// Mkdir (nested).
	nestedDir := filepath.Join(root, "a", "b", "c")
	if err := DiredMkdir(nestedDir); err != nil {
		t.Fatalf("DiredMkdir: %v", err)
	}
	if info, err := os.Stat(nestedDir); err != nil || !info.IsDir() {
		t.Fatalf("expected nested dir to exist: err=%v", err)
	}
	if err := DiredMkdir(""); err == nil {
		t.Error("DiredMkdir empty path should fail")
	}

	// Copy regular file & verify content + permissions.
	srcFile := filepath.Join(root, "src.txt")
	if err := os.WriteFile(srcFile, []byte("hello dired"), 0o640); err != nil {
		t.Fatalf("write src.txt: %v", err)
	}
	dstFile := filepath.Join(root, "dst.txt")
	if err := DiredCopy(srcFile, dstFile); err != nil {
		t.Fatalf("DiredCopy file: %v", err)
	}
	data, err := os.ReadFile(dstFile)
	if err != nil || string(data) != "hello dired" {
		t.Fatalf("copied file content = %q, err = %v", string(data), err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(dstFile)
		if err != nil {
			t.Fatalf("stat dstFile: %v", err)
		}
		if info.Mode().Perm() != 0o640 {
			t.Errorf("copied file perm = %o, want 0640", info.Mode().Perm())
		}
	}

	// Copy directory recursively.
	srcTree := filepath.Join(root, "tree")
	if err := DiredMkdir(filepath.Join(srcTree, "sub")); err != nil {
		t.Fatalf("mkdir tree/sub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcTree, "root.txt"), []byte("root"), 0o644); err != nil {
		t.Fatalf("write root.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(srcTree, "sub", "leaf.txt"), []byte("leaf"), 0o600); err != nil {
		t.Fatalf("write leaf.txt: %v", err)
	}
	dstTree := filepath.Join(root, "tree-copy")
	if err := DiredCopy(srcTree, dstTree); err != nil {
		t.Fatalf("DiredCopy dir: %v", err)
	}
	leafData, err := os.ReadFile(filepath.Join(dstTree, "sub", "leaf.txt"))
	if err != nil || string(leafData) != "leaf" {
		t.Fatalf("copied tree leaf = %q, err = %v", string(leafData), err)
	}
	if runtime.GOOS != "windows" {
		leafInfo, err := os.Stat(filepath.Join(dstTree, "sub", "leaf.txt"))
		if err != nil {
			t.Fatalf("stat leaf: %v", err)
		}
		if leafInfo.Mode().Perm() != 0o600 {
			t.Errorf("copied leaf perm = %o, want 0600", leafInfo.Mode().Perm())
		}
	}

	// Copy symlink preserves link target when supported, and fails without
	// overwriting/truncating existing destinations or targets.
	srcLink := filepath.Join(root, "link-src")
	dstLink := filepath.Join(root, "link-dst")
	if err := os.Symlink(srcFile, srcLink); err == nil {
		if err := DiredCopy(srcLink, dstLink); err != nil {
			t.Fatalf("DiredCopy symlink: %v", err)
		}
		gotTarget, err := os.Readlink(dstLink)
		if err != nil {
			t.Fatalf("readlink dstLink: %v", err)
		}
		if gotTarget != srcFile {
			t.Errorf("copied symlink target = %q, want %q", gotTarget, srcFile)
		}

		// Copying symlink over an existing regular file must fail and leave both files intact.
		existingFile := filepath.Join(root, "existing.txt")
		if err := os.WriteFile(existingFile, []byte("keep-me"), 0o644); err != nil {
			t.Fatalf("write existing.txt: %v", err)
		}
		if err := DiredCopy(srcLink, existingFile); err == nil {
			t.Error("DiredCopy(symlink, existingFile) should return an error")
		}
		if got, err := os.ReadFile(existingFile); err != nil || string(got) != "keep-me" {
			t.Errorf("existingFile modified: got %q, err=%v", string(got), err)
		}
		if got, err := os.ReadFile(srcFile); err != nil || string(got) != "hello dired" {
			t.Errorf("symlink target modified: got %q, err=%v", string(got), err)
		}

		// Copying symlink over another symlink to the same target must fail and NOT truncate target.
		if err := DiredCopy(srcLink, dstLink); err == nil {
			t.Error("DiredCopy(symlink, existingSymlink) should return an error")
		}
		if got, err := os.ReadFile(srcFile); err != nil || string(got) != "hello dired" {
			t.Errorf("symlink target truncated/modified: got %q, err=%v", string(got), err)
		}
	}

	// Guard against copying onto self or into own descendant.
	if err := DiredCopy(srcFile, srcFile); err == nil {
		t.Error("expected error copying file onto itself")
	}
	if err := DiredCopy(srcTree, filepath.Join(srcTree, "nested-copy")); err == nil {
		t.Error("expected error copying directory into itself")
	}

	// Rename file and directory.
	renamedFile := filepath.Join(root, "renamed.txt")
	if err := DiredRename(dstFile, renamedFile); err != nil {
		t.Fatalf("DiredRename file: %v", err)
	}
	if _, err := os.Stat(dstFile); !os.IsNotExist(err) {
		t.Errorf("old file should not exist after rename")
	}
	if _, err := os.Stat(renamedFile); err != nil {
		t.Errorf("renamed file should exist: %v", err)
	}
	if err := DiredRename("", renamedFile); err == nil {
		t.Error("DiredRename empty src should fail")
	}

	// Delete file and nested directory.
	if err := DiredDelete(renamedFile); err != nil {
		t.Fatalf("DiredDelete file: %v", err)
	}
	if _, err := os.Stat(renamedFile); !os.IsNotExist(err) {
		t.Errorf("deleted file still exists")
	}
	if err := DiredDelete(dstTree); err != nil {
		t.Fatalf("DiredDelete dir: %v", err)
	}
	if _, err := os.Stat(dstTree); !os.IsNotExist(err) {
		t.Errorf("deleted dir still exists")
	}
	if err := DiredDelete(""); err == nil {
		t.Error("DiredDelete empty path should fail")
	}
	if runtime.GOOS != "windows" {
		if err := DiredDelete("/"); err == nil {
			t.Error("DiredDelete('/') must refuse to delete filesystem root")
		}
	}
}
