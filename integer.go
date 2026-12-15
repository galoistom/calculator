package main

import (
	"fmt"
	"math"
)

// Arithmetic can leave an integral result in a rational or real wrapper.
func integerValue(v Value) (Integer, bool) {
	switch x := normalized(v).(type) {
	case Integer:
		return x, true
	case Real:
		i := Integer(x)
		return i, Real(i) == x
	}
	return 0, false
}

func registerNumbers(env *Environment) {
	for _, name := range []string{"integer?", "real?", "rational?", "complex?"} {
		primitive(env, name, 1, func(args []Expr) (Expr, error) {
			n, ok := args[0].(Number)
			if !ok {
				return truth(false), nil
			}
			switch name {
			case "integer?":
				_, ok = integerValue(n.value)
			case "real?", "rational?":
				switch v := n.value.(type) {
				case Complex:
					ok = v.b == 0
				case Real:
					ok = !math.IsNaN(float64(v)) && (name == "real?" || !math.IsInf(float64(v), 0))
				}
			}
			return truth(ok), nil
		})
	}
	for _, name := range []string{"quotient", "remainder", "modulo"} {
		primitive(env, name, 2, func(args []Expr) (Expr, error) {
			x, xok := args[0].(Number)
			y, yok := args[1].(Number)
			a, ai := integerValue(x.value)
			b, bi := integerValue(y.value)
			if !xok || !yok || !ai || !bi {
				return nil, fmt.Errorf("%s expects integers", name)
			}
			if b == 0 {
				return nil, fmt.Errorf("%s: division by zero", name)
			}
			if name == "quotient" {
				return Number{a / b}, nil
			}
			r := a % b
			if name == "modulo" && r != 0 && (r < 0) != (b < 0) {
				r += b
			}
			return Number{r}, nil
		})
	}
}
