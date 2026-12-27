package scheme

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
		return Symbol{content: s.Print()}, nil
	})
	strictSteps(env, "list->string", func(args []Expr) evalStep {
		if len(args) != 1 {
			return finish(nil, fmt.Errorf("list->string expects one argument"))
		}
		items, err := unpack(args[0])
		if err != nil {
			return finish(nil, fmt.Errorf("list->string: %w", err))
		}
		return fromCharacters(items)
	})
	strictSteps(env, "string", fromCharacters)
	env.Define("make-string", Action{name: "make-string", arity: -1, f: makeString})
	env.Define("string-append", Action{name: "string-append", arity: -1, f: appendStrings})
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

func fromCharacters(items []Expr) evalStep {
	chars := make([]rune, 0, len(items))
	var advance func() evalStep
	advance = func() evalStep {
		for len(chars) < len(items) {
			i := len(chars)
			if _, ok := items[i].(*Thunk); ok {
				return await("list->string", returned(items[i]), func(v Expr) evalStep { items[i] = v; return advance() })
			}
			c, ok := items[i].(Character)
			if !ok {
				return finish(nil, fmt.Errorf("string expects a character at index %d", i))
			}
			chars = append(chars, rune(c))
		}
		return returned(&String{chars})
	}
	return advance()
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
		return integer(len(chars)), nil
	case "string-copy":
		return &String{slices.Clone(chars)}, nil
	case "string->list":
		var tail Expr = Nil{}
		for i := len(chars) - 1; i >= 0; i-- {
			tail = &Pair{car: Character(chars[i]), cdr: tail}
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
		return Symbol{content: "ok"}, nil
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
	return Symbol{content: "ok"}, nil
}
