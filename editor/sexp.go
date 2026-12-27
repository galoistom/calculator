package editor

import (
	"errors"
	"unicode/utf8"
)

var (
	errUnbalancedParens = errors.New("Scan error: Unbalanced parentheses")
	errPrematureEnd     = errors.New("Scan error: Containing expression ends prematurely")
	errUnterminatedStr  = errors.New("Scan error: Unterminated string")
)

func isSexpSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

func isSexpOpen(b byte) bool {
	return b == '(' || b == '[' || b == '{'
}

func isSexpClose(b byte) bool {
	return b == ')' || b == ']' || b == '}'
}

func matchingCloseByte(open byte) byte {
	switch open {
	case '(':
		return ')'
	case '[':
		return ']'
	case '{':
		return '}'
	default:
		return 0
	}
}

func isSexpPrefix(b byte) bool {
	return b == '\'' || b == '`' || b == ','
}

func isSexpDelim(b byte) bool {
	return isSexpSpace(b) || isSexpOpen(b) || isSexpClose(b) || b == '"' || b == ';'
}

// skipStringForward scans from the opening '"' at start and returns the index
// immediately after the closing '"', or -1 if unterminated.
func skipStringForward(text string, start int) int {
	n := len(text)
	i := start + 1
	for i < n {
		b := text[i]
		if b == '\\' {
			i += 2
			continue
		}
		if b == '"' {
			return i + 1
		}
		i++
	}
	return -1
}

// skipBlockCommentForward scans from "#|" at start and returns the index
// immediately after the matching "|#", supporting nested #|...|# comments.
func skipBlockCommentForward(text string, start int) int {
	n := len(text)
	depth := 1
	i := start + 2
	for i+1 < n {
		if text[i] == '#' && text[i+1] == '|' {
			depth++
			i += 2
			continue
		}
		if text[i] == '|' && text[i+1] == '#' {
			depth--
			i += 2
			if depth == 0 {
				return i
			}
			continue
		}
		i++
	}
	return n
}

// skipLineCommentForward scans from ';' at start to the end of the line.
func skipLineCommentForward(text string, start int) int {
	n := len(text)
	i := start + 1
	for i < n && text[i] != '\n' {
		i++
	}
	return i
}

// skipCharLiteralForward scans from "#\" at start across the escaped character
// and any trailing identifier characters (e.g. "#\(", "#\space").
func skipCharLiteralForward(text string, start int) int {
	n := len(text)
	i := start + 2
	if i >= n {
		return n
	}
	_, sz := utf8.DecodeRuneInString(text[i:])
	if sz <= 0 {
		sz = 1
	}
	i += sz
	for i < n && !isSexpDelim(text[i]) {
		i++
	}
	return i
}

func skipSexpPrefixForward(text string, i int) int {
	n := len(text)
	for i < n {
		b := text[i]
		if isSexpPrefix(b) {
			i++
			if b == ',' && i < n && text[i] == '@' {
				i++
			}
			continue
		}
		if b == '#' && i+1 < n {
			next := text[i+1]
			if next == '\'' || isSexpOpen(next) {
				i++
				if next == '\'' {
					i++
				}
				continue
			}
		}
		break
	}
	return i
}

// ForwardSexp returns the byte offset immediately after the S-expression
// following point, skipping leading whitespace, comments, and prefix tokens.
func ForwardSexp(text string, point int) (int, error) {
	n := len(text)
	if point < 0 {
		point = 0
	}
	if point > n {
		point = n
	}

	i := point
	for i < n {
		b := text[i]
		if isSexpSpace(b) {
			i++
			continue
		}
		if b == ';' {
			i = skipLineCommentForward(text, i)
			continue
		}
		if b == '#' && i+1 < n && text[i+1] == '|' {
			i = skipBlockCommentForward(text, i)
			continue
		}
		break
	}
	if i >= n {
		return n, nil
	}
	if isSexpClose(text[i]) {
		return point, errPrematureEnd
	}

	// Skip prefix characters (e.g. ', `, ,, ,@, #', # before (...)).
	i = skipSexpPrefixForward(text, i)
	if i >= n {
		return n, nil
	}
	if isSexpClose(text[i]) {
		return point, errPrematureEnd
	}

	b := text[i]
	if isSexpOpen(b) {
		stack := []byte{matchingCloseByte(b)}
		i++
		for i < n && len(stack) > 0 {
			c := text[i]
			if c == '"' {
				next := skipStringForward(text, i)
				if next < 0 {
					return point, errUnterminatedStr
				}
				i = next
				continue
			}
			if c == ';' {
				i = skipLineCommentForward(text, i)
				continue
			}
			if c == '#' && i+1 < n {
				if text[i+1] == '|' {
					i = skipBlockCommentForward(text, i)
					continue
				}
				if text[i+1] == '\\' {
					i = skipCharLiteralForward(text, i)
					continue
				}
			}
			if isSexpOpen(c) {
				stack = append(stack, matchingCloseByte(c))
				i++
				continue
			}
			if isSexpClose(c) {
				if stack[len(stack)-1] != c {
					return point, errUnbalancedParens
				}
				stack = stack[:len(stack)-1]
				i++
				continue
			}
			i++
		}
		if len(stack) > 0 {
			return point, errUnbalancedParens
		}
		return i, nil
	}

	if b == '"' {
		next := skipStringForward(text, i)
		if next < 0 {
			return point, errUnterminatedStr
		}
		return next, nil
	}

	if b == '#' && i+1 < n && text[i+1] == '\\' {
		return skipCharLiteralForward(text, i), nil
	}

	for i < n && !isSexpDelim(text[i]) {
		i++
	}
	return i, nil
}

// BackwardSexp returns the byte offset of the start of the S-expression
// preceding point (including any attached prefix tokens like ', `, ,, ,@).
func BackwardSexp(text string, point int) (int, error) {
	n := len(text)
	if point < 0 {
		point = 0
	}
	if point > n {
		point = n
	}
	if point == 0 {
		return 0, nil
	}

	type parenFrame struct {
		start         int
		expectedClose byte
		lastSexpStart int
	}
	// Root frame tracks top-level sexps before point.
	frames := []parenFrame{{start: 0, expectedClose: 0, lastSexpStart: -1}}
	setLast := func(pos int) {
		frames[len(frames)-1].lastSexpStart = pos
	}

	i := 0
	pendingPrefix := -1
	for i < point {
		b := text[i]
		if isSexpSpace(b) {
			pendingPrefix = -1
			i++
			continue
		}
		if b == ';' {
			pendingPrefix = -1
			i = skipLineCommentForward(text, i)
			continue
		}
		if b == '#' && i+1 < n && text[i+1] == '|' {
			pendingPrefix = -1
			i = skipBlockCommentForward(text, i)
			continue
		}
		if isSexpPrefix(b) {
			if pendingPrefix < 0 {
				pendingPrefix = i
			}
			i++
			if b == ',' && i < point && text[i] == '@' {
				i++
			}
			continue
		}
		if b == '#' && i+1 < n && (text[i+1] == '\'' || isSexpOpen(text[i+1])) {
			if pendingPrefix < 0 {
				pendingPrefix = i
			}
			i++
			if text[i] == '\'' {
				i++
			}
			continue
		}

		exprStart := i
		if pendingPrefix >= 0 {
			exprStart = pendingPrefix
			pendingPrefix = -1
		}

		if isSexpOpen(b) {
			frames = append(frames, parenFrame{
				start:         exprStart,
				expectedClose: matchingCloseByte(b),
				lastSexpStart: -1,
			})
			i++
			continue
		}
		if isSexpClose(b) {
			if len(frames) <= 1 {
				// Unmatched closing delimiter at top level: treat as a single token.
				setLast(exprStart)
				i++
				continue
			}
			top := frames[len(frames)-1]
			if top.expectedClose != b {
				return point, errUnbalancedParens
			}
			frames = frames[:len(frames)-1]
			setLast(top.start)
			i++
			continue
		}
		if b == '"' {
			next := skipStringForward(text, i)
			if next < 0 {
				// Unterminated string reaching past point: jump to string start.
				return exprStart, nil
			}
			if next > point {
				// Point is inside the string literal; step back to its start.
				return exprStart, nil
			}
			setLast(exprStart)
			i = next
			continue
		}
		if b == '#' && i+1 < n && text[i+1] == '\\' {
			next := skipCharLiteralForward(text, i)
			if next >= point {
				return exprStart, nil
			}
			setLast(exprStart)
			i = next
			continue
		}

		// Atom / symbol / number.
		for i < point && !isSexpDelim(text[i]) {
			i++
		}
		setLast(exprStart)
	}

	top := frames[len(frames)-1]
	if top.lastSexpStart >= 0 {
		return top.lastSexpStart, nil
	}
	if len(frames) > 1 {
		return point, errPrematureEnd
	}
	return 0, nil
}
