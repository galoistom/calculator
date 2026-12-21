package main

import (
	"unicode"
	"unicode/utf8"

	"calculator/editor"
)

var schemeHighlightKeywords = map[string]bool{
	"define":                         true,
	"define-syntax":                  true,
	"define-type":                    true,
	"define-values":                  true,
	"define-data":                    true,
	"define-for-syntax":              true,
	"define-command":                 true,
	"defmacro":                       true,
	"lambda":                         true,
	"λ":                              true,
	"let":                            true,
	"let*":                           true,
	"letrec":                         true,
	"let-values":                     true,
	"let-syntax":                     true,
	"letrec-syntax":                  true,
	"if":                             true,
	"cond":                           true,
	"else":                           true,
	"case":                           true,
	"when":                           true,
	"unless":                         true,
	"and":                            true,
	"or":                             true,
	"begin":                          true,
	"begin-for-syntax":               true,
	"set!":                           true,
	"do":                             true,
	"match":                          true,
	"quote":                          true,
	"quasiquote":                     true,
	"unquote":                        true,
	"unquote-splicing":               true,
	"syntax":                         true,
	"syntax-rules":                   true,
	"syntax-case":                    true,
	"with-syntax":                    true,
	"delay":                          true,
	"force":                          true,
	"ann":                            true,
	"cast":                           true,
	"assert":                         true,
	"inst":                           true,
	":":                              true,
	"->":                             true,
	"Rec":                            true,
	"All":                            true,
	"call/cc":                        true,
	"call-with-current-continuation": true,
	"dynamic-wind":                   true,
	"values":                         true,
	"call-with-values":               true,
}

var schemeHighlightTypes = map[string]bool{
	"Any":       true,
	"Boolean":   true,
	"Boxof":     true,
	"Char":      true,
	"Complex":   true,
	"Dynamic":   true,
	"Exact":     true,
	"False":     true,
	"Inexact":   true,
	"Integer":   true,
	"List":      true,
	"Listof":    true,
	"Natural":   true,
	"Null":      true,
	"Number":    true,
	"Pair":      true,
	"Port":      true,
	"Procedure": true,
	"Promise":   true,
	"Rational":  true,
	"Real":      true,
	"String":    true,
	"Symbol":    true,
	"True":      true,
	"Tuple":     true,
	"U":         true,
	"Vector":    true,
	"Vectorof":  true,
	"Void":      true,
}

// HighlightSchemeLine returns sorted, non-overlapping Dracula syntax spans for a single Scheme line.
func HighlightSchemeLine(_ int, text string) []editor.Span {
	n := len(text)
	if n == 0 {
		return nil
	}
	theme := editor.DraculaTheme
	var spans []editor.Span

	i := 0
	for i < n {
		b := text[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\n' {
			i++
			continue
		}
		// Line comment.
		if b == ';' {
			spans = append(spans, editor.Span{
				Start: i,
				End:   n,
				FG:    theme.Comment,
				Attr:  editor.AttrItalic,
			})
			break
		}
		// String literal.
		if b == '"' {
			start := i
			i++
			for i < n {
				if text[i] == '\\' {
					i += 2
					if i > n {
						i = n
					}
					continue
				}
				if text[i] == '"' {
					i++
					break
				}
				i++
			}
			spans = append(spans, editor.Span{
				Start: start,
				End:   i,
				FG:    theme.Yellow,
			})
			continue
		}
		// Delimiter punctuation.
		if b == '(' || b == ')' || b == '[' || b == ']' {
			i++
			continue
		}
		// Quoted symbol ('foo) or quote/quasiquote/unquote prefix.
		if b == '\'' || b == '`' || b == ',' {
			start := i
			i++
			if b == ',' && i < n && text[i] == '@' {
				i++
			}
			if b == '\'' && i < n && !isSchemeDelim(text[i]) {
				for i < n && !isSchemeDelim(text[i]) {
					i++
				}
			}
			spans = append(spans, editor.Span{
				Start: start,
				End:   i,
				FG:    theme.Cyan,
			})
			continue
		}
		// Hash literals: #t, #f, #\char, #:keyword, #x/#b/#o/#d/#e/#i numbers, #'.
		if b == '#' {
			start := i
			if i+1 < n {
				next := text[i+1]
				switch next {
				case '\\':
					i += 2
					if i < n {
						_, sz := utf8.DecodeRuneInString(text[i:])
						i += sz
						for i < n && !isSchemeDelim(text[i]) {
							i++
						}
					}
					spans = append(spans, editor.Span{
						Start: start,
						End:   i,
						FG:    theme.Purple,
					})
					continue
				case ':':
					i += 2
					for i < n && !isSchemeDelim(text[i]) {
						i++
					}
					spans = append(spans, editor.Span{
						Start: start,
						End:   i,
						FG:    theme.Cyan,
					})
					continue
				case '\'':
					i += 2
					spans = append(spans, editor.Span{
						Start: start,
						End:   i,
						FG:    theme.Cyan,
					})
					continue
				case '(':
					i++
					continue
				}
			}
			i++
			for i < n && !isSchemeDelim(text[i]) {
				i++
			}
			tok := text[start:i]
			if tok == "#t" || tok == "#f" || tok == "#true" || tok == "#false" || isSchemePrefixedNumber(tok) {
				spans = append(spans, editor.Span{
					Start: start,
					End:   i,
					FG:    theme.Purple,
				})
			}
			continue
		}
		// Identifier, keyword, number, or type name.
		start := i
		for i < n && !isSchemeDelim(text[i]) {
			i++
		}
		tok := text[start:i]
		if schemeHighlightKeywords[tok] {
			spans = append(spans, editor.Span{
				Start: start,
				End:   i,
				FG:    theme.Pink,
				Attr:  editor.AttrBold,
			})
		} else if tok == "true" || tok == "false" || tok == "null" || isSchemeNumberToken(tok) {
			spans = append(spans, editor.Span{
				Start: start,
				End:   i,
				FG:    theme.Purple,
			})
		} else if schemeHighlightTypes[tok] || isPascalTypeName(tok) {
			spans = append(spans, editor.Span{
				Start: start,
				End:   i,
				FG:    theme.Cyan,
			})
		}
	}
	return spans
}

func isSchemeDelim(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '(', ')', '[', ']', '"', ';', '\'', '`', ',':
		return true
	}
	return false
}

func isSchemePrefixedNumber(tok string) bool {
	if len(tok) < 3 || tok[0] != '#' {
		return false
	}
	switch tok[1] {
	case 'b', 'B', 'o', 'O', 'd', 'D', 'x', 'X', 'e', 'E', 'i', 'I':
		return true
	}
	return false
}

func isSchemeNumberToken(tok string) bool {
	if len(tok) == 0 {
		return false
	}
	idx := 0
	if tok[0] == '+' || tok[0] == '-' {
		if len(tok) == 1 {
			return false
		}
		idx = 1
	}
	if tok[idx] == '.' {
		if idx+1 >= len(tok) || tok[idx+1] < '0' || tok[idx+1] > '9' {
			return false
		}
	} else if tok[idx] < '0' || tok[idx] > '9' {
		return false
	}
	hasDigit := false
	for i := idx; i < len(tok); i++ {
		c := tok[i]
		switch {
		case c >= '0' && c <= '9':
			hasDigit = true
		case c == '.' || c == '/' || c == '+' || c == '-' || c == 'e' || c == 'E' || c == 'i' || c == 'I':
		default:
			return false
		}
	}
	return hasDigit
}

func isPascalTypeName(tok string) bool {
	if len(tok) < 2 {
		return false
	}
	r, sz := utf8.DecodeRuneInString(tok)
	if !unicode.IsUpper(r) {
		return false
	}
	// Require at least one lowercase letter so all-caps constants aren't mistaken for types.
	for _, c := range tok[sz:] {
		if unicode.IsLower(c) {
			return true
		}
	}
	return false
}
