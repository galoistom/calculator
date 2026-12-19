; The host classifies original nodes by lexical binding, not spelling.
; Keep quoted data, binding targets and parameter lists opaque.
(define (optimize-core root tag guard)
  (define (literal? x)
    (or (boolean? x) (number? x) (char? x)))

  (define (sequence xs)
    (define first (walk (car xs)))
    (cond ((null? (cdr xs)) (list first))
          ((literal? first) (sequence (cdr xs)))
          (else (cons first (sequence (cdr xs))))))

  (define (binding row)
    (list (car row) (walk (cadr row))))

  ; Only reduce a direct unary lambda when the result is a scalar.
  ; Never copy an argument expression or move a free identifier.
  (define (application form)
    (define op (walk (car form)))
    (define args (map walk (cdr form)))
    (define (keep) (with-origin form (cons op args)))
    (if (and (pair? (car form)) (eq? (tag (car form)) 'lambda)
             (= (length args) 1)
             (pair? (cadr op)) (null? (cdr (cadr op)))
             (symbol? (car (cadr op))))
        (let ((body (caddr op)) (param (car (cadr op))))
          (cond ((literal? body) (guard form body))
                ((and (same-id? param body) (literal? (car args))) (guard form (car args)))
                (else (keep))))
        (keep)))

  (define (walk form)
    (if (not (pair? form)) form
        (let ((kind (tag form)) (op (car form)) (args (cdr form)))
          (cond
            ((memq kind '(quote syntax)) form)
            ((eq? kind 'if)
             (define test (walk (car args)))
             (if (literal? test)
                 (guard form (walk (if test (cadr args) (caddr args))))
                 (with-origin form (list op test (walk (cadr args)) (walk (caddr args))))))
            ((eq? kind 'begin)
             (define body (sequence args))
             (guard form (if (null? (cdr body)) (car body)
                             (with-origin form (cons op body)))))
            ((memq kind '(lambda define set!))
             (with-origin form (list op (car args) (walk (cadr args)))))
            ((memq kind '(let letrec))
             (with-origin form (list op (map binding (car args)) (walk (cadr args)))))
            (else (application form))))))
  (walk root))
