package scheme

import (
	"fmt"
	"strings"
)

func (l *Lexer) getNumber() Token {
	start := l.position
	for !l.delimited() {
		l.position++
	}
	return Token{Type: NUMBER, Value: l.input[start:l.position]}
}

func (l *Lexer) getOp() Token {
	res := Token{
		Type: IDENT,
	}
	var ch byte
	for l.position < len(l.input) {
		ch = l.input[l.position]
		if isSymbol(ch) {
			res.Value += string(ch)
			l.position++
		} else {
			break
		}
	}
	return res
}
func isQuote(ch byte) bool {
	return ch == '\''
}
func isOperator(ch byte) bool {
	switch ch {
	case '+', '-', '*', '/':
		return true
	}
	return false
}

func isSymbol(ch byte) bool {
	return isLetter(ch) || isDigit(ch) || isOperator(ch) || isQuote(ch)
}

func isLetter(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') ||
		(ch >= 'A' && ch <= 'Z') ||
		(ch == '_') || (ch == '!') ||
		(ch == '=') || (ch == '<') ||
		(ch == '>') || (ch == '?') ||
		(ch == '&')
}

func isDigit(ch byte) bool {
	return ch >= '0' && ch <= '9'
}

func (l *Lexer) skipWhitespace() {
	for l.position < len(l.input) {
		switch l.input[l.position] {
		case ' ', '\n', '\t', '\r':
			l.position++
		case ';':
			for l.position < len(l.input) && l.input[l.position] != '\n' {
				l.position++
			}
		default:
			return
		}
	}
}

func (l *Lexer) getDelimited(kind TokenType) Token {
	delimiter := l.input[l.position]
	var b strings.Builder
	l.position++
	for l.position < len(l.input) {
		ch := l.input[l.position]
		switch ch {
		case delimiter:
			l.position++
			if kind == IDENT && strings.HasPrefix(b.String(), "\x00") {
				return Token{Type: INVALID, Value: "reserved symbol prefix"}
			}
			return Token{Type: kind, Value: b.String()}
		case '\\':
			l.position++
			if l.position >= len(l.input) {
				return Token{Type: INVALID, Value: "unterminated string literal"}
			}
			if l.input[l.position] == delimiter {
				b.WriteByte(delimiter)
				l.position++
				continue
			}
			switch l.input[l.position] {
			case 'n':
				b.WriteString("\n")
			case 't':
				b.WriteString("\t")
			case 'r':
				b.WriteString("\r")
			case '\\':
				b.WriteString("\\")
			case '"':
				b.WriteString("\"")
			case '\'':
				b.WriteString("'")
			default:
				b.WriteByte('\\')
				b.WriteByte(l.input[l.position])
			}
			l.position++
		default:
			b.WriteByte(ch)
			l.position++
		}
	}
	return Token{Type: INVALID, Value: "unterminated string literal"}
}

func (l *Lexer) nextToken() Token {
	l.skipWhitespace()
	if l.position >= len(l.input) {
		return Token{Type: EOF}
	}
	ch := l.input[l.position]
	switch ch {
	case '.':
		if strings.HasPrefix(l.input[l.position:], "..") && l.position+2 < len(l.input) && isDigit(l.input[l.position+2]) {
			start := l.position
			l.position += 2
			for l.position < len(l.input) && isDigit(l.input[l.position]) {
				l.position++
			}
			if !l.delimited() {
				return Token{Type: INVALID, Value: "expected delimiter after repetition count"}
			}
			return Token{Type: IDENT, Value: l.input[start:l.position]}
		}
		if strings.HasPrefix(l.input[l.position:], "...") {
			l.position += 3
			if !l.delimited() {
				return Token{Type: INVALID, Value: "expected delimiter after ..."}
			}
			return Token{Type: IDENT, Value: "..."}
		}
		if l.position+1 < len(l.input) && isDigit(l.input[l.position+1]) {
			return l.getNumber()
		}
		l.position++
		if l.position < len(l.input) && isSymbol(l.input[l.position]) {
			return Token{Type: INVALID, Value: "expected delimiter after dot"}
		}
		return Token{Type: DOT, Value: "."}
	case '#':
		if strings.HasPrefix(l.input[l.position:], "#'") {
			l.position += 2
			return Token{Type: SYNTAX, Value: "#'"}
		}
		for _, option := range []string{"#:when", "#:do"} {
			if strings.HasPrefix(l.input[l.position:], option) {
				l.position += len(option)
				if !l.delimited() {
					return Token{Type: INVALID, Value: "expected delimiter after " + option}
				}
				return Token{Type: IDENT, Value: option}
			}
		}
		if l.position+1 < len(l.input) && strings.ContainsRune("eEiIbBoOdDxX", rune(l.input[l.position+1])) {
			return l.getNumber()
		}
		if strings.HasPrefix(l.input[l.position:], "#\\") {
			return l.characterToken()
		}
		if l.position+1 < len(l.input) && strings.ContainsRune("tTfF", rune(l.input[l.position+1])) {
			l.position += 2
			if !l.delimited() {
				return Token{Type: INVALID, Value: "invalid boolean literal"}
			}
			return Token{Type: BOOLEAN, Value: strings.ToLower(l.input[l.position-1 : l.position])}
		}
		if l.position+1 < len(l.input) && l.input[l.position+1] == '(' {
			l.position += 2
			return Token{Type: VECTOR, Value: "#("}
		}
	case ':':
		l.position++
		return Token{Type: IDENT, Value: ":"}
	case '[':
		l.position++
		return Token{Type: LPAREN, Value: "["}
	case ']':
		l.position++
		return Token{Type: RPAREN, Value: "]"}
	case '(':
		l.position++
		return Token{Type: LPAREN, Value: "("}
	case ')':
		l.position++
		return Token{Type: RPAREN, Value: ")"}
	case '\'':
		l.position++
		return Token{Type: QUOTE, Value: "'"}
	case '"':
		return l.getDelimited(STRING)
	case '|':
		return l.getDelimited(IDENT)
	case '`':
		l.position++
		return Token{Type: QUASIQUOTE, Value: "`"}
	case ',':
		l.position++
		if l.position < len(l.input) && l.input[l.position] == '@' {
			l.position++
			return Token{Type: SPLICE, Value: ",@"}
		}
		return Token{Type: UNQUOTE, Value: ","}
	}
	if strings.HasPrefix(l.input[l.position:], "->") {
		l.position += 2
		if !l.delimited() {
			return Token{Type: INVALID, Value: "expected delimiter after ->"}
		}
		return Token{Type: IDENT, Value: "->"}
	}
	if (ch == '-' || ch == '+') && l.position+1 < len(l.input) {
		next := l.input[l.position+1]
		if isDigit(next) || next == '.' || next == 'i' || next == 'I' {
			return l.getNumber()
		}
	}
	if isOperator(ch) {
		l.position++
		return Token{Type: IDENT, Value: string(ch)}
	} else if isDigit(ch) {
		return l.getNumber()
	} else if isLetter(ch) {
		return l.getOp()
	}
	return Token{Type: INVALID, Value: fmt.Sprintf("unexpected character %q", ch)}
}

func (l *Lexer) GetToken() []Token {
	l.position = 0
	var tokens []Token
	line, col, offset := 1, 1, 0
	for {
		l.skipWhitespace()
		for _, r := range l.input[offset:l.position] {
			if r == '\n' {
				line++
				col = 1
			} else {
				col++
			}
		}
		offset = l.position
		token := l.nextToken()
		token.Span = SourceSpan{File: l.file, Line: line, Column: col, Offset: offset, Length: l.position - offset}
		tokens = append(tokens, token)
		if token.Type == EOF || token.Type == INVALID {
			return tokens
		}
	}
}

func (p *Parser) Parse() (Expr, error) {
	start := p.position
	parent := p.locations
	quoted := start < len(p.tokens) && (p.tokens[start].Type == SYNTAX ||
		(p.tokens[start].Type == LPAREN && p.tokens[start].Value == "(" && start+1 < len(p.tokens) &&
			p.tokens[start+1].Type == IDENT && p.tokens[start+1].Value == "syntax"))
	if quoted || parent != nil {
		p.locations = new([]*Origin)
	}
	v, err := p.parseDatum()
	locations := p.locations
	p.locations = parent
	pair, list := v.(*Pair)
	if err == nil && (list || parent != nil) {
		span := p.tokens[start].Span
		end := p.tokens[p.position-1].Span
		span.Length = end.Offset + end.Length - span.Offset
		var children []*Origin
		if locations != nil {
			children = *locations
		}
		if quoted && len(children) > 0 {
			children = children[len(children)-1].children
		}
		o := &Origin{Span: span, children: children}
		if list {
			pair.origin = o
		}
		if parent != nil {
			*parent = append(*parent, o)
		}
	}
	return v, err
}

func (p *Parser) parseDatum() (Expr, error) {
	if p.position >= len(p.tokens) {
		return nil, fmt.Errorf("no tokens to parse")
	}
	switch x := p.tokens[p.position]; x.Type {
	case INVALID:
		return nil, fmt.Errorf("lexer: %s", x.Value)
	case CHARACTER:
		p.position++
		return Character([]rune(x.Value)[0]), nil
	case BOOLEAN:
		p.position++
		return Boolean(x.Value == "t"), nil
	case NUMBER:
		p.position++
		res, err := parseNumber(x.Value, 10)
		if err != nil {
			return nil, err
		}
		return res, nil
	case IDENT:
		p.position++
		return Symbol{content: x.Value}, nil
	case SYNTAX, QUOTE, QUASIQUOTE, UNQUOTE, SPLICE:
		p.position++
		if p.position >= len(p.tokens) || p.tokens[p.position].Type == EOF {
			return nil, fmt.Errorf("expected expression after %s", x.Value)
		}
		content, err := p.Parse()
		if err != nil {
			return nil, err
		}
		names := [...]string{SYNTAX: "syntax", QUOTE: "quote", QUASIQUOTE: "quasiquote", UNQUOTE: "unquote", SPLICE: "unquote-splicing"}
		return makeList(Symbol{content: names[x.Type]}, content), nil
	case STRING:
		p.position++
		return newString(x.Value), nil
	case VECTOR, LPAREN:
		p.position++
		var res []Expr
		for {
			y := p.tokens[p.position]
			if y.Type == RPAREN {
				if (x.Value == "[") != (y.Value == "]") {
					return nil, fmt.Errorf("mismatched delimiter %s", y.Value)
				}
				break
			}
			if y.Type == DOT {
				if x.Value == "[" || x.Type == VECTOR || len(res) == 0 {
					return nil, fmt.Errorf("unexpected dot")
				}
				p.position++
				tail, err := p.Parse()
				if err != nil {
					return nil, err
				}
				if tail == nil || p.position >= len(p.tokens) || p.tokens[p.position].Type != RPAREN || p.tokens[p.position].Value == "]" {
					return nil, fmt.Errorf("expected exactly one expression after dot")
				}
				p.position++
				return prepend(res, tail), nil
			}
			if y.Type == EOF {
				return nil, fmt.Errorf("unbalanced parentheses: ( is not closed")
			}
			t, err := p.Parse()
			if err != nil {
				return nil, err
			}
			res = append(res, t)
		}
		p.position++
		if x.Value == "[" {
			return &pattern{res}, nil
		}
		if x.Type == VECTOR {
			return &Vector{res}, nil
		}
		return makeList(res...), nil
	case EOF:
		p.position++
		return nil, nil
	default:
		return nil, fmt.Errorf("unexpected token %q", x.Value)
	}
}

func (p *Parser) ParseSequence() ([]Expr, error) {
	p.position = 0
	l := len(p.tokens)
	res := []Expr{}
	for p.position < l {
		t, err := p.Parse()
		if err != nil {
			return nil, err
		}
		if t != nil {
			res = append(res, t)
		}
	}
	return res, nil
}

// A sharp literal must consume a whole token.
func (l *Lexer) delimited() bool {
	return l.position >= len(l.input) || tokenDelimiter(l.input[l.position])
}

func tokenDelimiter(ch byte) bool {
	return strings.ContainsRune(" ()[]\t\n\r;\"'`,", rune(ch))
}

// topLevelForm returns source, including reader prefixes and internal comments.
// Both cursor and token spans use UTF-8 byte offsets. Stop at the matching
// datum so unfinished code further down the buffer cannot block evaluation.
func topLevelForm(source string, cursor int) (string, error) {
	lexer := Lexer{input: source}
	p := Parser{tokens: lexer.GetToken()}
	for p.position < len(p.tokens) && p.tokens[p.position].Type != EOF {
		start := p.tokens[p.position].Span.Offset
		if cursor < start {
			break
		}
		if _, err := p.Parse(); err != nil {
			return "", err
		}
		last := p.tokens[p.position-1].Span
		end := last.Offset + last.Length
		// At a shared boundary prefer the form starting at the cursor.
		if cursor < end || cursor == end && (p.position == len(p.tokens) ||
			p.tokens[p.position].Type == EOF || p.tokens[p.position].Span.Offset > end) {
			return source[start:end], nil
		}
	}
	return "", fmt.Errorf("place the cursor inside a top-level expression or select code")
}
