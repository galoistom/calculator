# Repository Guidelines

## Project Structure & Module Organization

Calculator implements a lazy-argument subset of Scheme with R5RS/Racket-inspired extensions, a gradual Typed Scheme checker, a two-generation bootstrapped Scheme front end (macro expander, Core compiler, type checker, and optimizer), and a browser WebAssembly workspace.

- **Go host (`main` package at repository root)**:
  - Reader, AST, and runtime data: `parse.go`, `reader.go`, `types.go`, `number.go`, `number_io.go`, `numeric_math.go`, `pair.go`, `vector.go`, `string.go`, `character.go`, `tuple.go`, `promise.go`, `port.go`, `data.go`, `print.go`, `origin.go`.
  - Evaluation machine and core semantics: `trampoline.go` (explicit frame stack, tail calls, step/cancel), `eval.go` (start with `InitEnvironment` when adding a primitive), `apply.go`, `control.go` (`call/cc`, `dynamic-wind`), `environment.go`, `pattern.go`, `quasiquote.go`.
  - Macros, syntax objects, and phases: `syntax.go`, `syntax_object.go`, `rules.go`, `syntax_case.go`, `phase.go`, `expand.go`, `expander.go`.
  - Compiler host, optimizer, and bootstrap: `lower.go`, `core_analysis.go`, `core_scope.go`, `core_template.go`, `optimizer.go`, `bootstrap.go`, `stdlib.go`.
  - Typed Scheme host layer: `typed_syntax.go`, `type_scope.go`, `typed_match.go`, `typed_source.go`, `type_library.go`, `boundary.go`, `typed_cli.go`.
  - Entry points and inspection: `core.go`, `main.go` (`!js || !wasm`), `main_wasm.go` (`js && wasm`), `inspector.go`, `expand_tree.go`, `ready_linux.go`, `ready_other.go`.
- **Embedded Scheme modules (`stdlib/`, embedded via `//go:embed` in `stdlib.go`)**:
  - Library and syntax: `base.scm`, `list.scm`, `functional.scm`, `number.scm`, `control.scm`, `match.scm`, `stream.scm`, `syntax.scm`.
  - Front end and optimizer: `compiler.scm`, `optimizer.scm`.
  - Type system: `stdlib/types/` (`base.scm`, `subtype.scm`, `unify.scm`, `numeric.scm`, `collections.scm`, `occurrence.scm`, `aliases.scm`, `match.scm`, `infer.scm`).
  - Hygienic macro expander: `stdlib/expander/` (`pattern.scm`, `matcher.scm`, `template.scm`, `expand.scm`).
  - Closed module signatures for checked bootstrap: `stdlib/interfaces.scm`.
- **Web workspace (`web/`)**: CodeMirror 6 split editor, Worker-backed interruptible WASM REPL, live type diagnostics, and Inspector (`app.mjs`, `editor.mjs`, `inspector.mjs`, `document.mjs`, `layout.mjs`, `worker.mjs`, `runtime.mjs`, `build.sh`, and Playwright suite `test.mjs`). Generated bundle and WASM outputs go to `web/dist/` (gitignored).
- **Docs, examples, and other files**: `docs/type-system-roadmap.org` (Typed Scheme and bootstrap roadmap), `examples/` (`desugar.scm`, `tree.scm`, `syntax-case.scm`, `phases.scm`), and `interperter_lazy.rkt` (separate Racket prototype). `.gitignore` ignores `*.scm` by default outside `stdlib/` and the whitelisted `examples/`, as well as `static/`, `static_tiny/`, `web/node_modules/`, and `web/dist/`.

## Build, Run, and Development Commands

Use Go 1.25.7 or later, as specified in `go.mod`. Run Go commands from the repository root.

- `go build -o calculator .` builds the native CLI.
- `go run . -e '(+ 2 3)'` evaluates an expression and prints `5`.
- `go run . -f examples/tree.scm` runs a Scheme file.
- `go run . -r` starts the REPL. Enter `'exit` to quit.
- Typed, optimizer, and bootstrap modes:
  - `go run . --check -f examples/tree.scm` infers and checks types without executing runtime code.
  - `go run . --typed -f examples/tree.scm` type-checks, inserts boundary checks, and runs the program.
  - `go run . --typed --opt -f examples/syntax-case.scm` enables the optional Scheme optimizer after checking.
  - `go run . --bootstrap` builds and verifies two checked generations of the expander, compiler, checker, and optimizer (prefix `--bootstrap` before `--typed`, `--check`, or `--opt` to run on generation 2).
- `go test ./...` and `go vet ./...` run the Go test suite and static checks.
- Browser WASM build: `GOOS=js GOARCH=wasm go build -o web/dist/calc.wasm .` or `cd web && npm run build`.
- Web end-to-end tests: `cd web && npm test` (builds the bundle and WASM module, then runs `node test.mjs` via Playwright; first-time setup requires `npx playwright install chromium --only-shell`).

## Scheme Module & Bootstrap Rules

- Load order is explicit: update `loadLibrary` in `stdlib.go`, `typeSources` in `type_library.go`, or `expanderSources` in `expander.go` when adding or reordering embedded `.scm` files.
- Keep `stdlib/interfaces.scm` updated whenever adding, removing, or changing signatures of top-level bindings or recursive local helpers (`owner/local`) in `stdlib/compiler.scm` or `stdlib/types/*.scm`. Keep seed `.scm` sources runnable without inline type annotations.
- Do not weaken bootstrap checks; verify changes with `go test -run '^TestCompilerBootstrap' -count=1 -v .`.

## Coding Style & Naming Conventions

- **Go**: Use tabs for indentation and run `gofmt` on changed files. Use PascalCase for exported names such as `EvalSequence` and camelCase for internal helpers such as `forceIt`. Keep platform-specific code behind existing build tags (`!js || !wasm`, `js && wasm`, `linux` / `!linux`).
- **Scheme**: Remember ordinary procedure arguments are lazy and only `#f` is false; force accumulators and values explicitly where needed before side effects or in tight loops.

## Testing Guidelines

- Go tests live in `calculator_test.go` (`TestParse...`, `TestEval...`, `TestCompilerBootstrap...`, using `mustEval` and `mustError`), `typed_cli_test.go`, and `ready_linux_test.go`. Prefer table-driven cases for related expressions and include regression cases (positive, negative, and dynamic-compatibility checks where relevant).
- Targeted test examples: `go test -run '^TestEvalArithmetic$' .` and `go test -run '^TestCompilerBootstrap' -count=1 -v .`.
- After modifying the reader, runtime, or bootstrap pipeline, also verify with `go test -race ./...` and `GOOS=js GOARCH=wasm go build ./...`.
- After modifying `web/` or `main_wasm.go`, run `cd web && npm test` (or `npm run build` if Playwright browsers are unavailable).

## Commit & Pull Request Guidelines

Follow the short, lowercase, verb-led subjects common in Git history, such as `add support for &rest arg`. In pull requests, describe the behavior change, link relevant issues, and list the checks you ran. For interpreter or type-system changes, include a sample expression and its expected result.
