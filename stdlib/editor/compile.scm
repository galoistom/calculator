;; stdlib/editor/compile.scm — Async compilation-mode, grep-mode, shell-command (M-!),
;; unified diff-buffer-with-file (C-c =), and global error navigation (M-g n / M-g p / C-x `).

(define compile-prev-buffer #f)
(define diff-prev-buffer #f)

(define (compile-jump-to-loc! loc)
  (if (not loc)
      #f
      (let* ((file (car loc))
             (line (cadr loc))
             (col (caddr loc))
             (msg (cadddr loc))
             (cur (editor-buffer-name)))
        ;; If currently in *compilation* or *grep* and split, open target in other window.
        (if (and (or (string=? cur "*compilation*") (string=? cur "*grep*"))
                 (> (editor-window-count) 1))
            (editor-other-window! 1)
            #f)
        (editor-open-file! file)
        (editor-record-file-stamp!)
        (editor-init-mode!)
        (let* ((l0 (max 0 (- line 1)))
               (c0 (max 0 (- col 1)))
               (off (editor-line-col->offset l0 c0)))
          (editor-set-point! off)
          (editor-message!
           (string-append file ":" (number->string line) ":" (number->string col)
                          (if (> (string-length msg) 0) (string-append ": " msg) "")))
          #t))))

(define (compile-run-cmd! cmd)
  (let ((cur (editor-buffer-name)))
    (if (and (not (string=? cur "*compilation*")) (not (string=? cur "*grep*")))
        (set! compile-prev-buffer cur)
        #f))
  (let ((res (editor-compile-start! cmd)))
    (editor-init-mode!)
    (if (and (pair? res) (eq? (car res) 'error))
        (editor-message! (string-append "Compile error: " (cadr res)))
        (editor-message! (string-append "Compiling: " cmd)))))

(define-command 'compile "Run a compilation command asynchronously into *compilation* (C-x c)."
  (lambda ()
    (let* ((last (editor-compile-last-cmd))
           (init (if (> (string-length last) 0) last "go test ./...")))
      (simple-minibuffer-start!
       "Compile command: " init 'compile
       (lambda (cmd)
         (let ((trimmed (string-trim cmd)))
           (if (= (string-length trimmed) 0)
               (editor-message! "Cancelled")
               (compile-run-cmd! trimmed))))))))

(define-command 'recompile "Re-run the last compilation command (g in compilation-mode)."
  (lambda ()
    (let ((last (editor-compile-last-cmd)))
      (if (> (string-length last) 0)
          (compile-run-cmd! last)
          (call-command 'compile)))))

(define-command 'kill-compilation "Terminate the running compilation process (C-c C-k)."
  (lambda ()
    (if (editor-compile-kill!)
        (editor-message! "Compilation killed")
        (editor-message! "No running compilation"))))

(define-command 'goto-error "Jump to the file:line:col error on the current line (RET in compilation-mode)."
  (lambda ()
    (let* ((line (car (editor-point-line-col)))
           (loc (editor-error-at-line line)))
      (if loc
          (compile-jump-to-loc! loc)
          (editor-message! "No error location on this line")))))

(define-command 'next-error "Jump to the next error location from *compilation* or *grep* (M-g n / C-x `)."
  (lambda ()
    (let ((loc (editor-next-error!)))
      (if loc
          (compile-jump-to-loc! loc)
          (editor-message! "No more errors")))))

(define-command 'previous-error "Jump to the previous error location from *compilation* or *grep* (M-g p)."
  (lambda ()
    (let ((loc (editor-prev-error!)))
      (if loc
          (compile-jump-to-loc! loc)
          (editor-message! "No previous errors")))))

(define-command 'compilation-quit "Close *compilation*/*grep* window or return to previous buffer (q)."
  (lambda ()
    (if (> (editor-window-count) 1)
        (begin
          (editor-delete-window!)
          (editor-init-mode!))
        (if (and compile-prev-buffer (member compile-prev-buffer (editor-list-buffers)))
            (begin
              (editor-switch-buffer! compile-prev-buffer)
              (editor-init-mode!))
            (begin
              (editor-kill-buffer!)
              (editor-init-mode!))))
    (editor-message! "")))

(define-command 'grep "Run grep asynchronously into *grep* with error navigation (M-x grep)."
  (lambda ()
    (simple-minibuffer-start!
     "Run grep: " "grep -rn " 'grep
     (lambda (cmd)
       (let ((trimmed (string-trim cmd)))
         (if (= (string-length trimmed) 0)
             (editor-message! "Cancelled")
             (begin
               (let ((cur (editor-buffer-name)))
                 (if (and (not (string=? cur "*compilation*")) (not (string=? cur "*grep*")))
                     (set! compile-prev-buffer cur)
                     #f))
               (let ((res (editor-grep-start! trimmed)))
                 (editor-init-mode!)
                 (if (and (pair? res) (eq? (car res) 'error))
                     (editor-message! (string-append "Grep error: " (cadr res)))
                     (editor-message! (string-append "Running: " trimmed)))))))))))

(define (string-has-newline? s)
  (let ((n (string-length s)))
    (let loop ((i 0))
      (cond ((>= i n) #f)
            ((char=? (string-ref s i) #\newline) #t)
            (else (loop (+ i 1)))))))

(define-command 'shell-command "Execute a shell command and display its output (M-!)."
  (lambda ()
    (simple-minibuffer-start!
     "Shell command: " "" 'shell
     (lambda (cmd)
       (let ((trimmed (string-trim cmd)))
         (if (= (string-length trimmed) 0)
             (editor-message! "Cancelled")
             (let* ((res (editor-shell-command trimmed))
                    (code (car res))
                    (out (cadr res))
                    (err (caddr res))
                    (trimmed-out (string-trim out)))
               (cond
                ((and (= (string-length trimmed-out) 0) (not err))
                 (editor-message!
                  (if (= code 0)
                      "(Shell command succeeded with no output)"
                      (string-append "(Shell command exited with status " (number->string code) ")"))))
                ((and (not (string-has-newline? trimmed-out))
                      (<= (string-length trimmed-out) 120))
                 (editor-message! trimmed-out))
                (else
                 (if (= (editor-window-count) 1)
                     (begin
                       (editor-split-below!)
                       (editor-other-window! 1))
                     (editor-other-window! 1))
                 (if (member "*Shell Command Output*" (editor-list-buffers))
                     (editor-kill-buffer! "*Shell Command Output*")
                     #f)
                 (editor-new-buffer! "*Shell Command Output*" out)
                 (editor-set-read-only! #t)
                 (editor-buffer-start!)
                 (editor-init-mode!)
                 (editor-message!
                  (string-append "Shell command finished (exit " (number->string code) ")")))))))))))

(define-command 'diff-buffer-with-file "Show unified diff between active buffer and its file on disk (C-c =)."
  (lambda ()
    (let ((cur (editor-buffer-name))
          (res (editor-diff-buffer-with-file)))
      (if (eq? (car res) 'error)
          (editor-message! (string-append "Diff error: " (cadr res)))
          (let ((diff-text (cadr res)))
            (if (= (string-length (string-trim diff-text)) 0)
                (editor-message! "No changes vs file on disk")
                (begin
                  (set! diff-prev-buffer cur)
                  (if (= (editor-window-count) 1)
                      (begin
                        (editor-split-below!)
                        (editor-other-window! 1))
                      (editor-other-window! 1))
                  (if (member "*Diff*" (editor-list-buffers))
                      (editor-kill-buffer! "*Diff*")
                      #f)
                  (editor-new-buffer! "*Diff*" diff-text)
                  (editor-set-read-only! #t)
                  (editor-buffer-start!)
                  (editor-init-mode!)
                  (editor-message! "Opened *Diff*"))))))))

(define-command 'diff-quit "Close *Diff* window or return to previous buffer (q)."
  (lambda ()
    (if (> (editor-window-count) 1)
        (begin
          (editor-delete-window!)
          (editor-init-mode!))
        (if (and diff-prev-buffer (member diff-prev-buffer (editor-list-buffers)))
            (begin
              (editor-switch-buffer! diff-prev-buffer)
              (editor-init-mode!))
            (begin
              (editor-kill-buffer!)
              (editor-init-mode!))))
    (editor-message! "")))

;; Global compile / error / shell / diff keybindings
(cx-set-key! "c" 'compile)
(cx-set-key! "`" 'next-error)
(mg-set-key! "n" 'next-error)
(mg-set-key! "M-n" 'next-error)
(mg-set-key! "p" 'previous-error)
(mg-set-key! "M-p" 'previous-error)
(global-set-key! "M-!" 'shell-command)
(cc-set-key! "=" 'diff-buffer-with-file)

;; compilation-mode keybindings
(mode-set-key! 'compilation-mode "g" 'recompile)
(mode-set-key! 'compilation-mode "c" 'compile)
(mode-set-key! 'compilation-mode "C-c C-k" 'kill-compilation)
(mode-set-key! 'compilation-mode "RET" 'goto-error)
(mode-set-key! 'compilation-mode "TAB" 'next-error)
(mode-set-key! 'compilation-mode "M-TAB" 'previous-error)
(mode-set-key! 'compilation-mode "n" 'next-error)
(mode-set-key! 'compilation-mode "p" 'previous-error)
(mode-set-key! 'compilation-mode "q" 'compilation-quit)

;; diff-mode keybindings
(mode-set-key! 'diff-mode "q" 'diff-quit)
