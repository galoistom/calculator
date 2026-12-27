package scheme

import (
	"fmt"
	"math/big"
	"math/cmplx"
	"regexp"
	"strconv"
	"strings"
)

func (n Number) Print() string { return n.text(10) }
func floatText(x float64) string {
	s := strconv.FormatFloat(x, 'g', -1, 64)
	if !strings.ContainsAny(s, ".e") {
		s += ".0"
	}
	return s
}
func ratText(r *big.Rat, base int) string {
	s := r.Num().Text(base)
	if !r.IsInt() {
		s += "/" + r.Denom().Text(base)
	}
	return s
}
func (n Number) text(base int) string {
	var a, b string
	if n.exact() {
		a, b = ratText(n.re, base), ratText(n.im, base)
	} else {
		a, b = floatText(real(n.z)), floatText(imag(n.z))
	}
	if n.real() {
		return a
	}
	if b[0] != '-' {
		b = "+" + b
	}
	return a + b + "i"
}

func registerConversions(env *Environment) {
	for _, name := range []string{"string->number", "number->string"} {
		env.Define(name, Action{name: name, arity: -1, f: func(args []Expr) (Expr, error) {
			if len(args) < 1 || len(args) > 2 {
				return nil, fmt.Errorf("%s expects one value and optional radix", name)
			}
			base := 10
			if len(args) == 2 {
				base, _ = indexValue(name, args[1])
				if base != 2 && base != 8 && base != 10 && base != 16 {
					return nil, fmt.Errorf("%s: expected radix 2, 8, 10 or 16", name)
				}
			}
			if name == "string->number" {
				s, ok := args[0].(*String)
				if !ok {
					return nil, fmt.Errorf("%s expects a string", name)
				}
				n, err := parseNumber(s.Print(), base)
				if err != nil {
					return truth(false), nil
				}
				return n, nil
			}
			n, ok := args[0].(Number)
			if !ok {
				return nil, fmt.Errorf("%s expects a number", name)
			}
			if base != 10 && !n.exact() {
				return nil, fmt.Errorf("nondecimal output requires an exact number")
			}
			return newString(n.text(base)), nil
		}})
	}
}

var decimal = regexp.MustCompile("^[+-]?([0-9]+([.][0-9]*)?|[.][0-9]+)(e[+-]?[0-9]+)?$")

func parseNumber(input string, base int) (Number, error) {
	s := strings.ToLower(input)
	invalid := fmt.Errorf("invalid number %q", input)
	mode := byte(0)
	radix := false
	for len(s) >= 2 && s[0] == '#' {
		switch s[1] {
		case 'e', 'i':
			if mode != 0 {
				return Number{}, invalid
			}
			mode = s[1]
		case 'b', 'o', 'd', 'x':
			if radix {
				return Number{}, invalid
			}
			radix = true
			base = map[byte]int{'b': 2, 'o': 8, 'd': 10, 'x': 16}[s[1]]
		default:
			return Number{}, invalid
		}
		s = s[2:]
	}
	// Accept the Scheme exponent markers without treating hexadecimal
	// digits d, e and f as exponents. All inexact precisions use float64.
	if base == 10 && strings.ContainsAny(s, "sfdl") {
		s = strings.Map(func(r rune) rune {
			switch r {
			case 's', 'f', 'd', 'l':
				return 'e'
			}
			return r
		}, s)
	}
	if radius, angle, ok := strings.Cut(s, "@"); ok {
		a, err := parseScalar(radius, base, mode)
		if err != nil {
			return Number{}, err
		}
		b, err := parseScalar(angle, base, mode)
		if err != nil {
			return Number{}, err
		}
		return polar(a, b, mode == 'e')
	}
	if !strings.HasSuffix(s, "i") {
		return parseScalar(s, base, mode)
	}
	s = strings.TrimSuffix(s, "i")
	split := -1
	for i := range len(s) {
		if (s[i] == '+' || s[i] == '-') && (i == 0 || base != 10 || s[i-1] != 'e') {
			split = i
		}
	}
	if split < 0 {
		return Number{}, invalid
	}
	a, b := s[:split], s[split:]
	if a == "" {
		a = "0"
	}
	if b == "+" || b == "-" {
		b += "1"
	}
	x, err := parseScalar(a, base, mode)
	if err != nil {
		return Number{}, err
	}
	y, err := parseScalar(b, base, mode)
	if err != nil {
		return Number{}, err
	}
	return rectangular(x, y)
}

func parseScalar(s string, base int, mode byte) (Number, error) {
	invalid := fmt.Errorf("invalid number %q", s)
	if strings.Contains(s, "#") {
		// Trailing unknown digits stand for zero and imply inexactness.
		if !validPlaceholders(s, base) {
			return Number{}, invalid
		}
		s = strings.ReplaceAll(s, "#", "0")
		if mode == 0 {
			mode = 'i'
		}
	}
	if base == 10 && strings.ContainsAny(s, ".e") {
		if !decimal.MatchString(s) {
			return Number{}, invalid
		}
		if mode != 'e' {
			f, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return Number{}, invalid
			}
			return inexact(complex(f, 0))
		}
		r, ok := new(big.Rat).SetString(s)
		if !ok {
			return Number{}, invalid
		}
		return rational(r), nil
	}
	p, q, fraction := strings.Cut(s, "/")
	num, ok := new(big.Int).SetString(p, base)
	if !ok {
		return Number{}, invalid
	}
	den := big.NewInt(1)
	if fraction {
		if strings.HasPrefix(q, "-") || strings.HasPrefix(q, "+") {
			return Number{}, invalid
		}
		if _, ok := den.SetString(q, base); !ok {
			return Number{}, invalid
		}
		if den.Sign() == 0 {
			return Number{}, fmt.Errorf("division by zero")
		}
	}
	return withExactness(new(big.Rat).SetFrac(num, den), mode != 'i')
}

func rectangular(a, b Number) (Number, error) {
	if a.exact() && b.exact() {
		return Number{re: a.re, im: b.re}, nil
	}
	return inexact(complex(real(a.approx()), real(b.approx())))
}
func polar(r, theta Number, exact bool) (Number, error) {
	if theta.zero() && exact {
		return r, nil
	}
	z, err := inexact(cmplx.Rect(real(r.approx()), real(theta.approx())))
	if err != nil {
		return Number{}, err
	}
	if exact {
		return z.asExact(), nil
	}
	return z, nil
}

// In each unsigned field, a placeholder needs a preceding digit.
// No significant digits may follow it, even across a decimal point.
func validPlaceholders(s string, base int) bool {
	if base == 10 {
		mantissa, exponent, _ := strings.Cut(s, "e")
		if strings.Contains(exponent, "#") {
			return false
		}
		s = mantissa
	}
	for field := range strings.SplitSeq(s, "/") {
		digit, unknown := false, false
		for _, r := range field {
			switch r {
			case '#':
				if !digit {
					return false
				}
				unknown = true
			case '.', '+', '-':
			default:
				if unknown {
					return false
				}
				digit = true
			}
		}
	}
	return true
}
