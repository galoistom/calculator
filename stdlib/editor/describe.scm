;; stdlib/editor/describe.scm — Emacs-style introspection (C-h f / C-h v / C-h o)
;; and reusable read-only *Help* buffer window management.
;; Pure Core Scheme compatible with fast_lower.go (no macros / match).

(define help-prev-buffer #f)
(define help-created-split? #f)

;; Variable registry: alist of (name-str . (getter-thunk . doc-str))
(define editor-described-vars null)

(define (register-variable! name getter doc)
  (let ((var-name (editor->string name)))
    (set! editor-described-vars
          (alist-set editor-described-vars var-name (cons getter doc)))
    var-name))

(define (variable-entry name)
  (alist-get editor-described-vars (editor->string name)))

(define (variable-doc name)
  (let ((entry (variable-entry name)))
    (if entry (cdr entry) "")))

(define (list-variables)
  (sort-list (map car editor-described-vars) string<?))

(define (describe-format-value v)
  (cond
   ((eq? v #t) "#t")
   ((eq? v #f) "#f")
   ((null? v) "()")
   ((string? v) (string-append "\"" v "\""))
   ((symbol? v) (string-append "'" (symbol->string v)))
   ((number? v) (number->string v))
   ((pair? v)
    (string-append "("
                   (let loop ((rest v) (acc ""))
                     (cond
                      ((null? rest) acc)
                      ((not (pair? rest)) (string-append acc " . " (describe-format-value rest)))
                      ((string=? acc "") (loop (cdr rest) (describe-format-value (car rest))))
                      (else (loop (cdr rest) (string-append acc " " (describe-format-value (car rest)))))))
                   ")"))
   (else "<value>")))

(define (variable-value-string name)
  (let ((entry (variable-entry name)))
    (if entry
        (describe-format-value ((car entry)))
        "#<unbound>")))

;; ---------------------------------------------------------------------------
;; Built-in editor variable registry
;; ---------------------------------------------------------------------------

(register-variable! 'tab-width
                    (lambda () (editor-tab-width))
                    "Width in columns used when displaying tab characters.")
(register-variable! 'line-numbers
                    (lambda () (editor-show-linum?))
                    "Whether line numbers are shown in the gutter.")
(register-variable! 'show-modeline
                    (lambda () (editor-show-modeline?))
                    "Whether the per-window mode line is displayed.")
(register-variable! 'truncate-lines
                    (lambda () (editor-truncate-lines?))
                    "When #t, long lines are truncated instead of soft-wrapped.")
(register-variable! 'word-wrap
                    (lambda () (editor-word-wrap?))
                    "When #t, soft wrapping breaks lines at word boundaries.")
(register-variable! 'read-only
                    (lambda () (editor-read-only?))
                    "Whether the active buffer is read-only.")
(register-variable! 'overwrite-mode
                    (lambda () (editor-overwrite-mode?))
                    "Whether typing overwrites characters in the active buffer.")
(register-variable! 'editor-auto-pair-enabled
                    (lambda () editor-auto-pair-enabled)
                    "Enable electric auto-pair insertion and backspace in code modes.")
(register-variable! 'editor-auto-indent-enabled
                    (lambda () editor-auto-indent-enabled)
                    "Enable automatic indentation on RET and TAB in code modes.")
(register-variable! 'editor-current-mode
                    (lambda () editor-current-mode)
                    "Major mode symbol of the currently active buffer.")
(register-variable! 'which-key-enabled
                    (lambda () which-key-enabled)
                    "Whether which-key prefix hints are enabled.")
(register-variable! 'lsp-auto-start
                    (lambda () lsp-auto-start)
                    "Automatically start LSP servers when opening matching source files.")
(register-variable! 'ido-mode-enabled
                    (lambda () editor-ido-enabled)
                    "Enable interactive ido-mode completion for files, buffers, and M-x.")

;; ---------------------------------------------------------------------------
;; *Help* buffer management
;; ---------------------------------------------------------------------------

(define (help-open-buffer! title content)
  (let ((cur (editor-buffer-name)))
    (if (and (not (string=? cur "*Help*"))
             (not (string=? cur "*Which-Key*")))
        (set! help-prev-buffer cur)
        #f))
  (if (= (editor-window-count) 1)
      (if (editor-split-below!)
          (begin
            (set! help-created-split? #t)
            (editor-other-window! 1))
          (set! help-created-split? #f))
      #f)
  (if (member "*Help*" (editor-list-buffers))
      (begin
        (editor-switch-buffer! "*Help*")
        (editor-set-read-only! #f)
        (editor-delete! 0 (editor-buffer-len))
        (editor-insert! content))
      (editor-new-buffer! "*Help*" content))
  (editor-set-read-only! #t)
  (editor-buffer-start!)
  (set! editor-current-mode 'help-mode)
  (editor-mode-name! "Help")
  (editor-message! (if (and (string? title) (> (string-length title) 0))
                       title
                       "Opened *Help*")))

(define-command 'help-quit-window "Close *Help* buffer/window and restore previous state (q)."
  (lambda ()
    (cond
     ((and help-created-split? (> (editor-window-count) 1))
      (set! help-created-split? #f)
      (editor-delete-window!)
      (editor-init-mode!))
     ((and help-prev-buffer (member help-prev-buffer (editor-list-buffers)))
      (editor-switch-buffer! help-prev-buffer)
      (editor-init-mode!))
     (else
      (editor-kill-buffer! (editor-buffer-name))
      (editor-init-mode!)))
    (editor-message! "")))

(mode-set-key! 'help-mode "q" 'help-quit-window)
(mode-set-key! 'help-mode "n" 'next-line)
(mode-set-key! 'help-mode "p" 'previous-line)

;; ---------------------------------------------------------------------------
;; Keybinding reverse-lookup & formatting helpers
;; ---------------------------------------------------------------------------

(define (collect-named-keymap-hits target entries get-km)
  (let outer ((modes entries) (acc null))
    (if (null? modes)
        (reverse acc)
        (let* ((mpair (car modes))
               (mname (editor->string (car mpair)))
               (flat (keymap-flatten (get-km mpair) "")))
          (let inner ((rest flat) (out acc))
            (if (null? rest)
                (outer (cdr modes) out)
                (let ((entry (car rest)))
                  (inner (cdr rest)
                         (if (string=? (cdr entry) target)
                             (cons (string-append mname ": " (car entry)) out)
                             out)))))))))

(define (command-keybindings cmd-name)
  (let* ((target (editor->string cmd-name))
         (g-hits (let loop ((rest (keymap-flatten editor-global-keymap "")) (acc null))
                   (if (null? rest)
                       (reverse acc)
                       (let ((entry (car rest)))
                         (loop (cdr rest)
                               (if (string=? (cdr entry) target)
                                   (cons (car entry) acc)
                                   acc))))))
         (m-hits (collect-named-keymap-hits target editor-mode-keymaps cdr))
         (minor-hits (collect-named-keymap-hits target editor-minor-mode-keymaps cddr)))
    (append g-hits m-hits minor-hits)))

(define (join-strings-sep xs sep)
  (let loop ((rest xs) (acc ""))
    (cond
     ((null? rest) acc)
     ((string=? acc "") (loop (cdr rest) (car rest)))
     (else (loop (cdr rest) (string-append acc sep (car rest)))))))

(define (describe-command-text name)
  (let* ((cmd-name (editor->string name))
         (doc (command-doc cmd-name))
         (doc-str (if (> (string-length doc) 0) doc "(no documentation)"))
         (bindings (command-keybindings cmd-name))
         (bind-str (if (pair? bindings)
                       (join-strings-sep bindings ", ")
                       "(not bound to any key)")))
    (string-append
     "=== Command: " cmd-name " ===\n\n"
     "Documentation:\n  " doc-str "\n\n"
     "Keybindings:\n  " bind-str "\n\n"
     "[q: quit]\n")))

(define (describe-variable-text name)
  (let* ((var-name (editor->string name))
         (doc (variable-doc var-name))
         (doc-str (if (> (string-length doc) 0) doc "(no documentation)"))
         (val-str (variable-value-string var-name)))
    (string-append
     "=== Variable: " var-name " ===\n\n"
     "Current value:\n  " val-str "\n\n"
     "Documentation:\n  " doc-str "\n\n"
     "[q: quit]\n")))

(define (describe-symbol-list)
  (let loop ((rest (append (list-commands) (list-variables))) (seen null))
    (if (null? rest)
        (sort-list seen string<?)
        (let ((s (car rest)))
          (loop (cdr rest) (if (member s seen) seen (cons s seen)))))))

(define (describe-symbol-text name)
  (let* ((sym-name (editor->string name))
         (has-cmd (if (command-proc sym-name) #t #f))
         (has-var (if (variable-entry sym-name) #t #f)))
    (cond
     ((and has-cmd has-var)
      (string-append (describe-command-text sym-name) "\n" (describe-variable-text sym-name)))
     (has-cmd (describe-command-text sym-name))
     (has-var (describe-variable-text sym-name))
     (else (string-append "=== Symbol: " sym-name " ===\n\nNot found as a registered command or variable.\n\n[q: quit]\n")))))

;; ---------------------------------------------------------------------------
;; Introspection commands & keybindings
;; ---------------------------------------------------------------------------

(define-command 'describe-command "Fuzzy-pick a command and show its docstring and keybindings in *Help* (C-h f)."
  (lambda ()
    (ido-start!
     "Describe command: "
     (lambda () (list-commands))
     (lambda (chosen)
       (if (command-proc chosen)
           (help-open-buffer! (string-append "Command: " chosen) (describe-command-text chosen))
           (editor-message! (string-append "Unknown command: " chosen))))
     (list (cons 'category 'describe-command)))))

(define-command 'describe-variable "Fuzzy-pick a variable and show its value and description in *Help* (C-h v)."
  (lambda ()
    (ido-start!
     "Describe variable: "
     (lambda () (list-variables))
     (lambda (chosen)
       (if (variable-entry chosen)
           (help-open-buffer! (string-append "Variable: " chosen) (describe-variable-text chosen))
           (editor-message! (string-append "Unknown variable: " chosen))))
     (list (cons 'category 'describe-variable)))))

(define-command 'describe-symbol "Fuzzy-pick a command or variable and show its documentation in *Help* (C-h o)."
  (lambda ()
    (ido-start!
     "Describe symbol: "
     (lambda () (describe-symbol-list))
     (lambda (chosen)
       (help-open-buffer! (string-append "Symbol: " chosen) (describe-symbol-text chosen)))
     (list (cons 'category 'describe-symbol)))))

(ch-set-key! "f" 'describe-command)
(ch-set-key! "v" 'describe-variable)
(ch-set-key! "o" 'describe-symbol)
