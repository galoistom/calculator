package scheme

import (
	"fmt"
	"math"
	"math/big"
	"math/cmplx"
)

func registerMath(env *Environment) {
	for _, name := range []string{
		"exact->inexact", "inexact->exact", "real-part", "imag-part", "magnitude", "abs", "angle",
		"sqrt", "exp", "log", "ln", "sin", "cos", "tan", "asin", "acos", "arcsin", "arccos", "atan",
		"expt", "pow", "c", "make-rectangular", "make-polar", "rationalize",
	} {
		env.Define(name, Action{name: name, arity: -1, f: func(args []Expr) (Expr, error) {
			binary := false
			switch name {
			case "expt", "pow", "c", "make-rectangular", "make-polar", "rationalize":
				binary = true
			case "atan":
				binary = len(args) == 2
			}
			if binary && len(args) != 2 || !binary && len(args) != 1 {
				return nil, fmt.Errorf("%s: wrong number of arguments", name)
			}
			x, ok := args[0].(Number)
			if !ok {
				return nil, fmt.Errorf("%s expects numbers", name)
			}
			if !binary {
				return unaryMath(name, x)
			}
			y, ok := args[1].(Number)
			if !ok {
				return nil, fmt.Errorf("%s expects numbers", name)
			}
			if name == "pow" || name == "expt" {
				return power(x, y)
			}
			if !x.real() || !y.real() {
				return nil, fmt.Errorf("%s expects real numbers", name)
			}
			switch name {
			case "make-polar":
				return polar(x, y, false)
			case "atan":
				return inexact(complex(math.Atan2(real(x.approx()), real(y.approx())), 0))
			case "rationalize":
				tolerance := new(big.Rat).Abs(y.asExact().re)
				a := x.asExact().re
				return withExactness(simplest(sub(a, tolerance), add(a, tolerance)), x.exact() && y.exact())
			default:
				return rectangular(x, y)
			}
		}})
	}
}

func unaryMath(name string, x Number) (Number, error) {
	switch name {
	case "inexact->exact":
		return x.asExact(), nil
	case "exact->inexact":
		return inexact(x.approx())
	case "real-part":
		if x.exact() {
			return rational(x.re), nil
		}
		return inexact(complex(real(x.z), 0))
	case "imag-part":
		if x.exact() {
			return rational(x.im), nil
		}
		return inexact(complex(imag(x.z), 0))
	case "abs", "magnitude":
		if x.exact() {
			if x.real() {
				return rational(new(big.Rat).Abs(x.re)), nil
			}
			return squareRoot(add(mul(x.re, x.re), mul(x.im, x.im)))
		}
		return inexact(complex(cmplx.Abs(x.z), 0))
	case "sqrt":
		if x.exact() {
			if x.real() {
				root, err := squareRoot(new(big.Rat).Abs(x.re))
				if err != nil || x.re.Sign() >= 0 {
					return root, err
				}
				return rectangular(integer(0), root)
			}
			// For z=a+bi, the principal root has real part sqrt((|z|+a)/2).
			// If that part is rational, b/(2*real) gives the imaginary part exactly.
			norm := add(mul(x.re, x.re), mul(x.im, x.im))
			if length, ok := perfectRoot(norm); ok {
				two := big.NewRat(2, 1)
				if re, ok := perfectRoot(new(big.Rat).Quo(add(length, x.re), two)); ok {
					return Number{re: re, im: new(big.Rat).Quo(x.im, mul(two, re))}, nil
				}
			}
		}
	}
	a := x.approx()
	var z complex128
	switch name {
	case "sqrt":
		z = cmplx.Sqrt(a)
	case "angle":
		z = complex(cmplx.Phase(a), 0)
	case "exp":
		z = cmplx.Exp(a)
	case "log", "ln":
		z = cmplx.Log(a)
	case "sin":
		z = cmplx.Sin(a)
	case "cos":
		z = cmplx.Cos(a)
	case "tan":
		z = cmplx.Tan(a)
	case "asin", "arcsin":
		z = cmplx.Asin(a)
	case "acos", "arccos":
		z = cmplx.Acos(a)
	case "atan":
		z = cmplx.Atan(a)
	}
	return inexact(z)
}

func perfectRoot(x *big.Rat) (*big.Rat, bool) {
	p := new(big.Int).Sqrt(x.Num())
	q := new(big.Int).Sqrt(x.Denom())
	r := new(big.Rat).SetFrac(p, q)
	return r, mul(r, r).Cmp(x) == 0
}

func squareRoot(x *big.Rat) (Number, error) {
	if r, ok := perfectRoot(x); ok {
		return rational(r), nil
	}
	f, _ := new(big.Float).Sqrt(new(big.Float).SetRat(x)).Float64()
	return inexact(complex(f, 0))
}

func power(x, y Number) (Number, error) {
	if x.zero() && y.real() && y.asExact().re.Sign() < 0 {
		return Number{}, fmt.Errorf("division by zero")
	}
	if y.exact() && y.real() && y.re.Cmp(big.NewRat(1, 2)) == 0 {
		return unaryMath("sqrt", x)
	}
	if !x.exact() || !y.exact() || !y.integer() {
		a, b := x.approx(), y.approx()
		if x.real() && y.real() && (real(a) >= 0 || y.integer()) {
			return inexact(complex(math.Pow(real(a), real(b)), 0))
		}
		return inexact(cmplx.Pow(a, b))
	}
	e := y.re.Num()
	if e.Sign() < 0 {
		e = new(big.Int).Abs(e)
		var err error
		x, err = arithmetic("/", integer(1), x)
		if err != nil {
			return Number{}, err
		}
	}
	// Bound the size of intermediates before squaring again. A tiny
	// expression such as (expt 2 100000000000) could otherwise exhaust memory.
	const maxBits = 1 << 24
	result := integer(1)
	for i := range e.BitLen() {
		if e.Bit(i) != 0 {
			result, _ = arithmetic("*", result, x)
		}
		for _, part := range []*big.Rat{x.re, x.im, result.re, result.im} {
			if part.Num().BitLen() > maxBits || part.Denom().BitLen() > maxBits {
				return Number{}, fmt.Errorf("expt: result exceeds %d bits", maxBits)
			}
		}
		if i+1 < e.BitLen() {
			x, _ = arithmetic("*", x, x)
		}
	}
	return result, nil
}

// The common continued-fraction prefix determines the simplest rational
// in a closed interval. Inverting positive remainders reverses the bounds.
func simplest(lo, hi *big.Rat) *big.Rat {
	if lo.Sign() <= 0 && hi.Sign() >= 0 {
		return zeroRat
	}
	if hi.Sign() < 0 {
		return new(big.Rat).Neg(simplest(new(big.Rat).Neg(hi), new(big.Rat).Neg(lo)))
	}
	var prefix []*big.Rat
	for !lo.IsInt() {
		floor := new(big.Int).Quo(lo.Num(), lo.Denom())
		next := new(big.Rat).SetInt(new(big.Int).Add(floor, big.NewInt(1)))
		if next.Cmp(hi) <= 0 {
			lo = next
			break
		}
		f := new(big.Rat).SetInt(floor)
		prefix = append(prefix, f)
		lo, hi = new(big.Rat).Inv(sub(hi, f)), new(big.Rat).Inv(sub(lo, f))
	}
	for i := len(prefix) - 1; i >= 0; i-- {
		lo = add(prefix[i], new(big.Rat).Inv(lo))
	}
	return lo
}
