package editor

import (
	"reflect"
	"testing"
)

func TestFoldDetectBraceNested(t *testing.T) {
	src := `func main() {
	if true {
		s := "{ not a fold"
		// } not a close
		println(s)
	}
	/* { ignored block comment } */
	return
}`
	buf := NewBuffer("main.go", src)
	ranges := DetectFoldRanges(buf, "go-mode")
	want := []FoldRange{
		{StartLine: 0, EndLine: 8},
		{StartLine: 1, EndLine: 5},
	}
	if !reflect.DeepEqual(ranges, want) {
		t.Fatalf("DetectFoldRanges(go-mode) = %#v, want %#v", ranges, want)
	}
}

func TestFoldDetectIndent(t *testing.T) {
	src := `def outer():
    x = 1

    if x > 0:
        return x
    return 0

def other():
    pass`
	buf := NewBuffer("app.py", src)
	ranges := DetectFoldRanges(buf, "python-mode")
	want := []FoldRange{
		{StartLine: 0, EndLine: 5},
		{StartLine: 3, EndLine: 4},
		{StartLine: 7, EndLine: 8},
	}
	if !reflect.DeepEqual(ranges, want) {
		t.Fatalf("DetectFoldRanges(python-mode) = %#v, want %#v", ranges, want)
	}
}

func TestFoldStateToggleAndHiddenLines(t *testing.T) {
	ranges := []FoldRange{
		{StartLine: 0, EndLine: 8},
		{StartLine: 2, EndLine: 5},
	}
	fs := NewFoldState()
	if fs.CollapsedCount() != 0 {
		t.Fatalf("initial CollapsedCount = %d, want 0", fs.CollapsedCount())
	}

	// Toggle on line 3 chooses the innermost range (2..5).
	toggled, collapsed := fs.ToggleAt(3, ranges)
	if !toggled || !collapsed {
		t.Fatalf("ToggleAt(3) = (%v, %v), want (true, true)", toggled, collapsed)
	}
	if fs.CollapsedCount() != 1 {
		t.Fatalf("CollapsedCount = %d, want 1", fs.CollapsedCount())
	}
	if fs.IsLineHidden(2) {
		t.Fatal("fold header line 2 must remain visible")
	}
	for _, hiddenLine := range []int{3, 4, 5} {
		if !fs.IsLineHidden(hiddenLine) {
			t.Fatalf("expected line %d to be hidden", hiddenLine)
		}
	}
	if fs.IsLineHidden(1) || fs.IsLineHidden(6) {
		t.Fatal("lines outside collapsed range must remain visible")
	}

	hidden, ok := fs.FoldSummaryAt(2)
	if !ok || hidden != 3 {
		t.Fatalf("FoldSummaryAt(2) = (%d, %v), want (3, true)", hidden, ok)
	}
	if _, ok := fs.FoldSummaryAt(0); ok {
		t.Fatal("expected no fold summary at unfolded line 0")
	}

	// Toggle again expands it.
	toggled, collapsed = fs.ToggleAt(2, ranges)
	if !toggled || collapsed {
		t.Fatalf("second ToggleAt(2) = (%v, %v), want (true, false)", toggled, collapsed)
	}
	if fs.CollapsedCount() != 0 {
		t.Fatalf("CollapsedCount after expand = %d, want 0", fs.CollapsedCount())
	}
	if fs.IsLineHidden(3) {
		t.Fatal("line 3 should be visible after expand")
	}

	// Line outside any range returns false.
	toggled, collapsed = fs.ToggleAt(99, ranges)
	if toggled || collapsed {
		t.Fatalf("ToggleAt(99) = (%v, %v), want (false, false)", toggled, collapsed)
	}
}

func TestFoldStateCollapseAllExpandAll(t *testing.T) {
	ranges := []FoldRange{
		{StartLine: 0, EndLine: 6},
		{StartLine: 8, EndLine: 12},
	}
	fs := NewFoldState()
	fs.CollapseAll(ranges)
	if fs.CollapsedCount() != 2 {
		t.Fatalf("CollapsedCount = %d, want 2", fs.CollapsedCount())
	}
	if fs.IsLineHidden(0) || fs.IsLineHidden(8) {
		t.Fatal("header lines must stay visible")
	}
	if !fs.IsLineHidden(4) || !fs.IsLineHidden(10) {
		t.Fatal("interior lines must be hidden after CollapseAll")
	}
	if fs.IsLineHidden(7) {
		t.Fatal("gap line between folds must stay visible")
	}

	fs.ExpandAll()
	if fs.CollapsedCount() != 0 {
		t.Fatalf("CollapsedCount after ExpandAll = %d, want 0", fs.CollapsedCount())
	}
	if fs.IsLineHidden(4) || fs.IsLineHidden(10) {
		t.Fatal("lines must be visible after ExpandAll")
	}
}
