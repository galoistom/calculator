package editor

import (
	"strings"
	"testing"
)

func TestSearchForwardBackwardAndWrapLiteral(t *testing.T) {
	buf := NewBuffer("t", "alpha beta Alpha BETA alpha")

	// Exact case forward.
	m, ok, err := SearchForward(buf, "Alpha", 0, SearchOptions{})
	if err != nil || !ok || m.Start != 11 || m.End != 16 || m.Line != 0 || m.Col != 11 {
		t.Fatalf("exact forward: m=%+v ok=%v err=%v", m, ok, err)
	}

	// Case-folded forward.
	m, ok, err = SearchForward(buf, "ALPHA", 0, SearchOptions{CaseFold: true})
	if err != nil || !ok || m.Start != 0 || m.End != 5 {
		t.Fatalf("casefold forward 1: m=%+v ok=%v err=%v", m, ok, err)
	}
	m, ok, err = SearchForward(buf, "ALPHA", m.End, SearchOptions{CaseFold: true})
	if err != nil || !ok || m.Start != 11 || m.End != 16 {
		t.Fatalf("casefold forward 2: m=%+v ok=%v err=%v", m, ok, err)
	}

	// Forward wrap from near EOF.
	m, ok, wrapped, err := SearchForwardWrap(buf, "beta", 20, SearchOptions{})
	if err != nil || !ok || !wrapped || m.Start != 6 || m.End != 10 {
		t.Fatalf("forward wrap: m=%+v ok=%v wrapped=%v err=%v", m, ok, wrapped, err)
	}

	// Backward search finds last match ending <= fromOffset.
	m, ok, err = SearchBackward(buf, "alpha", buf.Len(), SearchOptions{CaseFold: true})
	if err != nil || !ok || m.Start != 22 || m.End != 27 {
		t.Fatalf("backward 1: m=%+v ok=%v err=%v", m, ok, err)
	}
	m, ok, err = SearchBackward(buf, "alpha", m.Start, SearchOptions{CaseFold: true})
	if err != nil || !ok || m.Start != 11 || m.End != 16 {
		t.Fatalf("backward 2: m=%+v ok=%v err=%v", m, ok, err)
	}
	m, ok, err = SearchBackward(buf, "alpha", m.Start, SearchOptions{CaseFold: true})
	if err != nil || !ok || m.Start != 0 || m.End != 5 {
		t.Fatalf("backward 3: m=%+v ok=%v err=%v", m, ok, err)
	}
	_, ok, err = SearchBackward(buf, "alpha", m.Start, SearchOptions{CaseFold: true})
	if err != nil || ok {
		t.Fatalf("backward 4 should fail: ok=%v err=%v", ok, err)
	}

	// Backward wrap from offset 3 wraps to last "alpha" at [22, 27).
	m, ok, wrapped, err = SearchBackwardWrap(buf, "alpha", 3, SearchOptions{})
	if err != nil || !ok || !wrapped || m.Start != 22 || m.End != 27 {
		t.Fatalf("backward wrap: m=%+v ok=%v wrapped=%v err=%v", m, ok, wrapped, err)
	}
}

func TestSearchWholeWordAndUnicodeCaseFold(t *testing.T) {
	buf := NewBuffer("t", "foobar foo_bar (foo) foo1 bar_foo ÜBER über Ωmega ωmega")

	// WholeWord should only match "(foo)".
	matches, err := FindMatchesInLines(buf, "foo", 0, 1, SearchOptions{WholeWord: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 || buf.ReadAt(matches[0].Start, matches[0].End-matches[0].Start) != "foo" || matches[0].Start != 16 {
		t.Fatalf("whole-word matches = %+v", matches)
	}

	// Backward whole-word search from right after "foobar" skips "foo" inside "foobar".
	_, ok, err := SearchBackward(buf, "foo", 6, SearchOptions{WholeWord: true})
	if err != nil || ok {
		t.Fatalf("expected no whole-word match inside foobar, got ok=%v err=%v", ok, err)
	}

	// Unicode case-folding: "über" matches "ÜBER" and "über".
	cnt, err := CountMatches(buf, "über", SearchOptions{CaseFold: true})
	if err != nil || cnt != 2 {
		t.Fatalf("unicode casefold über count = %d, err=%v", cnt, err)
	}
	cnt, err = CountMatches(buf, "ΩMEGA", SearchOptions{CaseFold: true})
	if err != nil || cnt != 2 {
		t.Fatalf("unicode casefold ΩMEGA count = %d, err=%v", cnt, err)
	}
	m, ok, err := SearchBackward(buf, "über", buf.Len(), SearchOptions{CaseFold: true})
	if err != nil || !ok || buf.ReadAt(m.Start, m.End-m.Start) != "über" {
		t.Fatalf("unicode backward: m=%+v ok=%v err=%v", m, ok, err)
	}
}

func TestSearchRegexpAndAnchors(t *testing.T) {
	buf := NewBuffer("t", "foofoo\nfoo bar\naaaaa\nfoo")

	// Invalid regexp returns error.
	if _, _, err := SearchForward(buf, "[unclosed", 0, SearchOptions{Regexp: true}); err == nil {
		t.Fatal("expected error for invalid regexp")
	}

	// ^foo starting mid-line at offset 3 ("foo" in "foofoo") must NOT match at 3;
	// must skip to line 1 offset 7.
	m, ok, err := SearchForward(buf, "^foo", 3, SearchOptions{Regexp: true})
	if err != nil || !ok || m.Line != 1 || m.Col != 0 || m.Start != 7 {
		t.Fatalf("^foo from offset 3: m=%+v ok=%v err=%v", m, ok, err)
	}

	// a+ starting mid-run at offset 17 ("aaaaa" starts at 15) should match [17, 20).
	m, ok, err = SearchForward(buf, "a+", 17, SearchOptions{Regexp: true})
	if err != nil || !ok || m.Start != 17 || m.End != 20 {
		t.Fatalf("a+ from offset 17: m=%+v ok=%v err=%v", m, ok, err)
	}

	// \ba+ starting mid-run at offset 17 must NOT match inside "aaaaa".
	_, ok, err = SearchForward(buf, `\ba+`, 17, SearchOptions{Regexp: true})
	if err != nil || ok {
		t.Fatalf(`\ba+ mid-run should not match, got ok=%v err=%v`, ok, err)
	}

	// foo$ backward from offset 3 (mid-"foofoo") must NOT match at [0, 3).
	_, ok, err = SearchBackward(buf, "foo$", 3, SearchOptions{Regexp: true})
	if err != nil || ok {
		t.Fatalf("foo$ backward from mid-line should not match, got ok=%v err=%v", ok, err)
	}

	// foo$ backward from EOF should match final "foo" on line 3.
	m, ok, err = SearchBackward(buf, "foo$", buf.Len(), SearchOptions{Regexp: true})
	if err != nil || !ok || m.Line != 3 || m.Col != 0 {
		t.Fatalf("foo$ backward from EOF: m=%+v ok=%v err=%v", m, ok, err)
	}

	// Case-folded regexp.
	m, ok, err = SearchForward(buf, `BAR`, 0, SearchOptions{Regexp: true, CaseFold: true})
	if err != nil || !ok || m.Line != 1 || m.Col != 4 {
		t.Fatalf("casefold regexp: m=%+v ok=%v err=%v", m, ok, err)
	}
}

func TestSearchRegexpAnchoredProbeRegressions(t *testing.T) {
	// 1. SearchForward with a+\b starting mid-run.
	m, ok, err := SearchForward(NewBuffer("t", "aa"), `a+\b`, 1, SearchOptions{Regexp: true})
	if err != nil || !ok || m.Start != 1 || m.End != 2 {
		t.Fatalf(`a+\b from offset 1: m=%+v ok=%v err=%v, want [1,2)`, m, ok, err)
	}

	// 2. SearchForward with .+\b starting after prefix.
	m, ok, err = SearchForward(NewBuffer("t", "a b"), `.+\b`, 2, SearchOptions{Regexp: true})
	if err != nil || !ok || m.Start != 2 || m.End != 3 {
		t.Fatalf(`.+\b from offset 2: m=%+v ok=%v err=%v, want [2,3)`, m, ok, err)
	}

	// 3. ReplaceAll with (a+)\b starting at offset 1, checking both $0 and $1.
	b3 := NewBuffer("t", "aa")
	n, err := ReplaceAll(b3, `(a+)\b`, "[$1|$0]", 1, SearchOptions{Regexp: true})
	if err != nil || n != 1 || b3.Text() != "a[a|a]" {
		t.Fatalf(`ReplaceAll (a+)\b: n=%d err=%v text=%q, want 1 / "a[a|a]"`, n, err, b3.Text())
	}

	// 4. OccurLines with ^a|.+\b must find both "a" [0,1) and "b" [1,2).
	entries, err := OccurLines(NewBuffer("t", "ab"), `^a|.+\b`, SearchOptions{Regexp: true})
	if err != nil || len(entries) != 1 || len(entries[0].Matches) != 2 {
		t.Fatalf(`OccurLines ^a|.+\b: entries=%+v err=%v`, entries, err)
	}
	if entries[0].Matches[0].Start != 0 || entries[0].Matches[0].End != 1 ||
		entries[0].Matches[1].Start != 1 || entries[0].Matches[1].End != 2 {
		t.Fatalf(`OccurLines ^a|.+\b matches=%+v, want [0,1) and [1,2)`, entries[0].Matches)
	}

	// 5. Combined start+end boundary: ^foo\B on "x\nfoobar" from offset 2 must match [2,5),
	//    while on "xxfoobar" from offset 2 must NOT match.
	m, ok, err = SearchForward(NewBuffer("t", "x\nfoobar"), `^foo\B`, 2, SearchOptions{Regexp: true})
	if err != nil || !ok || m.Start != 2 || m.End != 5 {
		t.Fatalf(`^foo\B on "x\nfoobar": m=%+v ok=%v err=%v, want [2,5)`, m, ok, err)
	}
	_, ok, err = SearchForward(NewBuffer("t", "xxfoobar"), `^foo\B`, 2, SearchOptions{Regexp: true})
	if err != nil || ok {
		t.Fatalf(`^foo\B on "xxfoobar" should not match: ok=%v err=%v`, ok, err)
	}

	// 6. OccurLines with trailing \B anchor (a|foo\B on "afoob").
	entries, err = OccurLines(NewBuffer("t", "afoob"), `a|foo\B`, SearchOptions{Regexp: true})
	if err != nil || len(entries) != 1 || len(entries[0].Matches) != 2 ||
		entries[0].Matches[1].Start != 1 || entries[0].Matches[1].End != 4 {
		t.Fatalf(`OccurLines a|foo\B: entries=%+v err=%v`, entries, err)
	}
}

func TestSearchUTF8CJKPositions(t *testing.T) {
	buf := NewBuffer("cjk", "前缀 你好世界 后缀\n第二行 你好 结束")
	matches, err := FindMatchesInLines(buf, "你好", 0, 2, SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 {
		t.Fatalf("len(matches) = %d, want 2", len(matches))
	}
	// Line 0: "前缀 " = 3 runes (7 bytes), so "你好" starts at Col 3.
	if matches[0].Line != 0 || matches[0].Col != 3 || buf.ReadAt(matches[0].Start, matches[0].End-matches[0].Start) != "你好" {
		t.Fatalf("match[0] = %+v", matches[0])
	}
	// Line 1: "第二行 " = 4 runes, so "你好" starts at Col 4.
	if matches[1].Line != 1 || matches[1].Col != 4 || buf.ReadAt(matches[1].Start, matches[1].End-matches[1].Start) != "你好" {
		t.Fatalf("match[1] = %+v", matches[1])
	}
}

func TestSearchCrossChunkWindowBoundary(t *testing.T) {
	// Place target right across the 32KB initial window boundary.
	prefix := strings.Repeat("x", 32*1024-3)
	suffix := strings.Repeat("y", 40*1024)
	buf := NewBuffer("big", prefix+"NEEDLE"+suffix)
	wantStart := len(prefix)

	m, ok, err := SearchForward(buf, "NEEDLE", 0, SearchOptions{})
	if err != nil || !ok || m.Start != wantStart || m.End != wantStart+6 {
		t.Fatalf("cross-window forward: m=%+v ok=%v err=%v (want %d)", m, ok, err, wantStart)
	}
	m, ok, err = SearchBackward(buf, "NEEDLE", buf.Len(), SearchOptions{})
	if err != nil || !ok || m.Start != wantStart || m.End != wantStart+6 {
		t.Fatalf("cross-window backward: m=%+v ok=%v err=%v (want %d)", m, ok, err, wantStart)
	}
	m, ok, err = SearchForward(buf, "nee[dD]le", 0, SearchOptions{Regexp: true, CaseFold: true})
	if err != nil || !ok || m.Start != wantStart || m.End != wantStart+6 {
		t.Fatalf("cross-window regex forward: m=%+v ok=%v err=%v", m, ok, err)
	}
}

func TestFindMatchesInLinesViewportScoped(t *testing.T) {
	lines := make([]string, 200)
	for i := range lines {
		lines[i] = "line item foo"
	}
	buf := NewBuffer("vp", strings.Join(lines, "\n"))

	matches, err := FindMatchesInLines(buf, "foo", 50, 55, SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 5 {
		t.Fatalf("len(matches) = %d, want 5", len(matches))
	}
	for i, m := range matches {
		if m.Line != 50+i || m.Col != 10 {
			t.Fatalf("match[%d] = %+v, want Line=%d Col=10", i, m, 50+i)
		}
	}
}

func TestComputeFlashLabelsAndCollisionAvoidance(t *testing.T) {
	// Successors are 'a', 'S' (-> 's'), 'd', and EOL.
	// FlashAlphabet starts with "asdghkl...", so 'a', 's', 'd' MUST be skipped!
	// With cursor at offset 0, matches at 0, 5, 10, 15 are prioritized farthest-first:
	// 15 -> 'g', 10 -> 'h', 5 -> 'k', 0 -> 'l'.
	buf := NewBuffer("flash", "fooa fooS food foo")
	matches, err := FindMatchesInLines(buf, "foo", 0, 1, SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 4 {
		t.Fatalf("len(matches) = %d, want 4", len(matches))
	}

	labels := ComputeFlashLabels(buf, matches)
	if len(labels) != 4 {
		t.Fatalf("len(labels) = %d, want 4", len(labels))
	}

	wantOrder := []struct {
		label rune
		match SearchMatch
		col   int
	}{
		{'g', matches[3], 15},
		{'h', matches[2], 10},
		{'k', matches[1], 5},
		{'l', matches[0], 0},
	}
	for i, w := range wantOrder {
		if labels[i].Label != w.label {
			t.Fatalf("label[%d] = %q, want %q (all=%+v)", i, labels[i].Label, w.label, labels)
		}
		if labels[i].Match != w.match {
			t.Fatalf("label[%d].Match = %+v, want %+v", i, labels[i].Match, w.match)
		}
		if labels[i].ReplaceByteCol != w.col || labels[i].VisualCol != w.col {
			t.Fatalf("label[%d] pos = %+v, want byteCol=%d visCol=%d", i, labels[i], w.col, w.col)
		}
	}

	// From cursor at offset 15, offset 0 is farthest so it gets 'g'.
	fromEnd := ComputeFlashLabelsFrom(buf, matches, 15)
	if len(fromEnd) != 4 || fromEnd[0].Label != 'g' || fromEnd[0].Match.Start != 0 {
		t.Fatalf("fromEnd[0] = %+v, want label 'g' at Start=0", fromEnd[0])
	}

	// LookupFlashLabel works and returns false for skipped/unassigned runes.
	fl, ok := LookupFlashLabel(labels, 'g')
	if !ok || fl.Match.Start != 15 {
		t.Fatalf("LookupFlashLabel('g') = %+v, %v", fl, ok)
	}
	if _, ok := LookupFlashLabel(labels, 'a'); ok {
		t.Fatal("skipped collision rune 'a' should not be assigned")
	}
}

func TestComputeFlashLabelsCJKAndEOL(t *testing.T) {
	// Line 0: "你好世界" (byte 0, visual col 0).
	// Line 1: "\t你好" (byte 1, visual col 4) — farther from Point()=0, so allocated first.
	buf := NewBuffer("cjk", "你好世界\n\t你好")
	matches, err := FindMatchesInLines(buf, "你好", 0, 2, SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	labels := ComputeFlashLabels(buf, matches)
	if len(labels) != 2 {
		t.Fatalf("len(labels) = %d, want 2", len(labels))
	}
	if labels[0].Line != 1 || labels[0].ReplaceByteCol != 1 || labels[0].VisualCol != 4 {
		t.Fatalf("label[0] = %+v, want Line=1 ReplaceByteCol=1 VisualCol=4", labels[0])
	}
	if labels[1].Line != 0 || labels[1].ReplaceByteCol != 0 || labels[1].VisualCol != 0 {
		t.Fatalf("label[1] = %+v, want Line=0 ReplaceByteCol=0 VisualCol=0", labels[1])
	}
}

func TestComputeFlashLabelsExhaustion(t *testing.T) {
	// More than 26 matches should cap cleanly at len(FlashAlphabet) and assign to the 26 farthest matches.
	buf := NewBuffer("many", strings.Repeat("1 ", 40))
	matches, err := FindMatchesInLines(buf, "1", 0, 1, SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	labels := ComputeFlashLabels(buf, matches)
	if len(labels) != len(FlashAlphabet) {
		t.Fatalf("len(labels) = %d, want %d", len(labels), len(FlashAlphabet))
	}
	if labels[0].Match != matches[39] {
		t.Fatalf("expected farthest match (index 39) to get first label, got %+v", labels[0])
	}
	// Closest matches (0..13) were beyond the 26-label budget.
	for _, fl := range labels {
		if fl.Match.Start < matches[14].Start {
			t.Fatalf("close match %+v should not steal budget from farther matches", fl)
		}
	}
}

func TestCountMatchesAndOccurLines(t *testing.T) {
	text := "one foo two\nno match here\nFOO and foo again\n"
	buf := NewBuffer("occur", text)

	cnt, err := CountMatches(buf, "foo", SearchOptions{CaseFold: true})
	if err != nil || cnt != 3 {
		t.Fatalf("CountMatches = %d, err=%v, want 3", cnt, err)
	}

	entries, err := OccurLines(buf, "foo", SearchOptions{CaseFold: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("len(entries) = %d, want 2: %+v", len(entries), entries)
	}
	if entries[0].Line != 0 || entries[0].Text != "one foo two" || len(entries[0].Matches) != 1 || entries[0].Matches[0].Col != 4 {
		t.Fatalf("entries[0] = %+v", entries[0])
	}
	if entries[1].Line != 2 || entries[1].Text != "FOO and foo again" || len(entries[1].Matches) != 2 ||
		entries[1].Matches[0].Col != 0 || entries[1].Matches[1].Col != 8 {
		t.Fatalf("entries[1] = %+v", entries[1])
	}

	// Zero-width regex count should terminate cleanly.
	cnt, err = CountMatches(NewBuffer("zw", "a\nb"), "^", SearchOptions{Regexp: true})
	if err != nil || cnt != 2 {
		t.Fatalf("zero-width ^ count = %d, err=%v, want 2", cnt, err)
	}
}

func TestReplaceAllAndSingleUndoGroup(t *testing.T) {
	orig := "cat=1, dog=2, cat=3"
	buf := NewBuffer("rep", orig)

	// Replace from offset 5 (skipping first "cat=1").
	n, err := ReplaceAll(buf, `(\w+)=(\d+)`, "$2:$1", 5, SearchOptions{Regexp: true})
	if err != nil {
		t.Fatal(err)
	}
	if n != 2 {
		t.Fatalf("ReplaceAll count = %d, want 2", n)
	}
	if got := buf.Text(); got != "cat=1, 2:dog, 3:cat" {
		t.Fatalf("after ReplaceAll: %q", got)
	}
	// Single Undo must revert BOTH replacements in one step.
	if !buf.Undo() {
		t.Fatal("Undo() returned false")
	}
	if got := buf.Text(); got != orig {
		t.Fatalf("after single Undo: %q, want %q", got, orig)
	}
	if buf.CanUndo() {
		t.Fatal("expected single undo group (no extra undo steps)")
	}

	// \B capture expansion test.
	buf2 := NewBuffer("rep2", "foobar baz")
	n, err = ReplaceAll(buf2, `\B(oo)\B`, "[$1]", 0, SearchOptions{Regexp: true})
	if err != nil || n != 1 || buf2.Text() != "f[oo]bar baz" {
		t.Fatalf("\\B replace: n=%d err=%v text=%q", n, err, buf2.Text())
	}
}

func TestDeleteLinesMatchingAndNonMatching(t *testing.T) {
	orig := "apple\nbanana\ncherry\nbanana split\n"
	buf := NewBuffer("del", orig)

	// delete-matching-lines (keepMatching = false).
	n, err := DeleteLinesMatching(buf, "banana", false, SearchOptions{})
	if err != nil || n != 2 {
		t.Fatalf("delete matching: n=%d err=%v", n, err)
	}
	if got := buf.Text(); got != "apple\ncherry\n" {
		t.Fatalf("after delete matching: %q", got)
	}
	// Single Undo restores original.
	if !buf.Undo() || buf.Text() != orig || buf.CanUndo() {
		t.Fatalf("single undo failed: text=%q canUndo=%v", buf.Text(), buf.CanUndo())
	}

	// delete-non-matching-lines (keepMatching = true).
	n, err = DeleteLinesMatching(buf, "banana", true, SearchOptions{})
	if err != nil || n != 2 {
		t.Fatalf("delete non-matching: n=%d err=%v", n, err)
	}
	if got := buf.Text(); got != "banana\nbanana split\n" {
		t.Fatalf("after keep matching: %q", got)
	}
	if !buf.Undo() || buf.Text() != orig || buf.CanUndo() {
		t.Fatalf("single undo after keep failed: text=%q canUndo=%v", buf.Text(), buf.CanUndo())
	}

	// Buffer without trailing newline.
	bufNoNL := NewBuffer("nonl", "keep1\ndrop\nkeep2")
	n, err = DeleteLinesMatching(bufNoNL, "^drop$", false, SearchOptions{Regexp: true})
	if err != nil || n != 1 || bufNoNL.Text() != "keep1\nkeep2" {
		t.Fatalf("no-nl delete: n=%d err=%v text=%q", n, err, bufNoNL.Text())
	}
}

func TestSearchNilAndEmptyInputs(t *testing.T) {
	empty := NewBuffer("e", "")
	for _, b := range []*Buffer{nil, empty} {
		if _, ok, err := SearchForward(b, "", 0, SearchOptions{}); err != nil || ok {
			t.Fatalf("empty query forward failed: ok=%v err=%v", ok, err)
		}
		if _, ok, err := SearchBackward(b, "x", 0, SearchOptions{}); err != nil || ok {
			t.Fatalf("empty backward failed: ok=%v err=%v", ok, err)
		}
		if ms, err := FindMatchesInLines(b, "x", 0, 10, SearchOptions{}); err != nil || len(ms) != 0 {
			t.Fatalf("FindMatchesInLines failed: ms=%v err=%v", ms, err)
		}
		if c, err := CountMatches(b, "x", SearchOptions{}); err != nil || c != 0 {
			t.Fatalf("CountMatches failed: c=%d err=%v", c, err)
		}
		if occ, err := OccurLines(b, "x", SearchOptions{}); err != nil || len(occ) != 0 {
			t.Fatalf("OccurLines failed: occ=%v err=%v", occ, err)
		}
		if n, err := ReplaceAll(b, "x", "y", 0, SearchOptions{}); err != nil || n != 0 {
			t.Fatalf("ReplaceAll failed: n=%d err=%v", n, err)
		}
		if n, err := DeleteLinesMatching(b, "x", false, SearchOptions{}); err != nil || n != 0 {
			t.Fatalf("DeleteLinesMatching failed: n=%d err=%v", n, err)
		}
		if labels := ComputeFlashLabels(b, nil); len(labels) != 0 {
			t.Fatalf("ComputeFlashLabels failed: %v", labels)
		}
	}
}
