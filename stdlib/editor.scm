;; Scheme-hosted Emacs layer for calculator --edit
;; Loaded into the editor child environment and executed on the Core bytecode VM.

;; ---------------------------------------------------------------------------
;; Small string / list helpers
;; ---------------------------------------------------------------------------

(define (editor->string x)
  (cond ((string? x) x)
        ((symbol? x) (symbol->string x))
        ((number? x) (number->string x))
        (else "")))

(define (string-downcase s)
  (let* ((n (string-length s))
         (out (make-string n #\space)))
    (let loop ((i 0))
      (if (= i n)
          out
          (begin
            (string-set! out i (char-downcase (string-ref s i)))
            (loop (+ i 1)))))))

(define (string-suffix-ci? s suffix)
  (let ((ns (string-length s))
        (nf (string-length suffix)))
    (and (>= ns nf)
         (string-ci=? (substring s (- ns nf) ns) suffix))))

(define (string-prefix-ci? s prefix)
  (let ((ns (string-length s))
        (np (string-length prefix)))
    (and (>= ns np)
         (string-ci=? (substring s 0 np) prefix))))

(define (string-contains-ci? haystack needle)
  (let ((nh (string-length haystack))
        (nn (string-length needle)))
    (cond ((= nn 0) 0)
          ((> nn nh) #f)
          (else
           (let ((h (string-downcase haystack))
                 (p (string-downcase needle))
                 (limit (- nh nn)))
             (let loop ((i 0))
               (cond ((> i limit) #f)
                     ((string=? (substring h i (+ i nn)) p) i)
                     (else (loop (+ i 1))))))))))

;; Returns (first-idx . span) if query is a case-insensitive subsequence of cand, else #f.
(define (fuzzy-subsequence-span cand query)
  (let ((nc (string-length cand))
        (nq (string-length query)))
    (if (= nq 0)
        (cons 0 0)
        (let loop ((ci 0) (qi 0) (first #f))
          (cond ((= qi nq) (cons (if first first 0) (- ci (if first first 0))))
                ((= ci nc) #f)
                ((char=? (char-downcase (string-ref cand ci))
                         (char-downcase (string-ref query qi)))
                 (loop (+ ci 1) (+ qi 1) (if first first ci)))
                (else (loop (+ ci 1) qi first)))))))

(define (list-insert-sorted item xs less?)
  (cond ((null? xs) (list item))
        ((less? item (car xs)) (cons item xs))
        (else (cons (car xs) (list-insert-sorted item (cdr xs) less?)))))

(define (sort-list xs less?)
  (fold (lambda (acc x) (list-insert-sorted x acc less?)) null xs))

(define (alist-set alist key val)
  (cond ((null? alist) (list (cons key val)))
        ((equal? (caar alist) key) (cons (cons key val) (cdr alist)))
        (else (cons (car alist) (alist-set (cdr alist) key val)))))

(define (alist-get alist key)
  (let ((entry (assoc key alist)))
    (if entry (cdr entry) #f)))

;; ---------------------------------------------------------------------------
;; Command registry & fuzzy matcher
;; ---------------------------------------------------------------------------

(define editor-commands null)

;; (define-command name proc) or (define-command name doc proc)
(define (define-command name . rest)
  (let* ((cmd-name (editor->string name))
         (proc (if (= (length rest) 2) (cadr rest) (car rest))))
    (set! editor-commands (alist-set editor-commands cmd-name proc))
    cmd-name))

(define (list-commands)
  (sort-list (map car editor-commands) string<?))

(define (call-command name)
  (let* ((cmd-name (editor->string name))
         (proc (alist-get editor-commands cmd-name)))
    (if proc
        (begin (proc) #t)
        (begin
          (editor-message! (string-append "Unknown command: " cmd-name))
          #f))))

;; Rank candidates by (tier, span, name):
;;   0 = exact match
;;   1 = prefix match
;;   2 = contiguous substring match
;;   3 = fuzzy subsequence match
(define (fuzzy-score cand query)
  (cond ((= (string-length query) 0) (list 0 0 cand))
        ((string-ci=? cand query) (list 0 0 cand))
        ((string-prefix-ci? cand query) (list 1 0 cand))
        (else
         (let ((pos (string-contains-ci? cand query)))
           (if pos
               (list 2 pos cand)
               (let ((sub (fuzzy-subsequence-span cand query)))
                 (if sub
                     (list 3 (cdr sub) cand)
                     #f)))))))

(define (fuzzy-entry<? a b)
  (let ((ta (car a)) (tb (car b))
        (sa (cadr a)) (sb (cadr b))
        (na (caddr a)) (nb (caddr b)))
    (cond ((< ta tb) #t)
          ((> ta tb) #f)
          ((< sa sb) #t)
          ((> sa sb) #f)
          (else (string<? na nb)))))

(define (fuzzy-match-list items query)
  (let loop ((rest items) (scored null))
    (if (null? rest)
        (map caddr (sort-list scored fuzzy-entry<?))
        (let ((s (fuzzy-score (car rest) query)))
          (loop (cdr rest) (if s (cons s scored) scored))))))

(define (fuzzy-match-commands query)
  (fuzzy-match-list (list-commands) query))

;; ---------------------------------------------------------------------------
;; Keymaps & Editor State
;; ---------------------------------------------------------------------------

(define editor-global-keymap null)
(define editor-cx-keymap null)
(define editor-cc-keymap null)
(define editor-mode-keymaps null)
(define editor-mode-cx-keymaps null)
(define editor-mode-cc-keymaps null)

(define editor-current-mode 'text-mode)
(define editor-pending-prefix #f)
(define editor-minibuffer-mode #f)
(define editor-last-type-error #f)

(define (global-set-key! key target)
  (set! editor-global-keymap (alist-set editor-global-keymap key target)))

(define (cx-set-key! key target)
  (set! editor-cx-keymap (alist-set editor-cx-keymap key target)))

(define (cc-set-key! key target)
  (set! editor-cc-keymap (alist-set editor-cc-keymap key target)))

(define (mode-set-key! mode key target)
  (let* ((km (or (alist-get editor-mode-keymaps mode) null))
         (km2 (alist-set km key target)))
    (set! editor-mode-keymaps (alist-set editor-mode-keymaps mode km2))))

(define (mode-cx-set-key! mode key target)
  (let* ((km (or (alist-get editor-mode-cx-keymaps mode) null))
         (km2 (alist-set km key target)))
    (set! editor-mode-cx-keymaps (alist-set editor-mode-cx-keymaps mode km2))))

(define (mode-cc-set-key! mode key target)
  (let* ((km (or (alist-get editor-mode-cc-keymaps mode) null))
         (km2 (alist-set km key target)))
    (set! editor-mode-cc-keymaps (alist-set editor-mode-cc-keymaps mode km2))))

;; ---------------------------------------------------------------------------
;; Mode detection & status formatting
;; ---------------------------------------------------------------------------

(define (scheme-buffer?)
  (let ((name (editor-buffer-name))
        (path (editor-buffer-path)))
    (or (string=? name "*scratch*")
        (string-suffix-ci? name ".scm")
        (string-suffix-ci? path ".scm"))))

(define (set-editor-mode! mode)
  (set! editor-current-mode mode)
  (set! editor-last-type-error #f)
  (editor-status! "")
  (if (eq? mode 'scheme-mode)
      (editor-mode-name! "Scheme")
      (editor-mode-name! "Text")))

(define (editor-init-mode!)
  (if (scheme-buffer?)
      (set-editor-mode! 'scheme-mode)
      (set-editor-mode! 'text-mode)))

(define (format-scheme-status suffix)
  (let ((dirty (if (editor-buffer-dirty?) "*" "-"))
        (name (editor-buffer-name)))
    (string-append " " dirty " " name "  (Scheme) | " suffix)))

;; ---------------------------------------------------------------------------
;; S-expression extraction before point (UTF-8 & comment/string safe)
;; ---------------------------------------------------------------------------

(define (sexp-delim? ch)
  (or (char-whitespace? ch)
      (char=? ch #\()
      (char=? ch #\))
      (char=? ch #\[)
      (char=? ch #\])
      (char=? ch #\")
      (char=? ch #\;)
      (char=? ch #\')
      (char=? ch #\`)
      (char=? ch #\,)))

(define (extract-last-sexp)
  (let* ((pt (editor-point))
         (window (if (> pt 65536) 65536 pt))
         (start-byte (- pt window))
         (src (editor-read-at start-byte window))
         (n (string-length src)))
    (let loop ((i 0) (opens null) (qstart #f) (last-s #f) (last-e #f))
      (if (>= i n)
          (if (and last-s last-e (< last-s last-e))
              (substring src last-s last-e)
              #f)
          (let ((ch (string-ref src i)))
            (cond
             ;; Whitespace
             ((char-whitespace? ch)
              (loop (+ i 1) opens qstart last-s last-e))
             ;; Line comment
             ((char=? ch #\;)
              (let skip ((j (+ i 1)))
                (if (or (>= j n) (char=? (string-ref src j) #\newline))
                    (loop (+ j 1) opens qstart last-s last-e)
                    (skip (+ j 1)))))
             ;; Quote / quasiquote / unquote prefixes
             ((or (char=? ch #\') (char=? ch #\`) (char=? ch #\,))
              (let ((qs (if qstart qstart i))
                    (next (if (and (char=? ch #\,) (< (+ i 1) n) (char=? (string-ref src (+ i 1)) #\@))
                              (+ i 2)
                              (+ i 1))))
                (loop next opens qs last-s last-e)))
             ;; Open paren / bracket
             ((or (char=? ch #\() (char=? ch #\[))
              (let ((s (if qstart qstart i)))
                (loop (+ i 1) (cons s opens) #f last-s last-e)))
             ;; Close paren / bracket
             ((or (char=? ch #\)) (char=? ch #\]))
              (if (null? opens)
                  (loop (+ i 1) null #f last-s last-e)
                  (loop (+ i 1) (cdr opens) #f (car opens) (+ i 1))))
             ;; String literal
             ((char=? ch #\")
              (let ((s (if qstart qstart i)))
                (let scan ((j (+ i 1)))
                  (cond ((>= j n) (loop n opens #f s n))
                        ((char=? (string-ref src j) #\\) (scan (+ j 2)))
                        ((char=? (string-ref src j) #\") (loop (+ j 1) opens #f s (+ j 1)))
                        (else (scan (+ j 1)))))))
             ;; Hash literals (#\c, #', #(, #t, #f, etc.)
             ((char=? ch #\#)
              (let ((s (if qstart qstart i)))
                (cond
                 ((and (< (+ i 1) n) (char=? (string-ref src (+ i 1)) #\\))
                  (let scan ((j (if (< (+ i 2) n) (+ i 3) n)))
                    (if (or (>= j n) (sexp-delim? (string-ref src j)))
                        (loop j opens #f s j)
                        (scan (+ j 1)))))
                 ((and (< (+ i 1) n) (char=? (string-ref src (+ i 1)) #\'))
                  (loop (+ i 2) opens (if qstart qstart i) last-s last-e))
                 ((and (< (+ i 1) n) (char=? (string-ref src (+ i 1)) #\())
                  (loop (+ i 2) (cons s opens) #f last-s last-e))
                 (else
                  (let scan ((j (+ i 1)))
                    (if (or (>= j n) (sexp-delim? (string-ref src j)))
                        (loop j opens #f s j)
                        (scan (+ j 1))))))))
             ;; Ordinary atom
             (else
              (let ((s (if qstart qstart i)))
                (let scan ((j (+ i 1)))
                  (if (or (>= j n) (sexp-delim? (string-ref src j)))
                      (loop j opens #f s j)
                      (scan (+ j 1))))))))))))

;; ---------------------------------------------------------------------------
;; Built-in Commands
;; ---------------------------------------------------------------------------

;; Movement
(define-command 'forward-char (lambda () (editor-move-char! 1)))
(define-command 'backward-char (lambda () (editor-move-char! -1)))
(define-command 'next-line (lambda () (editor-move-line! 1)))
(define-command 'previous-line (lambda () (editor-move-line! -1)))
(define-command 'beginning-of-line (lambda () (editor-line-start!)))
(define-command 'end-of-line (lambda () (editor-line-end!)))
(define-command 'scroll-down (lambda () (editor-move-line! (editor-viewport-height))))
(define-command 'scroll-up (lambda () (editor-move-line! (- (editor-viewport-height)))))

;; Editing
(define-command 'newline (lambda () (editor-insert! "\n")))
(define-command 'indent-tab (lambda () (editor-insert! "  ")))
(define-command 'delete-backward-char (lambda () (editor-delete-backward!)))
(define-command 'delete-forward-char (lambda () (editor-delete-forward!)))

(define-command 'kill-line
  (lambda ()
    (let ((killed (editor-kill-line!)))
      (if (> (string-length killed) 0)
          (editor-kill-ring-push! killed)
          #f))))

(define-command 'yank
  (lambda ()
    (let ((text (editor-kill-ring-top)))
      (if (> (string-length text) 0)
          (editor-insert! text)
          #f))))

(define-command 'set-mark
  (lambda ()
    (editor-set-mark!)
    (editor-message! "Mark set")))

(define-command 'undo
  (lambda ()
    (if (editor-undo!)
        (editor-message! "Undo!")
        (editor-message! "No further undo information"))))

(define-command 'redo
  (lambda ()
    (if (editor-redo!)
        (editor-message! "Redo!")
        (editor-message! "No further redo information"))))

(define-command 'keyboard-quit
  (lambda ()
    (set! editor-pending-prefix #f)
    (set! editor-minibuffer-mode #f)
    (if (editor-minibuffer-active?)
        (editor-minibuffer-cancel!)
        #f)
    (editor-clear-mark!)
    (editor-message! "Quit")))

;; Modes
(define-command 'scheme-mode
  (lambda ()
    (set-editor-mode! 'scheme-mode)
    (editor-message! "Enabled scheme-mode")))

(define-command 'text-mode
  (lambda ()
    (set-editor-mode! 'text-mode)
    (editor-message! "Enabled text-mode")))

;; Typed Scheme Diagnostics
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

(define-command 'scheme-check-types
  (lambda ()
    (run-scheme-type-check "")))

(define-command 'scheme-goto-error
  (lambda ()
    (if editor-last-type-error
        (let* ((line (car editor-last-type-error))
               (col (cadr editor-last-type-error))
               (msg (caddr editor-last-type-error))
               (off (editor-line-col->offset (- line 1) (- col 1))))
          (editor-set-point! off)
          (editor-message! (string-append "L" (number->string line) ":" (number->string col) ": " msg)))
        (editor-message! "No type error"))))

;; Eval last sexp
(define-command 'eval-last-sexp
  (lambda ()
    (let ((expr (extract-last-sexp)))
      (if (not expr)
          (editor-message! "No expression before point")
          (let ((res (editor-eval-vm expr)))
            (if (eq? (car res) 'ok)
                (editor-message! (string-append "=> " (cadr res)))
                (editor-message! (string-append "Eval error: " (cadr res)))))))))

;; Files & Buffers
(define-command 'find-file
  (lambda ()
    (set! editor-minibuffer-mode 'find-file)
    (editor-minibuffer-start! "Find file: " "")))

(define-command 'save-buffer
  (lambda ()
    (let ((path (editor-buffer-path)))
      (if (string=? path "")
          (begin
            (set! editor-minibuffer-mode 'save-as)
            (editor-minibuffer-start! "Save file as: " ""))
          (begin
            (editor-save-buffer!)
            (if (eq? editor-current-mode 'scheme-mode)
                (run-scheme-type-check (string-append "Saved " path " | "))
                (editor-message! (string-append "Saved " path))))))))

(define-command 'switch-buffer
  (lambda ()
    (set! editor-minibuffer-mode 'switch-buffer)
    (editor-minibuffer-start! "Switch to buffer: " "")))

(define-command 'quit-editor
  (lambda ()
    (editor-quit!)))

;; Meta commands: M-x and M-:
(define (update-mx-preview!)
  (let* ((query (editor-minibuffer-text))
         (matches (fuzzy-match-commands query)))
    (if (or (string=? query "") (null? matches))
        (editor-minibuffer-set-prompt! "M-x ")
        (editor-minibuffer-set-prompt! (string-append "M-x [" (car matches) "] ")))))

(define-command 'execute-extended-command
  (lambda ()
    (set! editor-minibuffer-mode 'mx)
    (editor-minibuffer-start! "M-x " "")))

(define-command 'eval-expression
  (lambda ()
    (set! editor-minibuffer-mode 'eval)
    (editor-minibuffer-start! "Eval: " "")))

;; ---------------------------------------------------------------------------
;; Default Keybindings
;; ---------------------------------------------------------------------------

;; Movement
(global-set-key! "C-f" 'forward-char)
(global-set-key! "RIGHT" 'forward-char)
(global-set-key! "C-b" 'backward-char)
(global-set-key! "LEFT" 'backward-char)
(global-set-key! "C-n" 'next-line)
(global-set-key! "DOWN" 'next-line)
(global-set-key! "C-p" 'previous-line)
(global-set-key! "UP" 'previous-line)
(global-set-key! "C-a" 'beginning-of-line)
(global-set-key! "HOME" 'beginning-of-line)
(global-set-key! "C-e" 'end-of-line)
(global-set-key! "END" 'end-of-line)
(global-set-key! "PGDN" 'scroll-down)
(global-set-key! "C-v" 'scroll-down)
(global-set-key! "PGUP" 'scroll-up)
(global-set-key! "M-v" 'scroll-up)

;; Editing
(global-set-key! "RET" 'newline)
(global-set-key! "C-j" 'newline)
(global-set-key! "TAB" 'indent-tab)
(global-set-key! "DEL" 'delete-backward-char)
(global-set-key! "BACKSPACE" 'delete-backward-char)
(global-set-key! "C-d" 'delete-forward-char)
(global-set-key! "DELETE" 'delete-forward-char)
(global-set-key! "C-k" 'kill-line)
(global-set-key! "C-y" 'yank)
(global-set-key! "C-SPC" 'set-mark)
(global-set-key! "C-/" 'undo)
(global-set-key! "C-_" 'undo)
(global-set-key! "C-g" 'keyboard-quit)

;; Meta
(global-set-key! "M-x" 'execute-extended-command)
(global-set-key! "M-:" 'eval-expression)

;; Prefix maps
(global-set-key! "C-x" 'prefix-cx)
(global-set-key! "C-c" 'prefix-cc)

(cx-set-key! "C-f" 'find-file)
(cx-set-key! "C-s" 'save-buffer)
(cx-set-key! "b" 'switch-buffer)
(cx-set-key! "C-c" 'quit-editor)

;; scheme-mode bindings
(mode-cx-set-key! 'scheme-mode "C-e" 'eval-last-sexp)
(mode-cc-set-key! 'scheme-mode "C-t" 'scheme-check-types)
(mode-cc-set-key! 'scheme-mode "C-e" 'scheme-goto-error)

;; ---------------------------------------------------------------------------
;; Key Dispatch Loop (invoked from Go Session.OnKey via Bytecode VM)
;; ---------------------------------------------------------------------------

(define (printable-key? key)
  (and (= (string-length key) 1)
       (let ((cp (char->integer (string-ref key 0))))
         (and (>= cp 32) (not (= cp 127))))))

(define (handle-minibuffer-submit! mode input)
  (cond
   ((eq? mode 'mx)
    (let ((matches (fuzzy-match-commands input)))
      (cond ((alist-get editor-commands input)
             (call-command input))
            ((pair? matches)
             (call-command (car matches)))
            (else
             (editor-message! (string-append "No matching command: " input))))))
   ((eq? mode 'eval)
    (if (string=? input "")
        (editor-message! "")
        (let ((res (editor-eval-vm input)))
          (if (eq? (car res) 'ok)
              (editor-message! (string-append "=> " (cadr res)))
              (editor-message! (string-append "Eval error: " (cadr res)))))))
   ((eq? mode 'find-file)
    (if (string=? input "")
        (editor-message! "Cancelled")
        (let ((name (editor-open-file! input)))
          (editor-init-mode!)
          (editor-message! (string-append "Opened " name)))))
   ((eq? mode 'switch-buffer)
    (let* ((bufs (editor-list-buffers))
           (target (cond ((member input bufs) input)
                         (else
                          (let ((matches (fuzzy-match-list bufs input)))
                            (if (pair? matches) (car matches) #f))))))
      (if (and target (editor-switch-buffer! target))
          (begin
            (editor-init-mode!)
            (editor-message! (string-append "Switched to " target)))
          (editor-message! (string-append "No buffer: " input)))))
   ((eq? mode 'save-as)
    (if (string=? input "")
        (editor-message! "Cancelled")
        (begin
          (editor-save-buffer! input)
          (editor-init-mode!)
          (if (eq? editor-current-mode 'scheme-mode)
              (run-scheme-type-check (string-append "Saved " input " | "))
              (editor-message! (string-append "Saved " input))))))))

(define (dispatch-minibuffer-key key)
  (cond
   ((or (string=? key "C-g") (string=? key "ESC"))
    (set! editor-minibuffer-mode #f)
    (editor-minibuffer-cancel!)
    (editor-message! "Quit")
    #t)
   ((string=? key "RET")
    (let ((mode editor-minibuffer-mode)
          (input (editor-minibuffer-text)))
      (set! editor-minibuffer-mode #f)
      (editor-minibuffer-cancel!)
      (handle-minibuffer-submit! mode input)
      #t))
   ((string=? key "TAB")
    (let ((text (editor-minibuffer-text)))
      (cond
       ((eq? editor-minibuffer-mode 'mx)
        (let ((matches (fuzzy-match-commands text)))
          (if (pair? matches)
              (begin
                (editor-minibuffer-set-text! (car matches))
                (update-mx-preview!))
              #f)))
       ((eq? editor-minibuffer-mode 'switch-buffer)
        (let ((matches (fuzzy-match-list (editor-list-buffers) text)))
          (if (pair? matches)
              (editor-minibuffer-set-text! (car matches))
              #f)))))
    #t)
   ((or (string=? key "DEL") (string=? key "BACKSPACE"))
    (let* ((text (editor-minibuffer-text))
           (n (string-length text)))
      (if (> n 0)
          (editor-minibuffer-set-text! (substring text 0 (- n 1)))
          #f)
      (if (eq? editor-minibuffer-mode 'mx) (update-mx-preview!) #f))
    #t)
   ((string=? key "C-k")
    (editor-minibuffer-set-text! "")
    (if (eq? editor-minibuffer-mode 'mx) (update-mx-preview!) #f)
    #t)
   ((printable-key? key)
    (editor-minibuffer-set-text! (string-append (editor-minibuffer-text) key))
    (if (eq? editor-minibuffer-mode 'mx) (update-mx-preview!) #f)
    #t)
   (else #t)))

(define (lookup-prefixed-binding prefix key)
  (cond
   ((eq? prefix 'prefix-cx)
    (or (let ((mkm (alist-get editor-mode-cx-keymaps editor-current-mode)))
          (and mkm (alist-get mkm key)))
        (alist-get editor-cx-keymap key)))
   ((eq? prefix 'prefix-cc)
    (or (let ((mkm (alist-get editor-mode-cc-keymaps editor-current-mode)))
          (and mkm (alist-get mkm key)))
        (alist-get editor-cc-keymap key)))
   (else #f)))

(define (lookup-top-binding key)
  (or (let ((mkm (alist-get editor-mode-keymaps editor-current-mode)))
        (and mkm (alist-get mkm key)))
      (alist-get editor-global-keymap key)))

(define (editor-dispatch-key key)
  (cond
   ;; Minibuffer takes priority when active.
   ((editor-minibuffer-active?)
    (dispatch-minibuffer-key key))
   ;; Pending prefix key (C-x / C-c).
   (editor-pending-prefix
    (let ((prefix editor-pending-prefix))
      (set! editor-pending-prefix #f)
      (if (string=? key "C-g")
          (begin (editor-message! "Quit") #t)
          (let ((target (lookup-prefixed-binding prefix key)))
            (if target
                (begin
                  (editor-message! "")
                  (call-command target)
                  #t)
                (begin
                  (editor-message! (string-append (if (eq? prefix 'prefix-cx) "C-x " "C-c ") key " is undefined"))
                  #t))))))
   ;; Normal top-level key lookup.
   (else
    (let ((target (lookup-top-binding key)))
      (cond
       ((eq? target 'prefix-cx)
        (set! editor-pending-prefix 'prefix-cx)
        (editor-message! "C-x-")
        #t)
       ((eq? target 'prefix-cc)
        (set! editor-pending-prefix 'prefix-cc)
        (editor-message! "C-c-")
        #t)
       (target
        (editor-message! "")
        (call-command target)
        #t)
       ((printable-key? key)
        (editor-message! "")
        (editor-insert! key)
        #t)
       (else #f))))))
