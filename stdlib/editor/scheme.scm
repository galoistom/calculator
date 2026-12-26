;; stdlib/editor/scheme.scm — Scheme major mode (Dracula syntax highlight,
;; eval-last-sexp, Typed Scheme live diagnostics, M-: VM eval), help/introspection
;; (C-h k describe-key, C-h C-h / F1 *Help*), and ~/.calc-emacs.scm hot reload.

(define editor-last-type-error #f)

;; ---------------------------------------------------------------------------
;; Multi-language Mode Detection, Display Names & Status Formatting
;; ---------------------------------------------------------------------------

(define editor-mode-display-names
  (list
   (cons "scheme-mode" "Scheme")
   (cons "text-mode" "Text")
   (cons "go-mode" "Go")
   (cons "c-mode" "C")
   (cons "cpp-mode" "C++")
   (cons "python-mode" "Python")
   (cons "rust-mode" "Rust")
   (cons "js-mode" "JS")
   (cons "ts-mode" "TS")
   (cons "sh-mode" "Shell")
   (cons "makefile-mode" "Makefile")
   (cons "json-mode" "JSON")
   (cons "yaml-mode" "YAML")
   (cons "toml-mode" "TOML")
   (cons "ini-mode" "INI")
   (cons "markdown-mode" "Markdown")
   (cons "org-mode" "Org")
   (cons "compilation-mode" "Compilation")
   (cons "diff-mode" "Diff")
   (cons "dired-mode" "Dired")
   (cons "eshell-mode" "Eshell")
   (cons "bufed-mode" "Bufed")
   (cons "lsp-info-mode" "LSP-Info")
   (cons "messages-mode" "Messages")))

(define (mode-display-name mode-str)
  (or (alist-get editor-mode-display-names mode-str) mode-str))

(define (set-editor-mode! mode)
  (let* ((mode-str (editor->string mode))
         (mode-sym (string->symbol mode-str)))
    (set! editor-current-mode mode-sym)
    (set! editor-last-type-error #f)
    (editor-status! "")
    (editor-set-syntax-mode! mode-str)
    (editor-mode-name! (mode-display-name mode-str))
    (run-hooks! 'after-mode-change)))

(set! editor-init-mode-fn
      (lambda ()
        (let ((detected (editor-detect-mode)))
          (set-editor-mode! detected))))

(define (format-scheme-status suffix)
  (let ((dirty (if (editor-buffer-dirty?) "*" "-"))
        (name (editor-buffer-name)))
    (string-append " " dirty " " name "  (Scheme) | " suffix)))

;; ---------------------------------------------------------------------------
;; S-expression extraction before point (UTF-8 & comment/string safe)
;; ---------------------------------------------------------------------------

(define (extract-last-sexp)
  (editor-extract-last-sexp))

;; ---------------------------------------------------------------------------
;; Scheme Mode, Live Typed Diagnostics & Eval Commands
;; ---------------------------------------------------------------------------

(define-command 'scheme-mode "Enable Scheme major mode with Dracula syntax highlighting."
  (lambda ()
    (set-editor-mode! 'scheme-mode)
    (editor-message! "Enabled scheme-mode")))

(define-command 'text-mode "Enable plain Text major mode."
  (lambda ()
    (set-editor-mode! 'text-mode)
    (editor-message! "Enabled text-mode")))

(define (run-scheme-type-check prefix-msg)
  (let ((res (editor-type-check-buffer)))
    (if (eq? (car res) 'ok)
        (let ((typ (cadr res)))
          (set! editor-last-type-error #f)
          (editor-status! (format-scheme-status (string-append "Type: " typ)))
          (editor-message! (string-append prefix-msg "Type: " typ)))
        (let* ((line (cadr res))
               (col (caddr res))
               (msg (cadddr res))
               (loc (string-append "L" (number->string line) ":" (number->string col))))
          (set! editor-last-type-error (list line col msg))
          (editor-status! (format-scheme-status (string-append "Type error " loc)))
          (editor-message! (string-append prefix-msg "Type error " loc ": " msg))))))

(define (editor-init-file-path? path)
  (or (string-ends-with? path "/init.scm")
      (string=? path "init.scm")
      (string-ends-with? path "/.calc-emacs.scm")
      (string=? path ".calc-emacs.scm")))

(set! editor-on-save-hook
      (lambda (path)
        (if (and (eq? editor-current-mode 'scheme-mode)
                 (not (editor-init-file-path? path)))
            (run-scheme-type-check (string-append "Saved " path " | "))
            (editor-message! (string-append "Saved " path)))))

(define-command 'scheme-check-types "Type-check the current Scheme buffer without running side effects (C-c C-t)."
  (lambda () (run-scheme-type-check "")))

(define-command 'scheme-goto-error "Jump to the line and column of the last Typed Scheme error (C-c g / M-g e)."
  (lambda ()
    (if editor-last-type-error
        (let* ((line (car editor-last-type-error))
               (col (cadr editor-last-type-error))
               (msg (caddr editor-last-type-error))
               (off (editor-line-col->offset (- line 1) (- col 1))))
          (editor-set-point! off)
          (editor-message! (string-append "L" (number->string line) ":" (number->string col) ": " msg)))
        (editor-message! "No type error"))))

(define-command 'eval-last-sexp "Evaluate the Scheme s-expression immediately before point (C-x C-e)."
  (lambda ()
    (let ((expr (extract-last-sexp)))
      (if (not expr)
          (editor-message! "No expression before point")
          (let ((res (editor-eval-vm expr)))
            (if (eq? (car res) 'ok)
                (editor-message! (string-append "=> " (cadr res)))
                (editor-message! (string-append "Eval error: " (cadr res)))))))))

(define-command 'eval-buffer "Evaluate the entire current buffer on the bytecode VM (C-c C-e)."
  (lambda ()
    (let ((src (editor-buffer-text)))
      (if (= (string-length (string-trim src)) 0)
          (editor-message! "Buffer is empty")
          (let ((res (editor-eval-vm src)))
            (if (eq? (car res) 'ok)
                (editor-message! (string-append "=> " (cadr res)))
                (editor-message! (string-append "Eval error: " (cadr res)))))))))

(define-command 'eval-region "Evaluate the active region on the bytecode VM."
  (lambda ()
    (let ((bounds (editor-region-bounds)))
      (if (not bounds)
          (editor-message! "The mark is not set now")
          (let ((src (editor-region-text)))
            (editor-clear-mark!)
            (if (= (string-length (string-trim src)) 0)
                (editor-message! "Region is empty")
                (let ((res (editor-eval-vm src)))
                  (if (eq? (car res) 'ok)
                      (editor-message! (string-append "=> " (cadr res)))
                      (editor-message! (string-append "Eval error: " (cadr res)))))))))))

(define-command 'eval-expression "Evaluate a Scheme expression in the bytecode VM (M-:)."
  (lambda ()
    (simple-minibuffer-start!
     "Eval: " "" 'eval
     (lambda (input)
       (if (string=? input "")
           (editor-message! "")
           (let ((res (editor-eval-vm input)))
             (if (eq? (car res) 'ok)
                 (editor-message! (string-append "=> " (cadr res)))
                 (editor-message! (string-append "Eval error: " (cadr res))))))))))

(define-command 'load-init-file "Reload ~/.calc-emacs.scm (or $XDG_CONFIG_HOME/calculator/init.scm)."
  (lambda ()
    (let ((res (editor-load-init-file!)))
      (if (eq? (car res) 'ok)
          (editor-message! (string-append "Loaded " (cadr res)))
          (editor-message! (string-append "Init file error: " (cadr res)))))))

;; ---------------------------------------------------------------------------
;; Help & Introspection: C-h k / C-h c (describe-key), C-h b (describe-bindings),
;; C-h C-h / F1 (*Help*)
;; ---------------------------------------------------------------------------

(define describe-key-active #f)
(define describe-key-seq null)

(define (describe-key-report! seq target)
  (set! describe-key-active #f)
  (set! describe-key-seq null)
  (cond
   ((not target)
    (if (printable-key? seq)
        (editor-message! (string-append seq " runs self-insert-command"))
        (editor-message! (string-append seq " is undefined"))))
   (else
    (let* ((cmd (editor->string target))
           (doc (command-doc cmd)))
      (if (> (string-length doc) 0)
          (editor-message! (string-append seq " runs the command " cmd " — " doc))
          (editor-message! (string-append seq " runs the command " cmd)))))))

(define (describe-key-handle key)
  (let* ((seq (append describe-key-seq (list key)))
         (target (lookup-key-sequence seq)))
    (if (keymap-node? target)
        (begin
          (set! describe-key-seq seq)
          (editor-message! (string-append "Describe key: " (join-key-sequence seq) " ")))
        (describe-key-report! (join-key-sequence seq) target))))

(register-special-handler! 'describe-key (lambda () describe-key-active) describe-key-handle)

(define-command 'describe-key "Display the command and documentation bound to a key sequence (C-h k / C-h c)."
  (lambda ()
    (set! describe-key-active #t)
    (set! describe-key-seq null)
    (editor-message! "Describe key: ")))

(define (format-flat-keymap title flat)
  (let loop ((rest flat) (lines (list (string-append title "\n"))))
    (if (null? rest)
        (apply string-append (reverse (cons "\n" lines)))
        (let* ((entry (car rest))
               (k (car entry))
               (cmd (cdr entry))
               (doc (command-doc cmd))
               (line (string-append "  " k " -> " cmd
                                    (if (> (string-length doc) 0) (string-append " : " doc) "")
                                    "\n")))
          (loop (cdr rest) (cons line lines))))))

(define (format-active-minor-keymaps)
  (let loop ((rest editor-minor-mode-keymaps) (acc ""))
    (if (null? rest)
        acc
        (let* ((entry (car rest))
               (name (car entry))
               (spec (cdr entry))
               (active? (car spec))
               (km (cdr spec))
               (section
                (if (and active? (active?) (pair? km))
                    (format-flat-keymap
                     (string-append "Active Minor / Overlay Bindings (" (editor->string name) "):")
                     (keymap-flatten km ""))
                    "")))
          (loop (cdr rest) (string-append acc section))))))

(define-command 'describe-bindings "Open *Bindings* listing all active mode and global keybindings (C-h b)."
  (lambda ()
    (let* ((mode-str (editor->string editor-current-mode))
           (mins (format-active-minor-keymaps))
           (mkm (or (alist-get editor-mode-keymaps editor-current-mode) null))
           (ms (if (pair? mkm)
                   (format-flat-keymap (string-append "Major Mode Bindings (" mode-str "):")
                                       (keymap-flatten mkm ""))
                   ""))
           (gs (format-flat-keymap "Global Keybindings:" (keymap-flatten editor-global-keymap "")))
           (content (string-append "=== Key Bindings (" mode-str ") ===\n\n" mins ms gs)))
      (if (member "*Bindings*" (editor-list-buffers))
          (editor-kill-buffer! "*Bindings*")
          #f)
      (editor-new-buffer! "*Bindings*" content)
      (editor-set-read-only! #t)
      (editor-buffer-start!)
      (editor-init-mode!)
      (editor-message! "Opened *Bindings*"))))

(define-command 'help-for-help "Open *Help* buffer listing keybindings and commands (C-h C-h / F1)."
  (lambda ()
    (let* ((intro "=== Calculator Emacs Help ===\n\n")
           (mins (format-active-minor-keymaps))
           (mkm (or (alist-get editor-mode-keymaps editor-current-mode) null))
           (ms (if (pair? mkm)
                   (format-flat-keymap (string-append "Mode Bindings (" (editor->string editor-current-mode) "):")
                                       (keymap-flatten mkm ""))
                   ""))
           (gs (format-flat-keymap "Global Keybindings:" (keymap-flatten editor-global-keymap "")))
           (cmds (let loop ((rest (list-commands)) (lines (list "Registered Commands (M-x):\n")))
                   (if (null? rest)
                       (apply string-append (reverse lines))
                       (let* ((c (car rest))
                              (d (command-doc c)))
                         (loop (cdr rest)
                               (cons (string-append "  " c
                                                    (if (> (string-length d) 0)
                                                        (string-append " — " d)
                                                        "")
                                                    "\n")
                                     lines))))))
           (content (string-append intro mins ms gs cmds)))
      (if (member "*Help*" (editor-list-buffers))
          (editor-kill-buffer! "*Help*")
          #f)
      (editor-new-buffer! "*Help*" content)
      (editor-set-read-only! #t)
      (editor-buffer-start!)
      (editor-init-mode!)
      (editor-message! "Opened *Help*"))))

(define messages-prev-buffer #f)

(define-command 'view-echo-area-messages "Open the *Messages* buffer showing recent echo-area messages and errors (C-h e)."
  (lambda ()
    (let ((cur (editor-buffer-name)))
      (if (not (string=? cur "*Messages*"))
          (set! messages-prev-buffer cur)
          #f))
    (editor-open-messages!)
    (editor-init-mode!)))

(define-command 'messages "Alias for view-echo-area-messages (C-h e)."
  (lambda () (call-command 'view-echo-area-messages)))

(define-command 'messages-refresh "Refresh *Messages* buffer (g)."
  (lambda ()
    (editor-open-messages!)
    (editor-init-mode!)))

(define-command 'messages-quit "Close *Messages* and return to previous buffer (q)."
  (lambda ()
    (let ((prev messages-prev-buffer))
      (if (and prev (not (string=? prev "*Messages*")) (member prev (editor-list-buffers)))
          (begin
            (editor-switch-buffer! prev)
            (editor-init-mode!))
          (if (member "*Messages*" (editor-list-buffers))
              (begin
                (editor-kill-buffer! "*Messages*")
                (editor-init-mode!))
              #f)))))

;; Scheme & Help keybindings
(global-set-key! "M-:" 'eval-expression)
(global-set-key! "F1" 'help-for-help)
(ch-set-key! "k" 'describe-key)
(ch-set-key! "c" 'describe-key)
(ch-set-key! "b" 'describe-bindings)
(ch-set-key! "e" 'view-echo-area-messages)
(ch-set-key! "C-h" 'help-for-help)
(ch-set-key! "h" 'help-for-help)

;; messages-mode bindings
(mode-set-key! 'messages-mode "q" 'messages-quit)
(mode-set-key! 'messages-mode "g" 'messages-refresh)
(mode-set-key! 'messages-mode "n" 'next-line)
(mode-set-key! 'messages-mode "p" 'previous-line)

;; Scheme & scheme-mode bindings
;; Bind C-x C-e globally so C-j -> C-x prefix aliases inherit eval-last-sexp cleanly.
(cx-set-key! "C-e" 'eval-last-sexp)
(mode-cc-set-key! 'scheme-mode "C-t" 'scheme-check-types)
(mode-cc-set-key! 'scheme-mode "C-e" 'eval-buffer)
(mode-cc-set-key! 'scheme-mode "g" 'scheme-goto-error)
(mode-set-key! 'scheme-mode "M-g e" 'scheme-goto-error)
