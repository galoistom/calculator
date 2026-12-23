package scheme

import (
	"errors"
	"fmt"
	"math"
	"os"
)

type uninitializedValue struct{}

func (*uninitializedValue) exprNode()     {}
func (*uninitializedValue) Print() string { return "#<uninitialized>" }

var uninitializedSentinel Expr = &uninitializedValue{}

var keywords = map[string]bool{
	"let-values": true, "define-values": true,
	"begin-for-syntax": true, "define-for-syntax": true, "syntax-case": true, "with-syntax": true, "define-syntax": true, "let-syntax": true, "letrec-syntax": true, "syntax-rules": true,
	"syntax": true, "delay": true, "quote": true, "quasiquote": true, "unquote": true, "unquote-splicing": true,
	"set!": true, "define": true, "let": true, "let*": true, "letrec": true, "if": true, "and": true, "or": true,
	"lambda": true, "begin": true, "defmacro": true, "cond": true,
}

func isKeyword(name Symbol) bool {
	return keywords[name.content]
}

func validateParameters(params []Expr) error {
	for i, param := range params {
		if p, ok := param.(*pattern); ok {
			if i > 0 && params[i-1] == (Symbol{content: "&rest"}) {
				return errors.New("rest parameter must be a symbol")
			}
			if err := p.validate(make(map[string]bool)); err != nil {
				return err
			}
			continue
		}
		sym, ok := param.(Symbol)
		if !ok {
			return fmt.Errorf("parameters must be symbols, got %s", Print(param))
		}
		if sym.content == "&rest" && i != len(params)-2 {
			return errors.New("&rest must be followed by exactly one final parameter")
		}
	}
	return nil
}

func bindParameters(parameters, args []Expr) ([]Expr, []Expr, error) {
	n := len(parameters)
	rest := n >= 2 && parameters[n-2] == (Symbol{content: "&rest"})
	if rest {
		n -= 2
	}
	if len(args) < n {
		return nil, nil, fmt.Errorf("too few arguments: expected at least %d, got %d", n, len(args))
	}
	if rest {
		// Keep raw macro arguments and delayed procedure arguments intact.
		vars := append(parameters[:n:n], parameters[n+1])
		vals := append(args[:n:n], makeList(args[n:]...))
		return vars, vals, nil
	}
	if len(args) != n {
		return nil, nil, fmt.Errorf("wrong number of arguments: expected %d, got %d", n, len(args))
	}
	return parameters, args, nil
}

func InitEnvironment() (*Environment, error) { return initEnvironment(newPorts()) }

func primitiveEnvironment(ioState *ports) *Environment {
	constants := NewEnvironment(nil)
	constants.Define("null", Nil{})
	constants.Define("true", Boolean(true))
	constants.Define("false", Boolean(false))
	constants.Define("Pi", Number{z: math.Pi})
	constants.Define("E", Number{z: math.E})

	var primitiveAction = map[string]Action{
		"make-hash": {name: "make-hash",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 0 {
					return &Hash{make(map[string]Expr)}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of make-hash, need 0, get %d", len(args))
			}},
		"exit": {name: "exit",
			f: func(args []Expr) (Expr, error) {
				fmt.Println("Exited")
				os.Exit(0)
				return nil, nil
			}},
		"number?": {name: "number?",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Number); ok {
						return Boolean(true), nil
					}
					return Boolean(false), nil
				}
				return nil, fmt.Errorf("wrong number of arguments of number?, need 1, get %d", len(args))
			}},
		"string?": {name: "string?",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(*String); ok {
						return Boolean(true), nil
					}
					return Boolean(false), nil
				}
				return nil, fmt.Errorf("wrong number of arguments of string?, need 1, get %d", len(args))
			}},
		"symbol?": {name: "symbol?",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Symbol); ok {
						return Boolean(true), nil
					}
					return Boolean(false), nil
				}
				return nil, fmt.Errorf("wrong number of arguments of pair?, need 1, get %d", len(args))
			}},
		"eq?": {name: "eq?",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if sameObject(args[0], args[1]) {
						return Boolean(true), nil
					}
					return Boolean(false), nil
				}
				return nil, fmt.Errorf("wrong number of arguments of eq?, need 2, get %d", len(args))
			}},
		"not": {name: "not",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					return truth(!isTrue(args[0])), nil
				}
				return nil, fmt.Errorf("not expects one argument, got %d", len(args))
			}},
	}
	env := NewEnvironment(constants)
	for name, action := range primitiveAction {
		env.Define(name, action)
	}
	registerAccessors(env)
	registerPairs(env)
	registerVectors(env)
	registerContextualActions(env)
	registerBase(env)
	registerNumbers(env)
	registerPromises(env)
	registerCharacters(env)
	registerStrings(env)
	ioState.register(env)
	registerOutput(env, ioState)
	return env
}

func initEnvironment(ioState *ports) (*Environment, error) {
	return sessionEnvironment(ioState, true)
}

func sessionEnvironment(ioState *ports, standard bool) (*Environment, error) {
	return sessionEnvironmentOptions(ioState, standard, true)
}

func sessionEnvironmentOptions(ioState *ports, standard, eagerTypes bool) (*Environment, error) {
	env := primitiveEnvironment(ioState)
	var interaction *Environment
	if standard {
		var err error
		interaction, err = LoadLibraryWithTypes(env, eagerTypes)
		if err != nil {
			return nil, err
		}
	} else {
		interaction = NewEnvironment(env)
	}
	registerEnvironments(env, interaction, ioState)
	ioState.registerSource(env, interaction)
	return interaction, nil
}

func sameObject(a, b Expr) bool {
	switch x := a.(type) {
	case Symbol:
		// Syntax marks guide lexical resolution. Lisp data comparisons use
		// symbol spellings, including the private names of generated symbols.
		return named(b, x.content)
	case Number:
		y, ok := b.(Number)
		return ok && x.exact() == y.exact() && x.equal(y)
	case contextualAction:
		y, ok := b.(contextualAction)
		return ok && x.name == y.name
	case Action:
		y, ok := b.(Action)
		return ok && x.name == y.name
	case Procedure:
		y, ok := b.(Procedure)
		return ok && x.env == y.env && len(x.body) > 0 && len(y.body) > 0 && &x.body[0] == &y.body[0]
	case Macro:
		y, ok := b.(Macro)
		if x.rules != nil {
			return ok && x.rules == y.rules
		}
		return ok && x.defEnv == y.defEnv && len(x.body) > 0 && len(y.body) > 0 && &x.body[0] == &y.body[0]
	default:
		return a == b
	}
}

func registerAccessors(env *Environment) {
	for depth := 1; depth <= 4; depth++ {
		for mask := 0; mask < 1<<depth; mask++ {
			ops := make([]byte, depth)
			for i := range ops {
				ops[i] = 'a'
				if mask&(1<<i) != 0 {
					ops[i] = 'd'
				}
			}
			name := "c" + string(ops) + "r"
			strictSteps(env, name, func(args []Expr) evalStep {
				if len(args) != 1 {
					return finish(nil, fmt.Errorf("%s expects one argument", name))
				}
				return access(name, ops, args[0])
			})
		}
	}
}

func access(name string, ops []byte, v Expr) evalStep {
	for len(ops) > 0 {
		if _, ok := v.(*Thunk); ok {
			return await(name, returned(v), func(value Expr) evalStep { return access(name, ops, value) })
		}
		if v == (Nil{}) {
			return finish(nil, fmt.Errorf("%s: empty list", name))
		}
		p, ok := v.(*Pair)
		if !ok {
			return finish(nil, fmt.Errorf("%s: expected a pair", name))
		}
		last := len(ops) - 1
		if ops[last] == 'a' {
			v = p.car
		} else {
			v = p.cdr
		}
		ops = ops[:last]
	}
	return returned(v)
}

func evalAssignment(exp []Expr, env *Environment) evalStep {
	if len(exp) != 2 {
		return finish(nil, fmt.Errorf("wrong number of arguments of set!, need 2, get %d", len(exp)))
	}
	if p, ok := exp[0].(*pattern); ok {
		return p.assign(exp[1], env, true)
	}
	target, ok := exp[0].(Symbol)
	if !ok {
		return finish(nil, errors.New("set! requires a variable name"))
	}
	// Resolve before evaluating the RHS, which may introduce a binding.
	scope, key := env.binding(target)
	if scope == nil {
		return finish(nil, env.missingValue(target))
	}
	return await("set!", tailEval(exp[1], env), func(v Expr) evalStep { return finish(Symbol{content: "ok"}, scope.Set(key, v)) })
}

func definitionVariable(exp []Expr) (Symbol, error) {
	switch x := exp[0].(type) {
	case Symbol:
		return x, nil
	case Nil:
		return Symbol{}, errors.New("define: missing procedure name")
	case *Pair:
		switch y := x.car.(type) {
		case Symbol:
			return y, nil
		default:
			return Symbol{}, errors.New("define: the name of a procedure definition must be a symbol")
		}
	default:
		return Symbol{}, errors.New("define: invalid definition")
	}
}

func definitionValue(exp []Expr) Expr {
	if x, ok := exp[0].(*Pair); ok {
		return &Pair{car: Symbol{content: "lambda"}, cdr: &Pair{car: x.cdr, cdr: makeList(exp[1:]...)}}
	}
	return exp[1]
}

func evalDefinition(exp []Expr, env *Environment) evalStep {
	if len(exp) < 2 {
		return finish(nil, errors.New("define: expected a name and a value or body"))
	}
	if _, ok := exp[0].(Symbol); ok && len(exp) != 2 {
		return finish(nil, errors.New("define: expected one value"))
	}
	if p, ok := exp[0].(*pattern); ok {
		if len(exp) != 2 {
			return finish(nil, errors.New("define: expected one value"))
		}
		return p.assign(exp[1], env, false)
	}
	name, err := definitionVariable(exp)
	if err != nil {
		return finish(nil, err)
	}
	return await("define", tailEval(definitionValue(exp), env), func(v Expr) evalStep {
		env.defineSymbol(name, v)
		return returned(Symbol{content: "ok"})
	})
}

func parseBinding(expr Expr) (Symbol, Expr, error) {
	target, rhs, err := bindingTarget(expr)
	if err != nil {
		return Symbol{}, nil, err
	}
	name, ok := target.(Symbol)
	if !ok {
		return Symbol{}, nil, errors.New("binding name must be a symbol")
	}
	return name, rhs, nil
}
func bindingTarget(expr Expr) (Expr, Expr, error) {
	pair, err := unpack(expr)
	if err != nil || len(pair) != 2 {
		return Symbol{}, nil, errors.New("each binding must be a (name value) pair")
	}
	if isPattern(pair[0]) {
		return pair[0], pair[1], nil
	}
	name, ok := pair[0].(Symbol)
	if !ok {
		return Symbol{}, nil, errors.New("binding name must be a symbol")
	}
	return name, pair[1], nil
}

func splitVarVal(exp []Expr) ([]Expr, []Expr, error) {
	names := make([]Expr, len(exp))
	values := make([]Expr, len(exp))
	for i, binding := range exp {
		name, value, err := bindingTarget(binding)
		if err != nil {
			return nil, nil, fmt.Errorf("let: %w", err)
		}
		names[i], values[i] = name, value
	}
	return names, values, nil
}

func evalLetrec(args []Expr, env *Environment) evalStep {
	if len(args) < 2 {
		return finish(nil, errors.New("letrec: expected bindings and a body"))
	}
	bindings, err := unpack(args[0])
	if err != nil {
		return finish(nil, errors.New("letrec: expected a list of bindings"))
	}

	// Standard R5RS letrec: create uninitialized locations, evaluate RHS
	// expressions in order, then assign all slots before running the body.
	local := NewEnvironment(env)
	names := make([]Symbol, len(bindings))
	values := make([]Expr, len(bindings))
	for i, binding := range bindings {
		name, value, err := parseBinding(binding)
		if err != nil {
			return finish(nil, fmt.Errorf("letrec: %w", err))
		}
		if local.hasLocal(name.key()) {
			return finish(nil, fmt.Errorf("letrec: duplicate binding %s", name.content))
		}
		local.defineSymbol(name, uninitializedSentinel)
		names[i], values[i] = name, value
	}
	return arguments("letrec", values, local, func(vals []Expr) evalStep {
		for i, name := range names {
			local.defineSymbol(name, vals[i])
		}
		return tailSequence(args[1:], local)
	})
}

func evalLet(exp []Expr, env *Environment) evalStep {
	if len(exp) < 2 {
		return finish(nil, errors.New("let: expected bindings and a body"))
	}
	name, named := exp[0].(Symbol)
	scope := env
	if named {
		exp = exp[1:]
		if len(exp) < 2 {
			return finish(nil, errors.New("let: missing body"))
		}
		scope = NewEnvironment(env)
	}
	bindings, err := unpack(exp[0])
	if err != nil {
		return finish(nil, errors.New("let: expected a list of bindings"))
	}
	variables, values, err := splitVarVal(bindings)
	if err != nil {
		return finish(nil, err)
	}
	if !named {
		return arguments("let", values, env, func(vals []Expr) evalStep {
			return bindBody(env, variables, vals, exp[1:])
		})
	}
	if err := validateParameters(variables); err != nil {
		return finish(nil, fmt.Errorf("let: %w", err))
	}
	proc := Procedure{exp[1:], variables, scope}
	// Only the body sees the recursive name. Initial arguments capture the caller.
	scope.Define(name.key(), proc)
	return tailCall(proc, values, env)
}

func evalLetStar(exps []Expr, env *Environment) evalStep {
	if len(exps) < 2 {
		return finish(nil, errors.New("let*: expected bindings and a body"))
	}
	bindings, err := unpack(exps[0])
	if err != nil {
		return finish(nil, errors.New("let*: expected a list of bindings"))
	}
	names := make([]Symbol, len(bindings))
	values := make([]Expr, len(bindings))
	for i, binding := range bindings {
		name, value, err := parseBinding(binding)
		if err != nil {
			return finish(nil, fmt.Errorf("let*: %w", err))
		}
		names[i], values[i] = name, value
	}
	var advance func(int, *Environment) evalStep
	advance = func(i int, local *Environment) evalStep {
		if i == len(names) {
			return tailSequence(exps[1:], local)
		}
		return await("let*", tailEval(values[i], local), func(v Expr) evalStep {
			next := NewEnvironment(local)
			next.defineSymbol(names[i], v)
			return advance(i+1, next)
		})
	}
	return advance(0, NewEnvironment(env))
}

func isTrue(v Expr) bool { return v != Boolean(false) }

func evalIf(exp []Expr, env *Environment) evalStep {
	if len(exp) != 3 {
		return finish(nil, fmt.Errorf("wrong number of arguments of if, need 3, get %d", len(exp)))
	}
	return await("if", tailEval(exp[0], env), func(v Expr) evalStep {
		if isTrue(v) {
			return tailEval(exp[1], env)
		}
		return tailEval(exp[2], env)
	})
}

func evalLogical(name string, args []Expr, env *Environment) evalStep {
	if len(args) == 0 {
		return returned(truth(name == "and"))
	}
	if len(args) == 1 {
		return tailEval(args[0], env)
	}
	return await(name, tailEval(args[0], env), func(v Expr) evalStep {
		if isTrue(v) != (name == "and") {
			return returned(v)
		}
		return evalLogical(name, args[1:], env)
	})
}

// Normalize dotted formals to the existing &rest binding convention.
func parameters(v Expr) ([]Expr, error) {
	n, end, err := spine(v)
	if err != nil {
		return nil, err
	}
	params := snapshot(v, n)
	if end != (Nil{}) {
		if _, ok := end.(Symbol); !ok {
			return nil, errors.New("expected a symbol as rest parameter")
		}
		params = append(params, Symbol{content: "&rest"}, end)
	}
	return params, validateParameters(params)
}

func makeProcedure(par Expr, body []Expr, env *Environment) (Expr, error) {
	params, err := parameters(par)
	if err != nil {
		return nil, fmt.Errorf("lambda: %w", err)
	}
	return Procedure{body, params, env}, nil
}

func tailSequence(exprs []Expr, env *Environment) evalStep {
	if len(exprs) == 0 {
		return finish(nil, errors.New("begin body should not be empty"))
	}
	if len(exprs) == 1 {
		return tailEval(exprs[0], env)
	}
	return await("begin", tailEval(exprs[0], env), func(Expr) evalStep { return tailSequence(exprs[1:], env) })
}

func evalCond(clauses []Expr, env *Environment) evalStep {
	// Check syntax before running any test, including clauses after a match.
	parsed := make([][]Expr, len(clauses))
	for i, clause := range clauses {
		list, err := unpack(clause)
		parsed[i] = list
		if err != nil || len(list) == 0 {
			return finish(nil, errors.New("cond: expected a non-empty clause"))
		}
		test, body := list[0], list[1:]
		if named(test, "else") && (i != len(clauses)-1 || len(body) == 0) {
			return finish(nil, errors.New("cond: else must be last and have a body"))
		}
		if len(body) > 0 && named(body[0], "=>") && len(body) != 2 {
			return finish(nil, errors.New("cond: => requires one recipient"))
		}
	}
	return nextClause(parsed, env)
}

func nextClause(clauses [][]Expr, env *Environment) evalStep {
	if len(clauses) == 0 {
		return returned(Boolean(false))
	}
	test, body := clauses[0][0], clauses[0][1:]
	if named(test, "else") {
		return tailSequence(body, env)
	}
	return await("cond", tailEval(test, env), func(v Expr) evalStep {
		if !isTrue(v) {
			return nextClause(clauses[1:], env)
		}
		if len(body) == 0 {
			return returned(v)
		}
		if named(body[0], "=>") {
			return await("cond =>", tailEval(body[1], env), func(proc Expr) evalStep { return tailValues(proc, []Expr{v}, env) })
		}
		return tailSequence(body, env)
	})
}

func actualValue(exp Expr, env *Environment) (Expr, error) { return NewMachine(exp, env).Run() }

func evalDefMacro(args []Expr, env *Environment) (Expr, error) {
	if len(args) < 3 {
		return nil, errors.New("defmacro: expected a name, parameter list and body")
	}
	name, ok := args[0].(Symbol)
	if !ok {
		return nil, errors.New("defmacro: name must be a symbol")
	}
	if _, bare := args[1].(Symbol); bare {
		return nil, errors.New("defmacro: expected a parameter list")
	}
	params, err := parameters(args[1])
	if err != nil {
		return nil, fmt.Errorf("defmacro: %w", err)
	}
	for _, param := range params {
		if isPattern(param) {
			return nil, errors.New("defmacro: parameters must be symbols")
		}
	}
	macro := Macro{name: name.content, para: params, body: args[2:], defEnv: env}
	env.Define(name.key(), macro)
	return macro, nil
}

func evalExpression(exp Expr, env *Environment) evalStep {
	if exp == nil {
		return finish(nil, nil)
	}
	switch x := exp.(type) {
	case *guardedRewrite:
		if _, err := env.lookupSymbol(x.keyword); err == nil {
			return tailEval(x.source, env)
		}
		return tailEval(x.result, env)
	case *syntaxObject, *dataProc, *dataValue, *Tuple, *Continuation, *VMContinuation, *VMClosure, *Port, eofObject, *Environment, Boolean, Character, *Promise, *Thunk, Number, *String, Action, contextualAction, Procedure, Macro:
		return finish(x, nil)
	case *Vector:
		return returned(syntaxDatum(x))
	case Symbol:
		if v, err := env.lookupSymbol(x); err == nil {
			if v == uninitializedSentinel {
				return finish(nil, fmt.Errorf("uninitialized variable: %s", x.Print()))
			}
			return finish(v, nil)
		}
		if isKeyword(x) {
			return finish(x, nil)
		}
		return finish(nil, env.missingValue(x))
	case Nil:
		return finish(nil, errors.New("cannot evaluate an empty list"))
	case *Pair:
		items, err := unpack(x)
		if err != nil {
			return finish(nil, fmt.Errorf("application: %w", err))
		}
		// Only unshadowed syntax bypasses normal procedure application.
		if head, ok := items[0].(Symbol); ok && isKeyword(head) {
			if _, err := env.lookupSymbol(head); err != nil {
				if head.content == "syntax" {
					if len(items) != 2 {
						return finish(nil, errors.New("syntax expects one argument"))
					}
					return finish(quoteSyntax(items[1], env, x.origin))
				}
				return evalSpecialForm(head.content, items[1:], env)
			}
		}
		return evalApply(items, env, x)
	default:
		return finish(nil, fmt.Errorf("cannot evaluate %T", exp))
	}
}

func evalSpecialForm(name string, args []Expr, env *Environment) evalStep {
	if name == "define-values" || name == "let-values" {
		var err error
		name, args, err = valuesForm(name, args)
		if err != nil {
			return finish(nil, err)
		}
	}
	switch name {
	case "begin-for-syntax", "define-for-syntax":
		return evalPhase(name, args, env)
	case "syntax-case":
		return evalSyntaxCase(args, env)
	case "with-syntax":
		return evalWithSyntax(args, env)
	case "define-syntax", "let-syntax", "letrec-syntax", "syntax-rules":
		return evalSyntax(name, args, env)
	case "delay":
		if len(args) != 1 {
			return finish(nil, errors.New("delay expects one expression"))
		}
		return finish(&Promise{computation: delayIt(args[0], env)}, nil)
	case "quote":
		if len(args) != 1 {
			return finish(nil, errors.New("quote expects one argument"))
		}
		return returned(syntaxDatum(args[0]))
	case "quasiquote":
		if len(args) != 1 {
			return finish(nil, errors.New("quasiquote expects one argument"))
		}
		return then("quasiquote", newTemplate(env, 0).walk(args[0], 1), func(res Expr) evalStep {
			if _, ok := res.(*splice); ok {
				return finish(nil, errors.New("unquote-splicing is not allowed at top level of a quasiquote"))
			}
			return returned(res)
		})
	case "set!":
		return evalAssignment(args, env)
	case "define":
		return evalDefinition(args, env)
	case "let":
		return evalLet(args, env)
	case "letrec":
		return evalLetrec(args, env)
	case "let*":
		return evalLetStar(args, env)
	case "if":
		return evalIf(args, env)
	case "and", "or":
		return evalLogical(name, args, env)
	case "lambda":
		if len(args) < 2 {
			return finish(nil, errors.New("lambda: expected parameters and a body"))
		}
		return finish(makeProcedure(args[0], args[1:], env))
	case "begin":
		return tailSequence(args, env)
	case "defmacro":
		return finish(evalDefMacro(args, env))
	case "cond":
		return evalCond(args, env)
	case "unquote", "unquote-splicing":
		return finish(nil, fmt.Errorf("%s outside quasiquote", name))
	default:
		return finish(nil, fmt.Errorf("unknown special form: %s", name))
	}
}
