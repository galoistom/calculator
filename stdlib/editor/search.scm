;; stdlib/editor/search.scm — Incremental Search (C-s / C-r) with Flash jump (M-j),
;; Query Replace (M-%), Replace String, Non-incremental Search, Count Matches,
;; Occur (*Occur* split + RET jump), and Flush/Keep Lines.

;; ---------------------------------------------------------------------------
;; Incremental Search (Isearch) + Flash Jump
;; ---------------------------------------------------------------------------

(define isearch-active #f)
(define isearch-forward? #t)
(define isearch-query "")
(define isearch-origin-point 0)
(define isearch-match-start #f)
(define isearch-match-end #f)
(define isearch-case-fold? #t)
(define isearch-regexp? #f)
(define isearch-whole-word? #f)
(define isearch-flash? #f)
(define isearch-flash-labels null)
(define isearch-wrapped? #f)
(define isearch-failed? #f)
(define isearch-stack null)
(define isearch-history null)
(define isearch-hist-idx -1)

(define (isearch-push-state!)
  (set! isearch-stack
        (cons (list isearch-query
                    (editor-point)
                    isearch-match-start
                    isearch-match-end
                    isearch-forward?
                    isearch-wrapped?
                    isearch-failed?)
              isearch-stack)))

(define (isearch-save-history! q)
  (if (> (string-length q) 0)
      (set! isearch-history (cons q (ed-take (ed-remove q isearch-history) 63)))
      #f))

(define (isearch-prompt-string)
  (string-append
   (if isearch-failed? "Failing " "")
   (if isearch-wrapped? "Wrapped " "")
   (if isearch-forward? "I-search" "I-search backward")
   (if isearch-regexp? " [Regex]" "")
   (if (not isearch-case-fold?) " [Case]" "")
   (if isearch-whole-word? " [Word]" "")
   (if isearch-flash? " [Flash]" "")
   ": "))

(define (isearch-refresh-ui!)
  (editor-minibuffer-set-prompt! (isearch-prompt-string))
  (editor-minibuffer-set-text! isearch-query)
  (if (> (string-length isearch-query) 0)
      (set! isearch-flash-labels
            (editor-search-highlight!
             isearch-query
             (if isearch-match-start isearch-match-start -1)
             (if isearch-match-end isearch-match-end -1)
             isearch-case-fold?
             isearch-regexp?
             isearch-whole-word?
             isearch-flash?))
      (begin
        (editor-search-clear-overlays!)
        (set! isearch-flash-labels null))))

(define (isearch-run-from! from-off wrap?)
  (cond
   ((= (string-length isearch-query) 0)
    (set! isearch-match-start #f)
    (set! isearch-match-end #f)
    (set! isearch-wrapped? #f)
    (set! isearch-failed? #f)
    (editor-set-point! isearch-origin-point)
    (isearch-refresh-ui!))
   ;; In Flash mode, restrict strictly to the visible viewport and never scroll/move point.
   (isearch-flash?
    (set! isearch-match-start #f)
    (set! isearch-match-end #f)
    (set! isearch-wrapped? #f)
    (isearch-refresh-ui!)
    (set! isearch-failed? (null? isearch-flash-labels))
    (editor-minibuffer-set-prompt! (isearch-prompt-string)))
   (else
    (let ((res (if isearch-forward?
                   (editor-search-forward
                    isearch-query from-off isearch-case-fold? isearch-regexp? isearch-whole-word? wrap?)
                   (editor-search-backward
                    isearch-query from-off isearch-case-fold? isearch-regexp? isearch-whole-word? wrap?))))
      (if res
          (let ((s (car res))
                (e (cadr res))
                (wrapped (car (cddddr res))))
            (set! isearch-match-start s)
            (set! isearch-match-end e)
            (set! isearch-wrapped? wrapped)
            (set! isearch-failed? #f)
            ;; Position point at match start (backward) or match end (forward) like Emacs
            (editor-set-point! (if isearch-forward? e s))
            (isearch-refresh-ui!))
          (begin
            (set! isearch-failed? #t)
            (isearch-refresh-ui!)))))))

(define (isearch-start-with-flash! forward? flash?)
  (set! isearch-active #t)
  (set! isearch-forward? forward?)
  (set! isearch-query "")
  (set! isearch-origin-point (editor-point))
  (set! isearch-match-start #f)
  (set! isearch-match-end #f)
  (set! isearch-wrapped? #f)
  (set! isearch-failed? #f)
  (set! isearch-flash? flash?)
  (set! isearch-flash-labels null)
  (set! isearch-stack null)
  (set! isearch-hist-idx -1)
  (editor-minibuffer-start! (isearch-prompt-string) "")
  (editor-search-clear-overlays!))

(define (isearch-start! forward?)
  (isearch-start-with-flash! forward? #f))

(define (isearch-finish! keep-point? msg)
  (if (> (string-length isearch-query) 0)
      (isearch-save-history! isearch-query)
      #f)
  (set! isearch-active #f)
  (set! isearch-flash-labels null)
  (editor-minibuffer-cancel!)
  (editor-search-clear-overlays!)
  (if (not keep-point?)
      (editor-set-point! isearch-origin-point)
      #f)
  (editor-message! msg))

(define (isearch-yank-word!)
  (let* ((start (if isearch-match-end isearch-match-end (editor-point)))
         (saved (editor-point)))
    (editor-set-point! start)
    (let* ((end (editor-forward-word!))
           (word (if (> end start) (editor-read-at start (- end start)) "")))
      (editor-set-point! saved)
      (if (> (string-length word) 0)
          (begin
            (isearch-push-state!)
            (set! isearch-query (string-append isearch-query word))
            (isearch-run-from! (if isearch-match-start isearch-match-start isearch-origin-point) #t))
          #f))))

(define (isearch-handle-key key)
  (cond
   ;; Abort & restore origin point
   ((or (string=? key "C-g") (string=? key "ESC"))
    (isearch-finish! #f "Quit"))
   ;; Accept current match position
   ((string=? key "RET")
    (isearch-finish! #t ""))
   ;; Repeat / switch direction forward
   ((string=? key "C-s")
    (isearch-push-state!)
    (set! isearch-forward? #t)
    (if (and (= (string-length isearch-query) 0) (pair? isearch-history))
        (begin
          (set! isearch-query (car isearch-history))
          (isearch-run-from! (editor-point) #t))
        (let ((from (cond (isearch-match-start (+ isearch-match-start 1))
                          (else (editor-point)))))
          (isearch-run-from! from #t))))
   ;; Repeat / switch direction backward
   ((string=? key "C-r")
    (isearch-push-state!)
    (set! isearch-forward? #f)
    (if (and (= (string-length isearch-query) 0) (pair? isearch-history))
        (begin
          (set! isearch-query (car isearch-history))
          (isearch-run-from! (editor-point) #t))
        (let ((from (cond (isearch-match-start isearch-match-start)
                          (else (editor-point)))))
          (isearch-run-from! from #t))))
   ;; Pop search state
   ((or (string=? key "DEL") (string=? key "BACKSPACE"))
    (if (pair? isearch-stack)
        (let ((st (car isearch-stack)))
          (set! isearch-stack (cdr isearch-stack))
          (set! isearch-query (car st))
          (editor-set-point! (cadr st))
          (set! isearch-match-start (caddr st))
          (set! isearch-match-end (cadddr st))
          (let ((rest (cddddr st)))
            (set! isearch-forward? (car rest))
            (set! isearch-wrapped? (cadr rest))
            (set! isearch-failed? (caddr rest)))
          (isearch-refresh-ui!))
        (let ((n (string-length isearch-query)))
          (if (> n 0)
              (begin
                (set! isearch-query (substring isearch-query 0 (- n 1)))
                (isearch-run-from! isearch-origin-point #t))
              #f))))
   ;; Toggle case-fold (M-c)
   ((string=? key "M-c")
    (set! isearch-case-fold? (not isearch-case-fold?))
    (isearch-run-from! (if isearch-match-start isearch-match-start isearch-origin-point) #t))
   ;; Toggle regexp (M-r / M-t)
   ((or (string=? key "M-r") (string=? key "M-t"))
    (set! isearch-regexp? (not isearch-regexp?))
    (isearch-run-from! (if isearch-match-start isearch-match-start isearch-origin-point) #t))
   ;; Toggle whole-word (M-w)
   ((string=? key "M-w")
    (set! isearch-whole-word? (not isearch-whole-word?))
    (isearch-run-from! (if isearch-match-start isearch-match-start isearch-origin-point) #t))
   ;; Toggle Flash jump labels (M-j / C-o)
   ((or (string=? key "M-j") (string=? key "C-o"))
    (set! isearch-flash? (not isearch-flash?))
    (isearch-refresh-ui!))
   ;; Recenter viewport during isearch (C-l)
   ((string=? key "C-l")
    (editor-recenter! 'center)
    (isearch-refresh-ui!))
   ;; Yank word at point into query (C-w)
   ((string=? key "C-w")
    (isearch-yank-word!))
   ;; Search history navigation (M-p / M-n)
   ((string=? key "M-p")
    (if (pair? isearch-history)
        (let ((next (min (- (length isearch-history) 1) (+ isearch-hist-idx 1))))
          (set! isearch-hist-idx next)
          (set! isearch-query (ed-list-ref isearch-history next))
          (isearch-run-from! isearch-origin-point #t))
        #f))
   ((string=? key "M-n")
    (cond ((> isearch-hist-idx 0)
           (set! isearch-hist-idx (- isearch-hist-idx 1))
           (set! isearch-query (ed-list-ref isearch-history isearch-hist-idx))
           (isearch-run-from! isearch-origin-point #t))
          ((= isearch-hist-idx 0)
           (set! isearch-hist-idx -1)
           (set! isearch-query "")
           (isearch-run-from! isearch-origin-point #t))
          (else #f)))
   ;; Printable char: check Flash jump label FIRST, else append to query!
   ((printable-key? key)
    (let ((flash-hit (and isearch-flash? (assoc key isearch-flash-labels))))
      (if flash-hit
          (begin
            (editor-set-point! (cdr flash-hit))
            (isearch-finish! #t "Flash jump!"))
          (begin
            (isearch-push-state!)
            (set! isearch-query (string-append isearch-query key))
            (let ((from (if isearch-forward?
                            (if isearch-match-start isearch-match-start isearch-origin-point)
                            (if isearch-match-end
                                (min (editor-buffer-len) (+ isearch-match-end (string-length key)))
                                isearch-origin-point))))
              (isearch-run-from! from #t))))))
   ;; Non-isearch command key exits isearch at current match and re-dispatches
   (else
    (isearch-finish! #t "")
    (editor-dispatch-key key))))

(register-special-handler! 'isearch (lambda () isearch-active) isearch-handle-key)

(define-command 'isearch-forward "Incremental search forward (C-s). M-j / C-o toggles Flash jump labels."
  (lambda () (isearch-start! #t)))

(define-command 'isearch-backward "Incremental search backward (C-r). M-j / C-o toggles Flash jump labels."
  (lambda () (isearch-start! #f)))

(define-command 'isearch-jchar "Start incremental search with Flash jump labels enabled (C-o)."
  (lambda () (isearch-start-with-flash! #t #t)))

(define-command 'flash-jump "Alias for isearch-jchar (C-o)."
  (lambda () (isearch-start-with-flash! #t #t)))

;; ---------------------------------------------------------------------------
;; Query Replace (M-%) & Replace String
;; ---------------------------------------------------------------------------

(define qr-active #f)
(define qr-from "")
(define qr-to "")
(define qr-match-start #f)
(define qr-match-end #f)
(define qr-count 0)
(define qr-regexp? #f)
(define qr-case-fold? #t)

(define (qr-finish!)
  (set! qr-active #f)
  (editor-search-clear-overlays!)
  (editor-message! (string-append "Replaced " (number->string qr-count) " occurrences")))

(define (qr-find-next! from-off)
  (let ((res (editor-search-forward qr-from from-off qr-case-fold? qr-regexp? #f #f)))
    (if res
        (let ((s (car res))
              (e (cadr res)))
          (set! qr-match-start s)
          (set! qr-match-end e)
          (editor-set-point! s)
          (editor-search-highlight! qr-from s e qr-case-fold? qr-regexp? #f #f)
          (editor-message!
           (string-append "Query replacing " qr-from " with " qr-to ": (y/n/!/q)")))
        (qr-finish!))))

(define (qr-handle-key key)
  (cond
   ((or (string=? key "y") (string=? key " ") (string=? key "SPC"))
    (let ((new-pt (editor-replace-range! qr-match-start qr-match-end qr-to)))
      (set! qr-count (+ qr-count 1))
      (qr-find-next! new-pt)))
   ((or (string=? key "n") (string=? key "DEL") (string=? key "BACKSPACE"))
    (qr-find-next! (max (+ qr-match-start 1) qr-match-end)))
   ((string=? key "!")
    (let ((n (editor-replace-all! qr-from qr-to qr-match-start qr-case-fold? qr-regexp? #f)))
      (set! qr-count (+ qr-count n))
      (qr-finish!)))
   ((or (string=? key "q") (string=? key "RET") (string=? key "C-g") (string=? key "ESC"))
    (qr-finish!))
   (else
    (editor-message!
     (string-append "Query replacing " qr-from " with " qr-to ": press y, n, !, or q")))))

(register-special-handler! 'query-replace (lambda () qr-active) qr-handle-key)

(define-command 'query-replace "Interactive query replace from point forward (M-%)."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (simple-minibuffer-start!
         "Query replace: " "" 'search
         (lambda (from)
           (if (= (string-length from) 0)
               (editor-message! "Cancelled")
               (simple-minibuffer-start!
                (string-append "Query replace " from " with: ") "" 'replace
                (lambda (to)
                  (set! qr-from from)
                  (set! qr-to to)
                  (set! qr-count 0)
                  (set! qr-regexp? #f)
                  (set! qr-case-fold? #t)
                  (set! qr-active #t)
                  (qr-find-next! (editor-point))))))))))

(define-command 'replace-string "Replace all occurrences of a string from point forward."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (simple-minibuffer-start!
         "Replace string: " "" 'search
         (lambda (from)
           (if (= (string-length from) 0)
               (editor-message! "Cancelled")
               (simple-minibuffer-start!
                (string-append "Replace " from " with: ") "" 'replace
                (lambda (to)
                  (let ((n (editor-replace-all! from to (editor-point) #t #f #f)))
                    (editor-message! (string-append "Replaced " (number->string n) " occurrences")))))))))))

;; ---------------------------------------------------------------------------
;; Non-incremental Search, Count Matches, Occur & Flush/Keep Lines
;; ---------------------------------------------------------------------------

(define-command 'search-forward "Non-incremental forward search (M-S)."
  (lambda ()
    (simple-minibuffer-start!
     "Search forward: " "" 'search
     (lambda (q)
       (if (> (string-length q) 0)
           (let ((res (editor-search-forward q (editor-point) #t #f #f #t)))
             (if res
                 (begin
                   (editor-set-point! (cadr res))
                   (editor-message! (string-append "Found \"" q "\"")))
                 (editor-message! (string-append "Not found: " q))))
           #f)))))

(define-command 'search-backward "Non-incremental backward search (M-R)."
  (lambda ()
    (simple-minibuffer-start!
     "Search backward: " "" 'search
     (lambda (q)
       (if (> (string-length q) 0)
           (let ((res (editor-search-backward q (editor-point) #t #f #f #t)))
             (if res
                 (begin
                   (editor-set-point! (car res))
                   (editor-message! (string-append "Found \"" q "\"")))
                 (editor-message! (string-append "Not found: " q))))
           #f)))))

(define-command 'count-matches "Count matches of a query in the current buffer (M-C)."
  (lambda ()
    (simple-minibuffer-start!
     "Count matches for: " "" 'search
     (lambda (q)
       (if (> (string-length q) 0)
           (let ((n (editor-count-matches q #t #f #f)))
             (editor-message! (string-append (number->string n) " matches for \"" q "\"")))
           #f)))))

(define occur-source-buffer #f)
(define occur-line-map null)

(define (run-occur-query! q)
  (let* ((src-name (editor-buffer-name))
         (entries (editor-occur-lines q #t #t #f))
         (n (length entries)))
    (if (= n 0)
        (editor-message! (string-append "0 matches for \"" q "\""))
        (begin
          (set! occur-source-buffer src-name)
          (set! occur-line-map null)
          (let* ((header (string-append (number->string n) " matches for \"" q
                                        "\" in buffer: " src-name "\n"))
                 (body
                  (let loop ((rest entries) (oline 1) (acc header))
                    (if (null? rest)
                        acc
                        (let* ((e (car rest))
                               (src-line (car e))
                               (line-text (cadr e))
                               (row (string-append "  " (number->string (+ src-line 1))
                                                   ": " line-text "\n")))
                          (set! occur-line-map (alist-set occur-line-map oline src-line))
                          (loop (cdr rest) (+ oline 1) (string-append acc row)))))))
            ;; Display *Occur* in a split window.
            (if (= (editor-window-count) 1)
                (begin
                  (editor-split-below!)
                  (editor-other-window! 1))
                (editor-other-window! 1))
            (if (member "*Occur*" (editor-list-buffers))
                (editor-kill-buffer! "*Occur*")
                #f)
            (editor-new-buffer! "*Occur*" body)
            (editor-set-read-only! #t)
            (editor-set-point! (editor-line-col->offset 1 0))
            (editor-init-mode!)
            (editor-message! (string-append (number->string n) " matches (RET to jump)")))))))

(register-buffer-ret-handler!
 "*Occur*"
 (lambda ()
   (let* ((oline (car (editor-point-line-col)))
          (src-line (alist-get occur-line-map oline)))
     (if (and src-line occur-source-buffer)
         (begin
           (if (> (editor-window-count) 1)
               (editor-other-window! 1)
               #f)
           (if (not (string=? (editor-buffer-name) occur-source-buffer))
               (editor-switch-buffer! occur-source-buffer)
               #f)
           (editor-set-point! (editor-line-col->offset src-line 0))
           (editor-init-mode!)
           (editor-message! (string-append "Line " (number->string (+ src-line 1)))))
         (editor-message! "No occurrence on this line")))))

(define-command 'occur "List all lines matching regexp in *Occur* split buffer."
  (lambda ()
    (simple-minibuffer-start!
     "List lines matching: " "" 'search
     (lambda (q)
       (if (> (string-length q) 0)
           (run-occur-query! q)
           #f)))))

(define-command 'list-matching-lines "Alias for occur."
  (lambda () (call-command 'occur)))

(define-command 'delete-matching-lines "Delete all lines matching regexp (flush-lines)."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (simple-minibuffer-start!
         "Delete lines matching: " "" 'search
         (lambda (q)
           (if (> (string-length q) 0)
               (let ((n (editor-delete-matching-lines! q #f #t #t #f)))
                 (editor-message! (string-append "Deleted " (number->string n) " matching lines")))
               #f))))))

(define-command 'delete-non-matching-lines "Delete all lines NOT matching regexp (keep-lines)."
  (lambda ()
    (if (editor-read-only?)
        (editor-message! "Buffer is read-only")
        (simple-minibuffer-start!
         "Keep lines matching: " "" 'search
         (lambda (q)
           (if (> (string-length q) 0)
               (let ((n (editor-delete-matching-lines! q #t #t #t #f)))
                 (editor-message! (string-append "Deleted " (number->string n) " non-matching lines")))
               #f))))))

(define (consult-line-parse-num s)
  (let ((len (string-length s)))
    (let loop ((i 0) (acc 0) (seen? #f))
      (if (>= i len)
          (if seen? acc #f)
          (let ((ch (string-ref s i)))
            (cond
             ((and (char>=? ch #\0) (char<=? ch #\9))
              (loop (+ i 1)
                    (+ (* acc 10) (- (char->integer ch) (char->integer #\0)))
                    #t))
             ((char=? ch #\:)
              (if seen? acc #f))
             (else #f)))))))

(define-command 'consult-line "Interactive fuzzy line search in current buffer with popup (C-c s)."
  (lambda ()
    (let* ((entries (editor-occur-lines ".*" #t #t #f))
           (candidates
            (let loop ((rest entries) (acc null))
              (if (null? rest)
                  (reverse acc)
                  (let* ((e (car rest))
                         (src-line (car e))
                         (line-text (cadr e)))
                    (if (> (string-length line-text) 0)
                        (loop (cdr rest)
                              (cons (string-append (number->string (+ src-line 1)) ": " line-text)
                                    acc))
                        (loop (cdr rest) acc)))))))
      (if (null? candidates)
          (editor-message! "Buffer has no non-empty lines")
          (ido-start!
           "Line: "
           (lambda () candidates)
           (lambda (chosen)
             (let ((line-1based (consult-line-parse-num chosen)))
               (if (and line-1based (> line-1based 0))
                   (begin
                     (editor-set-point! (editor-line-col->offset (- line-1based 1) 0))
                     (editor-init-mode!)
                     (editor-message! (string-append "Line " (number->string line-1based))))
                   #f)))
           (list (cons 'category 'search)
                 (cons 'popup-open? #t)))))))

;; Search keybindings
(global-set-key! "C-s" 'isearch-forward)
(global-set-key! "C-r" 'isearch-backward)
(global-set-key! "C-o" 'isearch-jchar)
(cc-set-key! "s" 'consult-line)
(global-set-key! "M-%" 'query-replace)
(global-set-key! "M-S" 'search-forward)
(global-set-key! "M-R" 'search-backward)
(global-set-key! "M-C" 'count-matches)
