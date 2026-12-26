;; stdlib/editor/math_preview.scm — Persistent LaTeX math preview daemon orchestration,
;; PNG cache, debounced after-change live mode, and inline/block conceal overlays.
;; Pure Core Scheme compatible with fast_lower.go (no macros / quasiquote / match).

;; ---------------------------------------------------------------------------
;; User-configurable variables
;; ---------------------------------------------------------------------------

(define math-preview-command #f)
(define math-preview-scale 1.0)
(define math-preview-block-scale #f)
(define math-preview-debounce-ms 250)
(define math-preview-reveal-at-point #f)
(define math-preview-clear-on-space #t)

(define math-preview-em 16)
(define math-preview-ex 8)
(define math-preview-container-width 800)
(define math-preview-line-width 800)

;; Internal daemon, cache, batch, timer, and epoch state
(define math-preview-daemon-pid #f)
(define math-preview-daemon-cmd "")
(define math-preview-daemon-tag 0)
(define math-preview-next-req-id 0)
(define math-preview-pending null)
(define math-preview-batches null)
(define math-preview-next-batch-id 0)
(define math-preview-debounce-timers null)
(define math-preview-buffer-epochs null)
(define math-preview-last-synced-reveal #f)

(define (math-preview-effective-scale)
  (if (and (real? math-preview-scale) (> math-preview-scale 0))
      (exact->inexact math-preview-scale)
      1.0))

(define (math-preview-formula-scale base-scale inline)
  (let ((base (if (and (real? base-scale) (> base-scale 0))
                  (exact->inexact base-scale)
                  (math-preview-effective-scale))))
    (if (and (not inline)
             (real? math-preview-block-scale)
             (> math-preview-block-scale 0))
        (exact->inexact (* base math-preview-block-scale))
        base)))

(define (math-preview-effective-debounce-ms)
  (if (and (number? math-preview-debounce-ms) (>= math-preview-debounce-ms 0))
      math-preview-debounce-ms
      250))

(define (math-preview-effective-reveal?)
  (let ((want (if math-preview-reveal-at-point #t #f)))
    (if (not (eq? want math-preview-last-synced-reveal))
        want
        (editor-math-reveal-at-point?))))

(define (math-preview-sync-reveal!)
  (let ((want (if math-preview-reveal-at-point #t #f)))
    (if (not (eq? want math-preview-last-synced-reveal))
        (begin
          (editor-math-reveal-at-point! want)
          (set! math-preview-reveal-at-point want)
          (set! math-preview-last-synced-reveal want))
        (let ((cur (editor-math-reveal-at-point?)))
          (set! math-preview-reveal-at-point cur)
          (set! math-preview-last-synced-reveal cur)))))

(register-variable! 'math-preview-command
                    (lambda () math-preview-command)
                    "Path or command for the math-preview JSON v5 daemon (#f auto-discovers).")
(register-variable! 'math-preview-scale
                    (lambda () math-preview-scale)
                    "Primary scale factor applied to math-preview LaTeX formulas (inline and block).")
(register-variable! 'math-preview-block-scale
                    (lambda () math-preview-block-scale)
                    "Optional scale multiplier for display block formulas relative to math-preview-scale (#f follows math-preview-scale).")
(register-variable! 'math-preview-debounce-ms
                    (lambda () math-preview-debounce-ms)
                    "Debounce delay in milliseconds before math-preview-mode re-renders after edits.")
(register-variable! 'math-preview-reveal-at-point
                    (lambda () (math-preview-effective-reveal?))
                    "When #t, reveal raw LaTeX source when point enters a math overlay.")
(register-variable! 'math-preview-clear-on-space
                    (lambda () (if math-preview-clear-on-space #t #f))
                    "When #t, pressing Space while point is on an active math preview cancels that preview instead of inserting a space.")

;; ---------------------------------------------------------------------------
;; Small string, path, epoch, and timer utilities
;; ---------------------------------------------------------------------------

(define (math-preview-string-contains? s sub)
  (let ((ns (string-length s))
        (nu (string-length sub)))
    (if (= nu 0)
        #t
        (let ((limit (- ns nu)))
          (let loop ((i 0))
            (cond ((> i limit) #f)
                  ((string=? (substring s i (+ i nu)) sub) #t)
                  (else (loop (+ i 1)))))))))

(define (math-preview-shell-quote path)
  (let ((n (string-length path)))
    (let loop ((i 0) (acc "'"))
      (if (>= i n)
          (string-append acc "'")
          (let ((ch (string-ref path i)))
            (if (char=? ch #\')
                (loop (+ i 1) (string-append acc "'\\''"))
                (loop (+ i 1) (string-append acc (substring path i (+ i 1))))))))))

(define (math-preview-resolve-command)
  (if (and (string? math-preview-command)
           (> (string-length (string-trim math-preview-command)) 0))
      (let* ((trimmed (string-trim math-preview-command))
             (which (editor-which trimmed)))
        (if which
            (math-preview-shell-quote which)
            (if (math-preview-string-contains? trimmed " ")
                trimmed
                #f)))
      (let ((in-path (editor-which "math-preview")))
        (if in-path
            (math-preview-shell-quote in-path)
            (let ((npm-bin (editor-which "~/.npm-global/bin/math-preview")))
              (if npm-bin
                  (math-preview-shell-quote npm-bin)
                  #f))))))

(define (math-preview-available?)
  (if (math-preview-resolve-command) #t #f))

(define (math-preview-cache-dir)
  (string-append (editor-cache-dir) "/math-preview"))

(define (math-preview-cache-png-path key)
  (string-append (math-preview-cache-dir) "/" key ".png"))

(define (math-preview-overlay-id start end key)
  (string-append "mp-"
                 (number->string start)
                 "-"
                 (number->string end)
                 "-"
                 (if (>= (string-length key) 8)
                     (substring key 0 8)
                     key)))

(define (math-preview-get-epoch buf-name)
  (or (alist-get math-preview-buffer-epochs buf-name) 0))

(define (math-preview-bump-epoch! buf-name)
  (let ((next (+ (math-preview-get-epoch buf-name) 1)))
    (set! math-preview-buffer-epochs
          (alist-set math-preview-buffer-epochs buf-name next))
    next))

(define (math-preview-cancel-buf-timer! buf-name)
  (let ((tid (alist-get math-preview-debounce-timers buf-name)))
    (if tid
        (begin
          (editor-cancel-timer! tid)
          (set! math-preview-debounce-timers
                (alist-remove math-preview-debounce-timers buf-name))
          #t)
        #f)))

(define (math-preview-ranges-overlap? s1 e1 s2 e2)
  (and (< s1 e2) (< s2 e1)))

(define (math-preview-drop-pending-for-buffer! buf-name)
  (set! math-preview-pending
        (ed-filter (lambda (p)
                     (not (string=? (alist-get (cdr p) 'buf) buf-name)))
                   math-preview-pending)))

(define (math-preview-drop-pending-in-range! buf-name beg end)
  (set! math-preview-pending
        (ed-filter (lambda (p)
                     (let ((entry (cdr p)))
                       (not (and (string=? (alist-get entry 'buf) buf-name)
                                 (math-preview-ranges-overlap?
                                  (alist-get entry 'start)
                                  (alist-get entry 'end)
                                  beg
                                  end)))))
                   math-preview-pending)))

(define (math-preview-exact-int? x)
  (and (integer? x) (exact? x)))

(define (math-preview-drop-pending-by-id! buf-name ov-id)
  (if (and (string? ov-id) (> (string-length ov-id) 0))
      (set! math-preview-pending
            (ed-filter (lambda (p)
                         (let ((entry (cdr p)))
                           (not (and (string=? (alist-get entry 'buf) buf-name)
                                     (equal? (alist-get entry 'ov-id) ov-id)))))
                       math-preview-pending))
      #f))

(define (math-preview-find-overlay-by-id ov-id)
  (if (and (string? ov-id) (> (string-length ov-id) 0))
      (let loop ((rest (editor-math-overlays)))
        (if (null? rest)
            #f
            (let ((ov (car rest)))
              (if (equal? (alist-get ov 'id) ov-id)
                  ov
                  (loop (cdr rest))))))
      #f))

(define (math-preview-drop-pending-for-overlay! buf-name ov)
  (if (pair? ov)
      (let ((ov-id (alist-get ov 'id))
            (start (alist-get ov 'start))
            (end (alist-get ov 'end)))
        (math-preview-drop-pending-by-id! buf-name ov-id)
        (if (and (math-preview-exact-int? start) (math-preview-exact-int? end) (> end start))
            (math-preview-drop-pending-in-range! buf-name start end)
            #f))
      #f))

(define (math-preview-overlay-at . rest)
  (let ((pt (cond ((null? rest) (editor-point))
                  ((and (null? (cdr rest)) (math-preview-exact-int? (car rest)))
                   (car rest))
                  (else #f))))
    (if (not pt)
        #f
        (let ((ov (editor-math-overlay-at pt)))
          (if (not (pair? ov))
              #f
              (let ((path (alist-get ov 'path))
                    (start (alist-get ov 'start))
                    (end (alist-get ov 'end)))
                (if (and (not (alist-get ov 'dirty))
                         (string? path)
                         (> (string-length path) 0)
                         (not (alist-get ov 'revealed))
                         (not (and (math-preview-effective-reveal?)
                                   (math-preview-exact-int? start)
                                   (math-preview-exact-int? end)
                                   (> pt start)
                                   (< pt end))))
                    ov
                    #f)))))))

(define (math-preview-clear-at-offset! buf-name off fallback-formula?)
  (let ((ov (editor-math-overlay-at off)))
    (if (pair? ov)
        (begin
          (math-preview-drop-pending-for-overlay! buf-name ov)
          (editor-math-overlay-remove! off))
        (let ((sp (if fallback-formula? (editor-math-formula-at off) #f)))
          (if (pair? sp)
              (let* ((start (alist-get sp 'start))
                     (end (alist-get sp 'end))
                     (ov2 (editor-math-overlay-at start)))
                (math-preview-drop-pending-for-overlay! buf-name ov2)
                (math-preview-drop-pending-in-range! buf-name start end)
                (editor-math-overlay-remove! start))
              (begin
                (math-preview-drop-pending-in-range! buf-name off (+ off 1))
                #f))))))

(define (math-preview-clear-by-id! buf-name ov-id extra-start extra-end)
  (if (and (string? ov-id) (> (string-length ov-id) 0))
      (let ((ov (math-preview-find-overlay-by-id ov-id)))
        (math-preview-drop-pending-by-id! buf-name ov-id)
        (if (pair? ov)
            (math-preview-drop-pending-for-overlay! buf-name ov)
            (if (math-preview-exact-int? extra-start)
                (let ((end (if (and (math-preview-exact-int? extra-end) (> extra-end extra-start))
                               extra-end
                               (+ extra-start 1))))
                  (math-preview-drop-pending-in-range! buf-name extra-start end))
                #f))
        (editor-math-overlay-remove! ov-id))
      #f))

(define (math-preview-clear-one! . rest)
  (let ((buf-name (editor-buffer-name)))
    (cond
     ((null? rest)
      (math-preview-clear-at-offset! buf-name (editor-point) #t))
     ((pair? (cdr rest))
      #f)
     (else
      (let ((arg (car rest)))
        (cond
         ((math-preview-exact-int? arg)
          (math-preview-clear-at-offset! buf-name arg #f))
         ((string? arg)
          (math-preview-clear-by-id! buf-name arg #f #f))
         ((pair? arg)
          (let ((ov-id (alist-get arg 'id))
                (start (alist-get arg 'start))
                (end (alist-get arg 'end)))
            (cond
             ((and (string? ov-id) (> (string-length ov-id) 0))
              (math-preview-clear-by-id! buf-name ov-id start end))
             ((math-preview-exact-int? start)
              (let ((ov (editor-math-overlay-at start)))
                (math-preview-drop-pending-for-overlay! buf-name ov)
                (if (and (math-preview-exact-int? end) (> end start))
                    (math-preview-drop-pending-in-range! buf-name start end)
                    (if (not (pair? ov))
                        (math-preview-drop-pending-in-range! buf-name start (+ start 1))
                        #f))
                (editor-math-overlay-remove! start)))
             (else #f))))
         (else #f)))))))

;; ---------------------------------------------------------------------------
;; Batch completion tracking
;; ---------------------------------------------------------------------------

(define (math-preview-batch-new! total interactive?)
  (if (not interactive?)
      #f
      (begin
        (set! math-preview-next-batch-id (+ math-preview-next-batch-id 1))
        (let ((bid math-preview-next-batch-id))
          (set! math-preview-batches
                (alist-set math-preview-batches
                           bid
                           (list (cons 'remaining total)
                                 (cons 'rendered 0)
                                 (cons 'errors 0)
                                 (cons 'last-err #f))))
          bid))))

(define (math-preview-batch-finish! bid ok? err-msg)
  (if (not bid)
      #f
      (let ((st (alist-get math-preview-batches bid)))
        (if (not st)
            #f
            (let* ((rem (- (alist-get st 'remaining) 1))
                   (ren (+ (alist-get st 'rendered) (if ok? 1 0)))
                   (errs (+ (alist-get st 'errors) (if err-msg 1 0)))
                   (last-e (if err-msg err-msg (alist-get st 'last-err))))
              (if (<= rem 0)
                  (begin
                    (set! math-preview-batches (alist-remove math-preview-batches bid))
                    (cond
                     ((and (> errs 0) (= ren 0))
                      (editor-message! (string-append "math-preview error: " (or last-e "failed"))))
                     ((> errs 0)
                      (editor-message!
                       (string-append "Math preview: "
                                      (number->string ren)
                                      " rendered, "
                                      (number->string errs)
                                      " error(s)")))
                     ((> ren 0)
                      (editor-message!
                       (string-append "Math preview: "
                                      (number->string ren)
                                      " rendered")))))
                  (set! math-preview-batches
                        (alist-set math-preview-batches
                                   bid
                                   (list (cons 'remaining rem)
                                         (cons 'rendered ren)
                                         (cons 'errors errs)
                                         (cons 'last-err last-e)))))
              #t)))))

;; ---------------------------------------------------------------------------
;; Persistent daemon management & JSON v5 protocol
;; ---------------------------------------------------------------------------

(define (math-preview-stop-daemon!)
  (set! math-preview-daemon-tag (+ math-preview-daemon-tag 1))
  (if math-preview-daemon-pid
      (begin
        (editor-process-kill! math-preview-daemon-pid)
        (set! math-preview-daemon-pid #f)
        (set! math-preview-daemon-cmd ""))
      #f)
  (set! math-preview-pending null)
  (set! math-preview-batches null)
  #t)

(define (math-preview-ensure-daemon!)
  (let ((cmd (math-preview-resolve-command)))
    (if (not cmd)
        #f
        (if (and math-preview-daemon-pid
                 (editor-process-alive? math-preview-daemon-pid)
                 (string=? math-preview-daemon-cmd cmd))
            math-preview-daemon-pid
            (begin
              (if (and math-preview-daemon-pid
                       (editor-process-alive? math-preview-daemon-pid))
                  (editor-process-kill! math-preview-daemon-pid)
                  #f)
              (set! math-preview-daemon-tag (+ math-preview-daemon-tag 1))
              (let* ((my-tag math-preview-daemon-tag)
                     (pid (editor-process-start
                           "math-preview"
                           ""
                           cmd
                           (lambda (line)
                             (math-preview-handle-line my-tag line))
                           (lambda (code)
                             (math-preview-handle-exit my-tag code)))))
                (if pid
                    (begin
                      (set! math-preview-daemon-pid pid)
                      (set! math-preview-daemon-cmd cmd)
                      pid)
                    (begin
                      (set! math-preview-daemon-pid #f)
                      (set! math-preview-daemon-cmd "")
                      #f))))))))

(define (math-preview-encode-request req-id formula inline scale)
  (editor-json-encode
   (list (cons 'version 5)
         (cons 'id req-id)
         (cons 'em math-preview-em)
         (cons 'ex math-preview-ex)
         (cons 'scale scale)
         (cons 'inline (if inline #t #f))
         (cons 'containerWidth math-preview-container-width)
         (cons 'lineWidth math-preview-line-width)
         (cons 'payload formula)
         (cons 'from "tex")
         (cons 'to "svg"))))

(define (math-preview-entry-fresh? entry)
  (let ((buf-name (alist-get entry 'buf))
        (req-rev (alist-get entry 'rev))
        (req-epoch (alist-get entry 'epoch))
        (start (alist-get entry 'start))
        (end (alist-get entry 'end))
        (raw (alist-get entry 'raw)))
    (and (string=? (editor-buffer-name) buf-name)
         (= (editor-buffer-revision) req-rev)
         (= (math-preview-get-epoch buf-name) req-epoch)
         (string=? (editor-read-at start (- end start)) raw))))

(define (math-preview-send-entry! req-id entry)
  (let* ((pid (math-preview-ensure-daemon!))
         (line (if pid
                   (string-append
                    (math-preview-encode-request
                     req-id
                     (alist-get entry 'formula)
                     (alist-get entry 'inline)
                     (alist-get entry 'scale))
                    "\n")
                   #f)))
    (if (not pid)
        #f
        (begin
          (set! math-preview-pending (alist-set math-preview-pending req-id entry))
          (if (editor-process-send! pid line)
              #t
              (begin
                (set! math-preview-daemon-tag (+ math-preview-daemon-tag 1))
                (if math-preview-daemon-pid
                    (editor-process-kill! math-preview-daemon-pid)
                    #f)
                (set! math-preview-daemon-pid #f)
                (set! math-preview-daemon-cmd "")
                (let ((pid2 (math-preview-ensure-daemon!)))
                  (if (and pid2 (editor-process-send! pid2 line))
                      #t
                      (begin
                        (set! math-preview-pending (alist-remove math-preview-pending req-id))
                        #f)))))))))

(define (math-preview-handle-exit tag code)
  (if (= tag math-preview-daemon-tag)
      (begin
        (set! math-preview-daemon-pid #f)
        (let ((all-pending math-preview-pending))
          (set! math-preview-pending null)
          (let loop ((rest all-pending) (to-retry null))
            (if (null? rest)
                (let ((retry-list (reverse to-retry)))
                  (if (pair? retry-list)
                      (let ((pid (math-preview-ensure-daemon!)))
                        (if pid
                            (let rloop ((rs retry-list))
                              (if (null? rs)
                                  #t
                                  (let* ((item (car rs))
                                         (rid (car item))
                                         (ent (cdr item)))
                                    (if (not (math-preview-send-entry! rid ent))
                                        (math-preview-batch-finish!
                                         (alist-get ent 'batch-id)
                                         #f
                                         (string-append "daemon exited (code " (number->string code) ")"))
                                        #f)
                                    (rloop (cdr rs)))))
                            (let floop ((rs retry-list))
                              (if (null? rs)
                                  #f
                                  (begin
                                    (math-preview-batch-finish!
                                     (alist-get (cdr (car rs)) 'batch-id)
                                     #f
                                     (string-append "daemon exited (code " (number->string code) ")"))
                                    (floop (cdr rs)))))))
                      #f))
                (let* ((p (car rest))
                       (rid (car p))
                       (ent (cdr p))
                       (retries (alist-get ent 'retries)))
                  (if (and (< retries 1) (math-preview-entry-fresh? ent))
                      (loop (cdr rest)
                            (cons (cons rid (alist-set ent 'retries (+ retries 1)))
                                  to-retry))
                      (begin
                        (math-preview-batch-finish!
                         (alist-get ent 'batch-id)
                         #f
                         (if (>= retries 1)
                             (string-append "daemon exited (code " (number->string code) ")")
                             #f))
                        (loop (cdr rest) to-retry))))))))
      #f))

(define (math-preview-handle-line tag line)
  (if (not (= tag math-preview-daemon-tag))
      #f
      (let ((msg (editor-json-decode line #f)))
        (if (not (pair? msg))
            #f
            (let* ((req-id (alist-get msg 'id))
                   (entry (if req-id (alist-get math-preview-pending req-id) #f)))
              (if (not entry)
                  #f
                  (begin
                    (set! math-preview-pending (alist-remove math-preview-pending req-id))
                    (math-preview-process-response! entry msg))))))))

(define (math-preview-make-overlay-alist ov-id start end png-path img-w img-h inline centered formula)
  (list (cons 'id ov-id)
        (cons 'start start)
        (cons 'end end)
        (cons 'path png-path)
        (cons 'img-w img-w)
        (cons 'img-h img-h)
        (cons 'inline inline)
        (cons 'centered centered)
        (cons 'formula formula)
        (cons 'dirty #f)))

(define (math-preview-target-size svg-str scale cell-h)
  (let ((cfg (editor-svg-dimensions-bytes svg-str)))
    (if (and (pair? cfg)
             (pair? (cdr cfg))
             (> (car cfg) 0)
             (> (cadr cfg) 0))
        (let* ((ch (if (and (real? cell-h) (> cell-h 0)) cell-h 19))
               (sc (if (and (real? scale) (> scale 0)) scale 1.0))
               (factor (* (/ ch 14.0) sc))
               (tw (max 1 (int (round (* (car cfg) factor)))))
               (th (max 1 (int (round (* (cadr cfg) factor))))))
          (list tw th))
        (list 0 0))))

(define (math-preview-rasterize-svg payload png-path fg-hex scale cell-h)
  (let ((target (math-preview-target-size payload scale cell-h)))
    (editor-mkdir-p (math-preview-cache-dir))
    (editor-svg-rasterize-bytes payload png-path (car target) (cadr target) fg-hex)))

(define (math-preview-process-response! entry msg)
  (let ((resp-type (alist-get msg 'type))
        (payload (alist-get msg 'payload))
        (batch-id (alist-get entry 'batch-id)))
    (if (not (math-preview-entry-fresh? entry))
        (begin
          (math-preview-batch-finish! batch-id #f #f)
          #f)
        (if (and (string? resp-type)
                 (string=? resp-type "svg")
                 (string? payload)
                 (> (string-length payload) 0))
            (let* ((png-path (alist-get entry 'png))
                   (fg-hex (alist-get entry 'fg))
                   (scale (alist-get entry 'scale))
                   (cell-h (alist-get entry 'cell-h))
                   (dims (if (editor-file-exists? png-path)
                             (or (editor-image-dimensions png-path)
                                 (math-preview-rasterize-svg payload png-path fg-hex scale cell-h))
                             (math-preview-rasterize-svg payload png-path fg-hex scale cell-h))))
              (if (and (pair? dims)
                       (pair? (cdr dims))
                       (> (car dims) 0)
                       (> (cadr dims) 0))
                  (begin
                    (editor-math-overlay-set!
                     (math-preview-make-overlay-alist
                      (alist-get entry 'ov-id)
                      (alist-get entry 'start)
                      (alist-get entry 'end)
                      png-path
                      (car dims)
                      (cadr dims)
                      (alist-get entry 'inline)
                      (alist-get entry 'centered)
                      (alist-get entry 'formula)))
                    (math-preview-batch-finish! batch-id #t #f)
                    #t)
                  (begin
                    (math-preview-batch-finish! batch-id #f "SVG rasterization failed")
                    #f)))
            (let ((err-msg (if (and (string? payload) (> (string-length payload) 0))
                               payload
                               "unexpected math-preview response")))
              (math-preview-batch-finish! batch-id #f err-msg)
              #f)))))

;; ---------------------------------------------------------------------------
;; Span inspection, cache lookup, and rendering
;; ---------------------------------------------------------------------------

(define (math-preview-find-matching-overlay existing start end formula inline centered png-path)
  (let loop ((rest existing))
    (if (null? rest)
        #f
        (let ((ov (car rest)))
          (if (and (not (alist-get ov 'dirty))
                   (= (alist-get ov 'start) start)
                   (= (alist-get ov 'end) end)
                   (string=? (alist-get ov 'formula) formula)
                   (eq? (if (alist-get ov 'inline) #t #f) inline)
                   (eq? (if (alist-get ov 'centered) #t #f) centered)
                   (string=? (alist-get ov 'path) png-path)
                   (> (alist-get ov 'img-w) 0)
                   (> (alist-get ov 'img-h) 0)
                   (editor-file-exists? png-path))
              ov
              (loop (cdr rest)))))))

(define (math-preview-build-span-spec sp buf-name rev epoch scale fg-hex cell-w cell-h)
  (let* ((start (alist-get sp 'start))
         (end (alist-get sp 'end))
         (formula (alist-get sp 'formula))
         (raw (alist-get sp 'raw))
         (inline (if (alist-get sp 'inline) #t #f))
         (centered (if (alist-get sp 'centered) #t #f))
         (eff-scale (math-preview-formula-scale scale inline))
         (key (editor-math-cache-key
               formula inline eff-scale fg-hex math-preview-em math-preview-ex cell-w cell-h))
         (png-path (math-preview-cache-png-path key))
         (ov-id (math-preview-overlay-id start end key)))
    (list (cons 'buf buf-name)
          (cons 'rev rev)
          (cons 'epoch epoch)
          (cons 'start start)
          (cons 'end end)
          (cons 'raw raw)
          (cons 'formula formula)
          (cons 'inline inline)
          (cons 'centered centered)
          (cons 'scale eff-scale)
          (cons 'cell-h cell-h)
          (cons 'fg fg-hex)
          (cons 'png png-path)
          (cons 'ov-id ov-id)
          (cons 'retries 0))))

(define (math-preview-dispatch-misses! misses batch-id interactive?)
  (if (not (math-preview-ensure-daemon!))
      (begin
        (if interactive?
            (editor-message! "math-preview executable not found (set math-preview-command)")
            #f)
        #f)
      (begin
        (editor-mkdir-p (math-preview-cache-dir))
        (if interactive?
            (editor-message!
             (string-append "Rendering " (number->string (length misses)) " math formula(s)..."))
            #f)
        (let loop ((rest misses))
          (if (null? rest)
              #t
              (let* ((spec (car rest))
                     (entry (alist-set spec 'batch-id batch-id)))
                (set! math-preview-next-req-id (+ math-preview-next-req-id 1))
                (let ((req-id math-preview-next-req-id))
                  (if (not (math-preview-send-entry! req-id entry))
                      (math-preview-batch-finish! batch-id #f "failed to send request to math-preview")
                      #f))
                (loop (cdr rest))))))))

(define (math-preview-refresh-active-buffer! interactive?)
  (math-preview-sync-reveal!)
  (let* ((buf-name (editor-buffer-name))
         (rev (editor-buffer-revision))
         (epoch (math-preview-bump-epoch! buf-name)))
    (math-preview-drop-pending-for-buffer! buf-name)
    (let* ((spans (editor-math-scan))
           (existing (editor-math-overlays))
           (fg-hex (editor-style-hex 'fg))
           (cell (editor-cell-pixel-size))
           (cell-w (car cell))
           (cell-h (cadr cell))
           (scale (math-preview-effective-scale)))
      (let loop ((rest spans) (kept null) (misses null))
        (if (null? rest)
            (let ((final-kept (reverse kept))
                  (final-misses (reverse misses)))
              (editor-math-overlays-replace! final-kept)
              (if (null? final-misses)
                  (if interactive?
                      (if (null? spans)
                          (editor-message! "No math formulas found")
                          (editor-message!
                           (string-append "Math preview: "
                                          (number->string (length final-kept))
                                          " rendered (cached)")))
                      #f)
                  (let ((bid (math-preview-batch-new! (length final-misses) interactive?)))
                    (math-preview-dispatch-misses! final-misses bid interactive?))))
            (let* ((spec (math-preview-build-span-spec
                          (car rest) buf-name rev epoch scale fg-hex cell-w cell-h))
                   (start (alist-get spec 'start))
                   (end (alist-get spec 'end))
                   (formula (alist-get spec 'formula))
                   (inline (alist-get spec 'inline))
                   (centered (alist-get spec 'centered))
                   (png-path (alist-get spec 'png))
                   (ov-id (alist-get spec 'ov-id))
                   (reused (math-preview-find-matching-overlay
                            existing start end formula inline centered png-path)))
              (if reused
                  (loop (cdr rest) (cons reused kept) misses)
                  (let ((dims (if (editor-file-exists? png-path)
                                  (editor-image-dimensions png-path)
                                  #f)))
                    (if (and (pair? dims)
                             (pair? (cdr dims))
                             (> (car dims) 0)
                             (> (cadr dims) 0))
                        (loop (cdr rest)
                              (cons (math-preview-make-overlay-alist
                                     ov-id start end png-path (car dims) (cadr dims) inline centered formula)
                                    kept)
                              misses)
                        (loop (cdr rest) kept (cons spec misses)))))))))))

(define (math-preview-render-subset! spans interactive?)
  (math-preview-sync-reveal!)
  (let* ((buf-name (editor-buffer-name))
         (rev (editor-buffer-revision))
         (epoch (math-preview-get-epoch buf-name))
         (fg-hex (editor-style-hex 'fg))
         (cell (editor-cell-pixel-size))
         (cell-w (car cell))
         (cell-h (cadr cell))
         (scale (math-preview-effective-scale)))
    (let loop ((rest spans) (cached-count 0) (misses null))
      (if (null? rest)
          (let ((final-misses (reverse misses)))
            (if (null? final-misses)
                (if interactive?
                    (editor-message!
                     (string-append "Math preview: "
                                    (number->string cached-count)
                                    " rendered (cached)"))
                    #f)
                (let ((bid (math-preview-batch-new! (length final-misses) interactive?)))
                  (math-preview-dispatch-misses! final-misses bid interactive?))))
          (let* ((spec (math-preview-build-span-spec
                        (car rest) buf-name rev epoch scale fg-hex cell-w cell-h))
                 (start (alist-get spec 'start))
                 (end (alist-get spec 'end))
                 (formula (alist-get spec 'formula))
                 (inline (alist-get spec 'inline))
                 (centered (alist-get spec 'centered))
                 (png-path (alist-get spec 'png))
                 (ov-id (alist-get spec 'ov-id))
                 (dims (if (editor-file-exists? png-path)
                           (editor-image-dimensions png-path)
                           #f)))
            (if (and (pair? dims)
                     (pair? (cdr dims))
                     (> (car dims) 0)
                     (> (cadr dims) 0))
                (begin
                  (editor-math-overlay-set!
                   (math-preview-make-overlay-alist
                    ov-id start end png-path (car dims) (cadr dims) inline centered formula))
                  (loop (cdr rest) (+ cached-count 1) misses))
                (loop (cdr rest) cached-count (cons spec misses))))))))

;; ---------------------------------------------------------------------------
;; Live debounced after-change hook
;; ---------------------------------------------------------------------------

(define (math-preview-schedule-debounce!)
  (let ((buf-name (editor-buffer-name))
        (rev (editor-buffer-revision))
        (sched-epoch (math-preview-get-epoch (editor-buffer-name)))
        (delay (math-preview-effective-debounce-ms)))
    (math-preview-cancel-buf-timer! buf-name)
    (let ((tid (editor-run-after
                delay
                (lambda ()
                  (set! math-preview-debounce-timers
                        (alist-remove math-preview-debounce-timers buf-name))
                  (if (and (string=? (editor-buffer-name) buf-name)
                           (editor-math-preview-enabled?)
                           (= (editor-buffer-revision) rev)
                           (= (math-preview-get-epoch buf-name) sched-epoch))
                      (math-preview-refresh-active-buffer! #f)
                      #f)))))
      (if tid
          (set! math-preview-debounce-timers
                (alist-set math-preview-debounce-timers buf-name tid))
          #f))))

(define (math-preview-on-after-change)
  (if (editor-math-preview-enabled?)
      (math-preview-schedule-debounce!)
      #f))

(add-hook! 'after-change math-preview-on-after-change)

;; ---------------------------------------------------------------------------
;; Interactive commands & mode keybindings
;; ---------------------------------------------------------------------------

(define-command 'math-preview-all "Render LaTeX math previews for all formulas in the active buffer."
  (lambda ()
    (math-preview-refresh-active-buffer! #t)))

(define-command 'math-preview-region "Render LaTeX math previews for formulas inside the active region."
  (lambda ()
    (let ((bounds (editor-region-bounds)))
      (if (not bounds)
          (editor-message! "No active region")
          (let* ((beg (car bounds))
                 (end (cdr bounds))
                 (buf-name (editor-buffer-name))
                 (spans (editor-math-scan beg end)))
            (editor-clear-mark!)
            (math-preview-drop-pending-in-range! buf-name beg end)
            (editor-math-overlay-clear-range! beg end)
            (if (null? spans)
                (editor-message! "No math formulas in region")
                (math-preview-render-subset! spans #t)))))))

(define-command 'math-preview-at-point "Render LaTeX math preview for the formula at point."
  (lambda ()
    (let ((sp (editor-math-formula-at)))
      (if (not sp)
          (editor-message! "No math formula at point")
          (let ((buf-name (editor-buffer-name))
                (start (alist-get sp 'start))
                (end (alist-get sp 'end)))
            (math-preview-drop-pending-in-range! buf-name start end)
            (math-preview-render-subset! (list sp) #t))))))

(define-command 'math-preview-clear-all "Clear all math preview overlays in the active buffer."
  (lambda ()
    (let ((buf-name (editor-buffer-name)))
      (math-preview-bump-epoch! buf-name)
      (math-preview-drop-pending-for-buffer! buf-name)
      (editor-math-overlay-clear!)
      (editor-message! "Cleared all math previews"))))

(define-command 'math-preview-clear-region "Clear math preview overlays overlapping the active region."
  (lambda ()
    (let ((bounds (editor-region-bounds)))
      (if (not bounds)
          (editor-message! "No active region")
          (let ((beg (car bounds))
                (end (cdr bounds))
                (buf-name (editor-buffer-name)))
            (math-preview-drop-pending-in-range! buf-name beg end)
            (let ((n (editor-math-overlay-clear-range! beg end)))
              (editor-clear-mark!)
              (editor-message!
               (string-append "Cleared " (number->string n) " math preview(s)"))))))))

(define-command 'math-preview-clear-at-point "Clear the math preview overlay at point."
  (lambda ()
    (if (math-preview-clear-one!)
        (editor-message! "Cleared math preview at point")
        (editor-message! "No math preview at point"))))

(define-command 'math-preview-mode "Toggle live debounced math preview on buffer edits."
  (lambda ()
    (let ((buf-name (editor-buffer-name)))
      (if (editor-math-preview-enabled?)
          (begin
            (math-preview-cancel-buf-timer! buf-name)
            (math-preview-drop-pending-for-buffer! buf-name)
            (math-preview-bump-epoch! buf-name)
            (editor-math-preview-enable! #f)
            (editor-message! "Math preview mode disabled"))
          (begin
            (editor-math-preview-enable! #t)
            (math-preview-refresh-active-buffer! #f)
            (editor-message! "Math preview mode enabled"))))))

(define (math-preview-round-scale s)
  (exact->inexact (/ (round (* s 100.0)) 100.0)))

(define (math-preview-has-pending-for-buffer? buf-name)
  (let loop ((rest math-preview-pending))
    (if (null? rest)
        #f
        (if (string=? (alist-get (cdr (car rest)) 'buf) buf-name)
            #t
            (loop (cdr rest))))))

(define (math-preview-refresh-if-active!)
  (let ((buf-name (editor-buffer-name)))
    (if (or (pair? (editor-math-overlays))
            (editor-math-preview-enabled?)
            (math-preview-has-pending-for-buffer? buf-name))
        (math-preview-refresh-active-buffer! #f)
        #f)))

(define (math-preview-set-scale! s)
  (if (and (real? s) (> s 0))
      (begin
        (set! math-preview-scale (exact->inexact s))
        (math-preview-refresh-if-active!)
        math-preview-scale)
      #f))

(define-command 'math-preview-set-scale "Interactively set the math-preview scale factor."
  (lambda ()
    (let ((cur (math-preview-effective-scale)))
      (simple-minibuffer-start!
       (string-append "Math preview scale (current " (number->string cur) "): ")
       ""
       'math-preview-scale
       (lambda (input)
         (let* ((trimmed (string-trim input))
                (val (if (> (string-length trimmed) 0)
                         (string->number trimmed)
                         #f)))
           (if (and val (real? val) (> val 0))
               (let ((next (math-preview-set-scale! val)))
                 (editor-message!
                  (string-append "Math preview scale: " (number->string next))))
               (editor-message!
                (string-append "Invalid math preview scale: " input)))))))))

(define-command 'math-preview-increase-scale "Increase math-preview scale by 1.2x."
  (lambda ()
    (let* ((cur (math-preview-effective-scale))
           (next (math-preview-round-scale (* cur 1.2))))
      (math-preview-set-scale! next)
      (editor-message! (string-append "Math preview scale: " (number->string next))))))

(define-command 'math-preview-decrease-scale "Decrease math-preview scale (clamped >= 0.4)."
  (lambda ()
    (let* ((cur (math-preview-effective-scale))
           (scaled (math-preview-round-scale (/ cur 1.2)))
           (next (exact->inexact (max 0.4 scaled))))
      (math-preview-set-scale! next)
      (editor-message! (string-append "Math preview scale: " (number->string next))))))

(define-command 'math-preview-reset-scale "Reset math-preview scale to 1.0."
  (lambda ()
    (math-preview-set-scale! 1.0)
    (editor-message! "Math preview scale: 1.0")))

(define-command 'math-preview-toggle-reveal "Toggle automatic source reveal when point enters a math overlay."
  (lambda ()
    (let ((next (not (math-preview-effective-reveal?))))
      (editor-math-reveal-at-point! next)
      (set! math-preview-reveal-at-point next)
      (set! math-preview-last-synced-reveal next)
      (editor-message!
       (if next
           "Math preview reveal-at-point enabled"
           "Math preview reveal-at-point disabled")))))

;; Space cancels an active non-revealed math preview under point via a genuine
;; minor-mode/overlay keymap layer so C-h k / C-h b report math-preview-clear-at-point.
(register-minor-mode-keymap!
 'math-preview-overlay
 (lambda () (if (and math-preview-clear-on-space (math-preview-overlay-at)) #t #f))
 null)
(minor-mode-set-key! 'math-preview-overlay " " 'math-preview-clear-at-point)
(minor-mode-set-key! 'math-preview-overlay "SPC" 'math-preview-clear-at-point)

;; Non-conflicting default bindings for Org and Markdown buffers
(mode-cc-set-key! 'org-mode "p" 'math-preview-all)
(mode-cc-set-key! 'org-mode "P" 'math-preview-clear-all)
(mode-cc-set-key! 'org-mode "M-p" 'math-preview-mode)
(mode-cc-set-key! 'markdown-mode "p" 'math-preview-all)
(mode-cc-set-key! 'markdown-mode "P" 'math-preview-clear-all)
(mode-cc-set-key! 'markdown-mode "M-p" 'math-preview-mode)
