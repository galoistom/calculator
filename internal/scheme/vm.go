package scheme

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
)

const (
	smallIntMin = -256
	smallIntMax = 8192
)

var (
	smallIntExprs [smallIntMax - smallIntMin + 1]Expr
	trueExpr      Expr = Boolean(true)
	falseExpr     Expr = Boolean(false)
	nilExpr       Expr = Nil{}
)

func init() {
	for i := smallIntMin; i <= smallIntMax; i++ {
		smallIntExprs[i-smallIntMin] = Number{re: big.NewRat(int64(i), 1), im: zeroRat}
	}
}

func fastIntExpr(v int64) Expr {
	if v >= smallIntMin && v <= smallIntMax {
		return smallIntExprs[v-smallIntMin]
	}
	return Number{re: big.NewRat(v, 1), im: zeroRat}
}

func fastBoolExpr(b bool) Expr {
	if b {
		return trueExpr
	}
	return falseExpr
}

func asInt64(n Number) (int64, bool) {
	if n.re != nil && n.im.Sign() == 0 && n.re.IsInt() {
		num := n.re.Num()
		if num.IsInt64() {
			return num.Int64(), true
		}
	}
	return 0, false
}

// vmCell is a mutable lexical location shared between a frame and closures
// (or preserved across call/cc stack captures).
type vmCell struct {
	val Expr
}

func (*vmCell) exprNode()     {}
func (*vmCell) Print() string { return "#<cell>" }

// VMClosure is a compiled bytecode closure implementing Expr.
type VMClosure struct {
	proto       *VMProto
	upvalues    []*vmCell
	inlineFlats [2]vmVal // avoids slice alloc for 1-2 read-only upvalues
	flatUpvals  []vmVal
	env         *Environment
}

func (*VMClosure) exprNode()     {}
func (*VMClosure) Print() string { return "(Procedure)" }

// VMContinuation is a first-class continuation captured on the bytecode VM.
type VMContinuation struct {
	stack  []vmVal
	frames []vmFrame
	winds  []*vmWind
}

func (*VMContinuation) exprNode()     {}
func (*VMContinuation) Print() string { return "#<continuation>" }

type vmWind struct {
	before Expr
	after  Expr
}

type vmFrameKind uint8

const (
	frameBytecode vmFrameKind = iota
	frameSeq
	frameCallWithValues
	frameForce
	frameWindEnter
	frameWindBody
	frameWindAfter
	frameTransferOut
	frameTransferIn
)

type vmSeqState struct {
	name    string
	proc    Expr
	acc     Expr
	inputs  [][]Expr
	idx     int
	results []Expr
	baseSP  int
}

func (s *vmSeqState) clone() *vmSeqState {
	cp := *s
	if s.results != nil {
		cp.results = slices.Clone(s.results)
	}
	return &cp
}

type vmTransferState struct {
	target   *VMContinuation
	value    Expr
	common   int
	idx      int
	entering bool
	pending  *vmWind
}

type vmFrame struct {
	kind     vmFrameKind
	closure  *VMClosure
	ip       int
	base     int
	seq      *vmSeqState
	consumer Expr
	thunk    *Thunk
	wind     *vmWind
	savedVal Expr
	transfer *vmTransferState
}

type vmGlobalEntry struct {
	epoch    uint64
	val      Expr
	vmVal    vmVal
	fastKind fastOpKind
}

// VM executes compiled Core Scheme bytecode with contiguous value & frame stacks,
// step-budget interruption, and thread-safe cancellation.
type VM struct {
	mu          sync.Mutex
	chunk       *VMChunk
	env         *Environment
	stack       []vmVal
	sp          int
	frames      []vmFrame
	fp          int
	winds       []*vmWind
	cacheChunk  *VMChunk
	globalCache []vmGlobalEntry
	chunkCaches map[*VMChunk][]vmGlobalEntry
	fastChunk   *VMChunk
	fastEpoch   uint64
	fastValid   bool
	done        bool
	cancelled   atomic.Bool
	result      Expr
	err         error
	steps       int64
}

func protoMaxStack(p *VMProto) int {
	if p == nil {
		return 32
	}
	if p.maxStack > 0 {
		return p.maxStack
	}
	return p.numLocals + len(p.code) + 32
}

// NewVM creates a ready-to-run bytecode VM for chunk in env.
func NewVM(chunk *VMChunk, env *Environment) *VM {
	vm := &VM{
		chunk:       chunk,
		env:         env,
		stack:       make([]vmVal, 256),
		frames:      make([]vmFrame, 64),
		cacheChunk:  chunk,
		globalCache: make([]vmGlobalEntry, len(chunk.globals)),
	}
	mainClosure := &VMClosure{proto: chunk.main, env: env}
	vm.ensureStack(protoMaxStack(chunk.main))
	vm.sp = chunk.main.numLocals
	vm.frames[0] = vmFrame{
		kind:    frameBytecode,
		closure: mainClosure,
		ip:      0,
		base:    0,
	}
	vm.fp = 1
	return vm
}

// EvalVM compiles and runs a surface Scheme expression on the bytecode VM.
func EvalVM(expr Expr, env *Environment) (Expr, error) {
	chunk, err := CompileExpr(expr, env)
	if err != nil {
		return nil, err
	}
	return NewVM(chunk, env).Run()
}

// EvalVMSequence compiles and runs a sequence of Scheme expressions on the bytecode VM.
func EvalVMSequence(exprs []Expr, env *Environment) (Expr, error) {
	chunk, err := CompileSequence(exprs, env)
	if err != nil {
		return nil, err
	}
	return NewVM(chunk, env).Run()
}

// runVMClosure invokes a compiled *VMClosure from Go or the tree-walker evaluator.
func runVMClosure(c *VMClosure, args []Expr, callerEnv *Environment) (Expr, error) {
	env := c.env
	if env == nil {
		env = callerEnv
	}
	vm := &VM{
		chunk:       c.proto.chunk,
		env:         env,
		stack:       make([]vmVal, 64),
		frames:      make([]vmFrame, 32),
		cacheChunk:  c.proto.chunk,
		globalCache: make([]vmGlobalEntry, len(c.proto.chunk.globals)),
	}
	vm.ensureStack(len(args) + protoMaxStack(c.proto))
	vm.stack[0] = vmVal{ref: c}
	for i, arg := range args {
		vm.stack[1+i] = vmValFromExpr(arg)
	}
	vm.sp = 1 + len(args)
	if err := vm.callClosure(c, len(args), false); err != nil {
		return nil, err
	}
	return vm.Run()
}

func (vm *VM) Done() bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return vm.done
}

func (vm *VM) Result() (Expr, error) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return vm.result, vm.err
}

func (vm *VM) Steps() int64 {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return vm.steps
}

func (vm *VM) Depth() int {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	return vm.fp
}

// Cancel interrupts VM execution cleanly. Safe to call concurrently from another goroutine.
func (vm *VM) Cancel() {
	vm.cancelled.Store(true)
	if vm.mu.TryLock() {
		defer vm.mu.Unlock()
		if !vm.done {
			vm.unwindOnCancel()
			vm.done = true
			vm.err = context.Canceled
			vm.result = nil
		}
	}
}

func (vm *VM) unwindOnCancel() {
	for i := vm.fp - 1; i >= 0; i-- {
		if vm.frames[i].kind == frameForce && vm.frames[i].thunk != nil {
			if vm.frames[i].thunk.state == thunkEvaluating {
				vm.frames[i].thunk.state = thunkPending
			}
		}
	}
}

func (vm *VM) fail(err error) bool {
	if interrupted(err) {
		vm.unwindOnCancel()
	} else {
		for i := vm.fp - 1; i >= 0; i-- {
			if vm.frames[i].kind == frameForce && vm.frames[i].thunk != nil {
				if vm.frames[i].thunk.state == thunkEvaluating {
					*vm.frames[i].thunk = Thunk{state: thunkFailed, err: err}
				}
			}
		}
	}
	vm.done = true
	vm.result = nil
	vm.err = err
	return true
}

func (vm *VM) ensureStack(need int) {
	if need <= len(vm.stack) {
		return
	}
	n := len(vm.stack) * 2
	if n < need {
		n = need + 64
	}
	grown := make([]vmVal, n)
	copy(grown, vm.stack[:vm.sp])
	vm.stack = grown
}

func (vm *VM) pushFrame(f vmFrame) {
	if vm.fp >= len(vm.frames) {
		grown := make([]vmFrame, len(vm.frames)*2)
		copy(grown, vm.frames)
		vm.frames = grown
	}
	vm.frames[vm.fp] = f
	vm.fp++
}

func (vm *VM) cacheFor(chunk *VMChunk) []vmGlobalEntry {
	if chunk == vm.cacheChunk {
		return vm.globalCache
	}
	if vm.chunkCaches == nil {
		vm.chunkCaches = make(map[*VMChunk][]vmGlobalEntry)
	}
	c, ok := vm.chunkCaches[chunk]
	if !ok {
		c = make([]vmGlobalEntry, len(chunk.globals))
		vm.chunkCaches[chunk] = c
	}
	return c
}

func (vm *VM) envEpoch() uint64 {
	if vm.env != nil && vm.env.epoch != nil {
		return *vm.env.epoch
	}
	return 0
}

func (vm *VM) lookupGlobal(chunk *VMChunk, cache []vmGlobalEntry, idx int) (Expr, fastOpKind, error) {
	ep := vm.envEpoch()
	entry := &cache[idx]
	if ep != 0 && entry.epoch == ep {
		return entry.val, entry.fastKind, nil
	}
	sym := chunk.globals[idx]
	var val Expr
	if vm.env != nil {
		v, err := vm.env.lookupSymbol(sym)
		if err != nil {
			if isKeyword(sym) {
				val = sym
			} else {
				return nil, fastNone, vm.env.missingValue(sym)
			}
		} else {
			if v == uninitializedSentinel {
				return nil, fastNone, fmt.Errorf("uninitialized variable: %s", sym.Print())
			}
			val = v
		}
	} else if isKeyword(sym) {
		val = sym
	} else {
		return nil, fastNone, fmt.Errorf("unbound variable: %s", sym.Print())
	}

	fk := fastNone
	if expected := chunk.fastOps[idx]; expected != fastNone {
		wantName := fastOpName(expected)
		switch p := val.(type) {
		case Action:
			if p.name == wantName {
				fk = expected
			}
		case contextualAction:
			if p.name == wantName {
				fk = expected
			}
		}
	}
	if ep != 0 {
		entry.epoch = ep
		entry.val = val
		entry.vmVal = vmValFromExpr(val)
		entry.fastKind = fk
	}
	return val, fk, nil
}

func protoVMConsts(p *VMProto) []vmVal {
	if p == nil {
		return nil
	}
	if p.vmConsts == nil && len(p.consts) > 0 {
		p.populateVMConsts()
	}
	return p.vmConsts
}

func (vm *VM) checkChunkFastOps(chunk *VMChunk, cache []vmGlobalEntry) bool {
	if chunk == nil || len(chunk.fastOps) == 0 {
		return true
	}
	ep := vm.envEpoch()
	if ep != 0 && vm.fastChunk == chunk && vm.fastEpoch == ep {
		return vm.fastValid
	}
	valid := true
	for gIdx, expected := range chunk.fastOps {
		if expected == fastNone {
			continue
		}
		_, fk, err := vm.lookupGlobal(chunk, cache, gIdx)
		if err != nil || fk != expected {
			valid = false
			break
		}
	}
	if ep != 0 {
		vm.fastChunk = chunk
		vm.fastEpoch = ep
		vm.fastValid = valid
	}
	return valid
}

// Run executes the VM until completion, error, or cancellation.
func (vm *VM) Run() (Expr, error) {
	for {
		if vm.RunSteps(16384) {
			break
		}
		if runtime.GOARCH == "wasm" {
			runtime.Gosched()
		}
	}
	return vm.Result()
}

// RunContext executes the VM until completion or ctx cancellation.
func (vm *VM) RunContext(ctx context.Context) (Expr, error) {
	for {
		if err := ctx.Err(); err != nil {
			vm.cancelled.Store(true)
			vm.mu.Lock()
			if !vm.done {
				vm.fail(err)
			}
			vm.mu.Unlock()
			break
		}
		if vm.RunSteps(1024) {
			break
		}
	}
	return vm.Result()
}

// RunSteps executes at most budget bytecode instructions.
// Returns true if the VM has finished (normally, with an error, or cancelled);
// returns false if budget expired with unfinished work remaining.
func (vm *VM) RunSteps(budget int) bool {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if vm.done {
		return true
	}
	if vm.cancelled.Load() {
		return vm.fail(context.Canceled)
	}
	if budget <= 0 {
		return false
	}

	remaining := budget
	var (
		frame      *vmFrame
		proto      *VMProto
		code       []uint32
		consts     []Expr
		vmConsts   []vmVal
		upvalues   []*vmCell
		flatUpvals []vmVal
		chunk      *VMChunk
		gcache     []vmGlobalEntry
		fastOK     bool
		base       int
		ip         int
		sp         = vm.sp
		stack      = vm.stack
	)

	reload := func() bool {
		if vm.fp == 0 {
			if !vm.done && sp > 0 {
				vm.result = stack[sp-1].toExpr()
			}
			vm.sp = 0
			vm.done = true
			return false
		}
		frame = &vm.frames[vm.fp-1]
		if frame.kind != frameBytecode {
			return true
		}
		proto = frame.closure.proto
		code = proto.code
		consts = proto.consts
		vmConsts = protoVMConsts(proto)
		upvalues = frame.closure.upvalues
		flatUpvals = frame.closure.flatUpvals
		chunk = proto.chunk
		gcache = vm.cacheFor(chunk)
		fastOK = vm.checkChunkFastOps(chunk, gcache)
		base = frame.base
		ip = frame.ip
		stack = vm.stack
		return true
	}

	syncOut := func() {
		vm.sp = sp
		if vm.fp > 0 && vm.frames[vm.fp-1].kind == frameBytecode {
			vm.frames[vm.fp-1].ip = ip
		}
	}

	if !reload() {
		return true
	}

	for remaining > 0 {
		if frame.kind != frameBytecode {
			syncOut()
			if done := vm.stepNativeFrame(); done {
				return true
			}
			sp = vm.sp
			stack = vm.stack
			remaining--
			vm.steps++
			if !reload() {
				return true
			}
			continue
		}

		// Periodically poll atomic cancel flag without paying an atomic load every opcode.
		if (remaining&255) == 0 && vm.cancelled.Load() {
			syncOut()
			return vm.fail(context.Canceled)
		}

		ins := code[ip]
		ip++
		remaining--
		vm.steps++

		switch vmOp(ins & 0xFF) {
		case opConst:
			stack[sp] = vmConsts[ins>>8]
			sp++

		case opNil:
			stack[sp] = vmValNil
			sp++

		case opTrue:
			stack[sp] = vmValTrue
			sp++

		case opFalse:
			stack[sp] = vmValFalse
			sp++

		case opPop:
			sp--
			if stack[sp].ref != nil {
				stack[sp].ref = nil
			}

		case opDup:
			stack[sp] = stack[sp-1]
			sp++

		case opGetLocal:
			v := stack[base+int(ins>>8)]
			if v.isUninitialized() {
				syncOut()
				return vm.fail(fmt.Errorf("uninitialized variable: '%s", proto.localNames[ins>>8]))
			}
			stack[sp] = v
			sp++

		case opSetLocal:
			sp--
			stack[base+int(ins>>8)] = stack[sp]
			if stack[sp].ref != nil {
				stack[sp].ref = nil
			}

		case opAllocCell:
			stack[base+int(ins>>8)] = vmVal{ref: &vmCell{val: uninitializedSentinel}}

		case opBoxLocal:
			slot := base + int(ins>>8)
			stack[slot] = vmVal{ref: &vmCell{val: stack[slot].toExpr()}}

		case opGetLocalCell:
			v := stack[base+int(ins>>8)].ref.(*vmCell).val
			if v == uninitializedSentinel {
				syncOut()
				return vm.fail(fmt.Errorf("uninitialized variable: '%s", proto.localNames[ins>>8]))
			}
			stack[sp] = vmValFromExpr(v)
			sp++

		case opSetLocalCell:
			sp--
			stack[base+int(ins>>8)].ref.(*vmCell).val = stack[sp].toExpr()
			if stack[sp].ref != nil {
				stack[sp].ref = nil
			}

		case opGetUpvalue:
			v := upvalues[ins>>8].val
			if v == uninitializedSentinel {
				syncOut()
				return vm.fail(fmt.Errorf("uninitialized variable: '%s", proto.upvalNames[ins>>8]))
			}
			stack[sp] = vmValFromExpr(v)
			sp++

		case opSetUpvalue:
			sp--
			upvalues[ins>>8].val = stack[sp].toExpr()
			if stack[sp].ref != nil {
				stack[sp].ref = nil
			}

		case opGetFlatUpvalue:
			stack[sp] = flatUpvals[ins>>8]
			sp++

		case opGetGlobal:
			gIdx := int(ins >> 8)
			ep := vm.envEpoch()
			entry := &gcache[gIdx]
			if ep != 0 && entry.epoch == ep {
				stack[sp] = entry.vmVal
				sp++
				continue
			}
			v, _, err := vm.lookupGlobal(chunk, gcache, gIdx)
			if err != nil {
				syncOut()
				return vm.fail(err)
			}
			stack[sp] = vmValFromExpr(v)
			sp++

		case opCheckGlobalBound:
			sym := chunk.globals[ins>>8]
			if vm.env == nil {
				syncOut()
				return vm.fail(fmt.Errorf("unbound variable: %s", sym.Print()))
			}
			scope, _ := vm.env.binding(sym)
			if scope == nil {
				syncOut()
				return vm.fail(vm.env.missingValue(sym))
			}

		case opSetGlobal:
			sym := chunk.globals[ins>>8]
			sp--
			val := stack[sp].toExpr()
			if stack[sp].ref != nil {
				stack[sp].ref = nil
			}
			if vm.env == nil {
				syncOut()
				return vm.fail(fmt.Errorf("unbound variable: %s", sym.Print()))
			}
			scope, key := vm.env.binding(sym)
			if scope == nil {
				syncOut()
				return vm.fail(vm.env.missingValue(sym))
			}
			if err := scope.Set(key, val); err != nil {
				syncOut()
				return vm.fail(err)
			}
			fastOK = vm.checkChunkFastOps(chunk, gcache)

		case opDefineGlobal:
			sym := chunk.globals[ins>>8]
			sp--
			val := stack[sp].toExpr()
			if stack[sp].ref != nil {
				stack[sp].ref = nil
			}
			if vm.env != nil {
				vm.env.defineSymbol(sym, val)
			}
			fastOK = vm.checkChunkFastOps(chunk, gcache)

		case opJump:
			ip += int(int32(ins) >> 8)

		case opJumpIfFalse:
			sp--
			cond := stack[sp]
			if cond.ref != nil {
				stack[sp].ref = nil
			}
			if cond.isFalse() {
				ip += int(int32(ins) >> 8)
			}

		case opClosure:
			sub := proto.protos[ins>>8]
			var uvs []*vmCell
			if len(sub.upvalues) > 0 {
				uvs = make([]*vmCell, len(sub.upvalues))
				for i, desc := range sub.upvalues {
					if desc.isLocal {
						uvs[i] = stack[base+int(desc.index)].ref.(*vmCell)
					} else {
						uvs[i] = upvalues[desc.index]
					}
				}
			}
			cl := &VMClosure{proto: sub, upvalues: uvs, env: vm.env}
			if nf := len(sub.flatUpvals); nf > 0 {
				var fvs []vmVal
				if nf <= len(cl.inlineFlats) {
					fvs = cl.inlineFlats[:nf]
				} else {
					fvs = make([]vmVal, nf)
				}
				for i, desc := range sub.flatUpvals {
					if desc.isLocal {
						fvs[i] = stack[base+int(desc.index)]
					} else {
						fvs[i] = flatUpvals[desc.index]
					}
				}
				cl.flatUpvals = fvs
			}
			stack[sp] = vmVal{ref: cl}
			sp++

		case opFastUnary:
			a := uint8((ins >> 8) & 0xFF)
			fkExpected := fastOpKind(a &^ fastTailBit)
			isTail := (a & fastTailBit) != 0

			fk := fkExpected
			var fn Expr
			if !fastOK {
				gIdx := int(ins >> 16)
				ep := vm.envEpoch()
				entry := &gcache[gIdx]
				if ep != 0 && entry.epoch == ep {
					fk = entry.fastKind
					fn = entry.val
				} else {
					var err error
					fn, fk, err = vm.lookupGlobal(chunk, gcache, gIdx)
					if err != nil {
						syncOut()
						return vm.fail(err)
					}
				}
			}
			if fk == fkExpected {
				argVal := stack[sp-1]
				if ures, ok := execUnboxedUnary(fk, argVal); ok {
					stack[sp-1] = ures
					continue
				}
				res, err := execFastUnary(fk, argVal.toExpr())
				if err != nil {
					syncOut()
					return vm.fail(err)
				}
				stack[sp-1] = vmValFromExpr(res)
			} else {
				// Global was redefined: shift arg up by 1 and insert callee underneath.
				if sp >= len(stack) {
					vm.sp = sp
					vm.ensureStack(sp + 16)
					stack = vm.stack
				}
				stack[sp] = stack[sp-1]
				stack[sp-1] = vmVal{ref: fn}
				sp++
				syncOut()
				if err := vm.callValue(fn, 1, isTail); err != nil {
					return vm.fail(err)
				}
				if vm.done {
					return true
				}
				sp = vm.sp
				stack = vm.stack
				if !reload() {
					return true
				}
			}

		case opFastBinary:
			a := uint8((ins >> 8) & 0xFF)
			fkExpected := fastOpKind(a &^ fastTailBit)
			isTail := (a & fastTailBit) != 0

			fk := fkExpected
			var fn Expr
			if !fastOK {
				gIdx := int(ins >> 16)
				ep := vm.envEpoch()
				entry := &gcache[gIdx]
				if ep != 0 && entry.epoch == ep {
					fk = entry.fastKind
					fn = entry.val
				} else {
					var err error
					fn, fk, err = vm.lookupGlobal(chunk, gcache, gIdx)
					if err != nil {
						syncOut()
						return vm.fail(err)
					}
				}
			}
			if fk == fkExpected {
				leftVal := stack[sp-2]
				rightVal := stack[sp-1]
				if stack[sp-1].ref != nil {
					stack[sp-1].ref = nil
				}
				sp--
				if ip-1 < len(proto.typedOps) {
					if tk := proto.typedOps[ip-1]; tk != typedNone {
						if res, ok := execUnboxedTypedBinary(tk, leftVal, rightVal); ok {
							stack[sp-1] = res
							continue
						}
					}
				}
				if res, ok := execUnboxedBinary(fk, leftVal, rightVal); ok {
					stack[sp-1] = res
					continue
				}
				res, err := execFastBinary(fk, leftVal.toExpr(), rightVal.toExpr())
				if err != nil {
					syncOut()
					return vm.fail(err)
				}
				stack[sp-1] = vmValFromExpr(res)
			} else {
				if sp >= len(stack) {
					vm.sp = sp
					vm.ensureStack(sp + 16)
					stack = vm.stack
				}
				stack[sp] = stack[sp-1]
				stack[sp-1] = stack[sp-2]
				stack[sp-2] = vmVal{ref: fn}
				sp++
				syncOut()
				if err := vm.callValue(fn, 2, isTail); err != nil {
					return vm.fail(err)
				}
				if vm.done {
					return true
				}
				sp = vm.sp
				stack = vm.stack
				if !reload() {
					return true
				}
			}

		case opCall:
			argc := int(ins >> 8)
			calleeVal := stack[sp-1-argc]
			// Inline ultra-fast path for *VMClosure calls.
			if calleeVal.tag == vmValExpr {
				if cl, ok := calleeVal.ref.(*VMClosure); ok {
					p := cl.proto
					if !p.hasRest {
						if argc != p.arity {
							syncOut()
							return vm.fail(fmt.Errorf("wrong number of arguments: expected %d, got %d", p.arity, argc))
						}
						frame.ip = ip
						newBase := sp - argc
						newSP := newBase + p.numLocals
						if need := newBase + protoMaxStack(p); need > len(stack) {
							vm.sp = sp
							vm.ensureStack(need)
							stack = vm.stack
						}
						for i := sp; i < newSP; i++ {
							stack[i] = vmVal{}
						}
						sp = newSP
						vm.pushFrame(vmFrame{kind: frameBytecode, closure: cl, ip: 0, base: newBase})
						frame = &vm.frames[vm.fp-1]
						proto = p
						code = p.code
						consts = p.consts
						vmConsts = protoVMConsts(p)
						upvalues = cl.upvalues
						flatUpvals = cl.flatUpvals
						if p.chunk != chunk {
							chunk = p.chunk
							gcache = vm.cacheFor(chunk)
							fastOK = vm.checkChunkFastOps(chunk, gcache)
						}
						base = newBase
						ip = 0
						continue
					}
				}
			}
			syncOut()
			if err := vm.callValue(calleeVal.toExpr(), argc, false); err != nil {
				return vm.fail(err)
			}
			if vm.done {
				return true
			}
			sp = vm.sp
			stack = vm.stack
			if !reload() {
				return true
			}

		case opTailCall:
			argc := int(ins >> 8)
			calleeVal := stack[sp-1-argc]
			// Inline ultra-fast path for tail-calling a *VMClosure (O(1) stack, 0 allocs!).
			if calleeVal.tag == vmValExpr {
				if cl, ok := calleeVal.ref.(*VMClosure); ok {
					p := cl.proto
					if !p.hasRest {
						if argc != p.arity {
							syncOut()
							return vm.fail(fmt.Errorf("wrong number of arguments: expected %d, got %d", p.arity, argc))
						}
						argStart := sp - argc
						newSP := base + p.numLocals
						if need := base + protoMaxStack(p); need > len(stack) {
							vm.sp = sp
							vm.ensureStack(need)
							stack = vm.stack
						}
						copy(stack[base:base+argc], stack[argStart:sp])
						clearTop := sp
						if newSP > clearTop {
							clearTop = newSP
						}
						for i := base + argc; i < clearTop; i++ {
							stack[i] = vmVal{}
						}
						sp = newSP
						frame.closure = cl
						frame.ip = 0
						proto = p
						code = p.code
						consts = p.consts
						vmConsts = protoVMConsts(p)
						upvalues = cl.upvalues
						flatUpvals = cl.flatUpvals
						if p.chunk != chunk {
							chunk = p.chunk
							gcache = vm.cacheFor(chunk)
							fastOK = vm.checkChunkFastOps(chunk, gcache)
						}
						ip = 0
						continue
					}
				}
			}
			syncOut()
			if err := vm.callValue(calleeVal.toExpr(), argc, true); err != nil {
				return vm.fail(err)
			}
			if vm.done {
				return true
			}
			sp = vm.sp
			stack = vm.stack
			if !reload() {
				return true
			}

		case opReturn:
			retVal := stack[sp-1]
			vm.fp--
			if vm.fp == 0 {
				vm.result = retVal.toExpr()
				vm.sp = 0
				vm.done = true
				return true
			}
			// Clear frame slots and push return value into caller's callee slot (base - 1).
			retSlot := base - 1
			if retSlot < 0 {
				retSlot = 0
			}
			for i := retSlot; i < sp; i++ {
				stack[i] = vmVal{}
			}
			stack[retSlot] = retVal
			sp = retSlot + 1
			frame = &vm.frames[vm.fp-1]
			if frame.kind != frameBytecode {
				continue
			}
			proto = frame.closure.proto
			code = proto.code
			consts = proto.consts
			vmConsts = protoVMConsts(proto)
			upvalues = frame.closure.upvalues
			flatUpvals = frame.closure.flatUpvals
			if proto.chunk != chunk {
				chunk = proto.chunk
				gcache = vm.cacheFor(chunk)
				fastOK = vm.checkChunkFastOps(chunk, gcache)
			}
			base = frame.base
			ip = frame.ip

		case opSpreadCheck:
			want := int(ins >> 8)
			sp--
			v := stack[sp].toExpr()
			stack[sp] = vmVal{}
			xs := spread(v)
			if len(xs) != want {
				syncOut()
				return vm.fail(fmt.Errorf("destructuring: expected %d values, got %d", want, len(xs)))
			}
			if sp+want >= len(stack) {
				vm.sp = sp
				vm.ensureStack(sp + want + 16)
				stack = vm.stack
			}
			for i, item := range xs {
				stack[sp+i] = vmValFromExpr(item)
			}
			sp += want

		case opQuoteSyntax:
			sc := consts[ins>>8].(*vmSyntaxConst)
			stx, err := quoteSyntax(sc.datum, vm.env, sc.origin)
			if err != nil {
				syncOut()
				return vm.fail(err)
			}
			stack[sp] = vmVal{ref: stx}
			sp++

		default:
			syncOut()
			return vm.fail(fmt.Errorf("unknown bytecode opcode: %d", ins&0xFF))
		}
	}

	syncOut()
	return vm.done
}

func execFastUnary(fk fastOpKind, arg Expr) (Expr, error) {
	switch fk {
	case fastCar:
		if arg == (Nil{}) {
			return nil, errors.New("car: empty list")
		}
		p, ok := arg.(*Pair)
		if !ok {
			return nil, errors.New("car: expected a pair")
		}
		return p.car, nil
	case fastCdr:
		if arg == (Nil{}) {
			return nil, errors.New("cdr: empty list")
		}
		p, ok := arg.(*Pair)
		if !ok {
			return nil, errors.New("cdr: expected a pair")
		}
		return p.cdr, nil
	case fastNullP:
		return fastBoolExpr(arg == (Nil{})), nil
	case fastPairP:
		_, ok := arg.(*Pair)
		return fastBoolExpr(ok), nil
	case fastNot:
		return fastBoolExpr(arg == Boolean(false)), nil
	case fastStringLen:
		s, ok := arg.(*String)
		if !ok {
			return nil, errors.New("string-length expects a string")
		}
		return fastIntExpr(int64(len(s.chars))), nil
	case fastVectorLen:
		v, ok := arg.(*Vector)
		if !ok {
			return nil, errors.New("vector-length expects a vector")
		}
		return fastIntExpr(int64(len(v.elements))), nil
	case fastLength:
		xs, err := unpack(arg)
		if err != nil {
			return nil, err
		}
		return fastIntExpr(int64(len(xs))), nil
	case fastAbs:
		n, ok := arg.(Number)
		if !ok {
			return nil, errors.New("abs expects a number")
		}
		if !n.exact() {
			if imag(n.z) == 0 {
				return inexact(complex(math.Abs(real(n.z)), 0))
			}
			return inexact(complex(math.Hypot(real(n.z), imag(n.z)), 0))
		}
		if n.real() {
			return rational(new(big.Rat).Abs(n.re)), nil
		}
		return squareRoot(add(mul(n.re, n.re), mul(n.im, n.im)))
	}
	return nil, fmt.Errorf("invalid fast unary op %d", fk)
}

func execFastBinary(fk fastOpKind, left, right Expr) (Expr, error) {
	switch fk {
	case fastCons:
		return &Pair{car: left, cdr: right}, nil
	case fastEqP, fastEqvP:
		return fastBoolExpr(sameObject(left, right)), nil
	case fastAdd:
		x, ok1 := left.(Number)
		if !ok1 {
			if _, isStr := left.(*String); isStr {
				return appendStrings([]Expr{left, right})
			}
			return nil, errors.New("+ expects numbers")
		}
		y, ok2 := right.(Number)
		if !ok2 {
			return nil, errors.New("+ expects numbers")
		}
		if a, okA := asInt64(x); okA {
			if b, okB := asInt64(y); okB {
				c := a + b
				if (c^a) >= 0 || (c^b) >= 0 {
					return fastIntExpr(c), nil
				}
			}
		}
		return arithmetic("+", x, y)

	case fastSub:
		x, ok1 := left.(Number)
		y, ok2 := right.(Number)
		if !ok1 || !ok2 {
			return nil, errors.New("- expects numbers")
		}
		if a, okA := asInt64(x); okA {
			if b, okB := asInt64(y); okB {
				c := a - b
				if (a^b) >= 0 || (c^a) >= 0 {
					return fastIntExpr(c), nil
				}
			}
		}
		return arithmetic("-", x, y)

	case fastMul:
		x, ok1 := left.(Number)
		y, ok2 := right.(Number)
		if !ok1 || !ok2 {
			return nil, errors.New("* expects numbers")
		}
		if a, okA := asInt64(x); okA {
			if b, okB := asInt64(y); okB {
				if a == 0 || b == 0 {
					return smallIntExprs[-smallIntMin], nil
				}
				if a >= -(1<<30) && a <= (1<<30) && b >= -(1<<30) && b <= (1<<30) {
					return fastIntExpr(a * b), nil
				}
			}
		}
		return arithmetic("*", x, y)

	case fastDiv:
		x, ok1 := left.(Number)
		y, ok2 := right.(Number)
		if !ok1 || !ok2 {
			return nil, errors.New("/ expects numbers")
		}
		return arithmetic("/", x, y)

	case fastQuotient, fastRemainder, fastModulo:
		x, ok1 := left.(Number)
		y, ok2 := right.(Number)
		opName := fastOpName(fk)
		if !ok1 || !ok2 || !x.integer() || !y.integer() {
			return nil, fmt.Errorf("%s expects integers", opName)
		}
		if y.zero() {
			return nil, fmt.Errorf("%s: division by zero", opName)
		}
		a, b := x.asExact().re.Num(), y.asExact().re.Num()
		r := new(big.Int)
		if fk == fastQuotient {
			r.Quo(a, b)
		} else {
			r.Rem(a, b)
			if fk == fastModulo && r.Sign() != 0 && r.Sign() != b.Sign() {
				r.Add(r, b)
			}
		}
		return withExactness(new(big.Rat).SetInt(r), x.exact() && y.exact())

	case fastStringRef:
		s, ok1 := left.(*String)
		if !ok1 {
			return nil, errors.New("string-ref expects a string")
		}
		idx, err := indexValue("string-ref", right)
		if err != nil {
			return nil, err
		}
		if idx >= len(s.chars) {
			return nil, errors.New("string-ref: index out of bounds")
		}
		return Character(s.chars[idx]), nil

	case fastVectorRef:
		v, ok1 := left.(*Vector)
		if !ok1 {
			return nil, errors.New("vector-ref expects a vector")
		}
		idx, err := indexValue("vector-ref", right)
		if err != nil {
			return nil, err
		}
		if idx >= len(v.elements) {
			return nil, errors.New("vector-ref: index out of bounds")
		}
		return v.elements[idx], nil

	case fastEqNum:
		x, ok1 := left.(Number)
		y, ok2 := right.(Number)
		if !ok1 || !ok2 {
			return nil, errors.New("= expects numbers")
		}
		if a, okA := asInt64(x); okA {
			if b, okB := asInt64(y); okB {
				return fastBoolExpr(a == b), nil
			}
		}
		return fastBoolExpr(x.equal(y)), nil

	case fastLt, fastLe, fastGt, fastGe:
		x, ok1 := left.(Number)
		y, ok2 := right.(Number)
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("%s expects numbers", fastOpName(fk))
		}
		if a, okA := asInt64(x); okA {
			if b, okB := asInt64(y); okB {
				switch fk {
				case fastLt:
					return fastBoolExpr(a < b), nil
				case fastLe:
					return fastBoolExpr(a <= b), nil
				case fastGt:
					return fastBoolExpr(a > b), nil
				case fastGe:
					return fastBoolExpr(a >= b), nil
				}
			}
		}
		if !x.real() || !y.real() {
			return nil, fmt.Errorf("%s expects real numbers", fastOpName(fk))
		}
		cmp := x.asExact().re.Cmp(y.asExact().re)
		switch fk {
		case fastLt:
			return fastBoolExpr(cmp < 0), nil
		case fastLe:
			return fastBoolExpr(cmp <= 0), nil
		case fastGt:
			return fastBoolExpr(cmp > 0), nil
		default:
			return fastBoolExpr(cmp >= 0), nil
		}
	}
	return nil, fmt.Errorf("invalid fast op %d", fk)
}

func (vm *VM) finishCallResult(res Expr, calleeSlot int, tail bool) error {
	if !tail {
		for i := calleeSlot; i < vm.sp; i++ {
			vm.stack[i] = vmVal{}
		}
		vm.stack[calleeSlot] = vmValFromExpr(res)
		vm.sp = calleeSlot + 1
		return nil
	}
	// Tail call produced a direct result: pop the current bytecode frame and return res.
	curBase := vm.frames[vm.fp-1].base
	vm.fp--
	if vm.fp == 0 {
		vm.result = res
		vm.sp = 0
		vm.done = true
		return nil
	}
	retSlot := curBase - 1
	if retSlot < 0 {
		retSlot = 0
	}
	for i := retSlot; i < vm.sp; i++ {
		vm.stack[i] = vmVal{}
	}
	vm.stack[retSlot] = vmValFromExpr(res)
	vm.sp = retSlot + 1
	return nil
}

func (vm *VM) callClosure(cl *VMClosure, argc int, tail bool) error {
	p := cl.proto
	if p.hasRest {
		if argc < p.arity {
			return fmt.Errorf("too few arguments: expected at least %d, got %d", p.arity, argc)
		}
	} else {
		if argc != p.arity {
			return fmt.Errorf("wrong number of arguments: expected %d, got %d", p.arity, argc)
		}
	}
	argStart := vm.sp - argc
	var restList Expr
	if p.hasRest {
		restList = makeList(exprSliceFromVMVals(vm.stack[argStart+p.arity : vm.sp])...)
	}

	if tail && vm.fp > 0 && vm.frames[vm.fp-1].kind == frameBytecode {
		base := vm.frames[vm.fp-1].base
		newSP := base + p.numLocals
		vm.ensureStack(base + protoMaxStack(p))
		copy(vm.stack[base:base+p.arity], vm.stack[argStart:argStart+p.arity])
		fillEnd := base + p.arity
		if p.hasRest {
			vm.stack[base+p.arity] = vmValFromExpr(restList)
			fillEnd++
		}
		clearTop := vm.sp
		if newSP > clearTop {
			clearTop = newSP
		}
		for i := fillEnd; i < clearTop; i++ {
			vm.stack[i] = vmVal{}
		}
		vm.sp = newSP
		vm.frames[vm.fp-1].closure = cl
		vm.frames[vm.fp-1].ip = 0
		return nil
	}

	newBase := argStart
	newSP := newBase + p.numLocals
	vm.ensureStack(newBase + protoMaxStack(p))
	fillEnd := newBase + p.arity
	if p.hasRest {
		vm.stack[newBase+p.arity] = vmValFromExpr(restList)
		fillEnd++
	}
	clearTop := vm.sp
	if newSP > clearTop {
		clearTop = newSP
	}
	for i := fillEnd; i < clearTop; i++ {
		vm.stack[i] = vmVal{}
	}
	vm.sp = newSP
	vm.pushFrame(vmFrame{kind: frameBytecode, closure: cl, ip: 0, base: newBase})
	return nil
}

func (vm *VM) callValue(callee Expr, argc int, tail bool) error {
	calleeSlot := vm.sp - 1 - argc
	argStart := calleeSlot + 1

	switch p := callee.(type) {
	case *VMClosure:
		return vm.callClosure(p, argc, tail)

	case *VMContinuation:
		args := exprSliceFromVMVals(vm.stack[argStart:vm.sp])
		return vm.invokeContinuation(p, pack(args))

	case *dataProc:
		var args []Expr
		if argc > 0 {
			args = exprSliceFromVMVals(vm.stack[argStart:vm.sp])
		}
		res, err := p.Action.f(args)
		if err != nil {
			return err
		}
		return vm.finishCallResult(res, calleeSlot, tail)

	case Action:
		var args []Expr
		if argc > 0 {
			args = exprSliceFromVMVals(vm.stack[argStart:vm.sp])
		}
		res, err := p.f(args)
		if err != nil {
			return err
		}
		return vm.finishCallResult(res, calleeSlot, tail)

	case contextualAction:
		return vm.callContextual(p, argc, calleeSlot, argStart, tail)

	case Procedure:
		var args []Expr
		if argc > 0 {
			args = exprSliceFromVMVals(vm.stack[argStart:vm.sp])
		}
		res, err := run(await("result", tailValues(p, args, vm.env), returned))
		if err != nil {
			return err
		}
		return vm.finishCallResult(res, calleeSlot, tail)

	case *Continuation:
		var args []Expr
		if argc > 0 {
			args = exprSliceFromVMVals(vm.stack[argStart:vm.sp])
		}
		res, err := run(await("result", tailValues(p, args, vm.env), returned))
		if err != nil {
			return err
		}
		return vm.finishCallResult(res, calleeSlot, tail)

	default:
		return fmt.Errorf("invalid procedure: %s", Print(callee))
	}
}

func (vm *VM) callContextual(ca contextualAction, argc, calleeSlot, argStart int, tail bool) error {
	switch ca.name {
	case "core-run":
		if argc != 1 {
			return errors.New("core-run expects one argument")
		}
		target := vm.stack[argStart].toExpr()
		if cl, ok := target.(*VMClosure); ok && cl.proto.arity == 0 && !cl.proto.hasRest {
			vm.stack[calleeSlot] = vmVal{ref: cl}
			vm.stack[argStart] = vmVal{}
			vm.sp = calleeSlot + 1
			return vm.callClosure(cl, 0, tail)
		}
		res, err := run(await("core-run", tailValues(ca, []Expr{target}, vm.env), returned))
		if err != nil {
			return err
		}
		return vm.finishCallResult(res, calleeSlot, tail)

	case "apply":
		if argc < 2 {
			return fmt.Errorf("wrong number of arguments of apply, need at least 2, get %d", argc)
		}
		proc := vm.stack[argStart].toExpr()
		argList := vm.stack[vm.sp-1].toExpr()
		prefix := exprSliceFromVMVals(vm.stack[argStart+1 : vm.sp-1])
		var listArgs []Expr
		if t, ok := argList.(*Tuple); ok {
			listArgs = t.elements
		} else {
			var err error
			listArgs, err = unpack(argList)
			if err != nil {
				return fmt.Errorf("apply expects a list as its last argument, got %T", argList)
			}
		}
		total := len(prefix) + len(listArgs)
		vm.ensureStack(calleeSlot + 1 + total + 16)
		vm.stack[calleeSlot] = vmVal{ref: proc}
		for i, item := range prefix {
			vm.stack[calleeSlot+1+i] = vmValFromExpr(item)
		}
		for i, item := range listArgs {
			vm.stack[calleeSlot+1+len(prefix)+i] = vmValFromExpr(item)
		}
		newSP := calleeSlot + 1 + total
		for i := newSP; i < vm.sp; i++ {
			vm.stack[i] = vmVal{}
		}
		vm.sp = newSP
		return vm.callValue(proc, total, tail)

	case "data-fields":
		if argc != 2 {
			return errors.New("data-fields expects a constructor and value")
		}
		tagExpr := vm.stack[argStart].toExpr()
		tag, valid := tagExpr.(*dataProc)
		if !valid || !tag.constructor {
			return fmt.Errorf("match: invalid pattern %s", Print(tagExpr))
		}
		val := vm.stack[argStart+1].toExpr()
		v, ok := val.(*dataValue)
		var res Expr
		if !ok || v.tag != tag {
			res = Boolean(false)
		} else {
			res = makeList(v.fields...)
		}
		return vm.finishCallResult(res, calleeSlot, tail)

	case "call-with-values":
		if argc != 2 {
			return errors.New("call-with-values expects two procedures")
		}
		producer := vm.stack[argStart].toExpr()
		consumer := vm.stack[argStart+1].toExpr()
		if tail && vm.fp > 0 && vm.frames[vm.fp-1].kind == frameBytecode {
			// Reuse caller's return slot on tail call.
			curBase := vm.frames[vm.fp-1].base
			vm.fp--
			retSlot := curBase - 1
			if retSlot < 0 {
				retSlot = 0
			}
			for i := retSlot; i < vm.sp; i++ {
				vm.stack[i] = vmVal{}
			}
			calleeSlot = retSlot
		}
		vm.ensureStack(calleeSlot + 4)
		vm.stack[calleeSlot] = vmVal{}
		vm.stack[calleeSlot+1] = vmVal{ref: producer}
		vm.sp = calleeSlot + 2
		vm.pushFrame(vmFrame{
			kind:     frameCallWithValues,
			base:     calleeSlot,
			consumer: consumer,
		})
		return vm.callValue(producer, 0, false)

	case "call/cc", "call-with-current-continuation":
		if argc != 1 {
			return fmt.Errorf("%s expects 1 arguments", ca.name)
		}
		proc := vm.stack[argStart].toExpr()
		if tail && vm.fp > 0 && vm.frames[vm.fp-1].kind == frameBytecode {
			curBase := vm.frames[vm.fp-1].base
			vm.fp--
			retSlot := curBase - 1
			if retSlot < 0 {
				retSlot = 0
			}
			for i := retSlot; i < vm.sp; i++ {
				vm.stack[i] = vmVal{}
			}
			calleeSlot = retSlot
		}
		// Snapshot continuation representing returning to calleeSlot with current frames.
		k := vm.captureContinuation(calleeSlot)
		vm.ensureStack(calleeSlot + 4)
		vm.stack[calleeSlot] = vmVal{ref: proc}
		vm.stack[calleeSlot+1] = vmVal{ref: k}
		vm.sp = calleeSlot + 2
		return vm.callValue(proc, 1, false)

	case "dynamic-wind":
		if argc != 3 {
			return errors.New("dynamic-wind expects 3 arguments")
		}
		before := vm.stack[argStart].toExpr()
		thunk := vm.stack[argStart+1].toExpr()
		after := vm.stack[argStart+2].toExpr()
		for _, proc := range []Expr{before, thunk, after} {
			if !isCallable(proc) {
				return errors.New("dynamic-wind expects three procedures")
			}
		}
		if tail && vm.fp > 0 && vm.frames[vm.fp-1].kind == frameBytecode {
			curBase := vm.frames[vm.fp-1].base
			vm.fp--
			retSlot := curBase - 1
			if retSlot < 0 {
				retSlot = 0
			}
			for i := retSlot; i < vm.sp; i++ {
				vm.stack[i] = vmVal{}
			}
			calleeSlot = retSlot
		}
		w := &vmWind{before: before, after: after}
		vm.ensureStack(calleeSlot + 4)
		vm.stack[calleeSlot] = vmVal{}
		vm.stack[calleeSlot+1] = vmVal{ref: before}
		vm.sp = calleeSlot + 2
		vm.pushFrame(vmFrame{
			kind:     frameWindEnter,
			base:     calleeSlot,
			consumer: thunk,
			wind:     w,
		})
		return vm.callValue(before, 0, false)

	case "force":
		if argc != 1 {
			return errors.New("force expects one argument")
		}
		p, ok := vm.stack[argStart].toExpr().(*Promise)
		if !ok {
			return errors.New("force expects a promise")
		}
		t := p.computation
		switch t.state {
		case thunkEvaluated:
			return vm.finishCallResult(t.value, calleeSlot, tail)
		case thunkFailed:
			return t.err
		case thunkEvaluating:
			return errors.New("cyclic promise evaluation")
		}
		if t.vmProc != nil {
			t.state = thunkEvaluating
			if tail && vm.fp > 0 && vm.frames[vm.fp-1].kind == frameBytecode {
				curBase := vm.frames[vm.fp-1].base
				vm.fp--
				retSlot := curBase - 1
				if retSlot < 0 {
					retSlot = 0
				}
				for i := retSlot; i < vm.sp; i++ {
					vm.stack[i] = vmVal{}
				}
				calleeSlot = retSlot
			}
			vm.ensureStack(calleeSlot + 4)
			vm.stack[calleeSlot] = vmVal{}
			vm.stack[calleeSlot+1] = vmVal{ref: t.vmProc}
			vm.sp = calleeSlot + 2
			vm.pushFrame(vmFrame{
				kind:  frameForce,
				base:  calleeSlot,
				thunk: t,
			})
			return vm.callClosure(t.vmProc, 0, false)
		}
		res, err := run(forceStep(t))
		if err != nil {
			return err
		}
		return vm.finishCallResult(res, calleeSlot, tail)

	case "map", "for-each", "filter", "fold", "vector-map", "vector-for-each":
		return vm.startSequenceCall(ca.name, argc, calleeSlot, argStart, tail)
	}

	// Fast-path c[ad]+r pair accessors directly without trampoline.
	if len(ca.name) >= 3 && len(ca.name) <= 6 && ca.name[0] == 'c' && ca.name[len(ca.name)-1] == 'r' && isAccessorName(ca.name) {
		if argc != 1 {
			return fmt.Errorf("%s expects one argument", ca.name)
		}
		v := vm.stack[argStart].toExpr()
		for i := len(ca.name) - 2; i >= 1; i-- {
			if v == (Nil{}) {
				return fmt.Errorf("%s: empty list", ca.name)
			}
			pair, ok := v.(*Pair)
			if !ok {
				return fmt.Errorf("%s: expected a pair", ca.name)
			}
			if ca.name[i] == 'a' {
				v = pair.car
			} else {
				v = pair.cdr
			}
		}
		return vm.finishCallResult(v, calleeSlot, tail)
	}

	// Delegate remaining contextualActions (equal?, display, format, eval, load, error, etc.)
	var args []Expr
	if argc > 0 {
		args = exprSliceFromVMVals(vm.stack[argStart:vm.sp])
	}
	res, err := run(await("result", tailValues(ca, args, vm.env), returned))
	if err != nil {
		return err
	}
	return vm.finishCallResult(res, calleeSlot, tail)
}

func isAccessorName(name string) bool {
	for i := 1; i < len(name)-1; i++ {
		if name[i] != 'a' && name[i] != 'd' {
			return false
		}
	}
	return true
}

func isCallable(v Expr) bool {
	switch v.(type) {
	case Action, *dataProc, Procedure, contextualAction, *Continuation, *VMClosure, *VMContinuation:
		return true
	}
	return false
}

func (vm *VM) startSequenceCall(name string, argc, calleeSlot, argStart int, tail bool) error {
	offset := 1
	switch name {
	case "filter":
		if argc != 2 {
			return errors.New("filter expects a procedure and a list")
		}
	case "fold":
		if argc != 3 {
			return errors.New("fold expects three arguments")
		}
		offset = 2
	default:
		if argc < 2 {
			return fmt.Errorf("%s expects a procedure and at least one list", name)
		}
	}
	proc := vm.stack[argStart].toExpr()
	var acc Expr
	if offset == 2 {
		acc = vm.stack[argStart+1].toExpr()
	}
	vector := name == "vector-map" || name == "vector-for-each"
	inputs := make([][]Expr, argc-offset)
	for j := range inputs {
		v := vm.stack[argStart+offset+j].toExpr()
		if vector {
			vec, ok := v.(*Vector)
			if !ok {
				return fmt.Errorf("%s expects a vector at argument %d", name, offset+j+1)
			}
			inputs[j] = vec.elements
		} else {
			lst, err := unpack(v)
			if err != nil {
				return fmt.Errorf("%s expects a list at argument %d: %w", name, offset+j+1, err)
			}
			inputs[j] = lst
		}
		if j > 0 && len(inputs[j]) != len(inputs[0]) {
			return fmt.Errorf("%s expects sequences of equal length", name)
		}
	}

	if len(inputs[0]) == 0 {
		var res Expr
		switch name {
		case "fold":
			res = acc
		case "for-each", "vector-for-each":
			res = nil
		case "vector-map":
			res = &Vector{}
		default:
			res = Nil{}
		}
		return vm.finishCallResult(res, calleeSlot, tail)
	}

	if tail && vm.fp > 0 && vm.frames[vm.fp-1].kind == frameBytecode {
		curBase := vm.frames[vm.fp-1].base
		vm.fp--
		retSlot := curBase - 1
		if retSlot < 0 {
			retSlot = 0
		}
		for i := retSlot; i < vm.sp; i++ {
			vm.stack[i] = vmVal{}
		}
		calleeSlot = retSlot
	}

	var results []Expr
	if name == "map" || name == "vector-map" {
		results = make([]Expr, 0, len(inputs[0]))
	}
	seq := &vmSeqState{
		name:    name,
		proc:    proc,
		acc:     acc,
		inputs:  inputs,
		idx:     0,
		results: results,
		baseSP:  calleeSlot,
	}
	vm.pushFrame(vmFrame{kind: frameSeq, base: calleeSlot, seq: seq})
	return vm.dispatchSeqIter(seq)
}

func (vm *VM) dispatchSeqIter(seq *vmSeqState) error {
	nArgs := len(seq.inputs)
	if seq.name == "fold" {
		nArgs++
	}
	callSlot := seq.baseSP + 1
	vm.ensureStack(callSlot + 1 + nArgs + 16)
	vm.stack[callSlot] = vmVal{ref: seq.proc}
	pos := callSlot + 1
	if seq.name == "fold" {
		vm.stack[pos] = vmValFromExpr(seq.acc)
		pos++
	}
	for _, xs := range seq.inputs {
		vm.stack[pos] = vmValFromExpr(xs[seq.idx])
		pos++
	}
	vm.sp = pos
	return vm.callValue(seq.proc, nArgs, false)
}

func (vm *VM) captureContinuation(retSlot int) *VMContinuation {
	frames := make([]vmFrame, vm.fp)
	for i := 0; i < vm.fp; i++ {
		f := vm.frames[i]
		if f.seq != nil {
			f.seq = f.seq.clone()
		}
		frames[i] = f
	}
	return &VMContinuation{
		stack:  slices.Clone(vm.stack[:retSlot]),
		frames: frames,
		winds:  slices.Clone(vm.winds),
	}
}

func (vm *VM) invokeContinuation(k *VMContinuation, val Expr) error {
	common := 0
	for i := range min(len(vm.winds), len(k.winds)) {
		if vm.winds[i] != k.winds[i] {
			break
		}
		common = i + 1
	}
	if len(vm.winds) > common || len(k.winds) > common {
		tr := &vmTransferState{
			target: k,
			value:  val,
			common: common,
			idx:    common,
		}
		return vm.stepTransfer(tr)
	}
	vm.restoreContinuation(k, val)
	return nil
}

func (vm *VM) stepTransfer(tr *vmTransferState) error {
	// Unwind active dynamic-wind extents outside the shared prefix.
	if !tr.entering {
		if len(vm.winds) > tr.common {
			w := vm.winds[len(vm.winds)-1]
			vm.winds = vm.winds[:len(vm.winds)-1]
			vm.fp = 0
			vm.sp = 0
			vm.ensureStack(8)
			vm.stack[0] = vmVal{}
			vm.stack[1] = vmVal{ref: w.after}
			vm.sp = 2
			vm.pushFrame(vmFrame{kind: frameTransferOut, base: 0, transfer: tr})
			return vm.callValue(w.after, 0, false)
		}
		tr.entering = true
	}
	// Enter target dynamic-wind extents beyond the shared prefix.
	// Each `before` thunk runs outside its own dynamic extent; `w` is appended
	// to `vm.winds` in `frameTransferIn` once `w.before` completes.
	if tr.idx < len(tr.target.winds) {
		w := tr.target.winds[tr.idx]
		tr.idx++
		tr.pending = w
		vm.fp = 0
		vm.sp = 0
		vm.ensureStack(8)
		vm.stack[0] = vmVal{}
		vm.stack[1] = vmVal{ref: w.before}
		vm.sp = 2
		vm.pushFrame(vmFrame{kind: frameTransferIn, base: 0, transfer: tr})
		return vm.callValue(w.before, 0, false)
	}
	vm.restoreContinuation(tr.target, tr.value)
	return nil
}

func (vm *VM) restoreContinuation(k *VMContinuation, val Expr) {
	retSlot := len(k.stack)
	vm.ensureStack(retSlot + 16)
	copy(vm.stack[:retSlot], k.stack)
	for i := retSlot; i < vm.sp; i++ {
		vm.stack[i] = vmVal{}
	}
	vm.stack[retSlot] = vmValFromExpr(val)
	vm.sp = retSlot + 1

	if len(k.frames) > len(vm.frames) {
		vm.frames = make([]vmFrame, len(k.frames)+16)
	}
	for i, f := range k.frames {
		if f.seq != nil {
			f.seq = f.seq.clone()
		}
		vm.frames[i] = f
	}
	vm.fp = len(k.frames)
	vm.winds = slices.Clone(k.winds)

	if vm.fp == 0 {
		vm.result = val
		vm.sp = 0
		vm.done = true
	}
}

func (vm *VM) stepNativeFrame() bool {
	f := vm.frames[vm.fp-1]
	retVal := vm.stack[vm.sp-1].toExpr()
	vm.stack[vm.sp-1] = vmVal{}
	vm.sp--

	switch f.kind {
	case frameSeq:
		seq := f.seq
		switch seq.name {
		case "filter":
			if isTrue(retVal) {
				seq.results = append(seq.results, seq.inputs[0][seq.idx])
			}
		case "fold":
			seq.acc = retVal
		case "map", "vector-map":
			seq.results = append(seq.results, retVal)
		}
		seq.idx++
		if seq.idx < len(seq.inputs[0]) {
			if err := vm.dispatchSeqIter(seq); err != nil {
				return vm.fail(err)
			}
			return vm.done
		}
		// Sequence complete: pop frameSeq and return final value.
		vm.fp--
		var final Expr
		switch seq.name {
		case "fold":
			final = seq.acc
		case "for-each", "vector-for-each":
			final = nil
		case "vector-map":
			final = &Vector{elements: seq.results}
		default:
			final = makeList(seq.results...)
		}
		if vm.fp == 0 {
			vm.result = final
			vm.sp = 0
			vm.done = true
			return true
		}
		vm.stack[f.base] = vmValFromExpr(final)
		vm.sp = f.base + 1
		return false

	case frameCallWithValues:
		vm.fp--
		xs := spread(retVal)
		vm.ensureStack(f.base + 1 + len(xs) + 16)
		vm.stack[f.base] = vmVal{ref: f.consumer}
		for i, item := range xs {
			vm.stack[f.base+1+i] = vmValFromExpr(item)
		}
		vm.sp = f.base + 1 + len(xs)
		if err := vm.callValue(f.consumer, len(xs), false); err != nil {
			return vm.fail(err)
		}
		return vm.done

	case frameForce:
		vm.fp--
		t := f.thunk
		if t.state == thunkEvaluating {
			*t = Thunk{state: thunkEvaluated, value: retVal}
		} else {
			retVal = t.value
		}
		if vm.fp == 0 {
			vm.result = retVal
			vm.sp = 0
			vm.done = true
			return true
		}
		vm.stack[f.base] = vmValFromExpr(retVal)
		vm.sp = f.base + 1
		return false

	case frameWindEnter:
		// `before` finished; push wind extent and invoke body thunk.
		vm.winds = append(vm.winds, f.wind)
		vm.frames[vm.fp-1].kind = frameWindBody
		vm.ensureStack(f.base + 4)
		vm.stack[f.base+1] = vmVal{ref: f.consumer}
		vm.sp = f.base + 2
		if err := vm.callValue(f.consumer, 0, false); err != nil {
			return vm.fail(err)
		}
		return vm.done

	case frameWindBody:
		// Body finished with retVal; pop wind extent and invoke `after`.
		if len(vm.winds) > 0 {
			vm.winds = vm.winds[:len(vm.winds)-1]
		}
		vm.frames[vm.fp-1].kind = frameWindAfter
		vm.frames[vm.fp-1].savedVal = retVal
		vm.ensureStack(f.base + 4)
		vm.stack[f.base+1] = vmVal{ref: f.wind.after}
		vm.sp = f.base + 2
		if err := vm.callValue(f.wind.after, 0, false); err != nil {
			return vm.fail(err)
		}
		return vm.done

	case frameWindAfter:
		// `after` finished; return saved body result.
		vm.fp--
		if vm.fp == 0 {
			vm.result = f.savedVal
			vm.sp = 0
			vm.done = true
			return true
		}
		vm.stack[f.base] = vmValFromExpr(f.savedVal)
		vm.sp = f.base + 1
		return false

	case frameTransferOut:
		vm.fp--
		if err := vm.stepTransfer(f.transfer); err != nil {
			return vm.fail(err)
		}
		return vm.done

	case frameTransferIn:
		vm.fp--
		vm.winds = append(vm.winds, f.transfer.pending)
		f.transfer.pending = nil
		if err := vm.stepTransfer(f.transfer); err != nil {
			return vm.fail(err)
		}
		return vm.done
	}
	return vm.fail(fmt.Errorf("invalid native frame kind %d", f.kind))
}
