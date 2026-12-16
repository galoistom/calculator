; Schemes and alias templates use the same capture-free substitution.
(define (replace-bound body keys args)
  (define vars (map (lambda (key arg) (cons (cadr key) arg)) keys args))
  (type-map (lambda (x)
              (define hit (and (type-tag? x 'Bound) (assv (cadr x) vars)))
              (if hit (cdr hit) x)) body))

(define (specialize scheme args)
  (cond ((not (type-tag? scheme 'All)) (error "inst expects a polymorphic value"))
        ((not (= (length args) (length (cadr scheme)))) (error "inst arity mismatch"))
        (else (replace-bound (caddr scheme) (cadr scheme) args))))

(define (alias-header form headers)
  (if (and (list? form) (= (length form) 3)) #t (error "invalid define-type"))
  (define spec (cadr form))
  (define parts (if (symbol? spec) (list spec) spec))
  (if (and (list? parts) (pair? parts) (symbol? (car parts))) #t
      (error "invalid type alias" spec))
  (define name (car parts))
  (if (or (assq name headers) (assq name fixed-arities) (memq name atomic-types)
          (memq name '(_ TVar Bound Hole All quote U -> Vector List Tuple)))
      (error "duplicate or reserved type alias" name) #t)
  (define (param acc x)
    (if (and (type-variable-name? x) (not (assq x acc)))
        (cons (cons x (fresh-node 'Bound)) acc)
        (error "invalid or duplicate type parameter" x)))
  (list name (reverse (fold param null (cdr parts))) form))

(define (alias-entry t aliases)
  (assq (if (symbol? t) t (car t)) aliases))
; Data entries have no alias body. Their fifth field holds the closed
; set of constructors, with field types scoped over the family parameters.
(define (data-entry? entry) (and entry (not (caddr entry))))
(define (alias-ref? t aliases)
  (define entry (alias-entry t aliases))
  (and entry (not (data-entry? entry))))
(define (type-args t) (if (symbol? t) null (cdr t)))

; Follow only paths without a data constructor. For an exposed parameter,
; resume at the argument in the caller's path, so Id (Id T) terminates.
(define (check-guard entry aliases)
  (define (walk t path)
    (define ref (alias-entry t aliases))
    (cond ((data-entry? ref) null)
          ((type-tag? t 'Bound) (list t))
          ((type-tag? t 'U) (fold-right append null (map (lambda (x) (walk x path)) (cdr t))))
          (ref
           (define name (car ref))
           (if (memq name path) (error "unguarded recursive type alias" name) #t)
           (define exposed (walk (caddr ref) (cons name path)))
           (fold-right append null
             (map (lambda (key arg) (if (member key exposed) (walk arg path) null))
                  (cadr ref) (type-args t))))
          (else null)))
  (walk (caddr entry) (list (car entry))))

(define (recursive-alias? entry aliases)
  (define (walk t seen)
    (define ref (alias-entry t aliases))
    (or (and ref (eq? (car ref) (car entry)))
        (and ref (not (data-entry? ref)) (not (memq (car ref) seen))
             (walk (caddr ref) (cons (car ref) seen)))
        (and (pair? t) (not (memq (car t) '(Bound quote)))
             (some-type? (lambda (x) (walk x seen)) (cdr t)))))
  (walk (caddr entry) null))

; Collect headers before parsing bodies to allow mutual recursion.
(define (extend-aliases previous forms)
  (define headers previous)
  (define (header form)
    (define h (at-type-source form alias-header form headers))
    (set! headers (cons h headers))
    h)
  (define fresh (map header forms))
  (define (compile h)
    (define read (scoped-type-reader headers (cadr h) #t))
    (define (field datum)
      (define t (read datum))
      (if (pair? (type-free (monotype t))) (error "unbound type in alias or data" (car h)) t))
    (define keys (map cdr (cadr h)))
    (define body (caddr (caddr h)))
    (if (eq? (car (caddr h)) 'define-data)
        (list (car h) keys #f #t
              (map (lambda (row) (cons (car row) (map field (cdr row)))) body))
        (list (car h) keys (field body))))
  (define entries (map (lambda (h) (at-type-source (caddr h) compile h)) fresh))
  (define aliases (append entries previous))
  (define (finish entry h)
    (if (data-entry? entry) entry
        (begin
          (at-type-source (caddr h) check-guard entry aliases)
          (append entry (list (recursive-alias? entry aliases))))))
  (append (map finish entries fresh) previous))

; Preserve recursive names below constructors. Only expose the outer
; layer when a check needs to inspect the structure of a named type.
(define (expand-type t aliases expose)
  (define (expand x) (expand-type x aliases #f))
  (define ref (alias-entry t aliases))
  (cond ((null? aliases) t)
        ((and ref (not (data-entry? ref)) (or expose (not (cadddr ref))))
         (expand-type (replace-bound (caddr ref) (cadr ref) (map expand (type-args t)))
                      aliases expose))
        ((or (symbol? t) (memq (car t) '(Bound Hole TVar quote))) t)
        ((type-tag? t 'All) (list 'All (cadr t) (expand (caddr t))))
        ((type-tag? t 'U)
         (union-type (map (lambda (x) (expand-type x aliases expose)) (cdr t))))
        (else (cons (car t) (map expand (cdr t))))))

(define (parse-annotation datum aliases params)
  (define t (expand-type ((scoped-type-reader aliases params #f) datum) aliases #f))
  (if (type-tag? t 'All)
      (if (null? (type-free (monotype (caddr t)))) t (error "unbound type in All"))
      (monotype t)))
