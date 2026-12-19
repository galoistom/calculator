; Validate the target while expanding the macro.
(define-syntax increment!
  (lambda (stx)
    (syntax-case stx ()
      [(_ x) (identifier? #'x)
       #'(set! x (+ x 1))]
      [_ (raise-syntax-error 'increment! "expected an identifier" stx)])))

; Build one copy per iteration at expansion time. An empty begin is
; invalid in Core, so give the zero-iteration case a value.
(define-syntax repeat
  (lambda (stx)
    (syntax-case stx ()
      [(_ n body)
       (let ((count (syntax-e #'n)))
         (if (and (integer? count) (exact? count) (>= count 0))
             (with-syntax ([(expr ...) (make-list count #'body)])
               #'(begin #f expr ...))
             (raise-syntax-error 'repeat "expected a non-negative integer literal" stx #'n)))])))

(define counter 39)
(repeat 3 (increment! counter))
counter
