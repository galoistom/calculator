;; stdlib/editor/org.scm — Org-mode outline navigation, TODO cycling, heading promotion/demotion.

(define-command 'org-mode "Enable Org major mode."
  (lambda ()
    (set-editor-mode! 'org-mode)
    (editor-message! "Enabled org-mode")))

(define-command 'org-next-heading "Jump to next Org heading (C-c C-n in org-mode)."
  (lambda ()
    (let ((next (editor-org-next-heading)))
      (if next
          (editor-set-point! (editor-line-col->offset next 0))
          (editor-message! "No next heading")))))

(define-command 'org-prev-heading "Jump to previous Org heading (C-c C-p in org-mode)."
  (lambda ()
    (let ((prev (editor-org-prev-heading)))
      (if prev
          (editor-set-point! (editor-line-col->offset prev 0))
          (editor-message! "No previous heading")))))

(define-command 'org-todo "Cycle Org heading TODO state: none -> TODO -> DONE -> none (C-c C-t)."
  (lambda ()
    (let ((state (editor-org-cycle-todo!)))
      (if state
          (editor-message! (if (= (string-length state) 0) "TODO cleared" (string-append "State: " state)))
          (editor-message! "Not on an Org heading")))))

(define-command 'org-insert-heading "Insert a new Org heading at the same level (M-RET in org-mode)."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (editor-org-insert-heading!))))

(define-command 'org-promote "Promote current Org heading by one level (M-LEFT in org-mode)."
  (lambda ()
    (if (editor-org-promote!)
        (editor-message! "Promoted heading")
        (editor-message! "Cannot promote heading"))))

(define-command 'org-demote "Demote current Org heading by one level (M-RIGHT in org-mode)."
  (lambda ()
    (if (editor-org-demote!)
        (editor-message! "Demoted heading")
        (editor-message! "Not on an Org heading"))))

(define-command 'org-toggle-inline-images "Toggle inline image display in org-mode (C-c C-x C-v)."
  (lambda ()
    (inline-images-toggle!)))

;; org-mode keybindings
(mode-set-key! 'org-mode "C-c C-n" 'org-next-heading)
(mode-set-key! 'org-mode "C-c C-p" 'org-prev-heading)
(mode-set-key! 'org-mode "C-c C-t" 'org-todo)
(mode-set-key! 'org-mode "C-c C-x C-v" 'org-toggle-inline-images)
(mode-set-key! 'org-mode "M-RET" 'org-insert-heading)
(mode-set-key! 'org-mode "M-LEFT" 'org-promote)
(mode-set-key! 'org-mode "M-RIGHT" 'org-demote)
