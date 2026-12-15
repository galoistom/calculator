; A small source-to-source pass over quote, lambda, function definitions,
; ordinary let and calls. Compile the matcher once before walking the tree.
(eval
 (core-expand
  '(define (desugar code)
     (match code
       [`(quote ,_) code]
       [`(define (,name . ,params) ,body ..1)
        `(define ,name (lambda ,params ,@(map desugar body)))]
       [`(lambda ,params ,body ..1)
        `(lambda ,params ,@(map desugar body))]
       [`(let ((,names ,rhs) ...) ,body ..1)
        `((lambda ,names ,@(map desugar body)) ,@(map desugar rhs))]
       [(? list? items) (map desugar items)]
       [_ code]))))

(define program
  (desugar '(define (plus-two x)
              (let ((y 2)) (+ x y)))))
(write program)
(newline)
(eval program)
(plus-two 40)
