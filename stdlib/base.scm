; This dialect represents booleans with the symbols true and false.
(define (boolean? x) (or (eq? x true) (eq? x false)))
(define (identity x) x)
