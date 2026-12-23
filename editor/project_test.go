package editor

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func writeTestFile(t *testing.T, root, rel string, content []byte) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, content, 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func TestListProjectFilesGitignore(t *testing.T) {
	root := t.TempDir()

	// Root .gitignore covering comments, blank lines, trailing '/', leading '/', '*', '?', '**', and '!' negation.
	gitignore := strings.Join([]string{
		"# Ignore logs except important.log",
		"",
		"*.log",
		"!important.log",
		"/rootonly.txt",
		"build/",
		"**/generated/*.go",
		"tmp?.txt",
	}, "\n")
	writeTestFile(t, root, ".gitignore", []byte(gitignore))

	// Always-skipped directories.
	writeTestFile(t, root, ".git/config", []byte("core"))
	writeTestFile(t, root, "node_modules/pkg/index.js", []byte("js"))
	writeTestFile(t, root, ".cache/data", []byte("cache"))
	writeTestFile(t, root, "dist/bundle.js", []byte("bundle"))
	writeTestFile(t, root, "target/app", []byte("bin"))
	writeTestFile(t, root, "__pycache__/mod.pyc", []byte("pyc"))

	// Ignored by root .gitignore.
	writeTestFile(t, root, "app.log", []byte("log"))
	writeTestFile(t, root, "sub/debug.log", []byte("log"))
	writeTestFile(t, root, "rootonly.txt", []byte("skip"))
	writeTestFile(t, root, "build/out.txt", []byte("skip"))
	writeTestFile(t, root, "pkg/generated/types.go", []byte("skip"))
	writeTestFile(t, root, "tmp1.txt", []byte("skip"))

	// Kept files.
	writeTestFile(t, root, "main.go", []byte("package main\n"))
	writeTestFile(t, root, "important.log", []byte("keep\n"))
	writeTestFile(t, root, "sub/rootonly.txt", []byte("keep because anchored at root\n"))
	writeTestFile(t, root, "tmp12.txt", []byte("keep because ? matches single char\n"))
	writeTestFile(t, root, "sub/build", []byte("keep because build/ only ignores directories"))

	// Nested .gitignore.
	writeTestFile(t, root, "sub/.gitignore", []byte("*.secret\n"))
	writeTestFile(t, root, "sub/key.secret", []byte("skip"))
	writeTestFile(t, root, "other/key.secret", []byte("keep because rule is scoped to sub/"))

	got, err := ListProjectFiles(root, 0)
	if err != nil {
		t.Fatalf("ListProjectFiles failed: %v", err)
	}

	want := []string{
		".gitignore",
		"important.log",
		"main.go",
		"other/key.secret",
		"sub/.gitignore",
		"sub/build",
		"sub/rootonly.txt",
		"tmp12.txt",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ListProjectFiles mismatch:\ngot:  %v\nwant: %v", got, want)
	}
}

func TestListProjectFilesMaxLimit(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a.txt", "b.txt", "c.txt", "d.txt"} {
		writeTestFile(t, root, name, []byte(name))
	}
	got, err := ListProjectFiles(root, 2)
	if err != nil {
		t.Fatalf("ListProjectFiles failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 files, got %v", got)
	}
}

func TestSearchProjectFiles(t *testing.T) {
	root := t.TempDir()

	writeTestFile(t, root, ".gitignore", []byte("ignored.txt\n"))
	writeTestFile(t, root, "ignored.txt", []byte("needle in ignored\n"))
	writeTestFile(t, root, "alpha.go", []byte("package alpha\n// TODO: fix needle here\nfunc Needle() {}\n"))
	writeTestFile(t, root, "sub/beta.txt", []byte("no match\nsecond NEEDLE line\n"))

	// Binary file with NUL byte in first 1KB should be skipped.
	bin := append([]byte("needle "), 0, 1, 2, 3)
	writeTestFile(t, root, "bin.dat", bin)

	// Oversized file (> 2MB) should be skipped.
	big := make([]byte, maxProjectSearchFileSize+1024)
	copy(big, []byte("needle in huge file\n"))
	writeTestFile(t, root, "huge.txt", big)

	// Smart-case literal search ("needle" is lowercase -> case-insensitive).
	matches, err := SearchProjectFiles(root, "needle", false, 0)
	if err != nil {
		t.Fatalf("SearchProjectFiles failed: %v", err)
	}
	if len(matches) != 3 {
		t.Fatalf("expected 3 literal matches, got %d: %+v", len(matches), matches)
	}
	if matches[0].RelPath != "alpha.go" || matches[0].Line != 2 || matches[0].Col != 14 {
		t.Fatalf("unexpected match[0]: %+v", matches[0])
	}
	if matches[1].RelPath != "alpha.go" || matches[1].Line != 3 || matches[1].Col != 6 {
		t.Fatalf("unexpected match[1]: %+v", matches[1])
	}
	if matches[2].RelPath != "sub/beta.txt" || matches[2].Line != 2 || matches[2].Col != 8 {
		t.Fatalf("unexpected match[2]: %+v", matches[2])
	}

	// Case-sensitive literal search ("Needle" has uppercase).
	csMatches, err := SearchProjectFiles(root, "Needle", false, 0)
	if err != nil {
		t.Fatalf("SearchProjectFiles case-sensitive failed: %v", err)
	}
	if len(csMatches) != 1 || csMatches[0].Line != 3 {
		t.Fatalf("expected 1 case-sensitive match on line 3, got %+v", csMatches)
	}

	// Regexp search.
	reMatches, err := SearchProjectFiles(root, `TODO:.*needle`, true, 0)
	if err != nil {
		t.Fatalf("SearchProjectFiles regexp failed: %v", err)
	}
	if len(reMatches) != 1 || reMatches[0].RelPath != "alpha.go" || reMatches[0].Line != 2 {
		t.Fatalf("unexpected regexp matches: %+v", reMatches)
	}
	if !strings.Contains(reMatches[0].Text, "TODO: fix needle here") {
		t.Fatalf("unexpected match text: %q", reMatches[0].Text)
	}

	// Max matches cap.
	capped, err := SearchProjectFiles(root, "needle", false, 1)
	if err != nil {
		t.Fatalf("SearchProjectFiles capped failed: %v", err)
	}
	if len(capped) != 1 {
		t.Fatalf("expected 1 capped match, got %d", len(capped))
	}
}

func TestFilterFuzzyPaths(t *testing.T) {
	paths := []string{
		"docs/project_guide.md",
		"editor/project.go",
		"editor/project_test.go",
		"stdlib/editor/core.scm",
		"stdlib/editor/project.scm",
	}

	got := FilterFuzzyPaths(paths, "project.go", 3)
	if len(got) == 0 || got[0] != "editor/project.go" {
		t.Fatalf("expected editor/project.go first, got %v", got)
	}

	sub := FilterFuzzyPaths(paths, "edpr", 5)
	if len(sub) == 0 {
		t.Fatalf("expected fuzzy subsequence matches for edpr, got empty")
	}

	all := FilterFuzzyPaths(paths, "", 2)
	if len(all) != 2 {
		t.Fatalf("expected empty query limit=2 to return 2 items, got %v", all)
	}
}
