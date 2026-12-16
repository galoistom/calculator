; Substitutions are simultaneous maps from variable IDs to monotypes.
; Compose after before so applying the result once performs both steps.
(define (type-apply subst t)
  (define (replace node)
    (define entry (and (type-var? node) (assv (cadr node) subst)))
    (if entry (cdr entry) node))
  (if (null? subst) t (type-map replace t)))

(define (type-compose after before)
  (append (map (lambda (entry) (cons (car entry) (type-apply after (cdr entry)))) before)
          (filter (lambda (entry) (not (assv (car entry) before))) after)))

; A hole becomes a flexible variable only when generating constraints.
; Its reserved ID cannot collide with any other inference variable.
(define (monotype t)
  (if (type-tag? t 'All) (error "instantiate All before unification")
      (type-map (lambda (x) (if (type-tag? x 'Hole) (list 'TVar (cadr x)) x)) t)))

(define (type-equation left right source)
  (tuple (monotype left) (monotype right) source))

(define (type-solve equations) (solve-equations equations type-conflict))

(define (solve-equations equations report)
  (define (solve subst equation)
    (define [a b source] equation)
    (define left (type-apply subst a))
    (define right (type-apply subst b))
    (define (fail reason)
      (define show (make-type-printer))
      (report source reason (show left) (show right)))
    (define (bind var t)
      (if (memv (cadr var) (type-free t)) (fail "occurs check failed")
          (type-compose (list (cons (cadr var) t)) subst)))
    (cond ((equal? left right) subst)
          ((and (type-var? left) (type-var? right) (< (cadr left) (cadr right)))
           (bind right left))
          ((type-var? left) (bind left right))
          ((type-var? right) (bind right left))
          ((or (type-tag? left 'Bound) (type-tag? right 'Bound)
               (symbol? left) (symbol? right) (not (eq? (car left) (car right))))
           (fail "type mismatch"))
          ((not (= (length left) (length right))) (fail "arity mismatch"))
          (else
           (fold solve subst
                 (map (lambda (x y) (tuple x y source)) (cdr left) (cdr right))))))
  (fold solve null equations))

(define (type-unify a b)
  (define parse (make-type-reader))
  (define left (monotype (parse a)))
  (define right (monotype (parse b)))
  (define subst (type-solve (list (type-equation left right (if (pair? a) a b)))))
  ((make-type-printer) (type-apply subst left)))
