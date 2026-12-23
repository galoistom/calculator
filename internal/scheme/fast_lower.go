package scheme

import (
	"fmt"
	"maps"
)

const fastLowerMaxDepth = 500

// fastLowerToCore directly lowers pure surface Scheme forms (define shorthand,
// lambda, if, set!, begin, let, named let, let*, letrec, cond, and, or, quote)
// to Core Scheme in Go without bootstrapping stdlib/compiler.scm.
// It returns (nil, false) whenever any macro, syntax object, derived form
// (quasiquote, delay, let-values, define-values, syntax-case, ...), or invalid
// syntax is encountered so ExpandCore handles it identically.
func fastLowerToCore(expr Expr, env *Environment) (Expr, bool) {
	fl := &fastLowerer{
		env:       env,
		topMasked: make(map[string]bool),
	}
	return fl.lower(expr, nil, true)
}

type fastLowerer struct {
	env       *Environment
	topMasked map[string]bool
	depth     int
}

func (fl *fastLowerer) freshTmp() Symbol {
	return Symbol{content: fmt.Sprintf("#:fast%d", nextSymbol.Add(1))}
}

func cloneShadow(shadow map[string]bool) map[string]bool {
	if len(shadow) == 0 {
		return make(map[string]bool)
	}
	return maps.Clone(shadow)
}

func (fl *fastLowerer) isShadowed(name string, shadow map[string]bool) bool {
	return shadow[name] || fl.topMasked[name]
}

// classifyHead returns (keywordName, isKeywordForm, ok).
// ok == false means fast lowering must abort and delegate to ExpandCore.
func (fl *fastLowerer) classifyHead(head Expr, shadow map[string]bool) (string, bool, bool) {
	sym, ok := head.(Symbol)
	if !ok {
		return "", false, true
	}
	if sym.mark != nil {
		return "", false, false
	}
	if fl.isShadowed(sym.content, shadow) {
		return "", false, true
	}
	if fl.env != nil {
		if op, err := fl.env.lookupSymbol(sym); err == nil {
			if _, isMacro := op.(Macro); isMacro {
				return "", false, false
			}
			return "", false, true
		}
	}
	if isKeyword(sym) {
		return sym.content, true, true
	}
	return "", false, true
}

func collectTargetNames(target Expr, out map[string]bool) bool {
	switch t := target.(type) {
	case Symbol:
		if t.mark != nil {
			return false
		}
		out[t.content] = true
		return true
	case *pattern:
		for _, n := range t.names {
			s, ok := n.(Symbol)
			if !ok || s.mark != nil {
				return false
			}
			if s.content != "_" {
				out[s.content] = true
			}
		}
		return true
	default:
		return false
	}
}

func validateDistinctTarget(target Expr, seen map[string]bool) bool {
	switch t := target.(type) {
	case Symbol:
		if t.mark != nil || seen[t.content] {
			return false
		}
		seen[t.content] = true
		return true
	case *pattern:
		if err := t.validate(make(map[string]bool)); err != nil {
			return false
		}
		for _, n := range t.names {
			s, ok := n.(Symbol)
			if !ok || s.mark != nil {
				return false
			}
			if s.content != "_" {
				if seen[s.content] {
					return false
				}
				seen[s.content] = true
			}
		}
		return true
	default:
		return false
	}
}

func validateDistinctFormals(formals Expr) (map[string]bool, bool) {
	params, err := parameters(formals)
	if err != nil {
		return nil, false
	}
	seen := make(map[string]bool, len(params))
	for i := 0; i < len(params); i++ {
		if s, ok := params[i].(Symbol); ok && s.content == "&rest" {
			continue
		}
		if !validateDistinctTarget(params[i], seen) {
			return nil, false
		}
	}
	return seen, true
}

func containsMarkedOrSyntax(v Expr, depth int) bool {
	if depth >= fastLowerMaxDepth {
		return true
	}
	switch x := v.(type) {
	case *syntaxObject, *guardedRewrite:
		return true
	case Symbol:
		return x.mark != nil
	case *Pair:
		return containsMarkedOrSyntax(x.car, depth+1) || containsMarkedOrSyntax(x.cdr, depth+1)
	case *Vector:
		for _, el := range x.elements {
			if containsMarkedOrSyntax(el, depth+1) {
				return true
			}
		}
	}
	return false
}

func makePairOrigin(car, cdr Expr, o *Origin) *Pair {
	return &Pair{car: car, cdr: cdr, origin: o}
}

func makeListOrigin(o *Origin, items ...Expr) Expr {
	res := Expr(Nil{})
	for i := len(items) - 1; i >= 0; i-- {
		res = makePairOrigin(items[i], res, o)
	}
	return res
}

func (fl *fastLowerer) lower(expr Expr, shadow map[string]bool, isTop bool) (Expr, bool) {
	if fl.depth >= fastLowerMaxDepth {
		return nil, false
	}
	fl.depth++
	defer func() { fl.depth-- }()

	switch x := expr.(type) {
	case Symbol:
		if x.mark != nil {
			return nil, false
		}
		return x, true
	case *syntaxObject, *guardedRewrite, Nil, *pattern, nil:
		return nil, false
	case *Vector:
		if containsMarkedOrSyntax(x, fl.depth) {
			return nil, false
		}
		return x, true
	case *Pair:
		return fl.lowerPair(x, shadow, isTop)
	default:
		return x, true
	}
}

func (fl *fastLowerer) lowerPair(p *Pair, shadow map[string]bool, isTop bool) (Expr, bool) {
	xs, err := unpack(p)
	if err != nil || len(xs) == 0 {
		return nil, false
	}
	o := p.origin
	kw, isKW, ok := fl.classifyHead(xs[0], shadow)
	if !ok {
		return nil, false
	}
	if !isKW {
		out := make([]Expr, len(xs))
		for i, item := range xs {
			v, ok := fl.lower(item, shadow, false)
			if !ok {
				return nil, false
			}
			out[i] = v
		}
		return makeListOrigin(o, out...), true
	}

	args := xs[1:]
	switch kw {
	case "quote":
		if len(args) != 1 || containsMarkedOrSyntax(args[0], fl.depth) {
			return nil, false
		}
		return p, true

	case "if":
		if len(args) != 3 {
			return nil, false
		}
		out := make([]Expr, 4)
		out[0] = Symbol{content: "if"}
		for i, a := range args {
			v, ok := fl.lower(a, shadow, false)
			if !ok {
				return nil, false
			}
			out[i+1] = v
		}
		return makeListOrigin(o, out...), true

	case "begin":
		if len(args) == 0 {
			return nil, false
		}
		return fl.lowerBlock(args, shadow, isTop, o, true)

	case "set!":
		if len(args) != 2 {
			return nil, false
		}
		seen := make(map[string]bool)
		if !validateDistinctTarget(args[0], seen) {
			return nil, false
		}
		rhs, ok := fl.lower(args[1], shadow, false)
		if !ok {
			return nil, false
		}
		return makeListOrigin(o, Symbol{content: "set!"}, args[0], rhs), true

	case "define":
		return fl.lowerDefine(args, shadow, isTop, o)

	case "lambda":
		if len(args) < 2 {
			return nil, false
		}
		bound, ok := validateDistinctFormals(args[0])
		if !ok {
			return nil, false
		}
		inner := cloneShadow(shadow)
		for k := range bound {
			inner[k] = true
		}
		bodyExpr, ok := fl.lowerBody(args[1:], inner, o)
		if !ok {
			return nil, false
		}
		return makeListOrigin(o, Symbol{content: "lambda"}, args[0], bodyExpr), true

	case "let":
		return fl.lowerLet(args, shadow, o)

	case "let*":
		return fl.lowerLetStar(args, shadow, o)

	case "letrec":
		return fl.lowerLetrec(args, shadow, o)

	case "and":
		return fl.lowerAnd(args, shadow, o)

	case "or":
		return fl.lowerOr(args, shadow, o)

	case "cond":
		return fl.lowerCond(args, shadow, o)

	default:
		// quasiquote, unquote, unquote-splicing, delay, syntax, define-syntax,
		// let-syntax, letrec-syntax, syntax-rules, syntax-case, with-syntax,
		// defmacro, begin-for-syntax, define-for-syntax, define-values, let-values
		return nil, false
	}
}

func (fl *fastLowerer) lowerDefine(args []Expr, shadow map[string]bool, isTop bool, o *Origin) (Expr, bool) {
	if len(args) < 2 {
		return nil, false
	}
	if pairTarget, isShorthand := args[0].(*Pair); isShorthand {
		if pairTarget.car == nil {
			return nil, false
		}
		nameSym, ok := pairTarget.car.(Symbol)
		if !ok || nameSym.mark != nil {
			return nil, false
		}
		formals := pairTarget.cdr
		bound, ok := validateDistinctFormals(formals)
		if !ok {
			return nil, false
		}
		inner := cloneShadow(shadow)
		if !isTop {
			inner[nameSym.content] = true
		}
		for k := range bound {
			inner[k] = true
		}
		bodyExpr, ok := fl.lowerBody(args[1:], inner, o)
		if !ok {
			return nil, false
		}
		lam := makeListOrigin(o, Symbol{content: "lambda"}, formals, bodyExpr)
		return makeListOrigin(o, Symbol{content: "define"}, nameSym, lam), true
	}

	if len(args) != 2 {
		return nil, false
	}
	seen := make(map[string]bool)
	if !validateDistinctTarget(args[0], seen) {
		return nil, false
	}
	rhs, ok := fl.lower(args[1], shadow, false)
	if !ok {
		return nil, false
	}
	return makeListOrigin(o, Symbol{content: "define"}, args[0], rhs), true
}

func (fl *fastLowerer) lowerBody(forms []Expr, shadow map[string]bool, o *Origin) (Expr, bool) {
	if len(forms) == 0 {
		return nil, false
	}
	if len(forms) == 1 {
		return fl.lower(forms[0], shadow, false)
	}
	return fl.lowerBlock(forms, shadow, false, o, false)
}

func (fl *fastLowerer) lowerBlock(forms []Expr, shadow map[string]bool, isTop bool, o *Origin, keepSingleBegin bool) (Expr, bool) {
	innerShadow := shadow
	if !isTop {
		// Pre-scan internal defines in the same body block so mutually recursive
		// internal defines mask keywords consistently across sibling lambdas.
		for _, f := range forms {
			fp, ok := f.(*Pair)
			if !ok {
				continue
			}
			fxs, err := unpack(fp)
			if err != nil || len(fxs) < 3 {
				continue
			}
			fkw, fisKW, fok := fl.classifyHead(fxs[0], shadow)
			if !fok {
				return nil, false
			}
			if fisKW && fkw == "define" {
				if innerShadow == nil || len(innerShadow) == len(shadow) {
					innerShadow = cloneShadow(shadow)
				}
				if fpTarget, ok := fxs[1].(*Pair); ok {
					if s, ok := fpTarget.car.(Symbol); ok && s.mark == nil {
						innerShadow[s.content] = true
					} else {
						return nil, false
					}
				} else if !collectTargetNames(fxs[1], innerShadow) {
					return nil, false
				}
			}
		}
	}

	out := make([]Expr, 0, len(forms)+1)
	out = append(out, Symbol{content: "begin"})
	for _, f := range forms {
		v, ok := fl.lower(f, innerShadow, isTop)
		if !ok {
			return nil, false
		}
		if isTop {
			if vp, ok := v.(*Pair); ok && named(vp.car, "define") {
				if tail, ok := vp.cdr.(*Pair); ok {
					_ = collectTargetNames(tail.car, fl.topMasked)
				}
			}
		}
		out = append(out, v)
	}
	if !keepSingleBegin && len(out) == 2 {
		return out[1], true
	}
	return makeListOrigin(o, out...), true
}

func (fl *fastLowerer) lowerLet(args []Expr, shadow map[string]bool, o *Origin) (Expr, bool) {
	if len(args) < 2 {
		return nil, false
	}
	var loopName Symbol
	hasLoop := false
	if s, ok := args[0].(Symbol); ok {
		if s.mark != nil {
			return nil, false
		}
		loopName = s
		hasLoop = true
		args = args[1:]
		if len(args) < 2 {
			return nil, false
		}
	}

	bindings, err := unpack(args[0])
	if err != nil {
		return nil, false
	}
	targets := make([]Expr, len(bindings))
	inits := make([]Expr, len(bindings))
	bound := make(map[string]bool, len(bindings))
	for i, b := range bindings {
		target, initExpr, err := bindingTarget(b)
		if err != nil || !validateDistinctTarget(target, bound) {
			return nil, false
		}
		loweredInit, ok := fl.lower(initExpr, shadow, false)
		if !ok {
			return nil, false
		}
		targets[i] = target
		inits[i] = loweredInit
	}

	inner := cloneShadow(shadow)
	if hasLoop {
		inner[loopName.content] = true
	}
	for k := range bound {
		inner[k] = true
	}
	bodyExpr, ok := fl.lowerBody(args[1:], inner, o)
	if !ok {
		return nil, false
	}

	formals := makeListOrigin(o, targets...)
	lam := makeListOrigin(o, Symbol{content: "lambda"}, formals, bodyExpr)
	if hasLoop {
		recBinding := makeListOrigin(o, makeListOrigin(o, loopName, lam))
		fnExpr := makeListOrigin(o, Symbol{content: "letrec"}, recBinding, loopName)
		return makePairOrigin(fnExpr, makeListOrigin(o, inits...), o), true
	}
	return makePairOrigin(lam, makeListOrigin(o, inits...), o), true
}

func (fl *fastLowerer) lowerLetStar(args []Expr, shadow map[string]bool, o *Origin) (Expr, bool) {
	if len(args) < 2 {
		return nil, false
	}
	bindings, err := unpack(args[0])
	if err != nil {
		return nil, false
	}
	return fl.lowerLetStarStep(bindings, args[1:], shadow, o)
}

func (fl *fastLowerer) lowerLetStarStep(bindings, body []Expr, shadow map[string]bool, o *Origin) (Expr, bool) {
	if len(bindings) == 0 {
		bodyExpr, ok := fl.lowerBody(body, shadow, o)
		if !ok {
			return nil, false
		}
		lam := makeListOrigin(o, Symbol{content: "lambda"}, Nil{}, bodyExpr)
		return makeListOrigin(o, lam), true
	}
	target, initExpr, err := bindingTarget(bindings[0])
	if err != nil {
		return nil, false
	}
	bound := make(map[string]bool)
	if !validateDistinctTarget(target, bound) {
		return nil, false
	}
	loweredInit, ok := fl.lower(initExpr, shadow, false)
	if !ok {
		return nil, false
	}
	inner := cloneShadow(shadow)
	for k := range bound {
		inner[k] = true
	}
	restExpr, ok := fl.lowerLetStarStep(bindings[1:], body, inner, o)
	if !ok {
		return nil, false
	}
	lam := makeListOrigin(o, Symbol{content: "lambda"}, makeListOrigin(o, target), restExpr)
	return makeListOrigin(o, lam, loweredInit), true
}

func (fl *fastLowerer) lowerLetrec(args []Expr, shadow map[string]bool, o *Origin) (Expr, bool) {
	if len(args) < 2 {
		return nil, false
	}
	bindings, err := unpack(args[0])
	if err != nil {
		return nil, false
	}
	names := make([]Symbol, len(bindings))
	rhsRaw := make([]Expr, len(bindings))
	seen := make(map[string]bool, len(bindings))
	for i, b := range bindings {
		sym, rhs, err := parseBinding(b)
		if err != nil || sym.mark != nil || seen[sym.content] {
			return nil, false
		}
		seen[sym.content] = true
		names[i] = sym
		rhsRaw[i] = rhs
	}

	inner := cloneShadow(shadow)
	for k := range seen {
		inner[k] = true
	}
	loweredBindings := make([]Expr, len(bindings))
	for i, rhs := range rhsRaw {
		v, ok := fl.lower(rhs, inner, false)
		if !ok {
			return nil, false
		}
		loweredBindings[i] = makeListOrigin(o, names[i], v)
	}
	bodyExpr, ok := fl.lowerBody(args[1:], inner, o)
	if !ok {
		return nil, false
	}
	return makeListOrigin(o, Symbol{content: "letrec"}, makeListOrigin(o, loweredBindings...), bodyExpr), true
}

func (fl *fastLowerer) lowerAnd(args []Expr, shadow map[string]bool, o *Origin) (Expr, bool) {
	if len(args) == 0 {
		return Boolean(true), true
	}
	if len(args) == 1 {
		return fl.lower(args[0], shadow, false)
	}
	first, ok := fl.lower(args[0], shadow, false)
	if !ok {
		return nil, false
	}
	rest, ok := fl.lowerAnd(args[1:], shadow, o)
	if !ok {
		return nil, false
	}
	tmp := fl.freshTmp()
	// Wrap rest in a thunk-like immediate lambda to keep any internal defines isolated,
	// matching cond-test semantics without capturing user names.
	lam := makeListOrigin(o, Symbol{content: "lambda"}, makeListOrigin(o, tmp),
		makeListOrigin(o, Symbol{content: "if"}, tmp, rest, tmp))
	return makeListOrigin(o, lam, first), true
}

func (fl *fastLowerer) lowerOr(args []Expr, shadow map[string]bool, o *Origin) (Expr, bool) {
	if len(args) == 0 {
		return Boolean(false), true
	}
	if len(args) == 1 {
		return fl.lower(args[0], shadow, false)
	}
	first, ok := fl.lower(args[0], shadow, false)
	if !ok {
		return nil, false
	}
	rest, ok := fl.lowerOr(args[1:], shadow, o)
	if !ok {
		return nil, false
	}
	tmp := fl.freshTmp()
	lam := makeListOrigin(o, Symbol{content: "lambda"}, makeListOrigin(o, tmp),
		makeListOrigin(o, Symbol{content: "if"}, tmp, tmp, rest))
	return makeListOrigin(o, lam, first), true
}

func (fl *fastLowerer) lowerCond(clauses []Expr, shadow map[string]bool, o *Origin) (Expr, bool) {
	if len(clauses) == 0 {
		return Boolean(false), true
	}
	clausePair, ok := clauses[0].(*Pair)
	if !ok {
		return nil, false
	}
	items, err := unpack(clausePair)
	if err != nil || len(items) == 0 {
		return nil, false
	}
	co := o
	if clausePair.origin != nil {
		co = clausePair.origin
	}

	if headSym, ok := items[0].(Symbol); ok && headSym.content == "else" {
		if headSym.mark != nil || len(clauses) != 1 || len(items) < 2 {
			return nil, false
		}
		return fl.lowerBody(items[1:], shadow, co)
	}

	testExpr, ok := fl.lower(items[0], shadow, false)
	if !ok {
		return nil, false
	}
	restExpr, ok := fl.lowerCond(clauses[1:], shadow, o)
	if !ok {
		return nil, false
	}

	if len(items) == 1 {
		tmp := fl.freshTmp()
		fallback := makeListOrigin(co, makeListOrigin(co, Symbol{content: "lambda"}, Nil{}, restExpr))
		lam := makeListOrigin(co, Symbol{content: "lambda"}, makeListOrigin(co, tmp),
			makeListOrigin(co, Symbol{content: "if"}, tmp, tmp, fallback))
		return makeListOrigin(co, lam, testExpr), true
	}

	if arrowSym, ok := items[1].(Symbol); ok && arrowSym.content == "=>" {
		if arrowSym.mark != nil || len(items) != 3 {
			return nil, false
		}
		recvExpr, ok := fl.lower(items[2], shadow, false)
		if !ok {
			return nil, false
		}
		tmp := fl.freshTmp()
		fallback := makeListOrigin(co, makeListOrigin(co, Symbol{content: "lambda"}, Nil{}, restExpr))
		recvCall := makeListOrigin(co, makeListOrigin(co, Symbol{content: "lambda"}, Nil{}, recvExpr))
		lam := makeListOrigin(co, Symbol{content: "lambda"}, makeListOrigin(co, tmp),
			makeListOrigin(co, Symbol{content: "if"}, tmp, makeListOrigin(co, recvCall, tmp), fallback))
		return makeListOrigin(co, lam, testExpr), true
	}

	thenExpr, ok := fl.lowerBody(items[1:], shadow, co)
	if !ok {
		return nil, false
	}
	return makeListOrigin(co, Symbol{content: "if"}, testExpr, thenExpr, restExpr), true
}
