; The same source runs first in the interpreter, then as its own Core
; Scheme output. Keep compiler identifiers private to each generation.
(define (body forms)
  (if (null? forms) (error "missing body")
      (if (null? (cdr forms)) (car forms)
          (cons (core-id 'begin) forms))))

(define (closure params expr)
  (list (core-id 'lambda) params expr))

; Evaluate a test once. Keep fallback and recipient expressions in the
; original environment even when they contain internal definitions.
(define (cond-test test recipient rest)
  (define tmp (gensym))
  (define fallback (gensym))
  (define receiver (gensym))
  (define params (if recipient (list tmp fallback receiver) (list tmp fallback)))
  (define success (if recipient (list (list (core-id 'core-run) receiver) tmp) tmp))
  (define proc (closure params (list (core-id 'if) tmp success
                                     (list (core-id 'core-run) fallback))))
  (define next (closure null rest))
  (if recipient (list proc test next (closure null (car recipient)))
      (list proc test next)))

(define (lower-cond clauses)
  (if (null? clauses) #f
      (let ((rest (lower-cond (cdr clauses))))
        (match (car clauses)
          [(list 'else expr ..1) #:when (null? (cdr clauses)) (body expr)]
          [(cons 'else _) (error "cond: invalid else")]
          [(list test) (cond-test test #f rest)]
          [(list test '=> receiver) (cond-test test (list receiver) rest)]
          [(list* _ '=> _) (error "cond: => requires one recipient")]
          [(cons test expr) (list (core-id 'if) test (body expr) rest)]
          [_ (error "cond: invalid clause")]))))

; Template construction uses protected primitives, including a snapshot
; of each splice before later unquotes can mutate its source list.
(define (quoted datum) (list (core-id 'quote) datum))

(define (template-join head tail level depth)
  (if (and (= level 1) (pair? head) (eq? (car head) 'unquote-splicing))
      (if (and (list? head) (= (length head) 2))
          (list (core-id 'core-append) (list (core-id 'core-splice) (cadr head)) tail)
          (error "invalid unquote-splicing"))
      (list (core-id 'cons) (template head level depth) tail)))

(define (template x level depth)
  (cond ((>= depth 512) (error "quasiquote depth limit exceeded"))
        ((vector? x)
         (list (core-id 'list->vector)
               (fold-right (lambda (item tail) (template-join item tail level (+ depth 1)))
                           (quoted null) (vector->list x))))
        ((not (pair? x)) (quoted x))
        ((memq (car x) '(quasiquote unquote unquote-splicing))
         (if (and (list? x) (= (length x) 2)) #t (error "invalid quasiquote escape"))
         (let ((next (if (eq? (car x) 'quasiquote) (+ level 1) (- level 1))))
           (if (= next 0)
               (if (eq? (car x) 'unquote-splicing)
                   (error "unquote-splicing outside sequence") (cadr x))
               (list (core-id 'cons) (quoted (car x))
                     (list (core-id 'cons) (template (cadr x) next (+ depth 1))
                           (quoted null))))))
        (else (template-join (car x) (template (cdr x) level (+ depth 1))
                             level (+ depth 1)))))

(define (lower-binding op args ctx define?)
  (if (< (length args) 2) (error "missing binding value") #t)
  (define target (car args))
  (define shorthand (and define? (pair? target)))
  (if (or shorthand (= (length args) 2)) #t (error "expected one binding value"))
  (define local (if define? (child-scope ctx) ctx))
  (define id (bind-target local (if shorthand (car target) target) define?))
  (define rhs (if shorthand (closure (cdr target) (body (cdr args))) (cadr args)))
  (list op id (lower rhs local)))

(define (lower-rec op args ctx)
  (if (< (length args) 2) (error "letrec: missing body") #t)
  (match (car args)
    [(list (list (? symbol? name) rhs) ...)
     (define local (child-scope ctx))
     ; Install the whole group before visiting any initializer.
     (define ids (map (lambda (id) (bind-target local id #t)) name))
     (list op (map (lambda (id value) (list id (lower value local))) ids rhs)
           (lower (body (cdr args)) local))]
    [_ (error "letrec: expected (name value) bindings")]))

; Only explicit transformer declarations run during expansion.
(define (lower-block forms ctx)
  ; Force the previous scope transition even at the end of a submission.
  ctx
  (if (null? forms) null
      (let ((first (car forms)))
        (define tag (syntax-tag ctx first))
        (if (memq tag '(define-syntax defmacro begin-for-syntax define-for-syntax))
            (cons (quoted 'ok) (lower-block (cdr forms) (install-syntax ctx first)))
            (let ((code (lower first ctx)))
              (cons code (lower-block (cdr forms)
                                     (if (eq? (syntax-tag ctx code) 'define)
                                         (mask-definition ctx (cadr code)) ctx))))))))

(define (lower-form tag form ctx)
  (define op (car form))
  (define args (cdr form))
  (cond ((memq tag '(quote syntax)) form)
        ((eq? tag 'lambda)
         (if (< (length args) 2) (error "lambda: missing body") #t)
         (define local (child-scope ctx))
         (define params (bind-formals local (car args)))
         (list op params (lower (body (cdr args)) local)))
        ((eq? tag 'begin) (cons op (lower-block args ctx)))
        ((eq? tag 'if) (cons op (map (lambda (x) (lower x ctx)) args)))
        ((memq tag '(define set!)) (lower-binding op args ctx (eq? tag 'define)))
        ((eq? tag 'letrec) (lower-rec op args ctx))
        ((eq? tag 'cond) (lower (lower-cond args) ctx))
        ((eq? tag 'quasiquote)
         (if (= (length args) 1) (lower (template (car args) 1 0) ctx)
             (error "quasiquote expects one argument")))
        ((memq tag '(let-syntax letrec-syntax))
         (if (< (length args) 2) (error "missing body") #t)
         (lower (list (closure null (body (cdr args))))
                (syntax-scope ctx tag (car args))))
        ((memq tag '(unquote unquote-splicing)) (error "unquote outside quasiquote"))
        ((memq tag '(define-syntax defmacro begin-for-syntax define-for-syntax syntax-rules))
         (error "transformer requires a core expansion sequence"))
        (else (map (lambda (x) (lower x ctx)) form))))

(define (lower expr parent)
  (define [form ctx] (expand-head parent expr))
  (if (pair? form)
      (attach-origin ctx (lower-form (syntax-tag ctx form) form ctx))
      (resolve-name ctx form)))
