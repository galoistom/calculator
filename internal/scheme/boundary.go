package scheme

import (
	"fmt"
	"strings"
)

// An inference node points to the first operand it can guard in the
// expanded program. Delay rewriting until the entire program checks.
type boundarySites map[*Pair]*Pair

func (s boundarySites) install(plan Expr, execute bool) error {
	rows, err := unpack(plan)
	if err != nil {
		return err
	}
	for _, row := range rows {
		parts, err := unpack(row)
		if err != nil || len(parts) != 3 {
			return fmt.Errorf("invalid boundary plan")
		}
		source, ok := parts[0].(*Pair)
		if !ok {
			return fmt.Errorf("unsupported dynamic boundary without a source expression")
		}
		slot := s[source]
		i, err := indexValue("boundary", parts[1])
		if err != nil {
			return err
		}
		for ; slot != nil && i > 0; i-- {
			slot, _ = slot.cdr.(*Pair)
		}
		if slot == nil {
			return source.origin.wrap(fmt.Errorf("unsupported higher-order dynamic boundary, cast the value before passing it"))
		}
		test, err := boundaryTest(parts[2])
		if err != nil {
			return source.origin.wrap(err)
		}
		if !execute {
			continue
		}
		want, err := render(parts[2], writeMode)
		if err != nil {
			return err
		}
		origin := source.origin
		check := Action{name: "boundary", arity: 1, f: func(args []Expr) (Expr, error) {
			if len(args) != 1 {
				return nil, fmt.Errorf("boundary expects one value")
			}
			v := args[0]
			if test(v) {
				return v, nil
			}
			return nil, origin.wrap(fmt.Errorf("dynamic boundary: expected %s, got %s", want, boundaryDescription(v)))
		}}
		// A delayed argument now delays the check as well. The action runs
		// inside the normal evaluator and shares its continuation frames.
		slot.car = &Pair{car: check, cdr: makeList(slot.car), origin: source.origin}
	}
	return nil
}

func boundaryDescription(v Expr) string {
	if t, ok := v.(*Tuple); ok {
		names := []string{"Tuple"}
		for _, field := range t.elements {
			names = append(names, boundaryKind(field))
		}
		return "(" + strings.Join(names, " ") + ")"
	}
	return boundaryKind(v)
}

func boundaryKind(v Expr) string {
	switch v.(type) {
	case nil:
		return "Void"
	case *Pair:
		return "Pair"
	case *Vector:
		return "Vector"
	case *Tuple:
		return "Tuple"
	case *Promise:
		return "Promise"
	case *dataValue:
		return "data " + v.(*dataValue).tag.family.name.content
	case *Port:
		return "Port"
	case eofObject:
		return "EOF"
	case Action, contextualAction, Procedure, *dataProc, *Continuation, *VMClosure, *VMContinuation:
		return "Procedure"
	}
	if t, err := literalType(v); err == nil {
		return t.(Symbol).content
	}
	return fmt.Sprintf("%T", v)
}

type valueTest func(Expr) bool

// Only immutable products can be checked recursively without proxies.
// Pair is a read-only shape whose fields have type Any.
func boundaryTest(t Expr) (valueTest, error) {
	if name, ok := t.(Symbol); ok {
		switch name.content {
		case "Any", "Dynamic":
			return func(Expr) bool { return true }, nil
		case "truthy":
			return isTrue, nil
		case "integer?":
			return func(v Expr) bool { n, ok := v.(Number); return ok && n.integer() }, nil
		case "Nothing":
			return func(Expr) bool { return false }, nil
		case "Boolean":
			return func(v Expr) bool { _, ok := v.(Boolean); return ok }, nil
		case "Number", "Complex", "Real", "Rational", "Integer":
			return func(v Expr) bool {
				n, ok := v.(Number)
				if !ok {
					return false
				}
				switch name.content {
				case "Integer":
					return n.exact() && n.integer()
				case "Rational":
					return n.exact() && n.real()
				case "Real":
					return n.real()
				default:
					return true
				}
			}, nil
		case "Syntax", "Void", "True", "False", "Null", "String", "Symbol", "Char", "Port", "EOF", "Pair":
			return func(v Expr) bool { return boundaryKind(v) == name.content }, nil
		}
	} else if p, ok := t.(*Pair); ok {
		xs, err := unpack(p.cdr)
		if err != nil {
			return nil, err
		}
		switch {
		case named(p.car, "quote") && len(xs) == 1:
			return func(v Expr) bool { return sameObject(v, xs[0]) }, nil
		case named(p.car, "TVar"), named(p.car, "Bound"), named(p.car, "Hole"):
			return nil, fmt.Errorf("dynamic boundary requires a concrete type")
		case named(p.car, "->"), named(p.car, "All"), named(p.car, "Promise"):
			return nil, fmt.Errorf("unsupported higher-order dynamic boundary: %s", Print(p.car))
		case named(p.car, "Vectorof"), named(p.car, "Vector"), named(p.car, "Pairof"), named(p.car, "Listof"), named(p.car, "List"):
			return nil, fmt.Errorf("unsupported mutable dynamic boundary: %s", Print(p.car))
		case named(p.car, "U"), named(p.car, "Tuple"):
			tests := make([]valueTest, len(xs))
			for i, x := range xs {
				tests[i], err = boundaryTest(x)
				if err != nil {
					return nil, err
				}
			}
			if named(p.car, "U") {
				return func(v Expr) bool {
					for _, test := range tests {
						if test(v) {
							return true
						}
					}
					return false
				}, nil
			}
			return func(v Expr) bool {
				tuple, ok := v.(*Tuple)
				if !ok || len(tuple.elements) != len(tests) {
					return false
				}
				for i, test := range tests {
					if !test(tuple.elements[i]) {
						return false
					}
				}
				return true
			}, nil
		}
	}
	return nil, fmt.Errorf("unsupported dynamic boundary: %s", Print(t))
}

// A typed eval cannot write through the caller's lexical environment.
// This is binding isolation, not a sandbox for side effects.
func typedEval(args []Expr, caller *Environment) evalStep {
	if len(args) != 1 {
		return finish(nil, fmt.Errorf("typed eval expects one argument"))
	}
	return await("typed eval", tailEval(args[0], caller), func(code Expr) evalStep {
		local, err := InitEnvironment()
		if err != nil {
			return finish(nil, err)
		}
		return evalGenerated(code, local)
	})
}
