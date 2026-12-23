package scheme

import (
	"fmt"
	"strings"
)

// inspectSource runs only in a disposable interpreter. Even expansion can
// execute user-defined transformers, so a child lexical scope is insufficient.
func inspectSource(env *Environment, op, source string) (string, map[string]string, error) {
	lexer := Lexer{input: source, file: "<editor>"}
	parser := Parser{tokens: lexer.GetToken()}
	forms, err := parser.ParseSequence()
	if err != nil {
		pos := parser.tokens[min(parser.position, len(parser.tokens)-1)].Span
		return "", nil, fmt.Errorf("<editor>:%d:%d: %w", pos.Line, pos.Column, err)
	}
	if env.parent.compiler == nil && op != "macroexpand-1" && op != "macroexpand-all" {
		return "", nil, fmt.Errorf("this analysis needs the standard library")
	}
	if len(forms) == 0 {
		return "", nil, nil
	}
	code := forms[0]
	if len(forms) > 1 {
		code = &Pair{car: Symbol{content: "begin"}, cdr: makeList(forms...)}
	}
	var result Expr
	var signatures map[string]string
	switch op {
	case "types":
		var session typeSession
		result, err = run(env.parent.compiler.typedStep(code, env, nil, &session, false))
		if err == nil {
			signatures = bindingTypes(env, &session)
		}
	case "core-expand", "core-optimize":
		call := makeList(Symbol{content: op}, makeList(Symbol{content: "quote"}, code))
		result, err = actualValue(call, env)
	case "macroexpand-1", "macroexpand-all":
		// Install only expansion-time declarations, never runtime definitions.
		out := make([]Expr, 0, len(forms))
		for _, form := range forms {
			if pair, ok := form.(*Pair); ok && (named(pair.car, "define-syntax") ||
				named(pair.car, "defmacro") || named(pair.car, "begin-for-syntax") || named(pair.car, "define-for-syntax")) {
				_, err = actualValue(form, env)
				result = form
			} else {
				result, err = run(inspectExpansion(op, form, env))
			}
			if err != nil {
				break
			}
			out = append(out, result)
		}
		if len(out) > 1 {
			result = &Pair{car: Symbol{content: "begin"}, cdr: makeList(out...)}
		}
	default:
		return "", nil, fmt.Errorf("unknown inspector operation")
	}
	if err != nil {
		return "", nil, err
	}
	text, err := render(result, writeMode)
	return text, signatures, err
}

// Use the checker's own printer to give quantified variables readable names.
// A nil session requests the first-class signatures of the standard library.
func bindingTypes(env *Environment, session *typeSession) map[string]string {
	out := map[string]string{}
	if env.parent.compiler == nil {
		return out
	}
	if env.parent.compiler.infer == nil {
		_, _ = env.parent.compiler.ensureTypes()
	}
	infer, ok := env.parent.compiler.infer.(Procedure)
	if !ok {
		return out
	}
	host := infer.env
	var entries Expr
	names := make(map[string]string)
	if session == nil {
		entries, _ = run(sourceStep("(append (force collection-types) primitive-types)", host))
	} else {
		entries = session.entries
		seen := map[string]bool{}
		for scope := session.scope; scope != nil && scope.compiler == nil; scope = scope.parent {
			for name, v := range scope.bindings {
				if id, ok := v.(typeBinding); ok && !seen[name] && !strings.ContainsRune(name, 0) {
					names[id.Number.Print()] = name
					seen[name] = true
				}
			}
		}
	}
	rows, _ := unpack(entries)
	for _, row := range rows {
		entry, ok := row.(*Pair)
		if !ok {
			continue
		}
		name := names[Print(entry.car)]
		if s, ok := entry.car.(Symbol); ok {
			name = s.content
		}
		if name == "" {
			continue
		}
		printer, err := actualValue(makeList(Symbol{content: "make-type-printer"}), host)
		if err != nil {
			continue
		}
		t, err := run(tailValues(printer, []Expr{entry.cdr}, host))
		if err == nil {
			out[name], _ = render(t, writeMode)
		}
	}
	return out
}

// Limit both depth and breadth. Never traverse the environment of a closure,
// invoke a printer on an arbitrary graph, or force a pending argument.
func preview(v Expr, depth int) string {
	if depth == 0 {
		return "…"
	}
	switch x := v.(type) {
	case *Thunk:
		if x.state == thunkEvaluated {
			return preview(x.value, depth-1)
		}
		return "#<thunk: " + lazyState(x) + ">"
	case *Promise:
		return "#<promise: " + lazyState(x.computation) + ">"
	case *Pair:
		var parts []string
		for len(parts) < 6 {
			p, ok := v.(*Pair)
			if !ok {
				break
			}
			parts = append(parts, preview(p.car, depth-1))
			v = p.cdr
		}
		if _, more := v.(*Pair); more {
			parts = append(parts, "…")
		} else if _, end := v.(Nil); !end {
			parts = append(parts, ".", preview(v, depth-1))
		}
		return "(" + strings.Join(parts, " ") + ")"
	case *Vector:
		return "#" + preview(makeList(x.elements[:min(len(x.elements), 7)]...), depth)
	case *Tuple:
		return "tuple" + preview(makeList(x.elements[:min(len(x.elements), 7)]...), depth)
	case *Hash:
		return fmt.Sprintf("#<hash: %d>", len(x.hash))
	case *dataValue:
		return "#<" + x.tag.name + ">"
	case *String:
		if len(x.chars) > 100 {
			return fmt.Sprintf("%q…", string(x.chars[:100]))
		}
		return fmt.Sprintf("%q", string(x.chars))
	case *pattern:
		return x.Print()
	case Boolean, Number, Character, Symbol, Nil:
		return (&valuePrinter{mode: writeMode}).atom(v)
	}
	return "#<opaque>"
}

func lazyState(t *Thunk) string {
	return [...]string{"pending", "evaluating", "forced", "failed"}[t.state]
}

func describeBinding(name string, value Expr) (string, string) {
	switch v := value.(type) {
	case *VMClosure:
		return "Procedure", v.Print()
	case Procedure:
		return "Procedure", preview(prepend([]Expr{Symbol{content: name}}, makeList(v.parameters...)), 3)
	case Macro:
		return "Macro", v.Print()
	case Action, contextualAction, *dataProc:
		return "Primitive", name
	case *Promise:
		return "Promise", lazyState(v.computation)
	case *Thunk:
		return "Thunk", preview(v, 3)
	}
	return "Value", preview(value, 3)
}

// Preserve the exact printed tokens in the collapsible view. Large or opaque
// results still have a text view, without allocating an unbounded DOM tree.
func inspectionTree(text string) any {
	if len(text) > 64000 {
		return nil
	}
	lexer := Lexer{input: text}
	tokens := lexer.GetToken()
	if len(tokens) > 1500 {
		return nil
	}
	stack := [][]any{nil}
	for _, token := range tokens {
		span := token.Span
		part := text[span.Offset : span.Offset+span.Length]
		last := len(stack) - 1
		switch token.Type {
		case INVALID:
			return nil
		case EOF:
			if last == 0 && len(stack[0]) == 1 {
				if tree, ok := stack[0][0].([]any); ok {
					return tree
				}
			}
		case LPAREN, VECTOR:
			if last >= 48 {
				return nil
			}
			stack = append(stack, []any{part})
		case RPAREN:
			if last == 0 {
				return nil
			}
			stack[last-1] = append(stack[last-1], stack[last])
			stack = stack[:last]
		default:
			stack[last] = append(stack[last], part)
		}
	}
	return nil
}
