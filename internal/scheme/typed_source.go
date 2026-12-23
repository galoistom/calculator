package scheme

import (
	"errors"
	"fmt"
	"strings"
)

var errIncompleteInput = errors.New("incomplete expression or signature")

func typedSourceStep(file, source string, env *Environment, session *typeSession, execute bool) evalStep {
	lexer := Lexer{input: source, file: file}
	parser := Parser{tokens: lexer.GetToken()}
	forms, err := parser.ParseSequence()
	if err != nil {
		if session != nil && strings.Contains(err.Error(), "is not closed") {
			return finish(nil, errIncompleteInput)
		}
		return finish(nil, fmt.Errorf("%s: %w", file, err))
	}
	if len(forms) == 0 {
		return finish(nil, nil)
	}
	if session != nil {
		if p, ok := forms[len(forms)-1].(*Pair); ok && named(p.car, ":") {
			if row, err := unpack(p.cdr); err == nil && len(row) == 2 {
				return finish(nil, errIncompleteInput)
			}
		}
	}
	code := forms[0]
	if len(forms) > 1 {
		code = &Pair{car: Symbol{content: "begin"}, cdr: makeList(forms...)}
	}
	return env.parent.compiler.typedStep(code, env, nil, session, execute)
}
