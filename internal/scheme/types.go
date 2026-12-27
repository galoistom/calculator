package scheme

import (
	"fmt"

	"strings"
)

// Core expression types
type Expr interface {
	exprNode()
	Print() string
}

func Print(e Expr) string {
	if e == nil {
		return "Expr:nil"
	}
	return e.Print()
}

type Boolean bool

func (Boolean) exprNode() {}
func (b Boolean) Print() string {
	if b {
		return "#t"
	}
	return "#f"
}

func truth(b bool) Boolean { return Boolean(b) }

type Symbol struct {
	content string
	mark    *syntaxMark
}

func (Symbol) exprNode() {}
func (s Symbol) Print() string {
	if strings.HasPrefix(s.content, "\x00") {
		return "#:" + s.content[1:]
	}
	return fmt.Sprintf("'%s", s.content)
}

type Action struct {
	name  string
	arity int
	file  string
	line  int
	f     func([]Expr) (Expr, error)
}

func (Action) exprNode() {}
func (f Action) Print() string {
	return f.name
}

type Procedure struct {
	body       []Expr
	parameters []Expr
	env        *Environment
}

func (Procedure) exprNode() {}
func (Procedure) Print() string {
	return "(Procedure)"
}

type Hash struct {
	hash map[string]Expr
}

func (Hash) exprNode()        {}
func (h *Hash) Print() string { return diagnosticValue(h) }

type thunkState uint8

const (
	thunkPending thunkState = iota
	thunkEvaluating
	thunkEvaluated
	thunkFailed
)

type Thunk struct {
	state  thunkState
	exp    Expr
	env    *Environment
	vmProc *VMClosure
	value  Expr
	err    error
}

func (*Thunk) exprNode() {}
func (t *Thunk) Print() string {
	if t.state == thunkEvaluated {
		return Print(t.value)
	}
	return "(thunk)"
}

type Macro struct {
	transformer *Environment // phase 1 execution scope, defEnv is the template scope
	rules       *syntaxRules
	name        string
	para        []Expr
	body        []Expr
	defEnv      *Environment
}

func (Macro) exprNode() {}
func (m Macro) Print() string {
	return fmt.Sprintf("(Macro %s)", m.name)
}

type splice struct {
	args []Expr
}

func (splice) exprNode() {}
func (splice) Print() string {
	return "(splice)"
}

// Lexer and Parser types
type TokenType int

const (
	INVALID TokenType = iota
	LPAREN
	BOOLEAN
	CHARACTER
	VECTOR
	DOT
	RPAREN
	NUMBER
	IDENT
	QUOTE
	STRING
	QUASIQUOTE
	UNQUOTE
	SPLICE
	SYNTAX
	EOF
)

type Token struct {
	Span  SourceSpan
	Type  TokenType
	Value string
}

type Lexer struct {
	file     string
	input    string
	position int
}

type Parser struct {
	locations *[]*Origin
	tokens    []Token
	position  int
}
