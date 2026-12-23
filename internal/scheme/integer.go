package scheme

import (
	"fmt"
	"math/big"
)

func registerIntegerOps(env *Environment) {
	for _, name := range []string{"quotient", "remainder", "modulo", "mod"} {
		primitive(env, name, 2, func(args []Expr) (Expr, error) {
			x, ok := args[0].(Number)
			y, ok2 := args[1].(Number)
			if !ok || !ok2 || !x.integer() || !y.integer() {
				return nil, fmt.Errorf("%s expects integers", name)
			}
			if y.zero() {
				return nil, fmt.Errorf("%s: division by zero", name)
			}
			a, b := x.asExact().re.Num(), y.asExact().re.Num()
			r := new(big.Int)
			if name == "quotient" {
				r.Quo(a, b)
			} else {
				r.Rem(a, b)
				if name == "modulo" && r.Sign() != 0 && r.Sign() != b.Sign() {
					r.Add(r, b)
				}
			}
			return withExactness(new(big.Rat).SetInt(r), x.exact() && y.exact())
		})
	}
	for _, name := range []string{"numerator", "denominator", "floor", "ceiling", "truncate", "round", "int"} {
		primitive(env, name, 1, func(args []Expr) (Expr, error) {
			n, ok := args[0].(Number)
			if !ok || !n.real() {
				return nil, fmt.Errorf("%s expects a real number", name)
			}
			r := n.asExact().re
			q, rem := new(big.Int), new(big.Int)
			q.QuoRem(r.Num(), r.Denom(), rem)
			switch name {
			case "numerator":
				q = r.Num()
			case "denominator":
				q = r.Denom()
			case "floor":
				if rem.Sign() < 0 {
					q.Sub(q, big.NewInt(1))
				}
			case "ceiling":
				if rem.Sign() > 0 {
					q.Add(q, big.NewInt(1))
				}
			case "round":
				twice := new(big.Int).Lsh(new(big.Int).Abs(rem), 1)
				cmp := twice.Cmp(r.Denom())
				if cmp > 0 || cmp == 0 && q.Bit(0) == 1 {
					q.Add(q, big.NewInt(int64(rem.Sign())))
				}
			}
			return withExactness(new(big.Rat).SetInt(q), n.exact() || name == "int")
		})
	}
}

func withExactness(r *big.Rat, exact bool) (Number, error) {
	n := rational(r)
	if exact {
		return n, nil
	}
	return inexact(n.approx())
}
