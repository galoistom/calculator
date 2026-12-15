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

func registerOutput(env *Environment, state *ports) {
	for _, name := range []string{"write", "write-char", "display", "displayln", "newline"} {
		env.Define(name, Action{name, func(args []Expr) (Expr, error) {
			var explicit []Expr
			if name == "newline" {
				explicit = args
				args = nil
			} else if len(args) > 1 {
				if _, ok := args[len(args)-1].(*Port); ok {
					explicit = args[len(args)-1:]
					args = args[:len(args)-1]
				}
			}
			if (name == "write" || name == "write-char") && len(args) != 1 {
				return nil, fmt.Errorf("%s expects 1 value and an optional port", name)
			}
			p, err := state.selectPort(name, explicit, false)
			if err != nil {
				return nil, err
			}
			if name == "newline" {
				_, err = io.WriteString(p.writer, "\n")
				return nil, err
			}
			if name == "write-char" {
				if _, ok := args[0].(Character); !ok {
					return nil, fmt.Errorf("write-char expects a character")
				}
			}
			mode := displayMode
			if name == "write" {
				mode = writeMode
			}
			for _, arg := range args {
				if arg == nil {
					continue
				}
				text, err := render(arg, mode)
				if err != nil {
					return nil, err
				}
				if name == "displayln" {
					text += "\n"
				}
				if _, err = io.WriteString(p.writer, text); err != nil {
					return nil, err
				}
			}
			return nil, nil
		}})
	}
}
