; Expansion helpers and runtime code can use the same name.
(begin-for-syntax
  (define offset 2))
(define-for-syntax (adjust n)
  (+ n offset))

(define offset 40)
(define-syntax adjusted
  (lambda (stx)
    (syntax-case stx ()
      [(_ n)
       (with-syntax ([delta (datum->syntax stx (adjust (syntax-e #'n)))])
         #'(+ offset delta))])))

; The template keeps its definition-site binding for offset.
(let ((offset 1000))
  (adjusted 0))
