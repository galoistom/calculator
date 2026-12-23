package scheme

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

type eofObject struct{}

func (eofObject) exprNode()     {}
func (eofObject) Print() string { return "#<eof>" }

func readCharacter(r *bufio.Reader, peek bool) (Expr, error) {
	ch, _, err := r.ReadRune()
	if errors.Is(err, io.EOF) {
		return eofObject{}, nil
	}
	if err != nil {
		return nil, err
	}
	if peek {
		if err := r.UnreadRune(); err != nil {
			return nil, err
		}
	}
	return Character(ch), nil
}

// Collect just one datum. The existing parser owns syntax validation and
// literal conversions. Lookahead leaves the delimiter for read-char.
func readDatum(r *bufio.Reader) (Expr, error) {
	var text strings.Builder
	depth := 0
	for {
		ch, err := r.ReadByte()
		if errors.Is(err, io.EOF) {
			if text.Len() == 0 {
				return eofObject{}, nil
			}
			return nil, fmt.Errorf("read: unexpected end of input")
		}
		if err != nil {
			return nil, err
		}
		if ch == ';' {
			_, err = r.ReadString('\n')
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			ch = '\n'
		}
		if strings.IndexByte(" \n\r\t", ch) >= 0 {
			if text.Len() > 0 {
				text.WriteByte(' ')
			}
			continue
		}
		text.WriteByte(ch)
		switch ch {
		case '\'', '`':
			continue
		case ',':
			if next, _ := r.Peek(1); len(next) > 0 && next[0] == '@' {
				r.Discard(1)
				text.WriteByte('@')
			}
			continue
		case '(', '[':
			depth++
			continue
		case ')', ']':
			depth--
		case '"', '|':
			for {
				b, err := r.ReadByte()
				if err != nil {
					return nil, fmt.Errorf("read: unterminated literal: %w", err)
				}
				text.WriteByte(b)
				if b == ch {
					break
				}
				if b == '\\' {
					b, err = r.ReadByte()
					if err != nil {
						return nil, fmt.Errorf("read: unterminated escape: %w", err)
					}
					text.WriteByte(b)
				}
			}
		default:
			if ch == '#' {
				next, _ := r.Peek(1)
				if len(next) > 0 && next[0] == '\'' {
					r.Discard(1)
					text.WriteByte('\'')
					continue
				}
				if len(next) > 0 && next[0] == '(' {
					r.Discard(1)
					text.WriteByte('(')
					depth++
					continue
				}
				if len(next) > 0 && next[0] == '\\' {
					r.Discard(1)
					text.WriteByte('\\')
					c, _, err := r.ReadRune()
					if err != nil {
						return nil, fmt.Errorf("read: missing character: %w", err)
					}
					text.WriteRune(c)
				}
			}
			for {
				next, err := r.Peek(1)
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					return nil, err
				}
				if tokenDelimiter(next[0]) {
					break
				}
				text.WriteByte(next[0])
				r.Discard(1)
			}
		}
		if depth <= 0 {
			lexer := Lexer{input: text.String()}
			parser := Parser{tokens: lexer.GetToken()}
			forms, err := parser.ParseSequence()
			if err != nil {
				return nil, fmt.Errorf("read: %w", err)
			}
			if len(forms) != 1 {
				return nil, fmt.Errorf("read: expected one datum")
			}
			return forms[0], nil
		}
	}
}
