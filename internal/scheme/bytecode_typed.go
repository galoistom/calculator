package scheme

import (
	"fmt"
	"math"
	"strings"
)

// bcType is a lightweight static type lattice for bytecode abstract interpretation.
// The zero value is bcTypeUnknown so uninitialized entries are conservatively top.
type bcType uint8

const (
	bcTypeUnknown bcType = iota
	bcTypeInt            // exact real integer (Number with re != nil, im == 0, re.IsInt())
	bcTypeFloat          // inexact real float (Number with re == nil, imag(z) == 0)
	bcTypeBool           // Boolean
	bcTypePair           // *Pair
	bcTypeString         // *String
	bcTypeNil            // Nil{}
)

func (t bcType) String() string {
	switch t {
	case bcTypeInt:
		return "int"
	case bcTypeFloat:
		return "float"
	case bcTypeBool:
		return "bool"
	case bcTypePair:
		return "pair"
	case bcTypeString:
		return "string"
	case bcTypeNil:
		return "nil"
	default:
		return "unknown"
	}
}

func joinBcType(a, b bcType) bcType {
	if a == b {
		return a
	}
	return bcTypeUnknown
}

func bcTypeOfExpr(e Expr) bcType {
	switch v := e.(type) {
	case Number:
		if v.exact() {
			if v.im.Sign() == 0 && v.re.IsInt() {
				return bcTypeInt
			}
			return bcTypeUnknown
		}
		if imag(v.z) == 0 {
			return bcTypeFloat
		}
		return bcTypeUnknown
	case Boolean:
		return bcTypeBool
	case Nil:
		return bcTypeNil
	case *Pair:
		return bcTypePair
	case *String:
		return bcTypeString
	default:
		return bcTypeUnknown
	}
}

// typedOpKind identifies a type-specialized binary primitive site discovered by
// abstract interpretation over a VMProto's bytecode.
type typedOpKind uint8

const (
	typedNone typedOpKind = iota
	typedAddInt
	typedSubInt
	typedMulInt
	typedLtInt
	typedLeInt
	typedGtInt
	typedGeInt
	typedEqInt
	typedAddFloat
	typedSubFloat
	typedMulFloat
)

func (op typedOpKind) String() string {
	switch op {
	case typedAddInt:
		return "+.int"
	case typedSubInt:
		return "-.int"
	case typedMulInt:
		return "*.int"
	case typedLtInt:
		return "<.int"
	case typedLeInt:
		return "<=.int"
	case typedGtInt:
		return ">.int"
	case typedGeInt:
		return ">=.int"
	case typedEqInt:
		return "=.int"
	case typedAddFloat:
		return "+.float"
	case typedSubFloat:
		return "-.float"
	case typedMulFloat:
		return "*.float"
	default:
		return "none"
	}
}

func typedOpForBinary(fk fastOpKind, left, right bcType) typedOpKind {
	if left == bcTypeInt && right == bcTypeInt {
		switch fk {
		case fastAdd:
			return typedAddInt
		case fastSub:
			return typedSubInt
		case fastMul:
			return typedMulInt
		case fastLt:
			return typedLtInt
		case fastLe:
			return typedLeInt
		case fastGt:
			return typedGtInt
		case fastGe:
			return typedGeInt
		case fastEqNum:
			return typedEqInt
		}
	} else if left == bcTypeFloat && right == bcTypeFloat {
		switch fk {
		case fastAdd:
			return typedAddFloat
		case fastSub:
			return typedSubFloat
		case fastMul:
			return typedMulFloat
		}
	}
	return typedNone
}

func fastUnaryResultType(fk fastOpKind) bcType {
	switch fk {
	case fastNullP, fastPairP, fastNot:
		return bcTypeBool
	case fastLength, fastStringLen, fastVectorLen:
		return bcTypeInt
	default:
		return bcTypeUnknown
	}
}

func fastBinaryResultType(fk fastOpKind, left, right bcType) bcType {
	switch fk {
	case fastEqNum, fastLt, fastLe, fastGt, fastGe, fastEqP, fastEqvP:
		return bcTypeBool
	case fastCons:
		return bcTypePair
	case fastQuotient, fastRemainder, fastModulo:
		if left == bcTypeInt && right == bcTypeInt {
			return bcTypeInt
		}
		return bcTypeUnknown
	case fastAdd:
		if left == bcTypeInt && right == bcTypeInt {
			return bcTypeInt
		}
		if (left == bcTypeFloat || left == bcTypeInt) && (right == bcTypeFloat || right == bcTypeInt) {
			return bcTypeFloat
		}
		if left == bcTypeString && right == bcTypeString {
			return bcTypeString
		}
		return bcTypeUnknown
	case fastSub, fastMul:
		if left == bcTypeInt && right == bcTypeInt {
			return bcTypeInt
		}
		if (left == bcTypeFloat || left == bcTypeInt) && (right == bcTypeFloat || right == bcTypeInt) {
			return bcTypeFloat
		}
		return bcTypeUnknown
	default:
		return bcTypeUnknown
	}
}

type bcAbstractState struct {
	visited    bool
	stackKnown bool
	stack      []bcType
	locals     []bcType
	localInit  []bool
}

type bcProtoAnalysis struct {
	localTypes []bcType
	typedOps   []typedOpKind
}

func analyzeProto(p *VMProto, consts []Expr, globals []Symbol, fastOps []fastOpKind) bcProtoAnalysis {
	return analyzeProtoWithParams(p, consts, globals, fastOps, nil, nil)
}

type iifeCallSite struct {
	protoIdx   int
	paramTypes []bcType
	valid      bool
}

func analyzeProtoWithParams(p *VMProto, consts []Expr, globals []Symbol, fastOps []fastOpKind, entryParams []bcType, outIIFE map[int]*iifeCallSite) bcProtoAnalysis {
	out := bcProtoAnalysis{
		localTypes: make([]bcType, p.numLocals),
		typedOps:   make([]typedOpKind, len(p.code)),
	}
	if len(p.code) == 0 {
		return out
	}

	// Pre-scan for boxed local slots; boxed locals always stay bcTypeUnknown.
	boxed := make([]bool, p.numLocals)
	for _, ins := range p.code {
		op := vmOp(ins & 0xFF)
		if op == opAllocCell || op == opBoxLocal {
			slot := int(ins >> 8)
			if slot >= 0 && slot < p.numLocals {
				boxed[slot] = true
			}
		}
	}

	// Track parameter slots as entered with entryParams (or bcTypeUnknown).
	paramCount := p.arity
	if p.hasRest {
		paramCount++
	}
	if paramCount > p.numLocals {
		paramCount = p.numLocals
	}

	// Track how many times each child proto index is referenced by opClosure.
	closureCount := make(map[int]int)
	if outIIFE != nil {
		for _, ins := range p.code {
			if vmOp(ins&0xFF) == opClosure {
				closureCount[int(ins>>8)]++
			}
		}
	}

	states := make([]bcAbstractState, len(p.code))
	inQueue := make([]bool, len(p.code))
	queue := make([]int, 0, len(p.code))
	enqueue := func(pc int) {
		if pc < 0 || pc >= len(p.code) || inQueue[pc] {
			return
		}
		inQueue[pc] = true
		queue = append(queue, pc)
	}

	mergeInto := func(target int, stack []bcType, stackKnown bool, locals []bcType, localInit []bool) {
		if target < 0 || target >= len(p.code) {
			return
		}
		st := &states[target]
		if !st.visited {
			st.visited = true
			st.stackKnown = stackKnown
			st.stack = make([]bcType, len(stack))
			copy(st.stack, stack)
			st.locals = make([]bcType, len(locals))
			copy(st.locals, locals)
			st.localInit = make([]bool, len(localInit))
			copy(st.localInit, localInit)
			enqueue(target)
			return
		}
		changed := false
		if !stackKnown || len(st.stack) != len(stack) {
			if st.stackKnown {
				st.stackKnown = false
				changed = true
			}
			for i := range st.stack {
				if st.stack[i] != bcTypeUnknown {
					st.stack[i] = bcTypeUnknown
					changed = true
				}
			}
		} else {
			for i := range st.stack {
				joined := joinBcType(st.stack[i], stack[i])
				if joined != st.stack[i] {
					st.stack[i] = joined
					changed = true
				}
			}
		}
		for i := range st.locals {
			if !localInit[i] || !st.localInit[i] {
				if st.locals[i] != bcTypeUnknown {
					st.locals[i] = bcTypeUnknown
					changed = true
				}
				if st.localInit[i] != localInit[i] {
					st.localInit[i] = false
					changed = true
				}
				continue
			}
			joined := joinBcType(st.locals[i], locals[i])
			if joined != st.locals[i] {
				st.locals[i] = joined
				changed = true
			}
		}
		if changed {
			enqueue(target)
		}
	}

	initLocals := make([]bcType, p.numLocals)
	initSet := make([]bool, p.numLocals)
	for i := 0; i < paramCount; i++ {
		if !boxed[i] && i < len(entryParams) {
			initLocals[i] = entryParams[i]
		} else {
			initLocals[i] = bcTypeUnknown
		}
		initSet[i] = true
	}
	mergeInto(0, nil, true, initLocals, initSet)

	// Record joined types observed at opSetLocal writes across reachable PCs.
	localSeen := make([]bool, p.numLocals)
	localJoined := make([]bcType, p.numLocals)
	recordLocalWrite := func(slot int, t bcType) {
		if slot < 0 || slot >= p.numLocals {
			return
		}
		if boxed[slot] || slot < paramCount {
			localSeen[slot] = true
			localJoined[slot] = bcTypeUnknown
			return
		}
		if !localSeen[slot] {
			localSeen[slot] = true
			localJoined[slot] = t
			return
		}
		localJoined[slot] = joinBcType(localJoined[slot], t)
	}

	// Track candidate typed ops per PC; a site is specialized only if every
	// reachable path agrees on the exact same non-none typedOpKind.
	typedSeen := make([]bool, len(p.code))
	typedOps := make([]typedOpKind, len(p.code))
	recordTypedOp := func(pc int, kind typedOpKind) {
		if !typedSeen[pc] {
			typedSeen[pc] = true
			typedOps[pc] = kind
			return
		}
		if typedOps[pc] != kind {
			typedOps[pc] = typedNone
		}
	}

	// Track stack indices holding a freshly created opClosure proto index
	// for sound single-site IIFE (Scheme `let`) parameter propagation.
	// -1 means "not a direct single-use closure".
	closureStack := make([][]int, len(p.code))

	// Use the provided consts slice (or p.consts if nil).
	constTable := consts
	if constTable == nil {
		constTable = p.consts
	}

	for len(queue) > 0 {
		pc := queue[0]
		queue = queue[1:]
		inQueue[pc] = false

		st := &states[pc]
		stack := make([]bcType, len(st.stack))
		copy(stack, st.stack)
		stackKnown := st.stackKnown
		locals := make([]bcType, len(st.locals))
		copy(locals, st.locals)
		localInit := make([]bool, len(st.localInit))
		copy(localInit, st.localInit)

		var cstack []int
		if outIIFE != nil && stackKnown {
			if len(closureStack[pc]) == len(stack) {
				cstack = make([]int, len(stack))
				copy(cstack, closureStack[pc])
			} else {
				cstack = make([]int, len(stack))
				for i := range cstack {
					cstack[i] = -1
				}
			}
		}

		pop := func() bcType {
			if !stackKnown || len(stack) == 0 {
				return bcTypeUnknown
			}
			v := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if cstack != nil && len(cstack) > 0 {
				cstack = cstack[:len(cstack)-1]
			}
			return v
		}
		push := func(t bcType) {
			if stackKnown {
				stack = append(stack, t)
				if cstack != nil {
					cstack = append(cstack, -1)
				}
			}
		}

		ins := p.code[pc]
		op := vmOp(ins & 0xFF)
		arg := int(ins >> 8)
		fallthroughOK := true

		switch op {
		case opConst:
			if arg >= 0 && arg < len(constTable) {
				push(bcTypeOfExpr(constTable[arg]))
			} else {
				push(bcTypeUnknown)
			}
		case opNil:
			push(bcTypeNil)
		case opTrue, opFalse:
			push(bcTypeBool)
		case opPop:
			pop()
		case opDup:
			if stackKnown && len(stack) > 0 {
				push(stack[len(stack)-1])
			} else {
				push(bcTypeUnknown)
			}
		case opGetLocal:
			if arg >= 0 && arg < p.numLocals && !boxed[arg] && localInit[arg] {
				push(locals[arg])
			} else {
				push(bcTypeUnknown)
			}
		case opSetLocal:
			t := pop()
			if arg >= 0 && arg < p.numLocals {
				if boxed[arg] {
					locals[arg] = bcTypeUnknown
				} else {
					locals[arg] = t
				}
				localInit[arg] = true
				recordLocalWrite(arg, locals[arg])
			}
		case opAllocCell:
			if arg >= 0 && arg < p.numLocals {
				locals[arg] = bcTypeUnknown
				localInit[arg] = true
			}
		case opBoxLocal:
			if arg >= 0 && arg < p.numLocals {
				locals[arg] = bcTypeUnknown
				localInit[arg] = true
			}
		case opGetLocalCell:
			push(bcTypeUnknown)
		case opSetLocalCell:
			pop()
		case opGetUpvalue, opGetFlatUpvalue:
			push(bcTypeUnknown)
		case opSetUpvalue:
			pop()
		case opGetGlobal:
			push(bcTypeUnknown)
		case opSetGlobal, opDefineGlobal:
			pop()
		case opCheckGlobalBound:
			// No stack effect.
		case opJump:
			sarg := int(int32(ins) >> 8)
			target := pc + 1 + sarg
			mergeInto(target, stack, stackKnown, locals, localInit)
			fallthroughOK = false
		case opJumpIfFalse:
			pop()
			sarg := int(int32(ins) >> 8)
			mergeInto(pc+1+sarg, stack, stackKnown, locals, localInit)
		case opClosure:
			push(bcTypeUnknown)
			if outIIFE != nil && cstack != nil && closureCount[arg] == 1 && arg >= 0 && arg < len(p.protos) {
				cstack[len(cstack)-1] = arg
			}
		case opCall, opTailCall:
			argc := arg
			argTypes := make([]bcType, argc)
			for i := argc - 1; i >= 0; i-- {
				argTypes[i] = pop()
			}
			calleeIdx := -1
			if cstack != nil && len(cstack) > 0 {
				calleeIdx = cstack[len(cstack)-1]
			}
			_ = pop()
			if outIIFE != nil && calleeIdx >= 0 && calleeIdx < len(p.protos) {
				sub := p.protos[calleeIdx]
				if !sub.hasRest && sub.arity == argc {
					if cs, exists := outIIFE[calleeIdx]; !exists {
						outIIFE[calleeIdx] = &iifeCallSite{
							protoIdx:   calleeIdx,
							paramTypes: argTypes,
							valid:      true,
						}
					} else if cs.valid {
						for i := range cs.paramTypes {
							cs.paramTypes[i] = joinBcType(cs.paramTypes[i], argTypes[i])
						}
					}
				} else {
					outIIFE[calleeIdx] = &iifeCallSite{protoIdx: calleeIdx, valid: false}
				}
			}
			if op == opCall {
				push(bcTypeUnknown)
			} else {
				fallthroughOK = false
			}
		case opReturn:
			pop()
			fallthroughOK = false
		case opSpreadCheck:
			pop()
			for i := 0; i < arg; i++ {
				push(bcTypeUnknown)
			}
		case opQuoteSyntax:
			push(bcTypeUnknown)
		case opFastUnary:
			a := uint8((ins >> 8) & 0xFF)
			fk := fastOpKind(a &^ fastTailBit)
			gIdx := int(ins >> 16)
			_ = pop()
			if fastOpAllowed(fk, gIdx, globals, fastOps) {
				push(fastUnaryResultType(fk))
			} else {
				push(bcTypeUnknown)
			}
		case opFastBinary:
			a := uint8((ins >> 8) & 0xFF)
			fk := fastOpKind(a &^ fastTailBit)
			gIdx := int(ins >> 16)
			right := pop()
			left := pop()
			if fastOpAllowed(fk, gIdx, globals, fastOps) {
				recordTypedOp(pc, typedOpForBinary(fk, left, right))
				push(fastBinaryResultType(fk, left, right))
			} else {
				recordTypedOp(pc, typedNone)
				push(bcTypeUnknown)
			}
		default:
			stackKnown = false
		}

		if fallthroughOK {
			next := pc + 1
			if outIIFE != nil && next < len(p.code) && cstack != nil && stackKnown {
				if closureStack[next] == nil {
					closureStack[next] = make([]int, len(cstack))
					copy(closureStack[next], cstack)
				} else if len(closureStack[next]) != len(cstack) {
					for i := range closureStack[next] {
						closureStack[next][i] = -1
					}
				} else {
					for i := range closureStack[next] {
						if closureStack[next][i] != cstack[i] {
							closureStack[next][i] = -1
						}
					}
				}
			}
			mergeInto(next, stack, stackKnown, locals, localInit)
		}
	}

	for i := 0; i < p.numLocals; i++ {
		if !boxed[i] && i >= paramCount && localSeen[i] {
			out.localTypes[i] = localJoined[i]
		} else {
			out.localTypes[i] = bcTypeUnknown
		}
	}
	for i := range p.code {
		if typedSeen[i] {
			out.typedOps[i] = typedOps[i]
		}
	}
	return out
}

func fastOpAllowed(fk fastOpKind, gIdx int, globals []Symbol, fastOps []fastOpKind) bool {
	if fk == fastNone {
		return false
	}
	if fastOps != nil {
		if gIdx < 0 || gIdx >= len(fastOps) {
			return false
		}
		if fastOps[gIdx] != fk {
			return false
		}
	}
	if globals != nil && (gIdx < 0 || gIdx >= len(globals)) {
		return false
	}
	return true
}

// inferProtoLocalTypes performs conservative forward abstract interpretation over
// p's bytecode and returns the inferred static type of each local slot.
// Parameters and boxed locals (opAllocCell/opBoxLocal) always remain bcTypeUnknown.
func inferProtoLocalTypes(p *VMProto, consts []Expr, globals []Symbol, fastOps []fastOpKind) []bcType {
	return analyzeProto(p, consts, globals, fastOps).localTypes
}

// analyzeTypedFastOps returns a slice parallel to p.code containing the proven
// type-specialized binary op for each opFastBinary instruction (or typedNone).
func analyzeTypedFastOps(p *VMProto, globals []Symbol, fastOps []fastOpKind) []typedOpKind {
	return analyzeProto(p, p.consts, globals, fastOps).typedOps
}

// applyTypedBinaryOp executes a type-specialized binary primitive directly on
// unboxed int64 or float64 values. It returns (nil, false) on type mismatch,
// non-int64 *big.Int operands, int64 overflow, or non-finite float results so
// the VM can fall back cleanly to execFastBinary.
func applyTypedBinaryOp(op typedOpKind, a, b Expr) (Expr, bool) {
	switch op {
	case typedAddInt, typedSubInt, typedMulInt, typedLtInt, typedLeInt, typedGtInt, typedGeInt, typedEqInt:
		x, ok1 := a.(Number)
		y, ok2 := b.(Number)
		if !ok1 || !ok2 {
			return nil, false
		}
		av, okA := asInt64(x)
		bv, okB := asInt64(y)
		if !okA || !okB {
			return nil, false
		}
		switch op {
		case typedAddInt:
			c := av + bv
			if (c^av) < 0 && (c^bv) < 0 {
				return nil, false
			}
			return fastIntExpr(c), true
		case typedSubInt:
			c := av - bv
			if (av^bv) < 0 && (c^av) < 0 {
				return nil, false
			}
			return fastIntExpr(c), true
		case typedMulInt:
			if av == 0 || bv == 0 {
				return smallIntExprs[-smallIntMin], true
			}
			if (av == -1 && bv == math.MinInt64) || (bv == -1 && av == math.MinInt64) {
				return nil, false
			}
			c := av * bv
			if c/av != bv {
				return nil, false
			}
			return fastIntExpr(c), true
		case typedLtInt:
			return fastBoolExpr(av < bv), true
		case typedLeInt:
			return fastBoolExpr(av <= bv), true
		case typedGtInt:
			return fastBoolExpr(av > bv), true
		case typedGeInt:
			return fastBoolExpr(av >= bv), true
		case typedEqInt:
			return fastBoolExpr(av == bv), true
		}

	case typedAddFloat, typedSubFloat, typedMulFloat:
		x, ok1 := a.(Number)
		y, ok2 := b.(Number)
		if !ok1 || !ok2 || x.exact() || y.exact() {
			return nil, false
		}
		if imag(x.z) != 0 || imag(y.z) != 0 {
			return nil, false
		}
		fa, fb := real(x.z), real(y.z)
		var c float64
		switch op {
		case typedAddFloat:
			c = fa + fb
		case typedSubFloat:
			c = fa - fb
		case typedMulFloat:
			c = fa * fb
		}
		if math.IsInf(c, 0) || math.IsNaN(c) {
			return nil, false
		}
		return Number{z: complex(c, 0)}, true
	}
	return nil, false
}

// analyzeChunkTypedOps analyzes chunk.main and all nested prototypes,
// propagating argument types into single-call-site non-escaping IIFEs
// (such as Scheme `let` bindings lowered to `((lambda (...) ...) args...)`).
func analyzeChunkTypedOps(chunk *VMChunk) map[*VMProto][]typedOpKind {
	result := make(map[*VMProto][]typedOpKind)
	if chunk == nil || chunk.main == nil {
		return result
	}
	var walk func(p *VMProto, entryParams []bcType)
	walk = func(p *VMProto, entryParams []bcType) {
		iifes := make(map[int]*iifeCallSite)
		res := analyzeProtoWithParams(p, p.consts, chunk.globals, chunk.fastOps, entryParams, iifes)
		result[p] = res.typedOps
		for idx, sub := range p.protos {
			var subParams []bcType
			if cs := iifes[idx]; cs != nil && cs.valid {
				subParams = cs.paramTypes
			}
			walk(sub, subParams)
		}
	}
	walk(chunk.main, nil)
	return result
}

// countTypedFastOps counts the total number of statically specialized
// opFastBinary sites across chunk.main and all nested prototypes.
func countTypedFastOps(chunk *VMChunk) int {
	if chunk == nil || chunk.main == nil {
		return 0
	}
	var total int
	for _, ops := range analyzeChunkTypedOps(chunk) {
		for _, k := range ops {
			if k != typedNone {
				total++
			}
		}
	}
	return total
}

// formatTypedOpSummary returns a human-readable summary of specialized ops
// discovered across a VMChunk and its nested prototypes.
func formatTypedOpSummary(chunk *VMChunk) string {
	if chunk == nil || chunk.main == nil {
		return "typed-ops: 0"
	}
	counts := make(map[typedOpKind]int)
	total := 0
	for _, ops := range analyzeChunkTypedOps(chunk) {
		for _, k := range ops {
			if k != typedNone {
				counts[k]++
				total++
			}
		}
	}
	if total == 0 {
		return "typed-ops: 0"
	}
	order := []typedOpKind{
		typedAddInt, typedSubInt, typedMulInt,
		typedLtInt, typedLeInt, typedGtInt, typedGeInt, typedEqInt,
		typedAddFloat, typedSubFloat, typedMulFloat,
	}
	parts := make([]string, 0, len(order))
	for _, k := range order {
		if n := counts[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%s=%d", k.String(), n))
		}
	}
	return fmt.Sprintf("typed-ops: %d (%s)", total, strings.Join(parts, ", "))
}
