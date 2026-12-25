package editor

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestOSC52SequenceAndWrite(t *testing.T) {
	// Disabled modes return empty string and write nothing.
	for _, mode := range []int{-1, 0} {
		if got := OSC52Sequence("hello", mode); got != "" {
			t.Fatalf("mode %d: got %q, want empty", mode, got)
		}
		var buf bytes.Buffer
		if err := WriteOSC52(&buf, "hello", mode); err != nil || buf.Len() != 0 {
			t.Fatalf("WriteOSC52 mode %d: err=%v buf=%q", mode, err, buf.String())
		}
	}
	// Nil writer is a safe no-op.
	if err := WriteOSC52(nil, "hello", OSC52BEL); err != nil {
		t.Fatalf("WriteOSC52 nil writer: %v", err)
	}

	// Mode 1: BEL terminator with UTF-8 / CJK content.
	text := "Hello, 世界! 🚀\nline2"
	seqBEL := OSC52Sequence(text, OSC52BEL)
	if !strings.HasPrefix(seqBEL, "\x1b]52;c;") || !strings.HasSuffix(seqBEL, "\x07") {
		t.Fatalf("unexpected BEL framing: %q", seqBEL)
	}
	b64BEL := strings.TrimSuffix(strings.TrimPrefix(seqBEL, "\x1b]52;c;"), "\x07")
	decoded, err := base64.StdEncoding.DecodeString(b64BEL)
	if err != nil || string(decoded) != text {
		t.Fatalf("BEL roundtrip mismatch: decoded=%q err=%v", string(decoded), err)
	}

	// Mode 2: ST terminator.
	var buf bytes.Buffer
	if err := WriteOSC52(&buf, text, OSC52ST); err != nil {
		t.Fatal(err)
	}
	seqST := buf.String()
	if !strings.HasPrefix(seqST, "\x1b]52;c;") || !strings.HasSuffix(seqST, "\x1b\\") {
		t.Fatalf("unexpected ST framing: %q", seqST)
	}
	b64ST := strings.TrimSuffix(strings.TrimPrefix(seqST, "\x1b]52;c;"), "\x1b\\")
	decodedST, err := base64.StdEncoding.DecodeString(b64ST)
	if err != nil || string(decodedST) != text {
		t.Fatalf("ST roundtrip mismatch: decoded=%q err=%v", string(decodedST), err)
	}

	// Payload cap > MaxOSC52Bytes truncates cleanly on a UTF-8 rune boundary.
	// Use 3-byte CJK runes so MaxOSC52Bytes (1048576 % 3 == 1) falls mid-rune!
	huge := strings.Repeat("中", MaxOSC52Bytes/3+100)
	seqHuge := OSC52Sequence(huge, OSC52BEL)
	b64Huge := strings.TrimSuffix(strings.TrimPrefix(seqHuge, "\x1b]52;c;"), "\x07")
	decodedHuge, err := base64.StdEncoding.DecodeString(b64Huge)
	if err != nil {
		t.Fatalf("base64 decode huge failed: %v", err)
	}
	if len(decodedHuge) > MaxOSC52Bytes {
		t.Fatalf("decoded length %d exceeds MaxOSC52Bytes %d", len(decodedHuge), MaxOSC52Bytes)
	}
	if !utf8.Valid(decodedHuge) {
		t.Fatal("truncated OSC 52 payload split a UTF-8 rune")
	}
	if len(decodedHuge) != (MaxOSC52Bytes/3)*3 {
		t.Fatalf("decoded length = %d, want %d", len(decodedHuge), (MaxOSC52Bytes/3)*3)
	}
}

func TestExpandUserPath(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)

	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"~", fakeHome},
		{"~/", fakeHome + string(os.PathSeparator)},
		{"~/notes/todo.org", filepath.Join(fakeHome, "notes", "todo.org")},
		{"~/notes/", filepath.Join(fakeHome, "notes") + string(os.PathSeparator)},
		{"~otheruser/foo", "~otheruser/foo"},
		{"/tmp/abs.txt", "/tmp/abs.txt"},
		{"relative/path.go", "relative/path.go"},
	}
	for _, tc := range tests {
		if got := ExpandUserPath(tc.in); got != tc.want {
			t.Errorf("ExpandUserPath(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestListDirSortingAndTilde(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)

	// Create mixed-case directories and files.
	for _, d := range []string{"zeta", "Alpha", "beta"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"readme.md", "Makefile", "alpha.go", "a.txt"} {
		if err := os.WriteFile(filepath.Join(root, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	entries, err := ListDir("~")
	if err != nil {
		t.Fatalf("ListDir(~) failed: %v", err)
	}

	want := []DirEntry{
		{Name: "Alpha/", IsDir: true},
		{Name: "beta/", IsDir: true},
		{Name: "zeta/", IsDir: true},
		{Name: "a.txt", IsDir: false},
		{Name: "alpha.go", IsDir: false},
		{Name: "Makefile", IsDir: false},
		{Name: "readme.md", IsDir: false},
	}
	if len(entries) != len(want) {
		t.Fatalf("len(entries) = %d, want %d: %+v", len(entries), len(want), entries)
	}
	for i := range want {
		if entries[i] != want[i] {
			t.Fatalf("entries[%d] = %+v, want %+v (all=%+v)", i, entries[i], want[i], entries)
		}
	}

	// Nonexistent directory returns an error.
	if _, err := ListDir(filepath.Join(root, "does-not-exist")); err == nil {
		t.Fatal("expected error for nonexistent directory")
	}
}

func TestNormalizeClipboardTextAndSessionPaste(t *testing.T) {
	if got := NormalizeClipboardText("a\r\nb\rc\n"); got != "a\nb\nc\n" {
		t.Fatalf("NormalizeClipboardText = %q, want %q", got, "a\nb\nc\n")
	}

	buf := NewBuffer("test.txt", "ab")
	buf.SetPoint(1)
	sess := NewSession(40, 10, buf)
	if !sess.HandleKey(KeyEvent{Key: "PASTE", Paste: "X\r\nY"}) {
		t.Fatal("expected PASTE to be handled")
	}
	if buf.Text() != "aX\nYb" {
		t.Fatalf("buf.Text() = %q, want %q", buf.Text(), "aX\nYb")
	}

	sess.StartMinibuffer("Find: ", "", nil, nil)
	if !sess.HandleKey(KeyEvent{Key: "PASTE", Paste: "foo\nbar\tbaz"}) {
		t.Fatal("expected minibuffer PASTE to be handled")
	}
	if got := sess.Minibuffer().Input; got != "foobar baz" {
		t.Fatalf("minibuffer input = %q, want %q", got, "foobar baz")
	}
}
