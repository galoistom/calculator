package scheme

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

func sourceStep(code string, env *Environment) evalStep { return fileStep("<input>", code, env) }
func fileStep(file, code string, env *Environment) evalStep {
	lexer := Lexer{input: code, file: file}
	parser := Parser{tokens: lexer.GetToken()}
	exprs, err := parser.ParseSequence()
	if err != nil {
		return finish(nil, err)
	}
	if env.parent != nil && env.parent.compiler != nil && env.parent.compiler.opt && len(exprs) != 0 {
		return env.parent.compiler.optimizedSequence(exprs, env)
	}
	return tailSequence(exprs, env)
}

func Process(code string) (Expr, error) {
	return processFile("<input>", code)
}
func processFile(file, code string) (Expr, error) {
	res, err := run(await("result", fileStep(file, code, environment), returned))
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

func processVMFile(file, code string) (Expr, error) {
	chunk, err := CompileSource(file, code, environment)
	if err != nil {
		return nil, err
	}
	res, err := NewVM(chunk, environment).Run()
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
