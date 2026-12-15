; Evaluate the key even when the only clause is else. Use one fresh
; binding so every test observes the same value in the lazy evaluator.
(defmacro case (key . clauses)
  (define tmp (gensym))
  (define (clause c)
    (cond ((or (not (list? c)) (< (length c) 2))
           (error "case expects a datum list and a body"))
          ((eq? (car c) 'else) c)
          ((list? (car c))
           `((,memv ,tmp ',(car c)) ,@(cdr c)))
          (else (error "case expects a datum list"))))
  (if (null? clauses)
      (error "case expects clauses")
      `(let ((,tmp ,key))
         (begin ,tmp (cond ,@(map clause clauses))))))

; A strict list builds all initial/step values in the old environment.
; apply then transfers those values in tail position to the next iteration.
(defmacro do (bindings termination . commands)
  (define loop (gensym))
  (define (check b)
    (if (and (list? b)
             (or (= (length b) 2) (= (length b) 3))
             (symbol? (car b)))
        true
        (error "do expects (variable init [step])")))
  (define (step b)
    (if (= (length b) 3) (caddr b) (car b)))
  (define (unique names)
    (cond ((null? names) true)
          ((memq (car names) (cdr names)) (error "do duplicate variable"))
          (else (unique (cdr names)))))
  (if (and (list? bindings) (list? termination) (pair? termination))
      (begin
        (for-each check bindings)
        (unique (map car bindings))
        `(letrec ((,loop
                   (lambda ,(map car bindings)
                     (if ,(car termination)
                         ,(if (null? (cdr termination))
                              'false
                              `(begin ,@(cdr termination)))
                         (begin
                           ,@commands
                           (,apply ,loop (,list ,@(map step bindings))))))))
           (,apply ,loop (,list ,@(map cadr bindings)))))
      (error "do expects bindings and a termination clause")))
