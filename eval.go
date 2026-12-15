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
	"set!": true, "define": true, "let": true, "letrec": true, "if": true, "and": true, "or": true,
	"lambda": true, "begin": true, "defmacro": true, "cond": true,
	"map": true, "for-each": true, "filter": true, "fold": true, "eval": true, "apply": true,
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
	return env, nil
}

func sameObject(a, b Expr) bool {
	switch x := a.(type) {
	case List:
		// Non-empty lists are identical when they share the same cells.
		y, ok := b.(List)
		return ok && len(x.args) == len(y.args) && (len(x.args) == 0 || &x.args[0] == &y.args[0])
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

func evalLetrec(args []Expr, env *Environment) (Expr, error) {
	if len(args) < 2 {
		return nil, errors.New("letrec: expected bindings and a body")
	}
	bindings, ok := args[0].(List)
	if !ok {
		return nil, errors.New("letrec: expected a list of bindings")
	}

	// Every initializer captures the same scope. None runs until the body demands it.
	local := NewEnvironment(env)
	for _, binding := range bindings.args {
		name, value, err := parseBinding(binding)
		if err != nil {
			return nil, fmt.Errorf("letrec: %w", err)
		}
		if local.hasLocal(name.content) {
			return nil, fmt.Errorf("letrec: duplicate binding %s", name.content)
		}
		local.Define(name.content, delayIt(value, local))
	}
	return EvalSequence(args[1:], local)
}

func evalLet(exp []Expr, env *Environment) (Expr, error) {
	if len(exp) <= 1 {
		return nil, errors.New("let: expected (let <bindings> <body>...)")
	}
	switch x := exp[0].(type) {
	case Symbol:
		if len(exp) < 3 {
			return nil, errors.New("let: missing body")
		}
		bindings, ok := exp[1].(List)
		if !ok {
			return nil, errors.New("let: expected a list of bindings")
		}
		variables, values, err := splitVarVal(bindings.args)
		if err != nil {
			return nil, err
		}

		// The procedure can see its own name, but initial arguments capture the caller.
		recursive := NewEnvironment(env)
		proc, err := makeProcedure(List{variables}, exp[2:], recursive)
		if err != nil {
			return nil, err
		}
		recursive.Define(x.content, proc)
		return apply(proc, values, env)
	case List:
		variables, values, err := splitVarVal(x.args)
		if err != nil {
			return nil, err
		}
		lambda := List{append(
			[]Expr{List{append(
				[]Expr{Symbol{"lambda"}, List{variables}},
				exp[1:]...)}},
			values...)}
		return Eval(lambda, env)
	default:
		return nil, errors.New("let: bindings must be a list")
	}
}

func evalLetStar(exps []Expr, env *Environment) (Expr, error) {
	if len(exps) < 2 {
		return nil, errors.New("let*: expected bindings and a body")
	}
	bindings, ok := exps[0].(List)
	if !ok {
		return nil, errors.New("let*: expected a list of bindings")
	}
	body := sequenceToExp(exps[1:])
	for i := len(bindings.args) - 1; i >= 0; i-- {
		binding, ok := bindings.args[i].(List)
		if !ok || len(binding.args) != 2 {
			return nil, errors.New("let*: expected a (name value) binding")
		}
		body = List{[]Expr{Symbol{"let"}, List{[]Expr{binding}}, body}}
	}
	return Eval(body, env)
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

func evalIf(exp []Expr, env *Environment) (Expr, error) {
	if len(exp) != 3 {
		return nil, fmt.Errorf("wrong number of arguments of if, need 3, get %d", len(exp))
	}
	condition, err := actualValue(exp[0], env)
	if err != nil {
		return nil, err
	}
	c, err := evalTrue(condition)
	if err != nil {
		return nil, err
	}
	if c {
		return Eval(exp[1], env)
	} else {
		return Eval(exp[2], env)
	}
}

func evalOr(exp []Expr, env *Environment) (Expr, error) {
	if len(exp) == 0 {
		return nil, errors.New("or expects at least one argument")
	}
	for _, e := range exp {
		res, err := actualValue(e, env)
		if err != nil {
			return nil, err
		}
		r, err := evalTrue(res)
		if err != nil {
			return nil, err
		}
		if r {
			return Symbol{"true"}, nil
		}
	}
	return Symbol{"false"}, nil
}

func evalAnd(exp []Expr, env *Environment) (Expr, error) {
	if len(exp) == 0 {
		return nil, errors.New("and expects at least one argument")
	}
	for _, e := range exp {
		res, err := actualValue(e, env)
		if err != nil {
			return nil, err
		}
		r, err := evalTrue(res)
		if err != nil {
			return nil, err
		}
		if !r {
			return Symbol{"false"}, nil
		}
	}
	return Symbol{"true"}, nil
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

func EvalSequence(exprs []Expr, env *Environment) (Expr, error) {
	if len(exprs) == 0 {
		return nil, errors.New("begin body should not be empty")
	}
	// Force discarded results for their effects, leaving the final value lazy.
	last := len(exprs) - 1
	for _, e := range exprs[:last] {
		if _, err := actualValue(e, env); err != nil {
			return nil, err
		}
	}
	return Eval(exprs[last], env)
}

func evalCond(clauses []Expr, env *Environment) (Expr, error) {
	// Check syntax before running any test, including clauses after a match.
	for i, clause := range clauses {
		list, ok := clause.(List)
		if !ok || len(list.args) == 0 {
			return nil, errors.New("cond: expected a non-empty clause")
		}
		test, body := list.args[0], list.args[1:]
		if test == (Symbol{"else"}) && (i != len(clauses)-1 || len(body) == 0) {
			return nil, errors.New("cond: else must be last and have a body")
		}
		if len(body) > 0 && body[0] == (Symbol{"=>"}) && len(body) != 2 {
			return nil, errors.New("cond: => requires one recipient")
		}
	}
	for _, clause := range clauses {
		args := clause.(List).args
		test, body := args[0], args[1:]
		if test == (Symbol{"else"}) {
			return EvalSequence(body, env)
		}
		// Evaluate the test once without introducing a binding in the caller's scope.
		value, err := actualValue(test, env)
		if err != nil {
			return nil, err
		}
		match, err := evalTrue(value)
		if err != nil {
			return nil, err
		}
		if !match {
			continue
		}
		if len(body) == 0 {
			return value, nil
		}
		if body[0] == (Symbol{"=>"}) {
			proc, err := actualValue(body[1], env)
			if err != nil {
				return nil, err
			}
			return apply(proc, []Expr{asArg(value)}, env)
		}
		return EvalSequence(body, env)
	}
	return Symbol{"false"}, nil
}

func primitiveApply(proc List, args []Expr) (Expr, error) {
	if p, ok := proc.args[1].(Action); ok {
		return p.f(args)
	}
	return nil, errors.New("malformed primitive procedure")
}

func apply(proc Expr, args []Expr, env *Environment) (Expr, error) {
	switch p := proc.(type) {
	case Action:
		a, err := listOfArgValues(args, env)
		if err != nil {
			return nil, err
		}
		return p.f(a)
	case Procedure:
		a := listOfDelayedArgs(args, env)
		vars, vals, err := bindParameters(p.parameters, a)
		if err != nil {
			return nil, err
		}
		newEnv, err := p.env.Extend(vars, vals)
		if err != nil {
			return nil, err
		}
		return EvalSequence(p.body, newEnv)
	case Macro:
		vars, vals, err := bindParameters(p.para, args)
		if err != nil {
			return nil, err
		}
		newEnv, err := p.defEnv.Extend(vars, vals)
		if err != nil {
			return nil, err
		}
		expansion, err := EvalSequence(p.body, newEnv)
		if err != nil {
			return nil, fmt.Errorf("expanding %s: %w", p.name, err)
		}
		expansion, err = forceValue(expansion)
		if err != nil {
			return nil, fmt.Errorf("expanding %s: %w", p.name, err)
		}
		return Eval(expansion, env)
	}
	return nil, fmt.Errorf("invalid procedure: %s", Print(proc))
}

func evalApply(exps []Expr, env *Environment) (Expr, error) {
	procedure, err := actualValue(exps[0], env)
	if err != nil {
		return nil, err
	}
	return apply(procedure, exps[1:], env)
}

func delayIt(exps Expr, env *Environment) *Thunk {
	return &Thunk{exp: exps, env: env}
}

func listOfDelayedArgs(exps []Expr, env *Environment) []Expr {
	res := make([]Expr, len(exps))
	for k, i := range exps {
		res[k] = delayIt(i, env)
	}
	return res
}

func listOfArgValues(exps []Expr, env *Environment) ([]Expr, error) {
	res := make([]Expr, len(exps))
	var err error
	for k, i := range exps {
		res[k], err = actualValue(i, env)
		if err != nil {
			return nil, err
		}
	}
	return res, nil
}

func asArg(e Expr) Expr {
	if t, ok := e.(*Thunk); ok {
		return t
	}
	return &Thunk{state: thunkEvaluated, value: e}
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

func evalListCall(name string, args []Expr, env *Environment) (Expr, error) {
	if len(args) < 2 {
		return nil, fmt.Errorf("%s expects a procedure and at least one list", name)
	}
	proc, err := actualValue(args[0], env)
	if err != nil {
		return nil, err
	}
	lists := make([]List, len(args)-1)
	for i, arg := range args[1:] {
		value, err := actualValue(arg, env)
		if err != nil {
			return nil, err
		}
		list, ok := value.(List)
		if !ok {
			return nil, fmt.Errorf("%s expects a list at argument %d", name, i+2)
		}
		if i > 0 && len(list.args) != len(lists[0].args) {
			return nil, fmt.Errorf("%s expects lists of equal length", name)
		}
		lists[i] = list
	}
	var results []Expr
	if name == "map" {
		results = make([]Expr, len(lists[0].args))
	}
	for i := range lists[0].args {
		row := make([]Expr, len(lists))
		for j, list := range lists {
			row[j] = asArg(list.args[i])
		}
		result, err := apply(proc, row, env)
		if err != nil {
			return nil, err
		}
		result, err = forceValue(result)
		if err != nil {
			return nil, err
		}
		if name == "map" {
			results[i] = result
		}
	}
	if name == "for-each" {
		return nil, nil
	}
	return List{results}, nil
}

func evalFilter(args []Expr, env *Environment) (Expr, error) {
	if len(args) != 2 {
		return nil, errors.New("filter expects a procedure and a list")
	}
	proc, err := actualValue(args[0], env)
	if err != nil {
		return nil, err
	}
	xs, err := actualValue(args[1], env)
	if err != nil {
		return nil, err
	}
	list, ok := xs.(List)
	if !ok {
		return nil, errors.New("filter expects a list")
	}
	l := list.args
	res := []Expr{}
	for _, k := range l {
		r, err := apply(proc, []Expr{asArg(k)}, env)
		if err != nil {
			return nil, err
		}
		r, err = forceValue(r)
		if err != nil {
			return nil, err
		}
		b, err := evalTrue(r)
		if err != nil {
			return nil, err
		}
		if b {
			res = append(res, k)
		}
	}
	return List{res}, nil
}

func evalFold(args []Expr, env *Environment) (Expr, error) {
	if len(args) != 3 {
		return nil, fmt.Errorf("wrong number of arguments of fold, need 3, get %d", len(args))
	}
	proc, err := actualValue(args[0], env)
	if err != nil {
		return nil, err
	}
	init, err := actualValue(args[1], env)
	if err != nil {
		return nil, err
	}
	plist, err := actualValue(args[2], env)
	if err != nil {
		return nil, err
	}
	list, ok := plist.(List)
	if !ok {
		return nil, fmt.Errorf("fold expects a list as its third argument, got %T", plist)
	}
	for _, k := range list.args {
		init, err = apply(proc, []Expr{asArg(init), asArg(k)}, env)
		if err != nil {
			return nil, err
		}
		init, err = forceValue(init)
		if err != nil {
			return nil, err
		}
	}
	return init, nil
}

func evalFuncApply(args []Expr, env *Environment) (Expr, error) {
	if len(args) < 2 {
		return nil, fmt.Errorf("wrong number of arguments of apply, need at least 2, get %d", len(args))
	}
	proc, err := actualValue(args[0], env)
	if err != nil {
		return nil, err
	}
	argList, err := actualValue(args[len(args)-1], env)
	if err != nil {
		return nil, err
	}
	lst, ok := argList.(List)
	if !ok {
		return nil, fmt.Errorf("apply expects a list as its last argument, got %T", argList)
	}
	callArgs := make([]Expr, 0, len(args)-2+len(lst.args))
	// The prefix is unevaluated syntax. Only the final list contains values.
	callArgs = append(callArgs, args[1:len(args)-1]...)
	for _, e := range lst.args {
		callArgs = append(callArgs, asArg(e))
	}
	return apply(proc, callArgs, env)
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

func Eval(exp Expr, env *Environment) (Expr, error) {
	if exp == nil {
		return nil, nil
	}
	switch x := exp.(type) {
	case *Thunk, Number, String:
		return x, nil
	case Symbol:
		if v, err := env.Lookup(x.content); err == nil {
			return v, nil
		}
		if isKeyword(x) {
			return x, nil
		}
		return nil, fmt.Errorf("unbound variable: %s", Print(x))
	case List:
		if len(x.args) == 0 {
			return nil, errors.New("cannot evaluate an empty list")
		}
		switch y := x.args[0].(type) {
		case Symbol:
			if _, err := env.Lookup(y.content); err == nil {
				return evalApply(x.args, env)
			}
			switch y.content {
			case "quote":
				if len(x.args) != 2 {
					return nil, errors.New("quote expects one argument")
				}
				return x.args[1], nil
			case "quasiquote":
				if len(x.args) != 2 {
					return nil, errors.New("quasiquote expects one argument")
				}
				res, err := evalQuasi(x.args[1], 1, env)
				if err != nil {
					return nil, err
				}
				if _, ok := res.(*splice); ok {
					return nil, errors.New("unquote-splicing is not allowed at top level of a quasiquote")
				}
				return res, nil
			case "set!":
				return Symbol{"ok"}, evalAssignment(x.args[1:], env)
			case "define":
				return Symbol{"ok"}, evalDefinition(x.args[1:], env)
			case "let":
				return evalLet(x.args[1:], env)
			case "letrec":
				return evalLetrec(x.args[1:], env)
			case "let*":
				return evalLetStar(x.args[1:], env)
			case "if":
				return evalIf(x.args[1:], env)
			case "and":
				return evalAnd(x.args[1:], env)
			case "or":
				return evalOr(x.args[1:], env)
			case "lambda":
				if len(x.args) < 3 {
					return nil, errors.New("lambda: expected parameters and a body")
				}
				return makeProcedure(x.args[1], x.args[2:], env)
			case "begin":
				return EvalSequence(x.args[1:], env)
			case "defmacro":
				return evalDefMacro(x.args[1:], env)
			case "map", "for-each":
				return evalListCall(y.content, x.args[1:], env)
			case "filter":
				return evalFilter(x.args[1:], env)
			case "fold":
				return evalFold(x.args[1:], env)
			case "cond":
				return evalCond(x.args[1:], env)
			case "eval":
				if len(x.args) != 2 {
					return nil, errors.New("eval expects one argument")
				}
				code, err := actualValue(x.args[1], env)
				if err != nil {
					return nil, err
				}
				return Eval(code, env)
			case "apply":
				return evalFuncApply(x.args[1:], env)
			default:
				return evalApply(x.args, env)
			}
		case List:
			return evalApply(x.args, env)
		default:
			return nil, fmt.Errorf("not a procedure: %v", y)
		}
	default:
		return nil, fmt.Errorf("cannot evaluate %T", exp)
	}
}
