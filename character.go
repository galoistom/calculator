package main

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

type Character rune

func (Character) exprNode() {}
func (c Character) Print() string {
	switch c {
	case ' ':
		return "#\\space"
	case '\n':
		return "#\\newline"
	case '\t':
		return "#\\tab"
	case '\r':
		return "#\\return"
	}
	return "#\\" + string(c)
}

func (l *Lexer) characterToken() Token {
	l.position += 2
	start := l.position
	r, n := utf8.DecodeRuneInString(l.input[start:])
	if n == 0 || r == utf8.RuneError && n == 1 {
		return Token{Type: INVALID, Value: "expected character"}
	}
	l.position += n
	for !l.delimited() {
		l.position++
	}
	name := l.input[start:l.position]
	if len(name) > n {
		switch strings.ToLower(name) {
		case "space":
			r = ' '
		case "newline":
			r = '\n'
		case "tab":
			r = '\t'
		case "return":
			r = '\r'
		default:
			return Token{Type: INVALID, Value: "unknown character name: " + name}
		}
	}
	return Token{Type: CHARACTER, Value: string(r)}
}

func registerCharacters(env *Environment) {
	primitive(env, "char?", 1, func(a []Expr) (Expr, error) { _, ok := a[0].(Character); return truth(ok), nil })
	primitive(env, "integer->char", 1, func(a []Expr) (Expr, error) {
		n, err := indexValue("integer->char", a[0])
		if err != nil || n > utf8.MaxRune || !utf8.ValidRune(rune(n)) {
			return nil, fmt.Errorf("integer->char expects a Unicode scalar value")
		}
		return Character(n), nil
	})
	for name, f := range map[string]func(rune) bool{
		"char-alphabetic?": unicode.IsLetter, "char-numeric?": unicode.IsDigit, "char-whitespace?": unicode.IsSpace, "char-upper-case?": unicode.IsUpper, "char-lower-case?": unicode.IsLower,
	} {
		characterOp(env, name, func(r rune) Expr { return truth(f(r)) })
	}
	characterOp(env, "char->integer", func(r rune) Expr { return Number{Integer(r)} })
	characterOp(env, "char-upcase", func(r rune) Expr { return Character(unicode.ToUpper(r)) })
	characterOp(env, "char-downcase", func(r rune) Expr { return Character(unicode.ToLower(r)) })
	registerComparisons(env, "char", func(v Expr) (string, bool) { c, ok := v.(Character); return string(c), ok })
}

func characterOp(env *Environment, name string, f func(rune) Expr) {
	primitive(env, name, 1, func(a []Expr) (Expr, error) {
		c, ok := a[0].(Character)
		if !ok {
			return nil, fmt.Errorf("%s expects a character", name)
		}
		return f(rune(c)), nil
	})
}

func registerComparisons(env *Environment, kind string, text func(Expr) (string, bool)) {
	for _, suffix := range []string{"", "-ci"} {
		for _, op := range []string{"=", "<", ">", "<=", ">="} {
			name := kind + suffix + op + "?"
			primitive(env, name, 2, func(args []Expr) (Expr, error) {
				a, ok := text(args[0])
				b, ok2 := text(args[1])
				if !ok || !ok2 {
					return nil, fmt.Errorf("%s expects two %s values", name, kind)
				}
				if suffix != "" {
					a, b = strings.ToUpper(a), strings.ToUpper(b)
				}
				cmp := strings.Compare(a, b)
				switch op {
				case "<":
					return truth(cmp < 0), nil
				case ">":
					return truth(cmp > 0), nil
				case "<=":
					return truth(cmp <= 0), nil
				case ">=":
					return truth(cmp >= 0), nil
				default:
					return truth(cmp == 0), nil
				}
			})
		}
	}
}
