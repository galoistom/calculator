;; stdlib/editor/core.scm — Core Emacs command registry, keymaps, universal argument,
;; keyboard macros, editing/navigation/kill-ring, multi-window, buffer list, and key dispatch.

;; ---------------------------------------------------------------------------
;; Small list & string utilities
;; ---------------------------------------------------------------------------

(define (editor->string x)
  (cond ((string? x) x)
        ((symbol? x) (symbol->string x))
        ((number? x) (number->string x))
        (else "")))

(define (ed-mod a b)
  (let ((r (- a (* (quotient a b) b))))
    (if (< r 0) (+ r b) r)))

(define (ed-list-ref xs idx)
  (let loop ((rest xs) (i idx))
    (cond ((null? rest) #f)
          ((= i 0) (car rest))
          (else (loop (cdr rest) (- i 1))))))

(define (ed-filter pred xs)
  (let loop ((rest xs) (acc null))
    (if (null? rest)
        (reverse acc)
        (loop (cdr rest) (if (pred (car rest)) (cons (car rest) acc) acc)))))

(define (ed-take xs n)
  (let loop ((rest xs) (k n) (acc null))
    (if (or (null? rest) (<= k 0))
        (reverse acc)
        (loop (cdr rest) (- k 1) (cons (car rest) acc)))))

(define (ed-remove item xs)
  (ed-filter (lambda (x) (not (equal? x item))) xs))

(define (ed-index-of item xs)
  (let loop ((rest xs) (i 0))
    (cond ((null? rest) #f)
          ((equal? (car rest) item) i)
          (else (loop (cdr rest) (+ i 1))))))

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

(define (string-ends-with? s suffix)
  (let ((ns (string-length s))
        (nf (string-length suffix)))
    (and (>= ns nf)
         (string=? (substring s (- ns nf) ns) suffix))))

(define (string-starts-with? s prefix)
  (let ((ns (string-length s))
        (np (string-length prefix)))
    (and (>= ns np)
         (string=? (substring s 0 np) prefix))))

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

(define (string-trim s)
  (let* ((n (string-length s))
         (start (let loop ((i 0))
                  (if (or (>= i n) (not (char-whitespace? (string-ref s i))))
                      i
                      (loop (+ i 1)))))
         (end (let loop ((i n))
                (if (or (<= i start) (not (char-whitespace? (string-ref s (- i 1)))))
                    i
                    (loop (- i 1))))))
    (substring s start end)))

(define (parse-int-string s)
  (let* ((t (string-trim s))
         (n (string-length t)))
    (if (= n 0)
        #f
        (let* ((neg (char=? (string-ref t 0) #\-))
               (start (if (or neg (char=? (string-ref t 0) #\+)) 1 0)))
          (if (>= start n)
              #f
              (let loop ((i start) (acc 0))
                (if (= i n)
                    (if neg (- acc) acc)
                    (let* ((ch (string-ref t i))
                           (cp (char->integer ch)))
                      (if (and (>= cp 48) (<= cp 57))
                          (loop (+ i 1) (+ (* acc 10) (- cp 48)))
                          #f)))))))))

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
;; Command registry & fuzzy scoring
;; ---------------------------------------------------------------------------

(define editor-commands null)

;; (define-command name proc) or (define-command name doc proc)
(define (define-command name . rest)
  (let* ((cmd-name (editor->string name))
         (doc (if (= (length rest) 2) (car rest) ""))
         (proc (if (= (length rest) 2) (cadr rest) (car rest))))
    (set! editor-commands (alist-set editor-commands cmd-name (cons doc proc)))
    cmd-name))

(define (command-doc name)
  (let ((entry (alist-get editor-commands (editor->string name))))
    (if entry (car entry) "")))

(define (command-proc name)
  (let ((entry (alist-get editor-commands (editor->string name))))
    (if entry (cdr entry) #f)))

(define (list-commands)
  (sort-list (map car editor-commands) string<?))

;; Rank candidates by (tier, mru-rank, span, name):
;;   0 = exact match
;;   1 = prefix match
;;   2 = contiguous substring match
;;   3 = fuzzy subsequence match
(define (fuzzy-score-mru cand query mru-list)
  (let ((mru-idx (or (ed-index-of cand mru-list) 1000000)))
    (cond ((= (string-length query) 0) (list 0 mru-idx 0 cand))
          ((string-ci=? cand query) (list 0 mru-idx 0 cand))
          ((string-prefix-ci? cand query) (list 1 mru-idx 0 cand))
          (else
           (let ((pos (string-contains-ci? cand query)))
             (if pos
                 (list 2 mru-idx pos cand)
                 (let ((sub (fuzzy-subsequence-span cand query)))
                   (if sub
                       (list 3 mru-idx (cdr sub) cand)
                       #f))))))))

(define (fuzzy-mru-entry<? a b)
  (let ((ta (car a)) (tb (car b))
        (ma (cadr a)) (mb (cadr b))
        (sa (caddr a)) (sb (caddr b))
        (na (cadddr a)) (nb (cadddr b)))
    (cond ((< ta tb) #t)
          ((> ta tb) #f)
          ((< ma mb) #t)
          ((> ma mb) #f)
          ((< sa sb) #t)
          ((> sa sb) #f)
          (else (string<? na nb)))))

(define (fuzzy-match-list-mru items query mru-list)
  (if (= (string-length query) 0)
      (if (null? mru-list)
          items
          (let* ((mru-present (ed-filter (lambda (x) (member x items)) mru-list))
                 (rest (ed-filter (lambda (x) (not (member x mru-present))) items)))
            (append mru-present rest)))
      (let loop ((rest items) (scored null))
        (if (null? rest)
            (map cadddr (sort-list scored fuzzy-mru-entry<?))
            (let ((s (fuzzy-score-mru (car rest) query mru-list)))
              (loop (cdr rest) (if s (cons s scored) scored)))))))

(define (fuzzy-match-list items query)
  (fuzzy-match-list-mru items query null))

(define (fuzzy-match-commands query)
  (fuzzy-match-list (list-commands) query))

;; ---------------------------------------------------------------------------
;; Keymaps & Editor State
;; ---------------------------------------------------------------------------

(define editor-global-keymap null)
(define editor-cx-keymap null)
(define editor-cc-keymap null)
(define editor-ch-keymap null)
(define editor-mg-keymap null)
(define editor-mode-keymaps null)
(define editor-mode-cx-keymaps null)
(define editor-mode-cc-keymaps null)

(define editor-current-mode 'text-mode)
(define editor-pending-prefix #f)
(define editor-last-command #f)
(define editor-this-command #f)
(define editor-last-repeatable-cmd #f)
(define editor-last-repeatable-arg #f)

;; Universal argument state
(define editor-arg-reading #f)
(define editor-arg-raw #f)
(define editor-arg-digits #f)
(define editor-arg-neg #f)
(define editor-arg-value #f)
(define editor-current-arg #f)

;; Keyboard macro state
(define editor-kbd-macro-recording #f)
(define editor-kbd-macro-playing #f)
(define editor-kbd-macro-current null)
(define editor-kbd-macro-last null)

;; Shift-selection, kill-ring, recenter, buffer MRU state
(define editor-shift-selecting #f)
(define editor-append-next-kill #f)
(define editor-last-was-yank #f)
(define editor-last-yank-start 0)
(define editor-last-yank-end 0)
(define editor-last-yank-index 0)
(define editor-recenter-state 'center)
(define editor-buffer-mru null)
(define editor-buffer-list-map null)

;; Extension hooks populated by search.scm, ido.scm, scheme.scm
(define editor-special-handlers null)
(define editor-buffer-ret-handlers null)
(define editor-on-save-hook #f)
(define editor-init-mode-fn #f)

;; Simple minibuffer (used for goto-line, eval, save-as, query-replace prompts, etc.)
(define editor-simple-mb-active #f)
(define editor-simple-mb-on-submit #f)
(define editor-simple-mb-category 'default)
(define editor-minibuffer-histories null)
(define editor-simple-mb-hist-idx -1)
(define editor-simple-mb-hist-saved "")

(define (minibuffer-history-get cat)
  (or (alist-get editor-minibuffer-histories cat) null))

(define (minibuffer-history-push! cat item)
  (if (and (string? item) (> (string-length item) 0))
      (let* ((old (minibuffer-history-get cat))
             (updated (cons item (ed-remove item old))))
        (set! editor-minibuffer-histories
              (alist-set editor-minibuffer-histories cat (ed-take updated 64))))
      #f))

(define (simple-minibuffer-start! prompt initial category on-submit)
  (set! editor-simple-mb-active #t)
  (set! editor-simple-mb-on-submit on-submit)
  (set! editor-simple-mb-category (or category 'default))
  (set! editor-simple-mb-hist-idx -1)
  (set! editor-simple-mb-hist-saved initial)
  (editor-minibuffer-start! prompt initial))

(define (register-special-handler! name active-fn key-fn)
  (set! editor-special-handlers
        (alist-set editor-special-handlers name (cons active-fn key-fn))))

(define (register-buffer-ret-handler! buf-name proc)
  (set! editor-buffer-ret-handlers
        (alist-set editor-buffer-ret-handlers buf-name proc)))

;; Keymap setters
(define (global-set-key! key target)
  (set! editor-global-keymap (alist-set editor-global-keymap key target)))

(define (cx-set-key! key target)
  (set! editor-cx-keymap (alist-set editor-cx-keymap key target)))

(define (cc-set-key! key target)
  (set! editor-cc-keymap (alist-set editor-cc-keymap key target)))

(define (ch-set-key! key target)
  (set! editor-ch-keymap (alist-set editor-ch-keymap key target)))

(define (mg-set-key! key target)
  (set! editor-mg-keymap (alist-set editor-mg-keymap key target)))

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

;; Buffer MRU tracking
(define (record-buffer-mru! name)
  (if (and (string? name) (> (string-length name) 0))
      (set! editor-buffer-mru (cons name (ed-remove name editor-buffer-mru)))
      #f))

(define (editor-init-mode!)
  (record-buffer-mru! (editor-buffer-name))
  (if editor-init-mode-fn
      (editor-init-mode-fn)
      (begin
        (set! editor-current-mode 'text-mode)
        (editor-mode-name! "Text"))))

;; Universal argument helpers
(define (prefix-arg-present?)
  (if editor-current-arg #t #f))

(define (current-prefix-arg)
  (if editor-current-arg editor-current-arg 1))

(define (clear-prefix-arg!)
  (set! editor-arg-reading #f)
  (set! editor-arg-raw #f)
  (set! editor-arg-digits #f)
  (set! editor-arg-neg #f)
  (set! editor-arg-value #f)
  (set! editor-current-arg #f))

(define (repeat-n n proc)
  (let ((count (if (< n 0) (- n) n)))
    (let loop ((i 0))
      (if (>= i count)
          #t
          (begin (proc) (loop (+ i 1)))))))

;; ---------------------------------------------------------------------------
;; Command invocation
;; ---------------------------------------------------------------------------

(define (call-command name)
  (let* ((cmd-name (editor->string name))
         (proc (command-proc cmd-name)))
    (if proc
        (let ((arg editor-current-arg))
          (set! editor-this-command cmd-name)
          ;; Reset yank/recenter/append states unless preserved by this command
          (if (not (string=? cmd-name "yank-pop"))
              (if (not (string=? cmd-name "yank"))
                  (set! editor-last-was-yank #f)
                  #f)
              #f)
          (if (not (string=? cmd-name "recenter-top-bottom"))
              (set! editor-recenter-state 'center)
              #f)
          (if (and (not (string=? cmd-name "repeat"))
                   (not (string=? cmd-name "universal-argument"))
                   (not (string=? cmd-name "start-kbd-macro"))
                   (not (string=? cmd-name "end-kbd-macro")))
              (begin
                (set! editor-last-repeatable-cmd cmd-name)
                (set! editor-last-repeatable-arg arg))
              #f)
          (proc)
          (set! editor-last-command cmd-name)
          (if (not (string=? cmd-name "append-next-kill"))
              (set! editor-append-next-kill #f)
              #f)
          (if (not (string=? cmd-name "universal-argument"))
              (clear-prefix-arg!)
              #f)
          #t)
        (begin
          (clear-prefix-arg!)
          (editor-message! (string-append "Unknown command: " cmd-name))
          #f))))

;; ---------------------------------------------------------------------------
;; Kill ring & clipboard helper
;; ---------------------------------------------------------------------------

(define (kill-ring-record! text)
  (if (> (string-length text) 0)
      (begin
        (if editor-append-next-kill
            (editor-kill-ring-append! text)
            (editor-kill-ring-push! text))
        (editor-set-clipboard! (editor-kill-ring-top))
        #t)
      #f))

;; Shift-selection helpers
(define (maybe-clear-shift-mark!)
  (if editor-shift-selecting
      (begin
        (editor-clear-mark!)
        (set! editor-shift-selecting #f))
      #f))

(define (ensure-shift-mark!)
  (if (not (editor-mark-active?))
      (editor-set-mark!)
      #f)
  (set! editor-shift-selecting #t))

;; ---------------------------------------------------------------------------
;; Navigation commands
;; ---------------------------------------------------------------------------

(define-command 'forward-char "Move point forward N characters."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-move-char! (current-prefix-arg))))

(define-command 'backward-char "Move point backward N characters."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-move-char! (- (current-prefix-arg)))))

(define-command 'next-line "Move point down N lines."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-move-line! (current-prefix-arg))))

(define-command 'previous-line "Move point up N lines."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-move-line! (- (current-prefix-arg)))))

(define-command 'beginning-of-line "Move point to beginning of current line."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-line-start!)))

(define-command 'end-of-line "Move point to end of current line."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-line-end!)))

(define-command 'back-to-indentation "Move point to first non-whitespace char on line."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-back-to-indentation!)))

(define-command 'forward-word "Move point forward N words."
  (lambda ()
    (maybe-clear-shift-mark!)
    (let ((n (current-prefix-arg)))
      (if (>= n 0)
          (repeat-n n editor-forward-word!)
          (repeat-n (- n) editor-backward-word!)))))

(define-command 'backward-word "Move point backward N words."
  (lambda ()
    (maybe-clear-shift-mark!)
    (let ((n (current-prefix-arg)))
      (if (>= n 0)
          (repeat-n n editor-backward-word!)
          (repeat-n (- n) editor-forward-word!)))))

(define-command 'beginning-of-buffer "Move point to beginning of buffer."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-buffer-start!)))

(define-command 'end-of-buffer "Move point to end of buffer."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-buffer-end!)))

(define-command 'scroll-down "Scroll forward one page (C-v / PGDN)."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-scroll-pages! (current-prefix-arg))))

(define-command 'scroll-up "Scroll backward one page (M-v / PGUP)."
  (lambda ()
    (maybe-clear-shift-mark!)
    (editor-scroll-pages! (- (current-prefix-arg)))))

(define-command 'scroll-up-line "Scroll viewport down by N lines (C-z)."
  (lambda ()
    (editor-scroll-lines! (current-prefix-arg))))

(define-command 'scroll-down-line "Scroll viewport up by N lines (M-z)."
  (lambda ()
    (editor-scroll-lines! (- (current-prefix-arg)))))

(define-command 'recenter-top-bottom "Recenter window on point (cycles center -> top -> bottom)."
  (lambda ()
    (if (equal? editor-last-command "recenter-top-bottom")
        (cond ((eq? editor-recenter-state 'center) (set! editor-recenter-state 'top))
              ((eq? editor-recenter-state 'top) (set! editor-recenter-state 'bottom))
              (else (set! editor-recenter-state 'center)))
        (set! editor-recenter-state 'center))
    (editor-recenter! editor-recenter-state)))

(define-command 'goto-line "Jump to 1-based line number."
  (lambda ()
    (if (prefix-arg-present?)
        (let* ((n (max 1 (current-prefix-arg)))
               (off (editor-line-col->offset (- n 1) 0)))
          (editor-set-point! off)
          (editor-message! (string-append "Line " (number->string n))))
        (simple-minibuffer-start!
         "Goto line: " "" 'goto-line
         (lambda (input)
           (let ((n (parse-int-string input)))
             (if (and n (>= n 1))
                 (begin
                   (editor-set-point! (editor-line-col->offset (- n 1) 0))
                   (editor-message! (string-append "Line " (number->string n))))
                 (editor-message! (string-append "Invalid line number: " input)))))))))

(define-command 'goto-char "Jump to 0-based byte offset in buffer."
  (lambda ()
    (if (prefix-arg-present?)
        (editor-set-point! (max 0 (current-prefix-arg)))
        (simple-minibuffer-start!
         "Goto char: " "" 'goto-char
         (lambda (input)
           (let ((n (parse-int-string input)))
             (if (and n (>= n 0))
                 (editor-set-point! n)
                 (editor-message! (string-append "Invalid offset: " input)))))))))

;; Shift-selection movement commands
(define-command 'shift-forward-char "Extend selection forward one char."
  (lambda () (ensure-shift-mark!) (editor-move-char! (current-prefix-arg))))
(define-command 'shift-backward-char "Extend selection backward one char."
  (lambda () (ensure-shift-mark!) (editor-move-char! (- (current-prefix-arg)))))
(define-command 'shift-next-line "Extend selection down one line."
  (lambda () (ensure-shift-mark!) (editor-move-line! (current-prefix-arg))))
(define-command 'shift-previous-line "Extend selection up one line."
  (lambda () (ensure-shift-mark!) (editor-move-line! (- (current-prefix-arg)))))
(define-command 'shift-beginning-of-line "Extend selection to start of line."
  (lambda () (ensure-shift-mark!) (editor-line-start!)))
(define-command 'shift-end-of-line "Extend selection to end of line."
  (lambda () (ensure-shift-mark!) (editor-line-end!)))
(define-command 'shift-scroll-down "Extend selection down one page."
  (lambda () (ensure-shift-mark!) (editor-scroll-pages! (current-prefix-arg))))
(define-command 'shift-scroll-up "Extend selection up one page."
  (lambda () (ensure-shift-mark!) (editor-scroll-pages! (- (current-prefix-arg)))))

;; ---------------------------------------------------------------------------
;; Mark, Selection & Editing commands
;; ---------------------------------------------------------------------------

(define-command 'set-mark "Set mark at point."
  (lambda ()
    (set! editor-shift-selecting #f)
    (editor-set-mark!)
    (editor-message! "Mark set")))

(define-command 'exchange-point-and-mark "Swap point and mark."
  (lambda ()
    (if (editor-exchange-point-and-mark!)
        (set! editor-shift-selecting #f)
        (editor-message! "No mark set in this buffer"))))

(define-command 'mark-whole-buffer "Select the entire buffer."
  (lambda ()
    (set! editor-shift-selecting #f)
    (editor-buffer-end!)
    (editor-set-mark!)
    (editor-buffer-start!)
    (editor-message! "Mark set")))

(define-command 'mark-word "Set mark at the end of the next word."
  (lambda ()
    (set! editor-shift-selecting #f)
    (editor-mark-word!)
    (editor-message! "Mark set")))

(define-command 'newline "Insert newline(s)."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (repeat-n (current-prefix-arg) (lambda () (editor-insert! "\n"))))))

(define-command 'indent-tab "Insert indentation spaces."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (repeat-n (current-prefix-arg) (lambda () (editor-insert! "  "))))))

(define-command 'delete-backward-char "Delete N characters before point."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (repeat-n (current-prefix-arg) editor-delete-backward!))))

(define-command 'delete-forward-char "Delete N characters after point."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (repeat-n (current-prefix-arg) editor-delete-forward!))))

(define-command 'kill-region "Kill active region to kill-ring and OSC 52 clipboard."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((bounds (editor-region-bounds)))
          (if bounds
              (let* ((start (car bounds))
                     (end (cdr bounds))
                     (text (editor-region-text)))
                (if (> end start)
                    (begin
                      (editor-delete! start (- end start))
                      (editor-clear-mark!)
                      (set! editor-shift-selecting #f)
                      (kill-ring-record! text))
                    (editor-clear-mark!)))
              (editor-message! "The mark is not set now"))))))

(define-command 'copy-region "Copy active region to kill-ring and OSC 52 clipboard."
  (lambda ()
    (let ((bounds (editor-region-bounds)))
      (if bounds
          (let ((text (editor-region-text)))
            (kill-ring-record! text)
            (editor-clear-mark!)
            (set! editor-shift-selecting #f)
            (editor-message! (string-append "Copied " (number->string (string-length text)) " bytes")))
          (editor-message! "The mark is not set now")))))

(define-command 'kill-line "Kill from point to end of line (syncs clipboard)."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((n (current-prefix-arg)))
          (let loop ((i 0) (acc ""))
            (if (>= i n)
                (kill-ring-record! acc)
                (loop (+ i 1) (string-append acc (editor-kill-line!)))))))))

(define-command 'kill-whole-line "Kill entire current line including newline."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((n (current-prefix-arg)))
          (let loop ((i 0) (acc ""))
            (if (>= i n)
                (kill-ring-record! acc)
                (loop (+ i 1) (string-append acc (editor-kill-whole-line!)))))))))

(define-command 'kill-word "Kill forward N words."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((n (current-prefix-arg)))
          (let loop ((i 0) (acc ""))
            (if (>= i n)
                (kill-ring-record! acc)
                (loop (+ i 1) (string-append acc (editor-kill-word!)))))))))

(define-command 'backward-kill-word "Kill backward N words."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((n (current-prefix-arg)))
          (let loop ((i 0) (acc ""))
            (if (>= i n)
                (kill-ring-record! acc)
                (loop (+ i 1) (string-append (editor-backward-kill-word!) acc))))))))

(define-command 'append-next-kill "Append the next kill command to the top kill-ring entry."
  (lambda ()
    (set! editor-append-next-kill #t)
    (editor-message! "If the next command is a kill, it will append")))

(define-command 'yank "Insert the top entry from the kill ring."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((text (editor-kill-ring-top)))
          (if (> (string-length text) 0)
              (let ((start (editor-point)))
                (editor-insert! text)
                (set! editor-last-yank-start start)
                (set! editor-last-yank-end (editor-point))
                (set! editor-last-yank-index 0)
                (set! editor-last-was-yank #t))
              (editor-message! "Kill ring is empty"))))))

(define-command 'yank-pop "Replace just-yanked text with the previous kill-ring entry."
  (lambda ()
    (cond
     ((editor-read-only?) (editor-message! "Buffer is read-only"))
     ((not editor-last-was-yank) (editor-message! "Previous command was not a yank"))
     ((<= (editor-kill-ring-len) 0) (editor-message! "Kill ring is empty"))
     (else
      (let* ((len (editor-kill-ring-len))
             (next-idx (ed-mod (+ editor-last-yank-index (current-prefix-arg)) len))
             (text (editor-kill-ring-ref next-idx)))
        (editor-replace-range! editor-last-yank-start editor-last-yank-end text)
        (set! editor-last-yank-end (editor-point))
        (set! editor-last-yank-index next-idx)
        (set! editor-last-was-yank #t))))))

;; Case transforms
(define-command 'upcase-word "Convert next N words to UPPERCASE."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((start (editor-point)))
          (repeat-n (current-prefix-arg) editor-forward-word!)
          (let ((end (editor-point)))
            (editor-upcase-range! start end)
            (editor-set-point! end))))))

(define-command 'downcase-word "Convert next N words to lowercase."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((start (editor-point)))
          (repeat-n (current-prefix-arg) editor-forward-word!)
          (let ((end (editor-point)))
            (editor-downcase-range! start end)
            (editor-set-point! end))))))

(define-command 'capitalize-word "Capitalize next N words."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (let ((start (editor-point)))
          (repeat-n (current-prefix-arg) editor-forward-word!)
          (let ((end (editor-point)))
            (editor-capitalize-range! start end)
            (editor-set-point! end))))))

(define-command 'upcase-region "Convert active region to UPPERCASE."
  (lambda ()
    (let ((bounds (editor-region-bounds)))
      (if bounds
          (begin
            (editor-upcase-range! (car bounds) (cdr bounds))
            (editor-clear-mark!))
          (editor-message! "The mark is not set now")))))

(define-command 'downcase-region "Convert active region to lowercase."
  (lambda ()
    (let ((bounds (editor-region-bounds)))
      (if bounds
          (begin
            (editor-downcase-range! (car bounds) (cdr bounds))
            (editor-clear-mark!))
          (editor-message! "The mark is not set now")))))

(define-command 'toggle-read-only "Toggle read-only mode for the current buffer."
  (lambda ()
    (let ((next (not (editor-read-only?))))
      (editor-set-read-only! next)
      (editor-message! (if next "Read-only mode enabled" "Read-only mode disabled")))))

(define-command 'overwrite-mode "Toggle overwrite mode for the current buffer."
  (lambda ()
    (let ((next (not (editor-overwrite-mode?))))
      (editor-set-overwrite-mode! next)
      (editor-message! (if next "Overwrite mode enabled" "Overwrite mode disabled")))))

(define-command 'undo "Undo the last editing operation."
  (lambda ()
    (if (editor-undo!)
        (editor-message! "Undo!")
        (editor-message! "No further undo information"))))

(define-command 'redo "Redo the last undone editing operation."
  (lambda ()
    (if (editor-redo!)
        (editor-message! "Redo!")
        (editor-message! "No further redo information"))))

(define-command 'what-cursor-position "Display point offset, line, column, and character."
  (lambda ()
    (let* ((pt (editor-point))
           (total (editor-buffer-len))
           (lc (editor-point-line-col))
           (line (+ (car lc) 1))
           (col (+ (cadr lc) 1))
           (ch (if (< pt total) (editor-read-at pt 1) "")))
      (editor-message!
       (string-append "Char: " (if (= (string-length ch) 0) "EOF" ch)
                      " | point=" (number->string pt) "/" (number->string total)
                      " | L" (number->string line) ":" (number->string col))))))

(define-command 'count-lines "Count lines in active region or entire buffer."
  (lambda ()
    (let ((bounds (editor-region-bounds)))
      (if bounds
          (let ((lines (editor-count-lines (car bounds) (cdr bounds)))
                (bytes (- (cdr bounds) (car bounds))))
            (editor-message!
             (string-append "Region has " (number->string lines) " lines, "
                            (number->string bytes) " bytes")))
          (let ((lines (editor-count-lines))
                (bytes (editor-buffer-len)))
            (editor-message!
             (string-append "Buffer has " (number->string lines) " lines, "
                            (number->string bytes) " bytes")))))))

(define-command 'keyboard-quit "Abort current prefix, minibuffer, macro, or active region."
  (lambda ()
    (set! editor-pending-prefix #f)
    (clear-prefix-arg!)
    (set! editor-simple-mb-active #f)
    (set! editor-shift-selecting #f)
    (if editor-kbd-macro-recording
        (begin
          (set! editor-kbd-macro-recording #f)
          (set! editor-kbd-macro-current null))
        #f)
    (if (editor-minibuffer-active?)
        (editor-minibuffer-cancel!)
        #f)
    (editor-search-clear-overlays!)
    (editor-clear-mark!)
    (editor-message! "Quit")))

;; ---------------------------------------------------------------------------
;; Universal argument, keyboard macros & repeat
;; ---------------------------------------------------------------------------

(define-command 'universal-argument "Start or multiply universal numeric argument (C-u)."
  (lambda ()
    (if (and editor-arg-reading editor-arg-raw)
        (begin
          (set! editor-arg-value (* editor-arg-value 4))
          (editor-message! (string-append "C-u " (number->string editor-arg-value))))
        (begin
          (set! editor-arg-reading #t)
          (set! editor-arg-raw #t)
          (set! editor-arg-digits #f)
          (set! editor-arg-neg #f)
          (set! editor-arg-value 4)
          (editor-message! "C-u")))))

(define-command 'start-kbd-macro "Start recording a keyboard macro (C-x ()."
  (lambda ()
    (set! editor-kbd-macro-recording #t)
    (set! editor-kbd-macro-current null)
    (editor-message! "Defining kbd macro...")))

(define-command 'end-kbd-macro "Finish recording the current keyboard macro (C-x ))."
  (lambda ()
    (if (not editor-kbd-macro-recording)
        (editor-message! "Not defining kbd macro")
        (let* ((rev editor-kbd-macro-current)
               ;; Strip terminating ")" and "C-x" pushed before end-kbd-macro ran.
               (rev1 (if (and (pair? rev) (string=? (car rev) ")")) (cdr rev) rev))
               (rev2 (if (and (pair? rev1) (string=? (car rev1) "C-x")) (cdr rev1) rev1)))
          (set! editor-kbd-macro-last (reverse rev2))
          (set! editor-kbd-macro-recording #f)
          (set! editor-kbd-macro-current null)
          (editor-message! "Keyboard macro defined")))))

(define-command 'call-last-kbd-macro "Replay the last recorded keyboard macro (C-x e)."
  (lambda ()
    (if (null? editor-kbd-macro-last)
        (editor-message! "No kbd macro has been defined")
        (let ((times (max 1 (current-prefix-arg)))
              (keys editor-kbd-macro-last))
          (clear-prefix-arg!)
          (set! editor-kbd-macro-playing #t)
          (let outer ((i 0))
            (if (< i times)
                (begin
                  (let inner ((ks keys))
                    (if (pair? ks)
                        (begin
                          (editor-dispatch-key (car ks))
                          (inner (cdr ks)))
                        #t))
                  (outer (+ i 1)))
                #t))
          (set! editor-kbd-macro-playing #f)))))

(define-command 'repeat "Repeat the last executed command (C-x z)."
  (lambda ()
    (if editor-last-repeatable-cmd
        (let ((cmd editor-last-repeatable-cmd)
              (saved-arg (if (prefix-arg-present?)
                             (current-prefix-arg)
                             editor-last-repeatable-arg)))
          (set! editor-current-arg saved-arg)
          (call-command cmd))
        (editor-message! "No command to repeat"))))

;; ---------------------------------------------------------------------------
;; Multi-window & Buffer management commands
;; ---------------------------------------------------------------------------

(define-command 'split-window-below "Split active window vertically into top/bottom panes (C-x 2)."
  (lambda () (editor-split-below!)))

(define-command 'split-window-right "Split active window horizontally into left/right panes (C-x 3)."
  (lambda () (editor-split-right!)))

(define-command 'other-window "Switch focus to the next window (C-x o)."
  (lambda ()
    (editor-other-window! (current-prefix-arg))
    (editor-init-mode!)))

(define-command 'delete-window "Delete the currently active window (C-x 0)."
  (lambda ()
    (if (editor-delete-window!)
        (editor-init-mode!)
        (editor-message! "Attempt to delete sole ordinary window"))))

(define-command 'delete-other-windows "Make the active window fill the entire frame (C-x 1)."
  (lambda () (editor-delete-other-windows!)))

(define-command 'window-swap-states "Swap active window with the next window (C-x /)."
  (lambda ()
    (if (editor-swap-windows!)
        (editor-init-mode!)
        (editor-message! "Only one window"))))

(define-command 'next-buffer "Switch to the next buffer in buffer list."
  (lambda ()
    (let ((name (editor-next-buffer!)))
      (editor-init-mode!)
      (editor-message! (string-append "Switched to " name)))))

(define-command 'previous-buffer "Switch to the previous buffer in buffer list."
  (lambda ()
    (let ((name (editor-prev-buffer!)))
      (editor-init-mode!)
      (editor-message! (string-append "Switched to " name)))))

(define-command 'list-buffers "Display open buffers in *Buffer List* (C-x C-b)."
  (lambda ()
    (let ((infos (editor-buffer-info)))
      (set! editor-buffer-list-map null)
      (let* ((header " MR  Buffer                    Size  Path\n --  ------                    ----  ----\n")
             (body
              (let loop ((rest infos) (line-no 2) (acc header))
                (if (null? rest)
                    acc
                    (let* ((info (car rest))
                           (bname (car info))
                           (dirty? (cadr info))
                           (ro? (caddr info))
                           (blen (cadddr info))
                           (bpath (car (cddddr info)))
                           (flags (string-append (if dirty? "*" " ") (if ro? "%" " ")))
                           (row (string-append " " flags "  " bname "  (" (number->string blen) "B)  " bpath "\n")))
                      (set! editor-buffer-list-map
                            (alist-set editor-buffer-list-map line-no bname))
                      (loop (cdr rest) (+ line-no 1) (string-append acc row)))))))
        (if (member "*Buffer List*" (editor-list-buffers))
            (editor-kill-buffer! "*Buffer List*")
            #f)
        (editor-new-buffer! "*Buffer List*" body)
        (editor-set-read-only! #t)
        (editor-set-point! (editor-line-col->offset 2 0))
        (editor-init-mode!)
        (editor-message! "Press RET on a buffer line to switch")))))

(register-buffer-ret-handler!
 "*Buffer List*"
 (lambda ()
   (let* ((line (car (editor-point-line-col)))
          (target (alist-get editor-buffer-list-map line)))
     (if (and target (editor-switch-buffer! target))
         (begin
           (editor-init-mode!)
           (editor-message! (string-append "Switched to " target)))
         (editor-message! "No buffer on this line")))))

(define-command 'save-buffer "Save the current buffer to disk (C-x C-s)."
  (lambda ()
    (let ((path (editor-buffer-path)))
      (if (string=? path "")
          (simple-minibuffer-start!
           "Save file as: " "" 'file
           (lambda (input)
             (if (string=? input "")
                 (editor-message! "Cancelled")
                 (begin
                   (editor-save-buffer! input)
                   (editor-init-mode!)
                   (if editor-on-save-hook
                       (editor-on-save-hook input)
                       (editor-message! (string-append "Saved " input)))))))
          (begin
            (editor-save-buffer!)
            (if editor-on-save-hook
                (editor-on-save-hook path)
                (editor-message! (string-append "Saved " path))))))))

(define-command 'quit-editor "Quit the editor session (C-x C-c)."
  (lambda () (editor-quit!)))

;; Display toggles
(define-command 'toggle-mode-line "Toggle per-window mode line visibility (C-c m)."
  (lambda ()
    (let ((next (not (editor-show-modeline?))))
      (editor-set-show-modeline! next)
      (editor-message! (if next "Mode line shown" "Mode line hidden")))))

(define-command 'linum-mode "Toggle line numbers in the gutter (C-c l)."
  (lambda ()
    (let ((next (not (editor-show-linum?))))
      (editor-set-show-linum! next)
      (editor-message! (if next "Line numbers enabled" "Line numbers disabled")))))

(define-command 'toggle-truncate-lines "Toggle line truncation vs soft wrap (C-c t)."
  (lambda ()
    (let ((next (not (editor-truncate-lines?))))
      (editor-set-truncate-lines! next)
      (editor-message! (if next "Truncate lines enabled" "Soft wrap enabled")))))

(define-command 'word-wrap "Toggle word-boundary wrapping (C-c w)."
  (lambda ()
    (let ((next (not (editor-word-wrap?))))
      (editor-set-word-wrap! next)
      (if next (editor-set-truncate-lines! #f) #f)
      (editor-message! (if next "Word wrap enabled" "Word wrap disabled")))))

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
(global-set-key! "M-f" 'forward-word)
(global-set-key! "C-RIGHT" 'forward-word)
(global-set-key! "M-RIGHT" 'forward-word)
(global-set-key! "M-b" 'backward-word)
(global-set-key! "C-LEFT" 'backward-word)
(global-set-key! "M-LEFT" 'backward-word)
(global-set-key! "M-<" 'beginning-of-buffer)
(global-set-key! "C-HOME" 'beginning-of-buffer)
(global-set-key! "M->" 'end-of-buffer)
(global-set-key! "C-END" 'end-of-buffer)
(global-set-key! "PGDN" 'scroll-down)
(global-set-key! "C-v" 'scroll-down)
(global-set-key! "PGUP" 'scroll-up)
(global-set-key! "M-v" 'scroll-up)
(global-set-key! "C-z" 'scroll-up-line)
(global-set-key! "M-z" 'scroll-down-line)
(global-set-key! "C-l" 'recenter-top-bottom)
(global-set-key! "M-m" 'back-to-indentation)

;; Shift-arrow selection
(global-set-key! "S-RIGHT" 'shift-forward-char)
(global-set-key! "S-LEFT" 'shift-backward-char)
(global-set-key! "S-DOWN" 'shift-next-line)
(global-set-key! "S-UP" 'shift-previous-line)
(global-set-key! "S-HOME" 'shift-beginning-of-line)
(global-set-key! "S-END" 'shift-end-of-line)
(global-set-key! "S-PGDN" 'shift-scroll-down)
(global-set-key! "S-PGUP" 'shift-scroll-up)

;; Editing & Kill Ring
(global-set-key! "RET" 'newline)
(global-set-key! "C-j" 'newline)
(global-set-key! "TAB" 'indent-tab)
(global-set-key! "DEL" 'delete-backward-char)
(global-set-key! "BACKSPACE" 'delete-backward-char)
(global-set-key! "C-d" 'delete-forward-char)
(global-set-key! "DELETE" 'delete-forward-char)
(global-set-key! "C-w" 'kill-region)
(global-set-key! "M-w" 'copy-region)
(global-set-key! "C-k" 'kill-line)
(global-set-key! "M-k" 'kill-whole-line)
(global-set-key! "M-d" 'kill-word)
(global-set-key! "M-DEL" 'backward-kill-word)
(global-set-key! "C-y" 'yank)
(global-set-key! "M-y" 'yank-pop)
(global-set-key! "C-M-w" 'append-next-kill)
(global-set-key! "M-C-w" 'append-next-kill)
(global-set-key! "M-u" 'upcase-word)
(global-set-key! "M-l" 'downcase-word)
(global-set-key! "M-c" 'capitalize-word)
(global-set-key! "C-SPC" 'set-mark)
(global-set-key! "C-@" 'set-mark)
(global-set-key! "M-e" 'mark-word)
(global-set-key! "M-@" 'mark-word)
(global-set-key! "INSERT" 'overwrite-mode)
(global-set-key! "C-/" 'undo)
(global-set-key! "C-_" 'undo)
(global-set-key! "C-g" 'keyboard-quit)
(global-set-key! "C-u" 'universal-argument)

;; Prefix maps
(global-set-key! "C-x" 'prefix-cx)
(global-set-key! "C-c" 'prefix-cc)
(global-set-key! "C-h" 'prefix-ch)
(global-set-key! "M-g" 'prefix-mg)

;; C-x bindings
(cx-set-key! "C-s" 'save-buffer)
(cx-set-key! "C-c" 'quit-editor)
(cx-set-key! "C-x" 'exchange-point-and-mark)
(cx-set-key! "h" 'mark-whole-buffer)
(cx-set-key! "C-u" 'upcase-region)
(cx-set-key! "C-l" 'downcase-region)
(cx-set-key! "C-q" 'toggle-read-only)
(cx-set-key! "u" 'undo)
(cx-set-key! "C-/" 'redo)
(cx-set-key! "r" 'redo)
(cx-set-key! "=" 'what-cursor-position)
(cx-set-key! "l" 'count-lines)
(cx-set-key! "(" 'start-kbd-macro)
(cx-set-key! ")" 'end-kbd-macro)
(cx-set-key! "e" 'call-last-kbd-macro)
(cx-set-key! "z" 'repeat)
(cx-set-key! "2" 'split-window-below)
(cx-set-key! "3" 'split-window-right)
(cx-set-key! "o" 'other-window)
(cx-set-key! "0" 'delete-window)
(cx-set-key! "1" 'delete-other-windows)
(cx-set-key! "/" 'window-swap-states)
(cx-set-key! "C-RIGHT" 'next-buffer)
(cx-set-key! "C-right" 'next-buffer)
(cx-set-key! "C-LEFT" 'previous-buffer)
(cx-set-key! "C-left" 'previous-buffer)
(cx-set-key! "C-b" 'list-buffers)

;; C-c bindings
(cc-set-key! "m" 'toggle-mode-line)
(cc-set-key! "l" 'linum-mode)
(cc-set-key! "t" 'toggle-truncate-lines)
(cc-set-key! "w" 'word-wrap)
(cc-set-key! "o" 'overwrite-mode)

;; M-g bindings
(mg-set-key! "g" 'goto-line)
(mg-set-key! "M-g" 'goto-line)
(mg-set-key! "c" 'goto-char)

;; ---------------------------------------------------------------------------
;; Key lookup & Dispatch Loop
;; ---------------------------------------------------------------------------

(define (printable-key? key)
  (and (= (string-length key) 1)
       (let ((cp (char->integer (string-ref key 0))))
         (and (>= cp 32) (not (= cp 127))))))

(define (digit-key-value key)
  (cond
   ((and (= (string-length key) 1)
         (let ((cp (char->integer (string-ref key 0))))
           (and (>= cp 48) (<= cp 57))))
    (- (char->integer (string-ref key 0)) 48))
   ((and (= (string-length key) 3)
         (string-starts-with? key "M-")
         (let ((cp (char->integer (string-ref key 2))))
           (and (>= cp 48) (<= cp 57))))
    (- (char->integer (string-ref key 2)) 48))
   (else #f)))

(define (meta-digit-key? key)
  (and (= (string-length key) 3)
       (string-starts-with? key "M-")
       (let ((cp (char->integer (string-ref key 2))))
         (and (>= cp 48) (<= cp 57)))))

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
   ((eq? prefix 'prefix-ch)
    (alist-get editor-ch-keymap key))
   ((eq? prefix 'prefix-mg)
    (alist-get editor-mg-keymap key))
   (else #f)))

(define (prefix-display-name prefix)
  (cond ((eq? prefix 'prefix-cx) "C-x ")
        ((eq? prefix 'prefix-cc) "C-c ")
        ((eq? prefix 'prefix-ch) "C-h ")
        ((eq? prefix 'prefix-mg) "M-g ")
        (else "")))

(define (lookup-top-binding key)
  (or (let ((mkm (alist-get editor-mode-keymaps editor-current-mode)))
        (and mkm (alist-get mkm key)))
      (alist-get editor-global-keymap key)))

(define (dispatch-simple-minibuffer-key key)
  (cond
   ((or (string=? key "C-g") (string=? key "ESC"))
    (set! editor-simple-mb-active #f)
    (set! editor-simple-mb-on-submit #f)
    (editor-minibuffer-cancel!)
    (editor-message! "Quit")
    #t)
   ((string=? key "RET")
    (let ((cb editor-simple-mb-on-submit)
          (cat editor-simple-mb-category)
          (input (editor-minibuffer-text)))
      (set! editor-simple-mb-active #f)
      (set! editor-simple-mb-on-submit #f)
      (editor-minibuffer-cancel!)
      (minibuffer-history-push! cat input)
      (if cb (cb input) #f)
      #t))
   ((or (string=? key "M-p") (string=? key "UP"))
    (let* ((hist (minibuffer-history-get editor-simple-mb-category))
           (n (length hist)))
      (if (> n 0)
          (begin
            (if (< editor-simple-mb-hist-idx 0)
                (set! editor-simple-mb-hist-saved (editor-minibuffer-text))
                #f)
            (let ((next (min (- n 1) (+ editor-simple-mb-hist-idx 1))))
              (set! editor-simple-mb-hist-idx next)
              (editor-minibuffer-set-text! (ed-list-ref hist next))))
          #f))
    #t)
   ((or (string=? key "M-n") (string=? key "DOWN"))
    (let ((hist (minibuffer-history-get editor-simple-mb-category)))
      (cond ((> editor-simple-mb-hist-idx 0)
             (set! editor-simple-mb-hist-idx (- editor-simple-mb-hist-idx 1))
             (editor-minibuffer-set-text! (ed-list-ref hist editor-simple-mb-hist-idx)))
            ((= editor-simple-mb-hist-idx 0)
             (set! editor-simple-mb-hist-idx -1)
             (editor-minibuffer-set-text! editor-simple-mb-hist-saved))
            (else #f)))
    #t)
   ((or (string=? key "DEL") (string=? key "BACKSPACE"))
    (let* ((text (editor-minibuffer-text))
           (n (string-length text)))
      (if (> n 0)
          (editor-minibuffer-set-text! (substring text 0 (- n 1)))
          #f))
    #t)
   ((string=? key "C-k")
    (editor-minibuffer-set-text! "")
    #t)
   ((printable-key? key)
    (editor-minibuffer-set-text! (string-append (editor-minibuffer-text) key))
    #t)
   (else #t)))

(define (try-special-handlers key)
  (let loop ((rest editor-special-handlers))
    (if (null? rest)
        #f
        (let* ((pair (cdar rest))
               (active? (car pair))
               (handler (cdr pair)))
          (if (active?)
              (begin (handler key) #t)
              (loop (cdr rest)))))))

(define (dispatch-normal-key key)
  (cond
   ;; Pending prefix key (C-x / C-c / C-h / M-g)
   (editor-pending-prefix
    (let ((prefix editor-pending-prefix))
      (set! editor-pending-prefix #f)
      (if (string=? key "C-g")
          (begin
            (clear-prefix-arg!)
            (editor-message! "Quit")
            #t)
          (let ((target (lookup-prefixed-binding prefix key)))
            (if target
                (begin
                  (editor-message! "")
                  (call-command target)
                  #t)
                (begin
                  (clear-prefix-arg!)
                  (editor-message! (string-append (prefix-display-name prefix) key " is undefined"))
                  #t))))))
   ;; Meta digit / M-- starts numeric prefix arg directly
   ((meta-digit-key? key)
    (let ((d (digit-key-value key)))
      (set! editor-arg-reading #t)
      (set! editor-arg-raw #f)
      (set! editor-arg-digits #t)
      (set! editor-arg-neg #f)
      (set! editor-arg-value d)
      (editor-message! (string-append "C-u " (number->string d)))
      #t))
   ((string=? key "M--")
    (set! editor-arg-reading #t)
    (set! editor-arg-raw #f)
    (set! editor-arg-digits #f)
    (set! editor-arg-neg #t)
    (set! editor-arg-value -1)
    (editor-message! "C-u -")
    #t)
   ;; Special read-only buffer RET handlers (*Occur*, *Buffer List*)
   ((and (string=? key "RET")
         (alist-get editor-buffer-ret-handlers (editor-buffer-name)))
    (let ((fn (alist-get editor-buffer-ret-handlers (editor-buffer-name))))
      (clear-prefix-arg!)
      (fn)
      #t))
   ;; Pager quick keys (q / C-q exit read-only pager cleanly)
   ((and (editor-pager-mode?)
         (editor-read-only?)
         (or (string=? key "q") (string=? key "C-q")))
    (editor-quit!)
    #t)
   ;; Normal top-level key lookup
   (else
    (let ((target (lookup-top-binding key)))
      (cond
       ((or (eq? target 'prefix-cx)
            (eq? target 'prefix-cc)
            (eq? target 'prefix-ch)
            (eq? target 'prefix-mg))
        (set! editor-pending-prefix target)
        (editor-message! (string-append (string-trim (prefix-display-name target)) "-"))
        #t)
       (target
        (editor-message! "")
        (call-command target)
        #t)
       ((printable-key? key)
        (editor-message! "")
        (if (editor-read-only?)
            (begin
              (clear-prefix-arg!)
              (editor-message! "Buffer is read-only"))
            (let ((n (max 1 (current-prefix-arg))))
              (set! editor-last-was-yank #f)
              (set! editor-shift-selecting #f)
              (repeat-n n (lambda () (editor-insert-char! key)))
              (clear-prefix-arg!)))
        #t)
       (else
        (clear-prefix-arg!)
        #f))))))

(define (editor-dispatch-key key)
  ;; Record keystrokes when defining a keyboard macro.
  (if (and editor-kbd-macro-recording (not editor-kbd-macro-playing))
      (set! editor-kbd-macro-current (cons key editor-kbd-macro-current))
      #f)
  (cond
   ;; 1. Special modal handlers (describe-key, isearch, query-replace, ido).
   ((try-special-handlers key) #t)
   ;; 2. Simple minibuffer.
   ((and editor-simple-mb-active (editor-minibuffer-active?))
    (dispatch-simple-minibuffer-key key))
   ;; 3. Universal argument accumulation.
   (editor-arg-reading
    (cond
     ((string=? key "C-g")
      (clear-prefix-arg!)
      (editor-message! "Quit")
      #t)
     ((string=? key "C-u")
      (call-command 'universal-argument)
      #t)
     ((digit-key-value key)
      (let ((d (digit-key-value key)))
        (if editor-arg-digits
            (set! editor-arg-value
                  (if editor-arg-neg
                      (- (* editor-arg-value 10) d)
                      (+ (* editor-arg-value 10) d)))
            (begin
              (set! editor-arg-digits #t)
              (set! editor-arg-raw #f)
              (set! editor-arg-value (if editor-arg-neg (- d) d))))
        (editor-message! (string-append "C-u " (number->string editor-arg-value)))
        #t))
     ((and (or (string=? key "-") (string=? key "M--")) (not editor-arg-digits))
      (set! editor-arg-neg (not editor-arg-neg))
      (set! editor-arg-raw #f)
      (set! editor-arg-value (if editor-arg-neg -1 1))
      (editor-message! (if editor-arg-neg "C-u -" "C-u"))
      #t)
     (else
      (set! editor-current-arg editor-arg-value)
      (set! editor-arg-reading #f)
      (dispatch-normal-key key))))
   ;; 4. Standard key dispatch.
   (else (dispatch-normal-key key))))
