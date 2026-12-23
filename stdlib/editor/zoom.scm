;; stdlib/editor/zoom.scm — Emacs-style text-scale (font zoom) commands and bindings.

(define (editor-apply-zoom! delta)
  (if (editor-zoom! delta)
      #t
      (editor-message! "Font zoom is only available in GUI mode (use terminal zoom in TUI)")))

(define-command 'text-scale-increase "Increase GUI font size by 1pt (C-x C-+ / C-x C-=)."
  (lambda () (editor-apply-zoom! 1)))

(define-command 'text-scale-decrease "Decrease GUI font size by 1pt (C-x C--)."
  (lambda () (editor-apply-zoom! -1)))

(define-command 'text-scale-reset "Reset GUI font size to default (C-x C-0)."
  (lambda () (editor-apply-zoom! 0)))

(cx-set-key! "C-+" 'text-scale-increase)
(cx-set-key! "C-=" 'text-scale-increase)
(cx-set-key! "C--" 'text-scale-decrease)
(cx-set-key! "C-0" 'text-scale-reset)
(global-set-key! "M-]" 'text-scale-increase)
(global-set-key! "M-[" 'text-scale-decrease)
