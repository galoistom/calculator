package main

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

type printMode uint8

const (
	replMode printMode = iota
	writeMode
	displayMode
)

type valuePrinter struct {
	mode   printMode
	buf    strings.Builder
	active map[any]bool
	force  bool
}

// User-facing output demands values, but diagnostics must not run user code.
func formatValue(value Expr) (string, error) {
	return render(value, replMode)
}

func render(value Expr, mode printMode) (string, error) {
	p := valuePrinter{mode: mode, force: true, active: make(map[any]bool)}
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
		b.WriteString(p.atom(v))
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
		prefix := end == (Nil{}) && p.mode == replMode
		if prefix {
			b.WriteString("listof")
		}
		values := snapshot(x, items)
		for i, item := range values {
			if i > 0 || prefix {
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

var escapeString = strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\r", "\\r", "\t", "\\t")
var escapeSymbol = strings.NewReplacer("\\", "\\\\", "|", "\\|", "\n", "\\n", "\r", "\\r", "\t", "\\t")

func (p *valuePrinter) atom(v Expr) string {
	if p.mode == replMode {
		return Print(v)
	}
	switch x := v.(type) {
	case Nil:
		return "()"
	case Symbol:
		if strings.HasPrefix(x.content, "\x00") {
			return x.Print()
		}
		if p.mode == writeMode {
			lexer := Lexer{input: x.content}
			token := lexer.nextToken()
			if token.Type != IDENT || token.Value != x.content {
				return "|" + escapeSymbol.Replace(x.content) + "|"
			}
		}
		return x.content
	case *String:
		if p.mode == writeMode {
			return "\"" + escapeString.Replace(x.Print()) + "\""
		}
	case Character:
		if p.mode == displayMode {
			return string(x)
		}
	}
	return Print(v)
}

func registerOutput(env *Environment) {
	primitive(env, "write", 1, func(args []Expr) (Expr, error) {
		text, err := render(args[0], writeMode)
		if err != nil {
			return nil, err
		}
		_, err = io.WriteString(output, text)
		return nil, err
	})
	primitive(env, "write-char", 1, func(args []Expr) (Expr, error) {
		c, ok := args[0].(Character)
		if !ok {
			return nil, fmt.Errorf("write-char expects a character")
		}
		_, err := io.WriteString(output, string(c))
		return nil, err
	})
	for _, name := range []string{"display", "displayln"} {
		env.Define(name, Action{name, func(args []Expr) (Expr, error) {
			for _, arg := range args {
				if arg == nil {
					continue
				}
				text, err := render(arg, displayMode)
				if err != nil {
					return nil, err
				}
				if name == "displayln" {
					text += "\n"
				}
				if _, err = io.WriteString(output, text); err != nil {
					return nil, err
				}
			}
			return nil, nil
		}})
	}
}
