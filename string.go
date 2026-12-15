package main

import (
	"fmt"
	"slices"
	"strings"
)

// Each mutable string owns its buffer. Indexes count Unicode scalar values.
type String struct{ chars []rune }

func newString(s string) *String { return &String{[]rune(s)} }
func (*String) exprNode()        {}
func (s *String) Print() string  { return string(s.chars) }

func registerStrings(env *Environment) {
	registerComparisons(env, "string", func(v Expr) (string, bool) {
		s, ok := v.(*String)
		if !ok {
			return "", false
		}
		return s.Print(), true
	})
	primitive(env, "symbol->string", 1, func(a []Expr) (Expr, error) {
		s, ok := a[0].(Symbol)
		if !ok {
			return nil, fmt.Errorf("symbol->string expects a symbol")
		}
		if strings.HasPrefix(s.content, "\x00") {
			return newString(s.Print()), nil
		}
		return newString(s.content), nil
	})
	primitive(env, "string->symbol", 1, func(a []Expr) (Expr, error) {
		s, ok := a[0].(*String)
		if !ok {
			return nil, fmt.Errorf("string->symbol expects a string")
		}
		if len(s.chars) > 0 && s.chars[0] == 0 {
			return nil, fmt.Errorf("string->symbol: reserved symbol prefix")
		}
		return Symbol{s.Print()}, nil
	})
	primitive(env, "list->string", 1, func(a []Expr) (Expr, error) {
		items, err := unpack(a[0])
		if err != nil {
			return nil, fmt.Errorf("list->string: %w", err)
		}
		return fromCharacters(items)
	})
	env.Define("string", Action{"string", fromCharacters})
	env.Define("make-string", Action{"make-string", makeString})
	env.Define("string-append", Action{"string-append", appendStrings})
	for name, n := range map[string]int{"string-length": 1, "string-ref": 2, "string-set!": 3, "substring": 3, "string-copy": 1, "string-fill!": 2, "string->list": 1} {
		primitive(env, name, n, func(a []Expr) (Expr, error) {
			s, ok := a[0].(*String)
			if !ok {
				return nil, fmt.Errorf("%s expects a string", name)
			}
			return s.operation(name, a[1:])
		})
	}
}

func fromCharacters(values []Expr) (Expr, error) {
	chars := make([]rune, len(values))
	for i, item := range values {
		v, err := forceValue(item)
		if err != nil {
			return nil, err
		}
		c, ok := v.(Character)
		if !ok {
			return nil, fmt.Errorf("string expects a character at index %d", i)
		}
		chars[i] = rune(c)
	}
	return &String{chars}, nil
}

func appendStrings(args []Expr) (Expr, error) {
	var chars []rune
	for _, arg := range args {
		s, ok := arg.(*String)
		if !ok {
			return nil, fmt.Errorf("string-append expects strings")
		}
		chars = append(chars, s.chars...)
	}
	return &String{chars}, nil
}

func makeString(args []Expr) (Expr, error) {
	if len(args) < 1 || len(args) > 2 {
		return nil, fmt.Errorf("make-string expects a length and optional character")
	}
	n, err := indexValue("make-string", args[0])
	if err != nil || n > 1<<24 {
		return nil, fmt.Errorf("make-string: invalid length")
	}
	fill := Character(' ')
	if len(args) == 2 {
		var ok bool
		fill, ok = args[1].(Character)
		if !ok {
			return nil, fmt.Errorf("make-string expects a character")
		}
	}
	chars := make([]rune, n)
	for i := range chars {
		chars[i] = rune(fill)
	}
	return &String{chars}, nil
}

func (s *String) operation(name string, args []Expr) (Expr, error) {
	chars := s.chars
	switch name {
	case "string-length":
		return Number{Integer(len(chars))}, nil
	case "string-copy":
		return &String{slices.Clone(chars)}, nil
	case "string->list":
		var tail Expr = Nil{}
		for i := len(chars) - 1; i >= 0; i-- {
			tail = &Pair{Character(chars[i]), tail}
		}
		return tail, nil
	case "string-fill!":
		c, ok := args[0].(Character)
		if !ok {
			return nil, fmt.Errorf("%s expects a character", name)
		}
		for i := range chars {
			chars[i] = rune(c)
		}
		return Symbol{"ok"}, nil
	}
	i, err := indexValue(name, args[0])
	if err != nil {
		return nil, err
	}
	if name == "substring" {
		end, err := indexValue(name, args[1])
		if err != nil || end < i || end > len(chars) {
			return nil, fmt.Errorf("substring: invalid index range")
		}
		return &String{slices.Clone(chars[i:end])}, nil
	}
	if i >= len(chars) {
		return nil, fmt.Errorf("%s: index out of bounds", name)
	}
	if name == "string-ref" {
		return Character(chars[i]), nil
	}
	c, ok := args[1].(Character)
	if !ok {
		return nil, fmt.Errorf("%s expects a character", name)
	}
	chars[i] = rune(c)
	return Symbol{"ok"}, nil
}
