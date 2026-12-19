; A test returns its value type and two alists of facts keyed by binding
; ID. Only stable identifiers can acquire facts. In particular, reading a
; mutable slot twice need not give the same value.
(define predicate-types
  '((number? . Number) (complex? . Number) (real? . Real) (rational? . Real)
    (string? . String) (symbol? . Symbol) (char? . Char) (boolean? . Boolean)
    (syntax? . Syntax) (null? . Null)))

(define (unknown-type? t)
  (or (type-var? t) (memq t '(Any Dynamic))))

; Return the part of t consistent with the selected outcome. Where a
; complement cannot be expressed, retain the original type.
(define (occurrence-type t pred positive)
  (define (known matches)
    (if (eq? positive (if matches #t #f)) t 'Nothing))
  (define entry (assq pred predicate-types))
  (cond
    ((type-tag? t 'U)
     (union-type (map (lambda (x) (occurrence-type x pred positive)) (cdr t))))
    ((eq? pred 'truth)
     (cond ((eq? t 'Boolean) (if positive 'True 'False))
           ((unknown-type? t) (if positive t 'False))
           (else (known (not (eq? t 'False))))))
    ((and (memq pred '(pair? null?)) (type-tag? t 'Listof))
     (if (eq? positive (eq? pred 'null?)) 'Null t))
    ((and (eq? pred 'null?) (type-tag? t 'List)) (known (null? (cdr t))))
    ((unknown-type? t)
     (cond ((and positive entry) (cdr entry))
           ((and positive (eq? pred 'pair?)) 'Pair)
           (else t)))
    (entry
     (define target (cdr entry))
     (cond ((subtype? t target) (known #t))
           ((subtype? target t) (if positive target t))
           (else (known #f))))
    ((eq? pred 'pair?)
     (known (subtype? t 'Pair)))
    ((eq? pred 'list?)
     (if (or (eq? t 'Pair) (type-tag? t 'Pairof)) t
         (known (or (eq? t 'Null) (type-tag? t 'List) (type-tag? t 'Listof)))))
    ((eq? pred 'vector?) (known (or (type-tag? t 'Vector) (type-tag? t 'Vectorof))))
    ((eq? pred 'tuple?) (known (type-tag? t 'Tuple)))
    ((eq? pred 'promise?) (known (type-tag? t 'Promise)))
    ((eq? pred 'procedure?) (known (type-tag? t '->)))
    ; integer? also accepts inexact integral values. It cannot prove
    ; that an index meets the runtime's exact-integer requirement.
    ((eq? pred 'integer?)
     (cond ((eq? t 'Integer) (known #t))
           ((numeric-type? t) (if positive (if (eq? t 'Rational) 'Integer 'Real) t))
           (else (known #f))))
    (else t)))

; At a join only facts valid on both paths survive. A later test of a
; binding shadows its earlier fact in the same path.
(define (common-facts left right)
  (define (join acc entry)
    (define id (car entry))
    (define other (assv id right))
    (if (or (not other) (assv id acc)) acc
        (cons (cons id (union-type (list (cdr entry) (cdr other)))) acc)))
  (fold join null left))

(define (test-flow expr env infer resolve written)
  (define (facts id pred positive)
    (define entry (and (number? id) (not (memv id written)) (assv id env)))
    (if entry
        (let* ((old (resolve (cdr entry))) (new (occurrence-type old pred positive)))
          (if (or (eq? new 'Nothing) (equal? old new) (type-tag? old 'All)) null
              (list (cons id new)))) null))
  (define (test x local) (test-flow x local infer resolve written))
  (cond
    ((type-tag? expr 'and)
     (define [first yes no] (test (cadr expr) env))
     (define [rest pass fail] (test (caddr expr) (append yes env)))
     (define t (resolve first))
     (tuple (union-type (list (occurrence-type t 'truth #f)
                              (if (eq? t 'False) 'Nothing rest)))
            (append pass yes) (common-facts no (append fail yes))))
    ((type-tag? expr 'or)
     (define [first yes no] (test (cadr expr) env))
     (define [rest pass fail] (test (caddr expr) (append no env)))
     (define t (resolve first))
     (tuple (union-type (list (occurrence-type t 'truth #t)
                              (if (eq? (occurrence-type t 'truth #f) 'Nothing) 'Nothing rest)))
            (common-facts yes (append pass no)) (append fail no)))
    ((and (type-tag? expr 'call) (eq? (cadr expr) 'not) (= (length expr) 3))
     (define [t yes no] (test (caddr expr) env))
     (tuple 'Boolean no yes))
    (else
     (define t (infer expr env))
     (define unary (and (type-tag? expr 'call) (= (length expr) 3) (symbol? (cadr expr))))
     (define id (if unary (caddr expr) expr))
     (define pred (if unary (cadr expr) 'truth))
     (tuple t (facts id pred #t) (facts id pred #f)))))
