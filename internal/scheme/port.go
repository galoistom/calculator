package scheme

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"unicode/utf8"
)

type Port struct {
	reader *bufio.Reader
	writer io.Writer
	closer io.Closer
	closed bool
	ready  bool
	source *os.File
}

func (*Port) exprNode() {}
func (p *Port) Print() string {
	if p.reader != nil {
		return "#<input-port>"
	}
	return "#<output-port>"
}
func (p *Port) close() error {
	if p.closed {
		return nil
	}
	p.closed = true
	if p.closer != nil {
		return p.closer.Close()
	}
	return nil
}

// Dynamic ports belong to one interpreter. Report environments share its
// I/O context but have independent bindings.
type ports struct {
	in, out *Port
	files   map[string]*bytes.Buffer
}

func newPorts() *ports {
	input := &Port{reader: bufio.NewReader(os.Stdin), source: os.Stdin}
	state := &ports{in: input, out: &Port{writer: output}}
	if runtime.GOOS == "js" {
		state.files = make(map[string]*bytes.Buffer)
		input.reader = bufio.NewReader(strings.NewReader(""))
		input.ready = true
	} else if info, err := os.Stdin.Stat(); err == nil {
		input.ready = info.Mode().IsRegular()
	}
	return state
}

func (s *ports) open(path string, input bool) (*Port, error) {
	if s.files != nil {
		data, exists := s.files[path]
		if input {
			if !exists {
				return nil, fmt.Errorf("%s: %w", path, os.ErrNotExist)
			}
			return &Port{reader: bufio.NewReader(bytes.NewReader(data.Bytes())), ready: true}, nil
		}
		if exists {
			return nil, fmt.Errorf("%s: %w", path, os.ErrExist)
		}
		data = new(bytes.Buffer)
		s.files[path] = data
		return &Port{writer: data}, nil
	}
	if input {
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		info, err := file.Stat()
		if err != nil || info.IsDir() {
			file.Close()
			if err != nil {
				return nil, err
			}
			return nil, fmt.Errorf("%s is a directory", path)
		}
		return &Port{reader: bufio.NewReader(file), source: file, closer: file, ready: info.Mode().IsRegular()}, nil
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
	if err != nil {
		return nil, err
	}
	return &Port{writer: file, closer: file}, nil
}

func (s *ports) selectPort(name string, args []Expr, input bool) (*Port, error) {
	p := s.out
	if input {
		p = s.in
	}
	if len(args) > 0 {
		var ok bool
		p, ok = args[0].(*Port)
		if len(args) > 1 || !ok || input != (p.reader != nil) {
			return nil, fmt.Errorf("%s: invalid port", name)
		}
	}
	if p.closed {
		return nil, fmt.Errorf("%s: closed port", name)
	}
	return p, nil
}

func (s *ports) register(env *Environment) {
	primitive(env, "eof-object?", 1, func(args []Expr) (Expr, error) { _, ok := args[0].(eofObject); return truth(ok), nil })
	for _, kind := range []string{"input", "output"} {
		input := kind == "input"
		primitive(env, kind+"-port?", 1, func(a []Expr) (Expr, error) {
			p, ok := a[0].(*Port)
			return truth(ok && input == (p.reader != nil)), nil
		})
		primitive(env, "current-"+kind+"-port", 0, func([]Expr) (Expr, error) {
			if input {
				return s.in, nil
			}
			return s.out, nil
		})
		primitive(env, "open-"+kind+"-file", 1, func(a []Expr) (Expr, error) {
			path, ok := a[0].(*String)
			if !ok {
				return nil, fmt.Errorf("open-%s-file expects a filename", kind)
			}
			return s.open(path.Print(), input)
		})
		primitive(env, "close-"+kind+"-port", 1, func(a []Expr) (Expr, error) {
			p, ok := a[0].(*Port)
			if !ok || input != (p.reader != nil) {
				return nil, fmt.Errorf("expected %s port", kind)
			}
			return nil, p.close()
		})
	}
	for _, name := range []string{"read", "read-char", "peek-char", "char-ready?"} {
		env.Define(name, Action{name: name, arity: -1, f: func(args []Expr) (Expr, error) {
			p, err := s.selectPort(name, args, true)
			if err != nil {
				return nil, err
			}
			switch name {
			case "read":
				return readDatum(p.reader)
			case "char-ready?":
				return truth(p.charReady()), nil
			default:
				return readCharacter(p.reader, name == "peek-char")
			}
		}})
	}
	for _, name := range []string{"call-with-input-file", "call-with-output-file", "with-input-from-file", "with-output-to-file"} {
		env.Define(name, contextualAction{name, func(args []Expr, caller *Environment) evalStep {
			return s.withFile(name, args, caller)
		}})
	}
}

func (s *ports) withFile(name string, args []Expr, env *Environment) evalStep {
	if len(args) != 2 {
		return finish(nil, fmt.Errorf("%s expects a filename and procedure", name))
	}
	return arguments(name, args, env, func(values []Expr) evalStep {
		path, ok := values[0].(*String)
		if !ok {
			return finish(nil, fmt.Errorf("%s expects a filename", name))
		}
		switch values[1].(type) {
		case *Continuation, *VMContinuation, *VMClosure, Procedure, Action, *dataProc, contextualAction:
		default:
			return finish(nil, fmt.Errorf("%s expects a procedure", name))
		}
		input := strings.Contains(name, "input")
		p, err := s.open(path.Print(), input)
		if err != nil {
			return finish(nil, err)
		}
		params := []Expr{p}
		redirect := strings.HasPrefix(name, "with-")
		savedIn, savedOut := s.in, s.out
		if redirect {
			params = nil
			if input {
				s.in = p
			} else {
				s.out = p
			}
		}
		closePort := func() error {
			if redirect {
				s.in, s.out = savedIn, savedOut
			}
			return p.close()
		}
		return push(tailValues(values[1], params, env), frame{name: name, strict: true, resume: returned, guard: &extent{leave: closePort, reenter: func() error { return fmt.Errorf("%s: cannot re-enter a closed file scope", name) }}})
	})
}

// The legacy line interface shares the datum reader's buffer. Source files
// and REPL lines evaluate in this interpreter's interaction environment.
func (s *ports) registerSource(env, interaction *Environment) {
	env.Define("load", contextualAction{"load", func(args []Expr, env *Environment) evalStep {
		if len(args) != 1 {
			return finish(nil, fmt.Errorf("load expects a filename"))
		}
		return await("load filename", tailEval(args[0], env), func(v Expr) evalStep {
			path, ok := v.(*String)
			if !ok {
				return finish(nil, fmt.Errorf("load expects a filename"))
			}
			file := path.Print()
			p, err := s.open(file, true)
			if err != nil {
				return finish(nil, err)
			}
			data, err := io.ReadAll(p.reader)
			if err = errors.Join(err, p.close()); err != nil {
				return finish(nil, err)
			}
			return push(fileStep(file, string(data), interaction), frame{name: "load", strict: true, resume: returned,
				unwind: func(err error) error { return fmt.Errorf("%s: %w", file, err) }})
		})
	}})
	for _, name := range []string{"readline", "readline-raw"} {
		env.Define(name, contextualAction{name, func(args []Expr, _ *Environment) evalStep {
			if len(args) != 0 {
				return finish(nil, fmt.Errorf("%s expects no arguments", name))
			}
			p, err := s.selectPort(name, nil, true)
			if err != nil {
				return finish(nil, err)
			}
			if s.out.closed {
				return finish(nil, fmt.Errorf("%s: closed output port", name))
			}
			if _, err := fmt.Fprint(s.out.writer, "input:"); err != nil {
				return finish(nil, err)
			}
			line, err := p.reader.ReadString('\n')
			if err != nil {
				if !errors.Is(err, io.EOF) {
					return finish(nil, err)
				}
				if len(line) == 0 {
					return returned(eofObject{})
				}
			}
			if name == "readline-raw" {
				lexer := Lexer{input: line}
				parser := Parser{tokens: lexer.GetToken()}
				return finish(parser.Parse())
			}
			return await("readline", sourceStep(line, interaction), func(res Expr) evalStep {
				if res == nil {
					return returned(nil)
				}
				return renderStep(res, replMode, func(text string) evalStep {
					_, err := fmt.Fprintln(s.out.writer, text)
					return finish(res, err)
				})
			})
		}})
	}
}

var readableFunc = func(*os.File) bool { return false }

// SetReadable configures the platform readiness check used by Port.CharReady.
func SetReadable(fn func(*os.File) bool) {
	if fn != nil {
		readableFunc = fn
	}
}

// NewPort wraps a buffered reader and optional source file in an input Port.
func NewPort(reader *bufio.Reader, source *os.File) *Port {
	return &Port{reader: reader, source: source}
}

// CharReady reports whether a full character or EOF can be read without blocking.
func (p *Port) CharReady() bool {
	return p.charReady()
}

func (p *Port) charReady() bool {
	if p.ready {
		return true
	}
	for {
		n := p.reader.Buffered()
		if n > 0 {
			data, _ := p.reader.Peek(n)
			if utf8.FullRune(data) {
				return true
			}
		}
		if p.source == nil || !readableFunc(p.source) {
			return false
		}
		// A readable pipe may contain only part of the next Unicode character.
		if _, err := p.reader.Peek(n + 1); err != nil {
			return errors.Is(err, io.EOF)
		}
	}
}
