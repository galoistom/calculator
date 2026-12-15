//go:build !js || !wasm

package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

var errIncompleteInput = errors.New("incomplete expression or signature")

func typedCLI(args []string, env *Environment, in io.Reader, out, diagnostics io.Writer) error {
	execute := args[0] == "--typed"
	args = args[1:]
	if len(args) == 1 && (args[0] == "-r" || args[0] == "--repl") {
		session := new(typeSession)
		scanner := bufio.NewScanner(in)
		var pending strings.Builder
		for scanner.Scan() {
			line := scanner.Text()
			if pending.Len() == 0 && strings.TrimSpace(line) == "'exit" {
				return nil
			}
			pending.WriteString(line + "\n")
			err := typedSource("<repl>", pending.String(), env, session, execute, out)
			if errors.Is(err, errIncompleteInput) {
				continue
			}
			pending.Reset()
			if err != nil {
				fmt.Fprintln(diagnostics, err)
			}
		}
		if err := scanner.Err(); err != nil {
			return err
		}
		if pending.Len() != 0 {
			return errIncompleteInput
		}
		return nil
	}
	if len(args) == 1 {
		args = []string{"-f", args[0]}
	}
	if len(args) != 2 {
		return fmt.Errorf("expected -e CODE, -f FILE or -r")
	}
	switch args[0] {
	case "-e", "--eval":
		return typedSource("<input>", args[1], env, nil, execute, out)
	case "-f", "--file":
		data, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		return typedSource(args[1], string(data), env, nil, execute, out)
	default:
		return fmt.Errorf("unknown option %s", args[0])
	}
}

func typedSource(file, source string, env *Environment, session *typeSession, execute bool, out io.Writer) error {
	lexer := Lexer{input: source, file: file}
	parser := Parser{tokens: lexer.GetToken()}
	forms, err := parser.ParseSequence()
	if err != nil {
		if session != nil && strings.Contains(err.Error(), "is not closed") {
			return errIncompleteInput
		}
		return fmt.Errorf("%s: %w", file, err)
	}
	if len(forms) == 0 {
		return nil
	}
	if session != nil {
		if p, ok := forms[len(forms)-1].(*Pair); ok && named(p.car, ":") {
			if row, err := unpack(p.cdr); err == nil && len(row) == 2 {
				return errIncompleteInput
			}
		}
	}
	code := forms[0]
	if len(forms) > 1 {
		code = &Pair{car: Symbol{content: "begin"}, cdr: makeList(forms...)}
	}
	result, err := run(env.parent.compiler.typedStep(code, env, nil, session, execute))
	if err != nil {
		return err
	}
	mode := writeMode
	if execute {
		mode = replMode
	}
	text, err := render(result, mode)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, text)
	return err
}
