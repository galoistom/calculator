package main

import (
	"fmt"
	"io"
	"os"
)

var environment *Environment
var show bool
var output io.Writer = os.Stdout

func process(code string) (Expr, error) {
	return run(await("result", sourceStep(code, environment), returned))
}

func sourceStep(code string, env *Environment) evalStep {
	lexer := Lexer{input: code}
	parser := Parser{tokens: lexer.GetToken()}
	exprs, err := parser.ParseSequence()
	if err != nil {
		return finish(nil, err)
	}
	return tailSequence(exprs, env)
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
