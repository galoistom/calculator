(define (reverse xs)
  (fold (lambda (acc x) (cons x acc)) null xs))

; Copy the leading lists, sharing the final argument even for dotted tails.
(define (append . lists)
  (define (prepend-list tail xs)
    (fold (lambda (acc x) (cons x acc)) tail (reverse xs)))
  (if (null? lists)
      null
      (let ((backwards (reverse lists)))
        (fold prepend-list (car backwards) (cdr backwards)))))

(define (search-list same? key xs association?)
  (if (list? xs)
      (let loop ((rest xs))
        (cond ((null? rest) #f)
              ((same? key (if association? (caar rest) (car rest)))
               (if association? (car rest) rest))
              (else (loop (cdr rest)))))
      (error "expected a finite proper list")))

(define (memq key xs) (search-list eq? key xs #f))
(define (memv key xs) (search-list eqv? key xs #f))
(define (member key xs) (search-list equal? key xs #f))
(define (assq key xs) (search-list eq? key xs #t))
(define (assv key xs) (search-list eqv? key xs #t))
(define (assoc key xs) (search-list equal? key xs #t))

(define (make-list n value)
  (if (and (integer? n) (exact? n) (>= n 0))
      (let loop ((i n) (out null))
        (if (= i 0) out (loop (- i 1) (cons value out))))
      (error "make-list expects a non-negative exact integer")))
