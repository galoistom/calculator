; Monotypes are atomic symbols or (constructor argument ...). Internal
; nodes (TVar id), (Hole id) and (Bound id) share a private ID supply.
; Only TVar participates in substitution. All quantifies Bound nodes.
(define next-type-id 0)
(define (fresh-node tag)
  (set! next-type-id (+ next-type-id 1))
  (list tag next-type-id))
(define (fresh-type) (fresh-node 'TVar))
(define (type-tag? t tag) (and (pair? t) (eq? (car t) tag)))
(define (type-var? t) (type-tag? t 'TVar))

(define atomic-types
  '(Boolean True False Char String Symbol Syntax Null Pair Void Port EOF
    Integer Rational Real Complex Number Any Nothing Dynamic))
(define fixed-arities '((Pairof . 2) (Listof . 1) (Vectorof . 1) (Promise . 1)))

; Reserve A through Z, followed optionally by decimal digits, for variables.
(define (type-variable-name? name)
  (and (symbol? name)
       (let* ((s (symbol->string name)) (n (string-length s)))
         (and (> n 0)
              (char<=? #\A (string-ref s 0)) (char<=? (string-ref s 0) #\Z)
              (let loop ((i 1))
                (or (= i n)
                    (and (char<=? #\0 (string-ref s i)) (char<=? (string-ref s i) #\9) (loop (+ i 1)))))))))

; One reader per inference problem. Names are shared across equations,
; while every explicit placeholder gets a distinct identity.
(define (make-type-reader) (scoped-type-reader null null #f))
(define (scoped-type-reader aliases initial template)
  (define free null)
  (define (variable name bound)
    (define found (or (assq name bound) (assq name free)))
    (if found (cdr found)
        (let ((t (fresh-type)))
          (set! free (cons (cons name t) free))
          t)))
  (define (quantify acc name)
    (if (and (type-variable-name? name) (not (assq name acc)))
        (cons (cons name (fresh-node 'Bound)) acc)
        (error "invalid or duplicate type parameter" name)))
  (define (parse t bound top)
    (cond ((eq? t '_) (fresh-node 'Hole))
          ((memq t atomic-types) t)
          ((and (symbol? t) (assq t bound)) (cdr (assq t bound)))
          ((and (symbol? t) (assq t aliases))
           (if (null? (cadr (assq t aliases))) t (error "type alias arity mismatch" t)))
          ((type-variable-name? t) (variable t bound))
          ((not (and (pair? t) (list? t) (symbol? (car t))))
           (error "invalid type expression" t))
          ((and (eq? (car t) 'quote) (= (length t) 2) (symbol? (cadr t))) t)
          ((eq? (car t) 'U)
           ; Validate cycles before a wider union arm can hide them.
           (define members (map (lambda (arg) (parse arg bound #f)) (cdr t)))
           (if template (cons 'U members) (union-type members)))
          ((eq? (car t) 'All)
           (if (and top (= (length t) 3) (list? (cadr t)) (pair? (cadr t)))
               (let ((vars (reverse (fold quantify null (cadr t)))))
                 (list 'All (map cdr vars) (parse (caddr t) (append vars bound) #f)))
               (error "expected a top-level (All (variables ...) type)")))
          (else
           (define name (car t))
           (define arity (assq name fixed-arities))
           (cond (arity (if (= (length (cdr t)) (cdr arity)) #t
                            (error "type constructor arity mismatch" name)))
                 ((eq? name '->) (if (null? (cdr t)) (error "missing result type") #t))
                 ((memq name '(Tuple Vector List)) #t)
                 ((assq name aliases)
                  (if (= (length (cdr t)) (length (cadr (assq name aliases)))) #t
                      (error "type alias arity mismatch" name)))
                 (else (error "unknown type constructor" name)))
           (cons name (map (lambda (arg) (parse arg bound #f)) (cdr t))))))
  (lambda (datum)
    (if (cyclic-type? datum) (error "cyclic type expression") (parse datum initial #t))))

; Traverse leaves without treating constructor names or binder lists as
; variables. Bound IDs are rigid even when their printed names coincide.
(define (type-map leaf t)
  (cond ((symbol? t) t)
        ((memq (car t) '(TVar Hole Bound)) (leaf t))
        ((type-tag? t 'U) (union-type (map (lambda (x) (type-map leaf x)) (cdr t))))
        ((type-tag? t 'All) (list 'All (cadr t) (type-map leaf (caddr t))))
        (else (cons (car t) (map (lambda (x) (type-map leaf x)) (cdr t))))))

(define (type-free t)
  (define (visit ids x)
    (cond ((type-var? x) (if (memv (cadr x) ids) ids (cons (cadr x) ids)))
          ((or (symbol? x) (memq (car x) '(Bound Hole))) ids)
          ((type-tag? x 'All) (visit ids (caddr x)))
          (else (fold visit ids (cdr x)))))
  (reverse (visit null t)))

(define (type-letter index)
  (define letter (string (integer->char (+ 65 (remainder index 26)))))
  (string->symbol (if (< index 26) letter
                      (string-append letter (number->string (quotient index 26))))))

(define (make-type-printer)
  (define names null)
  (define (label node)
    (if (type-tag? node 'Hole) '_
        (let ((found (assv (cadr node) names)))
          (if found (cdr found)
              (let ((name (type-letter (length names))))
                (set! names (cons (cons (cadr node) name) names))
                name)))))
  (lambda (t)
    (if (type-tag? t 'All)
        (list 'All (map label (cadr t)) (type-map label (caddr t)))
        (type-map label t))))

(define (type-normalize datum)
  ((make-type-printer) ((make-type-reader) datum)))
