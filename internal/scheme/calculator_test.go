package scheme

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func init() {
	SetStdlibFS(os.DirFS("../.."))
}

func parseExpr(t *testing.T, code string) Expr {
	t.Helper()
	l := Lexer{input: code}
	p := Parser{tokens: l.GetToken(), position: 0}
	got, err := p.Parse()
	if err != nil {
		t.Fatalf("Parse(%q) error: %v", code, err)
	}
	return got
}

func parseSequence(t *testing.T, code string) []Expr {
	t.Helper()
	l := Lexer{input: code}
	p := Parser{tokens: l.GetToken(), position: 0}
	got, err := p.ParseSequence()
	if err != nil {
		t.Fatalf("ParseSequence(%q) error: %v", code, err)
	}
	return got
}

func TestParseNumber(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"0", "0"},
		{"42", "42"},
		{"1.5", "1.5"},
		{"7/4", "7/4"},
	}
	for _, c := range cases {
		got := parseExpr(t, c.in)
		if got.Print() != c.want {
			t.Errorf("Parse(%q).Print() = %q, want %q", c.in, got.Print(), c.want)
		}
		if _, ok := got.(Number); !ok {
			t.Errorf("Parse(%q) type = %T, want Number", c.in, got)
		}
	}
}

func TestParseNumberTypes(t *testing.T) {
	got := parseSequence(t, "1 2.5 3/8")
	if len(got) != 3 {
		t.Fatalf("ParseSequence length = %d, want 3", len(got))
	}
	n0, ok := got[0].(Number)
	if !ok {
		t.Fatalf("got[0] type = %T, want Number", got[0])
	}
	n1, n2 := got[1].(Number), got[2].(Number)
	if !n0.integer() || !n0.exact() || n1.exact() || !n2.exact() || n2.integer() {
		t.Fatal("unexpected number types")
	}
}

func TestParseSymbol(t *testing.T) {
	got := parseExpr(t, "foo")
	s, ok := got.(Symbol)
	if !ok || s.content != "foo" {
		t.Errorf("Parse(foo) = %v, want Symbol(foo)", got)
	}
}

func TestParseString(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{`"hello"`, `hello`},
		{`"a b c"`, `a b c`},
		{`""`, ``},
		{`"say \"hi\""`, `say "hi"`},
	}
	for _, c := range cases {
		got := parseExpr(t, c.in)
		if _, ok := got.(*String); !ok {
			t.Errorf("Parse(%q) type = %T, want String", c.in, got)
			continue
		}
		if got.Print() != c.want {
			t.Errorf("Parse(%q).Print() = %q, want %q", c.in, got.Print(), c.want)
		}
	}
}

func TestParseStringInList(t *testing.T) {
	got := parseExpr(t, `("hello" world)`)
	lst, err := unpack(got)
	if err != nil || len(lst) != 2 {
		t.Fatalf("Parse = %v, want a 2-element List", got)
	}
	if _, ok := lst[0].(*String); !ok {
		t.Errorf("args[0] type = %T, want String", lst[0])
	}
	if _, ok := lst[1].(Symbol); !ok {
		t.Errorf("args[1] type = %T, want Symbol", lst[1])
	}
}

func TestParseList(t *testing.T) {
	got := parseExpr(t, "(+ 1 2)")
	lst, err := unpack(got)
	if err != nil {
		t.Fatalf("Parse((+ 1 2)) type = %T, want List", got)
	}
	if len(lst) != 3 {
		t.Fatalf("List has %d elements, want 3", len(lst))
	}
	if s, ok := lst[0].(Symbol); !ok || s.content != "+" {
		t.Errorf("args[0] = %v, want Symbol(+)", lst[0])
	}
	if _, ok := lst[1].(Number); !ok {
		t.Errorf("args[1] type = %T, want Number", lst[1])
	}
}

func TestParseQuote(t *testing.T) {
	got := parseExpr(t, "'(1 2)")
	lst, err := unpack(got)
	if err != nil || len(lst) != 2 {
		t.Fatalf("Parse('(1 2)) = %v, want a 2-element List", got)
	}
	if s, ok := lst[0].(Symbol); !ok || s.content != "quote" {
		t.Errorf("args[0] = %v, want Symbol(quote)", lst[0])
	}
	inner, err := unpack(lst[1])
	if err != nil || len(inner) != 2 {
		t.Errorf("quoted body = %v, want List(1 2)", lst[1])
	}
}

func TestParseSequence(t *testing.T) {
	got := parseSequence(t, "1 2 3")
	if len(got) != 3 {
		t.Errorf("ParseSequence length = %d, want 3", len(got))
	}
}

func TestParseComments(t *testing.T) {
	got := parseSequence(t, "; leading comment\n1 ; trailing\n2 (+ 1 ; inline\n2)")
	if len(got) != 3 {
		t.Fatalf("ParseSequence length = %d, want 3", len(got))
	}
	if got[0].Print() != "1" {
		t.Errorf("expr[0] = %s, want 1", got[0].Print())
	}
	gotString := parseExpr(t, `"; not a comment"`)
	if _, ok := gotString.(*String); !ok {
		t.Errorf("string with ; parsed as %T, want String", gotString)
	}
}

func TestParseErrors(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"( + 1", "( is not closed"},
		{`"abc`, "unterminated string"},
		{`"abc\`, "unterminated string"},
		{"#true", "invalid boolean"},
		{"#\\", "expected character"},
		{"#\\bad", "unknown character"},
		{"(list '", "expected expression"},
		{"1/0", "division by zero"},
		{"0/0", "division by zero"},
		{")", "unexpected token"},
	}
	for _, c := range cases {
		l := Lexer{input: c.in}
		p := Parser{tokens: l.GetToken(), position: 0}
		_, err := p.Parse()
		if err == nil {
			t.Errorf("Parse(%q) expected error containing %q, got none", c.in, c.want)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("Parse(%q) error = %q, want it to contain %q", c.in, err, c.want)
		}
	}
}

func evalCode(t *testing.T, code string) (string, error) {
	t.Helper()
	exps := parseSequence(t, code)
	env, err := InitEnvironment()
	if err != nil {
		t.Fatalf("InitEnvironment error: %v", err)
	}
	res, err := EvalSequence(exps, env)
	if err != nil {
		return "", err
	}
	if res == nil {
		return "", nil
	}
	return formatValue(res)
}

func mustEval(t *testing.T, code, want string) {
	t.Helper()
	got, err := evalCode(t, code)
	if err != nil {
		t.Fatalf("eval(%q) unexpected error: %v", code, err)
	}
	if got != want {
		t.Errorf("eval(%q) = %q, want %q", code, got, want)
	}
}

func mustError(t *testing.T, code, wantErr string) {
	t.Helper()
	_, err := evalCode(t, code)
	if err == nil {
		t.Fatalf("eval(%q) expected error containing %q, got none", code, wantErr)
	}
	if !strings.Contains(err.Error(), wantErr) {
		t.Errorf("eval(%q) error = %q, want it to contain %q", code, err, wantErr)
	}
}

func TestEvalArithmetic(t *testing.T) {
	cases := []struct {
		code, want string
	}{
		{"(+ 1 2)", "3"},
		{"(- 5 3)", "2"},
		{"(* 6 7)", "42"},
		{"(/ 10 4)", "5/2"},
		{"(- 5)", "-5"},
		{"(+ 1 1/2)", "3/2"},
		{"(+ 1 0.5)", "1.5"},
		{"(+ 1/2 1/4)", "3/4"},
		{"(pow 2 10)", "1024"},
		{"(abs (- 5))", "5"},
		{"(int 7/2)", "3"},
		{"(int 3.7)", "3"},
		{"(c 3 4)", "3+4i"},
		{"(+ 1 (+ 1 1) (* 2 4))", "11"},
		{"(* 1 2 3)", "6"},
		{"(abs (c 3 4))", "5"},
	}
	for _, c := range cases {
		mustEval(t, c.code, c.want)
	}
}

func TestEvalListAndQuote(t *testing.T) {
	mustEval(t, "(list 1 2 3)", "(listof 1 2 3)")
	mustEval(t, "(car (quote (1 2 3)))", "1")
	mustEval(t, "(cdr (quote (1 2 3)))", "(listof 2 3)")
	mustEval(t, "(cons 1 (quote (2 3)))", "(listof 1 2 3)")
	mustEval(t, "(cons (quote (1 2)) (quote ()))", "(listof (listof 1 2))")
	mustEval(t, "(cons (quote (1 2)) (quote (3 4)))", "(listof (listof 1 2) 3 4)")
}

func TestEvalApply(t *testing.T) {
	mustEval(t, "(apply + (list 1 1))", "2")
	mustEval(t, "(apply + (quote (1 2)))", "3")
	mustEval(t, "(apply car (list (quote (1 2))))", "1")
	mustEval(t, "(apply + 1 2 (list 3 4))", "10")
	mustEval(t, "(define p (list (quote primitive) +)) (apply (cadr p) (list 1 2))", "3")
}

func TestEvalKeywordShadowing(t *testing.T) {
	mustEval(t, "(let ((apply +)) (apply 1 2))", "3")
	mustEval(t, "((lambda (apply) (apply 1 2)) +)", "3")
	mustEval(t, "(define (map f l) (list (quote custom) f)) (map car (list 1 2))", "(listof 'custom car)")
	mustEval(t, "(define (eval x y) (quote custom)) (eval (quote a) (quote b))", "'custom")
	mustEval(t, "(define x 5) (let ((a 1)) (+ a x))", "6")
	mustEval(t, "(define x apply) x", "apply")
	mustEval(t, "(define x define) x", "'define")
	mustEval(t, "(define x let) x", "'let")
}

func TestEvalComposedAccessors(t *testing.T) {
	mustEval(t, "(cadr (quote (1 2 3)))", "2")
	mustEval(t, "(caar (quote ((1 2) 3)))", "1")
	mustEval(t, "(caddr (quote (1 2 3 4)))", "3")
	mustEval(t, "(cddr (quote (1 2 3)))", "(listof 3)")
	mustEval(t, "(cadar (quote ((1 2) (3 4))))", "2")
	mustEval(t, "(cddddr (quote (1 2 3 4 5)))", "(listof 5)")
	mustEval(t, "(caaaar (quote ((((1))))))", "1")
	mustError(t, "(cadr (quote (1)))", "empty list")
}

func TestEvalConditionals(t *testing.T) {
	mustEval(t, "(if (= 1 1) 10 20)", "10")
	mustEval(t, "(if (= 1 2) 10 20)", "20")
	mustEval(t, "(cond ((= 1 2) 10) ((= 2 2) 20) (else 30))", "20")
	mustEval(t, "(and 1 2)", "2")
	mustEval(t, "(and 0 2)", "2")
	mustEval(t, "(or 0 0)", "0")
	mustEval(t, "(or 0 3)", "0")
	mustEval(t, "(if (< 1 2) 1 0)", "1")
	mustEval(t, "(if (< 2 2) 1 0)", "0")
	mustEval(t, "(if (< 2 1) 1 0)", "0")
	mustEval(t, "(if (> 2 1) 1 0)", "1")
	mustEval(t, "(if (> 2 2) 1 0)", "0")
}

func TestEvalLambda(t *testing.T) {
	mustEval(t, "((lambda (x) (+ x 1)) 41)", "42")
	mustEval(t, "((lambda (a b) (+ a b)) 2 3)", "5")
	mustEval(t, "(begin 1 2 3)", "3")
	mustEval(t, "(let ((a 3) (b 4)) (+ a b))", "7")
	mustEval(t, "(define (apply2 f x) (f x)) (apply2 (lambda (n) (* n n)) 5)", "25")
	mustEval(t, "(define (fold f i l) (if (null? l) i (fold f (f i (car l)) (cdr l)))) (+ (fold + 0 (list 1 2 3)) 0)", "6")
	mustEval(t, "((lambda (x) (list x x)) (quote hello))", "(listof 'hello 'hello)")
}

func TestParseQuasiquote(t *testing.T) {
	got := parseExpr(t, "`(a ,b ,@c)")
	lst, err := unpack(got)
	if err != nil || len(lst) != 2 {
		t.Fatalf("Parse(`(a ,b ,@c)) = %v, want a 2-element List", got)
	}
	if s, ok := lst[0].(Symbol); !ok || s.content != "quasiquote" {
		t.Errorf("head = %v, want Symbol(quasiquote)", lst[0])
	}
	tpl, err := unpack(lst[1])
	if err != nil {
		t.Fatal(err)
	}
	if len(tpl) != 3 {
		t.Fatalf("template has %d elements, want 3", len(tpl))
	}
	if s, ok := tpl[0].(Symbol); !ok || s.content != "a" {
		t.Errorf("tpl[0] = %v, want Symbol(a)", tpl[0])
	}
	un, err := unpack(tpl[1])
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := un[0].(Symbol); !ok || s.content != "unquote" {
		t.Errorf("tpl[1] head = %v, want Symbol(unquote)", un[0])
	}
	if s, ok := un[1].(Symbol); !ok || s.content != "b" {
		t.Errorf("tpl[1] body = %v, want Symbol(b)", un[1])
	}
	sp, err := unpack(tpl[2])
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := sp[0].(Symbol); !ok || s.content != "unquote-splicing" {
		t.Errorf("tpl[2] head = %v, want Symbol(unquote-splicing)", sp[0])
	}
	if s, ok := sp[1].(Symbol); !ok || s.content != "c" {
		t.Errorf("tpl[2] body = %v, want Symbol(c)", sp[1])
	}
}

func TestEvalQuasiquote(t *testing.T) {
	mustEval(t, "`(a b c)", "(listof 'a 'b 'c)")
	mustEval(t, "`(1 ,(+ 1 1) 3)", "(listof 1 2 3)")
	mustEval(t, "(define b 5) `(a ,b)", "(listof 'a 5)")
	mustEval(t, "`(1 ,@(list 2 3) 4)", "(listof 1 2 3 4)")
	mustEval(t, "`a", "'a")
	mustEval(t, "`(1 `(2 ,(+ 1 1)))", "(listof 1 (listof 'quasiquote (listof 2 (listof 'unquote (listof '+ 1 1)))))")
	mustError(t, "`,@(list 1 2)", "unquote-splicing is not allowed at top level")
	mustError(t, "`(1 ,@5)", "unquote-splicing requires a list")
}

func TestEvalDefMacro(t *testing.T) {
	mustEval(t, "(defmacro u (c then) `(if ,c 0 ,then)) (u true 0)", "0")
	mustEval(t, "(defmacro u (c then) `(if ,c 0 ,then)) (u false 1)", "1")
	mustEval(t, "(defmacro m (x) `(+ ,x 1)) (m 41)", "42")
	mustEval(t, "(defmacro m (x) `(* ,x ,x)) (m (+ 1 2))", "9")
	mustEval(t, "(defmacro m (x) `(list ,x 0)) ((lambda (y) (m y)) 5)", "(listof 5 0)")
	mustEval(t, "(defmacro m (x) `(quote ,x)) (m (+ 1 2))", "(listof '+ 1 2)")
}

func TestEvalDefMacroHelperAtExpansionTime(t *testing.T) {
	mustEval(t, "(define (build q) `(quote ,q)) (defmacro m (x) (build x)) (m 5)", "5")
	mustEval(t, "(define (build q) `(quote ,q)) (defmacro m (x) (build x)) (m foo)", "'foo")
}

func TestEvalRestParameter(t *testing.T) {
	mustEval(t, "((lambda (a &rest b) (+ a (length b))) 1 2 3 4)", "4")
	mustEval(t, "((lambda (&rest xs) (length xs)) 1 2 3)", "3")
	mustEval(t, "((lambda (&rest xs) (apply + xs)) 1 2 3)", "6")
	mustEval(t, "((lambda (a &rest b) (apply + a b)) 1 2 3)", "6")
	mustEval(t, "(define (foo a &rest b) (apply + a b)) (foo 1 2 3)", "6")
	mustEval(t, "((lambda (a &rest b) (list a (length b))) 1 2 3)", "(listof 1 2)")
	mustEval(t, "((lambda (&rest xs) (map (lambda (x) (* x x)) xs)) 1 2 3)", "(listof 1 4 9)")
	mustEval(t, "((lambda (&rest xs) (fold + 0 xs)) 1 2 3)", "6")
	mustEval(t, "((lambda (&rest xs) (length (filter (lambda (x) (= x 1)) xs))) 1 2 1 3)", "2")
	mustError(t, "((lambda (&rest b) 5) (/ 1 0))", "division by zero")
	mustError(t, "((lambda (a &rest b) b))", "too few arguments")
	mustError(t, "((lambda (a &rest b c) b) 1 2)", "&rest must be followed")
}

func TestEvalDefMacroRest(t *testing.T) {
	mustEval(t, "(defmacro m (x &rest y) `(list ,x ,@y)) (m 1 2 3)", "(listof 1 2 3)")
	mustEval(t, "(defmacro unless (&rest clauses) `(cond ,@clauses)) (unless ((= 1 1) 42) ((= 2 2) 43))", "42")
	mustEval(t, "(defmacro m (x &rest y) `(list ,x (quote ,y))) (m 1 2 3)", "(listof 1 (listof 2 3))")
	mustEval(t, "(defmacro m (&rest y) `(list ,@y)) (m (+ 1 1) (* 2 2))", "(listof 2 4)")
	mustEval(t, "(defmacro m (x &rest y) (list (quote list) x (cons (quote quote) (cons y (quote ()))))) (m 1 2 3)", "(listof 1 (listof 2 3))")
}

func TestEvalIdentityReturnsStrictValue(t *testing.T) {
	exps := parseSequence(t, "((lambda (x) x) 5)")
	env, err := InitEnvironment()
	if err != nil {
		t.Fatalf("InitEnvironment error: %v", err)
	}
	res, err := EvalSequence(exps, env)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	n, ok := res.(Number)
	if !ok || Print(n) != "5" {
		t.Fatalf("identity applied to 5 returned %T (%v), want Number 5", res, res)
	}
}

func TestEvalMapFilter(t *testing.T) {
	mustEval(t, "(map car (list (list 1 2) (list 3 4)))", "(listof 1 3)")
	mustEval(t, "(map cdr (list (list 1 2) (list 3 4)))", "(listof (listof 2) (listof 4))")
	mustEval(t, "(map (lambda (x) (+ x 1)) (list 1 2 3))", "(listof 2 3 4)")
	mustEval(t, "(define (my-map f l) (map f l)) (my-map car (list (list 1 2) (list 3 4)))", "(listof 1 3)")
	mustEval(t, "(define (fib n) (if (< n 2) n (+ (fib (- n 1)) (fib (- n 2))))) (map fib (list 1 2 3 4 5))", "(listof 1 1 2 3 5)")
	mustEval(t, "(filter (lambda (x) (= x 1)) (list 1 2 1 3))", "(listof 1 1)")
	mustEval(t, "(define total 0) (for-each (lambda (x) (set! total (+ total x))) (list 1 2 3)) total", "6")
	mustEval(t, "(define total 0) (for-each (lambda (x) (set! total (* total x))) (list 1 2 3)) total", "0")
	mustEval(t, "(fold + 0 (list 1 2 3))", "6")
	mustEval(t, "(define (my-fold f i l) (fold f i l)) (my-fold + 0 (list 1 2 3))", "6")
	mustEval(t, "(fold (lambda (a b) (cons b a)) (quote ()) (list 1 2 3))", "(listof 3 2 1)")
	mustEval(t, "(define (append a b) (if (null? a) b (cons (car a) (append (cdr a) b)))) (fold append (quote ()) (list (list 1 2) (list 3 4)))", "(listof 1 2 3 4)")
}

func TestEvalDefineAndRecursion(t *testing.T) {
	mustEval(t, "(define x 5) x", "5")
	mustEval(t, "(define x 5) (define y 3) (+ x y)", "8")
	mustEval(t, "(define x 5) (set! x 7) x", "7")
	mustEval(t, "(define x 5) (set! x (+ x 1)) x", "6")
	mustError(t, "(set! a 1)", "unbound variable: 'a")
	mustError(t, "(define b 1) (set! 5 2)", "set! requires a variable")
	mustError(t, "(define x (undefined-fn))", "unbound variable: 'undefined-fn")
	mustError(t, "(define x (/ 1 0))", "division by zero")
	mustEval(t, "(define x 5) (defmacro inc (var) (list (quote set!) var (list (quote add1) var))) (define (add1 n) (+ n 1)) (inc x) x", "6")
	mustEval(t, "(define (fact n) (if (= n 0) 1 (* n (fact (- n 1))))) (fact 10)", "3628800")
	mustEval(t, "(define (make-adder n) (lambda (x) (+ x n))) ((make-adder 3) 4)", "7")
}

func TestEvalErrors(t *testing.T) {
	mustError(t, "foo", "unbound variable: 'foo")
	mustError(t, "(/ 1 0)", "division by zero")
	mustError(t, "(if 1 2)", "need 3, get 2")
	mustError(t, "(let ((a)) a)", "each binding must be a (name value) pair")
}

func TestStrictArguments(t *testing.T) {
	mustError(t, "((lambda (x) 5) (/ 1 0))", "division by zero")
	mustError(t, "((lambda (x) (+ x 1)) (/ 1 0))", "division by zero")
	mustEval(t, "((lambda (x) 5) (delay (/ 1 0)))", "5")
}

func TestLetBindingsAreValuesNotReevaluated(t *testing.T) {
	mustEval(t, "(let ((x (quote exit))) (eq? x (quote exit)))", "#t")
	mustEval(t, "(let ((x (quote (1 2)))) (car x))", "1")
	mustEval(t, "(let ((a 3) (b 4)) (+ a b))", "7")
	mustEval(t, "(let loop ((x 5)) (if (< x 1) 0 (+ x (loop (- x 1)))))", "15")
}

func evalWithCounter(t *testing.T, code string, count *int) (string, error) {
	t.Helper()
	exps := parseSequence(t, code)
	env, err := InitEnvironment()
	if err != nil {
		t.Fatalf("InitEnvironment error: %v", err)
	}
	action := Action{
		name: "count",
		f: func(args []Expr) (Expr, error) {
			*count++
			return integer(1), nil
		},
	}
	newEnv, err := env.Extend(
		[]Expr{Symbol{content: "count"}},
		[]Expr{action},
	)
	if err != nil {
		t.Fatalf("Extend error: %v", err)
	}
	res, err := EvalSequence(exps, newEnv)
	if err != nil {
		return "", err
	}
	if res == nil {
		return "", nil
	}
	return formatValue(res)
}

func TestStrictArgumentEvaluation(t *testing.T) {
	count := 0
	got, err := evalWithCounter(t, "((lambda (x) (+ x x)) (count))", &count)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "2" {
		t.Errorf("eval = %q, want 2", got)
	}
	if count != 1 {
		t.Errorf("count = %d, want 1 (argument should be evaluated exactly once)", count)
	}

	count = 0
	got, err = evalWithCounter(t, "((lambda (x) 5) (count))", &count)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "5" {
		t.Errorf("eval = %q, want 5", got)
	}
	if count != 1 {
		t.Errorf("count = %d, want 1 (strict call-by-value evaluates unused argument)", count)
	}

	count = 0
	got, err = evalWithCounter(t, "((lambda (p) 5) (delay (count)))", &count)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "5" || count != 0 {
		t.Errorf("delay: got %q count %d, want 5 and 0", got, count)
	}
}

func TestEvalRegressions(t *testing.T) {
	tests := []struct{ name, code, want string }{
		{"negative integer", "(+ 1 -42)", "-41"},
		{"negative fraction", "-2/6", "-1/3"},
		{"negative exponent", "(pow 2 -3)", "1/8"},
		{"negative denominator", "(/ 1 -2)", "-1/2"},
		{"negative decimal", "(- -2.5 -1)", "-1.5"},
		{"additive identity", "(+)", "0"},
		{"negate true", "(not true)", "#f"},
		{"negate false", "(not false)", "#t"},
		{"lazy if", "((lambda (x) (if x 1 2)) true)", "1"},
		{"lazy and", "(let ((x false)) (and x (/ 1 0)))", "#f"},
		{"lazy or", "(let ((x true)) (or x (/ 1 0)))", "#t"},
		{"cond recipient", "(define value 2) (cond (3 => (lambda (x) (+ x value))) (else 0))", "5"},
		{"cond once", "(define n 0) (cond ((begin (set! n (+ n 1)) n) => (lambda (x) (+ n x))))", "2"},
		{"cond fallback", "(cond (false => unknown) (else 9))", "9"},
		{"eval quoted code", "(eval '(+ 1 2))", "3"},
		{"eval local scope", "(let ((x 3)) (eval (list '+ 'x 4)))", "7"},
		{"eval lazy code", "((lambda (e) (eval e)) '(+ 2 3))", "5"},
		{"map lists", "(map + '(1 2) '(3 4))", "(listof 4 6)"},
		{"map quoted data", "(map list '(a b) '(1 2))", "(listof (listof 'a 1) (listof 'b 2))"},
		{"empty lists", "(eq? '() '())", "#t"},
		{"same list", "(define xs (list 1)) (eq? xs xs)", "#t"},
		{"different lists", "(eq? (list 1) (list 1))", "#f"},
		{"tail at end", "(list-tail '(1 2) 2)", "(listof)"},
		{"let star", "(let* ((x 2) (y (+ x 1))) (* x y))", "6"},
		{"empty quasiquote", "`()", "(listof)"},
		{"macro empty parameters", "(defmacro m (x) `((lambda () ,x))) (m 42)", "42"},
		{"lazy macro helper", "(define (id x) x) (defmacro m (x) (id x)) (m (+ 1 2))", "3"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mustEval(t, tt.code, tt.want)
		})
	}
}

func TestEvalInvalidInputs(t *testing.T) {
	tests := []struct{ name, code, want string }{
		{"macro expansion", "(defmacro bad () (/ 1 0)) (bad) 42", "division by zero"},
		{"missing macro name", "(defmacro)", "defmacro"},
		{"invalid name", "(defmacro 1 () 2)", "defmacro"},
		{"invalid parameters", "(defmacro m x x)", "defmacro"},
		{"non-symbol parameter", "(defmacro m (1) 2)", "defmacro"},
		{"missing rest name", "(defmacro m (&rest) 2)", "&rest"},
		{"missing body", "(defmacro m (x))", "defmacro"},
		{"empty application", "()", "empty"},
		{"invalid quote", "(quote)", "quote"},
		{"invalid quasiquote", "(quasiquote)", "quasiquote"},
		{"invalid unquote", "`(a (unquote 1 2))", "unquote"},
		{"missing definition", "(define x)", "define"},
		{"missing lambda", "(lambda)", "lambda"},
		{"bad let", "(let* (x) x)", "let*"},
		{"empty clause", "(cond ())", "cond"},
		{"early else", "(cond (true 1) (else 2) (true 3))", "else"},
		{"invalid recipient", "(cond (1 =>))", "cond"},
		{"missing eval", "(eval)", "eval"},
		{"extra eval", "(eval 1 2)", "eval"},
		{"no list", "(map +)", "map"},
		{"non-list", "(map + 1)", "list"},
		{"unequal lists", "(map + '(1 2) '(3))", "length"},
		{"unequal for-each", "(for-each + '(1 2) '(3))", "length"},
		{"filter input", "(filter not 1)", "list"},
		{"empty car", "(car '())", "empty"},
		{"empty cdr", "(cdr '())", "empty"},
		{"negative index", "(list-ref '(1) -1)", "index"},
		{"past end", "(list-set! '(1) 1 2)", "index"},
		{"tail past end", "(list-tail '(1) 2)", "index"},
		{"fractional index", "(list-ref '(1) 1/2)", "index"},
		{"length arity", "(length)", "length"},
		{"bad hash", "(hash-ref 1 2)", "hash"},
		{"bad filename", "(load 42)", "filename"},
		{"complex integer", "(int (c 1 2))", "real"},
		{"complex ordering", "(< (c 1 2) 0)", "real"},
		{"zero to negative power", "(pow 0 -1)", "zero"},
		{"mod zero", "(mod 1 0)", "zero"},
		{"multiply type", "(* 2 'a)", "number"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mustError(t, tt.code, tt.want)
		})
	}
}

func TestStrictDefineCycles(t *testing.T) {
	mustError(t, "(define (id x) x) (define a (id a)) (+ a 1)", "unbound variable")
	mustError(t, "(define (id x) x) (define a (id b)) (define b (id a)) (+ a 1)", "unbound variable")
}

func TestStrictDefineFailureImmediate(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EvalSequence(parseSequence(t, "(define n 0) (define (id a) a) (define x (id (begin (set! n (+ n 1)) (/ 1 0))))"), env); err == nil || !strings.Contains(err.Error(), "division by zero") {
		t.Fatalf("expected immediate division by zero, got %v", err)
	}
	n, err := actualValue(Symbol{content: "n"}, env)
	if err != nil || Print(n) != "1" {
		t.Fatalf("n = %v, %v; want 1", n, err)
	}
}

func TestStrictSequenceEffects(t *testing.T) {
	const id = "(define (id x) x) (define n 0) "
	mustEval(t, id+"(begin (id (set! n 1)) n)", "1")
	mustEval(t, id+"(id (set! n 1)) n", "1")
	mustError(t, id+"(begin (id (/ 1 0)) 42)", "division by zero")
	mustEval(t, id+"(set! n (id (+ n 1))) n", "1")
	mustError(t, id+"(set! n (id (/ 1 0))) 42", "division by zero")
	mustEval(t, id+"(for-each (lambda (v) (id (set! n (+ n v)))) '(1 2 3)) n", "6")
	mustError(t, id+"(for-each (lambda (v) (id (/ 1 v))) '(0 1))", "division by zero")
	mustEval(t, id+"(define y (begin 1 (id n))) (set! n 2) (+ y 0)", "0")
	mustEval(t, id+"(define y (id n)) y (set! n 2) (+ y 0)", "0")
}

func TestStrictApply(t *testing.T) {
	const second = "(define (second a b) b) "
	mustError(t, second+"(+ (apply second (/ 1 0) '(42)) 0)", "division by zero")
	mustEval(t, second+"(define n 0) (apply second (set! n 1) '(42)) n", "1")
	mustEval(t, "(define n 0) (apply (lambda (x) (+ x x)) (begin (set! n (+ n 1)) 21) '()) n", "1")
	mustEval(t, "(apply list 'a '(b (+ 1 2)))", "(listof 'a 'b (listof '+ 1 2))")
	mustError(t, second+"((lambda (&rest xs) (+ (apply second xs) 0)) (/ 1 0) 42)", "division by zero")
	mustError(t, "(apply + (/ 1 0) '(42))", "division by zero")
}

func TestStrictOutput(t *testing.T) {
	const rest = "(define (collect &rest xs) xs) "
	mustEval(t, rest+"(collect 1 (+ 1 2))", "(listof 1 3)")
	mustEval(t, rest+"(list (collect 1 (collect (+ 1 2))))", "(listof (listof 1 (listof 3)))")
	mustError(t, rest+"(length (collect (/ 1 0)))", "division by zero")
	mustError(t, rest+"(car (collect 42 (/ 1 0)))", "division by zero")
	mustEval(t, rest+"(format (collect 1 (+ 1 2)))", "(listof 1 3)")
	mustEval(t, rest+"(define h (make-hash)) (hash-set! h 1 (collect (+ 1 2))) h", "(hash: (1: (listof 3)))")
	mustEval(t, rest+"(define h (make-hash)) (hash-set! h (collect 1) 42) (hash-set! h (collect 2) 0) (hash-ref h '(1))", "42")
	mustEval(t, rest+"(define xs (collect 1)) (list xs xs)", "(listof (listof 1) (listof 1))")
	mustError(t, rest+"(collect (/ 1 0))", "division by zero")
	mustError(t, rest+"(display (collect (/ 1 0)))", "division by zero")
	mustError(t, rest+"(define xs (collect xs)) xs", "unbound variable")
	mustError(t, "(define xs (list 1)) (list-set! xs 0 xs) xs", "cyclic")
}

func TestLazyDisplayMemoization(t *testing.T) {
	var buf strings.Builder
	previous := output
	output = &buf
	t.Cleanup(func() { output = previous })
	mustEval(t, "(define n 0) (define xs ((lambda (&rest args) args) (begin (set! n (+ n 1)) 42))) (display xs) (displayln xs) n", "1")
	if got := buf.String(); got != "(42)(42)\n" {
		t.Fatalf("unexpected output %q", got)
	}
}

func TestEvalLexicalEnvironment(t *testing.T) {
	mustEval(t, "(define x 10) (define (get) x) (let ((x 20)) (get))", "10")
	mustEval(t, "(define x 1) (list (let ((x 2)) (let () (set! x 3)) x) x)", "(listof 3 1)")
	mustEval(t, "(define x 1) (let () (define x 2) (set! x 3)) x", "1")
	mustEval(t, "(define (pair) (let ((n 0)) (list (lambda () (set! n (+ n 1))) (lambda () n)))) (define p (pair)) (define q (pair)) ((car p)) (list ((cadr p)) ((cadr q)))", "(listof 1 0)")
	mustEval(t, "(define x 10) (define (id v) v) (let ((x 20)) (id x))", "20")
	mustEval(t, "(define x null) (set! x 3) x", "3")
	mustError(t, "(set! missing (/ 1 0))", "unbound variable")
}

func TestEnvironmentBindings(t *testing.T) {
	root := NewEnvironment(nil)
	root.Define("x", nil)
	child := NewEnvironment(root)
	if v, err := child.Lookup("x"); err != nil || v != nil {
		t.Fatalf("null binding: %v, %v", v, err)
	}
	if err := child.Set("x", Symbol{content: "updated"}); err != nil {
		t.Fatal(err)
	}
	child.Define("x", Symbol{content: "local"})
	if v, err := root.Lookup("x"); err != nil || v != (Symbol{content: "updated"}) {
		t.Fatalf("parent binding: %v, %v", v, err)
	}
	if err := child.Set("missing", nil); err == nil {
		t.Fatal("set created an unbound name")
	}
	if _, err := child.Extend([]Expr{Symbol{content: "a"}}, nil); err == nil {
		t.Fatal("accepted missing value")
	}
	if _, err := child.Extend([]Expr{integer(1)}, []Expr{nil}); err == nil {
		t.Fatal("accepted non-symbol name")
	}
}

func TestEvalNamedLetScope(t *testing.T) {
	mustEval(t, "(let ((x 42)) (let x ((y x)) y))", "42")
	mustEval(t, "(define loop 3) (let loop ((n (+ loop 1))) (if (= n 0) 42 (loop (- n 1))))", "42")
	mustError(t, "(let loop ((unused (/ 1 0))) 7)", "division by zero")
	mustEval(t, "(define loop 1) (let loop ((n (begin (set! loop (+ loop 1)) loop))) (+ n n)) loop", "2")
	mustError(t, "(let loop ((x loop)) x)", "unbound variable")
	mustError(t, "(let loop () 1) loop", "unbound variable")
}

func TestEvalLetrec(t *testing.T) {
	mustEval(t, `(letrec ((even? (lambda (n) (if (= n 0) true (odd? (- n 1)))))
                          (odd? (lambda (n) (if (= n 0) false (even? (- n 1))))))
                  (list (even? 100) (odd? 11) (even? 3)))`, "(listof #t #t #f)")
	mustError(t, "(letrec ((x (+ y 1)) (y 41)) x)", "uninitialized variable")
	mustError(t, "(letrec ((x 1) (y x)) y)", "uninitialized variable")
	mustError(t, "(letrec ((x (/ 1 0)) (y y)) 42)", "division by zero")
	mustEval(t, "(define n 0) (letrec ((x (begin (set! n (+ n 1)) 21))) (list (+ x x) n))", "(listof 42 1)")
	mustEval(t, "(define x 7) (letrec ((x 1)) (set! x 2) x) x", "7")
	mustEval(t, "(letrec () 1 2)", "2")
	mustEval(t, "(define f (letrec ((x 42)) (lambda () x))) (f)", "42")
	mustEval(t, "(let ((letrec +)) (letrec 40 2))", "42")
	mustError(t, "(letrec ((x 1)) x) x", "unbound variable")
	mustError(t, "(define x 1) (letrec ((x x)) x)", "uninitialized variable")
	mustError(t, "(letrec ((x y) (y x)) x)", "uninitialized variable")
	mustError(t, "(letrec ((x 1) (x 2)) x)", "duplicate")
	mustError(t, "(letrec ((x 1)))", "letrec")
	mustError(t, "(letrec x 1)", "letrec")
	mustError(t, "(letrec ((x)) x)", "letrec")
	mustError(t, "(letrec ((1 2)) 3)", "letrec")
}

func TestEvalArgumentKinds(t *testing.T) {
	mustEval(t, "(define x 42) (apply list x '(x (+ 1 2)))", "(listof 42 'x (listof '+ 1 2))")
	mustEval(t, "(map (lambda (v) v) '(x (+ 1 2)))", "(listof 'x (listof '+ 1 2))")
	mustEval(t, "(cond ('x => (lambda (v) v)))", "'x")
	mustEval(t, "(define n 0) (apply list '( (set! n 1) )) n", "0")
	mustEval(t, "(defmacro literal (v) (list 'quote v)) (literal (/ 1 0))", "(listof '/ 1 0)")
}

func TestEvalFirstClassListProcedures(t *testing.T) {
	mustEval(t, "(define transform map) (transform abs '(-1 -2 -3))", "(listof 1 2 3)")
	mustEval(t, "((lambda (f) (f abs '(-1 -2))) map)", "(listof 1 2)")
	mustEval(t, "((if false map filter) number? '(x 2 3))", "(listof 2 3)")
	mustEval(t, "((car (list fold)) + 0 '(1 2 3))", "6")
	mustEval(t, "(apply map (list + '(1 2) '(3 4)))", "(listof 4 6)")
	mustEval(t, "(apply filter (list symbol? '(a 2 b)))", "(listof 'a 'b)")
	mustEval(t, "(apply fold (list + 10 '(1 2)))", "13")
	mustEval(t, "(define n 0) (define visit for-each) (visit (lambda (v) (set! n (+ n v))) '(1 2)) n", "3")
	mustEval(t, "(define m map) (let ((map +)) (m map '(1 2) '(3 4)))", "(listof 4 6)")
	mustEval(t, "(map map (list abs car) (list '(-1 -2) '((a) (b))))", "(listof (listof 1 2) (listof 'a 'b))")
	mustEval(t, "(eq? map map)", "#t")
	mustEval(t, "(symbol? map)", "#f")
	mustError(t, "(define m map) (m + '(1) '())", "length")
}

func TestEvalFirstClassApplyAndEval(t *testing.T) {
	mustEval(t, "(define run apply) (run + '(20 22))", "42")
	mustError(t, "(define run apply) (run (lambda (a b) b) (/ 1 0) '(42))", "division by zero")
	mustError(t, "(define run apply) (run + (/ 1 0) '(42))", "division by zero")
	mustEval(t, "(apply apply (list + '(1 2 3)))", "6")
	mustEval(t, "(map apply (list + *) '((2 3) (4 5)))", "(listof 5 20)")
	mustEval(t, "(define run eval) (let ((x 41)) (run '(+ x 1)))", "42")
	mustEval(t, "(let ((x 41)) (apply eval '((+ x 1))))", "42")
	mustEval(t, "(let ((x 41)) (map eval '(x (+ x 1))))", "(listof 41 42)")
	mustEval(t, "((lambda (run x) (run '(+ x 2))) eval 40)", "42")
	mustEval(t, "(let ((x 41)) (define run eval) (let ((eval +)) (run 'x)))", "41")
	mustEval(t, "(list (symbol? apply) (symbol? 'apply) (eq? eval apply))", "(listof #f #t #f)")
	mustError(t, "(define run eval) (run 1 2)", "eval expects an environment")
	mustError(t, "(define run apply) (run + 1)", "expects a list")
}

func TestEvalComputedOperators(t *testing.T) {
	mustEval(t, "(eval (list + 40 2))", "42")
	mustEval(t, "(eval (list map abs '(quote (-1 -2))))", "(listof 1 2)")
	mustEval(t, "(define add (let ((x 40)) (lambda (y) (+ x y)))) (eval (list add 2))", "42")
	mustEval(t, "(define n 0) ((begin (set! n (+ n 1)) map) abs '(-2)) n", "1")
	mustEval(t, "(let ((if +)) (if 40 2))", "42")
	mustEval(t, "(let ((apply +)) (apply 40 2))", "42")
	mustError(t, "(define bad 42) (bad 1)", "invalid procedure")
}

// Compare stack depths at the same call site with different iteration counts.
// A successful return alone would also pass with Go's growing goroutine stack.
func TestTailCallStack(t *testing.T) {
	tests := []struct{ name, program string }{
		{"begin and cond", "(let loop ((n %d)) (begin 1 (cond ((= n 0) (depth)) (else 2 (loop (- n 1))))))"},
		{"cond recipient", "(let loop ((n %d)) (cond ((= n 0) (depth)) (n => (lambda (x) (loop (- x 1))))))"},
		{"local bindings", "(let loop ((n %d)) (let ((a n)) (let* ((b a)) (letrec ((c b)) (if (= c 0) (depth) (loop (- c 1)))))))"},
		{"apply alias", "(define call apply) (let loop ((n %d)) (if (= n 0) (depth) (call loop (list (- n 1)))))"},
		{"eval alias", "(define run eval) (let loop ((n %d)) (if (= n 0) (depth) (run '(loop (- n 1)))))"},
		{"macro", "(defmacro again (x) (list 'loop x)) (let loop ((n %d)) (if (= n 0) (depth) (again (- n 1))))"},
		{"computed operator", "(let loop ((n %d)) (if (= n 0) (depth) ((if true loop +) (- n 1))))"},
		{"and", "(let loop ((n %d)) (if (= n 0) (begin (depth) true) (and true (loop (- n 1)))))"},
		{"or", "(let loop ((n %d)) (if (= n 0) (begin (depth) true) (or false (loop (- n 1)))))"},
		{"named let", "(let loop ((n %d)) (if (= n 0) (depth) (loop (- n 1))))"},
		{"mutual", `(letrec ((a (lambda (n) (if (= n 0) (depth) (b (- n 1)))))
                            (b (lambda (n) (if (= n 0) (depth) (a (- n 1))))))
                    (a %d))`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			measure := func(n int) int {
				t.Helper()
				env, err := InitEnvironment()
				if err != nil {
					t.Fatal(err)
				}
				depth := 0
				env.Define("depth", Action{name: "depth", f: func([]Expr) (Expr, error) {
					depth = runtime.Callers(0, make([]uintptr, 4096))
					return integer(42), nil
				}})
				result, err := EvalSequence(parseSequence(t, fmt.Sprintf(tt.program, n)), env)
				if err != nil || (Print(result) != "42" && Print(result) != "#t") || depth == 0 {
					t.Fatalf("depth %d: result %v, error %v", depth, result, err)
				}
				return depth
			}
			shallow, deep := measure(4), measure(256)
			t.Logf("Go frames at 4 and 256 iterations: %d, %d", shallow, deep)
			if deep > shallow+8 {
				t.Errorf("tail calls grew the stack by %d frames", deep-shallow)
			}
		})
	}
}

func TestTailBooleanResults(t *testing.T) {
	mustEval(t, "(let loop ((n 500)) (if (= n 0) 0 (and true (or false (loop (- n 1))))))", "0")
	mustEval(t, "(define (id x) x) (and true (id 7))", "7")
	mustEval(t, "(or false (and true (or 1 (/ 1 0))))", "1")
	mustError(t, "(or false (and true (/ 1 0)))", "division by zero")
	mustEval(t, "((and true (lambda (x) x)) 42)", "42")
}

func TestTailCallResults(t *testing.T) {
	mustEval(t, "(let loop ((n 10000) (acc 0)) acc (if (= n 0) acc (loop (- n 1) (+ acc n))))", "50005000")
	mustEval(t, "(let loop ((n 1000) (unused 1)) (if (= n 0) 42 (loop (- n 1) (+ unused 1))))", "42")
	mustError(t, "(let loop ((n 1000) (unused 1)) (if (= n 0) 42 (loop (- n 1) (/ 1 0))))", "division by zero")
	mustError(t, "(let loop ((n 1000)) (if (= n 0) (/ 1 0) (loop (- n 1))))", "division by zero")
	// An escaped closure must still see the binding from the previous iteration.
	mustEval(t, "(let loop ((n 5) (get (lambda () 0))) (if (= n 0) (get) (loop (- n 1) (lambda () n))))", "1")
	// Non-tail calls still have work to do after the nested evaluation returns.
	mustEval(t, "(let loop ((n 20)) (if (= n 0) 0 (+ n (loop (- n 1)))))", "210")
}

func TestEvalVectors(t *testing.T) {
	mustEval(t, "#(1 2 #(3))", "#(1 2 #(3))")
	mustEval(t, "(vector (+ 1 2) 4)", "#(3 4)")
	mustEval(t, "(define v (make-vector 3 0)) (define w v) (vector-set! w 1 42) v", "#(0 42 0)")
	mustEval(t, "(define v (vector 1 2 3)) (define c (vector-copy v 1 3)) (vector-set! v 2 0) c", "#(2 3)")
	mustEval(t, "(vector-map + #(1 2) #(3 4))", "#(4 6)")
	mustEval(t, "(define n 0) (vector-for-each (lambda (x) (set! n (+ n x))) #(1 2)) n", "3")
	mustEval(t, "(vector (vector? #()) (vector-length #(1 2)) (vector-ref #(3) 0))", "#(#t 2 3)")
	mustError(t, "(vector-map + #() #(1))", "length")
	mustError(t, "(vector-set! #() 0 3)", "index")
	mustError(t, "(vector-ref #(1) -1)", "index")
	mustError(t, "(define v (vector 1)) (vector-set! v 0 v) v", "cyclic")
}

func TestEvalPairs(t *testing.T) {
	mustEval(t, "(list (null? null) (eq? '() null) (pair? null) (list? null) (null? (display)))", "(listof #t #t #f #t #f)")
	mustEval(t, "(list (pair? '(1 . 2)) (list? '(1 . 2)) (list? #(1)) (pair? #(1)))", "(listof #t #f #f #f)")
	mustEval(t, "(cons 1 2)", "(1 . 2)")
	mustEval(t, "'(1 2 . 3)", "(1 2 . 3)")
	mustEval(t, "'(1 . (2 . ()))", "(listof 1 2)")
	mustEval(t, "(cdar '((1 . 2)))", "2")
	mustEval(t, "(define xs (list 2 3)) (define ys (cons 1 xs)) (set-car! xs 4) (list (eq? xs (cdr ys)) (eq? xs (list-tail ys 1)) ys)", "(listof #t #t (listof 1 4 3))")
	mustEval(t, "(define xs (list 1 2)) (set-cdr! xs 3) xs", "(1 . 3)")
	mustEval(t, "(define p (cons 1 2)) (set-cdr! p null) (list? p)", "#t")
	mustError(t, "(cons 1 (/ 1 0))", "zero")
	mustError(t, "(set-car! null 1)", "pair")
	for _, code := range []string{"(length '(1 . 2))", "(apply + '(1 . 2))", "(map + '(1 . 2))", "(eval '(+ 1 . 2))", "(list-ref '(1 . 2) 0)"} {
		mustError(t, code, "list")
	}
}

func TestEvalPairCycles(t *testing.T) {
	const cycle = "(define xs (list 1 2 3)) (set-cdr! (cddr xs) (cdr xs)) "
	mustEval(t, cycle+"(list? xs)", "#f")
	mustEval(t, cycle+"(cadddr xs)", "2")
	for _, expr := range []string{"xs", "(length xs)", "(eval xs)"} {
		mustError(t, cycle+expr, "cyclic")
	}
	mustError(t, "(define xs (list 1)) (set-car! xs xs) (eval xs)", "cyclic")
	mustError(t, "(define v (vector 0)) (vector-set! v 0 (cons v 2)) v", "cyclic")
}

func TestParseInvalidDots(t *testing.T) {
	for _, code := range []string{".", "'(. 1)", "'(1 .)", "'(1 .", "'(1 . 2 3)", "'(1 . . 2)", "#(1 . 2)", "'(1 .foo)"} {
		l := Lexer{input: code}
		p := Parser{tokens: l.GetToken()}
		if _, err := p.ParseSequence(); err == nil {
			t.Errorf("accepted invalid dot in %q", code)
		}
	}
}

func TestEvalPairSyntax(t *testing.T) {
	mustEval(t, "(define (sum . args) (apply + args)) (sum 1 2 3)", "6")
	mustEval(t, "((lambda xs (length xs)) 1 2 3)", "3")
	mustError(t, "((lambda xs (length xs)) (/ 1 0))", "division by zero")
	mustEval(t, "((lambda (x . xs) (car xs)) 0 42 99)", "42")
	mustEval(t, "(defmacro call (f . args) (cons f args)) (call + 20 22)", "42")
	mustEval(t, "(define code '(+ 1 2)) (set-car! (cdr code) 40) (eval code)", "42")
	mustEval(t, "`(1 ,@'(2 3) . ,(+ 2 2))", "(1 2 3 . 4)")
	mustEval(t, "`#(1 ,(+ 1 1) ,@'(3 4))", "#(1 2 3 4)")
	mustError(t, "`(1 . ,@'(2))", "splicing")
	mustError(t, "(lambda (a . 1) a)", "symbol")
}

func TestEvalSequenceConversions(t *testing.T) {
	mustEval(t, "(vector->list #())", "(listof)")
	mustEval(t, "(list->vector null)", "#()")
	mustEval(t, "(define xs (list 1 2)) (define v (list->vector xs)) (set-car! xs 3) (vector-set! v 1 4) (list xs v)", "(listof (listof 3 2) #(1 4))")
	mustEval(t, "(define v (vector 1 2)) (define xs (vector->list v)) (vector-set! v 0 3) (list-set! xs 1 4) (list xs v)", "(listof (listof 1 4) #(3 2))")
	mustEval(t, "(define p (cons 1 2)) (eq? p (car (vector->list (list->vector (list p)))))", "#t")
	mustEval(t, "((lambda xs (vector-ref (list->vector xs) 1)) 0 42)", "42")
	mustEval(t, "(eval (vector->list #(+ 40 2)))", "42")
	mustError(t, "(list->vector '(1 . 2))", "proper list")
	mustError(t, "(define xs (list 1)) (set-cdr! xs xs) (list->vector xs)", "cyclic")
	mustError(t, "(vector->list '(1))", "vector")
	mustError(t, "(vector->list #() 1)", "vector")
	mustError(t, "(list->vector)", "list")
}

func TestEvalMacroInspection(t *testing.T) {
	const defs = "(defmacro inc (x) `(+ ,x 1)) (defmacro next (x) `(inc ,x)) "
	mustEval(t, defs+"(macroexpand-1 '(next 4))", "(listof 'inc 4)")
	mustEval(t, defs+"(macroexpand '(next 4))", "(listof '+ 4 1)")
	mustEval(t, defs+"(macroexpand '(+ (inc 4) 1))", "(listof '+ (listof 'inc 4) 1)")
	mustEval(t, defs+"(eval (macroexpand '(next 4)))", "5")
	mustEval(t, defs+"(let ((inc 99)) (macroexpand '(inc x)))", "(listof 'inc 'x)")
	mustEval(t, defs+"(macroexpand '((/ 1 0) x))", "(listof (listof '/ 1 0) 'x)")
	mustEval(t, "(defmacro bad () (/ 1 0)) (if false (bad) 42)", "42")
	mustEval(t, "(defmacro later () '(/ 1 0)) (macroexpand '(later))", "(listof '/ 1 0)")
	mustError(t, "(macroexpand-1)", "one argument")
	mustError(t, "(defmacro a () '(b)) (defmacro b () (/ 1 0)) (a)", "a -> b")
}

func TestEvalMacroLimits(t *testing.T) {
	const defs = "(defmacro a () '(b)) (defmacro b () '(a)) "
	mustEval(t, defs+"(macroexpand-1 '(a))", "(listof 'b)")
	mustError(t, defs+"(a)", "macro expansion limit")
	mustError(t, defs+"(macroexpand '(a))", "macro expansion limit")
	mustError(t, "(defmacro a () (a)) (a)", "macro expansion limit")
	mustEval(t, "(defmacro again (x) `(loop ,x)) (define (loop n) (if (= n 0) 42 (again (- n 1)))) (loop 2000)", "42")
}

func TestEvalGensym(t *testing.T) {
	mustEval(t, "(symbol? (gensym))", "#t")
	mustEval(t, "(eq? (gensym) (gensym))", "#f")
	mustEval(t, "(let ((g (gensym))) (eq? g g))", "#t")
	mustEval(t, "(defmacro swap! (a b) (let ((g (gensym))) `(let ((,g ,a)) (begin ,g (set! ,a ,b) (set! ,b ,g))))) (define g 10) (define x 20) (swap! g x) (list g x)", "(listof 20 10)")
	mustError(t, "(gensym 1)", "gensym")
}

func TestEvalMacroExpandAll(t *testing.T) {
	const defs = "(defmacro m (x) `(+ ,x 1)) "
	for _, tc := range []struct{ name, src, want string }{
		{"nested", "(m (m 1))", "(listof '+ (listof '+ 1 1) 1)"},
		{"quote", "'(m 1)", "(listof 'quote (listof 'm 1))"},
		{"lambda", "(lambda (m . xs) (m xs))", "(listof 'lambda ('m . 'xs) (listof 'm 'xs))"},
		{"parallel", "(let ((m (m 1))) (m 2))", "(listof 'let (listof (listof 'm (listof '+ 1 1))) (listof 'm 2))"},
		{"sequential", "(let* ((m 1) (x (m 2))) x)", "(listof 'let* (listof (listof 'm 1) (listof 'x (listof 'm 2))) 'x)"},
		{"recursive", "(letrec ((m (m 1))) (m 2))", "(listof 'letrec (listof (listof 'm (listof 'm 1))) (listof 'm 2))"},
		{"named", "(let m ((x (m 1))) (m x))", "(listof 'let 'm (listof (listof 'x (listof '+ 1 1))) (listof 'm 'x))"},
		{"local definition", "(begin (define (m x) x) (m 2))", "(listof 'begin (listof 'define (listof 'm 'x) 'x) (listof 'm 2))"},
		{"cond", "(cond (m (m 1)))", "(listof 'cond (listof 'm (listof '+ 1 1)))"},
		{"quasiquote", "`#((m 1) ,(m 2) `,(m 3))", "(listof 'quasiquote #((listof 'm 1) (listof 'unquote (listof '+ 2 1)) (listof 'quasiquote (listof 'unquote (listof 'm 3)))))"},
	} {
		t.Run(tc.name, func(t *testing.T) { mustEval(t, defs+"(macroexpand-all '"+tc.src+")", tc.want) })
	}
	mustEval(t, defs+"(macroexpand-all '(begin (define m 1) (m 2))) (m 41)", "42")
	mustError(t, "(defmacro m () '(+ (m) 1)) (macroexpand-all '(m))", "limit")
	mustError(t, "(define xs (list 1)) (set-car! xs xs) (macroexpand-all xs)", "cyclic")
	mustError(t, "(macroexpand-all '(let))", "missing body")
}

func TestEvalLibraryEnvironment(t *testing.T) {
	mustEval(t, "(define eq? (lambda (a b) false)) (boolean? true)", "#t")
	mustEval(t, "(define identity 7) identity", "7")
	mustEval(t, "(identity 42)", "42")
	for _, src := range []string{"1 (", "1 missing"} {
		err := LoadForms(NewEnvironment(nil), "bad.scm", src)
		if err == nil || !strings.Contains(err.Error(), "bad.scm form 2") {
			t.Fatalf("loadForms: %v", err)
		}
	}
}

func TestEvalLibraryBase(t *testing.T) {
	mustEval(t, "(list (procedure? +) (procedure? map) (procedure? identity) (procedure? 'x))", "(listof #t #t #t #f)")
	mustEval(t, "(eqv? 2/4 1/2)", "#t")
	mustEval(t, "(equal? '(1 . #(2 (3))) '(1 . #(2 (3))))", "#t")
	mustEval(t, "(eqv? (list 1) (list 1))", "#f")
	const cycle = "(define x (list 1)) (define y (list 1)) (set-cdr! x x) (set-cdr! y y) "
	mustEval(t, cycle+"(equal? x y)", "#t")
	mustEval(t, cycle+"(set-car! y 2) (equal? x y)", "#f")
	mustEval(t, "(define v (vector 1 2)) (vector-fill! v 42) v", "#(42 42)")
	mustError(t, "(vector-fill! 1 2)", "vector")
}

func TestEvalLibraryLists(t *testing.T) {
	mustEval(t, "(append)", "(listof)")
	mustEval(t, "(append '(1 2) '(3) 4)", "(1 2 3 . 4)")
	mustEval(t, "(define x (list 3)) (eq? (cddr (append '(1 2) x)) x)", "#t")
	mustEval(t, "(define x (list 1 2)) (eq? (memq 2 x) (cdr x))", "#t")
	mustEval(t, "(memv 2/4 '(0 1/2 2))", "(listof 1/2 2)")
	mustEval(t, "(member '(1) '((1) (2)))", "(listof (listof 1) (listof 2))")
	mustEval(t, "(assq 'x '((x . 42)))", "('x . 42)")
	mustEval(t, "(assv 9 '((1 . 2)))", "#f")
	mustEval(t, "(cdr (assoc '(1) '(((1) . 42))))", "42")
	mustError(t, "(append 1 '(2))", "list")
	mustError(t, "(define xs (list 1)) (set-cdr! xs xs) (member 2 xs)", "finite")
}

func TestEvalLibraryFunctions(t *testing.T) {
	mustEval(t, "(fold-right cons null '(1 2 3))", "(listof 1 2 3)")
	mustEval(t, "(fold-left - 10 '(2 3))", "5")
	mustEval(t, "(reduce + '(1 2 3))", "6")
	mustEval(t, "((compose abs -) 1 4)", "3")
	mustEval(t, "(((curry -) 10) 3)", "7")
	mustEval(t, "((flip -) 2 5)", "3")
	mustEval(t, "((partial + 10 20) 12)", "42")
	mustError(t, "(reduce + null)", "nonempty")
}

func TestEvalLibraryNumbers(t *testing.T) {
	mustEval(t, "(integer? (+ 1/2 1/2))", "#t")
	mustEval(t, "(list (gcd) (lcm) (gcd -12 18 24) (lcm 0 0) (lcm -6 4))", "(listof 0 1 6 0 12)")
	mustEval(t, "(list (quotient -13 4) (modulo -13 4) (remainder -13 4) (modulo 13 -4))", "(listof -3 3 -1 -3)")
	mustEval(t, "(list (min 5 -1 2) (max 2 4 1) (even? -4) (odd? 3) (negative? -1) (positive? 1))", "(listof -1 4 #t #t #t #t)")
	mustEval(t, "(list (integer? 1/3) (rational? 1/3) (complex? 3) (real? (c 1 2)))", "(listof #f #t #t #f)")
	mustError(t, "(quotient 1 0)", "zero")
	mustError(t, "(gcd 1/2 2)", "integer")
}

func TestEvalLibraryCase(t *testing.T) {
	mustEval(t, "(case (* 2 3) ((2 3 5 7) 'prime) ((1 4 6 8 9) 'composite) (else 'unknown))", "'composite")
	mustEval(t, "(define n 0) (case (begin (set! n (+ n 1)) n) ((2) (/ 1 0)) ((1) n) (else 9))", "1")
	mustEval(t, "(let ((tmp 42) (memv 0)) (case 'x ((x) 0 tmp)))", "42")
	mustError(t, "(case (/ 1 0) (else 1))", "zero")
	mustError(t, "(case 1 (1 2))", "datum")
	mustError(t, "(case 1 (else 1) ((1) 2))", "else")
}

func TestEvalLibraryDo(t *testing.T) {
	mustEval(t, "(do ((i 0 (+ i 1)) (sum 0 (+ sum i))) ((> i 100) sum))", "5050")
	mustEval(t, "(do ((x 1 y) (y 2 x) (i 0 (+ i 1))) ((= i 3) (list x y)))", "(listof 2 1)")
	mustEval(t, "(define x 0) (do () ((= x 4) 1 x) (set! x (+ x 1)))", "4")
	mustEval(t, "(do ((loop 42) (list 1) (apply 2)) (true loop))", "42")
	mustEval(t, "(do ((i 0 (+ i 1))) ((= i 10000) i))", "10000")
	mustEval(t, "(do () (true))", "#f")
	mustError(t, "(do ((x (/ 1 0))) (true 42))", "zero")
	mustError(t, "(do ((x 1) (x 2)) (true))", "duplicate")
	mustError(t, "(do ((x)) (true))", "do")
	mustError(t, "(do () ())", "termination")
}

func TestEvalSchemeBooleans(t *testing.T) {
	mustEval(t, "(list #T #f true false (symbol? #t) (boolean? 'false) (boolean? #F))", "(listof #t #f #t #f #f #f #t)")
	mustEval(t, "(list (and) (or) (if 0 1 2) (if null 3 4) (not 'false) (not #f))", "(listof #t #f 1 3 #f #t)")
	mustEval(t, "(or '() (/ 1 0))", "(listof)")
	mustEval(t, "(and 0 '() 'ok)", "'ok")
	mustEval(t, "(filter identity '(0 #f () 1))", "(listof 0 (listof) 1)")
}

func TestEvalCharacters(t *testing.T) {
	mustEval(t, "(list #\\a #\\界 #\\Space #\\newline #\\))", "(listof #\\a #\\界 #\\space #\\newline #\\))")
	mustEval(t, "(list (char? #\\a) (char-alphabetic? #\\汉) (char-numeric? #\\9) (char-whitespace? #\\tab) (char-upper-case? #\\A) (char-lower-case? #\\z))", "(listof #t #t #t #t #t #t)")
	mustEval(t, "(list (char-ci=? #\\a #\\A) (char<? #\\a #\\b) (char-ci>=? #\\Z #\\a) (char-downcase #\\A) (char-upcase #\\é))", "(listof #t #t #t #\\a #\\É)")
	mustEval(t, "(integer->char (char->integer #\\😀))", "#\\😀")
	mustError(t, "(integer->char 55296)", "Unicode")
	mustError(t, "(integer->char 1114112)", "Unicode")
	mustError(t, "(char=? 1 2)", "char")
}

func TestEvalStrings(t *testing.T) {
	mustEval(t, "(string-length \"中😀a\")", "3")
	mustEval(t, "(string-ref \"中😀a\" 1)", "#\\😀")
	mustEval(t, "(define s \"hello\") (define alias s) (string-set! alias 0 #\\H) s", "Hello")
	mustEval(t, "(define s \"中文😀\") (define c (substring s 1 3)) (string-fill! s #\\x) c", "文😀")
	mustEval(t, "(define s (make-string 3 #\\a)) (define c (string-copy s)) (string-fill! c #\\b) (string-append s c)", "aaabbb")
	mustEval(t, "(list->string (string->list (string #\\a #\\界)))", "a界")
	mustEval(t, "(list (string-ci=? \"Ab\" \"aB\") (string>? \"aa\" \"a\") (string-ci<=? \"x\" \"X\"))", "(listof #t #t #t)")
	mustEval(t, "(define s \"same\") (define c (string-copy s)) (list (eq? s c) (eqv? s c) (equal? (list s) (list c)))", "(listof #f #f #t)")
	mustEval(t, "(string-append (string) (substring \"a\" 1 1))", "")
	mustError(t, "(string-set! \"\" 0 #\\a)", "index")
	mustError(t, "(string-set! \"x\" 0 3)", "character")
	mustError(t, "(substring \"hello\" 4 2)", "index")
	mustError(t, "(make-string -1)", "length")
	mustError(t, "(list->string '(1))", "character")
}

func TestEvalSymbolConversions(t *testing.T) {
	mustEval(t, "(eq? (string->symbol (symbol->string 'hello)) 'hello)", "#t")
	mustEval(t, "(define s \"abc\") (define sym (string->symbol s)) (string-fill! s #\\x) sym", "'abc")
	mustEval(t, "(define g (gensym)) (eq? g (string->symbol (symbol->string g)))", "#f")
	mustError(t, "(string->symbol (string (integer->char 0)))", "reserved")
}

func TestEvalWriteAndDisplay(t *testing.T) {
	var buf strings.Builder
	old := output
	output = &buf
	t.Cleanup(func() { output = old })
	mustEval(t, "(write '(a \"中\\n\\\"\" #\\space () #(1 #t) (b . 2)))", "")
	want := "(a \"中\\n\\\"\" #\\space () #(1 #t) (b . 2))"
	if buf.String() != want {
		t.Fatalf("write = %q, want %q", buf.String(), want)
	}
	buf.Reset()
	mustEval(t, "(display '(a \"b\" #\\c)) (write-char #\\newline)", "")
	if buf.String() != "(a b c)\n" {
		t.Fatalf("display = %q", buf.String())
	}
	mustError(t, "(write-char 1)", "character")
	mustError(t, "(write 1 2)", "expects 1")
	mustError(t, "(define x (list 1)) (set-cdr! x x) (write x)", "cyclic")
}

func TestParseWrittenValues(t *testing.T) {
	for _, src := range []string{"(a \"中\\n\\\"\" #\\space () #(1 #t) (b . 2))", "(#\\( #\\) #\\; #\\😀 #\\newline #\\\\)", "(|x y| |a\\|b| |1| || |#t| |汉字|)"} {
		v := parseExpr(t, src)
		text, err := render(v, writeMode)
		if err != nil {
			t.Fatal(err)
		}
		forms := parseSequence(t, text)
		if len(forms) != 1 {
			t.Fatalf("write %q produced %d expressions", text, len(forms))
		}
		if ok, err := run(compareStep(v, forms[0])); err != nil || ok != Boolean(true) {
			t.Fatalf("round trip %q via %q: %v", src, text, err)
		}
	}
}

func TestEvalDistinctPrintedKeys(t *testing.T) {
	mustEval(t, "(define h (make-hash)) (hash-set! h #t 1) (hash-set! h \"#t\" 2) (hash-set! h '|#t| 3) (list (hash-ref h #t) (hash-ref h \"#t\") (hash-ref h '|#t|))", "(listof 1 2 3)")
	mustEval(t, "(let ((false 1)) (do () (#t)))", "#f")
}

func TestEvalNumericTower(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"large addition", "(+ 9223372036854775807 1)", "9223372036854775808"},
		{"large power", "(expt 2 128)", "340282366920938463463374607431768211456"},
		{"exact cancellation", "(/ (+ (expt 10 90) 1) (+ (expt 10 90) 1))", "1"},
		{"large denominator", "(+ 1/100000000000000000000 2/100000000000000000000)", "3/100000000000000000000"},
		{"negative power", "(expt 2/3 -4)", "81/16"},
		{"float power", "(pow -2 3.0)", "-8.0"},
		{"identity", "(list (*) (/ 4) (/ 8 2 2) (- 10 1 2))", "(listof 1 1/4 2 7)"},
		{"inexact integers", "(list (integer? 3.0) (exact? 3.0) (inexact? 1/2) (+ 1.0 1))", "(listof #t #f #f 2.0)"},
		{"precision", "(list (= 1 1.0) (eqv? 1 1.0) (< 9007199254740992.0 9007199254740993) (= 9007199254740993 9007199254740992.0))", "(listof #t #f #t #f)"},
		{"comparison chain", "(list (<= 1 2 2 3) (> 4 3 5) (= 1 1.0 1/1))", "(listof #t #f #t)"},
		{"tiny real", "(list (zero? 1e-10) (integer? 1.000001) (real? 1+1e-10i))", "(listof #f #f #f)"},
		{"fraction parts", "(list (numerator -6/8) (denominator -6/8) (denominator 0.5))", "(listof -3 4 2.0)"},
		{"rounding", "(list (round 5/2) (round -7/2) (floor -1/3) (ceiling 1/3) (truncate -1.5))", "(listof 2 -4 -1 1 -1.0)"},
		{"interval", "(list (rationalize 3/10 1/10) (rationalize -3/10 1/10) (rationalize 1 2))", "(listof 1/3 -1/3 0)"},
		{"coercions", "(list (exact->inexact 1/2) (inexact->exact 0.125) (inexact->exact 0.1))", "(listof 0.5 1/8 3602879701896397/36028797018963968)"},
		{"integer operators", "(list (modulo -100000000000000000001 10) (quotient 7.0 2) (gcd 4 0.0) (lcm 0 2.0) (max 3.0 4))", "(listof 9 3.0 4.0 0.0 4.0)"},
		{"exact roots", "(list (sqrt 4/9) (sqrt -4) (sqrt (expt 10 80)))", "(listof 2/3 0+2i 10000000000000000000000000000000000000000)"},
		{"complex", "(list (* +i -i) (/ 1 1+1i) (real-part 1/2-3/4i) (imag-part 1/2-3/4i) (magnitude 3+4i))", "(listof 1 1/2-1/2i 1/2 -3/4 5)"},
		{"transcendental", "(list (sin 0) (cos 0) (tan 0) (asin 0) (acos 1) (atan 0 1) (log 1) (exp 0))", "(listof 0.0 1.0 0.0 0.0 0.0 0.0 0.0 1.0)"},
		{"polar", "(list (make-polar 2 0) (angle 1) (make-rectangular 3 4) (complex? (sin 1+2i)))", "(listof 2.0 0.0 3+4i #t)"},
	} {
		t.Run(tc.name, func(t *testing.T) { mustEval(t, tc.src, tc.want) })
	}
	mustError(t, "(/ 2 0.0)", "zero")
	mustError(t, "(log 0)", "non-finite")
	mustError(t, "(vector-ref #(1) 18446744073709551616)", "index")
	mustError(t, "(floor +i)", "real")
}

func TestEvalNumberConversions(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"radix literals", "(list #b1010 #o77 #d123 #xFF #x-10/20)", "(listof 10 63 123 255 -1/2)"},
		{"exactness prefixes", "(list #e0.125 #e1e-3 #i1/4 #i#x10 #b#e101)", "(listof 1/8 1/1000 0.25 16.0 5)"},
		{"decimal syntax", "(list .2 -.5 2. 1d2 5s-1 12## 1.2##)", "(listof 0.2 -0.5 2.0 100.0 0.5 1200.0 1.2)"},
		{"complex syntax", "(list +i -i 2+i #x1e-2i 1e-2+3e-3i 2@0)", "(listof 0+1i 0-1i 2+1i 30-2i 0.01+0.003i 2.0)"},
		{"parse string", "(list (string->number \"ff\" 16) (string->number \"1010\" 2) (string->number \"#o17\") (string->number \"#e0.1\"))", "(listof 255 10 15 1/10)"},
		{"format string", "(list (number->string 255 16) (number->string 5/2 2) (number->string -15 8))", "(listof ff 101/10 -17)"},
		{"integer-valued decimal", "(number->string 3.0)", "3.0"},
		{"dot vs tail", "'(1 .2 . 3)", "(1 0.2 . 3)"},
	} {
		t.Run(tc.name, func(t *testing.T) { mustEval(t, tc.src, tc.want) })
	}
	for _, src := range []string{"", " ", "#i#e1", "#b2", "#x#d2", "#x", "1/0", "1/", "1.2.3", "3e", "1#2", "1e#", "3+4", "1++i", "1@2@3", "1/2/3", "1e10000"} {
		t.Run("invalid "+src, func(t *testing.T) { mustEval(t, fmt.Sprintf("(string->number %q)", src), "#f") })
	}
	mustError(t, "(number->string 3.0 16)", "exact")
	mustError(t, "(string->number \"10\" 3)", "radix")
	mustError(t, "(number->string 'x)", "number")
}

func TestParseNumberRoundTrip(t *testing.T) {
	for _, src := range []string{"0", "-123456789012345678901234567890", "1/7", "-1/3+4/5i", "1.0", "3e-90", "1e+20-2e-8i", "-2.0+3.0i", "5e-324"} {
		t.Run(src, func(t *testing.T) {
			n := parseExpr(t, src).(Number)
			if got := parseExpr(t, n.Print()); !sameObject(n, got) {
				t.Fatalf("%s read back as %s", src, Print(got))
			}
			if n.exact() {
				for _, base := range []int{2, 8, 10, 16} {
					got, err := parseNumber(n.text(base), base)
					if err != nil || !sameObject(n, got) {
						t.Fatalf("%s in base %d: %v", src, base, err)
					}
				}
			}
		})
	}
}

func TestEvalExactComplexRoots(t *testing.T) {
	mustEval(t, "(list (sqrt 3+4i) (sqrt -3-4i) (expt -1 1/2) (expt 9/16 1/2))", "(listof 2+1i 1-2i 0+1i 3/4)")
	mustEval(t, "(exact? (sqrt 1+i))", "#f")
}

func TestEvalPromises(t *testing.T) {
	mustEval(t, "(delay (/ 1 0))", "#<promise>")
	mustEval(t, "(define p (delay (/ 1 0))) (list (promise? p) (promise? 42) p (eq? p p) (eq? p (delay 42)))", "(listof #t #f #<promise> #t #f)")
	mustEval(t, "(define n 0) (define p (delay (begin (set! n (+ n 1)) n))) (list n (force p) (apply force (list p)) n)", "(listof 0 1 1 1)")
	mustEval(t, "(define x 1) (define p (delay x)) (set! x 2) (let ((x 3)) (force p)) (set! x 4) (force p)", "2")
	mustEval(t, "(define p (delay (delay 42))) (list (promise? (force p)) (force (force p)))", "(listof #t 42)")
	mustEval(t, "(let ((delay identity)) (delay 42))", "42")
	mustEval(t, "(map force (list (delay 'x) (delay '(1 2))))", "(listof 'x (listof 1 2))")
	mustError(t, "(delay)", "one expression")
	mustError(t, "(delay 1 2)", "one expression")
	mustError(t, "(force 1)", "promise")
	mustError(t, "(define p (delay (force p))) (force p)", "cyclic promise")
	mustError(t, "(letrec ((p (delay (force q))) (q (delay (force p)))) (force p))", "cyclic promise")
}

func TestEvalPromiseFailureCached(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	_, err = EvalSequence(parseSequence(t, "(define n 0) (define p (delay (begin (set! n (+ n 1)) (/ 1 0))))"), env)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := Eval(parseExpr(t, "(force p)"), env); err == nil || !strings.Contains(err.Error(), "division by zero") {
			t.Fatalf("force: %v", err)
		}
	}
	if n, err := actualValue(Symbol{content: "n"}, env); err != nil || Print(n) != "1" {
		t.Fatalf("expected one attempt, got %v (%v)", n, err)
	}
}

func TestEvalStreams(t *testing.T) {
	for _, tc := range []struct{ name, src, want string }{
		{"representation", "(define s (stream-cons 1 null)) (list (pair? s) (promise? (cdr s)) (stream? s) (stream? null) (stream? '(1)) (stream-null? (stream-cdr s)))", "(listof #t #t #t #t #f #t)"},
		{"finite", "(stream->list (list->stream '(a (1 2) #f)))", "(listof 'a (listof 1 2) #f)"},
		{"short input", "(stream-take (stream 1 2) 5)", "(listof 1 2)"},
		{"drop", "(stream-take (stream-drop (integers-from 10) 3) 2)", "(listof 13 14)"},
		{"past end", "(stream-drop (stream 1) 2)", "(listof)"},
		{"map", "(stream-take (stream-map (lambda (x) (* x x)) (integers-from 1)) 5)", "(listof 1 4 9 16 25)"},
		{"zip", "(stream->list (stream-map + (stream 1 2) (integers-from 10)))", "(listof 11 13)"},
		{"filter", "(stream-take (stream-filter even? (integers-from 1)) 4)", "(listof 2 4 6 8)"},
		{"append", "(stream->list (stream-append (stream 1) empty-stream (stream 2 3)))", "(listof 1 2 3)"},
		{"iterate", "(stream-ref (stream-iterate (lambda (x) (* 2 x)) 1) 10)", "1024"},
		{"fold", "(stream-fold + 0 (stream 1 2 3))", "6"},
		{"for each", "(define n 0) (stream-for-each (lambda (x) (set! n (+ (* n 10) x))) (stream 1 2 3)) n", "123"},
		{"self reference", "(define ones (stream-cons 1 ones)) (stream-take ones 4)", "(listof 1 1 1 1)"},
		{"fibonacci", "(define fibs (stream-cons 0 (stream-cons 1 (stream-map + fibs (stream-cdr fibs))))) (stream-take fibs 10)", "(listof 0 1 1 2 3 5 8 13 21 34)"},
		{"long skip", "(stream-ref (integers-from 0) 10000)", "10000"},
	} {
		t.Run(tc.name, func(t *testing.T) { mustEval(t, tc.src, tc.want) })
	}
}

func TestEvalStreamDemand(t *testing.T) {
	mustError(t, "(stream-take (/ 1 0) 0)", "zero")
	mustEval(t, "(stream-take (stream-cons 1 (/ 1 0)) 1)", "(listof 1)")
	mustEval(t, "(stream-take (stream-cons 1 (stream-cons 2 (/ 1 0))) 2)", "(listof 1 2)")
	mustEval(t, "(stream-take (stream-append (integers-from 1) (stream-cons 99 (/ 1 0))) 3)", "(listof 1 2 3)")
	mustEval(t, "(stream->list (stream-map + (stream 1) (stream-cons 2 (/ 1 0))))", "(listof 3)")
	mustEval(t, "(define n 0) (define s (stream-cons 1 (begin (set! n (+ n 1)) (stream 2)))) (list (stream-car s) n (eq? (stream-cdr s) (stream-cdr s)) n)", "(listof 1 0 #t 1)")
	mustEval(t, "(define n 0) (define s (stream-map (lambda (x) (set! n (+ n 1)) x) (integers-from 0))) (list n (stream-ref s 4) (stream-ref s 2) n)", "(listof 1 4 2 5)")
	mustError(t, "(stream-cons (/ 1 0) null)", "zero")
	mustError(t, "(stream-cdr (stream-cons 1 2))", "tail")
	mustError(t, "(stream-car null)", "nonempty")
	mustError(t, "(stream-ref (stream 1) 1)", "bounds")
	mustError(t, "(stream-take (integers-from 1) -1)", "index")
	mustError(t, "(stream-drop null 1/2)", "index")
	mustError(t, "(stream-append '(1 2))", "expects streams")
}

func TestEvalEnvironmentObjects(t *testing.T) {
	mustEval(t, "(define x 40) (let ((x 1)) (list (eval 'x) (eval 'x (interaction-environment))))", "(listof 1 40)")
	mustEval(t, "(define e (scheme-report-environment 5)) (eval '(define x 40) e) (apply eval (list '(+ x 2) e))", "42")
	mustEval(t, "(define e (null-environment 5)) (eval '((lambda (x) (if #t x 1)) 42) e)", "42")
	mustEval(t, "(define + 1) (eval '(gcd 42 84) (scheme-report-environment 5))", "42")
	mustEval(t, "(environment? (interaction-environment))", "#t")
	mustError(t, "(eval '(+ 1 2) (null-environment 5))", "unbound")
	mustError(t, "(eval '(define x 1) (scheme-report-environment 5)) x", "unbound")
	mustError(t, "(scheme-report-environment 4)", "version")
	mustError(t, "(eval 1 2 3)", "eval")
}

func TestEvalFilePorts(t *testing.T) {
	path := fmt.Sprintf("%q", t.TempDir()+"/data")
	code := "(define path " + path + ") " +
		"(define out (open-output-file path)) (write '(a \"中文\" #(1 2) (3 . 4)) out) (newline out) (write-char #\\😀 out) (display \" 42\" out) (close-output-port out) " +
		"(define in (open-input-file path)) (define result (list (output-port? out) (input-port? in) (char-ready? in) (read in) (read-char in) (peek-char in) (read-char in) (read in) (eof-object? (peek-char in)) (eof-object? (read in)))) (close-input-port in) result"
	mustEval(t, code, "(listof #t #t #t (listof 'a 中文 #(1 2) (3 . 4)) #\\newline #\\😀 #\\😀 42 #t #t)")
	mustError(t, "(read (current-output-port))", "port")
	mustError(t, "(write 42 (current-input-port))", "port")
	mustError(t, "(close-input-port (current-input-port)) (read)", "closed")
	mustError(t, "(define p (open-output-file "+fmt.Sprintf("%q", t.TempDir()+"/closed")+")) (close-output-port p) (newline p)", "closed")
}

func TestEvalDynamicPorts(t *testing.T) {
	dir := t.TempDir()
	paths := fmt.Sprintf("(define a %q) (define b %q) ", dir+"/a", dir+"/b")
	mustEval(t, paths+
		"(with-output-to-file a (lambda () (display 1) (with-output-to-file b (lambda () (write 42))) (display 2))) "+
		"(with-input-from-file a (lambda () (list (peek-char) (with-input-from-file b read) (read))))",
		"(listof #\\1 42 12)")
	path := fmt.Sprintf("%q", dir+"/source")
	mustEval(t, "(call-with-output-file "+path+" (lambda (out) (write '(define answer 42) out))) (load "+path+") answer", "42")
	path = fmt.Sprintf("%q", dir+"/call")
	mustEval(t, "(call-with-output-file "+path+" (lambda (p) (write '(+ 40 2) p))) (eval (call-with-input-file "+path+" read) (scheme-report-environment 5))", "42")
}

func TestEvalPortCleanup(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("%q", t.TempDir()+"/out")
	run := func(src string) (Expr, error) { return EvalSequence(parseSequence(t, src), env) }
	_, err = run("(define old (current-output-port)) (define saved #f) (with-output-to-file " + path + " (lambda () (set! saved (current-output-port)) (write 7) (/ 1 0)))")
	if err == nil || !strings.Contains(err.Error(), "zero") {
		t.Fatalf("callback: %v", err)
	}
	if v, err := run("(eq? old (current-output-port))"); err != nil || v != Boolean(true) {
		t.Fatalf("restore: %v %v", v, err)
	}
	if _, err := run("(write 1 saved)"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("close: %v", err)
	}
	if _, err := run("(open-output-file " + path + ")"); err == nil {
		t.Fatal("overwrote existing output")
	}
	if v, err := run("(call-with-input-file " + path + " read)"); err != nil || Print(v) != "7" {
		t.Fatalf("data: %v %v", v, err)
	}
}

func TestReadDatumBoundaries(t *testing.T) {
	input := "; comment\n' (1\n ; )\n #\\) #\\; |a b| \"(\\\";\")#(2 3) 42\n"
	r := bufio.NewReader(strings.NewReader(input))
	for _, want := range []string{"(quote (1 #\\) #\\; |a b| \"(\\\";\"))", "#(2 3)", "42", "#<eof>"} {
		v, err := readDatum(r)
		if err != nil {
			t.Fatal(err)
		}
		text, err := render(v, writeMode)
		if err != nil || text != want {
			t.Fatalf("read = %q, %v, want %q", text, err, want)
		}
	}
	for _, src := range []string{"(1 2", "\"abc", "'", "#\\", "(1 . 2 3)", ")"} {
		if _, err := readDatum(bufio.NewReader(strings.NewReader(src))); err == nil {
			t.Errorf("accepted incomplete datum %q", src)
		}
	}
}

func TestEvalPortScope(t *testing.T) {
	path := fmt.Sprintf("%q", t.TempDir()+"/dynamic")
	mustEval(t, "(define e (scheme-report-environment 5)) (with-output-to-file "+path+" (lambda () (eval '(write 42) e))) (with-input-from-file "+path+" (lambda () (eval '(read) e)))", "42")
	path = fmt.Sprintf("%q", t.TempDir()+"/lazy")
	mustEval(t, "(with-output-to-file "+path+" (lambda () (display 42))) (call-with-input-file "+path+" (lambda (p) (identity (read p))))", "42")
	path = fmt.Sprintf("%q", t.TempDir()+"/escaped")
	mustError(t, "(with-output-to-file "+path+" (lambda () (display 42))) (define p (call-with-input-file "+path+" identity)) (read p)", "closed")
}

func TestMachineResume(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	m := NewMachine(parseExpr(t, "(begin (define n 0) (+ (begin (set! n (+ n 1)) n) (* 2 3)))"), env)
	if m.RunSteps(0) || m.Done() {
		t.Fatal("empty budget completed evaluation")
	}
	paused := false
	for !m.Step() {
		if slices.Contains(m.Stack(), "*") {
			paused = true
			break
		}
	}
	if !paused || m.Depth() < 2 {
		t.Fatal("missing pending arithmetic frames")
	}
	for !m.RunSteps(3) {
	}
	for range 2 {
		result, err := m.Run()
		if err != nil || Print(result) != "7" || m.Depth() != 0 {
			t.Fatalf("result %v depth %d error %v", result, m.Depth(), err)
		}
	}
	n, _ := env.Lookup("n")
	if Print(n) != "1" {
		t.Fatal("repeated side effect")
	}
}

func TestMachineCancel(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Eval(parseExpr(t, "(define p (delay (if stop 42 (let loop () (loop)))))"), env); err != nil {
		t.Fatal(err)
	}
	env.Define("stop", Boolean(false))
	m := NewMachine(parseExpr(t, "(force p)"), env)
	if m.RunSteps(10000) || m.Depth() > 12 {
		t.Fatalf("unexpected state: %v", m.Stack())
	}
	m.Cancel()
	if _, err := m.Run(); !errors.Is(err, context.Canceled) || m.Depth() != 0 {
		t.Fatalf("cancel: %v", err)
	}
	env.Define("stop", Boolean(true))
	v, err := actualValue(parseExpr(t, "(force p)"), env)
	if err != nil || Print(v) != "42" {
		t.Fatalf("retry: %v %v", v, err)
	}
}

func TestMachineStack(t *testing.T) {
	for _, tc := range []struct{ name, code string }{
		{"non-tail", "(let loop ((n %d)) (if (= n 0) (probe) (+ 1 (loop (- n 1)))))"},
		{"promises", "(let loop ((n %d)) (if (= n 0) (probe) (+ 1 (force (delay (loop (- n 1)))))))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			measure := func(n int) int {
				env, err := InitEnvironment()
				if err != nil {
					t.Fatal(err)
				}
				var goDepth int
				m := NewMachine(parseExpr(t, fmt.Sprintf(tc.code, n)), env)
				env.Define("probe", Action{name: "probe", arity: 0, f: func([]Expr) (Expr, error) {
					goDepth = runtime.Callers(0, make([]uintptr, 4096))
					if m.Depth() < n {
						t.Fatalf("only %d machine frames at depth %d", m.Depth(), n)
					}
					return integer(0), nil
				}})
				v, err := m.Run()
				if err != nil || !sameObject(v, integer(n)) || goDepth == 0 {
					t.Fatalf("depth %d: %v %v", n, v, err)
				}
				return goDepth
			}
			shallow, deep := measure(4), measure(2048)
			t.Logf("Go frames at 4 and 2048 iterations: %d, %d", shallow, deep)
			if deep > shallow+8 {
				t.Fatal("host stack grew")
			}
		})
	}
}

func TestMachineCancelNestedWork(t *testing.T) {
	for _, tc := range []struct{ name, src string }{
		{"macro", "(begin (defmacro spin () (let loop () (loop))) (spin))"},
		{"inspect", "(begin (defmacro spin () (let loop () (loop))) (macroexpand-all '(list (spin))))"},
		{"unquote", "(quasiquote (a (unquote (let loop () (loop)))))"},
		{"map", "(map (lambda (x) (let loop () (loop))) '(1))"},
		{"fold", "(fold (lambda (a x) (let loop () (loop))) 0 '(1))"},
		{"filter", "(filter (lambda (x) (let loop () (loop))) '(1))"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env, err := InitEnvironment()
			if err != nil {
				t.Fatal(err)
			}
			m := NewMachine(parseExpr(t, tc.src), env)
			if m.RunSteps(1000) {
				t.Fatal("unexpected completion")
			}
			m.Cancel()
			if _, err := m.Run(); !errors.Is(err, context.Canceled) || *env.expansionDepth != 0 {
				t.Fatalf("cancel: %v depth %d", err, *env.expansionDepth)
			}
		})
	}
}

func TestMachineCancelLoadAndPort(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	code := fmt.Sprintf("(begin (define old (current-output-port)) (define saved #f) (call-with-output-file %q (lambda (p) (write '(let loop () (loop)) p))) (with-output-to-file %q (lambda () (set! saved (current-output-port)) (load %q))))", dir+"/loop", dir+"/out", dir+"/loop")
	m := NewMachine(parseExpr(t, code), env)
	if m.RunSteps(2000) || !slices.Contains(m.Stack(), "load") {
		t.Fatalf("expected suspended load, stack %v", m.Stack())
	}
	m.Cancel()
	if v, err := actualValue(parseExpr(t, "(eq? old (current-output-port))"), env); err != nil || v != Boolean(true) {
		t.Fatalf("restore: %v %v", v, err)
	}
	if _, err := Eval(parseExpr(t, "(write 1 saved)"), env); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("close: %v", err)
	}
}

func TestMachineAggregateDemand(t *testing.T) {
	for _, src := range []string{
		"(force (delay (loop)))",
		"(format (list (loop)))",
		"(hash-ref (make-hash) (list (loop)))",
		"(equal? (list (loop)) '(1))",
		"(list->string (list (loop)))",
		"(caar (list (loop)))",
	} {
		t.Run(src, func(t *testing.T) {
			env, err := InitEnvironment()
			if err != nil {
				t.Fatal(err)
			}
			m := NewMachine(parseExpr(t, "(begin (define (loop) (loop)) "+src+")"), env)
			if m.RunSteps(500) {
				t.Fatalf("expected suspended machine for %s", src)
			}
			if strings.HasPrefix(src, "(force") && !slices.Contains(m.Stack(), "force") {
				t.Fatalf("expected pending force, got %v", m.Stack())
			}
			m.Cancel()
		})
	}
}

func TestMachineContext(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	env.Define("stop", Action{name: "stop", arity: 0, f: func([]Expr) (Expr, error) { cancel(); return integer(0), nil }})
	m := NewMachine(parseExpr(t, "(begin (stop) (error \"unreachable\"))"), env)
	if _, err := m.RunContext(ctx); !errors.Is(err, context.Canceled) || !m.Done() {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestMachineDeepGeneratedCode(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	var code Expr = integer(0)
	const depth = 20000
	for range depth {
		code = makeList(Symbol{content: "+"}, integer(1), code)
	}
	env.Define("code", code)
	v, err := NewMachine(parseExpr(t, "(eval code)"), env).Run()
	if err != nil || !sameObject(v, integer(depth)) {
		t.Fatalf("generated code returned %v, %v", v, err)
	}
}

func TestMachineSequenceInspection(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	m := NewSequenceMachine(parseSequence(t, "(define x 40) (+ x 2)"), env)
	seen := false
	for !m.Done() {
		op, v, scope := m.Current()
		if op == "evaluate" && v == (Symbol{content: "x"}) && scope == env {
			seen = true
		}
		m.Step()
	}
	result, err := m.Run()
	if !seen || err != nil || Print(result) != "42" {
		t.Fatalf("inspection: %v, result %v, error %v", seen, result, err)
	}
}

func TestEvalContinuations(t *testing.T) {
	mustEval(t, "(+ 100 (call/cc (lambda (k) (* 2 (k 5)))))", "105")
	mustEval(t, "(call-with-current-continuation procedure?)", "#t")
	mustEval(t, "(call/cc (lambda (k) (for-each (lambda (x) (if (= x 2) (k x) #f)) '(1 2 3))))", "2")
	mustEval(t, "(define p #f) (define n 0) (call/cc (lambda (exit) (set! p (delay (begin (set! n (+ n 1)) (if (= n 1) (exit 0) 42)))) (force p))) (force p)", "42")
	for _, tc := range []struct{ code, first, second, third string }{
		{"(format ((lambda xs xs) 7 (call/cc save) 8))", "(listof 7 1 8)", "(listof 7 2 8)", "(listof 7 3 8)"},
		{"(equal? ((lambda xs xs) 7 (call/cc save) 8) '(7 1 8))", "#t", "#f", "#f"},
		{"(defmacro m () (call/cc save)) (+ 1 (m))", "2", "3", "4"},
		{"`#(0 ,(call/cc save) 9)", "#(0 1 9)", "#(0 2 9)", "#(0 3 9)"},
		{"(+ 10 (call/cc save) 1)", "12", "13", "14"},
		{"(map (lambda (x) (if (= x 2) (call/cc save) x)) '(7 2 8))", "(listof 7 1 8)", "(listof 7 2 8)", "(listof 7 3 8)"},
		{"(define p (delay (call/cc save))) (force p)", "1", "1", "1"},
		{"(define n 0) (dynamic-wind (lambda () (set! n (+ n 1))) (lambda () (call/cc save)) (lambda () (set! n (+ n 10)))) n", "11", "22", "33"},
	} {
		env, err := InitEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		for i, want := range []string{tc.first, tc.second, tc.third} {
			code := []string{"(define saved #f) (define (save k) (set! saved k) 1) " + tc.code, "(saved 2)", "(saved 3)"}[i]
			v, err := NewSequenceMachine(parseSequence(t, code), env).Run()
			if err != nil || Print(v) != want {
				t.Fatalf("%s step %d: %s %v, want %s", tc.code, i, Print(v), err, want)
			}
		}
	}
}

func TestEvalTuples(t *testing.T) {
	for code, want := range map[string]string{
		"(values)": "(tuple)", "(values 7)": "7", "(values 1 2)": "(tuple 1 2)",
		"(tuple 7)": "(tuple 7)", "(tuple? (values 1))": "#f",
		"(call-with-values (lambda () (values)) (lambda () 42))":                      "42",
		"(call-with-values (lambda () (values 1 2 3)) +)":                             "6",
		"(call-with-values (lambda () (call/cc (lambda (k) (k 10 20)))) +)":           "30",
		"(apply + 10 (tuple 20 12))":                                                  "42",
		"(tuple-ref (list->tuple '(8 9)) 1)":                                          "9",
		"(tuple-length (tuple))":                                                      "0",
		"(tuple->list (values 1 2))":                                                  "(listof 1 2)",
		"(equal? (tuple (list 1)) (tuple '(1)))":                                      "#t",
		"(equal? (tuple) (vector))":                                                   "#f",
		"(define v (vector 0)) (define t (tuple v)) (vector-set! v 0 t) (equal? t t)": "#t",
	} {
		mustEval(t, code, want)
	}
	mustError(t, "(tuple-ref (tuple 1) 1)", "out of range")
	mustError(t, "(list->tuple '(a . b))", "proper list")
}

func TestEvalDestructuring(t *testing.T) {
	for code, want := range map[string]string{
		"(define (divmod a b) (values (quotient a b) (remainder a b))) (define [q r] (divmod 17 5)) (set! [q r] (values r q)) (list q r)": "(listof 2 3)",
		"(define _ 77) (define [a _ _ d] (values 1 2 3 4)) (set! [_ a] (values 8 9)) (list a d _)":                                        "(listof 9 4 77)",
		"(define [] (values)) (define [x] (values 42)) x":                                                                                 "42",
		"(define [x] (tuple 42)) x":                                                        "42",
		"(let (([a b] (tuple 40 2)) (skip 99)) (+ a b))":                                   "42",
		"(define (add [x y] ignore) (+ x y)) (add (values 40 2) 99)":                       "42",
		"(define-values (x y) (values 20 22)) (let-values (((a b) (values x y))) (+ a b))": "42",
		"(eval '(let (([a _] (values 42 2))) a))":                                          "42",
		"(let loop (([x y] (tuple 10 0))) (if (= x 0) y (loop (values (- x 1) (+ y x)))))": "55",
		"(define n 0) (define [_ _] (begin (set! n (+ n 1)) (values 3 4))) n":              "1",
	} {
		mustEval(t, code, want)
	}
	mustError(t, "(define [a b] (list 1 2))", "expected 2 values")
	mustError(t, "(define [a a] (tuple 1 2))", "duplicate")
	mustError(t, "(let (([a _] 1)) a)", "expected 2 values")
	mustError(t, "((lambda ([a b]) 0) 1)", "expected 2 values")
	mustError(t, "(set! [x _] (/ 1 0))", "unbound")
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EvalSequence(parseSequence(t, "(define a 1) (define b 2) (set! [a b] (values 8 9 10))"), env); err == nil {
		t.Fatal("expected mismatch")
	}
	if v, err := Eval(parseExpr(t, "(list a b)"), env); err != nil || Print(v) != "(listof 1 2)" {
		t.Fatalf("partial assignment: %v %v", v, err)
	}
}
func TestParsePatterns(t *testing.T) {
	for _, src := range []string{"[x)", "(x]", "[a . b]", "[x"} {
		if _, err := readDatum(bufio.NewReader(strings.NewReader(src))); err == nil {
			t.Errorf("accepted %s", src)
		}
	}
	r := bufio.NewReader(strings.NewReader("[x _]42"))
	if v, err := readDatum(r); err != nil || Print(v) != "[x _]" {
		t.Fatalf("read pattern: %v %v", v, err)
	}
	if v, err := readDatum(r); err != nil || Print(v) != "42" {
		t.Fatalf("next datum: %v %v", v, err)
	}
}

func TestEvalDynamicWind(t *testing.T) {
	const log = `(define n 0)
 (define (mark x) (set! n (+ (* n 10) x))) `
	mustEval(t, log+`(dynamic-wind (lambda () (mark 1))
 (lambda () (call/cc (lambda (k) (k 4))))
 (lambda () (mark 2))) n`, "12")
	mustEval(t, log+`(call/cc (lambda (out)
 (dynamic-wind (lambda () (mark 1))
 (lambda () (dynamic-wind (lambda () (mark 2))
 (lambda () (out 0)) (lambda () (mark 3))))
 (lambda () (mark 4))))) n`, "1234")
	mustEval(t, log+`(define k #f)
 (dynamic-wind (lambda () (mark 1))
 (lambda () (dynamic-wind (lambda () (mark 2))
 (lambda () (call/cc (lambda (save) (set! k save) 0))) (lambda () (mark 3))))
 (lambda () (mark 4)))
 (if (< n 10000) (k 0) n)`, "12341234")
	mustEval(t, `(call/cc (lambda (out) (dynamic-wind (lambda () 1) (lambda () (out 42)) (lambda () (out 43)))))`, "43")
	mustEval(t, `(call-with-values (lambda () (dynamic-wind (lambda () 0) (lambda () (values 20 22)) (lambda () 1))) +)`, "42")
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EvalSequence(parseSequence(t, log+`(dynamic-wind (lambda () (mark 1)) (lambda () (/ 1 0)) (lambda () (mark 2)))`), env); err == nil {
		t.Fatal("expected division error")
	}
	if v, err := env.Lookup("n"); err != nil || Print(v) != "12" {
		t.Fatalf("error cleanup: %v %v", v, err)
	}
}

func TestEvalContinuationFileScope(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	run := func(code string) (Expr, error) { return NewSequenceMachine(parseSequence(t, code), env).Run() }
	path := fmt.Sprintf("%q", t.TempDir()+"/escape")
	code := `(define old (current-output-port)) (define k #f)
 (call/cc (lambda (exit) (with-output-to-file ` + path + `
 (lambda () (write 42) (call/cc (lambda (save) (set! k save) (exit 0)))))))
 (list (eq? old (current-output-port)) (call-with-input-file ` + path + ` read))`
	if v, err := run(code); err != nil || Print(v) != "(listof #t 42)" {
		t.Fatalf("escape: %v %v", v, err)
	}
	if _, err := run("(k 1)"); err == nil || !strings.Contains(err.Error(), "closed file scope") {
		t.Fatalf("reentry: %v", err)
	}
}

func TestEvalDeepContinuation(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	code := `(define saved #f)
 (define (loop n) (if (= n 0) (call/cc (lambda (k) (set! saved k) 0)) (+ 1 (loop (- n 1)))))
 (loop 10000)`
	for i, src := range []string{code, "(saved 1)", "(saved 2)"} {
		v, err := NewSequenceMachine(parseSequence(t, src), env).Run()
		if err != nil || Print(v) != fmt.Sprint(10000+i) {
			t.Fatalf("resume %d: %v %v", i, v, err)
		}
	}
}

func TestEvalSyntaxHygiene(t *testing.T) {
	mustEval(t, "(define-syntax m (syntax-rules () ((_) #(tag)))) (equal? (m) #(tag))", "#t")
	mustEval(t, "(define-syntax m (syntax-rules () ((_ x) `(tag ,x)))) (equal? (m 1) '(tag 1))", "#t")
	mustEval(t, "(define-syntax m (syntax-rules () ((_ x) (let ((_ 1)) (+ _ x))))) (let ((_ 41)) (m _))", "42")
	mustEval(t, "(define-syntax m (syntax-rules () ((_ x) (set! [x _] (values 42 0))))) (define a 0) (m a) a", "42")
	mustEval(t, "(define-syntax m (syntax-rules (_) ((_ _) 1) ((_ x) 2))) (list (m _) (m z))", "(listof 1 2)")
	mustError(t, "(define v (vector 0)) (vector-set! v 0 v) (eval (list 'define-syntax 'm (list 'syntax-rules '() (list '(_) v))))", "cyclic")
	const inc = "(define-syntax inc (syntax-rules () ((_ x) (+ x 1)))) "
	for code, want := range map[string]string{
		inc + "(let ((+ -)) (inc 10))":                                                              "11",
		inc + "(let ((+ -)) (eval (macroexpand '(inc 10))))":                                        "11",
		inc + "(macroexpand-all '(inc (inc 1)))":                                                    "(listof '+ (listof '+ 1 1) 1)",
		inc + "(defmacro next (x) `(inc ,x)) (next 41)":                                             "42",
		"(defmacro add1 (x) `(+ 1 ,x)) (define-syntax m (syntax-rules () ((_ x) (add1 x)))) (m 41)": "42",
		`(define-syntax swap! (syntax-rules ()
 ((_ a b) (let ((tmp a)) (begin tmp (set! a b) (set! b tmp))))))
 (define tmp 1) (define y 2) (swap! tmp y) (list tmp y)`: "(listof 2 1)",
		`(define-syntax protect (syntax-rules () ((_ body) (let ((tmp 1)) (+ body tmp)))))
 (let ((tmp 40) (let 99) (+ -)) (protect (protect tmp)))`: "42",
		`(define-syntax choose (syntax-rules () ((_ x y) (if x y 0))))
 (let ((if +)) (choose #t 42))`: "42",
		`(define x 0) (define-syntax bump (syntax-rules () ((_) (set! x (+ x 1)))))
 (let ((x 100)) (bump)) x`: "1",
		`(define-syntax f (syntax-rules () ((_ arg) ((lambda (x) (+ x arg)) 2))))
 (let ((x 40)) (f x))`: "42",
		`(define-syntax fst (syntax-rules () ((_ expr) (let (([a _] expr)) a))))
 (fst (values 42 1))`: "42",
		`(define-syntax label (syntax-rules () ((_ x) '(tag x)))) (equal? (label tea) '(tag tea))`: "#t",
		`(define-syntax check (syntax-rules (tag) ((_ tag) 1) ((_ x) 2)))
 (list (check tag) (let ((tag 0)) (check tag)))`: "(listof 1 2)",
		`(define tag 1) (define-syntax check (syntax-rules (tag) ((_ tag) 1) ((_ x) 2)))
 (list (check tag) (let ((tag 1)) (check tag)))`: "(listof 1 2)",
		`(define-syntax get (syntax-rules () ((_) 1)))
 (let-syntax ((get (syntax-rules () ((_) 2))) (call (syntax-rules () ((_) (get))))) (call))`: "1",
		`(letrec-syntax ((even (syntax-rules () ((_) #t) ((_ a b ...) (odd b ...))))
 (odd (syntax-rules () ((_) #f) ((_ a b ...) (even b ...))))) (even a b c d))`: "#t",
		`(let ((x 42)) (let-syntax ((get (syntax-rules () ((_) x)))) (let ((x 9)) (get))))`: "42",
	} {
		mustEval(t, code, want)
	}
}

func TestEvalSyntaxRepetition(t *testing.T) {
	for code, want := range map[string]string{
		"(define-syntax all (syntax-rules () ((_ x ...) (list x ...)))) (all)":                                                                           "(listof)",
		"(define-syntax all (syntax-rules () ((_ x ...) (list x ...)))) (all 1 2 3)":                                                                     "(listof 1 2 3)",
		"(define-syntax rows (syntax-rules () ((_ ((x ...) ...)) (list (list x ...) ...)))) (rows ((1 2) () (3)))":                                       "(listof (listof 1 2) (listof) (listof 3))",
		"(define-syntax zip (syntax-rules () ((_ (x ...) (y ...)) (list (+ x y) ...)))) (zip (1 2) (3 4))":                                               "(listof 4 6)",
		"(define-syntax v (syntax-rules () ((_ #(x ...)) #(0 x ...)))) (v #(1 2))":                                                                       "#(0 1 2)",
		"(define-syntax rest (syntax-rules () ((_ (a . b)) 'b))) (rest (1 . 42))":                                                                        "42",
		"(define-syntax pick (syntax-rules () ((_ 1) 7) ((_ \"abc\") 8) ((_ _) 9))) (list (pick 1) (pick \"abc\") (pick 2))":                             "(listof 7 8 9)",
		"(define-syntax mylet (syntax-rules () ((_ ((name val) ...) body ...) ((lambda (name ...) body ...) val ...)))) (mylet ((x 10) (y 32)) (+ x y))": "42",
	} {
		mustEval(t, code, want)
	}
	for code, msg := range map[string]string{
		"(define-syntax a (syntax-rules () ((_ x x) x)))":                                             "duplicate pattern",
		"(define-syntax a (syntax-rules () ((_ x ...) x)))":                                           "missing ellipsis",
		"(define-syntax a (syntax-rules () ((_ x) (list x ...))))":                                    "repeated pattern",
		"(define-syntax a (syntax-rules () ((_ x ... y) x)))":                                         "final",
		"(define-syntax a (syntax-rules () ((_ x) x))) (a)":                                           "no matching",
		"(define-syntax a (syntax-rules () ((_) (a)))) (a)":                                           "expansion limit",
		"(define-syntax zip (syntax-rules () ((_ (x ...) (y ...)) (list (+ x y) ...)))) (zip (1) ())": "inconsistent",
		"(let-syntax ((f (syntax-rules () ((_) 42)))) (f)) (f)":                                       "unbound",
	} {
		mustError(t, code, msg)
	}
}

func TestParseSourceSpan(t *testing.T) {
	l := Lexer{file: "span.scm", input: "; skip\n (list \"茶\" (f 3))"}
	p := Parser{tokens: l.GetToken()}
	expr, err := p.Parse()
	if err != nil {
		t.Fatal(err)
	}
	xs, _ := unpack(expr)
	span := xs[2].(*Pair).origin.Span
	if span.File != "span.scm" || span.Line != 2 || span.Column != 12 || l.input[span.Offset:span.Offset+span.Length] != "(f 3)" {
		t.Fatalf("%+v", span)
	}
}

func TestEvalCoreExpand(t *testing.T) {
	mustEval(t, "(eq? (car (core-expand '(and a b))) 'if)", "#t")
	mustEval(t, "(equal? (core-expand '(define (id x) x)) '(define id (lambda (x) x)))", "#t")
	mustEval(t, "(eval (core-expand (core-expand '(let ((x 40)) (+ x 2)))))", "42")
	mustError(t, "(core-expand '(let ((x)) x))", "1:15 via [let]")
	mustEval(t, "(define n 0) (defmacro m () (set! n (+ n 1)) 42) (define code (core-expand '(m))) (list (eval code) (eval code) n)", "(listof 42 42 1)")
	mustEval(t, "(define n 0) (define p (make-promise (lambda () (set! n (+ n 1)) n))) (list n (force p) (force p))", "(listof 0 1 1)")
	mustEval(t, "(core-expand '(define (abs x) (cond ((< x 0) (- x)) (else x))))", "(listof 'define 'abs (listof 'lambda (listof 'x) (listof 'if (listof '< 'x 0) (listof '- 'x) 'x)))")
	mustEval(t, "(define code (core-expand '(let ((x 40)) (+ x 2)))) (list (pair? code) (pair? (car code)) (core? code) (eval code))", "(listof #t #t #t 42)")
	mustEval(t, "(define code (core-expand '(+ 1 2))) (set-car! (cdr code) 40) (eval code)", "42")
	mustEval(t, "(define n 0) (core-expand '(begin (set! n 1) (/ 1 0))) n", "0")
	mustEval(t, "(define code (core-expand '(begin (define-syntax m (syntax-rules () ((_ x) (+ 1 x)))) (m 41)))) (eval code)", "42")
	mustError(t, "(core-expand '(begin (define-syntax m (syntax-rules () ((_) 1))) (m))) (m)", "unbound")
	mustEval(t, "(define code (core-expand '(begin (defmacro m (x) (list '+ 1 x)) (m 41)))) (eval code)", "42")
	mustEval(t, "(list (core? '(if #t 1 2)) (core? '(let () 1)) (core? '(quote (let () 1))) (core? '(if 1)) (core? '(define (f x) x)))", "(listof #t #f #t #f #f)")
	for _, tc := range []struct{ src, msg string }{
		{"(if #t 1)", "expects 3"}, {"(begin)", "empty core"}, {"(lambda (x))", "missing body"},
		{"(letrec ((x 1) (x 2)) x)", "duplicate"}, {"(cond (else 1) (#t 2))", "invalid else"},
		{"(set! 1 2)", "binding target"}, {"(quote a b)", "expects 1"}, {"(let ((a)) a)", "pattern"},
	} {
		mustError(t, "(core-expand '"+tc.src+")", tc.msg)
	}
	mustError(t, "(define s (list 1)) (set-cdr! s s) (core-expand s)", "cyclic")
}

func TestEvalCoreEquivalence(t *testing.T) {
	cases := []string{
		"(begin (define x 42) (define-syntax get (syntax-rules () ((_) x))) (let ((x 1)) (get)))",
		"(begin (define x 42) (define p (delay (define x 3))) (force p) x)",
		"(begin (or #f (define x 4)) x)",
		"(begin (cond (#f) (else (define x 4))) x)",
		"(begin (define x 1) (define (f n) (if (= n 0) x (f (- n 1)))) (f 42))",
		"(let ((x 1) (skip 99)) (+ x 41))",
		"(let* ((x 40) (x (+ x 2))) x)",
		"(let ((loop 42)) (let loop ((n loop)) n))",
		"(let loop ((n 1000)) (if (= n 0) 42 (loop (- n 1))))",
		"(letrec ((f (lambda (n) (if (= n 0) 1 (* n (f (- n 1))))))) (f 6))",
		"(begin (define (f a . rest) (+ a (car rest))) (f 1 41))",
		"(let ((x 42)) (let-syntax ((m (syntax-rules () ((_) x)))) (let ((x 1)) (list x (m) (eval 'x)))))",
		"(let ((x 0)) (let ((x 1)) (set! x 9) (list x (eval 'x))))",
		"(let ((if +) (lambda -)) (and #t (let ((x 2)) (if 40 x))))",
		"(let ((and +)) (and 40 2))",
		"(begin (define n 0) (list (or (begin (set! n (+ n 1)) n) (/ 1 0)) n))",
		"(begin (define n 0) (list (cond ((begin (set! n (+ n 1)) n) => (lambda (x) (+ x 1))) (else #f)) n))",
		"(list (cond (#f) (3)) (cond) (or) (and) (and #f (/ 1 0)))",
		"(begin (define-values (a b) (values 20 22)) (set! [a b] (values b a)) (let-values (((x y) (values a b))) (list x y)))",
		"(let (([x _] (tuple 42 2))) x)",
		"(begin (define n 0) (define p (delay (begin (set! n (+ n 1)) 42))) (list n (force p) (force p) n))",
		"(let ((make-promise -)) (force (delay 42)))",
		"(let ((cons -) (x 2)) `(1 ,x ,@'(3 4) . 5))",
		"(let ((x 2)) `#(1 ,x ,@'(3 4) `(,x ,,x)))",
		"(begin (define xs (list 1)) `(,@xs ,(begin (set-car! xs 2) 3)))",
		"(call/cc (lambda (k) (or #f (k 42))))",
		"(case 2 ((1) 0) ((2 3) 42) (else #f))",
		"(letrec-syntax ((m (syntax-rules () ((_) 42) ((_ a b ...) (m b ...))))) (m 1 2 3))",
	}
	for _, src := range cases {
		t.Run(src, func(t *testing.T) {
			want, err := evalCode(t, src)
			if err != nil {
				t.Fatal(err)
			}
			mustEval(t, "(eval (core-expand '"+src+"))", want)
		})
	}
}

func TestCoreBindingIDs(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	code, err := Eval(parseExpr(t, "(core-expand '(let ((x 1)) (list x (let ((x x)) x) unknown)))"), env)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := AnalyzeCore(code, env)
	if err != nil {
		t.Fatal(err)
	}
	var ids []BindingID
	for _, r := range refs {
		if r.Name == "x" {
			ids = append(ids, r.ID)
		}
		if r.Name == "unknown" && r.ID != 0 {
			t.Fatal("unresolved reference got a static binding")
		}
	}
	if len(ids) != 5 || ids[0] == 0 || ids[0] != ids[1] || ids[0] != ids[4] || ids[0] == ids[2] || ids[2] != ids[3] {
		t.Fatalf("bindings: %v", refs)
	}
	o := code.(*Pair).origin
	if o == nil || o.Span.Line != 1 || o.Span.Column != 15 || !slices.Contains(o.Macros, "let") {
		t.Fatalf("origin: %+v", o)
	}
}

func TestEvalMatch(t *testing.T) {
	cases := []struct{ code, want string }{
		{"(match '(1 2 3 end) [`(1 ,@(list xs ...) end) xs])", "(listof 2 3)"},
		{"(match '(+ 20 22) [`(+ ,x ,y) (+ x y)] [_ 0])", "42"},
		{"(match '(define (f x y) (+ x y)) [`(define (,name . ,args) ,@body) (list name args body)])", "(listof 'f (listof 'x 'y) (listof (listof '+ 'x 'y)))"},
		{"(match '(let ((a 1) (b 2)) (+ a b)) [`(let ((,x ,v) ...) ,body ..1) (list x v body)])", "(listof (listof 'a 'b) (listof 1 2) (listof (listof '+ 'a 'b)))"},
		{"(match '((a b) () (c)) [(list (list x ...) ...) x])", "(listof (listof 'a 'b) (listof) (listof 'c))"},
		{"(match '() [(list (list x y) ...) (list x y)])", "(listof (listof) (listof))"},
		{"(match '(1 2 3 4) [(list x ..2 y __1) (list x y)])", "(listof (listof 1 2 3) (listof 4))"},
		{"(match '(1 2 end) [(list (? number? x) ___ 'end) x])", "(listof 1 2)"},
		{"(match '(1 . 2) [(cons x y) (+ x y)])", "3"},
		{"(match '(1 2 . 3) [(list* x ... tail) (list x tail)])", "(listof (listof 1 2) 3)"},
		{"(match '(1 2) [(list x x) 0] [(list-rest a b) b])", "(listof 2)"},
		{"(match '((1) (1)) [(list x x) x])", "(listof 1)"},
		{"(match '(b 1 2) [(or (list 'a x y) (list 'b y x)) (list x y)])", "(listof 2 1)"},
		{"(match (vector 1 (tuple 2 3)) [(vector x (tuple y z)) (+ x y z)])", "6"},
		{"(match #(1 2 3) [`#(1 ,xs ...) xs])", "(listof 2 3)"},
		{"(match 5 [(app (lambda (x) (values x (+ x 1))) a b) (+ a b)])", "11"},
		{"(match '(1 2) [(and (? list?) (not '()) (list a b)) #:do [(define n (+ a b))] #:when (> n 0) n])", "3"},
		{"(match 7 [x (=> next) (+ 1 (next))] [_ 42])", "42"},
		{"(match 7 [x (=> next) (+ 1 x)] [_ 42])", "8"},
		{"(let ((x 42)) (match 1 [x #:when #f 0] [_ x]))", "42"},
		{"(let ((x 42)) (match 42 [(== x) 1] [_ 0]))", "1"},
		{"(match 42 [(? number? x (? positive?)) x])", "42"},
		{"(match 'hello ['hello 42] [_ (/ 1 0)])", "42"},
		{"(let ((if +) (lambda -) (pair? -) (apply -) (list 9)) (match '(+ 41) [`(+ ,x) (+ x 1)] [_ 0]))", "42"},
		{"(map (match-lambda [(list x y) (+ x y)]) '((1 2) (3 4)))", "(listof 3 7)"},
	}
	for _, tc := range cases {
		t.Run(tc.code, func(t *testing.T) {
			mustEval(t, tc.code, tc.want)
			mustEval(t, "(eval (core-expand '"+tc.code+"))", tc.want)
		})
	}
}

func TestEvalMatchEffects(t *testing.T) {
	mustEval(t, "(define n 0) (match (begin (set! n (+ n 1)) 1) [0 0] [_ n])", "1")
	mustEval(t, "(define n 0) (define (project x) (set! n (+ n 1)) (list x x)) (match 1 [(app project (list a b)) (list a b n)])", "(listof 1 1 1)")
	mustEval(t, "(match 1 [(cons (? (lambda (x) (/ 1 0))) _) 0] [_ 42])", "42")
	mustEval(t, "(define xs (list 1)) (set-cdr! xs xs) (match xs [(list x ...) 0] [_ 42])", "42")
	mustEval(t, "(define n 0) (match 1 [x (=> next) (dynamic-wind (lambda () 0) (lambda () (next)) (lambda () (set! n 42)))] [_ n])", "42")
	mustEval(t, "(define fn (eval (core-expand '(lambda (x) (match x [0 42] [n (fn (- n 1))]))))) (fn 1000)", "42")
	for code, msg := range map[string]string{
		"(match 1 [2 3])":              "no matching clause",
		"(match 1)":                    "expected clauses",
		"(match 1 [x])":                "pattern and body",
		"(match 1 [(or x y) 0])":       "same names",
		"(match 1 [(list x ... x) 0])": "incompatible repetition",
		"(match 1 [(bogus x) x])":      "invalid pattern",
		"(match 1 [x #:when #t])":      "missing clause body",
		"(match 1 [x (=> x) 1])":       "invalid (=> id)",
	} {
		mustError(t, code, msg)
	}
}

// Compiler output includes fresh hygienic identifiers on every run.
// Compare the syntax modulo a consistent renaming of generated symbols,
// then compare the binding graph separately.
func compilerFingerprint(t *testing.T, code Expr, env *Environment) string {
	t.Helper()
	refs, err := AnalyzeCore(code, env)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	rename := func(name string) string {
		if !strings.HasPrefix(name, "\x00g") {
			return name
		}
		if _, ok := names[name]; !ok {
			names[name] = fmt.Sprintf("g%d", len(names))
		}
		return names[name]
	}
	var b strings.Builder
	var walk func(Expr)
	walk = func(x Expr) {
		switch v := x.(type) {
		case *Pair:
			b.WriteByte('(')
			walk(v.car)
			walk(v.cdr)
			b.WriteByte(')')
		case Symbol:
			fmt.Fprintf(&b, "s%q", rename(v.content))
		default:
			fmt.Fprintf(&b, "%T:%q", v, Print(v))
		}
	}
	walk(code)
	for _, r := range refs {
		fmt.Fprintf(&b, " %s:%d:%t", rename(r.Name), r.ID, r.Declaration)
	}
	return b.String()
}

func TestCompilerBootstrap(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	c, err := newCompiler(env.parent)
	if err != nil {
		t.Fatal(err)
	}
	source, err := compilerSource()
	if err != nil {
		t.Fatal(err)
	}
	execute := func(s evalStep) Expr {
		t.Helper()
		v, err := run(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	compiler := execute(c.load(source)).(Procedure)
	var first string
	for generation := 1; generation <= 2; generation++ {
		artifact := execute(compileStep(compiler, source, c.host))
		fingerprint := compilerFingerprint(t, artifact, c.host)
		if generation == 1 {
			first = fingerprint
		} else if first != fingerprint {
			i := 0
			for i < len(first) && i < len(fingerprint) && first[i] == fingerprint[i] {
				i++
			}
			t.Fatalf("different compiler output at %d: %q vs %q", i, first[max(0, i-60):min(i+90, len(first))], fingerprint[max(0, i-60):min(i+90, len(fingerprint))])
		}
		compiler = execute(c.load(artifact)).(Procedure)
		for _, src := range []string{
			"(let ((x 40)) (cond ((positive? x) (+ x 2)) (else 0)))",
			"(match '(+ 40 2) [`(+ ,x ,y) (+ x y)])",
			"(letrec ((f (lambda (x) (if (= x 0) 42 (f (- x 1)))))) (f 100))",
			"(let-values (((a b) (values 40 2))) (force (delay (+ a b))))",
		} {
			code := execute(compileStep(compiler, parseExpr(t, src), env))
			result := execute(await("result", tailEval(code, env), returned))
			if Print(result) != "42" {
				t.Fatalf("generation %d: %s => %s", generation, src, Print(result))
			}
		}
		t.Logf("stage %d compiled compiler.scm and passed execution checks", generation)
	}
}

func TestCompilerBootstrapRetry(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	src := parseExpr(t, "(eval (core-expand '(let ((x 40)) (+ x 2))))")
	interrupted := NewMachine(src, env)
	if interrupted.RunSteps(1000) || !slices.Contains(interrupted.Stack(), "bootstrap") {
		t.Fatalf("expected pending bootstrap, got %v", interrupted.Stack())
	}
	interrupted.Cancel()
	if _, err := interrupted.Run(); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	// User definitions must be invisible to the compiler and visible to
	// expressions it compiles. Neither partial nor completed loads leak names.
	for _, name := range []string{"lower", "expand-head", "core-id", "body", "template", "map", "match"} {
		env.Define(name, integer(42))
	}
	for i := range 2 {
		m := NewMachine(src, env)
		started := false
		for !m.Done() {
			if m.current.kind == enter && m.current.request.frame.name == "bootstrap" {
				started = true
			}
			m.Step()
		}
		v, err := m.Run()
		if started != (i == 0) || err != nil || Print(v) != "42" {
			t.Fatalf("call %d: bootstrap=%v result=%v err=%v", i, started, v, err)
		}
	}
	if _, err := env.Lookup("bind-formals"); err == nil {
		t.Fatal("leaked compiler bridge")
	}
	v, err := NewMachine(parseExpr(t, "(eval (core-expand '(+ lower map)))"), env).Run()
	if err != nil || Print(v) != "84" {
		t.Fatalf("caller bindings: %v %v", v, err)
	}
}

func TestParseTypeArrow(t *testing.T) {
	mustEval(t, "'(-> - > -12 list->vector)", "(listof '-> '- '> -12 'list->vector)")
	mustEval(t, "(- 4 -2)", "6")
}

func TestEvalTypeEquations(t *testing.T) {
	for code, want := range map[string]string{
		"(type-unify '(-> A A) '(-> Integer B))":                           "(listof '-> 'Integer 'Integer)",
		"(type-unify '(-> Integer B) '(-> A A))":                           "(listof '-> 'Integer 'Integer)",
		"(type-unify '(-> _ _) '(-> Integer String))":                      "(listof '-> 'Integer 'String)",
		"(type-unify '(-> _ _) '(-> _ _))":                                 "(listof '-> 'A 'B)",
		"(type-unify '(Tuple X Y X) '(Tuple Y Z Integer))":                 "(listof 'Tuple 'Integer 'Integer 'Integer)",
		"(type-unify '(Tuple) '(Tuple))":                                   "(listof 'Tuple)",
		"(type-unify '(Pairof A (Listof A)) '(Pairof Boolean B))":          "(listof 'Pairof 'Boolean (listof 'Listof 'Boolean))",
		"(type-unify '(-> T) '(-> (Promise String)))":                      "(listof '-> (listof 'Promise 'String))",
		"(type-normalize '(All (T) (-> T X T _ Dynamic)))":                 "(listof 'All (listof 'A) (listof '-> 'A 'B 'A '_ 'Dynamic))",
		"(type-normalize '(-> Z X Z))":                                     "(listof '-> 'A 'B 'A)",
		"(begin (type-unify 'T 'Boolean) (type-normalize '(Tuple T Y T)))": "(listof 'Tuple 'A 'B 'A)",
		"(let ((type-free 0) (type-solve 1)) (type-unify 'X 'String))":     "'String",
	} {
		mustEval(t, code, want)
	}
	for code, msg := range map[string]string{
		"(type-unify 'A '(-> A B))":                                           "occurs check failed",
		"(type-unify '(-> A B) '(-> B (Listof A)))":                           "occurs check failed",
		"(type-unify '(-> A B) '(-> Integer Integer B))":                      "arity mismatch",
		"(type-unify '(-> A A) '(-> Integer String))":                         "cannot unify Integer with String",
		"(type-unify 'Dynamic 'Integer)":                                      "type mismatch",
		"(type-unify 'Integer 'Number)":                                       "type mismatch",
		"(type-unify '(Promise A) '(Listof A))":                               "type mismatch",
		"(type-unify '(All (T) (-> T T)) 'X)":                                 "instantiate All",
		"(type-normalize '(All (T T) T))":                                     "duplicate",
		"(type-normalize '(All (T) (All (A) T)))":                             "top-level",
		"(type-normalize '(->))":                                              "missing result",
		"(type-normalize '(Listof A B))":                                      "arity",
		"(type-normalize '(TVar 0))":                                          "unknown type constructor",
		"(type-normalize '(-> A . B))":                                        "invalid type expression",
		"(define t (list 'Listof 0)) (set-car! (cdr t) t) (type-normalize t)": "cyclic type",
		"type-solve": "unbound",
	} {
		mustError(t, code, msg)
	}
}

func TestTypeSubstitution(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	proc, err := env.Lookup("type-unify")
	if err != nil {
		t.Fatal(err)
	}
	private := proc.(Procedure).env
	check := func(code string) {
		t.Helper()
		v, err := NewSequenceMachine(parseSequence(t, code), NewEnvironment(private)).Run()
		if err != nil || v != Boolean(true) {
			t.Fatalf("%s: %v %v", code, v, err)
		}
	}
	check(`(define parse (make-type-reader))
 (define scheme (parse '(All (X) (-> X Y X Y _))))
 (define y (parse 'Y))
 (and (equal? (type-free scheme) (list (cadr y)))
      (equal? ((make-type-printer) (type-apply (list (cons (cadr y) 'String)) scheme))
              '(All (A) (-> A String A String _))))`)
	check(`(define a (fresh-type)) (define b (fresh-type))
 (define before (list (cons (cadr a) b)))
 (define after (list (cons (cadr b) 'Integer) (cons (cadr a) 'String)))
 (define t (list 'Tuple a b))
 (define composed (type-apply (type-compose after before) t))
 (and (equal? composed '(Tuple Integer Integer))
      (equal? composed (type-apply after (type-apply before t))))`)
	check(`(define parse (make-type-reader))
 (define vars (parse '(Tuple A B C)))
 (define eqs (list (type-equation (parse 'A) (parse '(Listof B)) 'first)
                   (type-equation (parse 'B) (parse 'C) 'second)
                   (type-equation (parse 'C) 'Integer 'third)))
 (define subst (type-solve eqs))
 (define solved (type-apply subst vars))
 (and (equal? solved '(Tuple (Listof Integer) Integer Integer))
      (equal? solved (type-apply subst solved))
      (equal? solved (type-apply (type-solve (reverse eqs)) vars)))`)
	check("(and (eq? (type-letter 25) 'Z) (eq? (type-letter 26) 'A1))")
	_, err = run(fileStep("constraints.scm", `(type-solve (list (type-equation '(-> Integer Boolean) '(-> Integer String)
  '(f 42))))`, private))
	if err == nil || !strings.Contains(err.Error(), "constraints.scm:2:4") || !strings.Contains(err.Error(), "Boolean with String") {
		t.Fatalf("lost constraint source: %v", err)
	}
}

func TestEvalTypeInference(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		`(begin (begin (define (id x) x)) (id 1) (id "x"))`:                                                "String",
		`(let ((id (lambda (x) x))) (let ((id (lambda (x) x))) (set! id (lambda (x) 1))) (id 1) (id "s"))`: "String",
		"42": "Integer", "1/2": "Rational", "2.5": "Real", "#t": "True",
		"'name": "Symbol", "'()": "Null", "#\\a": "Char",
		"(define (identity x) x)":                                             "(All (X) (-> X X))",
		"(define (compose f g) (lambda (x) (f (g x))))":                       "(All (X Y Z) (-> (-> X Y) (-> Z X) (-> Z Y)))",
		`(begin (define (id x) x) (id 1) (id "s"))`:                           "String",
		`(let ((id (lambda (x) x))) (id "s") (id 1))`:                         "Integer",
		`(let* ((id (lambda (x) x)) (n (id 1))) (id "s"))`:                    "String",
		`(let ((if (lambda (x) x))) (if 1))`:                                  "Integer",
		`(lambda (x) (let ((x "s")) (set! x "t")) x)`:                         "(All (X) (-> X X))",
		`(lambda (x) (set! x 2) (+ x 1))`:                                     "(-> Integer Integer)",
		`(letrec ((use (lambda (x) (id 1) (id x))) (id (lambda (y) y))) use)`: "(All (X) (-> X X))",
		`(begin (define (even n) (if (= n 0) #t (odd (- n 1))))
		        (define (odd n) (if (zero? n) #f (even (- n 1)))) even)`: "(-> Number Boolean)",
		`(letrec ((f (lambda (x) (g x))) (g (lambda (x) (if x (f #f) 1)))) g)`: "(-> False Integer)",
		`(let loop ((i 3)) (if (zero? i) #t (loop (- i 1))))`:                  "True",
		`(let ((id ((lambda (f) f) (lambda (x) x)))) id)`:                      "(-> X X)",
		`(begin (define-syntax with-id (syntax-rules () ((_ x) (let ((id 1)) x))))
		        (let ((id "s")) (with-id id)))`: "String",
	} {
		code := fmt.Sprintf("(equal? (type-infer '%s) (type-normalize '%s))", src, want)
		v, err := NewMachine(parseExpr(t, code), env).Run()
		if err != nil || v != Boolean(true) {
			t.Errorf("%s: expected %s, got %v, %v", src, want, v, err)
		}
	}
	for src, want := range map[string]string{
		"(lambda (x) (x x))":                                           "occurs check",
		"(lambda (x) (if 1 (string-length #t) x))":                     "type mismatch",
		"(lambda (x) (set! x 1) (string-length x))":                    "type mismatch",
		"(begin (define (f x) (f (lambda () x))) f)":                   "occurs check",
		`((lambda (id) (id 1) (id "s")) (lambda (x) x))`:               "type mismatch",
		`(let ((id ((lambda (f) f) (lambda (x) x)))) (id 1) (id "s"))`: "type mismatch",
		`(lambda (x) (let ((f (lambda (y) (x y)))) (f 1) (f "s")))`:    "type mismatch",
		`(begin (define (id x) x) (define (write-id) (set! id (lambda (x) x)))
		        (id 1) (id "s"))`: "type mismatch",
		`(let ((id (lambda (x) x))) (id 1) (set! id (lambda (x) x)) (id "s"))`: "type mismatch",
		"(/)": "arity mismatch", "undefined": "unbound type",
		"(lambda xs xs)": "fixed symbol", "(make-hash)": "missing primitive type",
	} {
		_, err := NewMachine(parseExpr(t, "(type-infer '"+src+")"), env).Run()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: expected %s, got %v", src, want, err)
		}
	}
}

func TestEvalTypeInferenceIsolation(t *testing.T) {
	mustEval(t, `(define count 0)
	  (defmacro once () (set! count (+ count 1)) 1)
	  (type-infer '(begin (define count 0) (set! count (once)) count)) count`, "1")
	mustEval(t, `(type-infer '(letrec ((loop (lambda () (loop)))) (if #t 1 (loop))))`, "'Integer")
	mustEval(t, `((lambda (id) (id 1) (id "s")) (lambda (x) x))`, "s")
	mustError(t, "(type-infer '(define special 1)) special", "unbound")
}

func TestEvalTypeChecking(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		`(begin (: twice (-> _ _)) (define (twice f) (lambda (x) (f (f x)))))`:  `(All (X) (-> (-> X X) (-> X X)))`,
		`(define (width [s : String]) (string-length s))`:                       `(-> String Integer)`,
		`(define (same x) : Integer x)`:                                         `(-> Integer Integer)`,
		`(lambda ([x : String] y) y)`:                                           `(All (X) (-> String X X))`,
		`(lambda ([x : _] [y : _]) (string-length x) (+ y 1))`:                  `(-> String Number Number)`,
		`(ann (lambda (x) x) (-> _ String))`:                                    `(-> String String)`,
		`(begin (define n : Integer 1) n)`:                                      "Integer",
		`(let (([s : String] "abc")) (string-length s))`:                        "Integer",
		`(let ((ann (lambda (x) x))) (ann 1))`:                                  "Integer",
		`(begin (define (apply1 f x) (f x)) (apply1 (lambda (x) x) "hi"))`:      "String",
		`(begin (: f (-> _ _)) (define (f x) (if (zero? x) #t (f (- x 1)))) f)`: "(-> Number True)",
		`(begin (define id (ann (lambda (x) x) (-> _ _))) (id 1) (id "s"))`:     "String",
	} {
		code := fmt.Sprintf("(equal? (type-of '%s) (type-normalize '%s))", src, want)
		v, err := NewMachine(parseExpr(t, code), env).Run()
		if err != nil || v != Boolean(true) {
			t.Errorf("%s: want %s, got %v %v", src, want, v, err)
		}
	}
	for src, want := range map[string]string{
		`(ann 42 String)`:                 "expected String, got Integer",
		`(ann 42 Blah)`:                   "invalid type expression",
		`(ann 42)`:                        "ann expects",
		`(lambda ([x :]) x)`:              "expected [name : type]",
		`(lambda ([x : String]) (+ x 1))`: "call to +: expected Number, got String",
		`(begin (: x Integer) (: x String) (define x 1))`:                           "duplicate signature",
		`(begin (: x Integer) 1)`:                                                   "missing definition",
		`(begin (: x String) (define x 1))`:                                         "expected String, got Integer",
		`(define (f [x : String]) : Integer x)`:                                     "expected Integer, got String",
		`(begin (define (apply1 f x) (f x)) (apply1 (lambda ([x : String]) x) 42))`: "expected String, got Integer",
		`(let (([n : Integer] "bad")) n)`:                                           "expected Integer, got String",
		`(begin (define-syntax m (syntax-rules () ((_ x) (ann x String)))) (m 42))`: "via [m]",
	} {
		_, err := NewMachine(parseExpr(t, "(type-check '"+src+")"), env).Run()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: expected %s, got %v", src, want, err)
		}
	}
	mustEval(t, `(type-check '(lambda (x) x) '(-> Integer _))`, "#t")
	mustEval(t, `(type-check '(ann 42 Integer))`, "#t")
	mustError(t, `(type-check '42 'String)`, "expected String, got Integer")
	mustEval(t, `(define [x y] (values 20 22)) (+ x y)`, "42")
	mustEval(t, `(define (ann x y) x) (ann 1 "s")`, "1")
}

func TestEvalTypedSession(t *testing.T) {
	for _, execute := range []bool{false, true} {
		env, err := InitEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		session := new(typeSession)
		submit := func(src string) (Expr, error) {
			return run(env.parent.compiler.typedStep(parseExpr(t, src), env, nil, session, execute))
		}
		if _, err := submit(`(define (width [s : String]) (string-length s))`); err != nil {
			t.Fatal(err)
		}
		prior := *session
		if _, err := submit(`(begin (define failed 1) (width failed))`); err == nil {
			t.Fatal("accepted invalid call")
		}
		if session.scope != prior.scope || session.next != prior.next || session.entries != prior.entries {
			t.Fatal("failed check committed session")
		}
		if _, err := env.Lookup("failed"); err == nil {
			t.Fatal("checked program leaked into evaluator")
		}
		if _, err := submit("failed"); err == nil {
			t.Fatal("failed binding leaked into checker")
		}
		got, err := submit(`(width "hello")`)
		want := "'Integer"
		if execute {
			want = "5"
		}
		if err != nil || Print(got) != want {
			t.Errorf("execute=%v got %v %v", execute, got, err)
		}
	}
}

func TestEvalTypedErasure(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(sourceStep(`(define hits 0) (defmacro once () (set! hits (+ hits 1)) 1)`, env)); err != nil {
		t.Fatal(err)
	}
	code := parseExpr(t, `(begin (define x : Integer 0)
		(define (twice [y : Integer]) (+ y y))
		(twice (ann (begin (set! x (+ x (once))) x) Integer))
		x)`)
	v, err := run(env.parent.compiler.typedStep(code, env, nil, nil, true))
	if err != nil || Print(v) != "1" {
		t.Fatalf("erased program: %v %v", v, err)
	}
	hits, _ := env.Lookup("hits")
	if Print(hits) != "1" {
		t.Fatalf("macro ran %s times", Print(hits))
	}
	mustEval(t, `(begin (define x 0) (define (twice y) (+ y y))
	  (twice (begin (set! x (+ x 1)) x)) x)`, "1")
}

func TestEvalTypePromotion(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		"(define (square x) (* x x))":                                                 "(-> Number Number)",
		"(define (square [x : Integer]) (* x x))":                                     "(-> Integer Integer)",
		"(define (square x) : Rational (* x x))":                                      "(-> Rational Rational)",
		"(define (factorial n) (if (= n 0) 1 (* n (factorial (- n 1)))))":             "(-> Number Number)",
		"(define (factorial [n : Integer]) (if (= n 0) 1 (* n (factorial (- n 1)))))": "(-> Integer Integer)",
		"(lambda (x) (let ((y (* x 2))) (quotient y 1)))":                             "(-> Integer Integer)",
		"(lambda (x) (* x 2) (< x 1))":                                                "(-> Real Boolean)",
		"(lambda (x) (< x 1) (* x 2))":                                                "(-> Real Real)",
		"(lambda (x) (+ x x) (* x 2))":                                                "(-> Number Number)",
		"(lambda (x) (+ x x) (string-length x))":                                      "(-> String Integer)",
		"(lambda ([x : String]) (+ x x))":                                             "(-> String String)",
		"(lambda ([x : Nothing]) x)":                                                  "(-> Nothing Nothing)",
		"(lambda (x) (if x 1 #t))":                                                    "(All (A) (-> A (U Integer True)))",
		"(lambda (x) (if x #t #f))":                                                   "(All (A) (-> A Boolean))",
		`(if #t 1 "x")`:                                                               "(U Integer String)",
		`(if #f (if #t 1 "x") 1/2)`:                                                   "(U String Rational)",
		"(if #t 1 1.0)":                                                               "Real",
		"(+ 1)":                                                                       "Integer", "(+)": "Integer", "(*)": "Integer", "(- 1/3)": "Rational",
		"(/ 1 2)": "Rational", "(/ 2 1)": "Rational", "(/ 2)": "Rational",
		"(+ 1 1/2 1.5)": "Real", "(* 1 #e1.5)": "Rational", "(* 1 #i2)": "Real",
		"(+ 1+2i 2.0)": "Complex", "(min 1 1/2)": "Rational", "(quotient 5 2)": "Integer",
		"(ann 1 Any)": "Any", "(ann #f False)": "False",
		"(let ((+ (lambda (x) x))) (+ #t))":                     "True",
		"(ann (lambda ([x : Number]) 1) (-> Integer Rational))": "(-> Integer Rational)",
		"(ann (lambda (x) x) (U String (-> Integer Integer)))":  "(U String (-> Integer Integer))",
	} {
		code := fmt.Sprintf("(type-of '%s)", src)
		got, err := NewMachine(parseExpr(t, code), env).Run()
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		text, err := render(got, writeMode)
		if err != nil || text != want {
			t.Errorf("%s: got %s, want %s (%v)", src, text, want, err)
		}
	}
	for src, want := range map[string]string{
		"(ann (/ 4 2) Integer)": "expected Integer, got Rational",
		"(ann 2.0 Rational)":    "expected Rational, got Real",
		"(ann #f True)":         "expected True, got False",
		"(ann 1 Nothing)":       "expected Nothing, got Integer",
		"(lambda (x) (+ x x))":  "annotate an argument",
		"(ann (lambda (x) x) (U (-> String String) (-> Integer Integer)))": "annotate the lambda",
		"(ann (lambda ([x : Integer]) x) (-> Number Number))":              "type mismatch",
		"(ann (lambda (x) 1.5) (-> Integer Rational))":                     "type mismatch",
		"(lambda ([x : Any]) (* x x))":                                     "type mismatch",
		"(quotient 1/2 2)":                                                 "type mismatch",
		"(< 1+2i 2)":                                                       "expected Real, got Complex",
		`(* (if #t 1 "x") 2)`:                                              "type mismatch",
		"(= 42)":                                                           "arity mismatch",
	} {
		_, err := NewMachine(parseExpr(t, "(type-check '"+src+")"), env).Run()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: expected %s, got %v", src, want, err)
		}
	}
}

func TestEvalTypeSubtyping(t *testing.T) {
	mustEval(t, `(and (type-subtype? 'Integer 'Rational)
	  (type-subtype? 'Rational 'Real) (type-subtype? 'Real 'Complex)
	  (type-subtype? 'Complex 'Number) (not (type-subtype? 'Number 'Complex))
	  (type-subtype? 'Nothing 'String) (type-subtype? 'String 'Any)
	  (type-subtype? 'True 'Boolean)
	  (type-subtype? '(U String Integer) '(U Real String))
	  (not (type-subtype? '(U String Integer) 'Real))
	  (type-subtype? '(-> Number Integer) '(-> Integer Number))
	  (not (type-subtype? '(-> Integer Number) '(-> Number Integer)))
	  (equal? (type-normalize '(U (U Integer Rational) String String Number Nothing)) '(U String Number))
	  (eq? (type-normalize '(U True False)) 'Boolean)
	  (eq? (type-normalize '(U)) 'Nothing)
	  (eq? (type-normalize '(U Integer Any)) 'Any))`, "#t")
	mustError(t, `(type-unify 'Integer 'Number)`, "cannot unify")
	mustError(t, `(type-subtype? '_ 'String)`, "closed monotypes")
}

func TestEvalTypeCollections(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		"(map (lambda (x) (* x 2)) '(1 2 3))":                "(Listof Integer)",
		"(map + '(1 2) '(3 4))":                              "(Listof Integer)",
		"(vector-map (lambda (x) (/ x 2)) #(1 2))":           "(Vectorof Rational)",
		"(map force (list (delay 1) (delay 2)))":             "(Listof Integer)",
		"(filter even? '(1 2 3))":                            "(Listof Integer)",
		"(fold + 0 '(1 2 3))":                                "Integer",
		"(fold (lambda (acc x) (+ acc x)) 0 '(1 2 3))":       "Integer",
		"(apply + 1 '(2 3))":                                 "Integer",
		"(apply + (values 1 2))":                             "Integer",
		"(apply + (map identity '(1 2)))":                    "Integer",
		"(call-with-values (lambda () (values 1 2)) +)":      "Integer",
		"(lambda (f xs) (map f xs))":                         "(All (A B) (-> (-> A B) (Listof A) (Listof B)))",
		"(lambda (p) (force p))":                             "(All (A) (-> (Promise A) A))",
		"(force (delay 42))":                                 "Integer",
		"(delay 42)":                                         "(Promise Integer)",
		"(define m map) (m identity '(1)) (m identity '(a))": "(Listof Symbol)",
		"(define f force) (f (delay 1)) (f (delay #f))":      "False",
		"(cons 1 null)":                                      "(Pairof Integer Null)",
		"'(1 . a)":                                           "(Pairof Integer Symbol)",
		"(define (head xs) (car xs)) (head '(1 2))":          "Integer",
		"(cdr '(1 a))":                                       "(List Symbol)",
		"(list 1 #f)":                                        "(List Integer False)",
		"(ann '(1 2) (Listof Integer))":                      "(Listof Integer)",
		"(ann (vector 1 2) (Vectorof Integer))":              "(Vectorof Integer)",
		"(vector-ref #(1 a) 1)":                              "Symbol",
		"(lambda (i) (list-ref '(1 a) i))":                   "(-> Integer (U Integer Symbol))",
		"(list-tail '(1 2) 2)":                               "(List)",
		"(let ((i 1)) (tuple-ref (tuple 42 #t) i))":          "True",
		"(values)": "(Tuple)", "(values 1)": "Integer", "(tuple 1)": "(Tuple Integer)",
		"(values 1 #f)": "(Tuple Integer False)",
		"(define (divmod [a : Integer] [b : Integer]) (values (quotient a b) (remainder a b))) (define [q _] (divmod 17 5)) q": "Integer",
		"(define [] (values)) 1":                                   "Integer",
		"(define [x] (values 2)) x":                                "Integer",
		"(define-values (x _) (values 42 #f)) x":                   "Integer",
		"(let-values (((x y) (values 2 3))) (+ x y))":              "Integer",
		"(define [x y] (values 2 3)) (set! [x _] (values y #f)) x": "Integer",
		"((lambda ([a _]) a) (values 2 #f))":                       "Integer",
		"(lambda ([x y]) y)":                                       "(All (A B) (-> (Tuple A B) B))",
		"(let (([_ _] (values 1 #t))) 3)":                          "Integer",
		"(let ((map (lambda (n) n))) (map 1))":                     "Integer",
	} {
		v, err := NewMachine(parseExpr(t, "(type-of '(begin "+src+"))"), env).Run()
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		got, err := render(v, writeMode)
		if err != nil || got != want {
			t.Errorf("%s: got %s, want %s (%v)", src, got, want, err)
		}
	}
	for src, want := range map[string]string{
		"(define [a _] (values 1))":                               "destructuring arity",
		"(let (([a] (tuple 1 2))) a)":                             "destructuring arity",
		"(define x 1) (set! [x _] 2)":                             "destructuring arity",
		"(define [x _] (values 1 2)) _":                           "unbound type",
		"(tuple-ref (tuple 1) 1)":                                 "index out of bounds",
		"(vector-ref #(1 2) 2)":                                   "index out of bounds",
		"(list-ref '(a b) -1)":                                    "index out of bounds",
		"(list-ref (map identity '(1 2)) 2)":                      "index out of bounds",
		"(define v (make-vector 100000 0)) (vector-ref v 100000)": "index out of bounds",
		`(define xs (ann (list "x") (Listof String)))
		 (define p (cons 1 xs)) (define tail (list-tail p 1)) (set-car! tail 1)`: "type mismatch",
		"(define p (cons 1 2)) (define alias p) (set-car! alias #f)":      "type mismatch",
		"(define v (vector 1)) (define alias v) (vector-set! alias 0 #f)": "type mismatch",
		"(define xs (list 1 2)) (define alias xs) (list-set! alias 0 #f)": "type mismatch",
		"(lambda (i) (vector-set! (vector 1 #f) i 2))":                    "type mismatch",
		"(ann (cons 1 2) (Pairof Number Number))":                         "type mismatch",
		"(ann (list 1) (Listof Number))":                                  "type mismatch",
		"(ann (make-vector 2 1) (Vectorof Number))":                       "type mismatch",
		"(map + '(1 2) '(2))":                                             "sequence length mismatch",
		"(map (lambda (x) (* x 2)) '(a b))":                               "type mismatch",
		"(force 42)":                                                      "type mismatch", "(delay (+ 1 #t))": "type mismatch",
	} {
		_, err := NewMachine(parseExpr(t, "(type-check '(begin "+src+"))"), env).Run()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: expected %s, got %v", src, want, err)
		}
	}
	mustEval(t, `(and (type-subtype? '(Tuple Integer True) '(Tuple Number Boolean))
		(not (type-subtype? '(Pairof Integer Integer) '(Pairof Number Number)))
		(not (type-subtype? '(Vectorof Integer) '(Vectorof Number)))
		(not (type-subtype? '(Listof Integer) '(Listof Number))))`, "#t")
}

func TestEvalTypedDelayAndValues(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	session := new(typeSession)
	for _, step := range []struct{ code, want string }{
		{`(begin (define hits 0) (define p (delay (begin (set! hits (+ hits 1)) 42))) hits)`, "0"},
		{`(begin (define [a _] (values (force p) (force p))) (+ hits a))`, "43"},
		{`(begin (define (first x y) x) (first 42 (delay (set! hits 9))) hits)`, "1"},
		{`(begin (define (first x y) x) (first 42 (set! hits 9)) hits)`, "9"},
	} {
		v, err := run(env.parent.compiler.typedStep(parseExpr(t, step.code), env, nil, session, true))
		if err != nil || Print(v) != step.want {
			t.Fatalf("%s: got %v %v", step.code, v, err)
		}
	}
	mustEval(t, `(type-check '(force (delay (/ 1 0))))`, "#t")
}

func TestEvalOccurrenceTyping(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		"(lambda ([x : (U String (Listof Integer))]) (if (string? x) (string-length x) (length x)))":              "(-> (U String (Listof Integer)) Integer)",
		"(lambda ([x : (U String Integer)]) (if (number? x) (* x x) (string-length x)))":                          "(-> (U String Integer) Integer)",
		"(lambda ([x : (U String Integer)]) (if (not (string? x)) (+ x 1) (string-length x)))":                    "(-> (U String Integer) Integer)",
		"(lambda ([x : (U (Pairof Integer String) String)]) (if (pair? x) (cdr x) x))":                            "(-> (U (Pairof Integer String) String) String)",
		"(lambda ([x : (U String (Listof Integer))]) (if (or (pair? x) (null? x)) (length x) (string-length x)))": "(-> (U String (Listof Integer)) Integer)",
		"(lambda ([x : (U String Integer)]) (and (string? x) (string-length x)))":                                 "(-> (U String Integer) (U False Integer))",
		"(lambda ([x : (U String Integer)]) (or (string? x) (+ x 1)))":                                            "(-> (U String Integer) (U True Integer))",
		"(lambda ([x : (U String Integer False)]) (if (and x (not (string? x))) (+ x 1) 0))":                      "(-> (U String Integer False) Integer)",
		"(lambda ([x : (U String Integer False)]) (if (or (not x) (string? x)) 0 (+ x 1)))":                       "(-> (U String Integer False) Integer)",
		"(lambda ([x : (U String Integer)]) (if (and (string? x) (> (string-length x) 0)) (string-length x) 0))":  "(-> (U String Integer) Integer)",
		"(lambda ([x : (U String False)]) (if x (string-length x) 0))":                                            "(-> (U String False) Integer)",
		`(lambda ([x : (U String False)]) (or x "empty"))`:                                                        "(-> (U String False) String)",
		"(lambda ([x : Any]) (if (pair? x) (car x) 0))":                                                           "(-> Any Any)",
		"(lambda ([x : Any]) (if (string? x) (string-length x) 0))":                                               "(-> Any Integer)",
		"(lambda ([x : (U Integer String)]) (if (string? x) (let ((x 1)) (set! x 2)) 0))":                         "(-> (U Integer String) (U Symbol Integer))",
		`(let ((or (lambda (a b) b))) (or 1 "s"))`:                                                                "String",
		"(and)": "True", "(or)": "False", "(and #f 2)": "False", "(or #f 0 #f)": "Integer", "(if 1 2 3)": "Integer", "(not 1)": "Boolean",
	} {
		got, err := NewMachine(parseExpr(t, "(type-of '"+src+")"), env).Run()
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		actual, err := render(got, writeMode)
		if err != nil || actual != want {
			t.Errorf("%s: got %s, want %s (%v)", src, actual, want, err)
		}
	}
	for _, src := range []string{
		"(let ((string? (lambda (y) #t))) (if (string? x) (string-length x) 0))",
		"(let ((p string?)) (if (p x) (string-length x) 0))",
		"(if (string? x) (let ((x 42)) (string-length x)) 0)",
		"(if (string? x) (begin (set! x 42) (string-length x)) 0)",
		"(begin (define (mutate) (set! x 42)) (if (string? x) (begin (mutate) (string-length x)) 0))",
		"(let ((p (delay (set! x 42)))) (if (string? x) (begin (force p) (string-length x)) 0))",
		"(let ((p (vector x))) (if (string? (vector-ref p 0)) (begin (vector-set! p 0 42) (string-length (vector-ref p 0))) 0))",
		"(if (or (string? x) (number? x)) (string-length x) 0)",
		"(if (and (string? x) #f) 0 (+ x 1))",
		"(begin (if (string? x) 1 2) (string-length x))",
	} {
		code := "(type-check '(lambda ([x : (U String Integer)]) " + src + "))"
		_, err := NewMachine(parseExpr(t, code), env).Run()
		if err == nil || !strings.Contains(err.Error(), "type mismatch") {
			t.Errorf("%s: expected mismatch, got %v", src, err)
		}
	}
	mustError(t, `(type-check '(lambda ([x : Any]) (if (pair? x) (set-car! x 42) 0)))`, "unknown writable pair")
}

func TestEvalTypedShortCircuit(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		`(begin (define (size [x : (U String (Listof Integer))]) (if (string? x) (string-length x) (length x))) (+ (size "abc") (size '(1 2))))`: "5",
		`(begin (define n 0) (or (begin (set! n (+ n 1)) 0) (set! n 10)) n)`:                                                                     "1",
		`(begin (define n 0) (and #f (set! n 10)) n)`:                                                                                            "0",
		`(if '() 42 0)`: "42", `(or #f "" 3)`: "", `(and 0 #t 3)`: "3",
	} {
		got, err := run(env.parent.compiler.typedStep(parseExpr(t, src), NewEnvironment(env), nil, nil, true))
		if err != nil || Print(got) != want {
			t.Errorf("%s: got %v, want %s (%v)", src, got, want, err)
		}
	}
}

func TestEvalTypedREPLFacts(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	session := new(typeSession)
	submit := func(code string) error {
		_, err := run(env.parent.compiler.typedStep(parseExpr(t, code), env, nil, session, true))
		return err
	}
	if err := submit(`(define x : (U String Integer) "a")`); err != nil {
		t.Fatal(err)
	}
	if err := submit(`(define thunk (if (string? x) (delay (string-length x)) (delay 0)))`); err == nil {
		t.Fatal("retained a refinement across a future REPL write")
	}
	if err := submit(`(if (string? x) (string-length x) 0)`); err != nil {
		t.Fatal(err)
	}
	if err := submit(`(define v (vector (delay 0)))`); err != nil {
		t.Fatal(err)
	}
	if err := submit(`(vector-set! v 0 (if (string? x) (delay (string-length x)) (delay 0)))`); err == nil || !strings.Contains(err.Error(), "type mismatch") {
		t.Fatalf("retained a refinement in a vector: %v", err)
	}
	if err := submit(`(define (mutate) (set! x 42))`); err != nil {
		t.Fatal(err)
	}
	if err := submit(`(if (string? x) (begin (mutate) (string-length x)) 0)`); err == nil || !strings.Contains(err.Error(), "type mismatch") {
		t.Fatalf("forgot captured write: %v", err)
	}
}

func TestEvalExplicitTypes(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	const tree = "(define-type (Tree A) (U A (Tuple (Tree A) (Tree A)))) "
	for src, want := range map[string]string{
		"(inst identity Integer)":                                                                     "(-> Integer Integer)",
		"(begin (define (id x) x) ((inst id String) \"hello\"))":                                      "String",
		"(begin (: f (All (A) (-> A A))) (define (f x) (if #t x (f x))) f)":                           "(All (A) (-> A A))",
		"(ann (lambda ([x : A]) x) (All (A) (-> A A)))":                                               "(All (A) (-> A A))",
		"(let ((f (ann (lambda (x y) y) (All (A B) (-> B A A))))) (inst f Integer String))":           "(-> String Integer Integer)",
		"(begin (define-type Size Integer) (define-type (Maybe A) (U False A)) (ann 1 (Maybe Size)))": "(U False Integer)",
		"(begin " + tree + "(ann (tuple 1 (tuple 2 3)) (Tree Integer)))":                              "(Tree Integer)",
		"(begin (define-type Tree (U Integer (Pairof Tree Tree))) (ann (cons 1 (cons 2 3)) Tree))":    "Tree",
		"(begin (define-type Left (Tuple Right)) (define-type Right (U Integer Left)) (ann 1 Right))": "Right",
		"(begin (define-type (Id A) A) (ann 1 (Id (Id Integer))))":                                    "Integer",
	} {
		v, err := NewMachine(parseExpr(t, "(equal? (type-of '"+src+") '"+want+")"), env).Run()
		if err != nil || v != Boolean(true) {
			t.Errorf("%s: want %s, got %v %v", src, want, v, err)
		}
	}
	for src, want := range map[string]string{
		"(begin (: f (All (A) (-> A A))) (define (f x) 1))":              "type mismatch",
		"(ann (lambda (x) x) (All (A B) (-> A B)))":                      "type mismatch",
		"(lambda (x) (ann (lambda (y) x) (All (A) (-> A A))))":           "escaping rigid",
		"(ann identity (-> (All (A) A) String))":                         "top-level",
		"(inst identity Integer String)":                                 "inst arity",
		"(inst 1 Integer)":                                               "polymorphic",
		"(begin " + tree + "(ann (tuple 1 #f) (Tree Integer)))":          "type mismatch",
		"(begin " + tree + "(ann 1 Tree))":                               "alias arity",
		"(define-type Loop Loop)":                                        "unguarded",
		"(define-type Loop (U Loop Any))":                                "unguarded",
		"(begin (define-type One Two) (define-type Two (U One String)))": "unguarded",
		"(begin (define-type (Id A) A) (define-type Loop (Id Loop)))":    "unguarded",
		"(define-type (Bad A) B)":                                        "unbound",
		"(define-type Integer String)":                                   "reserved",
	} {
		_, err := NewMachine(parseExpr(t, "(type-check '"+src+")"), env).Run()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: expected %s, got %v", src, want, err)
		}
	}
}

func TestEvalExplicitTypeSession(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	session := new(typeSession)
	submit := func(src string) (Expr, error) {
		return run(env.parent.compiler.typedStep(parseExpr(t, src), env, nil, session, true))
	}
	if _, err := submit("(begin (define-type Size Integer) (: id (All (A) (-> A A))) (define (id x) x))"); err != nil {
		t.Fatal(err)
	}
	if _, err := submit("(begin (define-type Failed String) (ann 1 Failed))"); err == nil {
		t.Fatal("accepted invalid alias use")
	}
	got, err := submit("(begin (define-type Failed Size) ((inst id Failed) 42))")
	if err != nil || Print(got) != "42" {
		t.Fatalf("got %v, %v", got, err)
	}
}

const treeData = `(define-data (Tree A) [Leaf A] [Node (Tree A) (Tree A)])`
const treeSum = `(define (tree-sum tree)
  (match tree
    [(Leaf x) (+ x 0)]
    [(Node left right) (+ (tree-sum left) (tree-sum right))]))`

func TestEvalDataAndMatch(t *testing.T) {
	for src, want := range map[string]string{
		treeData + " " + treeSum + " (tree-sum (Node (Leaf 19) (Leaf 23)))":                             "42",
		treeData + " (Node (Leaf 1) (Leaf 2))":                                                          "(Node (Leaf 1) (Leaf 2))",
		treeData + ` (define v (Leaf 3)) (tuple (Tree? v) (Leaf? v) (Node? v) (Tree? (tuple 'Leaf 3)))`: "(tuple #t #t #f #f)",
		`(define-data Color [Red] [Blue]) (match (Blue) [(Red) 0] [(Blue) 1])`:                          "1",
		treeData + ` (match (Node (Leaf 1) (Leaf 2)) [(Node (Leaf a) (Leaf b)) (+ a b)] [_ 0])`:         "3",
		treeData + ` (define n 0)
		 (match (begin (set! n (+ n 1)) (Leaf 3))
		   [(Leaf x) #:when (begin (set! n (+ n 1)) #f) 0]
		   [(Leaf x) (+ n x)] [_ 0])`: "5",
		`(match (tuple 'add 19 23) [(tuple 'add x y) (+ x y)])`: "42",
		`(match #t [#t (match #f [#f 42])] [#f 0])`:             "42",
	} {
		mustEval(t, src, want)
		env, err := InitEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		v, err := run(env.parent.compiler.typedStep(parseExpr(t, "(begin "+src+")"), env, nil, nil, true))
		if err != nil || Print(v) != want {
			t.Errorf("%s: want %s, got %v %v", src, want, v, err)
		}
	}
	mustEval(t, treeData+` (equal? (Leaf 1) (Leaf 1))`, "#t")
	mustEval(t, treeData+` (define old (Leaf 1)) `+treeData+` (tuple (Tree? old) (equal? old (Leaf 1)))`, "(tuple #f #f)")
	mustError(t, treeData+` (set-car! (Leaf 1) 2)`, "pair")
}

func TestEvalTypedMatch(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		"(define-data Color [ann] [Blue]) (define (test c) (match c [(ann) 1] [(Blue) 2]))": "(-> Color Integer)",
		treeData + " " + treeSum:                                            "(-> (Tree Number) Number)",
		treeData + " Leaf":                                                  "(All (A) (-> A (Tree A)))",
		treeData + " (inst Node String)":                                    "(-> (Tree String) (Tree String) (Tree String))",
		treeData + " (Node (Leaf 1) (Leaf 2))":                              "(Tree Integer)",
		treeData + " (lambda (x) (match x [(Leaf v) v] [_ #f]))":            "(All (A) (-> (Tree A) (U A False)))",
		"(lambda (x) (match x [#t 1] [#f \"no\"]))":                         "(-> Boolean (U Integer String))",
		"(lambda (x) (match x ['red 1] ['blue 0]))":                         "(-> (U 'red 'blue) Integer)",
		"(lambda (x) (match x [(tuple 'add n) (+ n 1)] [(tuple 'zero) 0]))": "(-> (U (Tuple 'add Number) (Tuple 'zero)) Number)",
		"(define-data (Option A) [Some A] [None]) (lambda (o) (match o [(Some #t) 1] [(Some #f) 0] [(None) 2]))": "(-> (Option Boolean) Integer)",
		"(lambda ([x : Any]) (match x [(? number? n) (+ n 1)] [_ 0]))":                                           "(-> Any Number)",
		"(let ((match (lambda (x) x))) (match 42))":                                                              "Integer",
	} {
		v, err := NewMachine(parseExpr(t, "(equal? (type-of '(begin "+src+")) '"+want+")"), env).Run()
		if err != nil || v != Boolean(true) {
			t.Errorf("%s: want %s, got %v %v", src, want, v, err)
		}
	}
	for src, want := range map[string]string{
		"(define-data (Option A) [Some A] [None]) (lambda (o) (match o [(Some #t) 1] [(None) 2]))": "Some",
		"(lambda () (define-data Color [Red]))":                                                    "top-level",

		treeData + " (lambda (t) (match t [(Leaf x) x]))":                                                               "Node",
		treeData + " (lambda (t) (match t [(Leaf x) #:when #t x] [(Node l r) 0]))":                                      "Leaf",
		treeData + " (lambda (t) (match t [(Leaf x) x] [(Node x x) 0]))":                                                "Node",
		treeData + " (match (Leaf 1) [(Leaf x y) x] [_ 0])":                                                             "arity mismatch",
		treeData + " " + treeSum + " (tree-sum (Leaf \"bad\"))":                                                         "type mismatch",
		treeData + " (set! Leaf identity)":                                                                              "cannot assign data",
		treeData + " (define-data Other [Choice Integer]) (ann (Choice 1) (Tree Integer))":                              "type mismatch",
		"(define-data Bad [Bad Unknown])":                                                                               "invalid type expression",
		"(define-data Bad [One] [One])":                                                                                 "duplicate data binding",
		"(lambda (b) (match b [#t 1]))":                                                                                 "False",
		"(lambda ([x : (U 'red 'blue)]) (match x ['red 1]))":                                                            "blue",
		"(lambda ([x : Boolean]) (match x [(? boolean? b) 1]))":                                                         "non-exhaustive",
		"(lambda ([x : Boolean]) (match x [_ #:when #t 1]))":                                                            "non-exhaustive",
		"(define-data (Option A) [Some A] [None]) (lambda ([o : (Option Boolean)]) (match o [(Some #t) 1] [(None) 2]))": "Some",
		"(match #t [#t #:when (string-length 1) 0] [_ 2])":                                                              "type mismatch",
	} {
		_, err := NewMachine(parseExpr(t, "(type-check '(begin "+src+"))"), env).Run()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: expected %s, got %v", src, want, err)
		}
	}
}

func TestEvalDataSession(t *testing.T) {
	for _, execute := range []bool{false, true} {
		env, err := InitEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		session := new(typeSession)
		submit := func(src string) (Expr, error) {
			return run(env.parent.compiler.typedStep(parseExpr(t, src), env, nil, session, execute))
		}
		if _, err := submit(treeData); err != nil {
			t.Fatal(err)
		}
		if _, err := submit("(define-data Tree [Twig])"); err == nil {
			t.Fatal("accepted duplicate type")
		}
		if _, err := submit(treeSum); err != nil {
			t.Fatal(err)
		}
		v, err := submit("(tree-sum (Leaf 42))")
		want := "'Number"
		if execute {
			want = "42"
		}
		if err != nil || Print(v) != want {
			t.Errorf("execute=%v: want %s, got %v %v", execute, want, v, err)
		}
	}
}

func TestEvalDynamicBoundaries(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	runCase := func(src string, execute bool, want, failure string) {
		t.Helper()
		l := Lexer{file: "boundary.scm", input: "(begin " + src + ")"}
		parser := Parser{tokens: l.GetToken()}
		code, err := parser.Parse()
		if err != nil {
			t.Fatal(err)
		}
		v, err := run(env.parent.compiler.typedStep(code, NewEnvironment(env), nil, nil, execute))
		if failure != "" {
			if err == nil || !strings.Contains(err.Error(), failure) {
				t.Errorf("%s: expected %s, got %v %v", src, failure, v, err)
			}
			return
		}
		if err != nil {
			t.Errorf("%s: %v", src, err)
			return
		}
		mode := writeMode
		if execute {
			mode = replMode
		}
		got, err := render(v, mode)
		if err != nil || got != want {
			t.Errorf("%s: want %s, got %q %v", src, want, got, err)
		}
	}
	for src, want := range map[string]string{
		`(eval '(error "not executed"))`: "Dynamic",
		`(error "stop")`:                 "Nothing",
		`(lambda ([x : Any]) (if (number? x) (+ x 1) (error "number required")))`: "(-> Any Number)",
		`(lambda ([x : Dynamic]) (+ x 1))`:                                        "(-> Dynamic Number)",
		`(cast (eval '"bad") Integer)`:                                            "Integer",
		`(assert (eval '1) number?)`:                                              "Number",
		`(lambda ([x : (U False String)]) (assert x))`:                            "(-> (U False String) String)",
		`(ann (eval '1) (Tuple Integer String))`:                                  "(Tuple Integer String)",
	} {
		runCase(src, false, want, "")
	}
	for src, want := range map[string]string{
		`(lambda ([x : Any]) (+ x 1))`:                           "got Any",
		`(ann (eval '1) (-> Integer Integer))`:                   "unsupported higher-order",
		`((eval '(lambda (x) x)) 1)`:                             "unsupported higher-order",
		`(cast (eval '1) (Tuple Integer (Promise String)))`:      "unsupported higher-order",
		`(cast (eval '#(1)) (Vectorof Integer))`:                 "unsupported mutable",
		`(cast (eval '(cons 1 2)) (Pairof Integer Integer))`:     "unsupported mutable",
		`(map string-length (list (eval '1)))`:                   "unsupported higher-order",
		`(call/cc (lambda (k) (k 1)))`:                           "unsupported higher-order",
		`(apply eval (list '42))`:                                "higher-order use of eval",
		`(eval '42 'env)`:                                        "arity mismatch",
		`(let ((number? (lambda (x) #t))) (assert "s" number?))`: "built-in predicate",
	} {
		runCase(src, false, "", want)
	}
	for src, want := range map[string]string{
		`(+ 1 (eval '(+ 20 21)))`:                               "42",
		`(+ (eval '(call/cc (lambda (k) (k 41)))) 1)`:           "42",
		`(let ((eval (lambda (x) x))) (eval 42))`:               "42",
		`(let ((cast (lambda (x) x))) (cast 42))`:               "42",
		`(define-type Count Integer) (cast (eval '42) Count)`:   "42",
		`(define (ignore [x : Integer]) 42) (ignore (eval '1))`: "42",
		`(define n 0) (define (twice [x : Integer]) (+ x x))
		  (define ans (twice (begin (set! n (+ n 1)) (eval '21)))) (tuple ans n)`: "(tuple 42 1)",
		`(define x : Dynamic "hello") (string-length x)`:                               "5",
		`(define [x y] (cast (eval '(values 19 23)) (Tuple Integer Integer))) (+ x y)`: "42",
		`(cast (eval ''red) (U 'red 'blue))`:                                           "'red",
		`(assert (eval '#f) boolean?)`:                                                 "#f",
		`(assert (eval '1.0) integer?)`:                                                "1.0",
		`(vector-ref #(10 20) (eval '1))`:                                              "20",
		`(+ (car (eval '(cons 41 2))) 1)`:                                              "42",
		`(define x 42) (eval '(define x "s")) x`:                                       "42",
	} {
		runCase(src, true, want, "")
	}
	for src, want := range map[string]string{
		"(define x : Dynamic \"bad\")\n(+ 1 x)":                       "boundary.scm:2:1: dynamic boundary: expected Number, got String",
		`(cast (eval '1.0) Integer)`:                                  "expected Integer, got Real",
		`(assert #f)`:                                                 "expected truthy",
		`(assert 1.5 integer?)`:                                       "expected integer?",
		`(define x : Integer (eval '"bad")) x`:                        "expected Integer, got String",
		`(define (f) : Integer (eval '"bad")) (f)`:                    "expected Integer, got String",
		`(let (([x : Integer] (eval '"bad"))) x)`:                     "expected Integer, got String",
		`(define (f [x : Integer]) x) (f (eval '"bad"))`:              "expected Integer, got String",
		`(define (ignore [x : Integer]) 42) (ignore (eval '(/ 1 0)))`: "division by zero",
		`(define (ignore [x : Integer]) 42) (ignore (eval '"bad"))`:   "expected Integer, got String",
		`(string-length (eval '42))`:                                  "expected String, got Integer",
		`(define x 1) (set! x (eval '"bad"))`:                         "expected Integer, got String",
		`(vector-set! (vector 1) 0 (eval '"bad"))`:                    "expected Integer, got String",
		`(ann (values (eval '1) 2) (Tuple Integer String))`:           "got (Tuple Integer Integer)",
		`(cast (eval '(values 1 2)) (Tuple Integer))`:                 "expected (Tuple Integer)",
		`(+ (eval '(call/cc (lambda (k) (k "oops")))) 1)`:             "expected Number, got String",
	} {
		runCase(src, true, "", want)
	}
}

func TestEvalDynamicSession(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	s := new(typeSession)
	submit := func(src string) (Expr, error) {
		return run(env.parent.compiler.typedStep(parseExpr(t, src), env, nil, s, true))
	}
	if _, err := submit(`(define (read-number [x : Dynamic]) (+ x 1))`); err != nil {
		t.Fatal(err)
	}
	prev := s.scope
	if _, err := submit(`(define bad (read-number "oops"))`); err == nil || !strings.Contains(err.Error(), "dynamic boundary") || s.scope != prev {
		t.Fatalf("failed boundary committed: %v", err)
	}
	got, err := submit("(read-number 41)")
	if err != nil || Print(got) != "42" {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestCompilerBootstrapTyped(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	c := env.parent.compiler
	seed := c.infer
	var log strings.Builder
	if err := bootstrapTyped(env, &log); err != nil {
		t.Fatalf("%s%v", log.String(), err)
	}
	t.Log(log.String())
	if strings.Count(log.String(), "expander rebuilt and verified") != 2 || c.expander == nil || env.activeExpander() != c.expander {
		t.Fatal("second-generation expander not installed")
	}
	if c.optimizer.(Procedure).env.activeExpander() != c.expander {
		t.Fatal("optimizer was not built with the final expander")
	}
	if strings.Count(log.String(), "checked, loaded and verified") != 2 || sameObject(seed, c.infer) {
		t.Fatal("did not install a fresh second-generation checker")
	}
	for _, name := range typeExports {
		proc := env.parent.bindings[name].(Procedure)
		if proc.env != c.infer.(Procedure).env {
			t.Errorf("%s still belongs to the seed", name)
		}
	}
	for src, want := range map[string]string{
		"(type-check '(lambda (x) x) '(-> Integer Integer))": "#t",
		"(type-subtype? 'Integer 'Number)":                   "#t",
		"(type-unify '(-> A A) '(-> String String))":         "(listof '-> 'String 'String)",
		"(type-of '(lambda (x) x))":                          "(listof 'All (listof 'A) (listof '-> 'A 'A))",
		"(eval (core-expand '(letrec ((f (lambda (x) (cond ((zero? x) 42) (else (f (- x 1))))))) (f 10))))": "42",
	} {
		got, err := NewMachine(parseExpr(t, src), env).Run()
		if err != nil || Print(got) != want {
			t.Errorf("%s: got %v %v", src, got, err)
		}
	}
	for _, src := range []string{
		"(begin " + treeData + " " + treeSum + " (tree-sum (Node (Leaf 19) (Leaf 23))))",
		"(begin (define-type Count Integer) ((inst identity Count) 42))",
		"(+ (eval '41) 1)",
		"(begin (define [x y] (values 19 23)) (+ x y))",
	} {
		got, err := run(c.typedStep(parseExpr(t, src), NewEnvironment(env), nil, nil, true))
		if err != nil || Print(got) != "42" {
			t.Errorf("%s: got %v %v", src, got, err)
		}
	}
	for src, want := range map[string]string{
		"(+ (eval '\"bad\") 1)":         "dynamic boundary",
		"(lambda ([v : Any]) (+ v 1))":  "type mismatch",
		"(lambda (b) (match b [#t 1]))": "missing",
		"(lambda (x) (x x))":            "occurs check",
	} {
		_, err := run(c.typedStep(parseExpr(t, src), NewEnvironment(env), nil, nil, true))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want %s, got %v", src, want, err)
		}
	}

	// The checked checker must reject a bad implementation of itself.
	source, err := moduleSource(typeSources...)
	if err != nil {
		t.Fatal(err)
	}
	replaceProcedure(t, source, "fresh-type", "(define (fresh-type) 42)")
	if _, err = c.checkedModule("checker", source, typeHost(env.parent)); err == nil || !strings.Contains(err.Error(), "expected Pair, got Integer") {
		t.Fatalf("broken checker: %v", err)
	}
}

func replaceProcedure(t *testing.T, source Expr, name, definition string) {
	t.Helper()
	for cells := source.(*Pair).cdr; cells != (Nil{}); cells = cells.(*Pair).cdr {
		p := cells.(*Pair)
		row, _ := unpack(p.car)
		if fn, ok := row[1].(*Pair); ok && named(fn.car, name) {
			p.car = parseExpr(t, definition)
			return
		}
	}
	t.Fatalf("no definition for %s", name)
}

func TestCompilerBootstrapRejectsBrokenModules(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	c := env.parent.compiler
	if _, err = run(c.ready(func() evalStep { return returned(Boolean(true)) })); err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		"(define (quoted datum) 42)":                               "type mismatch",
		"(define (quoted x y) (list x y))":                         "arity mismatch",
		"(define (quoted x) (core-id 42))":                         "type mismatch",
		"(define (quoted x) (map string-length '(1 2)) (list x))":  "callback input mismatch",
		"(define (quoted x) (map (lambda (a b) a) '(1)) (list x))": "expected procedure of arity",
	} {
		source, err := compilerSource()
		if err != nil {
			t.Fatal(err)
		}
		replaceProcedure(t, source, "quoted", src)
		if _, err = c.checkedModule("compiler", source, c.host); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: wanted %s, got %v", src, want, err)
		}
	}
}

func TestEvalTypedListPatterns(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	for src, want := range map[string]string{
		"(match '(19 23) [(list a b) (+ a b)] [_ 0])":                                         "42",
		"(match '(19 23) [(list* a xs) (+ a (car xs))] [_ 0])":                                "42",
		"(match '(19 23) [(list xs ..1) (length xs)] [_ 0])":                                  "2",
		"(match '((x 1) (y 2)) [(list (list (? symbol? name) rhs) ...) (length name)] [_ 0])": "2",
	} {
		v, err := run(env.parent.compiler.typedStep(parseExpr(t, src), env, nil, nil, true))
		if err != nil || Print(v) != want {
			t.Errorf("%s: got %v %v", src, v, err)
		}
	}
}

func TestEvalCoreOptimize(t *testing.T) {
	mustEval(t, "(core-optimize '(let ((x 42)) (if #t x 0)))", "42")
	mustEval(t, "(core-optimize '(begin 0 #f (if 0 42 1)))", "42")
	mustEval(t, "(core-optimize '((lambda (x) 42) (error \"unused\")))", "42")
	mustEval(t, "(equal? (core-optimize ''(if #f a b)) ''(if #f a b))", "#t")
	mustEval(t, "(equal? (core-optimize '(lambda (if) (if #t 1 2))) '(lambda (if) (if #t 1 2)))", "#t")
	mustEval(t, "(core? (core-optimize '(letrec ((f (lambda (n) (if #t n 0)))) (f 42))))", "#t")
}

func TestEvalOptionalOptimizer(t *testing.T) {
	for _, src := range []string{
		"(define (f x) (if #t x 0)) (f 42)",
		"(set! car (lambda (x) #f)) (if #t 42 0)",
		"(set! cons (lambda (x y) 1)) (+ 40 2)",
		"(define (f) (if #t 0 42)) (define if (lambda (a b c) c)) (f)",
		"(let ((if (lambda (a b c) c))) (if #t 0 42))",
		"(define n 0) ((lambda (x) (+ x x)) (begin (set! n (+ n 1)) 21)) (+ n 41)",
		"((lambda (x) 42) (error \"unused\"))",
		"(define n 0) (begin 0 (set! n 42) 1 n)",
		"(define n 42) (defmacro m () (set! n 0) 1) (if #f (m) n)",
		"(letrec ((f (lambda (x) (if (= x 0) 42 (f (- x 1)))))) (f 3))",
	} {
		env, err := InitEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		c := env.parent.compiler
		if c.opt || c.optimizer != nil {
			t.Fatal("optimizer enabled by default")
		}
		c.opt = true
		v, err := run(await("result", sourceStep(src, env), returned))
		if err != nil || Print(v) != "42" {
			t.Errorf("%s: %v (%v)", src, v, err)
		}
		if c.optimizer == nil {
			t.Errorf("optimizer not loaded for %s", src)
		}
	}
}

func TestEvalTypedOptimizer(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	c := env.parent.compiler
	c.opt = true
	for _, tc := range []struct{ src, failure string }{
		{"(if #t 42 (string-length 42))", "type mismatch"},
		{`(begin (define (f [x : Integer]) (+ x x)) (f (eval '"oops")))`, "dynamic boundary: expected Integer, got String"},
		{`(begin (define (f [x : Integer]) 42) (f (eval '"oops")))`, "dynamic boundary: expected Integer, got String"},
		{`(begin (define (f [x : Integer]) 42) (f (eval '1)))`, ""},
		{"((lambda (x) (if #t x 0)) 42)", ""},
	} {
		v, err := run(c.typedStep(parseExpr(t, tc.src), NewEnvironment(env), nil, nil, true))
		if tc.failure != "" {
			if err == nil || !strings.Contains(err.Error(), tc.failure) {
				t.Errorf("%s: expected %s, got %v", tc.src, tc.failure, err)
			}
		} else if err != nil || Print(v) != "42" {
			t.Errorf("%s: %v (%v)", tc.src, v, err)
		}
	}
	if c.optimizer == nil {
		t.Fatal("typed execution bypassed optimizer")
	}
}

func TestEvalSyntaxObjects(t *testing.T) {
	mustEval(t, "(define-syntax loc (syntax-rules () ((_ x) #'x))) (syntax-line (loc a))", "1")
	mustEval(t, "(define-syntax m (syntax-rules () ((_) 42))) (define original #'m) (let ((m 0)) (syntax-e (macroexpand (datum->syntax #'m (list original)))))", "42")
	for code, want := range map[string]string{
		"(list (syntax? #'x) (identifier? (syntax x)) (identifier? 'x) (identifier? #'42))": "(listof #t #t #f #f)",
		"(syntax-e #'name)":                                      "'name",
		"(syntax-e (cdr (syntax-e #'(a . tail))))":               "'tail",
		"(syntax-e (vector-ref (syntax-e #'#(a b)) 1))":          "'b",
		"(identifier? (car (bracket->list (syntax-e #'[x y]))))": "#t",
		"(syntax->datum #'(if #f (error \"skip\") 42))":          `(listof 'if #f (listof 'error skip) 42)`,
		"(define a (list 1 2)) (define s (datum->syntax #f a)) (set-car! a 3) (set-car! (syntax->datum s) 4) (syntax->datum s)":         "(listof 1 2)",
		"(define s #'(a b)) (set-car! (syntax-e s) 3) (syntax->datum s)":                                                                "(listof 'a 'b)",
		"(syntax-line (datum->syntax #f 'x))":                                                                                           "#f",
		"(define a #'x) (bound-identifier=? a (datum->syntax a 'x))":                                                                    "#t",
		"(define x 0) (define a #'x) (let ((x 1)) (free-identifier=? a #'x))":                                                           "#f",
		"(define x 0) (define a #'x) (let ((y 1)) (free-identifier=? a #'x))":                                                           "#t",
		"(define x 0) (define a #'x) (let ((x 1)) (free-identifier=? a (car (syntax-e (datum->syntax #'x (list a))))))":                 "#t",
		"(define-syntax ids (syntax-rules () ((_ x) #'(tmp x)))) (define s (syntax-e (ids tmp))) (bound-identifier=? (car s) (cadr s))": "#f",
		"(define-syntax inc (syntax-rules () ((_ x) (+ x 1)))) (syntax->datum (macroexpand #'(inc 41)))":                                "(listof '+ 41 1)",
		"(define stx (let-syntax ((m (syntax-rules () ((_) 42)))) #'(m))) (syntax-e (macroexpand-1 stx))":                               "42",
		"(defmacro m () 42) (syntax->datum (macroexpand-all #'(syntax (m))))":                                                           "(listof 'syntax (listof 'm))",
		"(syntax->datum (eval (core-optimize '(syntax (if #t 1 2)))))":                                                                  "(listof 'if #t 1 2)",
	} {
		mustEval(t, code, want)
	}
	mustError(t, "(free-identifier=? #'42 #'x)", "expects two syntax identifiers")
	mustError(t, "(syntax-e 'x)", "expects a syntax object")
	mustError(t, "(datum->syntax 42 'x)", "expects syntax or #f")
	mustError(t, "(define a (list 1)) (set-cdr! a a) (datum->syntax #f a)", "cyclic datum")
	mustError(t, "(define a (vector 1)) (vector-set! a 0 a) (datum->syntax #f a)", "cyclic datum")
	mustError(t, "(syntax x y)", "syntax expects one argument")
	lexer := Lexer{input: "#'"}
	parser := Parser{tokens: lexer.GetToken()}
	if _, err := parser.Parse(); err == nil || !strings.Contains(err.Error(), "expected expression") {
		t.Fatalf("dangling syntax abbreviation: %v", err)
	}
}

func TestParseSyntaxLocations(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	src := "(define s #'(a\n  hello)) (define id (cadr (syntax-e s))) (list (syntax-source id) (syntax-line id) (syntax-column id) (syntax-position id) (syntax-span id))"
	v, err := run(fileStep("example.scm", src, env))
	if err != nil {
		t.Fatal(err)
	}
	got, err := formatValue(v)
	want := fmt.Sprintf(`(listof example.scm 2 3 %d 5)`, strings.Index(src, "hello")+1)
	if err != nil || got != want {
		t.Fatalf("got %q (%v), want %s", got, err, want)
	}
	reader := bufio.NewReader(strings.NewReader("#'(a b) 42"))
	form, err := readDatum(reader)
	if err != nil || Print(form) != "(listof 'syntax (listof 'a 'b))" {
		t.Fatalf("read syntax: %v %v", Print(form), err)
	}
}

func TestEvalTypedSyntaxObjects(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	c := env.parent.compiler
	c.opt = true
	for _, tc := range []struct {
		src     string
		execute bool
		want    string
	}{
		{"#'(not-a-function unbound)", false, "'Syntax"},
		{"(datum->syntax #f 'x)", false, "'Syntax"},
		{"(syntax? #'hello)", true, "#t"},
		{"(begin (define (f [x : Any]) (if (syntax? x) (syntax-e x) 0)) (f #'42))", true, "42"},
		{"(cast (eval '(syntax 5)) Syntax)", true, "#<syntax>"},
	} {
		v, err := run(c.typedStep(parseExpr(t, tc.src), NewEnvironment(env), nil, nil, tc.execute))
		if err != nil || Print(v) != tc.want {
			t.Errorf("%s: got %s (%v), want %s", tc.src, Print(v), err, tc.want)
		}
	}
}

func TestEvalSyntaxCase(t *testing.T) {
	mustEval(t, "(define-for-syntax (transform s) (syntax-case s () [(_ x) #'x])) (define-syntax f transform) (f 42)", "42")
	mustEval(t, "(let-syntax ([f (lambda (s) #'42)]) (f))", "42")
	mustEval(t, `(define-syntax getter
	  (lambda (stx)
	    (syntax-case stx ()
	      [(_ x)
	       (with-syntax ([id (datum->syntax #'x (string->symbol
	           (string-append "get-" (symbol->string (syntax-e #'x)))))])
	         #'(define (id) x))])))
	  (define x 42) (getter x) (get-x)`, "42")
	for src, want := range map[string]string{
		"(syntax-case #'(x 42) () [(_ v) (syntax-e #'v)])":                                                                                        "42",
		"(syntax-case #'(a . b) () [(x . y) (syntax-e #'y)])":                                                                                     "'b",
		"(syntax-case #'#(1 2) () [#(a b) (syntax->datum #'(b a))])":                                                                              "(listof 2 1)",
		"(syntax-case #'(1 2) () [(x y) (identifier? #'x) 0] [(_ y) (syntax-e #'y)])":                                                             "2",
		"(syntax-case #'(a b) () [(x y) (with-syntax ([x #'c]) (syntax->datum #'(x y)))])":                                                        "(listof 'c 'b)",
		"(define n 0) (syntax-case (begin (set! n (+ n 1)) #'x) () [_ #f 0] [_ n])":                                                               "1",
		"(define-syntax f (lambda (s) (syntax-case s () [(_ x) #'(+ x 1)]))) (let ((+ -)) (f 41))":                                                "42",
		"(define-syntax f (lambda (s) (syntax-case s () [(_ x) #'(let ((tmp 0)) x)]))) (let ((tmp 42)) (f tmp))":                                  "42",
		"(define-syntax f (lambda (s) (syntax-case s (else) [(_ else) #'1] [_ #'2]))) (list (f else) (let ((else 0)) (f else)))":                  "(listof 1 2)",
		"(define-syntax rows (lambda (s) (syntax-case s () [(_ ((x ...) ...)) #'(list (list x ...) ...)]))) (rows ((1) () (2 3)))":                "(listof (listof 1) (listof) (listof 2 3))",
		"(let-syntax ((f (lambda (s) (syntax-case s () [(_ x) #'x])))) (f 42))":                                                                   "42",
		"(letrec-syntax ((f (lambda (s) #'(g))) (g (lambda (s) #'42))) (f))":                                                                      "42",
		"(define-syntax f (lambda (s) #'42)) (syntax-e (macroexpand-1 #'(f)))":                                                                    "42",
		"(define-syntax f (lambda (s) (syntax-case s () [(_ x) #'(+ x 1)]))) (eval (core-optimize '(f 41)))":                                      "42",
		"(define-syntax f (lambda (s) (syntax-case s () [(_ x) #'(let ((v x)) (+ v v))]))) (define n 0) (list (f (begin (set! n (+ n 1)) 21)) n)": "(listof 42 1)",
	} {
		mustEval(t, src, want)
	}
}

func TestEvalSyntaxCaseErrors(t *testing.T) {
	for src, msg := range map[string]string{
		"(define-syntax f (lambda (x y) #'42))":    "one identifier",
		"(define-syntax f (lambda (s) 42)) (f)":    "expected a syntax object",
		"(syntax-case 'x () [_ 1])":                "expects a syntax object",
		"(syntax-case #'() () [(x) 1])":            "no matching syntax-case",
		"(syntax-case #'(1 2) () [(v v) 0])":       "duplicate pattern",
		"(syntax-case #'(1 2) () [(v ...) #'v])":   "missing ellipsis",
		"(syntax-case #'x (a a) [_ 1])":            "duplicate literal",
		"(with-syntax ([(x y) #'(1)]) #'x)":        "pattern mismatch",
		"(define-syntax f (lambda (s) #'(f))) (f)": "expansion limit",
		"(define-syntax f (lambda (s) (syntax-case s () [(_ x) (raise-syntax-error 'f \"invalid target\" s #'x)])))\n(f (+ 1 2))": ":2:4: f: invalid target",
	} {
		mustError(t, src, msg)
	}
}

func TestEvalSyntaxCaseModes(t *testing.T) {
	for _, src := range []string{
		`(define-syntax increment!
		  (lambda (stx)
		    (syntax-case stx ()
		      [(_ x) (identifier? #'x) #'(set! x (+ x 1))]
		      [_ (raise-syntax-error 'increment! "expected an identifier" stx)])))
		(define n 41) (increment! n) n`,
		`(define-syntax repeat
		  (lambda (stx)
		    (syntax-case stx ()
		      [(_ n body)
		       (with-syntax ([(expr ...) (make-list (syntax-e #'n) #'body)])
		         #'(begin expr ...))])))
		(define n 0) (repeat 3 (set! n (+ n 14))) n`,
		`(define-syntax aif
		  (lambda (stx)
		    (syntax-case stx ()
		      [(_ test yes no)
		       (with-syntax ([it (datum->syntax stx 'it)])
		         #'(let ((it test)) (if it yes no)))])))
		(aif 41 (+ it 1) 0)`,
	} {
		mustEval(t, src, "42")
		env, err := InitEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		c := env.parent.compiler
		c.opt = true
		for _, execute := range []bool{false, true} {
			v, err := run(c.typedStep(parseExpr(t, "(begin "+src+")"), NewEnvironment(env), nil, nil, execute))
			if err != nil || execute && Print(v) != "42" {
				t.Errorf("%s: got %s (%v)", src, Print(v), err)
			}
		}
	}
}

func TestEvalPhaseSeparation(t *testing.T) {
	for code, want := range map[string]string{
		"(define x 42) (define-for-syntax x 0) (define-syntax get (lambda (s) #'x)) (let ((x 1)) (get))":                          "42",
		"(define-for-syntax n 40) (begin-for-syntax (set! n (+ n 2))) (define-syntax get (lambda (s) (datum->syntax s n))) (get)": "42",
		"(define-for-syntax n 42) (let ((n 1)) (let-syntax ((m (lambda (s) (datum->syntax s n)))) (m)))":                          "42",
		"(define x 42) (defmacro old () x) (old)":                                                                                 "42",
		"(define-for-syntax n 42) (define-syntax m (lambda (s) (datum->syntax s n))) (macroexpand '(m))":                          "42",
		"(set! + -) (define-syntax m (lambda (s) (datum->syntax s (+ 40 2)))) (m)":                                                "42",
		"(begin-for-syntax (set! + -)) (+ 40 2)":                                                                                  "42",
		"(eval (core-expand '(begin (define-for-syntax n 42) (define-syntax m (lambda (s) (datum->syntax s n))) (m))))":           "42",
		"(define-for-syntax n 42) (let ((x 1)) (define-for-syntax n 0) x) (define-syntax m (lambda (s) (datum->syntax s n))) (m)": "42",
		"(define-for-syntax x 1) (define-syntax m (lambda (s) (begin (set! x (+ x 1)) (datum->syntax s x)))) (list (m) (m))":      "(listof 2 3)",
	} {
		mustEval(t, code, want)
	}
	for code, msg := range map[string]string{
		"(define (helper s) #'42) (define-syntax m helper)":                    "phase 1",
		"(define-for-syntax secret 42) secret":                                 "phase 0",
		"(define n 42) (begin-for-syntax (set! n 0))":                          "phase 1",
		"(define n 42) (define-syntax m (lambda (s) (datum->syntax s n))) (m)": "phase 1",
		"(define n 42) (define-syntax make (syntax-rules () ((_ m) (define-syntax m (lambda (s) (datum->syntax s n)))))) (make f) (f)": "phase 1",
		"(begin-for-syntax (define-for-syntax a 1))": "phase 2",
		"(core-expand '(begin (define-for-syntax private 42) 1)) (define-syntax m (lambda (s) (datum->syntax s private))) (m)": "phase 1",
		"(core-expand '(begin-for-syntax (error \"last form\")))":                                                              "last form",
	} {
		mustError(t, code, msg)
	}
}

func TestEvalPhaseModes(t *testing.T) {
	for _, src := range []string{
		`(define-for-syntax (double n) (* n 2))
		  (define-syntax twice (lambda (s) (syntax-case s ()
		    [(_ n) (datum->syntax s (double (syntax-e #'n)))])))
		  (twice 21)`,
		`(begin-for-syntax (define x 40))
		  (define x 2)
		  (define-syntax m (lambda (s) (with-syntax ([v (datum->syntax s x)]) #'(+ x v))))
		  (let ((x 99)) (m))`,
		`(define-for-syntax (wrap v) (with-syntax ([arg v]) #'(f arg)))
		  (define (f n) (+ n 1))
		  (define-syntax m (lambda (s) (syntax-case s () [(_ x) (wrap #'x)])))
		  (m 41)`,
		`(begin-for-syntax (define (transform s) (syntax-case s () [(_ x) #'(+ x 1)])))
		  (define-syntax f transform) (f 41)`,
	} {
		mustEval(t, src, "42")
		env, err := InitEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		c := env.parent.compiler
		c.opt = true
		for _, execute := range []bool{false, true} {
			v, err := run(c.typedStep(parseExpr(t, "(begin "+src+")"), NewEnvironment(env), nil, nil, execute))
			if err != nil || execute && Print(v) != "42" {
				t.Errorf("%s: got %s (%v)", src, Print(v), err)
			}
		}
	}
}

func TestEvalPhaseSession(t *testing.T) {
	for _, execute := range []bool{false, true} {
		env, err := InitEnvironment()
		if err != nil {
			t.Fatal(err)
		}
		c := env.parent.compiler
		session := new(typeSession)
		submit := func(code, want, fail string) {
			t.Helper()
			v, err := run(c.typedStep(parseExpr(t, code), env, nil, session, execute))
			if fail != "" {
				if err == nil || !strings.Contains(err.Error(), fail) {
					t.Errorf("%s: expected %s, got %v", code, fail, err)
				}
			} else if err != nil || want != "" && Print(v) != want {
				t.Errorf("%s: got %s (%v), want %s", code, Print(v), err, want)
			}
		}
		submit("(define-for-syntax n 42)", "", "")
		submit("n", "", "phase 0")
		submit("(define-syntax m (lambda (s) (datum->syntax s n)))", "", "")
		want := "'Integer"
		if execute {
			want = "42"
		}
		submit("(m)", want, "")
		submit("(define n 0)", "", "")
		submit("(m)", want, "")
		submit("(begin (define-for-syntax hidden 41) (define-syntax bad (lambda (s) #'1)) (string-length 2))", "", "type mismatch")
		submit("(bad)", "", "unbound type")
		submit("(begin-for-syntax hidden)", "", "phase 1")
		submit("(begin-for-syntax (error \"last form\"))", "", "last form")
		submit("(m)", want, "")
	}
}

func TestCompilerBootstrapExpander(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	c := env.parent.compiler
	if _, err = run(c.ready(func() evalStep { return returned(Boolean(true)) })); err != nil {
		t.Fatal(err)
	}
	first, err := buildExpander(c, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The source uses a local syntax-rules transformer. Breaking stage one's
	// rule compiler must prevent the source from rebuilding at stage two.
	broken := *first
	broken.compile.body = []Expr{parseExpr(t, `(error "broken expander")`)}
	if _, err = buildExpander(c, &broken); err == nil || !strings.Contains(err.Error(), "broken expander") {
		t.Fatalf("second generation bypassed its predecessor: %v", err)
	}
	second, err := buildExpander(c, first)
	if err != nil {
		t.Fatal(err)
	}
	if second.env == first.env || env.activeExpander() != nil {
		t.Fatal("generation leaked or reused an environment")
	}
	for _, engine := range []*schemeExpander{nil, first, second} {
		local := NewEnvironment(env)
		local.expander = engine
		for _, tc := range []struct{ src, want, failure string }{
			{"(define-syntax inc (syntax-rules () ((_ x) (+ x 1)))) (let ((+ -)) (inc 41))", "42", ""},
			{"(define-syntax twice (syntax-rules () ((_ x) (inc (inc x))))) (eval (macroexpand-all '(twice 40)))", "42", ""},
			{"(define-syntax select (syntax-rules (else) ((_ else) 1) ((_ x) 2))) (let ((else 0)) (select else))", "2", ""},
			{"(define-syntax rows (syntax-rules () ((_ ((x ...) ...)) (list (list x ...) ...)))) (rows ((1) () (2 3)))", "(listof (listof 1) (listof) (listof 2 3))", ""},
			{"(define-syntax parts (syntax-rules () ((_ #(a b) (x . y)) (+ a b y)))) (parts #(1 2) (3 . 39))", "42", ""},
			{"(define-syntax destruct (syntax-rules () ((_ a b) (let-values (((a b) (values 20 22))) (+ a b))))) (eval (core-expand '(destruct n m)))", "42", ""},
			{"(define-for-syntax delta 2) (define-syntax f (lambda (s) (syntax-case s () [(_ x) (identifier? #'x) #'0] [(_ x) (with-syntax ([n (datum->syntax s delta)]) #'(+ x n))]))) (f 40)", "42", ""},
			{"(define-syntax invalid (syntax-rules () ((_ v v) v)))", "", "duplicate pattern"},
			{"(define-syntax invalid (syntax-rules () ((_ v ...) v)))", "", "missing ellipsis"},
			{"(define-syntax zip (syntax-rules () ((_ (x ...) (y ...)) (list (+ x y) ...)))) (zip (1) ())", "", "inconsistent ellipsis"},
			{"(inc)", "", "no matching"},
			{"(define-syntax invalid (lambda (s) (syntax-case s () [(_ x) #'x]))) (invalid)", "", "no matching syntax-case"},
		} {
			v, err := run(await("result", sourceStep(tc.src, local), returned))
			if tc.failure != "" {
				if err == nil || !strings.Contains(err.Error(), tc.failure) {
					t.Errorf("%s: expected %s, got %v", tc.src, tc.failure, err)
				}
			} else if err != nil || Print(v) != tc.want {
				t.Errorf("%s: got %s (%v), want %s", tc.src, Print(v), err, tc.want)
			}
		}
		if engine != nil {
			m := local.bindings["inc"].(Macro)
			if m.rules.owner != engine || len(m.rules.rules) != 0 || m.rules.program.env == nil {
				t.Fatal("syntax-rules did not produce a Scheme procedure")
			}
		}
	}
}

func TestParseTopLevelForm(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"; 🙂\n(define x \"(\")\n'(a ; )\n (b @c)) (", "'(a ; )\n (b c))"},
		{"(a)@(b)", "(b)"},
		{"(a)@  (b)", "(a)"},
		{"#(1 @2)", "#(1 2)"},
		{"(a) ; @comment\n(b)", ""},
		{"(a) (b@", ""},
	} {
		before, after, _ := strings.Cut(tc.source, "@")
		got, err := topLevelForm(before+after, len(before))
		if got != tc.want || (err != nil) != (tc.want == "") {
			t.Errorf("%q: got %q, %v, want %q", tc.source, got, err, tc.want)
		}
	}
}

func TestEvalInspector(t *testing.T) {
	env, err := InitEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	if sig := bindingTypes(env, nil); sig["+"] != "(-> Number Number Number)" || !strings.Contains(sig["map"], "All") {
		t.Fatalf("missing primitive signatures: %v", sig)
	}
	code := "(define (id x) x)\n(id 42)"
	got, sig, err := inspectSource(env, "types", code)
	if err != nil || got != "Integer" || sig["id"] != "(All (A) (-> A A))" {
		t.Fatalf("%s %v %v", got, sig, err)
	}
	if _, err := env.Lookup("id"); err == nil {
		t.Fatal("analysis installed runtime binding")
	}
	if _, _, err := inspectSource(env, "types", "; 🙂\n(ann 1 String)"); err == nil || !strings.Contains(err.Error(), "<editor>:2:1") {
		t.Fatal(err)
	}
	for op, want := range map[string]string{"core-expand": "(define id (lambda (x) x))", "macroexpand-all": "(+ 1 2)"} {
		src := "(define (id x) x)"
		if op == "macroexpand-all" {
			src = "(define-syntax add (syntax-rules () ((_ x) (+ x 2)))) (add 1)"
		}
		text, _, err := inspectSource(env, op, src)
		if err != nil || !strings.Contains(text, want) {
			t.Errorf("%s: %s %v", op, text, err)
		}
	}
	tk := &Thunk{}
	p := &Pair{car: tk}
	p.cdr = p
	if text := preview(p, 3); !strings.Contains(text, "pending") || !strings.Contains(text, "…") || tk.state != thunkPending {
		t.Fatal(text)
	}
}

func TestParseInspectionTree(t *testing.T) {
	tree := inspectionTree(`(list "a )" #(1 2) [x])`)
	if got := fmt.Sprint(tree); got != `[( list "a )" [#( 1 2] [[ x]]` {
		t.Fatalf("unexpected inspection tree %s", got)
	}
	for _, src := range []string{"42", "(incomplete", "(a) (b)", strings.Repeat("(", 60) + strings.Repeat(")", 60)} {
		if inspectionTree(src) != nil {
			t.Errorf("expected text-only result for %q", src)
		}
	}
}
