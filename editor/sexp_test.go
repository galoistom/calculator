package editor

import "testing"

func TestForwardAndBackwardSexp(t *testing.T) {
	src := `(define (foo x) ; (ignore me)
  '(a [b {c}] "str \"( )\"")
  #\space
  (+ x 1))`

	// Forward from start jumps past entire top-level form.
	p, err := ForwardSexp(src, 0)
	if err != nil {
		t.Fatalf("ForwardSexp(0) unexpected err: %v", err)
	}
	if p != len(src) {
		t.Fatalf("ForwardSexp(0) = %d, want %d", p, len(src))
	}

	// Backward from end returns to 0.
	b, err := BackwardSexp(src, len(src))
	if err != nil {
		t.Fatalf("BackwardSexp(end) unexpected err: %v", err)
	}
	if b != 0 {
		t.Fatalf("BackwardSexp(end) = %d, want 0", b)
	}

	// Step inside outer form: across 'define', '(foo x)', quoted list, '#\space', '(+ x 1)'.
	pos := 1 // right after '('
	var seen []string
	for {
		next, err := ForwardSexp(src, pos)
		if err != nil {
			break
		}
		// Extract non-space slice jumped over.
		seen = append(seen, src[pos:next])
		pos = next
	}
	if len(seen) != 5 {
		t.Fatalf("expected 5 inner sexps, got %d: %q", len(seen), seen)
	}
	if pos != len(src)-1 {
		t.Fatalf("expected stop right before final ')', got pos=%d (len=%d)", pos, len(src))
	}

	// Stepping backward from pos walks back through the 5 inner sexps and then hits errPrematureEnd at '('.
	for i := 4; i >= 0; i-- {
		prev, err := BackwardSexp(src, pos)
		if err != nil {
			t.Fatalf("BackwardSexp step %d err: %v", i, err)
		}
		pos = prev
	}
	if pos != 1 {
		t.Fatalf("after 5 backward steps, pos = %d, want 1", pos)
	}
	if _, err := BackwardSexp(src, 1); err == nil {
		t.Fatalf("expected premature end error at pos 1 inside '('")
	}
}

func TestSexpPrefixAndErrors(t *testing.T) {
	s := "  '(a b) `(c ,@d)"
	p1, err := ForwardSexp(s, 0)
	if err != nil || s[:p1] != "  '(a b)" {
		t.Fatalf("ForwardSexp prefix = %q (err=%v)", s[:p1], err)
	}
	b1, err := BackwardSexp(s, p1)
	if err != nil || b1 != 2 {
		t.Fatalf("BackwardSexp prefix = %d (err=%v), want 2", b1, err)
	}

	if _, err := ForwardSexp("(abc", 0); err == nil {
		t.Fatalf("expected unbalanced parens error for '(abc'")
	}
}
