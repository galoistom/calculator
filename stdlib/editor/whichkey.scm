;; stdlib/editor/whichkey.scm — Which-key prefix discovery hints (C-h ? / M-x which-key-show-prefix).
;; Pure Core Scheme compatible with fast_lower.go (no macros / match).

(define which-key-enabled #t)
(define which-key-prev-buffer #f)
(define which-key-prev-mode #f)
(define which-key-created-split? #f)

(define-command 'which-key-mode "Toggle which-key prefix hints."
  (lambda ()
    (set! which-key-enabled (not which-key-enabled))
    (editor-message! (if which-key-enabled
                         "Which-key mode enabled"
                         "Which-key mode disabled"))))

;; Return sorted list of (subkey . label) pairs for all bindings directly under
;; `prefix` across global, active major mode, and active minor/overlay keymaps
;; (minor modes override major mode, which overrides global).
;; Deeper nested keymaps are grouped under "+prefix".
(define (which-key-apply-node keys km acc add-entries)
  (let ((node (if km (keymap-lookup km keys) #f)))
    (cond
     ((keymap-node? node) (add-entries (cdr node) acc))
     (node null)
     (else acc))))

(define (which-key-prefix-entries prefix)
  (let* ((trimmed (string-trim (editor->string prefix)))
         (keys (if (= (string-length trimmed) 0)
                   null
                   (split-key-sequence trimmed)))
         (mkm (alist-get editor-mode-keymaps editor-current-mode))
         (add-entries
          (lambda (sub acc)
            (let loop ((rest sub) (out acc))
              (if (null? rest)
                  out
                  (let* ((entry (car rest))
                         (k (car entry))
                         (v (cdr entry))
                         (label (if (keymap-node? v)
                                    "+prefix"
                                    (editor->string v))))
                    (loop (cdr rest) (alist-set out k label)))))))
         (base (which-key-apply-node
                keys
                mkm
                (which-key-apply-node keys editor-global-keymap null add-entries)
                add-entries))
         (merged
          (let loop ((rest (reverse editor-minor-mode-keymaps)) (acc base))
            (if (null? rest)
                acc
                (let* ((spec (cdar rest))
                       (active? (car spec))
                       (km (cdr spec)))
                  (loop (cdr rest)
                        (if (and active? (active?))
                            (which-key-apply-node keys km acc add-entries)
                            acc)))))))
    (sort-list merged (lambda (a b) (string<? (car a) (car b))))))

(define (which-key-pad-right s width)
  (let ((n (string-length s)))
    (if (>= n width)
        s
        (string-append s (make-string (- width n) #\space)))))

(define (which-key-format-entry entry)
  (string-append (car entry) " -> " (cdr entry)))

;; Format prefix entries into compact multi-column rows suitable for a floating
;; window, *Which-Key* buffer, or echo-area fallback.
(define (which-key-format-lines prefix width)
  (let ((entries (which-key-prefix-entries prefix)))
    (if (null? entries)
        (list (string-append "No bindings under "
                             (if (= (string-length (string-trim (editor->string prefix))) 0)
                                 "<top-level>"
                                 (string-trim (editor->string prefix)))))
        (let* ((cells (map which-key-format-entry entries))
               (max-len (let loop ((rest cells) (m 0))
                          (if (null? rest)
                              m
                              (let ((n (string-length (car rest))))
                                (loop (cdr rest) (if (> n m) n m))))))
               (avail (max 20 width))
               (col-w (min avail (max 12 (+ max-len 3))))
               (cols (max 1 (quotient avail col-w))))
          (let row-loop ((rest cells) (rows null))
            (if (null? rest)
                (reverse rows)
                (let col-loop ((rem rest) (c 0) (line ""))
                  (if (or (null? rem) (>= c cols))
                      (row-loop rem (cons (string-trim line) rows))
                      (let* ((cell (car rem))
                             (padded (if (or (= (+ c 1) cols) (null? (cdr rem)))
                                         cell
                                         (which-key-pad-right cell col-w))))
                        (col-loop (cdr rem) (+ c 1) (string-append line padded)))))))))))

(define (which-key-format-buffer prefix width)
  (let* ((trimmed (string-trim (editor->string prefix)))
         (header (if (= (string-length trimmed) 0)
                     "=== Which-Key: Top-Level Bindings ===\n\n"
                     (string-append "=== Which-Key: " trimmed " ===\n\n")))
         (lines (which-key-format-lines trimmed width))
         (body (let loop ((rest lines) (acc header))
                 (if (null? rest)
                     acc
                     (loop (cdr rest) (string-append acc (car rest) "\n"))))))
    (string-append body "\n[q: quit]\n")))

(define (which-key-show-buffer! title content)
  (let ((cur (editor-buffer-name)))
    (if (and (not (string=? cur "*Which-Key*"))
             (not (string=? cur "*Help*"))
             (not (string=? cur "*Bindings*")))
        (begin
          (set! which-key-prev-buffer cur)
          (set! which-key-prev-mode editor-current-mode))
        #f))
  (editor-float-buffer-open! "*Which-Key*" title)
  (editor-set-read-only! #f)
  (editor-delete! 0 (editor-buffer-len))
  (editor-insert! content)
  (editor-set-read-only! #t)
  (editor-buffer-start!)
  (set! editor-current-mode 'which-key-mode)
  (editor-mode-name! "Which-Key")
  (editor-message! title))

(define-command 'which-key-quit-window "Close *Which-Key* popup window (q)."
  (lambda ()
    (if (editor-float-buffer-visible?)
        (begin
          (editor-float-buffer-close!)
          (if which-key-prev-mode
              (begin
                (set! editor-current-mode which-key-prev-mode)
                (editor-mode-name! (editor->string which-key-prev-mode)))
              (editor-init-mode!)))
        (cond
         ((and which-key-created-split? (> (editor-window-count) 1))
          (set! which-key-created-split? #f)
          (editor-delete-window!)
          (editor-init-mode!))
         ((and which-key-prev-buffer (member which-key-prev-buffer (editor-list-buffers)))
          (editor-switch-buffer! which-key-prev-buffer)
          (editor-init-mode!))
         (else
          (editor-kill-buffer! (editor-buffer-name))
          (editor-init-mode!))))
    (editor-message! "")))

(mode-set-key! 'which-key-mode "q" 'which-key-quit-window)
(mode-set-key! 'which-key-mode "ESC" 'which-key-quit-window)
(mode-set-key! 'which-key-mode "C-g" 'which-key-quit-window)
(mode-set-key! 'which-key-mode "n" 'next-line)
(mode-set-key! 'which-key-mode "j" 'next-line)
(mode-set-key! 'which-key-mode "p" 'previous-line)
(mode-set-key! 'which-key-mode "k" 'previous-line)

(define (which-key-show-prefix-for! prefix)
  (let* ((trimmed (string-trim (editor->string prefix)))
         (label (if (= (string-length trimmed) 0) "top-level" trimmed))
         (content (which-key-format-buffer trimmed 80)))
    (which-key-show-buffer! (string-append "Which-Key: " label) content)))

(define-command 'which-key-show-top-level "Display top-level prefix key hints in *Which-Key* (C-h ?)."
  (lambda ()
    (which-key-show-prefix-for! "")))

(define-command 'which-key-show-prefix "Prompt for a key prefix and display its bindings in *Which-Key*."
  (lambda ()
    (simple-minibuffer-start!
     "Which-Key prefix (e.g. C-c, C-x, C-c d): " "" 'which-key-prefix
     (lambda (prefix)
       (which-key-show-prefix-for! prefix)))))

(ch-set-key! "?" 'which-key-show-top-level)
