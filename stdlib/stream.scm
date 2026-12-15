; A stream is empty or a pair with a strict head and a promised tail.
; Procedure arguments are already lazy, so stream-cons can be first class.
(define empty-stream null)
(define stream-null? null?)
(define (stream? s)
  (or (null? s) (and (pair? s) (promise? (cdr s)))))

(define (stream-cons head tail)
  (cons head (delay tail)))

(define (stream-car s)
  (if (and (pair? s) (stream? s))
      (car s)
      (error "stream-car expects a nonempty stream")))

(define (stream-cdr s)
  (if (and (pair? s) (stream? s))
      (let ((tail (force (cdr s))))
        (if (stream? tail) tail (error "invalid stream tail")))
      (error "stream-cdr expects a nonempty stream")))

(define (list->stream xs)
  (define (build rest)
    (if (null? rest)
        empty-stream
        (stream-cons (car rest) (build (cdr rest)))))
  (if (list? xs) (build xs) (error "list->stream expects a finite list")))

(define (stream . xs) (list->stream xs))

(define (integers-from n)
  (stream-cons n (integers-from (+ n 1))))

(define (stream-iterate f seed)
  (stream-cons seed (stream-iterate f (f seed))))

(define (stream-count-check n)
  (if (and (integer? n) (exact? n) (>= n 0))
      #t
      (error "expected a non-negative exact integer stream index or count")))

; Force the accumulator before advancing, and never inspect the tail
; of the last requested element.
(define (stream-take s n)
  (stream-count-check n)
  (let loop ((rest s) (left n) (acc null))
    acc
    (if (or (zero? left) (null? rest))
        (reverse acc)
        (loop (stream-cdr rest) (- left 1) (cons (stream-car rest) acc)))))

(define (stream-drop s n)
  (stream-count-check n)
  (let loop ((rest s) (left n))
    (cond ((not (stream? rest)) (error "stream-drop expects a stream"))
          ((or (zero? left) (null? rest)) rest)
          (else (loop (stream-cdr rest) (- left 1))))))

(define (stream-ref s index)
  (let ((rest (stream-drop s index)))
    (if (null? rest)
        (error "stream-ref index out of bounds")
        (stream-car rest))))

; Stop at the shortest input. Inspect tails left to right, stopping
; immediately when one ends, even if a later tail would fail.
(define (stream-map f first . others)
  (define (advance inputs)
    (let loop ((xs inputs) (acc null))
      acc
      (if (null? xs)
          (build (reverse acc))
          (let ((next (stream-cdr (car xs))))
            (if (null? next)
                empty-stream
                (loop (cdr xs) (cons next acc)))))))
  (define (build inputs)
    (stream-cons (apply f (map stream-car inputs))
                 (advance inputs)))
  (let ((inputs (cons first others)))
    (if (memq empty-stream inputs) empty-stream (build inputs))))

(define (stream-filter pred s)
  (cond ((null? s) empty-stream)
        ((pred (stream-car s))
         (stream-cons (stream-car s) (stream-filter pred (stream-cdr s))))
        (else (stream-filter pred (stream-cdr s)))))

(define (stream-append . streams)
  (define (join s more)
    (cond ((null? s) (start more))
          ((not (stream? s)) (error "stream-append expects streams"))
          ((null? more) s)
          (else (stream-cons (stream-car s) (join (stream-cdr s) more)))))
  (define (start rest)
    (if (null? rest) empty-stream (join (car rest) (cdr rest))))
  (start streams))

; These consumers require a finite input.
(define (stream-fold f init s)
  (let loop ((acc init) (rest s))
    acc
    (if (null? rest)
        acc
        (loop (f acc (stream-car rest)) (stream-cdr rest)))))

(define (stream->list s)
  (reverse (stream-fold (lambda (acc x) (cons x acc)) null s)))

(define (stream-for-each f s)
  (if (null? s)
      'ok
      (begin (f (stream-car s)) (stream-for-each f (stream-cdr s)))))
