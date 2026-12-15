# Repository Guidelines

## Project Structure & Module Organization

Calculator implements a subset of Scheme with mathematical extensions. The Go interpreter lives in a single `main` package at the repository root.

- `parse.go` tokenizes and parses source text. `types.go` defines expressions, numeric types, and environments.
- `eval.go` implements evaluation, lazy arguments, and built-ins. Start with `InitEnvironment` when adding a primitive.
- `core.go` connects parsing, evaluation, and printing. Both the CLI (`main.go`) and browser entry point (`main_wasm.go`) use it.
- `interperter_lazy.rkt` contains a separate Racket implementation. Git ignores local web assets in `static/` and `static_tiny/`.

## Build, Test, and Development Commands

Use Go 1.25.7 or later, as specified in `go.mod`. Run commands from the repository root.

- `go build -o calculator .` builds the native CLI.
- `go run . -e '(+ 2 3)'` evaluates an expression and prints `5`.
- `go run . -r` starts the REPL. Enter `'exit` to quit.
- `go test ./...` runs the full test suite.
- `GOOS=js GOARCH=wasm go build -o calculator.wasm .` builds the browser module.

## Coding Style & Naming Conventions

Use tabs for Go indentation and run `gofmt` on changed files. Use PascalCase for exported names such as `EvalSequence` and camelCase for internal helpers such as `forceIt`. Keep platform-specific code behind the existing build tags.

## Testing Guidelines

Add tests to `calculator_test.go` using Go’s `testing` package. Follow the `TestParse...` and `TestEval...` naming patterns. Prefer table-driven cases for related expressions. Use `mustEval` to check printed results and `mustError` to match error substrings.

Run `go test -run '^TestEvalArithmetic$' .` to isolate arithmetic cases. Include a regression case for each bug fix. The repository sets no minimum coverage threshold.

## Commit & Pull Request Guidelines

Follow the short, lowercase, verb-led subjects common in Git history, such as `add support for &rest arg`. In pull requests, describe the behavior change, link relevant issues, and list the checks you ran. For interpreter changes, include a sample expression and its expected result.
