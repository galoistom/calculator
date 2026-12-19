; Lower syntax-rules to a procedure over the same pattern and template
; nodes used by syntax-case. The macro keyword has already been resolved.
(define (compile-rules literals clauses)
  (define (compile-clause clause)
    (require-pattern (and (list? clause) (= (length clause) 2))
                     "expected (pattern template)")
    (define pat (car clause))
    (require-pattern (and (pair? pat) (symbol? (car pat)) (not (eq? (car pat) '...)))
                     "invalid pattern keyword")
    (define node (compile-node (cdr pat) literals null #f))
    (define template (compile-node (cadr clause) null (cadr node) #t))
    (cons node template))
  (define rules (map compile-clause clauses))
  (lambda (input context)
    (let try ((rest rules))
      (require-pattern (pair? rest) "no matching syntax-rules pattern")
      (define result (match-node (caar rest) input context))
      (if result (emit-node (cdar rest) result context)
          (try (cdr rest))))))

; The host step resolves a head and invokes at most one transformer.
; An expansion can itself produce another macro application.
(define (expand-head-loop step form once)
  (define result (step form))
  (if (and (car result) (not once))
      (expand-head-loop (car result) (cdr result) once)
      (cdr result)))

; Guards execute on the caller's machine. Return the selected expression
; and bindings together so the caller can evaluate the body in tail position.
(define (select-case input literals clauses outer context guard)
  (let try ((rest clauses))
    (if (null? rest) #f
        (let ((clause (car rest)))
          (define fields (if (bracket? clause) (bracket->list clause) clause))
          (require-pattern (and (list? fields)
                                (or (= (length fields) 2) (= (length fields) 3)))
                           "expected [pattern guard? result]")
          (define bindings (match-clause (car fields) literals input outer context))
          (cond ((not bindings) (try (cdr rest)))
                ((null? (cddr fields)) (cons bindings (cadr fields)))
                ((guard bindings (cadr fields)) (cons bindings (caddr fields)))
                (else (try (cdr rest))))))))
