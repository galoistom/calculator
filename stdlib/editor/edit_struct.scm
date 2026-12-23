;; stdlib/editor/edit_struct.scm — Rectangle column editing & code folding commands.

;; ---------------------------------------------------------------------------
;; Rectangle Column Editing
;; ---------------------------------------------------------------------------

(define-command 'kill-rectangle "Kill the region-rectangle and save it for yanking (C-x r k)."
  (lambda ()
    (rectangle-kill!)))

(define-command 'delete-rectangle "Delete the region-rectangle without saving it (C-x r d)."
  (lambda ()
    (rectangle-delete!)))

(define-command 'yank-rectangle "Yank the last killed rectangle with upper-left corner at point (C-x r y)."
  (lambda ()
    (rectangle-yank!)))

(define-command 'string-rectangle "Replace rectangle contents on each line with prompted string (C-x r t)."
  (lambda ()
    (simple-minibuffer-start!
     "String rectangle: " "" 'string-rectangle
     (lambda (text)
       (rectangle-string! text)))))

(define-command 'open-rectangle "Blank out the region-rectangle, shifting text right (C-x r o)."
  (lambda ()
    (rectangle-open!)))

;; ---------------------------------------------------------------------------
;; Code Folding
;; ---------------------------------------------------------------------------

(define-command 'fold-toggle "Toggle code fold at point (C-c f t)."
  (lambda ()
    (fold-toggle!)))

(define-command 'fold-collapse-all "Collapse all foldable blocks in the current buffer (C-c f C)."
  (lambda ()
    (fold-collapse-all!)))

(define-command 'fold-expand-all "Expand all collapsed blocks in the current buffer (C-c f O)."
  (lambda ()
    (fold-expand-all!)))

;; ---------------------------------------------------------------------------
;; Keybindings (collision-free with core, search, ido, compile, eshell, dired, org, scheme, lsp)
;; ---------------------------------------------------------------------------

(global-set-key! "C-x r k" 'kill-rectangle)
(global-set-key! "C-x r d" 'delete-rectangle)
(global-set-key! "C-x r y" 'yank-rectangle)
(global-set-key! "C-x r t" 'string-rectangle)
(global-set-key! "C-x r o" 'open-rectangle)

(global-set-key! "C-c f t" 'fold-toggle)
(global-set-key! "C-c f C" 'fold-collapse-all)
(global-set-key! "C-c f O" 'fold-expand-all)
