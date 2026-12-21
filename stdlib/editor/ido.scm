;; stdlib/editor/ido.scm — Authentic Emacs ido-mode engine wired to
;; C-x C-f (ido-find-file), C-x b (ido-switch-buffer), C-x k (ido-kill-buffer),
;; and M-x (ido-execute-extended-command, smex-style with MRU ranking).

(define editor-ido-enabled #t)

;; MRU list for M-x commands (most recently executed first)
(define ido-mx-mru null)

;; Active ido session state
(define ido-active #f)
(define ido-prompt-base "")
(define ido-candidates-fn #f)
(define ido-mru-fn #f)
(define ido-on-accept #f)
(define ido-category 'default)
(define ido-file-mode? #f)
(define ido-dir "")
(define ido-matches null)
(define ido-rotate-idx 0)
(define ido-hist-idx -1)
(define ido-hist-saved "")

;; ---------------------------------------------------------------------------
;; Path & prefix helpers
;; ---------------------------------------------------------------------------

(define (ido-ensure-slash dir)
  (let ((n (string-length dir)))
    (cond ((= n 0) "/")
          ((string-ends-with? dir "/") dir)
          (else (string-append dir "/")))))

(define (ido-parent-dir dir)
  (let* ((d (ido-ensure-slash dir))
         (n (string-length d)))
    (if (<= n 1)
        "/"
        (let* ((trimmed (substring d 0 (- n 1)))
               (parent (editor-path-dir trimmed)))
          (ido-ensure-slash parent)))))

(define (ido-common-prefix-two a b)
  (let ((lim (min (string-length a) (string-length b))))
    (let loop ((i 0))
      (if (or (= i lim)
              (not (char=? (char-downcase (string-ref a i))
                           (char-downcase (string-ref b i)))))
          (substring a 0 i)
          (loop (+ i 1))))))

(define (ido-common-prefix xs)
  (cond ((null? xs) "")
        ((null? (cdr xs)) (car xs))
        (else
         (fold ido-common-prefix-two (car xs) (cdr xs)))))

(define (ido-record-mx-mru! cmd)
  (if (and (string? cmd) (> (string-length cmd) 0))
      (set! ido-mx-mru (cons cmd (ed-take (ed-remove cmd ido-mx-mru) 63)))
      #f))

;; ---------------------------------------------------------------------------
;; Generic reusable ido engine
;; ---------------------------------------------------------------------------

(define (ido-refresh! reset-rotate?)
  (let* ((query (editor-minibuffer-text))
         (raw-cands (if ido-candidates-fn (ido-candidates-fn) null))
         (mru (if ido-mru-fn (ido-mru-fn) null))
         (matches (fuzzy-match-list-mru raw-cands query mru))
         (n (length matches)))
    (set! ido-matches matches)
    (if (or reset-rotate? (= n 0))
        (set! ido-rotate-idx 0)
        (set! ido-rotate-idx (ed-mod ido-rotate-idx n)))
    (if ido-file-mode?
        (editor-minibuffer-set-prompt! (string-append ido-prompt-base ido-dir))
        (editor-minibuffer-set-prompt! ido-prompt-base))
    (let* ((active (if (> n 0) (ed-list-ref matches ido-rotate-idx) #f))
           (exact? (and active
                        (or (= n 1)
                            (and (> (string-length query) 0)
                                 (string-ci=? active query))))))
      (editor-minibuffer-set-ido! matches ido-rotate-idx exact?))))

(define (ido-close!)
  (set! ido-active #f)
  (set! ido-matches null)
  (set! ido-rotate-idx 0)
  (editor-minibuffer-cancel!))

(define (ido-accept-value! val)
  (let ((cb ido-on-accept)
        (cat ido-category))
    (ido-close!)
    (minibuffer-history-push! cat val)
    (if cb (cb val) #f)))

(define (ido-descend-dir! next-dir)
  (set! ido-dir (ido-ensure-slash next-dir))
  (editor-minibuffer-set-text! "")
  (set! ido-hist-idx -1)
  (ido-refresh! #t))

(define (ido-start! prompt candidates-fn on-accept options)
  (let ((initial (or (alist-get options 'initial) ""))
        (cat (or (alist-get options 'category) 'default))
        (mru-fn (alist-get options 'mru-fn))
        (file-mode? (if (alist-get options 'file-mode?) #t #f))
        (dir (or (alist-get options 'dir) "")))
    (set! ido-active #t)
    (set! ido-prompt-base prompt)
    (set! ido-candidates-fn candidates-fn)
    (set! ido-mru-fn mru-fn)
    (set! ido-on-accept on-accept)
    (set! ido-category cat)
    (set! ido-file-mode? file-mode?)
    (set! ido-dir (if file-mode? (ido-ensure-slash dir) ""))
    (set! ido-rotate-idx 0)
    (set! ido-hist-idx -1)
    (set! ido-hist-saved initial)
    (editor-minibuffer-start!
     (if file-mode? (string-append prompt ido-dir) prompt)
     initial)
    (ido-refresh! #t)))

(define (ido-handle-key key)
  (cond
   ;; Abort
   ((or (string=? key "C-g") (string=? key "ESC"))
    (ido-close!)
    (editor-message! "Quit"))
   ;; Rotate forward
   ((or (string=? key "C-s") (string=? key "RIGHT") (string=? key "C-n"))
    (let ((n (length ido-matches)))
      (if (> n 0)
          (begin
            (set! ido-rotate-idx (ed-mod (+ ido-rotate-idx 1) n))
            (ido-refresh! #f))
          #f)))
   ;; Rotate backward
   ((or (string=? key "C-r") (string=? key "LEFT") (string=? key "C-p"))
    (let ((n (length ido-matches)))
      (if (> n 0)
          (begin
            (set! ido-rotate-idx (ed-mod (- ido-rotate-idx 1) n))
            (ido-refresh! #f))
          #f)))
   ;; Minibuffer history (M-p / M-n)
   ((string=? key "M-p")
    (let* ((hist (minibuffer-history-get ido-category))
           (n (length hist)))
      (if (> n 0)
          (begin
            (if (< ido-hist-idx 0)
                (set! ido-hist-saved (editor-minibuffer-text))
                #f)
            (let ((next (min (- n 1) (+ ido-hist-idx 1))))
              (set! ido-hist-idx next)
              (editor-minibuffer-set-text! (ed-list-ref hist next))
              (ido-refresh! #t)))
          #f)))
   ((string=? key "M-n")
    (let ((hist (minibuffer-history-get ido-category)))
      (cond ((> ido-hist-idx 0)
             (set! ido-hist-idx (- ido-hist-idx 1))
             (editor-minibuffer-set-text! (ed-list-ref hist ido-hist-idx))
             (ido-refresh! #t))
            ((= ido-hist-idx 0)
             (set! ido-hist-idx -1)
             (editor-minibuffer-set-text! ido-hist-saved)
             (ido-refresh! #t))
            (else #f))))
   ;; C-j: accept exact typed input (create new file/buffer bypassing matches)
   ((string=? key "C-j")
    (let ((query (editor-minibuffer-text)))
      (ido-accept-value!
       (if ido-file-mode? (string-append ido-dir query) query))))
   ;; RET: accept current front candidate (or descend into directory)
   ((string=? key "RET")
    (let ((query (editor-minibuffer-text)))
      (if (pair? ido-matches)
          (let ((chosen (ed-list-ref ido-matches ido-rotate-idx)))
            (if (and ido-file-mode? (string-ends-with? chosen "/"))
                (ido-descend-dir! (string-append ido-dir chosen))
                (ido-accept-value!
                 (if ido-file-mode? (string-append ido-dir chosen) chosen))))
          (ido-accept-value!
           (if ido-file-mode? (string-append ido-dir query) query)))))
   ;; TAB: complete longest common prefix; single match fills or descends dir
   ((string=? key "TAB")
    (let ((query (editor-minibuffer-text))
          (n (length ido-matches)))
      (cond
       ((= n 0) #f)
       ((= n 1)
        (let ((only (car ido-matches)))
          (cond
           ((and ido-file-mode? (string-ends-with? only "/"))
            (ido-descend-dir! (string-append ido-dir only)))
           ((not (string-ci=? query only))
            (editor-minibuffer-set-text! only)
            (ido-refresh! #t))
           (else
            (ido-accept-value!
             (if ido-file-mode? (string-append ido-dir only) only))))))
       (else
        (let ((lcp (ido-common-prefix ido-matches)))
          (if (> (string-length lcp) (string-length query))
              (begin
                (editor-minibuffer-set-text! lcp)
                (ido-refresh! #t))
              #f))))))
   ;; DEL / BACKSPACE: delete char, or ascend parent directory when empty in file mode
   ((or (string=? key "DEL") (string=? key "BACKSPACE"))
    (let* ((query (editor-minibuffer-text))
           (n (string-length query)))
      (cond
       ((> n 0)
        (editor-minibuffer-set-text! (substring query 0 (- n 1)))
        (ido-refresh! #t))
       (ido-file-mode?
        (ido-descend-dir! (ido-parent-dir ido-dir)))
       (else #f))))
   ;; C-k: clear query
   ((string=? key "C-k")
    (editor-minibuffer-set-text! "")
    (ido-refresh! #t))
   ;; File-mode shortcuts: "~" -> $HOME/, "/" -> root or descend directory
   ((and ido-file-mode? (string=? key "~"))
    (ido-descend-dir! (editor-expand-path "~")))
   ((and ido-file-mode? (string=? key "/"))
    (let ((query (editor-minibuffer-text)))
      (cond
       ((= (string-length query) 0)
        (ido-descend-dir! "/"))
       ((editor-path-is-dir? (string-append ido-dir query))
        (ido-descend-dir! (string-append ido-dir query)))
       ((and (pair? ido-matches)
             (string-ends-with? (ed-list-ref ido-matches ido-rotate-idx) "/"))
        (ido-descend-dir! (string-append ido-dir (ed-list-ref ido-matches ido-rotate-idx))))
       (else
        (editor-minibuffer-set-text! (string-append query "/"))
        (ido-refresh! #t)))))
   ;; Printable char: append to query and re-filter
   ((printable-key? key)
    (editor-minibuffer-set-text! (string-append (editor-minibuffer-text) key))
    (ido-refresh! #t))
   (else #f)))

(register-special-handler! 'ido (lambda () ido-active) ido-handle-key)

;; ---------------------------------------------------------------------------
;; Ido Entry Points: M-x, C-x C-f, C-x b, C-x k + ido-mode toggle
;; ---------------------------------------------------------------------------

(define-command 'ido-mode "Toggle interactive ido-mode completion for files, buffers, and M-x."
  (lambda ()
    (set! editor-ido-enabled (not editor-ido-enabled))
    (editor-message! (if editor-ido-enabled "Ido mode enabled" "Ido mode disabled"))))

(define (ido-starting-dir)
  (let ((p (editor-buffer-path)))
    (if (> (string-length p) 0)
        (ido-ensure-slash (editor-path-dir p))
        (ido-ensure-slash (editor-cwd)))))

(define (open-file-result! path)
  (if (= (string-length path) 0)
      (editor-message! "Cancelled")
      (let ((name (editor-open-file! path)))
        (editor-init-mode!)
        (editor-message! (string-append "Opened " name)))))

(define-command 'ido-find-file "Open or create a file with ido directory navigation (C-x C-f)."
  (lambda ()
    (if editor-ido-enabled
        (ido-start!
         "Find file: "
         (lambda () (editor-list-dir ido-dir))
         open-file-result!
         (list (cons 'category 'file)
               (cons 'file-mode? #t)
               (cons 'dir (ido-starting-dir))))
        (simple-minibuffer-start!
         "Find file: " "" 'file open-file-result!))))

(define-command 'find-file "Open a file (uses ido-find-file when ido-mode is enabled)."
  (lambda () (call-command 'ido-find-file)))

(define (switch-buffer-mru-list)
  (let* ((bufs (editor-list-buffers))
         (cur (editor-buffer-name))
         (mru-others (ed-filter (lambda (b) (and (not (string=? b cur)) (member b bufs)))
                                editor-buffer-mru))
         (rem-others (ed-filter (lambda (b) (and (not (string=? b cur)) (not (member b mru-others))))
                                bufs)))
    (append mru-others rem-others (if (member cur bufs) (list cur) null))))

(define (switch-buffer-result! target)
  (let* ((bufs (editor-list-buffers))
         (chosen (cond ((member target bufs) target)
                       (else
                        (let ((matches (fuzzy-match-list bufs target)))
                          (if (pair? matches) (car matches) #f))))))
    (if (and chosen (editor-switch-buffer! chosen))
        (begin
          (editor-init-mode!)
          (editor-message! (string-append "Switched to " chosen)))
        (if (> (string-length target) 0)
            (begin
              (editor-new-buffer! target "")
              (editor-init-mode!)
              (editor-message! (string-append "Created buffer " target)))
            (editor-message! "Cancelled")))))

(define-command 'ido-switch-buffer "Switch buffer interactively with MRU ordering (C-x b)."
  (lambda ()
    (if editor-ido-enabled
        (ido-start!
         "Switch to buffer: "
         switch-buffer-mru-list
         switch-buffer-result!
         (list (cons 'category 'buffer)
               (cons 'mru-fn switch-buffer-mru-list)))
        (simple-minibuffer-start!
         "Switch to buffer: " "" 'buffer switch-buffer-result!))))

(define-command 'switch-buffer "Switch buffer (uses ido-switch-buffer when ido-mode is enabled)."
  (lambda () (call-command 'ido-switch-buffer)))

(define (kill-buffer-mru-list)
  (let* ((bufs (editor-list-buffers))
         (cur (editor-buffer-name))
         (mru-others (ed-filter (lambda (b) (and (not (string=? b cur)) (member b bufs)))
                                editor-buffer-mru))
         (rem-others (ed-filter (lambda (b) (and (not (string=? b cur)) (not (member b mru-others))))
                                bufs)))
    (append (if (member cur bufs) (list cur) null) mru-others rem-others)))

(define (kill-buffer-result! target)
  (let ((name (if (= (string-length target) 0) (editor-buffer-name) target)))
    (if (editor-kill-buffer! name)
        (begin
          (editor-init-mode!)
          (editor-message! (string-append "Killed buffer " name)))
        (editor-message! (string-append "No buffer: " name)))))

(define-command 'ido-kill-buffer "Kill a buffer interactively, defaulting to current buffer (C-x k)."
  (lambda ()
    (if editor-ido-enabled
        (ido-start!
         "Kill buffer: "
         kill-buffer-mru-list
         kill-buffer-result!
         (list (cons 'category 'buffer)
               (cons 'mru-fn kill-buffer-mru-list)))
        (simple-minibuffer-start!
         "Kill buffer: " (editor-buffer-name) 'buffer kill-buffer-result!))))

(define-command 'kill-buffer "Kill buffer (uses ido-kill-buffer when ido-mode is enabled)."
  (lambda () (call-command 'ido-kill-buffer)))

(define (mx-execute-result! input)
  (let* ((matches (fuzzy-match-list-mru (list-commands) input ido-mx-mru))
         (cmd (cond ((command-proc input) input)
                    ((pair? matches) (car matches))
                    (else #f))))
    (if cmd
        (begin
          (ido-record-mx-mru! cmd)
          (call-command cmd))
        (editor-message! (string-append "No matching command: " input)))))

(define-command 'ido-execute-extended-command "Execute an extended command with ido flex completion & MRU (M-x)."
  (lambda ()
    (if editor-ido-enabled
        (ido-start!
         "M-x "
         list-commands
         mx-execute-result!
         (list (cons 'category 'mx)
               (cons 'mru-fn (lambda () ido-mx-mru))))
        (simple-minibuffer-start!
         "M-x " "" 'mx mx-execute-result!))))

(define-command 'execute-extended-command "Execute extended command (M-x)."
  (lambda () (call-command 'ido-execute-extended-command)))

;; Wire standard Emacs bindings to ido entry points
(global-set-key! "M-x" 'ido-execute-extended-command)
(cx-set-key! "C-f" 'ido-find-file)
(cx-set-key! "b" 'ido-switch-buffer)
(cx-set-key! "k" 'ido-kill-buffer)
