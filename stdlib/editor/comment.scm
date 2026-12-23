;; stdlib/editor/comment.scm — comment-dwim, comment-line, comment-region commands and keybindings.

(define-command 'comment-dwim "Toggle comment on active region or current line (M-;)."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((n (editor-comment-dwim!)))
          (if (= n 0)
              (editor-message! "No comment syntax for current mode")
              #t)))))

(define-command 'comment-line "Toggle comment on the current line (C-x C-;)."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((n (editor-comment-line!)))
          (if (= n 0)
              (editor-message! "No comment syntax for current mode")
              #t)))))

(define-command 'comment-region "Toggle comment on the active region (C-c ;)."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((n (editor-comment-dwim!)))
          (if (= n 0)
              (editor-message! "No comment syntax for current mode")
              #t)))))

(global-set-key! "M-;" 'comment-dwim)
(global-set-key! "C-x C-;" 'comment-line)
(global-set-key! "C-c ;" 'comment-region)
