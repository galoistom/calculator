package editor

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

func assertValidSpans(t *testing.T, mode, line string, spans []Span) {
	t.Helper()
	prevEnd := 0
	for idx, sp := range spans {
		if sp.Start < 0 || sp.End > len(line) || sp.Start >= sp.End {
			t.Fatalf("mode %q span[%d] out of bounds [%d,%d) for line len %d (%q)", mode, idx, sp.Start, sp.End, len(line), line)
		}
		if sp.Start < prevEnd {
			t.Fatalf("mode %q span[%d] overlaps/unsorted: prevEnd=%d, cur=[%d,%d) in %q", mode, idx, prevEnd, sp.Start, sp.End, line)
		}
		prevEnd = sp.End
	}
}

func findSpanForSubstr(line string, spans []Span, sub string) (Span, bool) {
	idx := strings.Index(line, sub)
	if idx < 0 {
		return Span{}, false
	}
	end := idx + len(sub)
	for _, sp := range spans {
		if sp.Start <= idx && sp.End >= end {
			return sp, true
		}
	}
	return Span{}, false
}

func TestStyleTable(t *testing.T) {
	st := DefaultStyleTable()

	wantDefaults := map[string]Color{
		"default":        DraculaTheme.FG,
		"keyword":        DraculaTheme.Pink,
		"string":         DraculaTheme.Yellow,
		"comment":        DraculaTheme.Comment,
		"number":         DraculaTheme.Purple,
		"type":           DraculaTheme.Cyan,
		"function":       DraculaTheme.Green,
		"variable":       DraculaTheme.Cyan,
		"preprocess":     Hex(0xffb86c),
		"operator":       DraculaTheme.Pink,
		"heading1":       DraculaTheme.Purple,
		"heading2":       DraculaTheme.Cyan,
		"heading3":       DraculaTheme.Green,
		"error":          DraculaTheme.Red,
		"warning":        Hex(0xffb86c),
		"ok":             DraculaTheme.Green,
		"diff-add":       DraculaTheme.Green,
		"diff-del":       DraculaTheme.Red,
		"diff-hunk":      DraculaTheme.Purple,
		"paren-match":    DraculaTheme.Cyan,
		"paren-mismatch": DraculaTheme.Red,
		"prompt":         DraculaTheme.Green,
		"dir":            DraculaTheme.Cyan,
	}
	for role, want := range wantDefaults {
		if got := st.Color(role); got != want {
			t.Errorf("DefaultStyleTable().Color(%q) = %+v, want %+v", role, got, want)
		}
	}

	// Unknown role falls back to default.
	if got := st.Color("no-such-role"); got != DraculaTheme.FG {
		t.Errorf("unknown role fallback = %+v, want %+v", got, DraculaTheme.FG)
	}

	// Live SetColor update (lower and upper hex).
	if err := st.SetColor("keyword", "#12abEF"); err != nil {
		t.Fatalf("SetColor valid hex failed: %v", err)
	}
	if got, want := st.Color("keyword"), RGB(0x12, 0xab, 0xef); got != want {
		t.Errorf("Color(keyword) after SetColor = %+v, want %+v", got, want)
	}

	// Clone isolation.
	cp := st.Clone()
	if err := cp.SetColor("keyword", "#00ff00"); err != nil {
		t.Fatalf("Clone SetColor failed: %v", err)
	}
	if st.Color("keyword") != RGB(0x12, 0xab, 0xef) {
		t.Errorf("mutating clone affected original StyleTable")
	}
	if cp.Color("keyword") != RGB(0x00, 0xff, 0x00) {
		t.Errorf("clone color not updated")
	}

	// Invalid hex / role error cases.
	for _, tc := range []struct {
		role string
		hex  string
	}{
		{"", "#ffffff"},
		{"keyword", ""},
		{"keyword", "ffffff"},
		{"keyword", "#fff"},
		{"keyword", "#12345g"},
		{"keyword", "#1234567"},
	} {
		if err := st.SetColor(tc.role, tc.hex); err == nil {
			t.Errorf("SetColor(%q, %q) expected error, got nil", tc.role, tc.hex)
		}
	}

	// Nil safety.
	var nilST *StyleTable
	if err := nilST.SetColor("keyword", "#ffffff"); err == nil {
		t.Errorf("nil StyleTable.SetColor expected error")
	}
	if got := nilST.Color("keyword"); got != DraculaTheme.FG {
		t.Errorf("nil StyleTable.Color = %+v, want %+v", got, DraculaTheme.FG)
	}
	if nilST.Clone().Color("keyword") != DraculaTheme.Pink {
		t.Errorf("nil StyleTable.Clone did not return Dracula defaults")
	}

	// Concurrent reads and writes under -race.
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				_ = st.SetColor("keyword", fmt.Sprintf("#%02x%02x%02x", id*40, i, 255-i))
				_ = st.Color("keyword")
				_ = st.Clone()
			}
		}(g)
	}
	wg.Wait()
}

func TestDetectMode(t *testing.T) {
	cases := []struct {
		name      string
		path      string
		firstLine string
		want      string
	}{
		// Special buffers
		{"*compilation*", "", "", "compilation-mode"},
		{"*grep*", "", "", "compilation-mode"},
		{"*eshell*", "", "", "eshell-mode"},
		{"*eshell-2*", "", "", "eshell-mode"},
		{"*dired*", "", "", "dired-mode"},
		{"*dired:/tmp*", "", "", "dired-mode"},
		{"*Buffer List*", "", "", "bufed-mode"},
		{"*Diff*", "", "", "diff-mode"},
		{"*scratch*", "", "", "scheme-mode"},

		// Extensions & basenames
		{"changes.diff", "/tmp/changes.diff", "", "diff-mode"},
		{"fix.patch", "", "", "diff-mode"},
		{"init.scm", "/a/b/init.scm", "", "scheme-mode"},
		{"mod.ss", "", "", "scheme-mode"},
		{"lib.sld", "", "", "scheme-mode"},
		{"prog.rkt", "", "", "scheme-mode"},
		{"init.el", "", "", "scheme-mode"},
		{"eval.lisp", "", "", "scheme-mode"},
		{"main.go", "/repo/main.go", "", "go-mode"},
		{"MAIN.GO", "", "", "go-mode"},
		{"a.c", "", "", "c-mode"},
		{"a.h", "", "", "c-mode"},
		{"a.cc", "", "", "cpp-mode"},
		{"a.cpp", "", "", "cpp-mode"},
		{"a.cxx", "", "", "cpp-mode"},
		{"a.hpp", "", "", "cpp-mode"},
		{"a.hh", "", "", "cpp-mode"},
		{"script.py", "", "", "python-mode"},
		{"stub.pyi", "", "", "python-mode"},
		{"lib.rs", `C:\Users\dev\lib.rs`, "", "rust-mode"},
		{"app.js", "", "", "js-mode"},
		{"app.mjs", "", "", "js-mode"},
		{"app.cjs", "", "", "js-mode"},
		{"app.jsx", "", "", "js-mode"},
		{"app.ts", "", "", "ts-mode"},
		{"app.tsx", "", "", "ts-mode"},
		{"run.sh", "", "", "sh-mode"},
		{"rc.bash", "", "", "sh-mode"},
		{"rc.zsh", "", "", "sh-mode"},
		{"Makefile", "/repo/Makefile", "", "makefile-mode"},
		{"GNUmakefile", "", "", "makefile-mode"},
		{"rules.mk", "", "", "makefile-mode"},
		{"pkg.json", "", "", "json-mode"},
		{"ci.yml", "", "", "yaml-mode"},
		{"ci.yaml", "", "", "yaml-mode"},
		{"Cargo.toml", "", "", "toml-mode"},
		{"app.ini", "", "", "ini-mode"},
		{"nginx.conf", "", "", "ini-mode"},
		{"setup.cfg", "", "", "ini-mode"},
		{"README.md", "", "", "markdown-mode"},
		{"doc.markdown", "", "", "markdown-mode"},
		{"notes.org", "", "", "org-mode"},

		// Shebangs
		{"tool", "/usr/local/bin/tool", "#!/usr/bin/env python3", "python-mode"},
		{"tool2", "", "#!/usr/bin/python", "python-mode"},
		{"deploy", "", "#!/bin/sh", "sh-mode"},
		{"deploy2", "", "#!/usr/bin/env -S bash", "sh-mode"},
		{"deploy3", "", "\xef\xbb\xbf#!/usr/bin/env zsh", "sh-mode"},

		// Fallback
		{"notes.txt", "/tmp/notes.txt", "hello world", "text-mode"},
		{"", "", "", "text-mode"},
	}

	for _, tc := range cases {
		got := DetectMode(tc.name, tc.path, tc.firstLine)
		if got != tc.want {
			t.Errorf("DetectMode(%q, %q, %q) = %q, want %q", tc.name, tc.path, tc.firstLine, got, tc.want)
		}
	}
}

func TestSyntaxHighlightGoMultiLine(t *testing.T) {
	src := strings.Join([]string{
		"package main",
		"/* block comment start",
		"   still inside comment",
		"   end */ func add(a int) string {",
		"	s := `raw multi",
		"line string`",
		"	return s // trailing",
		"}",
	}, "\n")
	buf := NewBuffer("main.go", src)
	st := DefaultStyleTable()
	h := NewSyntaxHighlighter("go-mode", st)

	for i := 0; i < buf.LineCount(); i++ {
		line := buf.Line(i)
		spans := h.HighlightLine(buf, i, line)
		assertValidSpans(t, "go-mode", line, spans)

		switch i {
		case 0:
			sp, ok := findSpanForSubstr(line, spans, "package")
			if !ok || sp.FG != st.Color("keyword") || sp.Attr&AttrBold == 0 {
				t.Errorf("line 0 'package' span = %+v, ok=%v", sp, ok)
			}
		case 2:
			if len(spans) != 1 || spans[0].Start != 0 || spans[0].End != len(line) || spans[0].FG != st.Color("comment") {
				t.Errorf("line 2 expected full-line block comment, got %+v", spans)
			}
		case 3:
			spC, okC := findSpanForSubstr(line, spans, "   end */")
			spK, okK := findSpanForSubstr(line, spans, "func")
			spF, okF := findSpanForSubstr(line, spans, "add")
			spT, okT := findSpanForSubstr(line, spans, "int")
			if !okC || spC.FG != st.Color("comment") {
				t.Errorf("line 3 comment end span = %+v, ok=%v", spC, okC)
			}
			if !okK || spK.FG != st.Color("keyword") {
				t.Errorf("line 3 func keyword span = %+v, ok=%v", spK, okK)
			}
			if !okF || spF.FG != st.Color("function") {
				t.Errorf("line 3 add function span = %+v, ok=%v", spF, okF)
			}
			if !okT || spT.FG != st.Color("type") {
				t.Errorf("line 3 int type span = %+v, ok=%v", spT, okT)
			}
		case 5:
			sp, ok := findSpanForSubstr(line, spans, "line string`")
			if !ok || sp.FG != st.Color("string") {
				t.Errorf("line 5 raw string continuation = %+v, ok=%v", sp, ok)
			}
		case 6:
			spR, okR := findSpanForSubstr(line, spans, "return")
			spC, okC := findSpanForSubstr(line, spans, "// trailing")
			if !okR || spR.FG != st.Color("keyword") || !okC || spC.FG != st.Color("comment") {
				t.Errorf("line 6 spans = %+v", spans)
			}
		}
	}
}

func TestSyntaxHighlightRustNestedComments(t *testing.T) {
	src := strings.Join([]string{
		"#[derive(Debug)]",
		"/* outer /* inner",
		"   still inner */ still outer",
		"   end outer */ fn greet<'a>(name: &'a str) -> usize {",
		`    println!("hi {}", name);`,
		"    let c = 'x';",
		"    0xff_u32 as usize",
		"}",
	}, "\n")
	buf := NewBuffer("lib.rs", src)
	st := DefaultStyleTable()
	h := NewSyntaxHighlighter("rust-mode", st)

	for i := 0; i < buf.LineCount(); i++ {
		line := buf.Line(i)
		spans := h.HighlightLine(buf, i, line)
		assertValidSpans(t, "rust-mode", line, spans)

		switch i {
		case 0:
			sp, ok := findSpanForSubstr(line, spans, "#[derive(Debug)]")
			if !ok || sp.FG != st.Color("preprocess") {
				t.Errorf("rust attribute span = %+v, ok=%v", sp, ok)
			}
		case 2:
			// Must remain entirely comment because outer /* is still open after inner */!
			if len(spans) != 1 || spans[0].Start != 0 || spans[0].End != len(line) || spans[0].FG != st.Color("comment") {
				t.Errorf("rust nested comment line 2 = %+v, want full-line comment", spans)
			}
		case 3:
			spC, okC := findSpanForSubstr(line, spans, "   end outer */")
			spFn, okFn := findSpanForSubstr(line, spans, "fn")
			spLt, okLt := findSpanForSubstr(line, spans, "'a")
			spTy, okTy := findSpanForSubstr(line, spans, "usize")
			if !okC || spC.FG != st.Color("comment") {
				t.Errorf("rust line 3 comment end = %+v, ok=%v", spC, okC)
			}
			if !okFn || spFn.FG != st.Color("keyword") {
				t.Errorf("rust line 3 fn = %+v, ok=%v", spFn, okFn)
			}
			if !okLt || spLt.FG != st.Color("variable") {
				t.Errorf("rust line 3 lifetime = %+v, ok=%v", spLt, okLt)
			}
			if !okTy || spTy.FG != st.Color("type") {
				t.Errorf("rust line 3 usize = %+v, ok=%v", spTy, okTy)
			}
		case 4:
			spM, okM := findSpanForSubstr(line, spans, "println!")
			if !okM || spM.FG != st.Color("preprocess") {
				t.Errorf("rust macro span = %+v, ok=%v", spM, okM)
			}
		case 5:
			spCh, okCh := findSpanForSubstr(line, spans, "'x'")
			if !okCh || spCh.FG != st.Color("string") {
				t.Errorf("rust char literal span = %+v, ok=%v", spCh, okCh)
			}
		case 6:
			spN, okN := findSpanForSubstr(line, spans, "0xff_u32")
			if !okN || spN.FG != st.Color("number") {
				t.Errorf("rust hex number span = %+v, ok=%v", spN, okN)
			}
		}
	}
}

func TestSyntaxHighlightPythonAndJSAndSchemeMultiLine(t *testing.T) {
	st := DefaultStyleTable()

	// Python triple-quoted strings + decorator
	pySrc := strings.Join([]string{
		"@dataclass",
		"def greet(name: str) -> int:",
		`    doc = f"""hello`,
		`    still docstring"""`,
		"    return 0b1010 # comment",
	}, "\n")
	pyBuf := NewBuffer("app.py", pySrc)
	pyH := NewSyntaxHighlighter("python-mode", st)
	for i := 0; i < pyBuf.LineCount(); i++ {
		line := pyBuf.Line(i)
		spans := pyH.HighlightLine(pyBuf, i, line)
		assertValidSpans(t, "python-mode", line, spans)
		if i == 0 {
			if sp, ok := findSpanForSubstr(line, spans, "@dataclass"); !ok || sp.FG != st.Color("preprocess") {
				t.Errorf("python decorator = %+v, ok=%v", sp, ok)
			}
		}
		if i == 3 {
			if sp, ok := findSpanForSubstr(line, spans, `still docstring"""`); !ok || sp.FG != st.Color("string") {
				t.Errorf("python multiline triple string = %+v, ok=%v", sp, ok)
			}
		}
		if i == 4 {
			if sp, ok := findSpanForSubstr(line, spans, "0b1010"); !ok || sp.FG != st.Color("number") {
				t.Errorf("python binary number = %+v, ok=%v", sp, ok)
			}
		}
	}

	// TS multi-line template string + escaped backtick + TS keyword/type
	tsSrc := strings.Join([]string{
		"interface User { readonly id: number }",
		"const msg = `line1 \\`escaped\\`",
		"still template`;",
		"/* block",
		"   comment */ const ok = true;",
	}, "\n")
	tsBuf := NewBuffer("app.ts", tsSrc)
	tsH := NewSyntaxHighlighter("ts-mode", st)
	for i := 0; i < tsBuf.LineCount(); i++ {
		line := tsBuf.Line(i)
		spans := tsH.HighlightLine(tsBuf, i, line)
		assertValidSpans(t, "ts-mode", line, spans)
		if i == 0 {
			if sp, ok := findSpanForSubstr(line, spans, "interface"); !ok || sp.FG != st.Color("keyword") {
				t.Errorf("ts interface = %+v, ok=%v", sp, ok)
			}
			if sp, ok := findSpanForSubstr(line, spans, "number"); !ok || sp.FG != st.Color("type") {
				t.Errorf("ts number type = %+v, ok=%v", sp, ok)
			}
		}
		if i == 2 {
			if sp, ok := findSpanForSubstr(line, spans, "still template`"); !ok || sp.FG != st.Color("string") {
				t.Errorf("ts multiline template = %+v, ok=%v", sp, ok)
			}
		}
		if i == 4 {
			if sp, ok := findSpanForSubstr(line, spans, "   comment */"); !ok || sp.FG != st.Color("comment") {
				t.Errorf("ts block comment end = %+v, ok=%v", sp, ok)
			}
			if sp, ok := findSpanForSubstr(line, spans, "const"); !ok || sp.FG != st.Color("keyword") {
				t.Errorf("ts const after comment = %+v, ok=%v", sp, ok)
			}
		}
	}

	// Scheme nested #| ... |# block comments + #:keyword + types + numbers
	scmSrc := strings.Join([]string{
		"#| outer #| inner",
		"   inner |# still outer",
		"   done |# (define (fib n) ; line comment",
		"  (ann 'sym Integer #:key #t #\\a #xff))",
	}, "\n")
	scmBuf := NewBuffer("fib.scm", scmSrc)
	scmH := NewSyntaxHighlighter("scheme-mode", st)
	for i := 0; i < scmBuf.LineCount(); i++ {
		line := scmBuf.Line(i)
		spans := scmH.HighlightLine(scmBuf, i, line)
		assertValidSpans(t, "scheme-mode", line, spans)
		if i == 1 {
			if len(spans) != 1 || spans[0].FG != st.Color("comment") {
				t.Errorf("scheme nested #| comment line 1 = %+v", spans)
			}
		}
		if i == 2 {
			if sp, ok := findSpanForSubstr(line, spans, "define"); !ok || sp.FG != st.Color("keyword") {
				t.Errorf("scheme define = %+v, ok=%v", sp, ok)
			}
			if sp, ok := findSpanForSubstr(line, spans, "; line comment"); !ok || sp.FG != st.Color("comment") {
				t.Errorf("scheme line comment = %+v, ok=%v", sp, ok)
			}
		}
		if i == 3 {
			if sp, ok := findSpanForSubstr(line, spans, "Integer"); !ok || sp.FG != st.Color("type") {
				t.Errorf("scheme Integer type = %+v, ok=%v", sp, ok)
			}
			if sp, ok := findSpanForSubstr(line, spans, "#:key"); !ok || sp.FG != st.Color("variable") {
				t.Errorf("scheme #:key = %+v, ok=%v", sp, ok)
			}
			if sp, ok := findSpanForSubstr(line, spans, "#xff"); !ok || sp.FG != st.Color("number") {
				t.Errorf("scheme #xff = %+v, ok=%v", sp, ok)
			}
		}
	}
}

func TestSyntaxHighlightMarkdownAndOrg(t *testing.T) {
	st := DefaultStyleTable()

	mdSrc := strings.Join([]string{
		"# Heading 1",
		"## Heading 2",
		"### Heading 3",
		"- item with `code`, **bold**, and [link](https://example.com)",
		"```go",
		"fmt.Println(1)",
		"```",
		"> quote",
	}, "\n")
	mdBuf := NewBuffer("README.md", mdSrc)
	mdH := NewSyntaxHighlighter("markdown-mode", st)
	for i := 0; i < mdBuf.LineCount(); i++ {
		line := mdBuf.Line(i)
		spans := mdH.HighlightLine(mdBuf, i, line)
		assertValidSpans(t, "markdown-mode", line, spans)
		switch i {
		case 0:
			if len(spans) != 1 || spans[0].FG != st.Color("heading1") || spans[0].Attr&AttrBold == 0 {
				t.Errorf("md h1 = %+v", spans)
			}
		case 1:
			if len(spans) != 1 || spans[0].FG != st.Color("heading2") {
				t.Errorf("md h2 = %+v", spans)
			}
		case 2:
			if len(spans) != 1 || spans[0].FG != st.Color("heading3") {
				t.Errorf("md h3 = %+v", spans)
			}
		case 3:
			if sp, ok := findSpanForSubstr(line, spans, "`code`"); !ok || sp.FG != st.Color("string") {
				t.Errorf("md inline code = %+v, ok=%v", sp, ok)
			}
			if sp, ok := findSpanForSubstr(line, spans, "**bold**"); !ok || sp.Attr&AttrBold == 0 {
				t.Errorf("md bold = %+v, ok=%v", sp, ok)
			}
			if sp, ok := findSpanForSubstr(line, spans, "[link](https://example.com)"); !ok || sp.FG != st.Color("type") {
				t.Errorf("md link = %+v, ok=%v", sp, ok)
			}
		case 5:
			if len(spans) != 1 || spans[0].FG != st.Color("string") {
				t.Errorf("md fenced code body = %+v", spans)
			}
		}
	}

	orgSrc := strings.Join([]string{
		"#+TITLE: Roadmap",
		"# comment line",
		"* TODO Top Task",
		"** DONE Sub Task",
		"*** Level 3 Heading",
		"See [[https://orgmode.org][Org]] and =code= or ~verb~",
		"#+BEGIN_SRC scheme",
		"(+ 1 2)",
		"#+END_SRC",
	}, "\n")
	orgBuf := NewBuffer("notes.org", orgSrc)
	orgH := NewSyntaxHighlighter("org-mode", st)
	for i := 0; i < orgBuf.LineCount(); i++ {
		line := orgBuf.Line(i)
		spans := orgH.HighlightLine(orgBuf, i, line)
		assertValidSpans(t, "org-mode", line, spans)
		switch i {
		case 0:
			if len(spans) != 1 || spans[0].FG != st.Color("preprocess") {
				t.Errorf("org directive = %+v", spans)
			}
		case 1:
			if len(spans) != 1 || spans[0].FG != st.Color("comment") {
				t.Errorf("org comment = %+v", spans)
			}
		case 2:
			spTodo, ok := findSpanForSubstr(line, spans, "TODO")
			if !ok || spTodo.FG != st.Color("error") || spTodo.Attr&AttrBold == 0 {
				t.Errorf("org TODO badge = %+v, ok=%v", spTodo, ok)
			}
			spTitle, ok2 := findSpanForSubstr(line, spans, "Top Task")
			if !ok2 || spTitle.FG != st.Color("heading1") {
				t.Errorf("org h1 text = %+v, ok=%v", spTitle, ok2)
			}
		case 3:
			spDone, ok := findSpanForSubstr(line, spans, "DONE")
			if !ok || spDone.FG != st.Color("ok") || spDone.Attr&AttrBold == 0 {
				t.Errorf("org DONE badge = %+v, ok=%v", spDone, ok)
			}
			spSub, ok2 := findSpanForSubstr(line, spans, "Sub Task")
			if !ok2 || spSub.FG != st.Color("heading2") {
				t.Errorf("org h2 text = %+v, ok=%v", spSub, ok2)
			}
		case 4:
			if len(spans) != 1 || spans[0].FG != st.Color("heading3") {
				t.Errorf("org h3 = %+v", spans)
			}
		case 5:
			if sp, ok := findSpanForSubstr(line, spans, "[[https://orgmode.org][Org]]"); !ok || sp.FG != st.Color("type") {
				t.Errorf("org link = %+v, ok=%v", sp, ok)
			}
			if sp, ok := findSpanForSubstr(line, spans, "=code="); !ok || sp.FG != st.Color("string") {
				t.Errorf("org =code= = %+v, ok=%v", sp, ok)
			}
			if sp, ok := findSpanForSubstr(line, spans, "~verb~"); !ok || sp.FG != st.Color("string") {
				t.Errorf("org ~verb~ = %+v, ok=%v", sp, ok)
			}
		case 7:
			if len(spans) != 1 || spans[0].FG != st.Color("string") {
				t.Errorf("org BEGIN_SRC body = %+v", spans)
			}
		}
	}
}

func TestSyntaxHighlightAllOtherModes(t *testing.T) {
	st := DefaultStyleTable()

	// C / C++
	cLine := `#include <stdio.h>`
	cSpans := NewSyntaxHighlighter("c-mode", st).HighlightLine(nil, 0, cLine)
	assertValidSpans(t, "c-mode", cLine, cSpans)
	if sp, ok := findSpanForSubstr(cLine, cSpans, "#include"); !ok || sp.FG != st.Color("preprocess") {
		t.Errorf("c #include = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(cLine, cSpans, "<stdio.h>"); !ok || sp.FG != st.Color("string") {
		t.Errorf("c header = %+v, ok=%v", sp, ok)
	}
	cppLine := `constexpr vector<int> v = nullptr;`
	cppSpans := NewSyntaxHighlighter("cpp-mode", st).HighlightLine(nil, 0, cppLine)
	assertValidSpans(t, "cpp-mode", cppLine, cppSpans)
	if sp, ok := findSpanForSubstr(cppLine, cppSpans, "constexpr"); !ok || sp.FG != st.Color("keyword") {
		t.Errorf("cpp constexpr = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(cppLine, cppSpans, "vector"); !ok || sp.FG != st.Color("type") {
		t.Errorf("cpp vector = %+v, ok=%v", sp, ok)
	}

	// Shell
	shLine := `export FOO="bar" && echo ${FOO} # done`
	shSpans := NewSyntaxHighlighter("sh-mode", st).HighlightLine(nil, 0, shLine)
	assertValidSpans(t, "sh-mode", shLine, shSpans)
	if sp, ok := findSpanForSubstr(shLine, shSpans, "export"); !ok || sp.FG != st.Color("keyword") {
		t.Errorf("sh export = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(shLine, shSpans, "${FOO}"); !ok || sp.FG != st.Color("variable") {
		t.Errorf("sh var = %+v, ok=%v", sp, ok)
	}

	// Makefile
	mkH := NewSyntaxHighlighter("makefile-mode", st)
	mkTarget := `build: $(SRCS) # build target`
	mkSpans := mkH.HighlightLine(nil, 0, mkTarget)
	assertValidSpans(t, "makefile-mode", mkTarget, mkSpans)
	if sp, ok := findSpanForSubstr(mkTarget, mkSpans, "build"); !ok || sp.FG != st.Color("function") || sp.Attr&AttrBold == 0 {
		t.Errorf("makefile target = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(mkTarget, mkSpans, "$(SRCS)"); !ok || sp.FG != st.Color("variable") {
		t.Errorf("makefile var = %+v, ok=%v", sp, ok)
	}

	// JSON, YAML, TOML, INI
	jsonLine := `{"count": 42, "ok": true, "name": "hi"}`
	jsonSpans := NewSyntaxHighlighter("json-mode", st).HighlightLine(nil, 0, jsonLine)
	assertValidSpans(t, "json-mode", jsonLine, jsonSpans)
	if sp, ok := findSpanForSubstr(jsonLine, jsonSpans, `"count"`); !ok || sp.FG != st.Color("variable") {
		t.Errorf("json key = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(jsonLine, jsonSpans, `"hi"`); !ok || sp.FG != st.Color("string") {
		t.Errorf("json string = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(jsonLine, jsonSpans, "42"); !ok || sp.FG != st.Color("number") {
		t.Errorf("json number = %+v, ok=%v", sp, ok)
	}

	yamlLine := `  enabled: true # flag`
	yamlSpans := NewSyntaxHighlighter("yaml-mode", st).HighlightLine(nil, 0, yamlLine)
	assertValidSpans(t, "yaml-mode", yamlLine, yamlSpans)
	if sp, ok := findSpanForSubstr(yamlLine, yamlSpans, "enabled"); !ok || sp.FG != st.Color("variable") {
		t.Errorf("yaml key = %+v, ok=%v", sp, ok)
	}

	tomlH := NewSyntaxHighlighter("toml-mode", st)
	tomlSec := `[package]`
	tomlSpans := tomlH.HighlightLine(nil, 0, tomlSec)
	assertValidSpans(t, "toml-mode", tomlSec, tomlSpans)
	if len(tomlSpans) != 1 || tomlSpans[0].FG != st.Color("heading2") {
		t.Errorf("toml section = %+v", tomlSpans)
	}

	iniH := NewSyntaxHighlighter("ini-mode", st)
	iniLine := `port = 8080 ; listen`
	iniSpans := iniH.HighlightLine(nil, 0, iniLine)
	assertValidSpans(t, "ini-mode", iniLine, iniSpans)
	if sp, ok := findSpanForSubstr(iniLine, iniSpans, "port"); !ok || sp.FG != st.Color("variable") {
		t.Errorf("ini key = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(iniLine, iniSpans, "8080"); !ok || sp.FG != st.Color("number") {
		t.Errorf("ini number = %+v, ok=%v", sp, ok)
	}

	// Compilation mode
	compH := NewSyntaxHighlighter("compilation-mode", st)
	compErr := `editor/lang.go:42:10: error: undefined symbol`
	compSpans := compH.HighlightLine(nil, 0, compErr)
	assertValidSpans(t, "compilation-mode", compErr, compSpans)
	if sp, ok := findSpanForSubstr(compErr, compSpans, "editor/lang.go"); !ok || sp.FG != st.Color("variable") {
		t.Errorf("compilation file = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(compErr, compSpans, "42:10"); !ok || sp.FG != st.Color("string") {
		t.Errorf("compilation line:col = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(compErr, compSpans, "error"); !ok || sp.FG != st.Color("error") || sp.Attr&AttrBold == 0 {
		t.Errorf("compilation error = %+v, ok=%v", sp, ok)
	}
	compWarn := `foo.go:10: warning: unused`
	compWarnSpans := compH.HighlightLine(nil, 1, compWarn)
	if sp, ok := findSpanForSubstr(compWarn, compWarnSpans, "warning"); !ok || sp.FG != st.Color("warning") {
		t.Errorf("compilation warning = %+v, ok=%v", sp, ok)
	}
	compOK := `ok  calculator/editor  PASS`
	compOKSpans := compH.HighlightLine(nil, 2, compOK)
	if sp, ok := findSpanForSubstr(compOK, compOKSpans, "PASS"); !ok || sp.FG != st.Color("ok") {
		t.Errorf("compilation PASS = %+v, ok=%v", sp, ok)
	}

	// Diff mode
	diffH := NewSyntaxHighlighter("diff-mode", st)
	for _, tc := range []struct {
		line     string
		wantRole string
		wantBold bool
	}{
		{"diff --git a/x b/x", "default", true},
		{"+++ b/x", "diff-add", true},
		{"--- a/x", "diff-del", true},
		{"@@ -1,3 +1,4 @@ func foo()", "diff-hunk", true},
		{"+added line", "diff-add", false},
		{"-removed line", "diff-del", false},
	} {
		spans := diffH.HighlightLine(nil, 0, tc.line)
		assertValidSpans(t, "diff-mode", tc.line, spans)
		if len(spans) == 0 || spans[0].FG != st.Color(tc.wantRole) {
			t.Errorf("diff line %q spans = %+v, want role %q", tc.line, spans, tc.wantRole)
		}
		if tc.wantBold && spans[0].Attr&AttrBold == 0 {
			t.Errorf("diff line %q expected AttrBold, got %+v", tc.line, spans[0])
		}
	}

	// Dired mode
	diredH := NewSyntaxHighlighter("dired-mode", st)
	diredDir := `  drwxr-xr-x 2 user group 4096 Dec 21 14:00 editor/`
	diredSpans := diredH.HighlightLine(nil, 0, diredDir)
	assertValidSpans(t, "dired-mode", diredDir, diredSpans)
	if sp, ok := findSpanForSubstr(diredDir, diredSpans, "editor/"); !ok || sp.FG != st.Color("dir") || sp.Attr&AttrBold == 0 {
		t.Errorf("dired dir = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(diredDir, diredSpans, "4096"); !ok || sp.FG != st.Color("number") {
		t.Errorf("dired size = %+v, ok=%v", sp, ok)
	}
	diredDel := `D -rw-r--r-- 1 user group 100 Dec 21 14:00 old.txt`
	diredDelSpans := diredH.HighlightLine(nil, 1, diredDel)
	assertValidSpans(t, "dired-mode", diredDel, diredDelSpans)
	if len(diredDelSpans) == 0 || diredDelSpans[0].FG != st.Color("error") {
		t.Errorf("dired delete mark = %+v", diredDelSpans)
	}
	diredMark := `* -rw-r--r-- 1 user group 100 Dec 21 14:00 keep.txt`
	diredMarkSpans := diredH.HighlightLine(nil, 2, diredMark)
	assertValidSpans(t, "dired-mode", diredMark, diredMarkSpans)
	if len(diredMarkSpans) == 0 || diredMarkSpans[0].FG != st.Color("string") {
		t.Errorf("dired '*' mark = %+v", diredMarkSpans)
	}
	diredCompact := `  drwxr-xr-x 4096 2026-12-21 14:00 my subdir/`
	diredCompactSpans := diredH.HighlightLine(nil, 3, diredCompact)
	assertValidSpans(t, "dired-mode", diredCompact, diredCompactSpans)
	if sp, ok := findSpanForSubstr(diredCompact, diredCompactSpans, "my subdir/"); !ok || sp.FG != st.Color("dir") || sp.Attr&AttrBold == 0 {
		t.Errorf("dired compact dir with spaces = %+v, ok=%v", sp, ok)
	}
	diredHeader := `  /tmp/project: (sort: name)`
	diredHdrSpans := diredH.HighlightLine(nil, 4, diredHeader)
	assertValidSpans(t, "dired-mode", diredHeader, diredHdrSpans)
	if sp, ok := findSpanForSubstr(diredHeader, diredHdrSpans, "/tmp/project:"); !ok || sp.FG != st.Color("dir") || sp.Attr&AttrBold == 0 {
		t.Errorf("dired header = %+v, ok=%v", sp, ok)
	}
	diredSymlinkDir := `  Lrwxrwxrwx 12 2026-12-21 14:00 linkdir/`
	diredSymSpans := diredH.HighlightLine(nil, 5, diredSymlinkDir)
	assertValidSpans(t, "dired-mode", diredSymlinkDir, diredSymSpans)
	if sp, ok := findSpanForSubstr(diredSymlinkDir, diredSymSpans, "Lrwxrwxrwx"); !ok || sp.FG != st.Color("comment") {
		t.Errorf("dired Lrwxrwxrwx perms = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(diredSymlinkDir, diredSymSpans, "12"); !ok || sp.FG != st.Color("number") {
		t.Errorf("dired symlink size = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(diredSymlinkDir, diredSymSpans, "linkdir/"); !ok || sp.FG != st.Color("dir") || sp.Attr&AttrBold == 0 {
		t.Errorf("dired symlink dir = %+v, ok=%v", sp, ok)
	}

	// Eshell mode
	eshellH := NewSyntaxHighlighter("eshell-mode", st)
	eshellLine := `~/calculator $ go test ./... | sh --verbose $HOME "ok"`
	eshellSpans := eshellH.HighlightLine(nil, 0, eshellLine)
	assertValidSpans(t, "eshell-mode", eshellLine, eshellSpans)
	if sp, ok := findSpanForSubstr(eshellLine, eshellSpans, "~/calculator "); !ok || sp.FG != st.Color("prompt") || sp.Attr&AttrBold == 0 {
		t.Errorf("eshell prompt = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(eshellLine, eshellSpans, "$ "); !ok || sp.FG != st.Color("heading1") || sp.Attr&AttrBold == 0 {
		t.Errorf("eshell $ = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(eshellLine, eshellSpans, "|"); !ok || sp.FG != st.Color("operator") {
		t.Errorf("eshell pipe = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(eshellLine, eshellSpans, "sh"); !ok || sp.FG != st.Color("ok") {
		t.Errorf("eshell valid cmd sh = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(eshellLine, eshellSpans, "--verbose"); !ok || sp.FG != st.Color("preprocess") {
		t.Errorf("eshell flag = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(eshellLine, eshellSpans, "$HOME"); !ok || sp.FG != st.Color("variable") {
		t.Errorf("eshell var = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(eshellLine, eshellSpans, `"ok"`); !ok || sp.FG != st.Color("string") {
		t.Errorf("eshell string = %+v, ok=%v", sp, ok)
	}
	eshellBad := `~/calculator $ definitely_unknown_eshell_cmd arg`
	eshellBadSpans := eshellH.HighlightLine(nil, 0, eshellBad)
	assertValidSpans(t, "eshell-mode bad cmd", eshellBad, eshellBadSpans)
	if sp, ok := findSpanForSubstr(eshellBad, eshellBadSpans, "definitely_unknown_eshell_cmd"); !ok || sp.FG != st.Color("error") {
		t.Errorf("eshell unknown cmd = %+v, ok=%v", sp, ok)
	}
	eshellScheme := `~/calculator $ (define x 42)`
	eshellSchemeSpans := eshellH.HighlightLine(nil, 0, eshellScheme)
	assertValidSpans(t, "eshell-mode inline scheme", eshellScheme, eshellSchemeSpans)
	if sp, ok := findSpanForSubstr(eshellScheme, eshellSchemeSpans, "define"); !ok || sp.FG != st.Color("keyword") {
		t.Errorf("eshell inline scheme keyword = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(eshellScheme, eshellSchemeSpans, "42"); !ok || sp.FG != st.Color("number") {
		t.Errorf("eshell inline scheme number = %+v, ok=%v", sp, ok)
	}

	// Bufed mode
	bufedH := NewSyntaxHighlighter("bufed-mode", st)
	bufedHdr := ` CRM Buffer          Size  Mode`
	bufedHdrSpans := bufedH.HighlightLine(nil, 0, bufedHdr)
	assertValidSpans(t, "bufed-mode", bufedHdr, bufedHdrSpans)
	if len(bufedHdrSpans) != 1 || bufedHdrSpans[0].Attr&AttrBold == 0 {
		t.Errorf("bufed header = %+v", bufedHdrSpans)
	}
	bufedRow := `.*%  main.go         1234  go-mode`
	bufedRowSpans := bufedH.HighlightLine(nil, 1, bufedRow)
	assertValidSpans(t, "bufed-mode", bufedRow, bufedRowSpans)
	if sp, ok := findSpanForSubstr(bufedRow, bufedRowSpans, "*"); !ok || sp.FG != st.Color("string") {
		t.Errorf("bufed '*' modified = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(bufedRow, bufedRowSpans, "%"); !ok || sp.FG != st.Color("warning") {
		t.Errorf("bufed '%%' read-only = %+v, ok=%v", sp, ok)
	}

	// Text mode
	if spans := NewSyntaxHighlighter("text-mode", st).HighlightLine(nil, 0, "plain text"); spans != nil {
		t.Errorf("text-mode expected nil spans, got %+v", spans)
	}
}

func TestSyntaxHighlightInvalidateAndLiveStyles(t *testing.T) {
	buf := NewBuffer("t.go", "package p\nvar x = 1\nvar y = 2\nvar z = 3\n")
	st := DefaultStyleTable()
	h := NewSyntaxHighlighter("go-mode", st)

	// Populate cache through line 3.
	spans3 := h.HighlightLine(buf, 3, buf.Line(3))
	if sp, ok := findSpanForSubstr(buf.Line(3), spans3, "var"); !ok || sp.FG != st.Color("keyword") {
		t.Fatalf("before edit line 3 var = %+v, ok=%v", sp, ok)
	}

	// Insert unclosed block comment on line 1 and invalidate from line 1.
	line1Start := buf.LineStartOffset(1)
	buf.Insert(line1Start, "/* ")
	h.InvalidateFrom(1)

	spans3After := h.HighlightLine(buf, 3, buf.Line(3))
	if len(spans3After) != 1 || spans3After[0].FG != st.Color("comment") {
		t.Fatalf("after opening /* on line 1, expected line 3 to be comment, got %+v", spans3After)
	}

	// Close block comment on line 1 and invalidate from line 1.
	buf.Insert(line1Start+3, "*/ ")
	h.InvalidateFrom(1)

	spans3Restored := h.HighlightLine(buf, 3, buf.Line(3))
	if sp, ok := findSpanForSubstr(buf.Line(3), spans3Restored, "var"); !ok || sp.FG != st.Color("keyword") {
		t.Fatalf("after closing */ on line 1, expected line 3 var keyword, got %+v", spans3Restored)
	}

	// Live StyleTable update reflects immediately on next HighlightLine.
	if err := st.SetColor("keyword", "#112233"); err != nil {
		t.Fatalf("SetColor failed: %v", err)
	}
	spans3Live := h.HighlightLine(buf, 3, buf.Line(3))
	if sp, ok := findSpanForSubstr(buf.Line(3), spans3Live, "var"); !ok || sp.FG != RGB(0x11, 0x22, 0x33) {
		t.Fatalf("after live SetColor, line 3 var = %+v, ok=%v", sp, ok)
	}

	// SetMode switches mode and clears state.
	h.SetMode("python-mode")
	if h.Mode() != "python-mode" {
		t.Errorf("Mode() = %q, want python-mode", h.Mode())
	}
	if len(h.endStates) != 0 {
		t.Errorf("SetMode should clear cached endStates")
	}
}

func TestSyntaxHighlightHugeBufferBoundedJump(t *testing.T) {
	const totalLines = 100000
	var sb strings.Builder
	sb.Grow(totalLines * 14)
	for i := 0; i < totalLines; i++ {
		if i == 99990 {
			sb.WriteString("/* start block\n")
		} else if i == 99996 {
			sb.WriteString("end block */\n")
		} else {
			sb.WriteString("var x = 123\n")
		}
	}
	buf := NewBuffer("huge.go", sb.String())
	st := DefaultStyleTable()
	h := NewSyntaxHighlighter("go-mode", st)

	start := time.Now()
	spans := h.HighlightLine(buf, 99994, buf.Line(99994))
	elapsed := time.Since(start)
	assertValidSpans(t, "go-mode", buf.Line(99994), spans)

	if len(spans) != 1 || spans[0].FG != st.Color("comment") {
		t.Errorf("line 99994 inside block comment expected comment span, got %+v", spans)
	}
	if len(h.endStates) > langJumpLookback+10 {
		t.Errorf("bounded jump cache grew too large: len(endStates)=%d", len(h.endStates))
	}
	if elapsed > 2*time.Second {
		t.Errorf("bounded jump took too long: %v", elapsed)
	}

	// Line after block comment closes should return to normal Go highlighting.
	spansAfter := h.HighlightLine(buf, 99997, buf.Line(99997))
	if sp, ok := findSpanForSubstr(buf.Line(99997), spansAfter, "var"); !ok || sp.FG != st.Color("keyword") {
		t.Errorf("line 99997 after comment end expected keyword, got %+v", spansAfter)
	}

	// InvalidateFrom at or before windowBase must reset windowBase so lookback re-anchors cleanly.
	prevBase := h.windowBase
	if prevBase == 0 {
		t.Fatalf("expected non-zero windowBase after huge jump")
	}
	// Insert an open block comment before prevBase and invalidate from before prevBase.
	editLine := prevBase - 10
	buf.Insert(buf.LineStartOffset(editLine), "/* ")
	h.InvalidateFrom(editLine)
	if h.windowBase != 0 || len(h.endStates) != 0 {
		t.Fatalf("InvalidateFrom(%d <= %d) expected windowBase=0 and empty endStates, got base=%d len=%d", editLine, prevBase, h.windowBase, len(h.endStates))
	}
	spansReanchored := h.HighlightLine(buf, prevBase, buf.Line(prevBase))
	assertValidSpans(t, "go-mode", buf.Line(prevBase), spansReanchored)
	if len(spansReanchored) != 1 || spansReanchored[0].FG != st.Color("comment") {
		t.Errorf("line %d after InvalidateFrom before windowBase expected comment span, got %+v", prevBase, spansReanchored)
	}

	// Jumping back to line 5 works cleanly.
	spansBack := h.HighlightLine(buf, 5, buf.Line(5))
	if sp, ok := findSpanForSubstr(buf.Line(5), spansBack, "var"); !ok || sp.FG != st.Color("keyword") {
		t.Errorf("line 5 after jumping back expected keyword, got %+v", spansBack)
	}
}

func TestMatchingParen(t *testing.T) {
	// Nil and empty buffers.
	if o, c, ok := FindMatchingParen(nil, 0, 0); ok || o != -1 || c != -1 {
		t.Errorf("nil buffer = (%d, %d, %v), want (-1, -1, false)", o, c, ok)
	}
	empty := NewBuffer("empty", "")
	if o, c, ok := FindMatchingParen(empty, 0, 0); ok || o != -1 || c != -1 {
		t.Errorf("empty buffer = (%d, %d, %v), want (-1, -1, false)", o, c, ok)
	}

	// Basic nested (), [], {}.
	buf := NewBuffer("nested", "([{(hello)}])")
	cases := []struct {
		name      string
		point     int
		wantOpen  int
		wantClose int
		wantOK    bool
	}{
		{"on outer (", 0, 0, 12, true},
		{"on [", 1, 1, 11, true},
		{"on {", 2, 2, 10, true},
		{"on inner (", 3, 3, 9, true},
		{"right after inner (", 4, 3, 9, true},
		{"middle of word", 6, -1, -1, false},
		{"on inner )", 9, 3, 9, true},
		{"on }", 10, 2, 10, true},
		{"on ]", 11, 1, 11, true},
		{"on outer )", 12, 0, 12, true},
		{"after outer ) at EOF", 13, 0, 12, true},
	}
	for _, tc := range cases {
		o, c, ok := FindMatchingParen(buf, tc.point, 0)
		if o != tc.wantOpen || c != tc.wantClose || ok != tc.wantOK {
			t.Errorf("%s (point=%d): got (%d, %d, %v), want (%d, %d, %v)",
				tc.name, tc.point, o, c, ok, tc.wantOpen, tc.wantClose, tc.wantOK)
		}
	}

	// Skipping brackets inside strings, including escaped quotes and backslashes.
	strBuf := NewBuffer("strings", `(display "a ) b \") c \\" (+ 1 2))`)
	lastIdx := len(strBuf.Text()) - 1
	if o, c, ok := FindMatchingParen(strBuf, 0, 0); !ok || o != 0 || c != lastIdx {
		t.Errorf("forward over string with escapes = (%d, %d, %v), want (0, %d, true)", o, c, ok, lastIdx)
	}
	if o, c, ok := FindMatchingParen(strBuf, lastIdx, 0); !ok || o != 0 || c != lastIdx {
		t.Errorf("backward over string with escapes = (%d, %d, %v), want (0, %d, true)", o, c, ok, lastIdx)
	}
	if o, c, ok := FindMatchingParen(strBuf, lastIdx+1, 0); !ok || o != 0 || c != lastIdx {
		t.Errorf("backward from EOF over string = (%d, %d, %v), want (0, %d, true)", o, c, ok, lastIdx)
	}

	// Unmatched and cross-mismatched delimiters.
	unmatchedOpen := NewBuffer("u1", "(abc")
	if o, c, ok := FindMatchingParen(unmatchedOpen, 0, 0); ok || o != 0 || c != -1 {
		t.Errorf("unmatched open = (%d, %d, %v), want (0, -1, false)", o, c, ok)
	}
	unmatchedClose := NewBuffer("u2", "abc]")
	if o, c, ok := FindMatchingParen(unmatchedClose, 3, 0); ok || o != 3 || c != -1 {
		t.Errorf("unmatched close = (%d, %d, %v), want (3, -1, false)", o, c, ok)
	}
	crossed := NewBuffer("u3", "([)]")
	if o, c, ok := FindMatchingParen(crossed, 0, 0); ok || o != 0 || c != -1 {
		t.Errorf("cross-mismatched forward = (%d, %d, %v), want (0, -1, false)", o, c, ok)
	}
	if o, c, ok := FindMatchingParen(crossed, 3, 0); ok || o != 3 || c != -1 {
		t.Errorf("cross-mismatched backward = (%d, %d, %v), want (3, -1, false)", o, c, ok)
	}

	// UTF-8 multi-byte content.
	utf8Buf := NewBuffer("utf8", "(你好)")
	closeUTF8 := len("(你好")
	if o, c, ok := FindMatchingParen(utf8Buf, 0, 0); !ok || o != 0 || c != closeUTF8 {
		t.Errorf("utf8 forward = (%d, %d, %v), want (0, %d, true)", o, c, ok, closeUTF8)
	}
	if o, c, ok := FindMatchingParen(utf8Buf, closeUTF8+1, 0); !ok || o != 0 || c != closeUTF8 {
		t.Errorf("utf8 backward = (%d, %d, %v), want (0, %d, true)", o, c, ok, closeUTF8)
	}

	// Bounded maxScanBytes (forward and backward).
	farBuf := NewBuffer("far", "("+strings.Repeat("a", 500)+")")
	if o, c, ok := FindMatchingParen(farBuf, 0, 100); ok || o != 0 || c != -1 {
		t.Errorf("bounded forward exceed = (%d, %d, %v), want (0, -1, false)", o, c, ok)
	}
	if o, c, ok := FindMatchingParen(farBuf, 501, 100); ok || o != 501 || c != -1 {
		t.Errorf("bounded backward exceed = (%d, %d, %v), want (501, -1, false)", o, c, ok)
	}
	if o, c, ok := FindMatchingParen(farBuf, 0, 600); !ok || o != 0 || c != 501 {
		t.Errorf("bounded forward within limit = (%d, %d, %v), want (0, 501, true)", o, c, ok)
	}
	if o, c, ok := FindMatchingParen(farBuf, 501, 600); !ok || o != 0 || c != 501 {
		t.Errorf("bounded backward within limit = (%d, %d, %v), want (0, 501, true)", o, c, ok)
	}
}

func TestEshellSyntaxEnhanced(t *testing.T) {
	st := DefaultStyleTable()
	h := NewSyntaxHighlighter("eshell-mode", st)

	// Prompt containing parenthesized branch badge + embedded $VAR in path arg.
	line := `~/Projects/calc (main) $ echo pre/$HOME/post`
	spans := h.HighlightLine(nil, 0, line)
	assertValidSpans(t, "eshell-mode branch prompt", line, spans)
	if sp, ok := findSpanForSubstr(line, spans, "~/Projects/calc"); !ok || sp.FG != st.Color("prompt") || sp.Attr&AttrBold == 0 {
		t.Errorf("branch prompt path = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(line, spans, "(main)"); !ok || sp.FG != st.Color("heading2") || sp.Attr&AttrBold == 0 {
		t.Errorf("branch badge = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(line, spans, "$HOME"); !ok || sp.FG != st.Color("variable") {
		t.Errorf("embedded $HOME = %+v, ok=%v", sp, ok)
	}
	if sp, ok := findSpanForSubstr(line, spans, "pre/"); !ok || sp.FG != st.Color("dir") {
		t.Errorf("path prefix = %+v, ok=%v", sp, ok)
	}

	// Output heuristics: PASS and [interrupted].
	passLine := "PASS"
	passSpans := h.HighlightLine(nil, 1, passLine)
	if len(passSpans) != 1 || passSpans[0].FG != st.Color("ok") {
		t.Errorf("PASS line spans = %+v", passSpans)
	}
	intrLine := "[interrupted]"
	intrSpans := h.HighlightLine(nil, 2, intrLine)
	if len(intrSpans) != 1 || intrSpans[0].FG != st.Color("warning") {
		t.Errorf("interrupted line spans = %+v", intrSpans)
	}
}
