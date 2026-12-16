//go:build !js || !wasm

package main

import (
	"fmt"
	"os"
)

func main() {
	show = true
	var err error
	environment, err = InitEnvironment()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if len(os.Args) > 1 && os.Args[1] == "--bootstrap" {
		if err := bootstrapTyped(environment, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Args = append([]string{os.Args[0]}, os.Args[2:]...)
		if len(os.Args) == 1 {
			return
		}
	}
	if len(os.Args) > 1 && (os.Args[1] == "--check" || os.Args[1] == "--typed") {
		if err := typedCLI(os.Args[1:], environment, os.Stdin, os.Stdout, os.Stderr); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	input := getExpression()
	if input == "" {
		return
	}
	if os.Args[1] == "-f" || os.Args[1] == "--file" {
		_, err = processFile(os.Args[2], input)
	} else {
		_, err = Process(input)
	}
	if err != nil {
		fmt.Println(err)
		return
	}
}

func getExpression() string {
	input := ""
	var err error
	if len(os.Args) <= 1 {
		fmt.Println("usage: calculator [option] <code>\n",
			"        -r/--repl to enter repl\n",
			"        -f/--file to read code from file\n",
			"        -e/--eval to read from arguments\n",
			"        --check or --typed before -e, -f or -r\n",
			"        --bootstrap first builds two checked generations")
		return ""
	}
	switch os.Args[1] {
	case "--file", "-f":
		filepath := os.Args[2]
		input, err = ReadFile(filepath)
		if err != nil {
			fmt.Println(err)
			return ""
		}
		show = false
	case "--eval", "-e":
		input = os.Args[2]
	case "--repl", "-r":
		input = "(displayln \"type 'exit to exit\") (define (foldr func init l) (if (null? l) init (func (car l) (foldr func init (cdr l))))) (let loop () (let ((x (readline))) (if (or (eof-object? x) (eq? x 'exit)) (displayln \"good bye!\")(loop))))"
	default:
		fmt.Println("usage: calculator [option] <code>\n",
			"        -r/--repl to enter repl\n",
			"        -f/--file to read code from file\n",
			"        -e/--eval to read from arguments\n",
			"        --check or --typed before -e, -f or -r\n",
			"        --bootstrap first builds two checked generations")
		return ""
	}
	return input
}
