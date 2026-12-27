package scheme

import (
	"fmt"
	"io/fs"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
)

var library fs.FS = os.DirFS(".")

// SetStdlibFS configures the filesystem providing embedded stdlib/*.scm and *.sbc assets.
func SetStdlibFS(fsys fs.FS) {
	if fsys != nil {
		library = fsys
	}
}

// ReadStdlibFile reads a file from the configured stdlib filesystem.
func ReadStdlibFile(path string) ([]byte, error) {
	return fs.ReadFile(library, path)
}

// ListStdlibSCMFiles returns all embedded .scm file paths under stdlib sorted by path.
func ListStdlibSCMFiles() []string {
	var out []string
	_ = fs.WalkDir(library, "stdlib", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(path, ".scm") {
			out = append(out, path)
		}
		return nil
	})
	slices.Sort(out)
	return out
}

var typeExports = []string{"type-normalize", "type-unify", "type-subtype?"}

var EditorSources = []string{
	"stdlib/editor/core.scm",
	"stdlib/editor/search.scm",
	"stdlib/editor/ido.scm",
	"stdlib/editor/compile.scm",
	"stdlib/editor/eshell.scm",
	"stdlib/editor/dired.scm",
	"stdlib/editor/org.scm",
	"stdlib/editor/scheme.scm",
	"stdlib/editor/lsp.scm",
	"stdlib/editor/project.scm",
	"stdlib/editor/comment.scm",
	"stdlib/editor/edit_struct.scm",
	"stdlib/editor/whichkey.scm",
	"stdlib/editor/describe.scm",
	"stdlib/editor/zoom.scm",
	"stdlib/editor/image.scm",
	"stdlib/editor/math_preview.scm",
	"stdlib/editor/video.scm",
	"stdlib/editor/git.scm",
}

func loadLibrary(builtins *Environment) (*Environment, error) {
	return LoadLibraryWithTypes(builtins, true)
}

func LoadLibraryWithTypes(builtins *Environment, eagerTypes bool) (*Environment, error) {
	env := NewEnvironment(builtins)
	// Keep the dependency order explicit. Control macros use list searches.
	if err := loadSourcesVM(env,
		"stdlib/base.scm",
		"stdlib/list.scm",
		"stdlib/functional.scm",
		"stdlib/number.scm",
		"stdlib/control.scm",
		"stdlib/match.scm",
		"stdlib/stream.scm",
	); err != nil {
		return nil, err
	}
	if err := registerCore(builtins, env); err != nil {
		return nil, err
	}
	if eagerTypes {
		if _, err := env.compiler.ensureTypes(); err != nil {
			return nil, err
		}
		return NewEnvironment(env), nil
	}
	for _, exportName := range typeExports {
		name := exportName
		env.Define(name, contextualAction{name, func(args []Expr, caller *Environment) evalStep {
			types, err := env.compiler.ensureTypes()
			if err != nil {
				return finish(nil, err)
			}
			proc, err := types.Lookup(name)
			if err != nil {
				return finish(nil, err)
			}
			return tailCall(proc, args, caller)
		}})
	}
	return NewEnvironment(env), nil
}

func EditorLibrarySource(path string) (string, error) {
	data, err := ReadStdlibFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func loadSources(env *Environment, paths ...string) error {
	for _, path := range paths {
		data, err := ReadStdlibFile(path)
		if err != nil {
			return err
		}
		if err := LoadForms(env, path, string(data)); err != nil {
			return err
		}
	}
	return nil
}

func loadSourcesVM(env *Environment, paths ...string) error {
	for _, path := range paths {
		data, err := ReadStdlibFile(path)
		if err != nil {
			return err
		}
		if err := loadFormsVM(env, path, string(data)); err != nil {
			return err
		}
	}
	return nil
}

func LoadForms(env *Environment, path, source string) error {
	lexer := Lexer{input: source, file: path}
	parser := Parser{tokens: lexer.GetToken()}
	for i := 1; parser.position < len(parser.tokens); i++ {
		form, err := parser.Parse()
		if err == nil && form != nil {
			_, err = actualValue(form, env)
		}
		if err != nil {
			return fmt.Errorf("%s form %d: %w", path, i, err)
		}
	}
	return nil
}

func loadFormsVM(env *Environment, path, source string) error {
	lexer := Lexer{input: source, file: path}
	parser := Parser{tokens: lexer.GetToken()}
	for i := 1; parser.position < len(parser.tokens); i++ {
		form, err := parser.Parse()
		if err == nil && form != nil {
			if core, ok := fastLowerToCore(form, env); ok {
				if chunk, cerr := CompileCore(core, env); cerr == nil {
					_, err = NewVM(chunk, env).Run()
					if err != nil {
						return fmt.Errorf("%s form %d: %w", path, i, err)
					}
					continue
				}
			}
			_, err = actualValue(form, env)
		}
		if err != nil {
			return fmt.Errorf("%s form %d: %w", path, i, err)
		}
	}
	return nil
}

func primitive(env *Environment, name string, n int, f func([]Expr) (Expr, error)) {
	file, line := captureCallerOrigin(2)
	primitiveAt(env, name, n, f, file, line)
}

func primitiveAt(env *Environment, name string, n int, f func([]Expr) (Expr, error), file string, line int) {
	env.Define(name, Action{name, n, file, line, func(args []Expr) (Expr, error) {
		if len(args) != n {
			return nil, fmt.Errorf("%s expects %d arguments", name, n)
		}
		return f(args)
	}})
}

func registerBase(env *Environment) {
	registerData(env)
	primitive(env, "bracket?", 1, func(a []Expr) (Expr, error) { return truth(isPattern(a[0])), nil })
	primitive(env, "bracket->list", 1, func(a []Expr) (Expr, error) {
		p, ok := a[0].(*pattern)
		if !ok {
			return nil, fmt.Errorf("bracket->list expects a bracket form")
		}
		return makeList(p.names...), nil
	})
	primitive(env, "procedure?", 1, func(a []Expr) (Expr, error) {
		switch a[0].(type) {
		case *Continuation, *VMContinuation, *VMClosure, Procedure, Action, *dataProc, contextualAction:
			return truth(true), nil
		}
		return truth(false), nil
	})
	primitive(env, "eqv?", 2, func(a []Expr) (Expr, error) { return truth(sameObject(a[0], a[1])), nil })
	strictSteps(env, "equal?", func(a []Expr) evalStep {
		if len(a) != 2 {
			return finish(nil, fmt.Errorf("equal? expects two arguments"))
		}
		return compareStep(a[0], a[1])
	})
	primitive(env, "vector-fill!", 2, func(a []Expr) (Expr, error) {
		v, ok := a[0].(*Vector)
		if !ok {
			return nil, fmt.Errorf("vector-fill! expects a vector")
		}
		for i := range v.elements {
			v.elements[i] = a[1]
		}
		return Symbol{content: "ok"}, nil
	})
}

// Track pairs of nodes, not individual objects. Sharing may differ between
// structurally equal graphs. Only aggregate pointers are used as map keys.
func compareStep(a, b Expr) evalStep {
	type comparison struct{ left, right Expr }
	var advance func([]comparison, map[comparison]bool) evalStep
	advance = func(pending []comparison, seen map[comparison]bool) evalStep {
		for len(pending) > 0 {
			i := len(pending) - 1
			c := pending[i]
			_, left := c.left.(*Thunk)
			_, right := c.right.(*Thunk)
			if left || right {
				name, operand := "equal? right", c.right
				if left {
					name, operand = "equal? left", c.left
				}
				resume := func(todo []comparison, visited map[comparison]bool, v Expr) evalStep {
					if left {
						todo[i].left = v
					} else {
						todo[i].right = v
					}
					return advance(todo, visited)
				}
				return push(returned(operand), frame{name: name, strict: true,
					resume: func(v Expr) evalStep { return resume(pending, seen, v) },
					freeze: func() continuation {
						todo, visited := slices.Clone(pending), maps.Clone(seen)
						return func(v Expr) evalStep { return resume(slices.Clone(todo), maps.Clone(visited), v) }
					}})
			}
			pending = pending[:i]
			l, r := c.left, c.right
			if sameObject(l, r) {
				continue
			}
			key := comparison{l, r}
			switch x := l.(type) {
			case *String:
				y, ok := r.(*String)
				if !ok || !slices.Equal(x.chars, y.chars) {
					return returned(Boolean(false))
				}
			case *Pair:
				y, ok := r.(*Pair)
				if !ok {
					return returned(Boolean(false))
				}
				if seen[key] {
					continue
				}
				seen[key] = true
				pending = append(pending, comparison{x.cdr, y.cdr}, comparison{x.car, y.car})
			case *Vector, *Tuple, *dataValue:
				if v, ok := l.(*dataValue); ok {
					if w, ok := r.(*dataValue); !ok || w.tag != v.tag {
						return returned(Boolean(false))
					}
				}
				xs := sequenceElements(x)
				ys := sequenceElements(r)
				if reflect.TypeOf(l) != reflect.TypeOf(r) || len(xs) != len(ys) {
					return returned(Boolean(false))
				}
				if seen[key] {
					continue
				}
				seen[key] = true
				for j := len(xs) - 1; j >= 0; j-- {
					pending = append(pending, comparison{xs[j], ys[j]})
				}
			default:
				return returned(Boolean(false))
			}
		}
		return returned(Boolean(true))
	}
	return advance([]comparison{{a, b}}, make(map[comparison]bool))
}

func sequenceElements(v Expr) []Expr {
	switch x := v.(type) {
	case *Vector:
		return x.elements
	case *dataValue:
		return x.fields
	case *Tuple:
		return x.elements
	}
	return nil
}
