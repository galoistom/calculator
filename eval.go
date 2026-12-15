package main

import (
	"bufio"
	"errors"
	"fmt"
	"math"
	"os"
	"strings"
)

var keywords = map[string]bool{
	"quote": true, "quasiquote": true, "unquote": true, "unquote-splicing": true,
	"set!": true, "define": true, "let": true, "let*": true, "letrec": true, "if": true, "and": true, "or": true,
	"lambda": true, "begin": true, "defmacro": true, "cond": true,
}

func isKeyword(name Symbol) bool {
	return keywords[name.content]
}

func validateParameters(params []Expr) error {
	for i, param := range params {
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
	rest := n >= 2 && parameters[n-2] == (Symbol{"&rest"})
	if rest {
		n -= 2
	}
	if len(args) < n {
		return nil, nil, fmt.Errorf("too few arguments: expected at least %d, got %d", n, len(args))
	}
	if rest {
		// Keep raw macro arguments and delayed procedure arguments intact.
		vars := append(parameters[:n:n], parameters[n+1])
		vals := append(args[:n:n], List{args[n:]})
		return vars, vals, nil
	}
	if len(args) != n {
		return nil, nil, fmt.Errorf("wrong number of arguments: expected %d, got %d", n, len(args))
	}
	return parameters, args, nil
}

func InitEnvironment() (*Environment, error) {
	constants := NewEnvironment(nil)
	constants.Define("null", nil)
	constants.Define("true", Symbol{"true"})
	constants.Define("false", Symbol{"false"})
	constants.Define("Pi", Number{Real(math.Pi)})
	constants.Define("E", Number{Real(math.E)})
	var inputScanner = bufio.NewScanner(os.Stdin)
	var primitiveAction = map[string]Action{
		"make-hash": {name: "make-hash",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 0 {
					return &Hash{make(map[string]Expr)}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of make-hash, need 0, get %d", len(args))
			}},
		"hash-ref": {name: "hash-ref",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					h, ok := args[0].(*Hash)
					if !ok {
						return nil, errors.New("hash-ref expects a hash")
					}
					key, err := formatValue(args[1])
					if err != nil {
						return nil, err
					}
					if a, ok := h.hash[key]; ok {
						return a, nil
					}
					return List{}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of hash-ref, need 2, get %d", len(args))
			}},
		"hash-ref!": {name: "hash-ref!",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 3 {
					if h, ok := args[0].(*Hash); ok {
						key, err := formatValue(args[1])
						if err != nil {
							return nil, err
						}
						if a, ok := h.hash[key]; ok {
							return a, nil
						}
						h.hash[key] = args[2]
						return Symbol{"ok"}, nil
					}
					return nil, errors.New("hash-ref! only accecpt hash")
				}
				return nil, fmt.Errorf("wrong number of arguments of hash-ref!, need 3, get %d", len(args))
			}},
		"hash-set!": {name: "hash-set!",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 3 {
					if h, ok := args[0].(*Hash); ok {
						key, err := formatValue(args[1])
						if err != nil {
							return nil, err
						}
						h.hash[key] = args[2]
						return Symbol{"ok"}, nil
					}
					return nil, errors.New("hash-ref! only accecpt hash")
				}
				return nil, fmt.Errorf("wrong number of arguments of hash-set!, need 3, get %d", len(args))
			}},
		"display": {name: "display",
			f: func(args []Expr) (Expr, error) {
				for _, i := range args {
					if i != nil {
						text, err := formatValue(i)
						if err != nil {
							return nil, err
						}
						fmt.Fprint(output, text)
					}
				}
				return nil, nil
			}},
		"displayln": {name: "displayln",
			f: func(args []Expr) (Expr, error) {
				for _, i := range args {
					if i != nil {
						text, err := formatValue(i)
						if err != nil {
							return nil, err
						}
						fmt.Fprintln(output, text)
					}
				}
				return nil, nil
			}},
		"format": {name: "format",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					text, err := formatValue(args[0])
					if err != nil {
						return nil, err
					}
					return String{text}, nil
				}
				return nil, nil
			}},
		"exit": {name: "exit",
			f: func(args []Expr) (Expr, error) {
				fmt.Println("Exited")
				os.Exit(0)
				return nil, nil
			}},
		"load": {name: "load",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					path, ok := args[0].(String)
					if !ok {
						return nil, errors.New("load expects a filename")
					}
					file := path.content
					code, err := ReadFile(file)
					if err != nil {
						return nil, err
					}
					fmt.Fprintf(output, "file %s loaded successfully\n", file)
					return Process(code)
				}
				return nil, fmt.Errorf("wrong number of arguments of load, need 1, get %d", len(args))
			}},
		"error": {name: "error",
			f: func(args []Expr) (Expr, error) {
				b := strings.Builder{}
				b.WriteString("error:")
				for _, a := range args {
					text, err := formatValue(a)
					if err != nil {
						return nil, err
					}
					fmt.Fprintf(&b, " %s", text)
				}
				return nil, errors.New(b.String())
			}},
		"newline": {name: "newline",
			f: func(args []Expr) (Expr, error) {
				fmt.Fprintln(output)
				return nil, nil
			}},
		"pair?": {name: "pair?",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(List); ok {
						return Symbol{"true"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of pair?, need 1, get %d", len(args))
			}},
		"number?": {name: "number?",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Number); ok {
						return Symbol{"true"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of number?, need 1, get %d", len(args))
			}},
		"string?": {name: "string?",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(String); ok {
						return Symbol{"true"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of string?, need 1, get %d", len(args))
			}},
		"symbol?": {name: "symbol?",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Symbol); ok {
						return Symbol{"true"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of pair?, need 1, get %d", len(args))
			}},
		"eq?": {name: "eq?",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if sameObject(args[0], args[1]) {
						return Symbol{"true"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of eq?, need 2, get %d", len(args))
			}},
		"list": {name: "list",
			f: func(args []Expr) (Expr, error) {
				return List{args}, nil
			}},
		"length": {name: "length",
			f: func(args []Expr) (Expr, error) {
				if len(args) != 1 {
					return nil, errors.New("length expects one list")
				}
				if list, ok := args[0].(List); ok {
					return Number{Integer(len(list.args))}, nil
				}
				return nil, fmt.Errorf("list-len expects a list, got %T", args[0])
			}},
		"list-tail": {name: "list-tail", f: func(args []Expr) (Expr, error) {
			list, i, err := listIndex("list-tail", args, 2, true)
			if err != nil {
				return nil, err
			}
			return List{list.args[i:]}, nil
		}},
		"list-set!": {name: "list-set!", f: func(args []Expr) (Expr, error) {
			list, i, err := listIndex("list-set!", args, 3, false)
			if err != nil {
				return nil, err
			}
			list.args[i] = args[2]
			return list, nil
		}},
		"list-ref": {name: "list-ref", f: func(args []Expr) (Expr, error) {
			list, i, err := listIndex("list-ref", args, 2, false)
			if err != nil {
				return nil, err
			}
			return list.args[i], nil
		}},
		"null?": {name: "null?",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if args[0] == nil {
						return Symbol{"true"}, nil
					}
					if l, ok := args[0].(List); ok {
						if len(l.args) == 0 {
							return Symbol{"true"}, nil
						}
						return Symbol{"false"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of null?, need 1, get %d", len(args))
			}},
		"cons": {name: "cons",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					y := []Expr{args[1]}
					if lst, ok := args[1].(List); ok {
						y = lst.args
					}
					return List{append([]Expr{args[0]}, y...)}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of cons, need 2, get %d", len(args))
			}},
		"readline": {name: "readline",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 0 {
					fmt.Fprint(output, "input:")
					if inputScanner.Scan() {
						line := inputScanner.Text()
						return Process(line)
					}
					if err := inputScanner.Err(); err != nil {
						fmt.Fprintln(output, "failed to read", err)
					}
				}
				return nil, fmt.Errorf("readline expects no arguments, got %d", len(args))
			}},
		"readline-raw": {name: "readline-raw",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 0 {
					fmt.Fprint(output, "input:")
					if inputScanner.Scan() {
						line := inputScanner.Text()
						l := Lexer{input: line}
						p := Parser{tokens: l.GetToken(), position: 0}
						exp, err := p.Parse()
						if err != nil {
							return nil, err
						}
						return exp, nil
					}
					if err := inputScanner.Err(); err != nil {
						fmt.Fprintln(output, "failed to read", err)
					}
				}
				return nil, fmt.Errorf("readline expects no arguments, got %d", len(args))
			}},
		"not": {name: "not",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					t, err := evalTrue(args[0])
					if err != nil {
						return nil, err
					}
					if t {
						return Symbol{"false"}, nil
					}
					return Symbol{"true"}, nil
				}
				return nil, fmt.Errorf("not expects one argument, got %d", len(args))
			}},
		"+": {name: "+",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 0 {
					return Number{Integer(0)}, nil
				}
				switch args[0].(type) {
				case Number:
					num := Value(Integer(0))
					for _, k := range args {
						if t, ok := k.(Number); ok {
							num = Add(t.value, num)
						} else {
							return nil, errors.New("+ expects number")
						}
					}
					return Number{num}, nil
				case String:
					var b strings.Builder
					for _, k := range args {
						if t, ok := k.(String); ok {
							fmt.Fprintf(&b, "%s", t.content)
						} else {
							return nil, errors.New("+ expects string")
						}
					}
					return String{b.String()}, nil
				}
				return nil, fmt.Errorf("cannot apply + to %T, expected numbers or strings", args[0])
			}},
		"-": {name: "-",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("- shold be (-> number number number)")
					}
					if _, ok := args[1].(Number); !ok {
						return nil, errors.New("- shold be (-> number number number)")
					}
					a := args[0].(Number).value
					b := args[1].(Number).value
					return Number{Minu(a, b)}, nil
				}
				if len(args) == 1 {
					a := args[0].(Number).value
					return Number{Minu(Integer(0), a)}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of -, need 1 or 2, get %d", len(args))
			}},
		"*": {name: "*",
			f: func(args []Expr) (Expr, error) {
				num := Value(Integer(1))
				for _, k := range args {
					n, ok := k.(Number)
					if !ok {
						return nil, errors.New("* expects numbers")
					}
					num = Times(n.value, num)
				}
				return Number{num}, nil
			}},
		"/": {name: "/",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("/ shold be (-> number nonzero number)")
					}
					if _, ok := args[1].(Number); !ok {
						return nil, errors.New("/ shold be (-> number nonzero number)")
					}
					a := args[0].(Number).value
					b := args[1].(Number).value
					res, err := Div(a, b)
					return Number{res}, err
				}
				return nil, fmt.Errorf("wrong number of arguments of /, need 2, get %d", len(args))
			}},
		"=": {name: "=",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("= shold be (-> number number bool)")
					}
					if _, ok := args[1].(Number); !ok {
						return nil, errors.New("= shold be (-> number number bool)")
					}
					a := args[0].(Number).value
					b := args[1].(Number).value
					if IsZero(Minu(a, b)) {
						return Symbol{"true"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of =, need 2, get %d", len(args))
			}},
		"<": {name: "<",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("< shold be (-> number number bool)")
					}
					if _, ok := args[1].(Number); !ok {
						return nil, errors.New("< shold be (-> number number bool)")
					}
					a := args[0].(Number).value
					b := args[1].(Number).value
					if a.Type() == ComplexType || b.Type() == ComplexType {
						return nil, errors.New("complex numbers cannot be compared with <")
					}
					res := Add(Real(0), Minu(a, b))
					if res.(Real) < 0 {
						return Symbol{"true"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of <, need 2, get %d", len(args))
			}},
		"<=": {name: "<=",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("< shold be (-> number number bool)")
					}
					if _, ok := args[1].(Number); !ok {
						return nil, errors.New("< shold be (-> number number bool)")
					}
					a := args[0].(Number).value
					b := args[1].(Number).value
					if a.Type() == ComplexType || b.Type() == ComplexType {
						return nil, errors.New("complex numbers cannot be compared with <")
					}
					res := Add(Real(0), Minu(a, b))
					if res.(Real) <= 0 {
						return Symbol{"true"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of <, need 2, get %d", len(args))
			}},
		">": {name: ">",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("> shold be (-> number number bool)")
					}
					if _, ok := args[1].(Number); !ok {
						return nil, errors.New("> shold be (-> number number bool)")
					}
					a := args[0].(Number).value
					b := args[1].(Number).value
					if a.Type() == ComplexType || b.Type() == ComplexType {
						return nil, errors.New("complex numbers cannot be compared with >")
					}
					res := Add(Real(0), Minu(a, b))
					if res.(Real) > 0 {
						return Symbol{"true"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of >, need 2, get %d", len(args))
			}},
		">=": {name: ">=",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New(">= shold be (-> number number bool)")
					}
					if _, ok := args[1].(Number); !ok {
						return nil, errors.New(">= shold be (-> number number bool)")
					}
					a := args[0].(Number).value
					b := args[1].(Number).value
					if a.Type() == ComplexType || b.Type() == ComplexType {
						return nil, errors.New("complex numbers cannot be compared with >")
					}
					res := Add(Real(0), Minu(a, b))
					if res.(Real) >= 0 {
						return Symbol{"true"}, nil
					}
					return Symbol{"false"}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of >, need 2, get %d", len(args))
			}},
		"pow": {name: "pow",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("pow shold be (-> real int complex)")
					}
					if _, ok := args[1].(Number); !ok {
						return nil, errors.New("pow shold be (-> real int complex)")
					}
					a := args[0].(Number).value
					b := args[1].(Number).value
					x, ok := b.(Integer)
					if !ok {
						return nil, errors.New("pow with a non-integer exponent is not implemented yet")
					}
					if x == math.MinInt {
						return nil, errors.New("pow: exponent out of range")
					}
					if x < 0 {
						result, err := Div(Integer(1), Power(a, -int(x)))
						if err != nil {
							return nil, err
						}
						return Number{result}, nil
					}
					return Number{Power(a, int(x))}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of pow, need 2, get %d", len(args))
			}},
		"c": {name: "c",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("c shold be (-> real real complex)")
					}
					if _, ok := args[1].(Number); !ok {
						return nil, errors.New("c shold be (-> real real complex)")
					}
					a := args[0].(Number).value
					b := args[1].(Number).value
					return Number{Add(a, Times(Complex{a: 0, b: 1}, b))}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of complex, need 2, get %d", len(args))
			}},
		"abs": {name: "abs",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("abs shold be (-> number real)")
					}
					a := args[0].(Number).value
					return Number{Abs(a)}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of abs, need 1, get %d", len(args))
			}},
		"sin": {name: "sin",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("sin shold be (-> real real)")
					}
					a := args[0].(Number).value
					if a.Type() <= RealType {
						t := Add(a, Real(0)).(Real)
						return Number{Reduce(Real(math.Sin(float64(t))))}, nil
					}
					return nil, errors.New("complex sin not implemented")
				}
				return nil, fmt.Errorf("wrong number of arguments of sin, need 1, get %d", len(args))
			}},
		"arcsin": {name: "arcsin",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("arcsin shold be (-> real real)")
					}
					a := args[0].(Number).value
					if a.Type() <= RealType {
						t := Add(a, Real(0)).(Real)
						return Number{Reduce(Real(math.Asin(float64(t))))}, nil
					}
					return nil, errors.New("complex arcsin not implemented")
				}
				return nil, fmt.Errorf("wrong number of arguments of arcsin, need 1, get %d", len(args))
			}},
		"cos": {name: "cos",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("cos shold be (-> real real)")
					}
					a := args[0].(Number).value
					if a.Type() <= RealType {
						t := Add(a, Real(0)).(Real)
						return Number{Reduce(Real(math.Cos(float64(t))))}, nil
					}
					return nil, errors.New("complex cos not implemented")
				}
				return nil, fmt.Errorf("wrong number of arguments of cos, need 1, get %d", len(args))
			}},
		"arccos": {name: "arccos",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("arccos shold be (-> real real)")
					}
					a := args[0].(Number).value
					if a.Type() <= RealType {
						t := Add(a, Real(0)).(Real)
						return Number{Reduce(Real(math.Acos(float64(t))))}, nil
					}
					return nil, errors.New("complex arccos not implemented")
				}
				return nil, fmt.Errorf("wrong number of arguments of arccos, need 1, get %d", len(args))
			}},
		"ln": {name: "ln",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("ln shold be (-> real real)")
					}
					a := args[0].(Number).value
					if a.Type() <= RealType {
						t := Add(a, Real(0)).(Real)
						return Number{Reduce(Real(math.Log(float64(t))))}, nil
					}
					return nil, errors.New("complex cos not implemented")
				}
				return nil, fmt.Errorf("wrong number of arguments of ln, need 1, get %d", len(args))
			}},
		"exp": {name: "exp",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if _, ok := args[0].(Number); !ok {
						return nil, errors.New("exp shold be (-> number number)")
					}
					a := args[0].(Number).value
					if a.Type() <= RealType {
						t := Add(a, Real(0)).(Real)
						return Number{Reduce(Real(math.Pow(math.E, float64(t))))}, nil
					} else {
						za := a.(Complex).a
						zb := a.(Complex).b
						p := math.Pow(math.E, za) * math.Cos(zb)
						q := math.Pow(math.E, za) * math.Sin(zb)
						return Number{Reduce(Complex{p, q})}, nil
					}
				}
				return nil, fmt.Errorf("wrong number of arguments of exp, need 1, get %d", len(args))
			}},
		"int": {name: "int",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 1 {
					if a, ok := args[0].(Number); ok {
						res, err := Int(a.value)
						return Number{res}, err
					}
					return nil, fmt.Errorf("int shoud be (-> number number)")
				}
				return nil, fmt.Errorf("wrong number of arguments of int, need 1, get %d", len(args))
			}},
		"mod": {name: "mod",
			f: func(args []Expr) (Expr, error) {
				if len(args) == 2 {
					a, ok1 := args[0].(Number)
					b, ok2 := args[1].(Number)
					if !(ok1 && ok2) || a.value.Type() != IntType || b.value.Type() != IntType {
						return nil, fmt.Errorf("mod shoutd be (-> int int int)")
					}
					if IsZero(b.value) {
						return nil, errors.New("mod: division by zero")
					}
					return Number{a.value.(Integer).mod(b.value.(Integer))}, nil
				}
				return nil, fmt.Errorf("wrong number of arguments of mod, need 2, get %d", len(args))
			}},
	}
	for _, a := range composedAccessors() {
		primitiveAction[a.name] = a
	}

	env := NewEnvironment(constants)
	for name, action := range primitiveAction {
		env.Define(name, action)
	}
	registerVectors(env)
	registerContextualActions(env)
	return env, nil
}

func sameObject(a, b Expr) bool {
	switch x := a.(type) {
	case List:
		// Non-empty lists are identical when they share the same cells.
		y, ok := b.(List)
		return ok && len(x.args) == len(y.args) && (len(x.args) == 0 || &x.args[0] == &y.args[0])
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
		return ok && x.defEnv == y.defEnv && len(x.body) > 0 && len(y.body) > 0 && &x.body[0] == &y.body[0]
	default:
		return a == b
	}
}

func listIndex(name string, args []Expr, arity int, allowEnd bool) (List, int, error) {
	if len(args) != arity {
		return List{}, 0, fmt.Errorf("%s expects %d arguments", name, arity)
	}
	list, ok := args[0].(List)
	if !ok {
		return List{}, 0, fmt.Errorf("%s expects a list", name)
	}
	num, ok := args[1].(Number)
	if !ok {
		return List{}, 0, fmt.Errorf("%s expects an integer index", name)
	}
	index, ok := Reduce(num.value).(Integer)
	if !ok {
		return List{}, 0, fmt.Errorf("%s expects an integer index", name)
	}
	i := int(index)
	if i < 0 || i > len(list.args) || (!allowEnd && i == len(list.args)) {
		return List{}, 0, fmt.Errorf("%s: index %d out of bounds", name, i)
	}
	return list, i, nil
}

func makeAccessor(ops string) Action {
	name := "c" + ops + "r"
	return Action{
		name: name,
		f: func(args []Expr) (Expr, error) {
			if len(args) != 1 {
				return nil, fmt.Errorf("wrong number of arguments of %s, need 1, get %d", name, len(args))
			}
			var cur Expr = args[0]
			for i := len(ops) - 1; i >= 0; i-- {
				l, ok := cur.(List)
				if !ok {
					return nil, fmt.Errorf("%s: not a list", name)
				}
				if len(l.args) == 0 {
					return nil, fmt.Errorf("%s: empty list", name)
				}
				if ops[i] == 'a' {
					cur = l.args[0]
				} else {
					cur = List{l.args[1:]}
				}
			}
			return cur, nil
		},
	}
}

func composedAccessors() []Action {
	res := []Action{}
	for depth := 1; depth <= 4; depth++ {
		for mask := 0; mask < (1 << depth); mask++ {
			ops := make([]byte, depth)
			for i := 0; i < depth; i++ {
				if mask&(1<<i) != 0 {
					ops[i] = 'a'
				} else {
					ops[i] = 'd'
				}
			}
			res = append(res, makeAccessor(string(ops)))
		}
	}
	return res
}

func evalAssignment(exp []Expr, env *Environment) error {
	if len(exp) != 2 {
		return fmt.Errorf("wrong number of arguments of set!, need 2, get %d", len(exp))
	}
	target, ok := exp[0].(Symbol)
	if !ok {
		return errors.New("set! requires a variable name")
	}
	// Resolve before evaluating the RHS, which may itself introduce a binding.
	scope, err := env.resolve(target.content)
	if err != nil {
		return err
	}
	value, err := actualValue(exp[1], env)
	if err != nil {
		return err
	}
	return scope.Set(target.content, value)
}

func definitionVariable(exp []Expr) (Symbol, error) {
	switch x := exp[0].(type) {
	case Symbol:
		return x, nil
	case List:
		if len(x.args) == 0 {
			return Symbol{}, errors.New("define: missing procedure name")
		}
		switch y := x.args[0].(type) {
		case Symbol:
			return y, nil
		default:
			return Symbol{}, errors.New("define: the name of a procedure definition must be a symbol")
		}
	default:
		return Symbol{}, errors.New("define: invalid definition")
	}
}

func makeLambda(par []Expr, body []Expr) List {
	return List{append([]Expr{Symbol{"lambda"}, List{par}}, body...)}
}

func definitionValue(exp []Expr) Expr {
	switch x := exp[0].(type) {
	case Symbol:
		return exp[1]
	case List:
		return makeLambda(x.args[1:], exp[1:])
	}
	return nil
}

func evalDefinition(exp []Expr, env *Environment) error {
	if len(exp) < 2 {
		return errors.New("define: expected a name and a value or body")
	}
	if _, ok := exp[0].(Symbol); ok && len(exp) != 2 {
		return errors.New("define: expected one value")
	}
	res, err := definitionVariable(exp)
	if err != nil {
		return err
	}
	val, err := Eval(definitionValue(exp), env)
	if err != nil {
		return err
	}
	env.Define(res.content, val)
	return nil
}

func sequenceToExp(exp []Expr) Expr {
	switch len(exp) {
	case 0:
		return nil
	case 1:
		return exp[0]
	default:
		return List{append([]Expr{Symbol{"begin"}}, exp...)}
	}
}

func parseBinding(expr Expr) (Symbol, Expr, error) {
	pair, ok := expr.(List)
	if !ok || len(pair.args) != 2 {
		return Symbol{}, nil, errors.New("each binding must be a (name value) pair")
	}
	name, ok := pair.args[0].(Symbol)
	if !ok {
		return Symbol{}, nil, errors.New("binding name must be a symbol")
	}
	return name, pair.args[1], nil
}

func splitVarVal(exp []Expr) ([]Expr, []Expr, error) {
	names := make([]Expr, len(exp))
	values := make([]Expr, len(exp))
	for i, binding := range exp {
		name, value, err := parseBinding(binding)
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
	bindings, ok := args[0].(List)
	if !ok {
		return finish(nil, errors.New("letrec: expected a list of bindings"))
	}

	// Every initializer captures the same scope. None runs until the body demands it.
	local := NewEnvironment(env)
	for _, binding := range bindings.args {
		name, value, err := parseBinding(binding)
		if err != nil {
			return finish(nil, fmt.Errorf("letrec: %w", err))
		}
		if local.hasLocal(name.content) {
			return finish(nil, fmt.Errorf("letrec: duplicate binding %s", name.content))
		}
		local.Define(name.content, delayIt(value, local))
	}
	return tailSequence(args[1:], local)
}

func evalLet(exp []Expr, env *Environment) evalStep {
	if len(exp) <= 1 {
		return finish(nil, errors.New("let: expected (let <bindings> <body>...)"))
	}
	switch x := exp[0].(type) {
	case Symbol:
		if len(exp) < 3 {
			return finish(nil, errors.New("let: missing body"))
		}
		bindings, ok := exp[1].(List)
		if !ok {
			return finish(nil, errors.New("let: expected a list of bindings"))
		}
		variables, values, err := splitVarVal(bindings.args)
		if err != nil {
			return finish(nil, err)
		}

		// The procedure can see its own name, but initial arguments capture the caller.
		recursive := NewEnvironment(env)
		proc, err := makeProcedure(List{variables}, exp[2:], recursive)
		if err != nil {
			return finish(nil, err)
		}
		recursive.Define(x.content, proc)
		return tailCall(proc, values, env)
	case List:
		variables, values, err := splitVarVal(x.args)
		if err != nil {
			return finish(nil, err)
		}
		lambda := List{append(
			[]Expr{List{append(
				[]Expr{Symbol{"lambda"}, List{variables}},
				exp[1:]...)}},
			values...)}
		return tailEval(lambda, env)
	default:
		return finish(nil, errors.New("let: bindings must be a list"))
	}
}

func evalLetStar(exps []Expr, env *Environment) evalStep {
	if len(exps) < 2 {
		return finish(nil, errors.New("let*: expected bindings and a body"))
	}
	bindings, ok := exps[0].(List)
	if !ok {
		return finish(nil, errors.New("let*: expected a list of bindings"))
	}
	body := sequenceToExp(exps[1:])
	for i := len(bindings.args) - 1; i >= 0; i-- {
		binding, ok := bindings.args[i].(List)
		if !ok || len(binding.args) != 2 {
			return finish(nil, errors.New("let*: expected a (name value) binding"))
		}
		body = List{[]Expr{Symbol{"let"}, List{[]Expr{binding}}, body}}
	}
	return tailEval(body, env)
}

func evalTrue(exp Expr) (bool, error) {
	switch x := exp.(type) {
	case Number:
		return !IsZero(x.value), nil
	case Symbol:
		return !(x.content == "false"), nil
	case List:
		return !(len(x.args) == 0), nil
	}
	return false, fmt.Errorf("cannot use %s as a boolean", Print(exp))
}

func evalIf(exp []Expr, env *Environment) evalStep {
	if len(exp) != 3 {
		return finish(nil, fmt.Errorf("wrong number of arguments of if, need 3, get %d", len(exp)))
	}
	condition, err := actualValue(exp[0], env)
	if err != nil {
		return finish(nil, err)
	}
	c, err := evalTrue(condition)
	if err != nil {
		return finish(nil, err)
	}
	if c {
		return tailEval(exp[1], env)
	} else {
		return tailEval(exp[2], env)
	}
}

func booleanValue(value Expr) (Expr, error) {
	value, err := forceValue(value)
	if err != nil {
		return nil, err
	}
	truth, err := evalTrue(value)
	if err != nil {
		return nil, err
	}
	if truth {
		return Symbol{"true"}, nil
	}
	return Symbol{"false"}, nil
}

func evalLogical(name string, args []Expr, env *Environment) evalStep {
	if len(args) == 0 {
		return finish(nil, fmt.Errorf("%s expects at least one argument", name))
	}
	stop := Symbol{"false"}
	if name == "or" {
		stop = Symbol{"true"}
	}
	last := len(args) - 1
	for _, arg := range args[:last] {
		value, err := Eval(arg, env)
		if err != nil {
			return finish(nil, err)
		}
		result, err := booleanValue(value)
		if err != nil {
			return finish(nil, err)
		}
		if result == stop {
			return finish(result, nil)
		}
	}
	return evalStep{kind: evaluateBoolean, value: args[last], env: env}
}

func makeProcedure(par Expr, body []Expr, env *Environment) (Expr, error) {
	if p, ok := par.(List); ok {
		if err := validateParameters(p.args); err != nil {
			return nil, fmt.Errorf("lambda: %w", err)
		}
		return Procedure{body, p.args, env}, nil
	}
	return nil, errors.New("makeProcedure: expected a list of parameters")
}

func tailSequence(exprs []Expr, env *Environment) evalStep {
	if len(exprs) == 0 {
		return finish(nil, errors.New("begin body should not be empty"))
	}
	// Force discarded results for their effects, leaving the final value lazy.
	last := len(exprs) - 1
	for _, e := range exprs[:last] {
		if _, err := actualValue(e, env); err != nil {
			return finish(nil, err)
		}
	}
	return tailEval(exprs[last], env)
}

func evalCond(clauses []Expr, env *Environment) evalStep {
	// Check syntax before running any test, including clauses after a match.
	for i, clause := range clauses {
		list, ok := clause.(List)
		if !ok || len(list.args) == 0 {
			return finish(nil, errors.New("cond: expected a non-empty clause"))
		}
		test, body := list.args[0], list.args[1:]
		if test == (Symbol{"else"}) && (i != len(clauses)-1 || len(body) == 0) {
			return finish(nil, errors.New("cond: else must be last and have a body"))
		}
		if len(body) > 0 && body[0] == (Symbol{"=>"}) && len(body) != 2 {
			return finish(nil, errors.New("cond: => requires one recipient"))
		}
	}
	for _, clause := range clauses {
		args := clause.(List).args
		test, body := args[0], args[1:]
		if test == (Symbol{"else"}) {
			return tailSequence(body, env)
		}
		// Evaluate the test once without introducing a binding in the caller's scope.
		value, err := actualValue(test, env)
		if err != nil {
			return finish(nil, err)
		}
		match, err := evalTrue(value)
		if err != nil {
			return finish(nil, err)
		}
		if !match {
			continue
		}
		if len(body) == 0 {
			return finish(value, nil)
		}
		if body[0] == (Symbol{"=>"}) {
			proc, err := actualValue(body[1], env)
			if err != nil {
				return finish(nil, err)
			}
			return tailValues(proc, []Expr{value}, env)
		}
		return tailSequence(body, env)
	}
	return finish(Symbol{"false"}, nil)
}

func forceIt(obj *Thunk) (Expr, error) {
	switch obj.state {
	case thunkEvaluating:
		return nil, errors.New("cyclic thunk evaluation")
	case thunkEvaluated, thunkFailed:
		return obj.value, obj.err
	}
	obj.state = thunkEvaluating
	obj.value, obj.err = actualValue(obj.exp, obj.env)
	obj.exp, obj.env = nil, nil
	if obj.err != nil {
		obj.state = thunkFailed
	} else {
		obj.state = thunkEvaluated
	}
	return obj.value, obj.err
}

func actualValue(exp Expr, env *Environment) (Expr, error) {
	res, err := Eval(exp, env)
	if err != nil {
		return nil, err
	}
	return forceValue(res)
}

func forceValue(value Expr) (Expr, error) {
	if t, ok := value.(*Thunk); ok {
		return forceIt(t)
	}
	return value, nil
}

func evalQuasi(e Expr, depth int, env *Environment) (Expr, error) {
	switch t := e.(type) {
	case List:
		if len(t.args) == 0 {
			return t, nil
		}
		if sym, ok := t.args[0].(Symbol); ok {
			switch sym.content {
			case "quasiquote":
				if len(t.args) != 2 {
					return nil, errors.New("quasiquote requires exactly one argument")
				}
				inner, err := evalQuasi(t.args[1], depth+1, env)
				if err != nil {
					return nil, err
				}
				return List{[]Expr{Symbol{"quasiquote"}, inner}}, nil
			case "unquote":
				if len(t.args) != 2 {
					return nil, errors.New("unquote requires exactly one argument")
				}
				if depth == 1 {
					return actualValue(t.args[1], env)
				}
				inner, err := evalQuasi(t.args[1], depth-1, env)
				if err != nil {
					return nil, err
				}
				return List{[]Expr{Symbol{"unquote"}, inner}}, nil
			case "unquote-splicing":
				if len(t.args) != 2 {
					return nil, errors.New("unquote-splicing requires exactly one argument")
				}
				if depth == 1 {
					val, err := actualValue(t.args[1], env)
					if err != nil {
						return nil, err
					}
					if lv, ok := val.(List); ok {
						return &splice{lv.args}, nil
					}
					return nil, fmt.Errorf("unquote-splicing requires a list, got %s", Print(val))
				}
				inner, err := evalQuasi(t.args[1], depth-1, env)
				if err != nil {
					return nil, err
				}
				return List{[]Expr{Symbol{"unquote-splicing"}, inner}}, nil
			}
		}
		out := []Expr{}
		for _, el := range t.args {
			r, err := evalQuasi(el, depth, env)
			if err != nil {
				return nil, err
			}
			if s, ok := r.(*splice); ok {
				out = append(out, s.args...)
			} else {
				out = append(out, r)
			}
		}
		return List{out}, nil
	default:
		return e, nil
	}
}

func evalDefMacro(args []Expr, env *Environment) (Expr, error) {
	if len(args) < 3 {
		return nil, errors.New("defmacro: expected a name, parameter list and body")
	}
	name, ok := args[0].(Symbol)
	if !ok {
		return nil, errors.New("defmacro: name must be a symbol")
	}
	params, ok := args[1].(List)
	if !ok {
		return nil, errors.New("defmacro: expected a parameter list")
	}
	if err := validateParameters(params.args); err != nil {
		return nil, fmt.Errorf("defmacro: %w", err)
	}
	macro := Macro{name.content, params.args, args[2:], env}
	env.Define(name.content, macro)
	return macro, nil
}

func evalExpression(exp Expr, env *Environment) evalStep {
	if exp == nil {
		return finish(nil, nil)
	}
	switch x := exp.(type) {
	case *Vector, *Thunk, Number, String, Action, contextualAction, Procedure, Macro:
		return finish(x, nil)
	case Symbol:
		if v, err := env.Lookup(x.content); err == nil {
			return finish(v, nil)
		}
		if isKeyword(x) {
			return finish(x, nil)
		}
		return finish(nil, fmt.Errorf("unbound variable: %s", Print(x)))
	case List:
		if len(x.args) == 0 {
			return finish(nil, errors.New("cannot evaluate an empty list"))
		}
		// Only unshadowed syntax bypasses normal procedure application.
		if head, ok := x.args[0].(Symbol); ok && isKeyword(head) {
			if _, err := env.Lookup(head.content); err != nil {
				return evalSpecialForm(head.content, x.args[1:], env)
			}
		}
		return evalApply(x.args, env)
	default:
		return finish(nil, fmt.Errorf("cannot evaluate %T", exp))
	}
}

func evalSpecialForm(name string, args []Expr, env *Environment) evalStep {
	switch name {
	case "quote":
		if len(args) != 1 {
			return finish(nil, errors.New("quote expects one argument"))
		}
		return finish(args[0], nil)
	case "quasiquote":
		if len(args) != 1 {
			return finish(nil, errors.New("quasiquote expects one argument"))
		}
		res, err := evalQuasi(args[0], 1, env)
		if err != nil {
			return finish(nil, err)
		}
		if _, ok := res.(*splice); ok {
			return finish(nil, errors.New("unquote-splicing is not allowed at top level of a quasiquote"))
		}
		return finish(res, nil)
	case "set!":
		return finish(Symbol{"ok"}, evalAssignment(args, env))
	case "define":
		return finish(Symbol{"ok"}, evalDefinition(args, env))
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
