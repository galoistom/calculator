package scheme

import "fmt"

// Nil terminates a proper list. Go nil denotes the absence of a result.
type Nil struct{}

func (Nil) exprNode()     {}
func (Nil) Print() string { return "(listof)" }

type Pair struct {
	car, cdr Expr
	origin   *Origin
}

func (*Pair) exprNode()       {}
func (p *Pair) Print() string { return diagnosticValue(p) }

func makeList(items ...Expr) Expr { return prepend(items, Nil{}) }

func prepend(items []Expr, tail Expr) Expr {
	for i := len(items) - 1; i >= 0; i-- {
		tail = &Pair{car: items[i], cdr: tail}
	}
	return tail
}

// Scan only cdr links. A slow cursor detects cycles without forcing elements.
func spine(v Expr) (int, Expr, error) {
	slow := v
	for n := 0; ; n++ {
		p, ok := v.(*Pair)
		if !ok {
			return n, v, nil
		}
		v = p.cdr
		if n%2 == 1 {
			slow = slow.(*Pair).cdr
		}
		if next, ok := v.(*Pair); ok && next == slow {
			return 0, nil, fmt.Errorf("cyclic list")
		}
	}
}

func listLength(v Expr) (int, error) {
	n, end, err := spine(v)
	if err != nil {
		return 0, err
	}
	if end != (Nil{}) {
		return 0, fmt.Errorf("expected a proper list")
	}
	return n, nil
}

func unpack(v Expr) ([]Expr, error) {
	n, err := listLength(v)
	if err != nil {
		return nil, err
	}
	return snapshot(v, n), nil
}

// Copy the validated spine before callbacks or forcing can mutate its links.
func snapshot(v Expr, n int) []Expr {
	items := make([]Expr, n)
	for i := range items {
		p := v.(*Pair)
		items[i] = p.car
		v = p.cdr
	}
	return items
}

func registerPairs(env *Environment) {
	arities := map[string]int{
		"list": -1, "cons": 2, "pair?": 1, "list?": 1, "null?": 1,
		"set-car!": 2, "set-cdr!": 2, "length": 1,
		"list-tail": 2, "list-ref": 2, "list-set!": 3,
	}
	for name, n := range arities {
		env.Define(name, Action{name: name, arity: -1, f: func(args []Expr) (Expr, error) {
			if n >= 0 && len(args) != n {
				return nil, fmt.Errorf("%s expects %d arguments", name, n)
			}
			return pairOp(name, args)
		}})
	}
}

func pairOp(name string, args []Expr) (Expr, error) {
	switch name {
	case "list":
		return makeList(args...), nil
	case "cons":
		return &Pair{car: args[0], cdr: args[1]}, nil
	case "null?":
		return truth(args[0] == (Nil{})), nil
	case "pair?":
		_, ok := args[0].(*Pair)
		return truth(ok), nil
	case "set-car!", "set-cdr!":
		p, ok := args[0].(*Pair)
		if !ok {
			return nil, fmt.Errorf("%s expects a pair", name)
		}
		if name == "set-car!" {
			p.car = args[1]
		} else {
			p.cdr = args[1]
		}
		return Symbol{content: "ok"}, nil
	}
	n, err := listLength(args[0])
	if name == "list?" {
		return truth(err == nil), nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if name == "length" {
		return integer(n), nil
	}
	i, err := indexValue(name, args[1])
	if err != nil {
		return nil, err
	}
	if i > n || i == n && name != "list-tail" {
		return nil, fmt.Errorf("%s: index %d out of bounds", name, i)
	}
	cur := args[0]
	for range i {
		cur = cur.(*Pair).cdr
	}
	if name == "list-tail" {
		return cur, nil
	}
	p := cur.(*Pair)
	if name == "list-set!" {
		p.car = args[2]
		return args[0], nil
	}
	return p.car, nil
}
