package scheme

import (
	"fmt"
	"math"
	"math/big"
	"math/cmplx"
)

// Exact components are immutable after construction. Every arithmetic
// operation uses a fresh receiver, so sharing a number is safe.
type Number struct {
	re, im *big.Rat
	z      complex128
}

var zeroRat = new(big.Rat)

func (Number) exprNode()         {}
func integer(i int) Number       { return rational(big.NewRat(int64(i), 1)) }
func rational(r *big.Rat) Number { return Number{re: r, im: zeroRat} }
func (n Number) exact() bool     { return n.re != nil }
func (n Number) real() bool {
	if n.exact() {
		return n.im.Sign() == 0
	}
	return imag(n.z) == 0
}
func (n Number) integer() bool {
	if !n.real() {
		return false
	}
	if n.exact() {
		return n.re.IsInt()
	}
	return math.Trunc(real(n.z)) == real(n.z)
}
func (n Number) zero() bool {
	if n.exact() {
		return n.re.Sign() == 0 && n.im.Sign() == 0
	}
	return n.z == 0
}
func (n Number) approx() complex128 {
	if !n.exact() {
		return n.z
	}
	a, _ := n.re.Float64()
	b, _ := n.im.Float64()
	return complex(a, b)
}

func inexact(z complex128) (Number, error) {
	if cmplx.IsInf(z) || cmplx.IsNaN(z) {
		return Number{}, fmt.Errorf("non-finite numeric result")
	}
	return Number{z: z}, nil
}

// Compare mixed inputs without rounding a large exact integer to float64.
func (n Number) asExact() Number {
	if n.exact() {
		return n
	}
	return Number{re: new(big.Rat).SetFloat64(real(n.z)), im: new(big.Rat).SetFloat64(imag(n.z))}
}
func (n Number) equal(m Number) bool {
	a, b := n.asExact(), m.asExact()
	return a.re.Cmp(b.re) == 0 && a.im.Cmp(b.im) == 0
}
func mul(a, b *big.Rat) *big.Rat { return new(big.Rat).Mul(a, b) }
func add(a, b *big.Rat) *big.Rat { return new(big.Rat).Add(a, b) }
func sub(a, b *big.Rat) *big.Rat { return new(big.Rat).Sub(a, b) }

func arithmetic(op string, x, y Number) (Number, error) {
	if op == "/" && y.zero() {
		return Number{}, fmt.Errorf("division by zero")
	}
	if !x.exact() || !y.exact() {
		a, b := x.approx(), y.approx()
		switch op {
		case "+":
			return inexact(a + b)
		case "-":
			return inexact(a - b)
		case "*":
			return inexact(a * b)
		case "/":
			return inexact(a / b)
		}
	}
	a, b, c, d := x.re, x.im, y.re, y.im
	if x.real() && y.real() {
		switch op {
		case "+":
			return rational(add(a, c)), nil
		case "-":
			return rational(sub(a, c)), nil
		case "*":
			return rational(mul(a, c)), nil
		case "/":
			return rational(new(big.Rat).Quo(a, c)), nil
		}
	}
	switch op {
	case "+":
		return Number{re: add(a, c), im: add(b, d)}, nil
	case "-":
		return Number{re: sub(a, c), im: sub(b, d)}, nil
	case "*":
		return Number{re: sub(mul(a, c), mul(b, d)), im: add(mul(a, d), mul(b, c))}, nil
	default:
		den := add(mul(c, c), mul(d, d))
		return Number{re: new(big.Rat).Quo(add(mul(a, c), mul(b, d)), den), im: new(big.Rat).Quo(sub(mul(b, c), mul(a, d)), den)}, nil
	}
}

func registerNumbers(env *Environment) {
	for _, name := range []string{"exact?", "inexact?", "integer?", "rational?", "real?", "complex?"} {
		primitive(env, name, 1, func(args []Expr) (Expr, error) {
			n, ok := args[0].(Number)
			if !ok {
				return truth(false), nil
			}
			switch name {
			case "integer?":
				ok = n.integer()
			case "real?", "rational?":
				ok = n.real()
			case "exact?":
				ok = n.exact()
			case "inexact?":
				ok = !n.exact()
			}
			return truth(ok), nil
		})
	}
	for _, name := range []string{"+", "-", "*", "/", "=", "<", "<=", ">", ">=", "max", "min"} {
		env.Define(name, Action{name: name, arity: -1, f: func(args []Expr) (Expr, error) {
			if name == "+" && len(args) > 0 {
				if _, ok := args[0].(*String); ok {
					return appendStrings(args)
				}
			}
			nums := make([]Number, len(args))
			for i, arg := range args {
				n, ok := arg.(Number)
				if !ok {
					return nil, fmt.Errorf("%s expects numbers", name)
				}
				nums[i] = n
			}
			switch name {
			case "+", "-", "*", "/":
				return calculate(name, nums)
			default:
				return compareNumbers(name, nums)
			}
		}})
	}
	registerIntegerOps(env)
	registerMath(env)
	registerConversions(env)
}

func calculate(op string, ns []Number) (Expr, error) {
	if len(ns) == 0 {
		switch op {
		case "+":
			return integer(0), nil
		case "*":
			return integer(1), nil
		}
		return nil, fmt.Errorf("%s expects at least one number", op)
	}
	if len(ns) == 1 {
		if op == "-" {
			return arithmetic("-", integer(0), ns[0])
		}
		if op == "/" {
			return arithmetic("/", integer(1), ns[0])
		}
	}
	result := ns[0]
	for _, n := range ns[1:] {
		var err error
		result, err = arithmetic(op, result, n)
		if err != nil {
			return nil, err
		}
	}
	return result, nil
}

func compareNumbers(op string, ns []Number) (Expr, error) {
	extreme := op == "max" || op == "min"
	if len(ns) == 0 || !extreme && len(ns) < 2 {
		return nil, fmt.Errorf("%s: too few numbers", op)
	}
	result := ns[0]
	exact := true
	for _, n := range ns {
		if op != "=" && !n.real() {
			return nil, fmt.Errorf("%s expects real numbers", op)
		}
		exact = exact && n.exact()
	}
	for _, n := range ns[1:] {
		if op == "=" {
			if !result.equal(n) {
				return truth(false), nil
			}
			continue
		}
		cmp := result.asExact().re.Cmp(n.asExact().re)
		if extreme {
			if op == "max" && cmp < 0 || op == "min" && cmp > 0 {
				result = n
			}
			continue
		}
		if op == "<" && cmp >= 0 || op == "<=" && cmp > 0 || op == ">" && cmp <= 0 || op == ">=" && cmp < 0 {
			return truth(false), nil
		}
		result = n
	}
	if !extreme {
		return truth(true), nil
	}
	if !exact {
		return inexact(result.approx())
	}
	return result, nil
}
