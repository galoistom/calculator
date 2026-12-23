//go:build !js || !wasm

package scheme

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// TypedCLI executes the --check or --typed CLI mode.
func TypedCLI(args []string, env *Environment, stdin io.Reader, stdout, stderr io.Writer) error {
	return typedCLI(args, env, stdin, stdout, stderr)
}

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
	result, err := run(typedSourceStep(file, source, env, session, execute))
	if err != nil || result == nil {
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
