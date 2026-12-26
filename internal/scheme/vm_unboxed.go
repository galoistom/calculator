package scheme

import (
	"math"
	"math/cmplx"
)

// vmValTag discriminates unboxed scalar values stored directly in the VM stack
// from boxed Expr heap references.
type vmValTag uint8

const (
	vmValExpr  vmValTag = iota // reference value in ref (may be nil for unused slot)
	vmValInt                   // exact int64 stored directly in num (zero heap alloc, zero GC pointer)
	vmValFloat                 // inexact real float64 stored in math.Float64bits(num)
	vmValBool                  // Boolean stored in num (0 = false, 1 = true)
)

// vmVal is the unboxed VM stack slot representation.
// Scalar ints, real floats, and booleans live directly in num with ref == nil,
// eliminating big.Rat/big.Int allocations and Expr interface boxing on hot loops.
type vmVal struct {
	tag vmValTag
	num uint64
	ref Expr
}

var (
	vmValTrue  = vmVal{tag: vmValBool, num: 1}
	vmValFalse = vmVal{tag: vmValBool, num: 0}
	vmValNil   = vmVal{tag: vmValExpr, ref: Nil{}}
)

func vmValFromInt(n int64) vmVal {
	return vmVal{tag: vmValInt, num: uint64(n)}
}

func vmValFromFloat(f float64) vmVal {
	return vmVal{tag: vmValFloat, num: math.Float64bits(f)}
}

func vmValFromBool(b bool) vmVal {
	if b {
		return vmValTrue
	}
	return vmValFalse
}

// vmValFromExpr unboxes exact int64 Numbers, real float64 Numbers, and Booleans.
// All other Expr values are stored directly in ref.
func vmValFromExpr(e Expr) vmVal {
	switch v := e.(type) {
	case Boolean:
		if v {
			return vmValTrue
		}
		return vmValFalse
	case Number:
		if v.exact() {
			if v.im.Sign() == 0 && v.re.IsInt() {
				num := v.re.Num()
				if num.IsInt64() {
					return vmVal{tag: vmValInt, num: uint64(num.Int64())}
				}
			}
		} else if imag(v.z) == 0 {
			return vmVal{tag: vmValFloat, num: math.Float64bits(real(v.z))}
		}
	}
	return vmVal{tag: vmValExpr, ref: e}
}

// toExpr materializes an Expr for boundaries leaving the unboxed VM stack
// (external Go primitives, globals, upvalues, cons cells, and VM return values).
func (v vmVal) toExpr() Expr {
	switch v.tag {
	case vmValInt:
		return fastIntExpr(int64(v.num))
	case vmValFloat:
		return Number{z: complex(math.Float64frombits(v.num), 0)}
	case vmValBool:
		return Boolean(v.num != 0)
	default:
		return v.ref
	}
}

func (v vmVal) isFalse() bool {
	if v.tag == vmValBool {
		return v.num == 0
	}
	if v.tag == vmValExpr {
		b, ok := v.ref.(Boolean)
		return ok && !bool(b)
	}
	return false
}

func (v vmVal) isUninitialized() bool {
	return v.tag == vmValExpr && v.ref == uninitializedSentinel
}

// execUnboxedTypedBinary runs a statically specialized typed binary op directly on
// unboxed vmVal operands. Returns (result, true) on success or (zero, false) to
// fall back to execFastBinary (e.g. int64 overflow, NaN/Inf, or unexpected dynamic type).
func execUnboxedTypedBinary(tk typedOpKind, left, right vmVal) (vmVal, bool) {
	switch tk {
	case typedAddInt:
		if left.tag == vmValInt && right.tag == vmValInt {
			a, b := int64(left.num), int64(right.num)
			r := a + b
			if (a^r)&(b^r) >= 0 {
				return vmVal{tag: vmValInt, num: uint64(r)}, true
			}
		}
	case typedSubInt:
		if left.tag == vmValInt && right.tag == vmValInt {
			a, b := int64(left.num), int64(right.num)
			r := a - b
			if (a^b)&(a^r) >= 0 {
				return vmVal{tag: vmValInt, num: uint64(r)}, true
			}
		}
	case typedMulInt:
		if left.tag == vmValInt && right.tag == vmValInt {
			a, b := int64(left.num), int64(right.num)
			if a == 0 || b == 0 {
				return vmVal{tag: vmValInt, num: 0}, true
			}
			r := a * b
			if r/b == a && !(a == -1 && b == math.MinInt64) && !(b == -1 && a == math.MinInt64) {
				return vmVal{tag: vmValInt, num: uint64(r)}, true
			}
		}
	case typedLtInt:
		if left.tag == vmValInt && right.tag == vmValInt {
			return vmValFromBool(int64(left.num) < int64(right.num)), true
		}
	case typedLeInt:
		if left.tag == vmValInt && right.tag == vmValInt {
			return vmValFromBool(int64(left.num) <= int64(right.num)), true
		}
	case typedGtInt:
		if left.tag == vmValInt && right.tag == vmValInt {
			return vmValFromBool(int64(left.num) > int64(right.num)), true
		}
	case typedGeInt:
		if left.tag == vmValInt && right.tag == vmValInt {
			return vmValFromBool(int64(left.num) >= int64(right.num)), true
		}
	case typedEqInt:
		if left.tag == vmValInt && right.tag == vmValInt {
			return vmValFromBool(left.num == right.num), true
		}
	case typedAddFloat:
		if left.tag == vmValFloat && right.tag == vmValFloat {
			r := math.Float64frombits(left.num) + math.Float64frombits(right.num)
			if !math.IsInf(r, 0) && !math.IsNaN(r) {
				return vmValFromFloat(r), true
			}
		}
	case typedSubFloat:
		if left.tag == vmValFloat && right.tag == vmValFloat {
			r := math.Float64frombits(left.num) - math.Float64frombits(right.num)
			if !math.IsInf(r, 0) && !math.IsNaN(r) {
				return vmValFromFloat(r), true
			}
		}
	case typedMulFloat:
		if left.tag == vmValFloat && right.tag == vmValFloat {
			r := math.Float64frombits(left.num) * math.Float64frombits(right.num)
			if !math.IsInf(r, 0) && !math.IsNaN(r) {
				return vmValFromFloat(r), true
			}
		}
	}
	return vmVal{}, false
}

// execUnboxedBinary runs common binary arithmetic/comparison fast ops directly on
// unboxed vmVal scalars (including dynamic loops where static types aren't proven,
// such as escaping recursive functions like fib/sum/fsum).
func execUnboxedBinary(fk fastOpKind, left, right vmVal) (vmVal, bool) {
	if left.tag == vmValInt && right.tag == vmValInt {
		a, b := int64(left.num), int64(right.num)
		switch fk {
		case fastAdd:
			r := a + b
			if (a^r)&(b^r) >= 0 {
				return vmVal{tag: vmValInt, num: uint64(r)}, true
			}
		case fastSub:
			r := a - b
			if (a^b)&(a^r) >= 0 {
				return vmVal{tag: vmValInt, num: uint64(r)}, true
			}
		case fastMul:
			if a == 0 || b == 0 {
				return vmVal{tag: vmValInt, num: 0}, true
			}
			r := a * b
			if r/b == a && !(a == -1 && b == math.MinInt64) && !(b == -1 && a == math.MinInt64) {
				return vmVal{tag: vmValInt, num: uint64(r)}, true
			}
		case fastEqNum:
			return vmValFromBool(a == b), true
		case fastDiv:
			if b != 0 && a%b == 0 && !(a == math.MinInt64 && b == -1) {
				return vmVal{tag: vmValInt, num: uint64(a / b)}, true
			}
		case fastQuotient:
			if b != 0 && !(a == math.MinInt64 && b == -1) {
				return vmVal{tag: vmValInt, num: uint64(a / b)}, true
			}
		case fastRemainder:
			if b != 0 && !(a == math.MinInt64 && b == -1) {
				return vmVal{tag: vmValInt, num: uint64(a % b)}, true
			}
		case fastModulo:
			if b != 0 && !(a == math.MinInt64 && b == -1) {
				r := a % b
				if r != 0 && ((r < 0) != (b < 0)) {
					r += b
				}
				return vmVal{tag: vmValInt, num: uint64(r)}, true
			}
		case fastLt:
			return vmValFromBool(a < b), true
		case fastLe:
			return vmValFromBool(a <= b), true
		case fastGt:
			return vmValFromBool(a > b), true
		case fastGe:
			return vmValFromBool(a >= b), true
		case fastEqP, fastEqvP:
			return vmValFromBool(a == b), true
		}
		return vmVal{}, false
	}
	if left.tag == vmValFloat && right.tag == vmValFloat {
		a, b := math.Float64frombits(left.num), math.Float64frombits(right.num)
		switch fk {
		case fastAdd:
			r := a + b
			if !cmplx.IsInf(complex(r, 0)) && !cmplx.IsNaN(complex(r, 0)) {
				return vmValFromFloat(r), true
			}
		case fastSub:
			r := a - b
			if !math.IsInf(r, 0) && !math.IsNaN(r) {
				return vmValFromFloat(r), true
			}
		case fastMul:
			r := a * b
			if !math.IsInf(r, 0) && !math.IsNaN(r) {
				return vmValFromFloat(r), true
			}
		case fastDiv:
			if b != 0 {
				r := a / b
				if !math.IsInf(r, 0) && !math.IsNaN(r) {
					return vmValFromFloat(r), true
				}
			}
		case fastEqNum, fastEqvP:
			return vmValFromBool(a == b), true
		case fastLt:
			return vmValFromBool(a < b), true
		case fastLe:
			return vmValFromBool(a <= b), true
		case fastGt:
			return vmValFromBool(a > b), true
		case fastGe:
			return vmValFromBool(a >= b), true
		}
		return vmVal{}, false
	}
	switch fk {
	case fastEqP, fastEqvP:
		if left.tag == vmValBool && right.tag == vmValBool {
			return vmValFromBool(left.num == right.num), true
		}
		if left.tag != right.tag && left.tag != vmValExpr && right.tag != vmValExpr {
			return vmValFalse, true
		}
	case fastStringRef:
		if left.tag == vmValExpr && right.tag == vmValInt {
			if s, ok := left.ref.(*String); ok {
				idx := int64(right.num)
				if idx >= 0 && idx < int64(len(s.chars)) {
					return vmVal{tag: vmValExpr, ref: Character(s.chars[idx])}, true
				}
			}
		}
	case fastVectorRef:
		if left.tag == vmValExpr && right.tag == vmValInt {
			if v, ok := left.ref.(*Vector); ok {
				idx := int64(right.num)
				if idx >= 0 && idx < int64(len(v.elements)) {
					return vmValFromExpr(v.elements[idx]), true
				}
			}
		}
	}
	return vmVal{}, false
}

// execUnboxedUnary handles unboxed unary fast ops without boxing scalar operands.
func execUnboxedUnary(fk fastOpKind, v vmVal) (vmVal, bool) {
	switch fk {
	case fastNot:
		return vmValFromBool(v.isFalse()), true
	case fastNullP:
		if v.tag != vmValExpr {
			return vmValFalse, true
		}
		_, ok := v.ref.(Nil)
		return vmValFromBool(ok), true
	case fastPairP:
		if v.tag != vmValExpr {
			return vmValFalse, true
		}
		_, ok := v.ref.(*Pair)
		return vmValFromBool(ok), true
	case fastStringLen:
		if v.tag == vmValExpr {
			if s, ok := v.ref.(*String); ok {
				return vmValFromInt(int64(len(s.chars))), true
			}
		}
	case fastVectorLen:
		if v.tag == vmValExpr {
			if vec, ok := v.ref.(*Vector); ok {
				return vmValFromInt(int64(len(vec.elements))), true
			}
		}
	case fastLength:
		if v.tag == vmValExpr {
			cur := v.ref
			for n := int64(0); n < 4096; n++ {
				if cur == (Nil{}) {
					return vmValFromInt(n), true
				}
				p, ok := cur.(*Pair)
				if !ok {
					return vmVal{}, false
				}
				cur = p.cdr
			}
		}
	case fastAbs:
		if v.tag == vmValInt {
			n := int64(v.num)
			if n != math.MinInt64 {
				if n < 0 {
					n = -n
				}
				return vmValFromInt(n), true
			}
		} else if v.tag == vmValFloat {
			return vmValFromFloat(math.Abs(math.Float64frombits(v.num))), true
		}
	}
	return vmVal{}, false
}

// exprSliceFromVMVals materializes a fresh []Expr slice for calling external Go primitives.
func exprSliceFromVMVals(vals []vmVal) []Expr {
	out := make([]Expr, len(vals))
	for i, v := range vals {
		out[i] = v.toExpr()
	}
	return out
}
