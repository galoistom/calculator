package scheme

import "fmt"

// Annotations live beside the expansion. The evaluator only ever sees
// ordinary Core Scheme, including a one-expression begin for ann.
type annotation struct {
	datum  Expr
	origin *Origin
	tag    string
}
type typedSyntax struct {
	topScope    *Environment // final top-level expansion scope for this submission
	derived     map[*Pair]string
	annotations map[*Pair]annotation
	signatures  map[*Pair]annotation
	aliases     []Expr
	handlers    map[*Pair]*matchClause
	matches     map[*Pair]*matchPlan
}

func newTypedSyntax() *typedSyntax {
	return &typedSyntax{
		handlers: make(map[*Pair]*matchClause), matches: make(map[*Pair]*matchPlan),
		derived: make(map[*Pair]string), annotations: make(map[*Pair]annotation),
		signatures: make(map[*Pair]annotation),
	}
}

func typedKeyword(name string) Symbol {
	return Symbol{content: name, mark: &syntaxMark{definition: NewEnvironment(nil), prefix: "\x00typed:"}}
}

func (ctx *compileContext) prepare(p *Pair, args []Expr) (Expr, error) {
	id, ok := p.car.(Symbol)
	if !ok {
		return p, nil
	}
	if _, err := ctx.env.lookupSymbol(id); err == nil {
		return p, nil
	}
	switch id.content {
	case "define-type":
		if ctx.depth != 1 {
			return nil, fmt.Errorf("define-type requires a top-level block")
		}
		ctx.typed.aliases = append(ctx.typed.aliases, p)
		return makeList(typedKeyword("quote"), Symbol{content: "ok"}), nil
	case "inst":
		if len(args) < 2 {
			return nil, fmt.Errorf("inst expects an expression and type arguments")
		}
		ctx.annotation = annotation{datum: makeList(args[1:]...), origin: ctx.origin, tag: "inst"}
		return makeList(typedKeyword("begin"), args[0]), nil
	case "cast", "assert":
		if id.content == "assert" && len(args) == 1 {
			ctx.annotation = annotation{datum: Boolean(false), origin: ctx.origin, tag: "assert"}
			return makeList(typedKeyword("begin"), args[0]), nil
		}
		if len(args) != 2 || args[1] == Boolean(false) {
			return nil, fmt.Errorf("%s expects a value and a type or predicate", id.content)
		}
		ctx.annotation = annotation{datum: args[1], origin: ctx.origin, tag: id.content}
		return makeList(typedKeyword("begin"), args[0]), nil
	case "ann":
		if len(args) != 2 {
			return nil, fmt.Errorf("ann expects an expression and a type")
		}
		ctx.annotation = annotation{datum: args[1], origin: ctx.origin}
		// Protect the generated begin against local shadowing.
		return makeList(typedKeyword("begin"), args[0]), nil
	case "lambda":
		if len(args) < 2 {
			return p, nil
		}
		params, err := unpack(args[0])
		if err != nil {
			return p, nil
		}
		types := []Expr{Symbol{content: "->"}}
		hole := Symbol{content: "_"}
		annotated := false
		for i, param := range params {
			var typ Expr = hole
			if b, ok := param.(*pattern); ok && len(b.names) >= 2 && named(b.names[1], ":") {
				if len(b.names) != 3 {
					return nil, fmt.Errorf("expected [name : type]")
				}
				if _, ok := b.names[0].(Symbol); !ok {
					return nil, fmt.Errorf("expected parameter name")
				}
				params[i], typ = b.names[0], b.names[2]
				annotated = true
			}
			types = append(types, typ)
		}
		body := args[1:]
		var result Expr = hole
		if named(body[0], ":") {
			if len(body) < 3 {
				return nil, fmt.Errorf("missing return type or body")
			}
			result, body, annotated = body[1], body[2:], true
		}
		if !annotated {
			return p, nil
		}
		ctx.annotation = annotation{datum: makeList(append(types, result)...), origin: ctx.origin}
		return prepend([]Expr{id, makeList(params...)}, makeList(body...)), nil
	case "begin":
		return ctx.signBlock(p, args)
	case "define":
		ctx.annotation = ctx.typed.signatures[p]
		if len(args) > 1 && named(args[1], ":") {
			if len(args) < 4 {
				return nil, fmt.Errorf("missing type or definition body")
			}
			if head, ok := args[0].(*Pair); ok {
				// Keep the result annotation on the lambda before the
				// shorthand expansion combines its body into a begin.
				fn := prepend([]Expr{typedKeyword("lambda"), head.cdr}, makeList(args[1:]...))
				return makeList(id, head.car, fn), nil
			}
			if len(args) != 4 {
				return nil, fmt.Errorf("expected one binding value")
			}
			if ctx.annotation.datum != nil {
				return nil, fmt.Errorf("duplicate definition annotation")
			}
			ctx.annotation = annotation{datum: args[2], origin: ctx.origin}
			return makeList(id, args[0], args[3]), nil
		}
	case ":":
		return nil, fmt.Errorf("signature requires a matching definition in a block")
	}
	return p, nil
}

// Match signatures by hygienic identifier within one block. Removing them
// before lowering keeps consecutive recursive definitions in a single group.
func (ctx *compileContext) signBlock(p *Pair, forms []Expr) (Expr, error) {
	pending := map[string]annotation{}
	var out []Expr
	for _, form := range forms {
		q, ok := form.(*Pair)
		if ok && named(q.car, "define-type") && ctx.depth == 1 {
			if _, err := ctx.env.lookupSymbol(q.car.(Symbol)); err != nil {
				ctx.typed.aliases = append(ctx.typed.aliases, q)
				continue
			}
		}
		if ok && named(q.car, ":") {
			if _, err := ctx.env.lookupSymbol(q.car.(Symbol)); err != nil {
				row, err := unpack(q.cdr)
				if err != nil || len(row) != 2 {
					return nil, q.origin.wrap(fmt.Errorf("expected (: name type)"))
				}
				s, ok := row[0].(Symbol)
				if !ok {
					return nil, q.origin.wrap(fmt.Errorf("expected signature name"))
				}
				if _, exists := pending[s.key()]; exists {
					return nil, q.origin.wrap(fmt.Errorf("duplicate signature for %s", s.content))
				}
				pending[s.key()] = annotation{datum: row[1], origin: q.origin}
				continue
			}
		}
		if len(pending) > 0 && syntaxTag(ctx.env, form).content == "define" {
			if tail, ok := q.cdr.(*Pair); ok {
				name := tail.car
				if head, ok := name.(*Pair); ok {
					name = head.car
				}
				if s, ok := name.(Symbol); ok {
					if a, exists := pending[s.key()]; exists {
						ctx.typed.signatures[q] = a
						delete(pending, s.key())
					}
				}
			}
		}
		out = append(out, form)
	}
	for name, a := range pending {
		return nil, a.origin.wrap(fmt.Errorf("missing definition for signature %s", name))
	}
	if len(out) == 0 && len(forms) > 0 {
		return makeList(typedKeyword("quote"), Symbol{content: "ok"}), nil
	}
	if len(out) == len(forms) {
		return p, nil
	}
	return &Pair{car: p.car, cdr: makeList(out...), origin: p.origin}, nil
}
