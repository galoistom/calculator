; Private derived forms used by core-expand. Ordinary evaluation keeps
; on-demand expansion so unused code never runs a transformer.
(define-syntax let
  (syntax-rules ()
    ((_ ((name value) ...) body ...)
     ((lambda (name ...) body ...) value ...))
    ((_ loop ((name value) ...) body ...)
     ((letrec ((loop (lambda (name ...) body ...))) loop) value ...))))

(define-syntax let*
  (syntax-rules ()
    ((_ () body ...) ((lambda () body ...)))
    ((_ (binding rest ...) body ...)
     (let (binding) (let* (rest ...) body ...)))))

(define-syntax and
  (syntax-rules ()
    ((_) #t)
    ((_ x) x)
    ((_ x y rest ...) (if x (and y rest ...) #f))))

(define-syntax or
  (syntax-rules ()
    ((_) #f)
    ((_ x) x)
    ((_ x y rest ...)
     ((lambda (saved fallback)
        (if saved saved (core-run fallback)))
      x (lambda () (or y rest ...))))))

(define-syntax delay
  (syntax-rules ()
    ((_ expr) (make-promise (lambda () expr)))))

(define-syntax define-values
  (syntax-rules ()
    ((_ (name ...) rhs) (define [name ...] rhs))))

(define-syntax let-values
  (syntax-rules ()
    ((_ (((name ...) rhs) ...) body ...)
     (let (([name ...] rhs) ...) body ...))))
