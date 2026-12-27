package scheme

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
)

// NewSymbol constructs a Symbol value.
func NewSymbol(name string) Symbol {
	return Symbol{content: name}
}

// Name returns the symbol identifier text.
func (s Symbol) Name() string {
	return s.content
}

// NewString constructs a Scheme string expression.
func NewString(s string) *String {
	return newString(s)
}

// Chars returns the rune slice backing a Scheme string.
func (s *String) Chars() []rune {
	return s.chars
}

// Text returns the Go string contents of a Scheme string.
func (s *String) Text() string {
	return string(s.chars)
}

// Cons constructs a new Pair cell.
func Cons(car, cdr Expr) *Pair {
	return &Pair{car: car, cdr: cdr}
}

// Car returns the first element of a Pair.
func (p *Pair) Car() Expr {
	return p.car
}

// Cdr returns the second element of a Pair.
func (p *Pair) Cdr() Expr {
	return p.cdr
}

// MakeList constructs a proper Scheme list from elems.
func MakeList(elems ...Expr) Expr {
	return makeList(elems...)
}

// Integer constructs an exact integer Number expression.
func Integer(n int) Number {
	return integer(n)
}

// AsInt64 extracts an int64 from an exact integer expression.
func AsInt64(v Expr) (int64, bool) {
	n, ok := v.(Number)
	if !ok {
		return 0, false
	}
	return asInt64(n)
}

// Truth converts a Go boolean to a Scheme Boolean expression.
func Truth(b bool) Boolean {
	return truth(b)
}

// IsTrue reports whether v is truthy according to Scheme semantics.
func IsTrue(v Expr) bool {
	return isTrue(v)
}

// ConstEqual reports whether two constant expressions are equal.
func ConstEqual(a, b Expr) bool {
	return constEqual(a, b)
}

// NewAction constructs a named Go-backed Scheme procedure.
func NewAction(name string, f func([]Expr) (Expr, error)) Action {
	file, line := captureCallerOrigin(2)
	return Action{name: name, arity: -1, file: file, line: line, f: f}
}

// NewActionAt constructs a named Go-backed Scheme procedure with an explicit Go source location.
func NewActionAt(name string, f func([]Expr) (Expr, error), file string, line int) Action {
	return Action{name: name, arity: -1, file: normalizeSourcePath(file), line: line, f: f}
}

// Primitive defines a fixed-arity Go-backed procedure in env.
func Primitive(env *Environment, name string, n int, f func([]Expr) (Expr, error)) {
	file, line := captureCallerOrigin(2)
	primitiveAt(env, name, n, f, file, line)
}

// FormatValue formats a Scheme value for display output.
func FormatValue(v Expr) (string, error) {
	return formatValue(v)
}

// Render formats a Scheme value using writeMode when write is true.
func Render(v Expr, write bool) (string, error) {
	if write {
		return render(v, writeMode)
	}
	return render(v, displayMode)
}

// ParseAll parses all top-level forms from source with file metadata.
func ParseAll(file, source string) ([]Expr, error) {
	lexer := Lexer{input: source, file: file}
	parser := Parser{tokens: lexer.GetToken()}
	var forms []Expr
	for parser.position < len(parser.tokens) {
		form, err := parser.Parse()
		if err != nil {
			return nil, err
		}
		if form != nil {
			forms = append(forms, form)
		}
	}
	return forms, nil
}

// ParseSequenceWithPos parses all forms in source and returns 1-based line/column on error.
func ParseSequenceWithPos(file, source string) ([]Expr, int, int, error) {
	lexer := Lexer{input: source, file: file}
	parser := Parser{tokens: lexer.GetToken()}
	forms, err := parser.ParseSequence()
	if err != nil {
		line, col := 1, 1
		if len(parser.tokens) > 0 {
			pos := parser.tokens[min(parser.position, len(parser.tokens)-1)].Span
			if pos.Line > 0 {
				line = pos.Line
			}
			if pos.Column > 0 {
				col = pos.Column
			}
		}
		return nil, line, col, err
	}
	return forms, 1, 1, nil
}

// Parent returns the enclosing Environment scope.
func (e *Environment) Parent() *Environment {
	if e == nil {
		return nil
	}
	return e.parent
}

// Bindings returns the bindings map for this Environment frame.
func (e *Environment) Bindings() map[string]Expr {
	if e == nil {
		return nil
	}
	return e.bindings
}

// FindCompilerEnv walks parent scopes to find the environment holding the compiler.
func FindCompilerEnv(env *Environment) *Environment {
	for s := env; s != nil; s = s.parent {
		if s.compiler != nil {
			return s
		}
	}
	return nil
}

// HasCompiler reports whether env has an attached compiler.
func (e *Environment) HasCompiler() bool {
	return e != nil && e.compiler != nil
}

// CompilerBootstrapped reports whether the Scheme compiler in env's chain has bootstrapped.
func (e *Environment) CompilerBootstrapped() bool {
	std := FindCompilerEnv(e)
	return std != nil && std.compiler != nil && std.compiler.active.env != nil
}

// TypesLoaded reports whether the Scheme type library in env's chain has been loaded.
func (e *Environment) TypesLoaded() bool {
	std := FindCompilerEnv(e)
	return std != nil && std.compiler != nil && std.compiler.infer != nil && std.compiler.typesEnv != nil
}

// EvalForm evaluates a parsed expression in env.
func EvalForm(form Expr, env *Environment) (Expr, error) {
	return actualValue(form, env)
}

// SetCompilerOpt toggles the Scheme optimizer flag on the compiler in env's chain.
func SetCompilerOpt(env *Environment, opt bool) {
	if std := FindCompilerEnv(env); std != nil && std.compiler != nil {
		std.compiler.opt = opt
	}
}

// TypedCheck runs the Scheme type checker on code in checkEnv using the compiler in stdEnv.
func TypedCheck(stdEnv *Environment, code Expr, checkEnv *Environment) (Expr, error) {
	if stdEnv == nil || stdEnv.compiler == nil {
		return nil, fmt.Errorf("type checker unavailable")
	}
	return run(stdEnv.compiler.typedStep(code, checkEnv, nil, nil, false))
}

// NewEditorSessionEnvironment initializes a Scheme environment with buffered empty input and w as output.
func NewEditorSessionEnvironment(w io.Writer, standard, eagerTypes bool) (*Environment, error) {
	ioState := &ports{
		in:  &Port{reader: bufio.NewReader(strings.NewReader("")), ready: true},
		out: &Port{writer: w},
	}
	return sessionEnvironmentOptions(ioState, standard, eagerTypes)
}

// SessionEnvironmentOptions initializes a Scheme environment with configurable standard library and eager typing.
func SessionEnvironmentOptions(standard, eagerTypes bool) (*Environment, error) {
	return sessionEnvironmentOptions(newPorts(), standard, eagerTypes)
}

// SessionEnvironment initializes a Scheme environment with default ports.
func SessionEnvironment(standard bool) (*Environment, error) {
	return sessionEnvironment(newPorts(), standard)
}

// RunVMClosureBudget invokes a VMClosure with args under a step budget.
func RunVMClosureBudget(c *VMClosure, args []Expr, callerEnv *Environment, budget int, budgetErr error) (Expr, error) {
	env := c.env
	if env == nil {
		env = callerEnv
	}
	vm := &VM{
		chunk:       c.proto.chunk,
		env:         env,
		stack:       make([]vmVal, 64),
		frames:      make([]vmFrame, 32),
		cacheChunk:  c.proto.chunk,
		globalCache: make([]vmGlobalEntry, len(c.proto.chunk.globals)),
	}
	vm.ensureStack(len(args) + c.proto.numLocals + 16)
	vm.stack[0] = vmVal{ref: c}
	for i, arg := range args {
		vm.stack[1+i] = vmValFromExpr(arg)
	}
	vm.sp = 1 + len(args)
	if err := vm.callClosure(c, len(args), false); err != nil {
		return nil, err
	}
	if !vm.RunSteps(budget) {
		vm.Cancel()
		return nil, budgetErr
	}
	return vm.Result()
}

// SetShow toggles printing of evaluation results in Process/processFile.
func SetShow(v bool) {
	show = v
}

// SetOutput redirects interpreter stdout output.
func SetOutput(w io.Writer) {
	output = w
}

// SetEnvironment sets the package-level interpreter environment used by Process/processFile.
func SetEnvironment(env *Environment) {
	environment = env
}

// GetEnvironment returns the package-level interpreter environment.
func GetEnvironment() *Environment {
	return environment
}

// BootstrapTyped runs the two-generation typed bootstrap check.
func BootstrapTyped(env *Environment, stderr io.Writer) error {
	return bootstrapTyped(env, stderr)
}

// ProcessSilent evaluates input without changing show (alias for process).
func ProcessSilent(input string) (Expr, error) {
	return process(input)
}

// ProcessFile evaluates source from a named file path.
func ProcessFile(path, input string) (Expr, error) {
	return processFile(path, input)
}

// ProcessVMFile compiles and runs source from a named file path on the VM.
func ProcessVMFile(path, input string) (Expr, error) {
	return processVMFile(path, input)
}

// Reader returns the underlying buffered reader for an input Port.
func (p *Port) Reader() *bufio.Reader {
	return p.reader
}

// ReadCharacter reads a single Scheme character from r.
func ReadCharacter(r *bufio.Reader, peek bool) (Expr, error) {
	return readCharacter(r, peek)
}

// InspectSource runs static analysis on source for the web/WASM inspector.
func InspectSource(env *Environment, file, source string) (string, map[string]string, error) {
	return inspectSource(env, file, source)
}

// InspectionTree parses formatted inspection output into a tree structure.
func InspectionTree(text string) any {
	return inspectionTree(text)
}

// TopLevelForm extracts the top-level form containing offset.
func TopLevelForm(source string, offset int) (string, error) {
	return topLevelForm(source, offset)
}

// BindingTypes returns formatted type signatures for env and an optional TypeSession.
func BindingTypes(env *Environment, session *TypeSession) map[string]string {
	return bindingTypes(env, session)
}

// DescribeBinding returns the display kind and value summary for a binding.
func DescribeBinding(name string, value Expr) (string, string) {
	return describeBinding(name, value)
}

// IsTypeBinding reports whether value is an internal type binding marker.
func IsTypeBinding(value Expr) bool {
	_, ok := value.(typeBinding)
	return ok
}

// TypeSession holds state for incremental typed REPL sessions (WASM).
type TypeSession = typeSession

// HasScope reports whether the TypeSession has initialized a checking scope.
func (s *TypeSession) HasScope() bool {
	return s != nil && s.scope != nil
}

// Scope returns the TypeSession's checking environment scope.
func (s *TypeSession) Scope() *Environment {
	if s == nil {
		return nil
	}
	return s.scope
}

// EvalStep represents one trampoline step (WASM).
type EvalStep = evalStep

// Err returns any error carried by an EvalStep.
func (s EvalStep) Err() error {
	return s.err
}

// IsIncompleteInputError reports whether err signals incomplete Scheme input.
func IsIncompleteInputError(err error) bool {
	return err == errIncompleteInput
}

// SourceStep prepares an evaluation step for source in env.
func SourceStep(source string, env *Environment) EvalStep {
	return sourceStep(source, env)
}

// TypedSourceStep prepares a typed evaluation step for source in env.
func TypedSourceStep(file, source string, env *Environment, session *TypeSession, runCode bool) EvalStep {
	return typedSourceStep(file, source, env, session, runCode)
}

// NewResultMachine wraps an EvalStep in a resumable Machine.
func NewResultMachine(step EvalStep) *Machine {
	return &Machine{current: await("result", step, returned)}
}

// ReadSourceFile reads a file from the OS filesystem (re-export of os.ReadFile as string).
func ReadSourceFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
