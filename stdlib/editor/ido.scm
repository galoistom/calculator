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
(define ido-dir-mode? #f)
(define ido-literal-default? #f)
(define ido-user-cycled? #f)
(define ido-dir "")
(define ido-matches null)
(define ido-rotate-idx 0)
(define ido-hist-idx -1)
(define ido-hist-saved "")

;; Searchable popup overlay state (C-o inside minibuffer)
(define ido-popup-open? #f)
(define ido-popup-items null)
(define ido-popup-index 0)
(define ido-popup-search "")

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

(define (ido-sync-popup!)
  (if ido-popup-open?
      (let* ((items (ed-take ido-matches 200))
             (n (length items))
             (idx (if (> n 0) (ed-mod ido-popup-index n) 0)))
        (set! ido-popup-items items)
        (set! ido-popup-index idx)
        (set! ido-popup-search (editor-minibuffer-text))
        (editor-minibuffer-set-popup! #t items idx ido-popup-search))
      (begin
        (set! ido-popup-items null)
        (set! ido-popup-index 0)
        (set! ido-popup-search "")
        (editor-minibuffer-set-popup! #f null 0 ""))))

(define (ido-close-popup!)
  (set! ido-popup-open? #f)
  (ido-sync-popup!))

(define (ido-refresh! reset-rotate?)
  (let* ((query (editor-minibuffer-text))
         (matches (if reset-rotate?
                      (let* ((raw-cands (if ido-candidates-fn (ido-candidates-fn) null))
                             (mru (if ido-mru-fn (ido-mru-fn) null)))
                        (fuzzy-match-list-mru raw-cands query mru))
                      ido-matches))
         (n (length matches)))
    (set! ido-matches matches)
    (if (or reset-rotate? (= n 0))
        (begin
          (set! ido-rotate-idx 0)
          (set! ido-popup-index 0))
        (begin
          (set! ido-rotate-idx (ed-mod ido-rotate-idx n))
          (if ido-popup-open?
              (set! ido-popup-index (ed-mod ido-popup-index (max 1 (min n 200))))
              #f)))
    (if ido-file-mode?
        (editor-minibuffer-set-prompt! (string-append ido-prompt-base ido-dir))
        (editor-minibuffer-set-prompt! ido-prompt-base))
    (let* ((active (if (> n 0) (ed-list-ref matches ido-rotate-idx) #f))
           (exact? (and active
                        (or (= n 1)
                            (and (> (string-length query) 0)
                                 (string-ci=? active query))))))
      (editor-minibuffer-set-ido! matches ido-rotate-idx exact?)
      (ido-sync-popup!))))

(define (ido-close!)
  (set! ido-active #f)
  (set! ido-matches null)
  (set! ido-rotate-idx 0)
  (set! ido-user-cycled? #f)
  (set! ido-dir-mode? #f)
  (set! ido-literal-default? #f)
  (set! ido-popup-open? #f)
  (set! ido-popup-items null)
  (set! ido-popup-index 0)
  (set! ido-popup-search "")
  (editor-minibuffer-set-popup! #f null 0 "")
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
  (set! ido-user-cycled? #f)
  (ido-refresh! #t))

(define (ido-start! prompt candidates-fn on-accept options)
  (let ((initial (or (alist-get options 'initial) ""))
        (cat (or (alist-get options 'category) 'default))
        (mru-fn (alist-get options 'mru-fn))
        (file-mode? (if (alist-get options 'file-mode?) #t #f))
        (dir-mode? (if (alist-get options 'dir-mode?) #t #f))
        (literal-default? (if (alist-get options 'literal-default?) #t #f))
        (popup-open? (if (alist-get options 'popup-open?) #t #f))
        (dir (or (alist-get options 'dir) "")))
    (set! ido-active #t)
    (set! ido-prompt-base prompt)
    (set! ido-candidates-fn candidates-fn)
    (set! ido-mru-fn mru-fn)
    (set! ido-on-accept on-accept)
    (set! ido-category cat)
    (set! ido-file-mode? file-mode?)
    (set! ido-dir-mode? dir-mode?)
    (set! ido-literal-default? literal-default?)
    (set! ido-user-cycled? #f)
    (set! ido-popup-open? popup-open?)
    (set! ido-popup-items null)
    (set! ido-popup-index 0)
    (set! ido-popup-search "")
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
   ;; C-o: toggle searchable candidate popup (up to 200 items)
   ((string=? key "C-o")
    (set! ido-popup-open? (not ido-popup-open?))
    (if ido-popup-open?
        (set! ido-popup-index ido-rotate-idx)
        #f)
    (ido-sync-popup!))
   ;; Abort: closes popup first if open; second C-g aborts minibuffer
   ((or (string=? key "C-g") (string=? key "ESC"))
    (if ido-popup-open?
        (ido-close-popup!)
        (begin
          (ido-close!)
          (editor-message! "Quit"))))
   ;; Move / rotate forward
   ((or (string=? key "C-n") (string=? key "DOWN") (string=? key "C-s") (string=? key "RIGHT"))
    (if ido-popup-open?
        (let ((n (length ido-popup-items)))
          (if (> n 0)
              (let ((next (ed-mod (+ ido-popup-index 1) n)))
                (set! ido-popup-index next)
                (set! ido-rotate-idx next)
                (set! ido-user-cycled? #t)
                (ido-refresh! #f))
              #f))
        (let ((n (length ido-matches)))
          (if (> n 0)
              (begin
                (set! ido-rotate-idx (ed-mod (+ ido-rotate-idx 1) n))
                (set! ido-user-cycled? #t)
                (ido-refresh! #f))
              #f))))
   ;; Move / rotate backward
   ((or (string=? key "C-p") (string=? key "UP") (string=? key "C-r") (string=? key "LEFT"))
    (if ido-popup-open?
        (let ((n (length ido-popup-items)))
          (if (> n 0)
              (let ((prev (ed-mod (- ido-popup-index 1) n)))
                (set! ido-popup-index prev)
                (set! ido-rotate-idx prev)
                (set! ido-user-cycled? #t)
                (ido-refresh! #f))
              #f))
        (let ((n (length ido-matches)))
          (if (> n 0)
              (begin
                (set! ido-rotate-idx (ed-mod (- ido-rotate-idx 1) n))
                (set! ido-user-cycled? #t)
                (ido-refresh! #f))
              #f))))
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
              (set! ido-user-cycled? #f)
              (editor-minibuffer-set-text! (ed-list-ref hist next))
              (ido-refresh! #t)))
          #f)))
   ((string=? key "M-n")
    (let ((hist (minibuffer-history-get ido-category)))
      (cond ((> ido-hist-idx 0)
             (set! ido-hist-idx (- ido-hist-idx 1))
             (set! ido-user-cycled? #f)
             (editor-minibuffer-set-text! (ed-list-ref hist ido-hist-idx))
             (ido-refresh! #t))
            ((= ido-hist-idx 0)
             (set! ido-hist-idx -1)
             (set! ido-user-cycled? #f)
             (editor-minibuffer-set-text! ido-hist-saved)
             (ido-refresh! #t))
            (else #f))))
   ;; C-j / M-RET: accept exact literal typed input (bypassing candidate matches)
   ((or (string=? key "C-j") (string=? key "M-RET"))
    (let ((query (editor-minibuffer-text)))
      (ido-accept-value!
       (if ido-file-mode? (string-append ido-dir query) query))))
   ;; RET: accept popup selection, literal default (write-file), directory mode, or front candidate
   ((string=? key "RET")
    (let ((query (editor-minibuffer-text)))
      (cond
       ((and ido-popup-open? (pair? ido-popup-items))
        (let ((chosen (ed-list-ref ido-popup-items ido-popup-index)))
          (if (and ido-file-mode? (not ido-dir-mode?) (string-ends-with? chosen "/"))
              (ido-descend-dir! (string-append ido-dir chosen))
              (ido-accept-value!
               (if ido-file-mode? (string-append ido-dir chosen) chosen)))))
       (ido-dir-mode?
        (cond
         ((and (= (string-length query) 0) (not ido-user-cycled?))
          (ido-accept-value! ido-dir))
         ((pair? ido-matches)
          (ido-accept-value!
           (string-append ido-dir (ed-list-ref ido-matches ido-rotate-idx))))
         (else
          (ido-accept-value! (string-append ido-dir query)))))
       ((and ido-literal-default? (not ido-user-cycled?) (> (string-length query) 0))
        (let ((full (if ido-file-mode? (string-append ido-dir query) query)))
          (if (and ido-file-mode? (editor-path-is-dir? full))
              (ido-descend-dir! full)
              (ido-accept-value! full))))
       ((pair? ido-matches)
        (let ((chosen (ed-list-ref ido-matches ido-rotate-idx)))
          (if (and ido-file-mode? (string-ends-with? chosen "/"))
              (ido-descend-dir! (string-append ido-dir chosen))
              (ido-accept-value!
               (if ido-file-mode? (string-append ido-dir chosen) chosen)))))
       (else
        (ido-accept-value!
         (if ido-file-mode? (string-append ido-dir query) query))))))
   ;; TAB: complete longest common prefix, or apply/descend the selected candidate
   ((string=? key "TAB")
    (let ((query (editor-minibuffer-text))
          (n (length ido-matches)))
      (cond
       ((and ido-popup-open? (pair? ido-popup-items))
        (let ((chosen (ed-list-ref ido-popup-items ido-popup-index)))
          (if (and ido-file-mode? (string-ends-with? chosen "/"))
              (ido-descend-dir! (string-append ido-dir chosen))
              (begin
                (editor-minibuffer-set-text! chosen)
                (set! ido-user-cycled? #f)
                (ido-refresh! #t)))))
       ((= n 0) #f)
       ((= n 1)
        (let ((only (car ido-matches)))
          (cond
           ((and ido-file-mode? (string-ends-with? only "/"))
            (ido-descend-dir! (string-append ido-dir only)))
           ((not (string-ci=? query only))
            (editor-minibuffer-set-text! only)
            (set! ido-user-cycled? #f)
            (ido-refresh! #t))
           (else
            (ido-accept-value!
             (if ido-file-mode? (string-append ido-dir only) only))))))
       (else
        (let ((lcp (ido-common-prefix ido-matches))
              (chosen (ed-list-ref ido-matches ido-rotate-idx)))
          (if (and (not ido-user-cycled?)
                   (> (string-length lcp) (string-length query)))
              (begin
                (editor-minibuffer-set-text! lcp)
                (set! ido-user-cycled? #f)
                (ido-refresh! #t))
              (if (and ido-file-mode? (string-ends-with? chosen "/"))
                  (ido-descend-dir! (string-append ido-dir chosen))
                  (if (not (string-ci=? query chosen))
                      (begin
                        (editor-minibuffer-set-text! chosen)
                        (set! ido-user-cycled? #f)
                        (ido-refresh! #t))
                      #f))))))))
   ;; Inline cursor navigation (keeps LEFT/RIGHT/C-p/C-n/C-r/C-s for candidate cycling)
   ((or (string=? key "C-a") (string=? key "HOME"))
    (editor-minibuffer-set-cursor! 0))
   ((or (string=? key "C-e") (string=? key "END"))
    (editor-minibuffer-set-cursor! (string-length (editor-minibuffer-text))))
   ((string=? key "C-b")
    (mb-move-cursor-by! -1))
   ((string=? key "C-f")
    (mb-move-cursor-by! 1))
   ((or (string=? key "M-b") (string=? key "M-LEFT") (string=? key "C-LEFT"))
    (editor-minibuffer-set-cursor! (mb-prev-word (editor-minibuffer-text) (editor-minibuffer-cursor))))
   ((or (string=? key "M-f") (string=? key "M-RIGHT") (string=? key "C-RIGHT"))
    (editor-minibuffer-set-cursor! (mb-next-word (editor-minibuffer-text) (editor-minibuffer-cursor))))
   ;; DEL / BACKSPACE: delete char at cursor, or ascend parent directory when empty in file mode
   ((or (string=? key "DEL") (string=? key "BACKSPACE"))
    (let ((n (string-length (editor-minibuffer-text))))
      (cond
       ((> n 0)
        (if (mb-backspace!)
            (begin
              (set! ido-user-cycled? #f)
              (ido-refresh! #t))
            #f))
       (ido-file-mode?
        (ido-descend-dir! (ido-parent-dir ido-dir)))
       (else #f))))
   ;; C-d / DELETE / DC: delete char after cursor
   ((or (string=? key "C-d") (string=? key "DELETE") (string=? key "DC"))
    (if (mb-delete-forward!)
        (begin
          (set! ido-user-cycled? #f)
          (ido-refresh! #t))
        #f))
   ;; M-DEL / M-BACKSPACE / C-DEL / C-BACKSPACE / C-w: kill backward word
   ((or (string=? key "M-DEL") (string=? key "M-BACKSPACE") (string=? key "C-DEL") (string=? key "C-BACKSPACE") (string=? key "C-w"))
    (if (mb-kill-backward-word!)
        (begin
          (set! ido-user-cycled? #f)
          (ido-refresh! #t))
        #f))
   ;; M-d / M-DELETE / M-DC: kill forward word
   ((or (string=? key "M-d") (string=? key "M-DELETE") (string=? key "M-DC"))
    (if (mb-kill-forward-word!)
        (begin
          (set! ido-user-cycled? #f)
          (ido-refresh! #t))
        #f))
   ;; C-k: kill to end of line (or clear entire query when at end)
   ((string=? key "C-k")
    (mb-kill-line!)
    (set! ido-user-cycled? #f)
    (ido-refresh! #t))
   ;; C-u: kill back to start of line
   ((string=? key "C-u")
    (mb-kill-backward-line!)
    (set! ido-user-cycled? #f)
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
        (mb-insert-at-cursor! "/")
        (set! ido-user-cycled? #f)
        (ido-refresh! #t)))))
   ;; Printable char: insert at cursor and re-filter
   ((printable-key? key)
    (mb-type-key! key)
    (set! ido-user-cycled? #f)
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
  (ido-ensure-slash (editor-default-directory)))

(define (ido-dir-candidates dir)
  (ed-filter (lambda (name) (string-ends-with? name "/"))
             (editor-list-dir dir)))

(define (open-file-result! path)
  (if (= (string-length path) 0)
      (editor-message! "Cancelled")
      (let ((name (editor-open-file! path)))
        (editor-record-file-stamp!)
        (editor-init-mode!)
        (run-hooks! 'after-load-file)
        (editor-message! (string-append "Opened " name)))))

(define (write-file-result! path)
  (if (= (string-length path) 0)
      (editor-message! "Cancelled")
      (begin
        (run-hooks! 'before-save)
        (editor-write-file! path)
        (editor-init-mode!)
        (run-hooks! 'after-save)
        (editor-message! (string-append "Wrote " path)))))

(define-command 'write-file "Write current buffer to a new file path with literal-default ido (C-x C-w)."
  (lambda ()
    (if editor-ido-enabled
        (ido-start!
         "Write file: "
         (lambda () (editor-list-dir ido-dir))
         write-file-result!
         (list (cons 'category 'file)
               (cons 'file-mode? #t)
               (cons 'literal-default? #t)
               (cons 'dir (ido-starting-dir))))
        (simple-minibuffer-start!
         "Write file: " (editor-buffer-path) 'file write-file-result!))))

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
  (let* ((raw-bufs (editor-list-buffers))
         (bufs (if (member "*Messages*" raw-bufs)
                   raw-bufs
                   (append raw-bufs (list "*Messages*"))))
         (cur (editor-buffer-name))
         (mru-others (ed-filter (lambda (b) (and (not (string=? b cur)) (member b bufs)))
                                editor-buffer-mru))
         (rem-others (ed-filter (lambda (b) (and (not (string=? b cur)) (not (member b mru-others))))
                                bufs)))
    (append mru-others rem-others (if (member cur bufs) (list cur) null))))

(define (switch-buffer-result! target)
  (let* ((bufs (editor-list-buffers))
         (chosen (cond ((string=? target "*Messages*") "*Messages*")
                       ((member target bufs) target)
                       ((not editor-ido-enabled)
                        (let ((matches (fuzzy-match-list (if (member "*Messages*" bufs)
                                                             bufs
                                                             (append bufs (list "*Messages*")))
                                                         target)))
                          (if (pair? matches) (car matches) #f)))
                       (else #f))))
    (cond
     ((and chosen (string=? chosen "*Messages*"))
      (call-command 'view-echo-area-messages))
     ((and chosen (editor-switch-buffer! chosen))
      (begin
        (editor-init-mode!)
        (editor-message! (string-append "Switched to " chosen))))
     ((> (string-length target) 0)
      (begin
        (editor-new-buffer! target "")
        (editor-init-mode!)
        (editor-message! (string-append "Created buffer " target))))
     (else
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
(cx-set-key! "C-w" 'write-file)
(cx-set-key! "b" 'ido-switch-buffer)
(cx-set-key! "k" 'ido-kill-buffer)
