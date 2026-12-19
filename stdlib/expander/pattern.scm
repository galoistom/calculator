; This transformer is used by the expander itself. Its definition and
; calls must be expanded afresh when building the next generation.
(define-syntax require-pattern
  (syntax-rules ()
    ((_ test message) (if test #t (error message)))))

(define (literal-id? ids id)
  (and (pair? ids) (or (same-id? (car ids) id) (literal-id? (cdr ids) id))))

; Nodes contain a tag, the variables beneath it and two operands.
; A variable entry is (identifier rank . value). Rank counts ellipses.
(define (lookup-id id entries)
  (cond ((null? entries) #f)
        ((same-id? id (caar entries)) (car entries))
        (else (lookup-id id (cdr entries)))))

(define (compile-node source literals bindings template?)
  (define seen null)
  (define (leaf kind value) (list kind null value #f))
  (define (identifier id depth)
    (require-pattern (not (eq? id '...)) "misplaced ellipsis")
    (cond
      (template?
       (define entry (lookup-id id bindings))
       (if entry
           (begin
             (require-pattern (<= (cadr entry) depth) "missing ellipsis")
             (list 'capture (list entry) id #f))
           (leaf 'introduce id)))
      ((literal-id? literals id) (leaf 'literal id))
      ((eq? id '_) (leaf 'ignore id))
      (else
       (require-pattern (not (lookup-id id seen)) "duplicate pattern variable")
       (define entry (list id depth))
       (set! seen (cons entry seen))
       (list 'capture (list entry) id depth))))
  (define (walk x depth)
    (cond
      ((symbol? x) (identifier x depth))
      ((or (vector? x) (bracket? x))
       (define child (walk (if (vector? x) (vector->list x) (bracket->list x)) depth))
       (list (if (vector? x) 'vector 'bracket) (cadr child) child #f))
      ((pair? x)
       (define repeat (and (pair? (cdr x)) (eq? (cadr x) '...)))
       (define rest (if repeat (cddr x) (cdr x)))
       (require-pattern (or template? (not repeat) (null? rest))
                        "pattern ellipsis must be final")
       (define head (walk (car x) (if repeat (+ depth 1) depth)))
       (define tail (walk rest depth))
       (define vars (append (cadr head) (cadr tail)))
       (if repeat
           (let ((drivers (filter (lambda (v) (> (cadr v) depth)) (cadr head))))
             (require-pattern (or (not template?) (pair? drivers))
                              "ellipsis needs a repeated pattern variable")
             (list 'many vars head tail drivers))
           (list 'pair vars head tail x)))
      (else (leaf 'constant x))))
  (walk source 0))
