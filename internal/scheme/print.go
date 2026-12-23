package scheme

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
)

type printMode uint8

const (
	replMode printMode = iota
	writeMode
	displayMode
)

type printTask struct {
	value   Expr
	prefix  string
	closing bool
}

type valuePrinter struct {
	mode    printMode
	buf     strings.Builder
	active  map[Expr]bool
	pending []printTask
	force   bool
	next    func(string) evalStep
}

func formatValue(value Expr) (string, error) { return render(value, replMode) }

func render(value Expr, mode printMode) (string, error) {
	var text string
	_, err := run(renderStep(value, mode, func(s string) evalStep { text = s; return returned(nil) }))
	return text, err
}

func renderStep(value Expr, mode printMode, next func(string) evalStep) evalStep {
	p := &valuePrinter{mode: mode, force: true, active: make(map[Expr]bool), next: next}
	return p.write(value)
}

// Diagnostics never demand a thunk, so this path completes synchronously.
func diagnosticValue(value Expr) string {
	p := valuePrinter{active: make(map[Expr]bool)}
	if p.write(value).err != nil {
		return "(cyclic value)"
	}
	return p.buf.String()
}

func (p *valuePrinter) clone() *valuePrinter {
	q := &valuePrinter{mode: p.mode, force: p.force, next: p.next, pending: slices.Clone(p.pending), active: maps.Clone(p.active)}
	q.buf.WriteString(p.buf.String())
	return q
}

func (p *valuePrinter) write(value Expr) evalStep {
	p.pending = append(p.pending, printTask{value: value})
	for len(p.pending) > 0 {
		i := len(p.pending) - 1
		task := p.pending[i]
		p.pending[i] = printTask{}
		p.pending = p.pending[:i]
		p.buf.WriteString(task.prefix)
		if task.closing {
			if task.value != nil {
				delete(p.active, task.value)
			}
			p.buf.WriteByte(')')
			continue
		}
		v := task.value
		switch v.(type) {
		case *Thunk:
			if p.force {
				return push(returned(v), frame{name: "print value", strict: true, resume: p.write, freeze: func() continuation {
					saved := p.clone()
					return func(v Expr) evalStep { return saved.clone().write(v) }
				}})
			}
			p.buf.WriteString(Print(v))
			continue
		case *dataValue, *Pair, *Tuple, *Vector, *Hash:
			if p.active[v] {
				return finish(nil, errors.New("cannot print cyclic value"))
			}
			p.active[v] = true
			p.pending = append(p.pending, printTask{closing: true, value: v})
		default:
			p.buf.WriteString(p.atom(v))
			continue
		}
		switch x := v.(type) {
		case *Pair:
			n, end, err := spine(x)
			if err != nil {
				return finish(nil, err)
			}
			p.buf.WriteByte('(')
			prefix := end == (Nil{}) && p.mode == replMode
			if prefix {
				p.buf.WriteString("listof")
			}
			if end != (Nil{}) {
				p.pending = append(p.pending, printTask{prefix: " . ", value: end})
			}
			p.elements(snapshot(x, n), prefix)
		case *dataValue:
			p.buf.WriteString("(" + x.tag.name)
			p.elements(x.fields, true)
		case *Tuple:
			p.buf.WriteString("(tuple")
			p.elements(x.elements, true)
		case *Vector:
			p.buf.WriteString("#(")
			p.elements(x.elements, false)
		case *Hash:
			p.buf.WriteString("(hash:")
			keys := slices.Sorted(maps.Keys(x.hash))
			for i := len(keys) - 1; i >= 0; i-- {
				k := keys[i]
				p.pending = append(p.pending, printTask{closing: true}, printTask{prefix: " (" + k + ": ", value: x.hash[k]})
			}
		}
	}
	if p.next != nil {
		return then("render", returned(nil), func(Expr) evalStep { return p.next(p.buf.String()) })
	}
	return returned(nil)
}

func (p *valuePrinter) elements(xs []Expr, leadingSpace bool) {
	for i := len(xs) - 1; i >= 0; i-- {
		task := printTask{value: xs[i]}
		if i > 0 || leadingSpace {
			task.prefix = " "
		}
		p.pending = append(p.pending, task)
	}
}

var escapeString = strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\r", "\\r", "\t", "\\t")
var escapeSymbol = strings.NewReplacer("\\", "\\\\", "|", "\\|", "\n", "\\n", "\r", "\\r", "\t", "\\t")

func (p *valuePrinter) atom(v Expr) string {
	if p.mode == replMode {
		return Print(v)
	}
	switch x := v.(type) {
	case Nil:
		return "()"
	case Symbol:
		if strings.HasPrefix(x.content, "\x00") {
			return x.Print()
		}
		if p.mode == writeMode {
			lexer := Lexer{input: x.content}
			token := lexer.nextToken()
			if token.Type != IDENT || token.Value != x.content {
				return "|" + escapeSymbol.Replace(x.content) + "|"
			}
		}
		return x.content
	case *String:
		if p.mode == writeMode {
			return "\"" + escapeString.Replace(x.Print()) + "\""
		}
	case Character:
		if p.mode == displayMode {
			return string(x)
		}
	}
	return Print(v)
}

func registerOutput(env *Environment, state *ports) {
	for _, name := range []string{"write", "write-char", "display", "displayln", "newline"} {
		strictSteps(env, name, func(args []Expr) evalStep {
			var explicit []Expr
			if name == "newline" {
				explicit = args
				args = nil
			} else if len(args) > 1 {
				if _, ok := args[len(args)-1].(*Port); ok {
					explicit = args[len(args)-1:]
					args = args[:len(args)-1]
				}
			}
			if (name == "write" || name == "write-char") && len(args) != 1 {
				return finish(nil, fmt.Errorf("%s expects 1 value and an optional port", name))
			}
			p, err := state.selectPort(name, explicit, false)
			if err != nil {
				return finish(nil, err)
			}
			if name == "newline" {
				_, err = io.WriteString(p.writer, "\n")
				return finish(nil, err)
			}
			if name == "write-char" {
				if _, ok := args[0].(Character); !ok {
					return finish(nil, fmt.Errorf("write-char expects a character"))
				}
			}
			mode := displayMode
			if name == "write" {
				mode = writeMode
			}
			return renderEach(args, mode, func(text string) error {
				if name == "displayln" {
					text += "\n"
				}
				_, err := io.WriteString(p.writer, text)
				return err
			}, func() evalStep { return returned(nil) })
		})
	}
	strictSteps(env, "format", func(args []Expr) evalStep {
		if len(args) != 1 {
			return returned(nil)
		}
		return renderStep(args[0], replMode, func(s string) evalStep { return returned(newString(s)) })
	})
	strictSteps(env, "error", func(args []Expr) evalStep {
		return renderError(args, "error:")
	})
	registerHashAccess(env)
}

func renderError(args []Expr, prefix string) evalStep {
	for len(args) > 0 && args[0] == nil {
		args = args[1:]
	}
	if len(args) == 0 {
		return finish(nil, errors.New(prefix))
	}
	return renderStep(args[0], replMode, func(s string) evalStep { return renderError(args[1:], prefix+" "+s) })
}

func renderEach(args []Expr, mode printMode, emit func(string) error, done func() evalStep) evalStep {
	for len(args) > 0 && args[0] == nil {
		args = args[1:]
	}
	if len(args) == 0 {
		return done()
	}
	return renderStep(args[0], mode, func(text string) evalStep {
		if err := emit(text); err != nil {
			return finish(nil, err)
		}
		return renderEach(args[1:], mode, emit, done)
	})
}

func registerHashAccess(env *Environment) {
	for name, n := range map[string]int{"hash-ref": 2, "hash-ref!": 3, "hash-set!": 3} {
		strictSteps(env, name, func(args []Expr) evalStep {
			if len(args) != n {
				return finish(nil, fmt.Errorf("%s expects %d arguments", name, n))
			}
			h, ok := args[0].(*Hash)
			if !ok {
				return finish(nil, fmt.Errorf("%s expects a hash", name))
			}
			return renderStep(args[1], writeMode, func(key string) evalStep {
				if v, found := h.hash[key]; found && name != "hash-set!" {
					return returned(v)
				}
				if name == "hash-ref" {
					return returned(Nil{})
				}
				h.hash[key] = args[2]
				return returned(Symbol{content: "ok"})
			})
		})
	}
}
