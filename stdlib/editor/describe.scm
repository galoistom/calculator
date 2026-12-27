;; stdlib/editor/describe.scm — Emacs-style introspection (C-h f / C-h v / C-h o)
;; and reusable read-only *Help* buffer window management.
;; Pure Core Scheme compatible with fast_lower.go (no macros / match).

(define help-prev-buffer #f)
(define help-prev-mode #f)
(define help-created-split? #f)
(define help-current-source-file #f)
(define help-current-source-line 0)

(define (help-set-source! file line)
  (set! help-current-source-file (if (and (string? file) (> (string-length file) 0)) file #f))
  (set! help-current-source-line (if (and (integer? line) (> line 0)) line 0)))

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

(define (help-open-named-float! buf-name mode-sym mode-label title content)
  (help-set-source! #f 0)
  (let ((cur (editor-buffer-name)))
    (if (and (not (string=? cur "*Help*"))
             (not (string=? cur "*Bindings*"))
             (not (string=? cur "*Which-Key*")))
        (begin
          (set! help-prev-buffer cur)
          (set! help-prev-mode editor-current-mode))
        #f))
  (editor-float-buffer-open! buf-name
                             (if (and (string? title) (> (string-length title) 0))
                                 title
                                 buf-name))
  (editor-set-read-only! #f)
  (editor-delete! 0 (editor-buffer-len))
  (editor-insert! content)
  (editor-set-read-only! #t)
  (editor-buffer-start!)
  (set! editor-current-mode mode-sym)
  (editor-mode-name! mode-label)
  (editor-set-syntax-mode! mode-sym)
  (editor-message! (if (and (string? title) (> (string-length title) 0))
                       title
                       (string-append "Opened " buf-name))))

(define (help-open-buffer! title content)
  (help-open-named-float! "*Help*" 'help-mode "Help" title content))

(define-command 'help-quit-window "Close *Help* popup window and restore previous state (q)."
  (lambda ()
    (if (editor-float-buffer-visible?)
        (begin
          (editor-float-buffer-close!)
          (if help-prev-mode
              (begin
                (set! editor-current-mode help-prev-mode)
                (editor-mode-name! (editor->string help-prev-mode)))
              (editor-init-mode!)))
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
          (editor-init-mode!))))
    (editor-message! "")))

(define-command 'help-goto-source "Jump to the source definition shown in the current *Help* buffer (RET / s)."
  (lambda ()
    (let ((file help-current-source-file)
          (line help-current-source-line))
      (if (and (string? file) (> (string-length file) 0))
          (begin
            (call-command 'help-quit-window)
            (editor-goto-source! file (if (> line 0) line 1)))
          (editor-message! "No source location available for this entry")))))

(mode-set-key! 'help-mode "q" 'help-quit-window)
(mode-set-key! 'help-mode "ESC" 'help-quit-window)
(mode-set-key! 'help-mode "C-g" 'help-quit-window)
(mode-set-key! 'help-mode "RET" 'help-goto-source)
(mode-set-key! 'help-mode "s" 'help-goto-source)
(mode-set-key! 'help-mode "n" 'next-line)
(mode-set-key! 'help-mode "j" 'next-line)
(mode-set-key! 'help-mode "p" 'previous-line)
(mode-set-key! 'help-mode "k" 'previous-line)
(mode-set-key! 'help-mode " " 'scroll-down)
(mode-set-key! 'help-mode "SPC" 'scroll-down)
(mode-set-key! 'help-mode "DEL" 'scroll-up)
(mode-set-key! 'help-mode "BACKSPACE" 'scroll-up)

;; ---------------------------------------------------------------------------
;; Keybinding reverse-lookup & formatting helpers
;; ---------------------------------------------------------------------------

(define (keymap-collect-hits km prefix target acc)
  (let loop ((rest km) (out acc))
    (if (null? rest)
        out
        (let* ((entry (car rest))
               (k (car entry))
               (v (cdr entry))
               (full (if (string=? prefix "") k (string-append prefix " " k))))
          (if (keymap-node? v)
              (loop (cdr rest) (keymap-collect-hits (cdr v) full target out))
              (loop (cdr rest)
                    (if (string=? (editor->string v) target)
                        (cons full out)
                        out)))))))

(define (collect-named-keymap-hits target entries get-km)
  (let outer ((modes entries) (acc null))
    (if (null? modes)
        (reverse acc)
        (let* ((mpair (car modes))
               (mname (editor->string (car mpair)))
               (hits (sort-list (keymap-collect-hits (get-km mpair) "" target null) string<?)))
          (let inner ((rest hits) (out acc))
            (if (null? rest)
                (outer (cdr modes) out)
                (inner (cdr rest)
                       (cons (string-append mname ": " (car rest)) out))))))))

(define (command-keybindings cmd-name)
  (let* ((target (editor->string cmd-name))
         (g-hits (sort-list (keymap-collect-hits editor-global-keymap "" target null) string<?))
         (m-hits (collect-named-keymap-hits target editor-mode-keymaps cdr))
         (minor-hits (collect-named-keymap-hits target editor-minor-mode-keymaps cddr)))
    (append g-hits m-hits minor-hits)))

(define (join-strings-sep xs sep)
  (let loop ((rest xs) (acc ""))
    (cond
     ((null? rest) acc)
     ((string=? acc "") (loop (cdr rest) (car rest)))
     (else (loop (cdr rest) (string-append acc sep (car rest)))))))

(define (describe-function-text name)
  (let* ((fn-name (editor->string name))
         (is-cmd (if (command-proc fn-name) #t #f))
         (cmd-doc (command-doc fn-name))
         (bindings (if is-cmd (command-keybindings fn-name) null))
         (meta (editor-describe-function fn-name))
         (raw-kind (or (alist-get meta 'kind) "unbound"))
         (kind-label (cond
                      ((and is-cmd (string=? raw-kind "unbound")) "an interactive editor command")
                      (is-cmd (string-append "an interactive command (" raw-kind ")"))
                      ((string=? raw-kind "unbound") "unbound")
                      (else (string-append "a " raw-kind))))
         (src (or (alist-get meta 'source) ""))
         (sig (or (alist-get meta 'signature) (string-append "(" fn-name " ...)")))
         (type-str (or (alist-get meta 'type) "Dynamic (untyped Scheme; accepts any Scheme values)"))
         (accepts-str (or (alist-get meta 'accepts) "Dynamic (any Scheme values)"))
         (src-doc (or (alist-get meta 'doc) ""))
         (doc-str (cond
                   ((> (string-length cmd-doc) 0) cmd-doc)
                   ((> (string-length src-doc) 0) src-doc)
                   (else "(not documented)")))
         (bind-str (if (pair? bindings)
                       (join-strings-sep bindings ", ")
                       "(not bound to any key)"))
         (header (string-append fn-name " is " kind-label ".\n\n")))
    (string-append
     header
     "Signature:\n  " sig "\n\n"
     "Type:\n  " type-str "\n"
     "  Accepts: " accepts-str "\n\n"
     (if is-cmd
         (string-append "Keybindings:\n  " bind-str "\n\n")
         "")
     "Documentation:\n  " doc-str "\n\n"
     (if (> (string-length src) 0)
         (string-append "Source:\n  " src "\n\n[RET / s: jump to source | q / ESC / C-g: close]\n")
         "[q / ESC / C-g: close]\n"))))

(define (describe-command-text name)
  (describe-function-text name))

(define (describe-variable-text name)
  (let* ((var-name (editor->string name))
         (doc (variable-doc var-name))
         (doc-str (if (> (string-length doc) 0) doc "(not documented)"))
         (val-str (variable-value-string var-name)))
    (string-append
     var-name " is a customizable variable.\n\n"
     "Current value:\n  " val-str "\n\n"
     "Documentation:\n  " doc-str "\n\n"
     "[q / ESC / C-g: close]\n")))

(define (describe-merge-sorted a b)
  (editor-merge-sorted-strings a b))

(define (describe-prioritize-symbol items sym)
  (editor-prioritize-string items sym))

(define (describe-function-list)
  (editor-prioritize-string
   (editor-merge-sorted-strings (list-commands) (editor-env-functions))
   (editor-symbol-at-point)))

(define (describe-symbol-list)
  (editor-prioritize-string
   (editor-merge-sorted-strings (list-commands) (editor-env-functions) (list-variables))
   (editor-symbol-at-point)))

(define (describe-symbol-text name)
  (let* ((sym-name (editor->string name))
         (meta (editor-describe-function sym-name))
         (is-fn (or (command-proc sym-name)
                    (if (alist-get meta 'callable) #t #f)))
         (has-var (if (variable-entry sym-name) #t #f)))
    (cond
     ((and is-fn has-var)
      (string-append (describe-function-text sym-name) "\n" (describe-variable-text sym-name)))
     (is-fn (describe-function-text sym-name))
     (has-var (describe-variable-text sym-name))
     (else (string-append sym-name " is unbound (not found as a command, procedure, or variable).\n\n[q / ESC / C-g: close]\n")))))

;; ---------------------------------------------------------------------------
;; Introspection commands & keybindings
;; ---------------------------------------------------------------------------

(define (describe-function-run!)
  (let* ((sym (editor-symbol-at-point))
         (all-fns (describe-function-list)))
    (ido-start!
     (if (and sym (member sym all-fns))
         (string-append "Describe function (default " sym "): ")
         "Describe function: ")
     (lambda () all-fns)
     (lambda (chosen)
       (let* ((target (if (and (= (string-length (string-trim chosen)) 0) sym)
                          sym
                          chosen))
              (meta (editor-describe-function target))
              (known (or (command-proc target)
                         (if (alist-get meta 'callable) #t #f))))
         (if known
             (begin
               (help-open-buffer! (string-append "Describe function: " target)
                                  (describe-function-text target))
               (help-set-source! (or (alist-get meta 'source-file) "")
                                 (or (alist-get meta 'source-line) 0)))
             (editor-message! (string-append "Unknown function: " target)))))
     (list (cons 'category 'describe-command)))))

(define-command 'describe-command "Describe any loaded Scheme function, primitive, or interactive command in *Help* (C-h f)."
  describe-function-run!)

(define-command 'describe-function "Describe any loaded Scheme function, primitive, or interactive command in *Help* (C-h f)."
  describe-function-run!)

(define-command 'describe-variable "Fuzzy-pick a variable and show its value and description in *Help* (C-h v)."
  (lambda ()
    (let* ((sym (editor-symbol-at-point))
           (all-vars (describe-prioritize-symbol (list-variables) sym)))
      (ido-start!
       "Describe variable: "
       (lambda () all-vars)
       (lambda (chosen)
         (if (variable-entry chosen)
             (help-open-buffer! (string-append "Describe variable: " chosen) (describe-variable-text chosen))
             (editor-message! (string-append "Unknown variable: " chosen))))
       (list (cons 'category 'describe-variable))))))

(define-command 'describe-symbol "Fuzzy-pick a function, command, or variable and show its documentation in *Help* (C-h o)."
  (lambda ()
    (let ((all-syms (describe-symbol-list)))
      (ido-start!
       "Describe symbol: "
       (lambda () all-syms)
       (lambda (chosen)
         (help-open-buffer! (string-append "Describe symbol: " chosen) (describe-symbol-text chosen))
         (let ((meta (editor-describe-function chosen)))
           (if (or (command-proc chosen) (alist-get meta 'callable))
               (help-set-source! (or (alist-get meta 'source-file) "")
                                 (or (alist-get meta 'source-line) 0))
               #f)))
       (list (cons 'category 'describe-symbol))))))

(define-command 'find-function "Jump directly to the source definition of a function or command (C-h F)."
  (lambda ()
    (let* ((sym (editor-symbol-at-point))
           (all-fns (describe-function-list)))
      (ido-start!
       (if (and sym (member sym all-fns))
           (string-append "Find function (default " sym "): ")
           "Find function: ")
       (lambda () all-fns)
       (lambda (chosen)
         (let* ((target (if (and (= (string-length (string-trim chosen)) 0) sym)
                            sym
                            chosen))
                (meta (editor-describe-function target))
                (src-file (or (alist-get meta 'source-file) ""))
                (src-line (or (alist-get meta 'source-line) 0)))
           (if (> (string-length src-file) 0)
               (editor-goto-source! src-file (if (> src-line 0) src-line 1))
               (editor-message! (string-append "No source location for: " target)))))
       (list (cons 'category 'describe-command))))))

(ch-set-key! "f" 'describe-command)
(ch-set-key! "F" 'find-function)
(ch-set-key! "v" 'describe-variable)
(ch-set-key! "o" 'describe-symbol)
