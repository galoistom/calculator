package main

import (
	"fmt"
	"io"
	"os"
)

var environment *Environment
var show bool
var output io.Writer = os.Stdout

func process(code string) (Expr, error) { return processIn(code, environment) }

func processIn(code string, env *Environment) (Expr, error) {
	l := Lexer{input: code}
	p := Parser{tokens: l.GetToken(), position: 0}
	exp, err := p.ParseSequence()
	if err != nil {
		return nil, err
	}
	res, err := EvalSequence(exp, env)
	if err != nil {
		return nil, err
	}
	return forceValue(res)
}

func Process(code string) (Expr, error) {
	res, err := process(code)
	if err != nil {
		return nil, err
	}
	if res != nil {
		text, err := formatValue(res)
		if err != nil {
			return nil, err
		}
		fmt.Fprintln(output, text)
	}
	return res, nil
}

func ReadFile(path string) (string, error) {
	file, err := os.ReadFile(path)
	if err != nil {
		fmt.Println(err)
		return "", err
	}
	return string(file), nil
}
