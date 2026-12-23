package editor

import "testing"

func TestCommentSyntaxForMode(t *testing.T) {
	cases := []struct {
		mode       string
		line       string
		blockStart string
		blockEnd   string
		ok         bool
	}{
		{"go-mode", "//", "/*", "*/", true},
		{"c-mode", "//", "/*", "*/", true},
		{"cpp-mode", "//", "/*", "*/", true},
		{"js-mode", "//", "/*", "*/", true},
		{"ts-mode", "//", "/*", "*/", true},
		{"rust-mode", "//", "/*", "*/", true},
		{"java-mode", "//", "/*", "*/", true},
		{"swift-mode", "//", "/*", "*/", true},
		{"scheme-mode", ";", "", "", true},
		{"lisp-mode", ";", "", "", true},
		{"ini-mode", ";", "", "", true},
		{"python-mode", "#", "", "", true},
		{"sh-mode", "#", "", "", true},
		{"yaml-mode", "#", "", "", true},
		{"toml-mode", "#", "", "", true},
		{"makefile-mode", "#", "", "", true},
		{"sql-mode", "--", "", "", true},
		{"lua-mode", "--", "", "", true},
		{"html-mode", "", "<!--", "-->", true},
		{"xml-mode", "", "<!--", "-->", true},
		{"css-mode", "", "/*", "*/", true},
		{"text-mode", "", "", "", false},
		{"unknown-mode", "", "", "", false},
	}

	for _, tc := range cases {
		syn, ok := CommentSyntaxForMode(tc.mode)
		if ok != tc.ok {
			t.Errorf("mode %q: got ok=%v, want %v", tc.mode, ok, tc.ok)
			continue
		}
		if !ok {
			continue
		}
		if syn.Line != tc.line || syn.BlockStart != tc.blockStart || syn.BlockEnd != tc.blockEnd {
			t.Errorf("mode %q: got %+v, want {Line:%q BlockStart:%q BlockEnd:%q}", tc.mode, syn, tc.line, tc.blockStart, tc.blockEnd)
		}
	}
}

func TestCommentToggleLineCommentAndUncomment(t *testing.T) {
	syn, _ := CommentSyntaxForMode("go-mode")
	buf := NewBuffer("a.go", "a := 1\nb := 2\nc := 3")

	n := ToggleCommentLines(buf, 0, 2, syn)
	if n != 3 {
		t.Fatalf("comment modified %d lines, want 3", n)
	}
	wantCommented := "// a := 1\n// b := 2\n// c := 3"
	if got := buf.Text(); got != wantCommented {
		t.Fatalf("after comment:\ngot:  %q\nwant: %q", got, wantCommented)
	}

	n = ToggleCommentLines(buf, 0, 2, syn)
	if n != 3 {
		t.Fatalf("uncomment modified %d lines, want 3", n)
	}
	wantUncommented := "a := 1\nb := 2\nc := 3"
	if got := buf.Text(); got != wantUncommented {
		t.Fatalf("after uncomment:\ngot:  %q\nwant: %q", got, wantUncommented)
	}
}

func TestCommentUncommentStripsAtMostOneSpace(t *testing.T) {
	syn, _ := CommentSyntaxForMode("python-mode")
	buf := NewBuffer("a.py", "#a\n# b\n#  c")

	n := ToggleCommentLines(buf, 0, 2, syn)
	if n != 3 {
		t.Fatalf("modified %d lines, want 3", n)
	}
	want := "a\nb\n c"
	if got := buf.Text(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCommentMixedLinesCommentsAll(t *testing.T) {
	syn, _ := CommentSyntaxForMode("scheme-mode")
	buf := NewBuffer("a.scm", "; (define a 1)\n(define b 2)\n; (define c 3)")

	n := ToggleCommentLines(buf, 0, 2, syn)
	if n != 3 {
		t.Fatalf("modified %d lines, want 3", n)
	}
	want := "; ; (define a 1)\n; (define b 2)\n; ; (define c 3)"
	if got := buf.Text(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCommentPreservesCommonIndentAndSkipsBlanks(t *testing.T) {
	syn, _ := CommentSyntaxForMode("go-mode")
	src := "func f() {\n    x := 1\n\n      y := 2\n   \n    return\n}"
	buf := NewBuffer("a.go", src)

	n := ToggleCommentLines(buf, 1, 5, syn)
	if n != 3 {
		t.Fatalf("modified %d lines, want 3", n)
	}
	want := "func f() {\n    // x := 1\n\n    //   y := 2\n   \n    // return\n}"
	if got := buf.Text(); got != want {
		t.Fatalf("after comment:\ngot:  %q\nwant: %q", got, want)
	}

	n = ToggleCommentLines(buf, 1, 5, syn)
	if n != 3 {
		t.Fatalf("uncomment modified %d lines, want 3", n)
	}
	if got := buf.Text(); got != src {
		t.Fatalf("after uncomment:\ngot:  %q\nwant: %q", got, src)
	}
}

func TestCommentPreservesTabIndent(t *testing.T) {
	syn, _ := CommentSyntaxForMode("go-mode")
	src := "\tfoo()\n\t\tbar()"
	buf := NewBuffer("a.go", src)

	n := ToggleCommentLines(buf, 0, 1, syn)
	if n != 2 {
		t.Fatalf("modified %d lines, want 2", n)
	}
	want := "\t// foo()\n\t// \tbar()"
	if got := buf.Text(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	ToggleCommentLines(buf, 0, 1, syn)
	if got := buf.Text(); got != src {
		t.Fatalf("roundtrip got %q, want %q", got, src)
	}
}

func TestCommentBlockOnlyHTMLAndCSS(t *testing.T) {
	t.Run("html multiline", func(t *testing.T) {
		syn, _ := CommentSyntaxForMode("html-mode")
		src := "  <div>\n    hello\n  </div>  "
		buf := NewBuffer("a.html", src)

		n := ToggleCommentLines(buf, 0, 2, syn)
		if n != 2 {
			t.Fatalf("wrap modified %d lines, want 2", n)
		}
		want := "  <!-- <div>\n    hello\n  </div> -->  "
		if got := buf.Text(); got != want {
			t.Fatalf("wrap got %q, want %q", got, want)
		}

		n = ToggleCommentLines(buf, 0, 2, syn)
		if n != 2 {
			t.Fatalf("unwrap modified %d lines, want 2", n)
		}
		if got := buf.Text(); got != src {
			t.Fatalf("unwrap got %q, want %q", got, src)
		}
	})

	t.Run("css single line", func(t *testing.T) {
		syn, _ := CommentSyntaxForMode("css-mode")
		src := "  color: red;  "
		buf := NewBuffer("a.css", src)

		n := ToggleCommentLines(buf, 0, 0, syn)
		if n != 1 {
			t.Fatalf("wrap modified %d lines, want 1", n)
		}
		want := "  /* color: red; */  "
		if got := buf.Text(); got != want {
			t.Fatalf("wrap got %q, want %q", got, want)
		}

		n = ToggleCommentLines(buf, 0, 0, syn)
		if n != 1 {
			t.Fatalf("unwrap modified %d lines, want 1", n)
		}
		if got := buf.Text(); got != src {
			t.Fatalf("unwrap got %q, want %q", got, src)
		}
	})

	t.Run("html degenerate marker", func(t *testing.T) {
		syn, _ := CommentSyntaxForMode("html-mode")
		buf := NewBuffer("a.html", "<!-->")
		ToggleCommentLines(buf, 0, 0, syn)
		want := "<!-- <!--> -->"
		if got := buf.Text(); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})
}

func TestCommentSingleStepUndo(t *testing.T) {
	syn, _ := CommentSyntaxForMode("go-mode")
	orig := "line1\nline2\nline3\nline4"
	buf := NewBuffer("a.go", orig)

	ToggleCommentLines(buf, 0, 3, syn)
	if buf.Text() == orig {
		t.Fatalf("expected buffer to change")
	}
	if !buf.Undo() {
		t.Fatalf("expected Undo to succeed")
	}
	if got := buf.Text(); got != orig {
		t.Fatalf("single Undo did not restore original:\ngot:  %q\nwant: %q", got, orig)
	}
}

func TestCommentCurrentLineAndSelection(t *testing.T) {
	syn, _ := CommentSyntaxForMode("sh-mode")
	buf := NewBuffer("a.sh", "echo 1\necho 2\necho 3\n")

	// No mark active -> current line only.
	buf.SetPoint(len("echo 1\n"))
	n := ToggleCommentSelectionOrLine(buf, syn)
	if n != 1 {
		t.Fatalf("expected 1 line modified, got %d", n)
	}
	if got := buf.Text(); got != "echo 1\n# echo 2\necho 3\n" {
		t.Fatalf("unexpected text: %q", got)
	}

	// Undo to restore, then select first two lines including trailing newline.
	buf.Undo()
	buf.SetMark(0)
	buf.SetPoint(len("echo 1\necho 2\n"))
	n = ToggleCommentSelectionOrLine(buf, syn)
	if n != 2 {
		t.Fatalf("expected 2 lines modified (trailing newline excluded), got %d", n)
	}
	want := "# echo 1\n# echo 2\necho 3\n"
	if got := buf.Text(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	// ToggleCurrentLine on last line (echo 3).
	buf.ClearMark()
	buf.SetPoint(len(want) - 2)
	n = ToggleCommentCurrentLine(buf, syn)
	if n != 1 {
		t.Fatalf("expected 1 line modified, got %d", n)
	}
	if got := buf.Text(); got != "# echo 1\n# echo 2\n# echo 3\n" {
		t.Fatalf("got %q", got)
	}
}

func TestCommentReadOnlyNoOp(t *testing.T) {
	syn, _ := CommentSyntaxForMode("go-mode")
	buf := NewBuffer("ro.go", "package main")
	buf.SetReadOnly(true)

	if n := ToggleCommentLines(buf, 0, 0, syn); n != 0 {
		t.Fatalf("expected 0 lines modified on read-only buffer, got %d", n)
	}
	if got := buf.Text(); got != "package main" {
		t.Fatalf("read-only buffer was modified: %q", got)
	}
}
