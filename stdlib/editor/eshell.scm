;; stdlib/editor/eshell.scm — Emacs Eshell mode with full normal buffer navigation
;; (C-p/C-n/C-f/C-b/C-s/C-r/C-o Flash/M-w all preserved!), M-p/M-n history,
;; inline Scheme VM eval for (...), built-ins (cd/pwd/clear/exit), and async ANSI streaming.

(define (eshell-emit-prompt!)
  (let ((prompt (eshell-prompt)))
    (editor-buffer-end!)
    (editor-insert! prompt)
    (eshell-set-prompt-offset! (editor-buffer-len))
    (editor-buffer-end!)))

(define (eshell-current-input)
  (let ((poff (eshell-prompt-offset))
        (blen (editor-buffer-len)))
    (if (>= blen poff)
        (editor-read-at poff (- blen poff))
        "")))

(define (eshell-replace-input! text)
  (let ((poff (eshell-prompt-offset))
        (blen (editor-buffer-len)))
    (if (> blen poff)
        (editor-delete! poff (- blen poff))
        #f)
    (editor-set-point! poff)
    (if (> (string-length text) 0)
        (editor-insert! text)
        #f)
    (editor-buffer-end!)))

(define (eshell-strip-prompt line)
  (let ((n (string-length line)))
    (let loop ((i 0))
      (cond
       ((> (+ i 3) n) (string-trim line))
       ((string=? (substring line i (+ i 3)) " $ ")
        (string-trim (substring line (+ i 3) n)))
       (else (loop (+ i 1)))))))

(define (eshell-append-output-line! text)
  (eshell-append-styled-line! "" text))

(define (eshell-append-styled-line! sgr text)
  (editor-buffer-end!)
  (if (> (string-length text) 0)
      (let ((body (if (string-ends-with? text "\n")
                      text
                      (string-append text "\n"))))
        (eshell-append-ansi! body sgr))
      #f))

(define eshell-popup-prev-buffer #f)
(define eshell-popup-opened-split #f)

(define (eshell-popup-close!)
  (cond
   ((and (editor-float-buffer-visible?)
         (equal? (editor-float-buffer-name) "*eshell*"))
    (set! eshell-popup-opened-split #f)
    (editor-float-buffer-close!)
    (editor-init-mode!)
    (editor-message! "Hid *eshell*"))
   (else
    (let ((was-split eshell-popup-opened-split)
          (prev eshell-popup-prev-buffer))
      (set! eshell-popup-opened-split #f)
      (cond
       ((and was-split (> (editor-window-count) 1))
        (editor-delete-window!)
        (editor-init-mode!)
        (editor-message! "Hid *eshell*"))
       ((and prev (member prev (editor-list-buffers)))
        (editor-switch-buffer! prev)
        (editor-init-mode!)
        (editor-message! "Hid *eshell*"))
       (else
        (call-command 'previous-buffer)
        (editor-init-mode!)
        (editor-message! "Hid *eshell*")))))))

(define-command 'eshell-toggle "Toggle a centered floating *eshell* window (C-c o / M-`). Preserves *eshell* session."
  (lambda ()
    (cond
     ((and (editor-float-buffer-visible?)
           (equal? (editor-float-buffer-name) "*eshell*"))
      (eshell-popup-close!))
     ((string=? (editor-buffer-name) "*eshell*")
      (eshell-popup-close!))
     (else
      (let ((start-dir (let ((p (editor-buffer-path)))
                         (if (> (string-length p) 0)
                             (editor-path-dir p)
                             (editor-cwd))))
            (existed (member "*eshell*" (editor-list-buffers))))
        (set! eshell-popup-prev-buffer (editor-buffer-name))
        (set! eshell-popup-opened-split #f)
        (editor-float-buffer-open! "*eshell*" "*eshell* (C-c o hide)")
        (if existed
            (begin
              (editor-buffer-end!)
              (editor-init-mode!))
            (begin
              (eshell-init! start-dir)
              (eshell-emit-prompt!)
              (editor-init-mode!)))
        (editor-message! "Floating *eshell* (C-c o / M-` / C-c C-q to hide, exit to kill)"))))))

(define-command 'eshell-popup-quit "Hide the active popup *eshell* window without killing the shell (C-c C-q)."
  (lambda ()
    (if (or (and (editor-float-buffer-visible?)
                 (equal? (editor-float-buffer-name) "*eshell*"))
            (string=? (editor-buffer-name) "*eshell*"))
        (eshell-popup-close!)
        (editor-message! "Not in *eshell*"))))

(define (eshell-new-buffer-name)
  (let ((bufs (editor-list-buffers)))
    (let loop ((n 2))
      (let ((cand (string-append "*eshell*<" (number->string n) ">")))
        (if (member cand bufs)
            (loop (+ n 1))
            cand)))))

(define (eshell-start-buffer! buf-name start-dir)
  (editor-new-buffer! buf-name "")
  (eshell-init! start-dir)
  (eshell-emit-prompt!)
  (editor-init-mode!)
  (editor-message! (string-append "Started " buf-name " (C-t search history, M-p/M-n cycle, C-c C-c interrupt)")))

(define-command 'eshell "Open or switch to *eshell* (C-u C-c e or C-c e inside eshell opens a new *eshell*<N>)."
  (lambda ()
    (if (editor-float-buffer-visible?)
        (editor-float-buffer-close!)
        #f)
    (let* ((cur (editor-buffer-name))
           (in-eshell? (or (string=? cur "*eshell*")
                           (string-starts-with? cur "*eshell*<")))
           (start-dir (let ((p (editor-buffer-path)))
                        (if (> (string-length p) 0)
                            (editor-path-dir p)
                            (editor-cwd)))))
      (cond
       ((or (prefix-arg-present?) in-eshell?)
        (eshell-start-buffer! (eshell-new-buffer-name) start-dir))
       ((member "*eshell*" (editor-list-buffers))
        (editor-switch-buffer! "*eshell*")
        (editor-init-mode!)
        (editor-message! "Switched to *eshell*"))
       (else
        (eshell-start-buffer! "*eshell*" start-dir))))))

(define-command 'eshell-send-input "Execute command at eshell prompt, or copy earlier line to bottom prompt (RET)."
  (lambda ()
    (cond
     ((eshell-running?)
      (editor-message! "Command still running (C-c C-c to interrupt)"))
     ((< (editor-point) (eshell-prompt-offset))
      ;; On an earlier line: copy that command down to the active prompt!
      (let* ((line-no (car (editor-point-line-col)))
             (line-text (editor-buffer-line line-no))
             (cmd (eshell-strip-prompt line-text)))
        (eshell-replace-input! cmd)))
     (else
      (let ((input (string-trim (eshell-current-input))))
        (editor-buffer-end!)
        (editor-insert! "\n")
        (eshell-reset-history!)
        (cond
         ((= (string-length input) 0)
          (eshell-emit-prompt!))
         ;; Inline Scheme expression: evaluate directly on the Bytecode VM!
         ((string-starts-with? input "(")
          (eshell-add-history! input)
          (let ((res (editor-eval-vm input)))
            (if (eq? (car res) 'ok)
                (eshell-append-styled-line! "32" (cadr res))
                (eshell-append-styled-line! "1;31" (string-append "Error: " (cadr res))))
            (eshell-emit-prompt!)))
         (else
          (eshell-add-history! input)
          (let* ((bi (eshell-run-builtin input))
                 (handled (car bi))
                 (out (cadr bi))
                 (clear? (caddr bi))
                 (quit? (cadddr bi))
                 (err (car (cddddr bi))))
            (if handled
                (cond
                 (quit?
                  (let ((was-split eshell-popup-opened-split))
                    (set! eshell-popup-opened-split #f)
                    (editor-kill-buffer! "*eshell*")
                    (if (and was-split (> (editor-window-count) 1))
                        (editor-delete-window!)
                        #f)
                    (editor-init-mode!)
                    (editor-message! "Exited *eshell*")))
                 (clear?
                  (if (> (editor-buffer-len) 0)
                      (editor-delete! 0 (editor-buffer-len))
                      #f)
                  (eshell-emit-prompt!))
                 (else
                  (if err
                      (eshell-append-styled-line! "1;31" (string-append "Error: " err))
                      (eshell-append-styled-line! "1;36" out))
                  (eshell-emit-prompt!)))
                (let ((started (eshell-run-async! input)))
                  (if (and (pair? started) (eq? (car started) 'error))
                      (begin
                        (eshell-append-styled-line! "1;31" (string-append "Error: " (cadr started)))
                        (eshell-emit-prompt!))
                      #t)))))))))))

(define-command 'eshell-bol "Jump to start of eshell input after prompt; second press jumps to col 0 (C-a)."
  (lambda ()
    (maybe-clear-shift-mark!)
    (let* ((pt (editor-point))
           (poff (eshell-prompt-offset))
           (cur-line (car (editor-point-line-col)))
           (last-line (- (editor-buffer-line-count) 1)))
      (if (= cur-line last-line)
          (cond
           ((> pt poff) (editor-set-point! poff))
           ((= pt poff) (editor-line-start!))
           (else (editor-set-point! poff)))
          (editor-line-start!)))))

(define-command 'eshell-previous-input "Recall previous eshell command from history (M-p)."
  (lambda ()
    (let ((prev (eshell-history-prev (eshell-current-input))))
      (if prev
          (eshell-replace-input! prev)
          (editor-message! "Beginning of history")))))

(define-command 'eshell-next-input "Recall next eshell command from history (M-n)."
  (lambda ()
    (let ((nxt (eshell-history-next)))
      (if nxt
          (eshell-replace-input! nxt)
          (editor-message! "End of history")))))

(define-command 'eshell-backspace "Delete backward char while respecting eshell prompt boundary and auto-pairs (DEL)."
  (lambda ()
    (let ((pt (editor-point))
          (poff (eshell-prompt-offset)))
      (if (> pt poff)
          (if (and editor-auto-pair-enabled
                   (= (current-prefix-arg) 1)
                   (editor-auto-pair-backspace!))
              #t
              (editor-delete-backward!))
          (editor-message! "At prompt boundary")))))

(define-command 'eshell-history-search "Search and recall eshell command history with fuzzy popup (C-t)."
  (lambda ()
    (let ((hist (eshell-history)))
      (if (null? hist)
          (editor-message! "Eshell history is empty")
          (ido-start!
           "Eshell history: "
           (lambda () (eshell-history))
           (lambda (chosen)
             (if (and (string? chosen) (> (string-length chosen) 0))
                 (eshell-replace-input! chosen)
                 #f))
           (list (cons 'category 'eshell-history)
                 (cons 'initial (eshell-current-input))
                 (cons 'popup-open? #t)))))))

(define-command 'eshell-backward-kill-word "Delete backward N words in eshell without crossing the prompt boundary (C-DEL / M-DEL)."
  (lambda ()
    (let* ((pt (editor-point))
           (poff (eshell-prompt-offset)))
      (if (> pt poff)
          (let ((n (current-prefix-arg)))
            (let loop ((i 0) (acc ""))
              (if (>= i n)
                  (if (> (string-length acc) 0)
                      (kill-ring-record! acc)
                      #f)
                  (let ((killed (editor-backward-kill-word! poff)))
                    (if (> (string-length killed) 0)
                        (loop (+ i 1) (string-append killed acc))
                        (loop n acc))))))
          (editor-message! "Beginning of input")))))

(define-command 'eshell-complete-input "Complete command, env var, Scheme expr, or path at eshell prompt (TAB)."
  (lambda ()
    (editor-complete-at-point!)))

(define-command 'eshell-interrupt "Interrupt the active async eshell subprocess (C-c C-c)."
  (lambda ()
    (if (eshell-interrupt!)
        (editor-message! "Interrupted")
        (editor-message! "No running process"))))

;; Global eshell entry points
(cc-set-key! "e" 'eshell)
(cc-set-key! "o" 'eshell-toggle)
(global-set-key! "M-`" 'eshell-toggle)

;; eshell-mode bindings (deliberately preserving C-p/C-n/C-f/C-b/C-s/C-r/C-o/M-w!)
(mode-set-key! 'eshell-mode "RET" 'eshell-send-input)
(mode-set-key! 'eshell-mode "C-a" 'eshell-bol)
(mode-set-key! 'eshell-mode "C-t" 'eshell-history-search)
(mode-set-key! 'eshell-mode "M-p" 'eshell-previous-input)
(mode-set-key! 'eshell-mode "M-n" 'eshell-next-input)
(mode-set-key! 'eshell-mode "TAB" 'eshell-complete-input)
(mode-set-key! 'eshell-mode "DEL" 'eshell-backspace)
(mode-set-key! 'eshell-mode "BACKSPACE" 'eshell-backspace)
(mode-set-key! 'eshell-mode "M-DEL" 'eshell-backward-kill-word)
(mode-set-key! 'eshell-mode "M-BACKSPACE" 'eshell-backward-kill-word)
(mode-set-key! 'eshell-mode "C-DEL" 'eshell-backward-kill-word)
(mode-set-key! 'eshell-mode "C-BACKSPACE" 'eshell-backward-kill-word)
(mode-set-key! 'eshell-mode "C-c C-c" 'eshell-interrupt)
(mode-set-key! 'eshell-mode "C-c C-q" 'eshell-popup-quit)
