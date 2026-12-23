package editor

import (
	"reflect"
	"testing"
)

func TestRectangleBounds(t *testing.T) {
	buf := NewBuffer("test", "abcdef\n012345\nABCDEF")
	if _, _, _, _, ok := RectangleBounds(buf); ok {
		t.Fatal("expected ok=false when mark is inactive")
	}

	// Set mark at (2, 4) and point at (0, 1) (reversed both line and col).
	buf.SetMark(buf.LineColToOffset(2, 4))
	buf.SetPoint(buf.LineColToOffset(0, 1))

	sl, el, c1, c2, ok := RectangleBounds(buf)
	if !ok {
		t.Fatal("expected ok=true when mark is active")
	}
	if sl != 0 || el != 2 || c1 != 1 || c2 != 4 {
		t.Fatalf("got (%d,%d,%d,%d), want (0,2,1,4)", sl, el, c1, c2)
	}
}

func TestRectangleExtractAndShortLines(t *testing.T) {
	buf := NewBuffer("test", "hello world\nhi\n0123456789")
	got := ExtractRectangle(buf, 0, 2, 2, 6)
	want := []string{"llo ", "", "2345"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractRectangle = %#v, want %#v", got, want)
	}

	// Reversed bounds yield the same result.
	gotRev := ExtractRectangle(buf, 2, 0, 6, 2)
	if !reflect.DeepEqual(gotRev, want) {
		t.Fatalf("ExtractRectangle reversed = %#v, want %#v", gotRev, want)
	}
}

func TestRectangleCJK(t *testing.T) {
	buf := NewBuffer("cjk", "aあいうe\nbかきくf\ncさしすg")
	got := ExtractRectangle(buf, 0, 2, 1, 3)
	want := []string{"あい", "かき", "さし"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ExtractRectangle CJK = %#v, want %#v", got, want)
	}

	orig := buf.Text()
	deleted := DeleteRectangle(buf, 0, 2, 1, 3)
	if !reflect.DeepEqual(deleted, want) {
		t.Fatalf("DeleteRectangle CJK returned %#v, want %#v", deleted, want)
	}
	wantAfter := "aうe\nbくf\ncすg"
	if buf.Text() != wantAfter {
		t.Fatalf("after DeleteRectangle CJK got %q, want %q", buf.Text(), wantAfter)
	}
	if !buf.Undo() {
		t.Fatal("expected Undo to succeed")
	}
	if buf.Text() != orig {
		t.Fatalf("single Undo got %q, want %q", buf.Text(), orig)
	}
}

func TestRectangleDeleteSingleUndo(t *testing.T) {
	orig := "abcdef\n01\nABCDEF"
	buf := NewBuffer("test", orig)

	deleted := DeleteRectangle(buf, 0, 2, 2, 5)
	wantDeleted := []string{"cde", "", "CDE"}
	if !reflect.DeepEqual(deleted, wantDeleted) {
		t.Fatalf("deleted = %#v, want %#v", deleted, wantDeleted)
	}
	wantAfter := "abf\n01\nABF"
	if buf.Text() != wantAfter {
		t.Fatalf("got %q, want %q", buf.Text(), wantAfter)
	}

	if !buf.Undo() {
		t.Fatal("expected Undo to succeed")
	}
	if buf.Text() != orig {
		t.Fatalf("single Undo got %q, want %q", buf.Text(), orig)
	}
}

func TestRectangleYankSingleUndo(t *testing.T) {
	orig := "ab123\n01\n"
	buf := NewBuffer("test", orig)
	buf.SetPoint(buf.LineColToOffset(0, 3))

	n := YankRectangle(buf, []string{"XX", "YY", "ZZ", "WW"})
	if n != 4 {
		t.Fatalf("YankRectangle returned %d, want 4", n)
	}
	wantAfter := "ab1XX23\n01 YY\n   ZZ\n   WW"
	if buf.Text() != wantAfter {
		t.Fatalf("got %q, want %q", buf.Text(), wantAfter)
	}

	if !buf.Undo() {
		t.Fatal("expected Undo to succeed")
	}
	if buf.Text() != orig {
		t.Fatalf("single Undo got %q, want %q", buf.Text(), orig)
	}
}

func TestRectangleStringSingleUndo(t *testing.T) {
	orig := "foo = 1\nbar = 2\nx"
	buf := NewBuffer("test", orig)

	StringRectangle(buf, 0, 2, 4, 6, ":= ")
	wantAfter := "foo := 1\nbar := 2\nx   := "
	if buf.Text() != wantAfter {
		t.Fatalf("got %q, want %q", buf.Text(), wantAfter)
	}

	if !buf.Undo() {
		t.Fatal("expected Undo to succeed")
	}
	if buf.Text() != orig {
		t.Fatalf("single Undo got %q, want %q", buf.Text(), orig)
	}
}

func TestRectangleOpenSingleUndo(t *testing.T) {
	orig := "abcdef\n01\nABCDEF"
	buf := NewBuffer("test", orig)

	OpenRectangle(buf, 0, 2, 2, 5)
	wantAfter := "ab   cdef\n01   \nAB   CDEF"
	if buf.Text() != wantAfter {
		t.Fatalf("got %q, want %q", buf.Text(), wantAfter)
	}

	if !buf.Undo() {
		t.Fatal("expected Undo to succeed")
	}
	if buf.Text() != orig {
		t.Fatalf("single Undo got %q, want %q", buf.Text(), orig)
	}
}
