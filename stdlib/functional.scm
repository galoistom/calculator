(define fold-left fold)
(define (fold-right f init xs)
  (fold (lambda (acc x) (f x acc)) init (reverse xs)))

(define (reduce f xs)
  (if (null? xs)
      (error "reduce expects a nonempty list")
      (fold f (car xs) (cdr xs))))

(define (compose f g)
  (lambda args (f (apply g args))))

(define (curry f)
  (lambda (x) (lambda (y) (f x y))))

(define (flip f)
  (lambda (x y) (f y x)))

(define (partial f . prefix)
  (lambda args (apply f (append prefix args))))
