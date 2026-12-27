;; stdlib/editor/dired.scm — Interactive Emacs Dired directory manager (C-x d / M-x dired).

(define dired-dir "")
(define dired-sort "name")
(define dired-line-map null)
(define dired-entries null)
(define dired-marks null)
(define dired-prev-buffer #f)
(define dired-preview-active #f)
(define dired-preview-kind #f)
(define dired-preview-path #f)

(define (dired-entry-at-line line)
  (let ((idx (alist-get dired-line-map line)))
    (if idx
        (alist-get dired-entries idx)
        #f)))

(define (dired-current-entry)
  (dired-entry-at-line (car (editor-point-line-col))))

(define (dired-min-entry-line)
  (if (pair? dired-line-map) (caar dired-line-map) 2))

(define (dired-max-entry-line)
  (if (pair? dired-line-map)
      (let loop ((rest dired-line-map) (last-ln 2))
        (if (null? rest)
            last-ln
            (loop (cdr rest) (caar rest))))
      2))

(define (dired-render! target-line)
  (let* ((res (editor-dired-read dired-dir dired-sort dired-marks))
         (abs-dir (car res))
         (text (cadr res))
         (line-map (caddr res))
         (entries (cadddr res)))
    (set! dired-dir abs-dir)
    (set! dired-line-map line-map)
    (set! dired-entries entries)
    (if (member "*dired*" (editor-list-buffers))
        (editor-kill-buffer! "*dired*")
        #f)
    (editor-new-buffer! "*dired*" text)
    (editor-set-default-directory! abs-dir)
    (editor-set-read-only! #t)
    (let* ((min-ln (dired-min-entry-line))
           (max-ln (dired-max-entry-line))
           (ln (if target-line (min max-ln (max min-ln target-line)) min-ln)))
      (editor-set-point! (editor-line-col->offset ln 0)))
    (editor-init-mode!)))

(define (dired-open-dir! dir)
  (let ((cur (editor-buffer-name)))
    (if (not (string=? cur "*dired*"))
        (set! dired-prev-buffer cur)
        #f))
  (set! dired-dir (if (> (string-length (string-trim dir)) 0) dir (editor-cwd)))
  (set! dired-marks null)
  (dired-render! #f)
  (editor-message! (string-append "Dired: " dired-dir)))

(define-command 'dired "Open interactive directory manager in *dired* (C-x d, uses ido when enabled)."
  (lambda ()
    (if editor-ido-enabled
        (ido-start!
         "Dired (directory): "
         (lambda () (ido-dir-candidates ido-dir))
         dired-open-dir!
         (list (cons 'category 'dired)
               (cons 'file-mode? #t)
               (cons 'dir-mode? #t)
               (cons 'dir (ido-starting-dir))))
        (simple-minibuffer-start!
         "Dired (directory): " (ido-starting-dir) 'dired
         (lambda (dir)
           (dired-open-dir! dir))))))

(define-command 'dired-next-line "Move to next entry in *dired*."
  (lambda ()
    (let* ((cur (car (editor-point-line-col)))
           (min-ln (dired-min-entry-line))
           (max-ln (dired-max-entry-line))
           (nxt (min max-ln (max min-ln (+ cur 1)))))
      (editor-set-point! (editor-line-col->offset nxt 0)))))

(define-command 'dired-prev-line "Move to previous entry in *dired*."
  (lambda ()
    (let* ((cur (car (editor-point-line-col)))
           (min-ln (dired-min-entry-line))
           (nxt (max min-ln (- cur 1))))
      (editor-set-point! (editor-line-col->offset nxt 0)))))

(define-command 'dired-find-file "Open file or descend into directory at point in *dired* (RET)."
  (lambda ()
    (let ((entry (dired-current-entry)))
      (if (not entry)
          (editor-message! "No file on this line")
          (let ((name (car entry))
                (path (cadr entry))
                (is-dir? (caddr entry)))
            (if is-dir?
                (dired-open-dir! path)
                (begin
                  (editor-open-file! path)
                  (editor-record-file-stamp!)
                  (editor-init-mode!)
                  (run-hooks! 'after-load-file)
                  (editor-message! (string-append "Opened " name)))))))))

(define-command 'dired-up-directory "Go to parent directory in *dired* (^)."
  (lambda ()
    (dired-open-dir! (editor-path-dir dired-dir))))

(define (dired-set-mark! mark-str)
  (let ((entry (dired-current-entry))
        (line (car (editor-point-line-col))))
    (if (not entry)
        (editor-message! "No file on this line")
        (let ((name (car entry))
              (path (cadr entry)))
          (if (string=? name "..")
              (editor-message! "Cannot mark parent directory ..")
              (begin
                (if mark-str
                    (set! dired-marks (alist-set dired-marks path mark-str))
                    (set! dired-marks (alist-remove dired-marks path)))
                (dired-render! (+ line 1))))))))

(define-command 'dired-mark "Mark current entry with '*' in *dired* (m)."
  (lambda () (dired-set-mark! "*")))

(define-command 'dired-unmark "Remove mark/flag from current entry in *dired* (u)."
  (lambda () (dired-set-mark! #f)))

(define-command 'dired-flag-delete "Flag current entry with 'D' for deletion in *dired* (d)."
  (lambda () (dired-set-mark! "D")))

(define (dired-resolve-target input)
  (let ((t (string-trim input)))
    (if (or (string-starts-with? t "/") (string-starts-with? t "~"))
        (editor-expand-path t)
        (string-append (ido-ensure-slash dired-dir) t))))

(define-command 'dired-do-copy "Copy current entry in *dired* (c)."
  (lambda ()
    (let ((entry (dired-current-entry))
          (line (car (editor-point-line-col))))
      (if (not entry)
          (editor-message! "No file on this line")
          (let ((name (car entry))
                (src (cadr entry)))
            (simple-minibuffer-start!
             (string-append "Copy " name " to: ") "" 'dired-copy
             (lambda (dst-in)
               (if (= (string-length (string-trim dst-in)) 0)
                   (editor-message! "Cancelled")
                   (let* ((dst (dired-resolve-target dst-in))
                          (res (editor-dired-copy! src dst)))
                     (if (eq? (car res) 'ok)
                         (begin
                           (dired-render! line)
                           (editor-message! (string-append "Copied to " dst)))
                         (editor-message! (string-append "Copy failed: " (cadr res)))))))))))))

(define-command 'dired-do-rename "Rename/move current entry in *dired* (R)."
  (lambda ()
    (let ((entry (dired-current-entry))
          (line (car (editor-point-line-col))))
      (if (not entry)
          (editor-message! "No file on this line")
          (let ((name (car entry))
                (src (cadr entry)))
            (simple-minibuffer-start!
             (string-append "Rename " name " to: ") "" 'dired-rename
             (lambda (dst-in)
               (if (= (string-length (string-trim dst-in)) 0)
                   (editor-message! "Cancelled")
                   (let* ((dst (dired-resolve-target dst-in))
                          (res (editor-dired-rename! src dst)))
                     (if (eq? (car res) 'ok)
                         (begin
                           (set! dired-marks (alist-remove dired-marks src))
                           (dired-render! line)
                           (editor-message! (string-append "Renamed to " dst)))
                         (editor-message! (string-append "Rename failed: " (cadr res)))))))))))))

(define-command 'dired-create-directory "Create a new directory in *dired* (+)."
  (lambda ()
    (let ((line (car (editor-point-line-col))))
      (simple-minibuffer-start!
       "Create directory: " "" 'dired-mkdir
       (lambda (name)
         (if (= (string-length (string-trim name)) 0)
             (editor-message! "Cancelled")
             (let* ((target (dired-resolve-target name))
                    (res (editor-dired-mkdir! target)))
               (if (eq? (car res) 'ok)
                   (begin
                     (dired-render! line)
                     (editor-message! (string-append "Created directory " target)))
                   (editor-message! (string-append "Mkdir failed: " (cadr res)))))))))))

(define-command 'dired-do-flagged-delete "Execute deletion of all 'D'-flagged entries in *dired* (x)."
  (lambda ()
    (let ((flagged (ed-filter (lambda (p) (string=? (cdr p) "D")) dired-marks))
          (line (car (editor-point-line-col))))
      (if (null? flagged)
          (editor-message! "No entries flagged for deletion")
          (let loop ((rest flagged) (deleted 0) (last-err #f))
            (if (null? rest)
                (begin
                  (dired-render! line)
                  (if last-err
                      (editor-message! (string-append "Deleted " (number->string deleted) " (error: " last-err ")"))
                      (editor-message! (string-append "Deleted " (number->string deleted) " flagged entries"))))
                (let* ((path (caar rest))
                       (res (editor-dired-delete! path)))
                  (if (eq? (car res) 'ok)
                      (begin
                        (set! dired-marks (alist-remove dired-marks path))
                        (loop (cdr rest) (+ deleted 1) last-err))
                      (loop (cdr rest) deleted (cadr res))))))))))

(define-command 'dired-sort-toggle "Cycle Dired sort mode: name -> time -> size (s)."
  (lambda ()
    (let ((next (cond ((string=? dired-sort "name") "time")
                      ((string=? dired-sort "time") "size")
                      (else "name"))))
      (set! dired-sort next)
      (dired-render! (car (editor-point-line-col)))
      (editor-message! (string-append "Dired sort: " next)))))

(define-command 'dired-refresh "Refresh *dired* directory listing (g / r)."
  (lambda ()
    (dired-render! (car (editor-point-line-col)))
    (editor-message! (string-append "Refreshed " dired-dir))))

(define-command 'dired-quit "Quit *dired* and return to previous buffer (q)."
  (lambda ()
    (dired-preview-close!)
    (let ((prev dired-prev-buffer))
      (if (and prev (not (string=? prev "*dired*")) (member prev (editor-list-buffers)))
          (begin
            (editor-switch-buffer! prev)
            (editor-init-mode!))
          (begin
            (editor-kill-buffer! "*dired*")
            (editor-init-mode!)))
      (editor-message! ""))))

;; ---------------------------------------------------------------------------
;; Floating Preview (SPC)
;; ---------------------------------------------------------------------------

(define (dired-preview-close!)
  (if (eq? dired-preview-kind 'video)
      (editor-video-stop!)
      #f)
  (set! dired-preview-active #f)
  (set! dired-preview-kind #f)
  (set! dired-preview-path #f)
  (if (editor-float-visible?)
      (editor-float-close!)
      #f)
  (editor-message! ""))

(define (dired-preview-open-current!)
  (let ((entry (dired-current-entry)))
    (if (not entry)
        (begin
          (dired-preview-close!)
          (editor-message! "No file on this line"))
        (let ((name (car entry))
              (path (cadr entry)))
          (let ((kind (editor-dired-preview! path)))
            (set! dired-preview-active #t)
            (set! dired-preview-kind kind)
            (set! dired-preview-path path)
            (if (eq? kind 'video)
                (editor-message! (string-append "Preview: " name " (SPC/q close · n/p next/prev · P pause · h/l seek · RET open)"))
                (editor-message! (string-append "Preview: " name " (SPC/q close · n/p next/prev · PGDN/PGUP scroll · RET open)"))))))))

(define-command 'dired-preview "Toggle centered floating preview for the entry at point in *dired* (SPC)."
  (lambda ()
    (let ((entry (dired-current-entry)))
      (cond
       ((and dired-preview-active
             (editor-float-visible?)
             entry
             (equal? (cadr entry) dired-preview-path))
        (dired-preview-close!))
       (else
        (dired-preview-open-current!))))))

(define (dired-preview-handle-key key)
  (cond
   ((or (string=? key "SPC") (string=? key " ") (string=? key "q") (string=? key "ESC") (string=? key "C-g"))
    (dired-preview-close!))
   ((or (string=? key "n") (string=? key "C-n") (string=? key "DOWN") (string=? key "j"))
    (call-command 'dired-next-line)
    (dired-preview-open-current!))
   ((or (string=? key "p") (string=? key "C-p") (string=? key "UP") (string=? key "k"))
    (call-command 'dired-prev-line)
    (dired-preview-open-current!))
   ((string=? key "RET")
    (dired-preview-close!)
    (call-command 'dired-find-file))
   ((or (string=? key "C-v") (string=? key "PGDN") (string=? key "J"))
    (editor-float-scroll! 10))
   ((or (string=? key "M-v") (string=? key "PGUP") (string=? key "K"))
    (editor-float-scroll! -10))
   ((and (eq? dired-preview-kind 'video) (string=? key "P"))
    (call-command 'video-toggle-pause))
   ((and (eq? dired-preview-kind 'video) (or (string=? key "LEFT") (string=? key "h")))
    (call-command 'video-seek-backward))
   ((and (eq? dired-preview-kind 'video) (or (string=? key "RIGHT") (string=? key "l")))
    (call-command 'video-seek-forward))
   ((and (eq? dired-preview-kind 'video) (string=? key "]"))
    (call-command 'video-speed-up))
   ((and (eq? dired-preview-kind 'video) (string=? key "["))
    (call-command 'video-speed-down))
   ((and (eq? dired-preview-kind 'video) (or (string=? key "+") (string=? key "=")))
    (call-command 'video-volume-up))
   ((and (eq? dired-preview-kind 'video) (string=? key "-"))
    (call-command 'video-volume-down))
   (else #f)))

(register-special-handler!
 'dired-preview
 (lambda () (and (string=? (editor-buffer-name) "*dired*")
                 dired-preview-active
                 (editor-float-visible?)))
 dired-preview-handle-key)

;; Global & dired-mode keybindings
(cx-set-key! "d" 'dired)

(mode-set-key! 'dired-mode "n" 'dired-next-line)
(mode-set-key! 'dired-mode "C-n" 'dired-next-line)
(mode-set-key! 'dired-mode "DOWN" 'dired-next-line)
(mode-set-key! 'dired-mode "p" 'dired-prev-line)
(mode-set-key! 'dired-mode "C-p" 'dired-prev-line)
(mode-set-key! 'dired-mode "UP" 'dired-prev-line)
(mode-set-key! 'dired-mode "RET" 'dired-find-file)
(mode-set-key! 'dired-mode "SPC" 'dired-preview)
(mode-set-key! 'dired-mode " " 'dired-preview)
(mode-set-key! 'dired-mode "^" 'dired-up-directory)
(mode-set-key! 'dired-mode "m" 'dired-mark)
(mode-set-key! 'dired-mode "u" 'dired-unmark)
(mode-set-key! 'dired-mode "d" 'dired-flag-delete)
(mode-set-key! 'dired-mode "c" 'dired-do-copy)
(mode-set-key! 'dired-mode "R" 'dired-do-rename)
(mode-set-key! 'dired-mode "+" 'dired-create-directory)
(mode-set-key! 'dired-mode "x" 'dired-do-flagged-delete)
(mode-set-key! 'dired-mode "s" 'dired-sort-toggle)
(mode-set-key! 'dired-mode "r" 'dired-refresh)
(mode-set-key! 'dired-mode "g" 'dired-refresh)
(mode-set-key! 'dired-mode "q" 'dired-quit)
