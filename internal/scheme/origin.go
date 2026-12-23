package scheme

import "fmt"

// Offsets and lengths count bytes. Lines and Unicode columns start at one.
type SourceSpan struct {
	File                         string
	Line, Column, Offset, Length int
}

// Origin belongs to a syntax occurrence, never to an interned identifier.
// Generated forms inherit their invocation site and macro expansion chain.
type Origin struct {
	Span     SourceSpan
	Macros   []string
	children []*Origin // populated only inside syntax quotations
}

func (o *Origin) wrap(err error) error {
	if o == nil || err == nil {
		return err
	}
	msg := fmt.Sprintf("%s:%d:%d", o.Span.File, o.Span.Line, o.Span.Column)
	if len(o.Macros) > 0 {
		msg += fmt.Sprintf(" via %v", o.Macros)
	}
	return fmt.Errorf("%s: %w", msg, err)
}
