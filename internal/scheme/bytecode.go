package scheme

import (
	"errors"
	"fmt"
	"strings"
)

// vmOp is a single 8-bit bytecode opcode stored in the low byte of a uint32 instruction.
type vmOp uint8

const (
	opConst vmOp = iota // arg: const index -> push consts[arg]
	opNil               // push Nil{}
	opTrue              // push Boolean(true)
	opFalse             // push Boolean(false)
	opPop               // sp--
	opDup               // push stack[sp-1]

	// Direct unboxed local slots: stack[base+arg]
	opGetLocal // push stack[base+arg] (error if uninitializedSentinel)
	opSetLocal // stack[base+arg] = pop()

	// Boxed local slots (*vmCell in stack[base+arg]) for captured, mutated, or letrec bindings
	opAllocCell    // stack[base+arg] = &vmCell{val: uninitializedSentinel}
	opBoxLocal     // stack[base+arg] = &vmCell{val: stack[base+arg]}
	opGetLocalCell // push stack[base+arg].(*vmCell).val (error if uninitializedSentinel)
	opSetLocalCell // stack[base+arg].(*vmCell).val = pop()

	// Captured upvalues (closure.upvalues[arg] is *vmCell)
	opGetUpvalue     // push upvalues[arg].val (error if uninitializedSentinel)
	opSetUpvalue     // upvalues[arg].val = pop()
	opGetFlatUpvalue // push immutable flatUpvals[arg] directly (zero cell/boxing)

	// Globals (cached in vm.globalCache[arg] using env.epoch)
	opGetGlobal        // lookup globals[arg], push value
	opSetGlobal        // assign pop() to globals[arg] in vm.env
	opDefineGlobal     // vm.env.defineSymbol(globals[arg], pop())
	opCheckGlobalBound // verify globals[arg] is bound in vm.env before RHS evaluation

	// Control flow (signed 24-bit relative offset from next ip)
	opJump        // ip += sarg
	opJumpIfFalse // if pop() == Boolean(false) { ip += sarg }

	// Closures & Calls
	opClosure  // arg: proto index -> push *VMClosure
	opCall     // arg: argc -> call stack[sp-1-argc] with argc args
	opTailCall // arg: argc -> tail-call stack[sp-1-argc] with argc args
	opReturn   // return stack[sp-1]

	// Destructuring & Syntax
	opSpreadCheck // arg: expected count -> pop val, spread, check len, push elements[0..n-1]
	opQuoteSyntax // arg: const index (*vmSyntaxConst) -> call quoteSyntax, push result

	// Fast-path global primitives (argA: fastOpKind | tailBit, argB: globalIdx)
	opFastUnary
	opFastBinary
)

type fastOpKind uint8

const (
	fastNone fastOpKind = iota
	fastCar
	fastCdr
	fastNullP
	fastPairP
	fastNot
	fastLength
	fastStringLen
	fastVectorLen
	fastAbs
	fastAdd
	fastSub
	fastMul
	fastDiv
	fastQuotient
	fastRemainder
	fastModulo
	fastEqNum
	fastLt
	fastLe
	fastGt
	fastGe
	fastEqP
	fastEqvP
	fastCons
	fastStringRef
	fastVectorRef
	fastLastOp = fastVectorRef
)

const fastTailBit = 0x80

func encodeInst(op vmOp, arg int) uint32 {
	return uint32(op) | (uint32(arg) << 8)
}

func encodeSignedInst(op vmOp, sarg int) uint32 {
	return uint32(op) | (uint32(int32(sarg)) << 8)
}

func encodeABInst(op vmOp, a uint8, b uint16) uint32 {
	return uint32(op) | (uint32(a) << 8) | (uint32(b) << 16)
}

func fastOpForSymbol(name string, argc int) fastOpKind {
	if argc == 1 {
		switch name {
		case "car":
			return fastCar
		case "cdr":
			return fastCdr
		case "null?":
			return fastNullP
		case "pair?":
			return fastPairP
		case "not":
			return fastNot
		case "length":
			return fastLength
		case "string-length":
			return fastStringLen
		case "vector-length":
			return fastVectorLen
		case "abs":
			return fastAbs
		}
	} else if argc == 2 {
		switch name {
		case "+":
			return fastAdd
		case "-":
			return fastSub
		case "*":
			return fastMul
		case "/":
			return fastDiv
		case "quotient":
			return fastQuotient
		case "remainder":
			return fastRemainder
		case "modulo":
			return fastModulo
		case "=":
			return fastEqNum
		case "<":
			return fastLt
		case "<=":
			return fastLe
		case ">":
			return fastGt
		case ">=":
			return fastGe
		case "eq?":
			return fastEqP
		case "eqv?":
			return fastEqvP
		case "cons":
			return fastCons
		case "string-ref":
			return fastStringRef
		case "vector-ref":
			return fastVectorRef
		}
	}
	return fastNone
}

func fastOpName(kind fastOpKind) string {
	switch kind {
	case fastCar:
		return "car"
	case fastCdr:
		return "cdr"
	case fastNullP:
		return "null?"
	case fastPairP:
		return "pair?"
	case fastNot:
		return "not"
	case fastLength:
		return "length"
	case fastStringLen:
		return "string-length"
	case fastVectorLen:
		return "vector-length"
	case fastAbs:
		return "abs"
	case fastAdd:
		return "+"
	case fastSub:
		return "-"
	case fastMul:
		return "*"
	case fastDiv:
		return "/"
	case fastQuotient:
		return "quotient"
	case fastRemainder:
		return "remainder"
	case fastModulo:
		return "modulo"
	case fastEqNum:
		return "="
	case fastLt:
		return "<"
	case fastLe:
		return "<="
	case fastGt:
		return ">"
	case fastGe:
		return ">="
	case fastEqP:
		return "eq?"
	case fastEqvP:
		return "eqv?"
	case fastCons:
		return "cons"
	case fastStringRef:
		return "string-ref"
	case fastVectorRef:
		return "vector-ref"
	}
	return ""
}

type vmUpvalueDesc struct {
	isLocal bool
	index   uint16
}

type vmSyntaxConst struct {
	datum  Expr
	origin *Origin
}

func (*vmSyntaxConst) exprNode()     {}
func (*vmSyntaxConst) Print() string { return "#<syntax-const>" }

// VMProto is the compiled bytecode prototype for a top-level chunk or lambda.
type VMProto struct {
	name       string
	arity      int // number of fixed parameters
	hasRest    bool
	numLocals  int // total stack slots reserved in frame (params + locals)
	maxStack   int // maximum stack slots needed above frame base
	code       []uint32
	consts     []Expr
	vmConsts   []vmVal // pre-unboxed consts parallel to consts
	protos     []*VMProto
	upvalues   []vmUpvalueDesc
	flatUpvals []vmUpvalueDesc
	localNames []string
	upvalNames []string
	flatNames  []string
	typedOps   []typedOpKind // optional per-PC typed fast-op specialization (parallel to code)
	chunk      *VMChunk
}

func (p *VMProto) populateVMConsts() {
	if p == nil {
		return
	}
	for _, sub := range p.protos {
		sub.populateVMConsts()
	}
	if len(p.consts) == 0 {
		p.vmConsts = nil
		return
	}
	p.vmConsts = make([]vmVal, len(p.consts))
	for i, c := range p.consts {
		p.vmConsts[i] = vmValFromExpr(c)
	}
}

// VMChunk holds a compiled Core Scheme program and its shared global symbol table.
type VMChunk struct {
	main    *VMProto
	globals []Symbol
	fastOps []fastOpKind // expected fastOp for each global slot (or fastNone)
}

// CompileCore compiles a Core Scheme expression into a bytecode VMChunk.
// It supports the 8 Core forms (lambda, if, define, set!, begin, letrec, quote, syntax),
// literals, lexical slots/upvalues, globals, rest parameters, and bracket destructuring.
func CompileCore(expr Expr, env *Environment) (*VMChunk, error) {
	if cyclicCode(expr) {
		return nil, errors.New("cyclic core code")
	}
	chunk := &VMChunk{}
	bc := &bytecodeCompiler{
		chunk:     chunk,
		env:       env,
		globalMap: make(map[globalKey]int),
	}
	root := bc.newFunc("<main>", nil)
	if err := bc.analyzeTop(root, expr); err != nil {
		return nil, err
	}
	root.block.topMasked = make(map[string]bool)
	if err := bc.compileExpr(root, expr, true, nil); err != nil {
		return nil, err
	}
	chunk.main = root.proto
	optimizeVMChunk(chunk)
	chunk.main.populateVMConsts()
	for p, ops := range analyzeChunkTypedOps(chunk) {
		p.typedOps = ops
	}
	return chunk, nil
}

// ExpandCore lowers surface Scheme code (including macros, let, let*, cond, and, or,
// quasiquote, delay, match, define-data, etc.) to Core Scheme using the environment's compiler.
func ExpandCore(expr Expr, env *Environment) (Expr, error) {
	c := findCompiler(env)
	if c == nil {
		return expr, nil
	}
	return run(c.ready(func() evalStep {
		return compileStep(c.active, expr, env)
	}))
}

// CompileExpr expands surface Scheme code to Core (optionally optimizing if enabled on env)
// and compiles it into a VMChunk.
func CompileExpr(expr Expr, env *Environment) (*VMChunk, error) {
	c := findCompiler(env)
	if c == nil || !c.opt {
		if core, ok := fastLowerToCore(expr, env); ok {
			return CompileCore(core, env)
		}
	}
	core, err := ExpandCore(expr, env)
	if err != nil {
		return nil, err
	}
	if c != nil && c.opt {
		core, err = run(c.rewrite(core, env, false, false))
		if err != nil {
			return nil, err
		}
	}
	return CompileCore(core, env)
}

// CompileSequence expands and compiles a sequence of top-level Scheme forms into a single VMChunk.
func CompileSequence(exprs []Expr, env *Environment) (*VMChunk, error) {
	if len(exprs) == 0 {
		return nil, errors.New("empty program")
	}
	var form Expr
	if len(exprs) == 1 {
		form = exprs[0]
	} else {
		form = &Pair{car: Symbol{content: "begin"}, cdr: makeList(exprs...)}
	}
	return CompileExpr(form, env)
}

// CompileSource parses, expands, and compiles Scheme source text into a VMChunk.
func CompileSource(file, source string, env *Environment) (*VMChunk, error) {
	lexer := Lexer{input: source, file: file}
	parser := Parser{tokens: lexer.GetToken()}
	exprs, err := parser.ParseSequence()
	if err != nil {
		return nil, err
	}
	return CompileSequence(exprs, env)
}

func findCompiler(env *Environment) *schemeCompiler {
	for s := env; s != nil; s = s.parent {
		if s.compiler != nil {
			return s.compiler
		}
	}
	return nil
}

type globalKey struct {
	key string
	// Retain mark pointer identity for marked core/macro identifiers so different
	// macro scopes don't collide in the global symbol table.
	mark *syntaxMark
}

type localVar struct {
	sym      Symbol
	baseKey  string // key with local mark stripped, if local-marked
	slot     int
	depth    int // lexical block depth inside function
	boxed    bool
	captured bool
	mutated  bool
	isLetrec bool
	fn       *funcCompiler
}

type lexicalBlock struct {
	parent    *lexicalBlock
	fn        *funcCompiler
	vars      map[string]*localVar // key -> var
	baseVars  map[string]*localVar // stripped key -> var (for local-marked internal defines)
	fwdVars   map[string]*localVar // forward-declared internal defines in same begin block
	fwdBase   map[string]*localVar // forward-declared stripped keys
	isTop     bool
	topMasked map[string]bool // top-level defines seen so far (for keyword shadowing)
}

type funcCompiler struct {
	parent        *funcCompiler
	proto         *VMProto
	block         *lexicalBlock
	nextSlot      int
	upvalMap      map[*localVar]int
	upvalVars     []*localVar
	flatMap       map[*localVar]int
	flatVars      []*localVar
	allocated     map[int]bool
	lambdaInfo    map[*Pair]*lambdaMeta
	letrecInfo    map[*Pair]*letrecMeta
	beginDefs     map[*Pair][]*localVar
	defineVars    map[*Pair][]*localVar
	selfRecVar    *localVar // bound var when compiling an immediately self-tail-recursive named-let/letrec lambda
	selfLoopEntry int       // instruction index right after parameter prologue
}

type letrecMeta struct {
	vars  []*localVar
	block *lexicalBlock
}

type lambdaMeta struct {
	child      *funcCompiler
	params     []Expr // normalized parameters (may include *pattern and &rest)
	arity      int
	hasRest    bool
	paramVars  []*localVar   // direct param slot vars (nil for *pattern param)
	patVars    [][]*localVar // unpacked vars for each *pattern param (parallel to params)
	paramSlots []int         // stack slot for each param
}

type bytecodeCompiler struct {
	chunk     *VMChunk
	env       *Environment
	globalMap map[globalKey]int
}

func (bc *bytecodeCompiler) newFunc(name string, parent *funcCompiler) *funcCompiler {
	fc := &funcCompiler{
		parent:        parent,
		proto:         &VMProto{name: name, chunk: bc.chunk},
		upvalMap:      make(map[*localVar]int),
		flatMap:       make(map[*localVar]int),
		allocated:     make(map[int]bool),
		lambdaInfo:    make(map[*Pair]*lambdaMeta),
		letrecInfo:    make(map[*Pair]*letrecMeta),
		beginDefs:     make(map[*Pair][]*localVar),
		defineVars:    make(map[*Pair][]*localVar),
		selfLoopEntry: -1,
	}
	var parentBlock *lexicalBlock
	if parent != nil {
		parentBlock = parent.block
	}
	fc.block = &lexicalBlock{
		parent:    parentBlock,
		fn:        fc,
		vars:      make(map[string]*localVar),
		baseVars:  make(map[string]*localVar),
		fwdVars:   make(map[string]*localVar),
		fwdBase:   make(map[string]*localVar),
		isTop:     parent == nil,
		topMasked: make(map[string]bool),
	}
	return fc
}

func (bc *bytecodeCompiler) allocSlot(fc *funcCompiler, sym Symbol) *localVar {
	slot := fc.nextSlot
	fc.nextSlot++
	fc.proto.localNames = append(fc.proto.localNames, sym.content)
	if fc.nextSlot > fc.proto.numLocals {
		fc.proto.numLocals = fc.nextSlot
	}
	baseKey := ""
	if sym.mark != nil && sym.mark.local {
		base := sym
		base.mark = sym.mark.previous
		baseKey = base.key()
	}
	return &localVar{
		sym:     sym,
		baseKey: baseKey,
		slot:    slot,
		fn:      fc,
	}
}

func (b *lexicalBlock) declare(v *localVar) {
	b.vars[v.sym.key()] = v
	if v.baseKey != "" {
		b.baseVars[v.baseKey] = v
	}
}

func (b *lexicalBlock) declareForward(v *localVar) {
	b.fwdVars[v.sym.key()] = v
	if v.baseKey != "" {
		b.fwdBase[v.baseKey] = v
	}
}

func (b *lexicalBlock) resolve(sym Symbol, currentFn *funcCompiler) *localVar {
	key := sym.key()
	for cur := b; cur != nil; cur = cur.parent {
		if v := cur.vars[key]; v != nil {
			return v
		}
		if v := cur.baseVars[key]; v != nil {
			return v
		}
		// Inside a nested lambda, forward internal defines in an enclosing begin block
		// are visible (matching mutually recursive internal define semantics).
		if cur.fn != currentFn {
			if v := cur.fwdVars[key]; v != nil {
				return v
			}
			if v := cur.fwdBase[key]; v != nil {
				return v
			}
		}
	}
	return nil
}

func (b *lexicalBlock) isShadowedTop(sym Symbol) bool {
	key := sym.key()
	for cur := b; cur != nil; cur = cur.parent {
		if cur.topMasked[key] {
			return true
		}
		if sym.mark == nil && cur.topMasked[sym.content] {
			return true
		}
	}
	return false
}

// classifyHead returns the Core special form name if xs[0] is an unshadowed Core keyword,
// or "" for a regular application. Returns an error for unexpanded macros.
func (bc *bytecodeCompiler) classifyHead(head Expr, blk *lexicalBlock, currentFn *funcCompiler) (string, error) {
	sym, ok := head.(Symbol)
	if !ok {
		return "", nil
	}
	if blk.resolve(sym, currentFn) != nil {
		return "", nil
	}
	if blk.isShadowedTop(sym) {
		return "", nil
	}
	if bc.env != nil {
		if op, err := bc.env.lookupSymbol(sym); err == nil {
			if _, isMacro := op.(Macro); isMacro {
				return "", fmt.Errorf("unexpanded macro %s", sym.content)
			}
			return "", nil
		}
	}
	if isKeyword(sym) {
		return sym.content, nil
	}
	return "", nil
}

// Pass 1: Analyze lexical scopes, captures, mutations, and internal defines.
func (bc *bytecodeCompiler) analyzeTop(root *funcCompiler, expr Expr) error {
	return bc.analyze(root, root.block, expr, nil, 0)
}

func (bc *bytecodeCompiler) analyze(fc *funcCompiler, blk *lexicalBlock, expr Expr, o *Origin, depth int) error {
	if depth >= 512 {
		return o.wrap(errors.New("core syntax depth limit exceeded"))
	}
	switch x := expr.(type) {
	case Symbol:
		if v := blk.resolve(x, fc); v != nil {
			if v.fn != fc {
				// Mark captured; only mutable, letrec, or forward-defined vars require boxing in vmCell.
				v.captured = true
			}
		}
		return nil
	case Nil, *pattern, nil:
		return o.wrap(errors.New("invalid core expression"))
	case *Pair:
		if x.origin != nil {
			o = x.origin
		}
	default:
		return nil
	}

	p := expr.(*Pair)
	xs, err := unpack(p)
	if err != nil {
		return o.wrap(err)
	}
	name, err := bc.classifyHead(xs[0], blk, fc)
	if err != nil {
		return o.wrap(err)
	}
	args := xs[1:]
	arityErr := func(n int) error {
		return o.wrap(fmt.Errorf("core %s expects %d operands, got %d", name, n, len(args)))
	}

	switch name {
	case "quote", "syntax":
		if len(args) != 1 {
			return arityErr(1)
		}
		return nil

	case "if":
		if len(args) != 3 {
			return arityErr(3)
		}
		for _, a := range args {
			if err := bc.analyze(fc, blk, a, o, depth+1); err != nil {
				return err
			}
		}
		return nil

	case "begin":
		if len(args) == 0 {
			return o.wrap(errors.New("empty core begin"))
		}
		// Pre-scan internal defines in non-top-level begin blocks (lambdas and letrecs)
		// so mutually recursive internal defines resolve inside sibling lambdas.
		if !blk.isTop {
			var preDefs []*localVar
			for _, sub := range args {
				sp, ok := sub.(*Pair)
				if !ok {
					continue
				}
				sxs, err := unpack(sp)
				if err != nil || len(sxs) != 3 {
					continue
				}
				sname, err := bc.classifyHead(sxs[0], blk, fc)
				if err != nil || sname != "define" {
					continue
				}
				vars, err := bc.preDeclareInternalDefine(fc, blk, sxs[1], o)
				if err != nil {
					return err
				}
				fc.defineVars[sp] = vars
				preDefs = append(preDefs, vars...)
			}
			if len(preDefs) > 0 {
				fc.beginDefs[p] = preDefs
			}
		}
		for _, sub := range args {
			if err := bc.analyze(fc, blk, sub, o, depth+1); err != nil {
				return err
			}
		}
		return nil

	case "define":
		if len(args) != 2 {
			return arityErr(2)
		}
		if blk.isTop {
			// Top-level define: validate target and mask keywords for subsequent forms.
			if err := bc.validateTarget(args[0], o); err != nil {
				return err
			}
			bc.maskTopTarget(blk, args[0])
			return bc.analyze(fc, blk, args[1], o, depth+1)
		}
		// Internal define inside a lambda/letrec.
		vars := fc.defineVars[p]
		if vars == nil {
			vars, err = bc.preDeclareInternalDefine(fc, blk, args[0], o)
			if err != nil {
				return err
			}
			fc.defineVars[p] = vars
		}
		// Make the binding visible to its own RHS if RHS is a lambda (recursive define),
		// or to subsequent statements in the block.
		for _, v := range vars {
			if v != nil {
				blk.declareForward(v)
			}
		}
		if err := bc.analyze(fc, blk, args[1], o, depth+1); err != nil {
			return err
		}
		for _, v := range vars {
			if v != nil {
				blk.declare(v)
			}
		}
		return nil

	case "set!":
		if len(args) != 2 {
			return arityErr(2)
		}
		if err := bc.validateTarget(args[0], o); err != nil {
			return err
		}
		bc.markSetTarget(fc, blk, args[0])
		return bc.analyze(fc, blk, args[1], o, depth+1)

	case "lambda":
		if len(args) < 2 {
			return o.wrap(errors.New("lambda: expected parameters and a body"))
		}
		params, err := parameters(args[0])
		if err != nil {
			return o.wrap(err)
		}
		child := bc.newFunc("<lambda>", fc)
		child.block.parent = blk
		meta, err := bc.analyzeLambdaParams(child, params, o)
		if err != nil {
			return err
		}
		fc.lambdaInfo[p] = meta
		for _, bodyExpr := range args[1:] {
			if err := bc.analyze(child, child.block, bodyExpr, o, depth+1); err != nil {
				return err
			}
		}
		// Store child's analyzed metadata into child via fc? We attach child's info on Pass 2 directly
		// by keeping child's lambdaInfo/letrecInfo/beginDefs/defineVars merged?
		// Better: attach meta on bc or keep maps on bytecodeCompiler keyed by *Pair!
		// Wait: a *Pair is unique per AST node unless shared! Let's copy child's maps up or keep
		// per-func maps on child stored inside meta!
		meta.child = child
		return nil

	case "letrec":
		if len(args) < 2 {
			return o.wrap(errors.New("letrec: expected bindings and a body"))
		}
		bindings, err := unpack(args[0])
		if err != nil {
			return o.wrap(errors.New("letrec: expected a list of bindings"))
		}
		childBlk := &lexicalBlock{
			parent:   blk,
			fn:       fc,
			vars:     make(map[string]*localVar),
			baseVars: make(map[string]*localVar),
			fwdVars:  make(map[string]*localVar),
			fwdBase:  make(map[string]*localVar),
		}
		seen := make(map[string]bool, len(bindings))
		vars := make([]*localVar, len(bindings))
		rhsList := make([]Expr, len(bindings))
		for i, b := range bindings {
			sym, rhs, err := parseBinding(b)
			if err != nil {
				return o.wrap(fmt.Errorf("letrec: %w", err))
			}
			if seen[sym.key()] {
				return o.wrap(fmt.Errorf("letrec: duplicate binding %s", sym.content))
			}
			seen[sym.key()] = true
			v := bc.allocSlot(fc, sym)
			v.isLetrec = true
			v.boxed = true
			childBlk.declare(v)
			vars[i] = v
			rhsList[i] = rhs
		}
		fc.letrecInfo[p] = &letrecMeta{vars: vars, block: childBlk}
		for _, rhs := range rhsList {
			if err := bc.analyze(fc, childBlk, rhs, o, depth+1); err != nil {
				return err
			}
		}
		for _, bodyExpr := range args[1:] {
			if err := bc.analyze(fc, childBlk, bodyExpr, o, depth+1); err != nil {
				return err
			}
		}
		return nil

	case "":
		for _, item := range xs {
			if err := bc.analyze(fc, blk, item, o, depth+1); err != nil {
				return err
			}
		}
		return nil

	default:
		return o.wrap(fmt.Errorf("non-core syntax %s", name))
	}
}

func (bc *bytecodeCompiler) preDeclareInternalDefine(fc *funcCompiler, blk *lexicalBlock, target Expr, o *Origin) ([]*localVar, error) {
	switch t := target.(type) {
	case Symbol:
		if existing := blk.vars[t.key()]; existing != nil {
			existing.mutated = true
			existing.boxed = true
			return []*localVar{existing}, nil
		}
		if existing := blk.fwdVars[t.key()]; existing != nil {
			existing.mutated = true
			existing.boxed = true
			return []*localVar{existing}, nil
		}
		v := bc.allocSlot(fc, t)
		v.boxed = true // internal defines may be referenced by sibling lambdas or mutated
		blk.declareForward(v)
		return []*localVar{v}, nil
	case *pattern:
		if err := t.validate(make(map[string]bool)); err != nil {
			return nil, o.wrap(err)
		}
		vars := make([]*localVar, len(t.names))
		for i, n := range t.names {
			if named(n, "_") {
				continue
			}
			sym := n.(Symbol)
			if existing := blk.vars[sym.key()]; existing != nil {
				existing.mutated = true
				existing.boxed = true
				vars[i] = existing
			} else if existing := blk.fwdVars[sym.key()]; existing != nil {
				existing.mutated = true
				existing.boxed = true
				vars[i] = existing
			} else {
				v := bc.allocSlot(fc, sym)
				v.boxed = true
				blk.declareForward(v)
				vars[i] = v
			}
		}
		return vars, nil
	default:
		return nil, o.wrap(errors.New("expected a binding target"))
	}
}

func (bc *bytecodeCompiler) validateTarget(target Expr, o *Origin) error {
	switch t := target.(type) {
	case Symbol:
		return nil
	case *pattern:
		if err := t.validate(make(map[string]bool)); err != nil {
			return o.wrap(err)
		}
		return nil
	default:
		return o.wrap(errors.New("expected a binding target"))
	}
}

func (bc *bytecodeCompiler) maskTopTarget(blk *lexicalBlock, target Expr) {
	switch t := target.(type) {
	case Symbol:
		blk.topMasked[t.key()] = true
		if t.mark != nil && t.mark.local {
			base := t
			base.mark = t.mark.previous
			blk.topMasked[base.key()] = true
		}
	case *pattern:
		for _, n := range t.names {
			if !named(n, "_") {
				bc.maskTopTarget(blk, n)
			}
		}
	}
}

func (bc *bytecodeCompiler) markSetTarget(fc *funcCompiler, blk *lexicalBlock, target Expr) {
	switch t := target.(type) {
	case Symbol:
		if v := blk.resolve(t, fc); v != nil {
			v.mutated = true
			v.boxed = true
			if v.fn != fc {
				v.captured = true
			}
		}
	case *pattern:
		for _, n := range t.names {
			if !named(n, "_") {
				bc.markSetTarget(fc, blk, n)
			}
		}
	}
}

// Add child pointer field to lambdaMeta so Pass 2 gets the exact analyzed funcCompiler.
func (bc *bytecodeCompiler) analyzeLambdaParams(child *funcCompiler, params []Expr, o *Origin) (*lambdaMeta, error) {
	n := len(params)
	hasRest := n >= 2 && params[n-2] == (Symbol{content: "&rest"})
	arity := n
	if hasRest {
		arity = n - 2
	}
	seen := make(map[string]bool)
	meta := &lambdaMeta{
		params:  params,
		arity:   arity,
		hasRest: hasRest,
	}
	child.proto.arity = arity
	child.proto.hasRest = hasRest

	// First allocate raw parameter slots 0..arity-1 (and slot arity for rest).
	rawCount := arity
	if hasRest {
		rawCount = arity + 1
	}
	meta.paramVars = make([]*localVar, rawCount)
	meta.patVars = make([][]*localVar, rawCount)
	meta.paramSlots = make([]int, rawCount)

	for i := 0; i < arity; i++ {
		switch p := params[i].(type) {
		case Symbol:
			if seen[p.key()] {
				return nil, o.wrap(fmt.Errorf("duplicate binding %s", p.content))
			}
			seen[p.key()] = true
			v := bc.allocSlot(child, p)
			child.block.declare(v)
			meta.paramVars[i] = v
			meta.paramSlots[i] = v.slot
		case *pattern:
			if err := p.validate(seen); err != nil {
				return nil, o.wrap(err)
			}
			// Reserve raw slot for the incoming tuple argument.
			raw := bc.allocSlot(child, Symbol{content: "<pattern>"})
			meta.paramSlots[i] = raw.slot
		}
	}
	if hasRest {
		restSym := params[arity+1].(Symbol)
		if seen[restSym.key()] {
			return nil, o.wrap(fmt.Errorf("duplicate binding %s", restSym.content))
		}
		seen[restSym.key()] = true
		v := bc.allocSlot(child, restSym)
		child.block.declare(v)
		meta.paramVars[arity] = v
		meta.paramSlots[arity] = v.slot
	}
	// Allocate unpacked local slots for any *pattern parameters after the raw param slots.
	for i := 0; i < arity; i++ {
		pat, ok := params[i].(*pattern)
		if !ok {
			continue
		}
		unpacked := make([]*localVar, len(pat.names))
		for j, name := range pat.names {
			if named(name, "_") {
				continue
			}
			v := bc.allocSlot(child, name.(Symbol))
			child.block.declare(v)
			unpacked[j] = v
		}
		meta.patVars[i] = unpacked
	}
	return meta, nil
}

// We need a child *funcCompiler field on lambdaMeta. Let's include it via type definition!
// Wait: Go structs can't be extended in another block — let's put `child *funcCompiler` directly
// in `lambdaMeta` above (already referenced!). Let's verify `lambdaMeta` definition!

func (bc *bytecodeCompiler) addConst(fc *funcCompiler, val Expr) int {
	for i, existing := range fc.proto.consts {
		if constEqual(existing, val) {
			return i
		}
	}
	fc.proto.consts = append(fc.proto.consts, val)
	return len(fc.proto.consts) - 1
}

func constEqual(a, b Expr) bool {
	switch x := a.(type) {
	case Boolean:
		y, ok := b.(Boolean)
		return ok && x == y
	case Character:
		y, ok := b.(Character)
		return ok && x == y
	case Number:
		y, ok := b.(Number)
		return ok && x.exact() == y.exact() && x.equal(y)
	case Symbol:
		y, ok := b.(Symbol)
		return ok && x.content == y.content && x.mark == y.mark
	default:
		return false
	}
}

func (bc *bytecodeCompiler) addGlobal(sym Symbol, expectedFast fastOpKind) int {
	k := globalKey{key: sym.key(), mark: sym.mark}
	if idx, ok := bc.globalMap[k]; ok {
		if expectedFast != fastNone && bc.chunk.fastOps[idx] == fastNone {
			bc.chunk.fastOps[idx] = expectedFast
		}
		return idx
	}
	idx := len(bc.chunk.globals)
	bc.chunk.globals = append(bc.chunk.globals, sym)
	bc.chunk.fastOps = append(bc.chunk.fastOps, expectedFast)
	bc.globalMap[k] = idx
	return idx
}

func (bc *bytecodeCompiler) emit(fc *funcCompiler, ins uint32) int {
	fc.proto.code = append(fc.proto.code, ins)
	return len(fc.proto.code) - 1
}

func (bc *bytecodeCompiler) patchJump(fc *funcCompiler, jumpPos int) {
	offset := len(fc.proto.code) - (jumpPos + 1)
	op := vmOp(fc.proto.code[jumpPos] & 0xFF)
	fc.proto.code[jumpPos] = encodeSignedInst(op, offset)
}

func (bc *bytecodeCompiler) resolveUpvalue(fc *funcCompiler, target *localVar) int {
	if idx, ok := fc.upvalMap[target]; ok {
		return idx
	}
	var desc vmUpvalueDesc
	if target.fn == fc.parent {
		desc = vmUpvalueDesc{isLocal: true, index: uint16(target.slot)}
	} else {
		parentIdx := bc.resolveUpvalue(fc.parent, target)
		desc = vmUpvalueDesc{isLocal: false, index: uint16(parentIdx)}
	}
	idx := len(fc.proto.upvalues)
	fc.proto.upvalues = append(fc.proto.upvalues, desc)
	fc.proto.upvalNames = append(fc.proto.upvalNames, target.sym.content)
	fc.upvalMap[target] = idx
	fc.upvalVars = append(fc.upvalVars, target)
	return idx
}

func (bc *bytecodeCompiler) resolveFlatUpvalue(fc *funcCompiler, target *localVar) int {
	if idx, ok := fc.flatMap[target]; ok {
		return idx
	}
	var desc vmUpvalueDesc
	if target.fn == fc.parent {
		desc = vmUpvalueDesc{isLocal: true, index: uint16(target.slot)}
	} else {
		parentIdx := bc.resolveFlatUpvalue(fc.parent, target)
		desc = vmUpvalueDesc{isLocal: false, index: uint16(parentIdx)}
	}
	idx := len(fc.proto.flatUpvals)
	fc.proto.flatUpvals = append(fc.proto.flatUpvals, desc)
	fc.proto.flatNames = append(fc.proto.flatNames, target.sym.content)
	fc.flatMap[target] = idx
	fc.flatVars = append(fc.flatVars, target)
	return idx
}

// Pass 2: Emit compact bytecode from the analyzed Core AST.
func (bc *bytecodeCompiler) compileExpr(fc *funcCompiler, expr Expr, tail bool, blk *lexicalBlock) error {
	if blk == nil {
		blk = fc.block
	}
	emitRet := func() {
		if tail {
			bc.emit(fc, encodeInst(opReturn, 0))
		}
	}

	switch x := expr.(type) {
	case Boolean:
		if x {
			bc.emit(fc, encodeInst(opTrue, 0))
		} else {
			bc.emit(fc, encodeInst(opFalse, 0))
		}
		emitRet()
		return nil

	case *Vector:
		idx := bc.addConst(fc, syntaxDatum(x))
		bc.emit(fc, encodeInst(opConst, idx))
		emitRet()
		return nil

	case Number, Character, *String, *Tuple, *syntaxObject, *dataProc, *dataValue, *Continuation, *VMContinuation, *VMClosure, *Port, eofObject, *Environment, *Promise, *Thunk, Action, contextualAction, Procedure, Macro:
		idx := bc.addConst(fc, x)
		bc.emit(fc, encodeInst(opConst, idx))
		emitRet()
		return nil

	case Symbol:
		if v := blk.resolve(x, fc); v != nil {
			if v.fn == fc {
				if v.boxed {
					bc.emit(fc, encodeInst(opGetLocalCell, v.slot))
				} else {
					bc.emit(fc, encodeInst(opGetLocal, v.slot))
				}
			} else if v.boxed {
				uvIdx := bc.resolveUpvalue(fc, v)
				bc.emit(fc, encodeInst(opGetUpvalue, uvIdx))
			} else {
				fvIdx := bc.resolveFlatUpvalue(fc, v)
				bc.emit(fc, encodeInst(opGetFlatUpvalue, fvIdx))
			}
		} else {
			gIdx := bc.addGlobal(x, fastNone)
			bc.emit(fc, encodeInst(opGetGlobal, gIdx))
		}
		emitRet()
		return nil

	case *Pair:
		return bc.compilePair(fc, blk, x, tail)

	default:
		return fmt.Errorf("cannot compile %T", expr)
	}
}

func (bc *bytecodeCompiler) compilePair(fc *funcCompiler, blk *lexicalBlock, p *Pair, tail bool) error {
	xs, err := unpack(p)
	if err != nil {
		return err
	}
	name, err := bc.classifyHead(xs[0], blk, fc)
	if err != nil {
		return err
	}
	args := xs[1:]

	switch name {
	case "quote":
		datum := syntaxDatum(args[0])
		switch d := datum.(type) {
		case Nil:
			bc.emit(fc, encodeInst(opNil, 0))
		case Boolean:
			if d {
				bc.emit(fc, encodeInst(opTrue, 0))
			} else {
				bc.emit(fc, encodeInst(opFalse, 0))
			}
		default:
			idx := bc.addConst(fc, datum)
			bc.emit(fc, encodeInst(opConst, idx))
		}
		if tail {
			bc.emit(fc, encodeInst(opReturn, 0))
		}
		return nil

	case "syntax":
		idx := bc.addConst(fc, &vmSyntaxConst{datum: args[0], origin: p.origin})
		bc.emit(fc, encodeInst(opQuoteSyntax, idx))
		if tail {
			bc.emit(fc, encodeInst(opReturn, 0))
		}
		return nil

	case "if":
		if err := bc.compileExpr(fc, args[0], false, blk); err != nil {
			return err
		}
		jumpFalse := bc.emit(fc, encodeSignedInst(opJumpIfFalse, 0))
		if err := bc.compileExpr(fc, args[1], tail, blk); err != nil {
			return err
		}
		if tail {
			// Then-branch ended with opReturn or opTailCall; no jump over else needed.
			bc.patchJump(fc, jumpFalse)
			return bc.compileExpr(fc, args[2], true, blk)
		}
		jumpEnd := bc.emit(fc, encodeSignedInst(opJump, 0))
		bc.patchJump(fc, jumpFalse)
		if err := bc.compileExpr(fc, args[2], false, blk); err != nil {
			return err
		}
		bc.patchJump(fc, jumpEnd)
		return nil

	case "begin":
		// Allocate fresh cells for any pre-scanned internal defines at start of begin block.
		if preDefs := fc.beginDefs[p]; len(preDefs) > 0 {
			for _, v := range preDefs {
				if v != nil && !fc.allocated[v.slot] {
					fc.allocated[v.slot] = true
					bc.emit(fc, encodeInst(opAllocCell, v.slot))
				}
			}
		}
		for i, sub := range args {
			last := i == len(args)-1
			if err := bc.compileExpr(fc, sub, tail && last, blk); err != nil {
				return err
			}
			if !last {
				bc.emit(fc, encodeInst(opPop, 0))
			}
		}
		return nil

	case "define":
		return bc.compileDefine(fc, blk, p, args[0], args[1], tail)

	case "set!":
		return bc.compileSet(fc, blk, args[0], args[1], tail)

	case "lambda":
		return bc.compileLambda(fc, blk, p, args[1:], tail)

	case "letrec":
		return bc.compileLetrec(fc, blk, p, args[0], args[1:], tail)

	default:
		return bc.compileCall(fc, blk, xs, tail)
	}
}

func (bc *bytecodeCompiler) compileDefine(fc *funcCompiler, blk *lexicalBlock, p *Pair, target, rhs Expr, tail bool) error {
	if blk.isTop {
		// Top-level define
		if err := bc.compileExpr(fc, rhs, false, blk); err != nil {
			return err
		}
		bc.maskTopTarget(blk, target)
		switch t := target.(type) {
		case Symbol:
			gIdx := bc.addGlobal(t, fastNone)
			bc.emit(fc, encodeInst(opDefineGlobal, gIdx))
		case *pattern:
			bc.emit(fc, encodeInst(opSpreadCheck, len(t.names)))
			for i := len(t.names) - 1; i >= 0; i-- {
				if named(t.names[i], "_") {
					bc.emit(fc, encodeInst(opPop, 0))
				} else {
					gIdx := bc.addGlobal(t.names[i].(Symbol), fastNone)
					bc.emit(fc, encodeInst(opDefineGlobal, gIdx))
				}
			}
		}
		okIdx := bc.addConst(fc, Symbol{content: "ok"})
		bc.emit(fc, encodeInst(opConst, okIdx))
		if tail {
			bc.emit(fc, encodeInst(opReturn, 0))
		}
		return nil
	}

	// Internal define inside a lambda/letrec
	vars := fc.defineVars[p]
	for _, v := range vars {
		if v != nil && v.boxed && !fc.allocated[v.slot] {
			fc.allocated[v.slot] = true
			bc.emit(fc, encodeInst(opAllocCell, v.slot))
		}
	}
	if err := bc.compileExpr(fc, rhs, false, blk); err != nil {
		return err
	}
	for _, v := range vars {
		if v != nil {
			blk.declare(v)
		}
	}
	switch t := target.(type) {
	case Symbol:
		v := vars[0]
		if v.boxed {
			bc.emit(fc, encodeInst(opSetLocalCell, v.slot))
		} else {
			bc.emit(fc, encodeInst(opSetLocal, v.slot))
		}
	case *pattern:
		bc.emit(fc, encodeInst(opSpreadCheck, len(t.names)))
		for i := len(t.names) - 1; i >= 0; i-- {
			v := vars[i]
			if v == nil {
				bc.emit(fc, encodeInst(opPop, 0))
			} else if v.boxed {
				bc.emit(fc, encodeInst(opSetLocalCell, v.slot))
			} else {
				bc.emit(fc, encodeInst(opSetLocal, v.slot))
			}
		}
	}
	okIdx := bc.addConst(fc, Symbol{content: "ok"})
	bc.emit(fc, encodeInst(opConst, okIdx))
	if tail {
		bc.emit(fc, encodeInst(opReturn, 0))
	}
	return nil
}

func (bc *bytecodeCompiler) compileSet(fc *funcCompiler, blk *lexicalBlock, target, rhs Expr, tail bool) error {
	// Pre-check global targets before evaluating RHS (matching R5RS / pattern.go semantics).
	switch t := target.(type) {
	case Symbol:
		if blk.resolve(t, fc) == nil {
			gIdx := bc.addGlobal(t, fastNone)
			bc.emit(fc, encodeInst(opCheckGlobalBound, gIdx))
		}
	case *pattern:
		for _, n := range t.names {
			if named(n, "_") {
				continue
			}
			sym := n.(Symbol)
			if blk.resolve(sym, fc) == nil {
				gIdx := bc.addGlobal(sym, fastNone)
				bc.emit(fc, encodeInst(opCheckGlobalBound, gIdx))
			}
		}
	}

	if err := bc.compileExpr(fc, rhs, false, blk); err != nil {
		return err
	}

	emitStoreSym := func(sym Symbol) {
		if v := blk.resolve(sym, fc); v != nil {
			if v.fn == fc {
				if v.boxed {
					bc.emit(fc, encodeInst(opSetLocalCell, v.slot))
				} else {
					bc.emit(fc, encodeInst(opSetLocal, v.slot))
				}
			} else {
				uvIdx := bc.resolveUpvalue(fc, v)
				bc.emit(fc, encodeInst(opSetUpvalue, uvIdx))
			}
		} else {
			gIdx := bc.addGlobal(sym, fastNone)
			bc.emit(fc, encodeInst(opSetGlobal, gIdx))
		}
	}

	switch t := target.(type) {
	case Symbol:
		emitStoreSym(t)
	case *pattern:
		bc.emit(fc, encodeInst(opSpreadCheck, len(t.names)))
		for i := len(t.names) - 1; i >= 0; i-- {
			if named(t.names[i], "_") {
				bc.emit(fc, encodeInst(opPop, 0))
			} else {
				emitStoreSym(t.names[i].(Symbol))
			}
		}
	}

	okIdx := bc.addConst(fc, Symbol{content: "ok"})
	bc.emit(fc, encodeInst(opConst, okIdx))
	if tail {
		bc.emit(fc, encodeInst(opReturn, 0))
	}
	return nil
}

func (bc *bytecodeCompiler) compileLambda(fc *funcCompiler, blk *lexicalBlock, p *Pair, body []Expr, tail bool) error {
	meta := fc.lambdaInfo[p]
	child := meta.child
	child.block.parent = blk
	// Reset declared internal defines from Pass 1 while keeping parameters and forward declarations,
	// so Pass 2 sees internal defines sequentially as they appear in the body.
	child.block.vars = make(map[string]*localVar)
	child.block.baseVars = make(map[string]*localVar)
	for i, v := range meta.paramVars {
		if v != nil {
			child.block.declare(v)
		}
		for _, pv := range meta.patVars[i] {
			if pv != nil {
				child.block.declare(pv)
			}
		}
	}

	// Emit prologue: box any captured/mutated direct parameters, and destructure pattern parameters.
	for i, v := range meta.paramVars {
		if v != nil && v.boxed {
			bc.emit(child, encodeInst(opBoxLocal, v.slot))
		}
		if patVars := meta.patVars[i]; patVars != nil {
			// Allocate cells for any boxed pattern variables first.
			for _, pv := range patVars {
				if pv != nil && pv.boxed {
					bc.emit(child, encodeInst(opAllocCell, pv.slot))
				}
			}
			bc.emit(child, encodeInst(opGetLocal, meta.paramSlots[i]))
			bc.emit(child, encodeInst(opSpreadCheck, len(patVars)))
			for j := len(patVars) - 1; j >= 0; j-- {
				pv := patVars[j]
				if pv == nil {
					bc.emit(child, encodeInst(opPop, 0))
				} else if pv.boxed {
					bc.emit(child, encodeInst(opSetLocalCell, pv.slot))
				} else {
					bc.emit(child, encodeInst(opSetLocal, pv.slot))
				}
			}
		}
	}

	// Compile body sequence in tail position.
	if child.selfRecVar != nil {
		child.selfLoopEntry = len(child.proto.code)
	}
	for i, b := range body {
		last := i == len(body)-1
		if err := bc.compileExpr(child, b, last, child.block); err != nil {
			return err
		}
		if !last {
			bc.emit(child, encodeInst(opPop, 0))
		}
	}

	protoIdx := len(fc.proto.protos)
	fc.proto.protos = append(fc.proto.protos, child.proto)
	bc.emit(fc, encodeInst(opClosure, protoIdx))
	if tail {
		bc.emit(fc, encodeInst(opReturn, 0))
	}
	return nil
}

func (bc *bytecodeCompiler) compileLetrec(fc *funcCompiler, blk *lexicalBlock, p *Pair, bindingsExpr Expr, body []Expr, tail bool) error {
	meta := fc.letrecInfo[p]
	vars := meta.vars
	bindings, _ := unpack(bindingsExpr)

	childBlk := &lexicalBlock{
		parent:   blk,
		fn:       fc,
		vars:     make(map[string]*localVar, len(vars)),
		baseVars: make(map[string]*localVar),
		fwdVars:  meta.block.fwdVars,
		fwdBase:  meta.block.fwdBase,
	}
	for _, v := range vars {
		childBlk.declare(v)
		// Allocate a fresh uninitialized cell for every letrec slot on entry.
		bc.emit(fc, encodeInst(opAllocCell, v.slot))
	}
	// Evaluate all RHS expressions in order while all slots remain uninitialized (R5RS semantics).
	for idx, b := range bindings {
		_, rhs, _ := parseBinding(b)
		// Enable direct self-tail loop lowering for immutable single-binding letrec lambdas (e.g. named let loop).
		if len(vars) == 1 && !vars[0].mutated {
			if rhsPair, ok := rhs.(*Pair); ok {
				if lmeta := fc.lambdaInfo[rhsPair]; lmeta != nil && !lmeta.hasRest && lmeta.child != nil {
					child := lmeta.child
					eligible := len(child.beginDefs) == 0 && len(child.letrecInfo) == 0
					for _, pv := range lmeta.paramVars {
						if pv == nil || pv.boxed {
							eligible = false
							break
						}
					}
					if eligible {
						child.selfRecVar = vars[idx]
					}
				}
			}
		}
		if err := bc.compileExpr(fc, rhs, false, childBlk); err != nil {
			return err
		}
	}
	// Assign results in reverse stack order.
	for i := len(vars) - 1; i >= 0; i-- {
		bc.emit(fc, encodeInst(opSetLocalCell, vars[i].slot))
	}
	// Compile body sequence with tail propagated.
	for i, b := range body {
		last := i == len(body)-1
		if err := bc.compileExpr(fc, b, tail && last, childBlk); err != nil {
			return err
		}
		if !last {
			bc.emit(fc, encodeInst(opPop, 0))
		}
	}
	return nil
}

func (bc *bytecodeCompiler) compileCall(fc *funcCompiler, blk *lexicalBlock, xs []Expr, tail bool) error {
	argc := len(xs) - 1
	// Self-tail loop lowering: update local parameter slots in place and jump back to loop entry.
	if tail && fc.selfRecVar != nil && fc.selfLoopEntry >= 0 && argc == fc.proto.arity {
		if headSym, ok := xs[0].(Symbol); ok && blk.resolve(headSym, fc) == fc.selfRecVar {
			for _, arg := range xs[1:] {
				if err := bc.compileExpr(fc, arg, false, blk); err != nil {
					return err
				}
			}
			for i := argc - 1; i >= 0; i-- {
				bc.emit(fc, encodeInst(opSetLocal, i))
			}
			jmpPC := len(fc.proto.code)
			bc.emit(fc, encodeSignedInst(opJump, fc.selfLoopEntry-(jmpPC+1)))
			return nil
		}
	}

	// Fast-path specialized unary/binary global primitives when not lexically shadowed.
	if headSym, ok := xs[0].(Symbol); ok && (argc == 1 || argc == 2) && blk.resolve(headSym, fc) == nil && !blk.isShadowedTop(headSym) {
		if fk := fastOpForSymbol(headSym.content, argc); fk != fastNone {
			gIdx := bc.addGlobal(headSym, fk)
			if gIdx <= 0xFFFF {
				for _, arg := range xs[1:] {
					if err := bc.compileExpr(fc, arg, false, blk); err != nil {
						return err
					}
				}
				a := uint8(fk)
				if tail {
					a |= fastTailBit
				}
				if argc == 1 {
					bc.emit(fc, encodeABInst(opFastUnary, a, uint16(gIdx)))
				} else {
					bc.emit(fc, encodeABInst(opFastBinary, a, uint16(gIdx)))
				}
				if tail {
					bc.emit(fc, encodeInst(opReturn, 0))
				}
				return nil
			}
		}
	}

	// General call: push callee, then args left-to-right.
	if err := bc.compileExpr(fc, xs[0], false, blk); err != nil {
		return err
	}
	for _, arg := range xs[1:] {
		if err := bc.compileExpr(fc, arg, false, blk); err != nil {
			return err
		}
	}
	if tail {
		bc.emit(fc, encodeInst(opTailCall, argc))
	} else {
		bc.emit(fc, encodeInst(opCall, argc))
	}
	return nil
}

// Disassemble returns a human-readable listing of a compiled VMChunk for debugging.
func (c *VMChunk) Disassemble() string {
	var sb strings.Builder
	c.main.disassembleInto(&sb, 0)
	return sb.String()
}

func (p *VMProto) disassembleInto(sb *strings.Builder, indent int) {
	pad := strings.Repeat("  ", indent)
	fmt.Fprintf(sb, "%s== %s (arity=%d rest=%v locals=%d upvals=%d) ==\n", pad, p.name, p.arity, p.hasRest, p.numLocals, len(p.upvalues))
	for i, ins := range p.code {
		op := vmOp(ins & 0xFF)
		arg := int(ins >> 8)
		sarg := int(int32(ins) >> 8)
		fmt.Fprintf(sb, "%s  %04d  op=%d arg=%d sarg=%d\n", pad, i, op, arg, sarg)
	}
	for _, sub := range p.protos {
		sub.disassembleInto(sb, indent+1)
	}
}
