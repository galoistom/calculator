(define-data (Tree A)
  [Leaf A]
  [Node (Tree A) (Tree A)])

(define (tree-sum tree)
  (match tree
    [(Leaf x) (+ x 0)]
    [(Node left right) (+ (tree-sum left) (tree-sum right))]))

(tree-sum (Node (Leaf 19) (Leaf 23)))
