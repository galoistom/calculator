package main

import (
	"errors"
	"maps"
	"slices"
	"strings"
)

type valuePrinter struct {
	buf    strings.Builder
	active map[any]bool
	force  bool
}

// User-facing output demands values, but diagnostics must not run user code.
func formatValue(value Expr) (string, error) {
	p := valuePrinter{force: true, active: make(map[any]bool)}
	if err := p.write(value); err != nil {
		return "", err
	}
	return p.buf.String(), nil
}

func diagnosticValue(value Expr) string {
	p := valuePrinter{active: make(map[any]bool)}
	if err := p.write(value); err != nil {
		return "(cyclic value)"
	}
	return p.buf.String()
}

func (p *valuePrinter) write(v Expr) error {
	if p.force {
		var err error
		v, err = forceValue(v)
		if err != nil {
			return err
		}
	}
	b := &p.buf
	// Track the current path only. Sibling expressions can share a list.
	var key any
	switch x := v.(type) {
	case *Pair, *Hash, *Vector:
		key = x
	default:
		b.WriteString(Print(v))
		return nil
	}
	if p.active[key] {
		return errors.New("cannot print cyclic value")
	}
	p.active[key] = true
	defer delete(p.active, key)

	switch x := v.(type) {
	case *Pair:
		items, end, err := spine(x)
		if err != nil {
			return err
		}
		b.WriteByte('(')
		if end == (Nil{}) {
			b.WriteString("listof")
		}
		values := snapshot(x, items)
		for i, item := range values {
			if i > 0 || end == (Nil{}) {
				b.WriteByte(' ')
			}
			if err := p.write(item); err != nil {
				return err
			}
		}
		if end != (Nil{}) {
			b.WriteString(" . ")
			if err := p.write(end); err != nil {
				return err
			}
		}
	case *Vector:
		b.WriteString("#(")
		for i, item := range x.elements {
			if i > 0 {
				b.WriteByte(' ')
			}
			if err := p.write(item); err != nil {
				return err
			}
		}
	case *Hash:
		b.WriteString("(hash:")
		for _, k := range slices.Sorted(maps.Keys(x.hash)) {
			b.WriteString(" (")
			b.WriteString(k)
			b.WriteString(": ")
			if err := p.write(x.hash[k]); err != nil {
				return err
			}
			b.WriteByte(')')
		}
	}
	b.WriteByte(')')
	return nil
}
