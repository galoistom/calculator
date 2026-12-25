;; stdlib/editor/git.scm — Emacs VC / Magit-style Git interface (C-x g).

(set! editor-mode-display-names
      (cons (cons "git-status-mode" "Magit")
            (cons (cons "git-log-mode" "Git-Log")
                  editor-mode-display-names)))

(define git-repo-root "")
(define git-status-buf-name "*git-status*")
(define git-line-map null)
(define git-expanded-diffs null)
(define git-prev-buffer #f)

(define (git-starting-dir)
  (let ((p (editor-buffer-path)))
    (if (> (string-length p) 0)
        (editor-path-dir p)
        (if (> (string-length git-repo-root) 0)
            git-repo-root
            (editor-cwd)))))

(define (git-item-at-line line)
  (alist-get git-line-map line))

(define (git-current-item)
  (git-item-at-line (car (editor-point-line-col))))

(define (git-item-lines)
  (map car git-line-map))

(define (git-first-item-line)
  (if (pair? git-line-map) (caar git-line-map) 0))

(define (git-render-status! dir target-line)
  (let ((res (editor-git-status dir git-expanded-diffs)))
    (if (not (eq? (car res) 'ok))
        (begin
          (editor-message! (string-append "Git: " (cadr res)))
          #f)
        (let ((root (cadr res))
              (bname (caddr res))
              (text (cadddr res))
              (lmap (car (cddddr res))))
          (set! git-repo-root root)
          (set! git-status-buf-name bname)
          (set! git-line-map lmap)
          (if (member bname (editor-list-buffers))
              (editor-kill-buffer! bname)
              #f)
          (editor-new-buffer! bname text)
          (editor-set-read-only! #t)
          (let* ((max-ln (max 0 (- (editor-buffer-line-count) 1)))
                 (ln (if target-line (min max-ln (max 0 target-line)) (git-first-item-line))))
            (editor-set-point! (editor-line-col->offset ln 0)))
          (editor-init-mode!)
          #t))))

(define (git-refresh!)
  (let* ((ln (car (editor-point-line-col)))
         (cur-item (git-current-item))
         (dir (if (> (string-length git-repo-root) 0) git-repo-root (git-starting-dir))))
    (if (git-render-status! dir ln)
        (begin
          (if (not (git-current-item))
              (editor-set-point! (editor-line-col->offset (git-first-item-line) 0))
              #f)
          #t)
        #f)))

(define-command 'magit-status "Open Magit-style Git status buffer for the current repository (C-x g)."
  (lambda ()
    (let ((cur (editor-buffer-name)))
      (if (and (not (string-starts-with? cur "*magit:"))
               (not (string=? cur "*Git Diff*"))
               (not (string=? cur "*Git Show*"))
               (not (string=? cur "*Git Log*")))
          (set! git-prev-buffer cur)
          #f))
    (set! git-expanded-diffs null)
    (if (git-render-status! (git-starting-dir) #f)
        (editor-message! "Magit: s stage · u unstage · k discard · d diff · c commit · b branch · F pull · P push · g refresh · q quit")
        #f)))

(define-command 'git-status "Alias for magit-status (C-x g)."
  (lambda () (call-command 'magit-status)))

(define-command 'magit-refresh "Refresh the *magit* status buffer (g)."
  (lambda ()
    (if (git-refresh!)
        (editor-message! "Refreshed")
        #f)))

(define-command 'magit-next-line "Move to next file or commit entry in *magit* (n)."
  (lambda ()
    (let* ((cur (car (editor-point-line-col)))
           (lines (git-item-lines))
           (next (let loop ((rest lines))
                   (cond ((null? rest) #f)
                         ((> (car rest) cur) (car rest))
                         (else (loop (cdr rest)))))))
      (if next
          (editor-set-point! (editor-line-col->offset next 0))
          (call-command 'next-line)))))

(define-command 'magit-prev-line "Move to previous file or commit entry in *magit* (p)."
  (lambda ()
    (let* ((cur (car (editor-point-line-col)))
           (lines (git-item-lines))
           (prev (let loop ((rest lines) (best #f))
                   (cond ((null? rest) best)
                         ((< (car rest) cur) (loop (cdr rest) (car rest)))
                         (else best)))))
      (if prev
          (editor-set-point! (editor-line-col->offset prev 0))
          (call-command 'previous-line)))))

(define (git-expanded-has? sec path)
  (let loop ((rest git-expanded-diffs))
    (cond ((null? rest) #f)
          ((and (string=? (caar rest) sec) (string=? (cdar rest) path)) #t)
          (else (loop (cdr rest))))))

(define (git-expanded-remove sec path)
  (ed-filter (lambda (p) (not (and (string=? (car p) sec) (string=? (cdr p) path))))
             git-expanded-diffs))

(define-command 'magit-toggle-diff "Toggle inline diff for the file at point in *magit* (TAB)."
  (lambda ()
    (let ((item (git-current-item)))
      (if (or (not item) (not (eq? (car item) 'file)))
          (editor-message! "No file at point")
          (let ((sec (cadr item))
                (path (caddr item)))
            (if (string=? sec "untracked")
                (editor-message! "Untracked file (press RET to open)")
                (begin
                  (if (git-expanded-has? sec path)
                      (set! git-expanded-diffs (git-expanded-remove sec path))
                      (set! git-expanded-diffs (cons (cons sec path) git-expanded-diffs)))
                  (git-refresh!))))))))

(define (git-open-view-buffer! name text)
  (set! diff-prev-buffer (editor-buffer-name))
  (if (member name (editor-list-buffers))
      (editor-kill-buffer! name)
      #f)
  (editor-new-buffer! name text)
  (editor-set-read-only! #t)
  (editor-buffer-start!)
  (editor-init-mode!))

(define-command 'magit-visit "Open file or show commit at point in *magit* (RET)."
  (lambda ()
    (let ((item (git-current-item)))
      (if (not item)
          (editor-message! "Nothing at point")
          (let ((kind (car item))
                (val (caddr item)))
            (cond
             ((eq? kind 'file)
              (let ((full (if (string-ends-with? git-repo-root "/")
                              (string-append git-repo-root val)
                              (string-append git-repo-root "/" val))))
                (editor-open-file! full)
                (editor-record-file-stamp!)
                (editor-init-mode!)
                (run-hooks! 'after-load-file)
                (editor-message! (string-append "Opened " val))))
             ((eq? kind 'commit)
              (let ((res (editor-git-show git-repo-root val)))
                (if (eq? (car res) 'ok)
                    (begin
                      (git-open-view-buffer! "*Git Show*" (cadr res))
                      (editor-message! (string-append "Commit " val " (q to return)")))
                    (editor-message! (string-append "Git show error: " (cadr res))))))
             (else #f)))))))

(define-command 'magit-stage "Stage file at point in *magit* (s)."
  (lambda ()
    (let ((item (git-current-item)))
      (if (or (not item) (not (eq? (car item) 'file)))
          (editor-message! "No file at point")
          (let ((sec (cadr item))
                (path (caddr item)))
            (if (string=? sec "staged")
                (editor-message! "Already staged")
                (let ((res (editor-git-stage! git-repo-root path)))
                  (if (eq? (car res) 'ok)
                      (begin
                        (git-refresh!)
                        (editor-message! (string-append "Staged " path)))
                      (editor-message! (string-append "Stage failed: " (cadr res)))))))))))

(define-command 'magit-stage-all "Stage all changes in repository (S)."
  (lambda ()
    (let ((res (editor-git-stage! git-repo-root "")))
      (if (eq? (car res) 'ok)
          (begin
            (git-refresh!)
            (editor-message! "Staged all changes"))
          (editor-message! (string-append "Stage all failed: " (cadr res)))))))

(define-command 'magit-unstage "Unstage file at point in *magit* (u)."
  (lambda ()
    (let ((item (git-current-item)))
      (if (or (not item) (not (eq? (car item) 'file)))
          (editor-message! "No file at point")
          (let ((sec (cadr item))
                (path (caddr item)))
            (if (not (string=? sec "staged"))
                (editor-message! "Not staged")
                (let ((res (editor-git-unstage! git-repo-root path)))
                  (if (eq? (car res) 'ok)
                      (begin
                        (git-refresh!)
                        (editor-message! (string-append "Unstaged " path)))
                      (editor-message! (string-append "Unstage failed: " (cadr res)))))))))))

(define-command 'magit-unstage-all "Unstage all staged changes (U)."
  (lambda ()
    (let ((res (editor-git-unstage! git-repo-root "")))
      (if (eq? (car res) 'ok)
          (begin
            (git-refresh!)
            (editor-message! "Unstaged all changes"))
          (editor-message! (string-append "Unstage all failed: " (cadr res)))))))

(define-command 'magit-discard "Discard changes to file at point after confirmation (k)."
  (lambda ()
    (let ((item (git-current-item)))
      (if (or (not item) (not (eq? (car item) 'file)))
          (editor-message! "No file at point")
          (let ((sec (cadr item))
                (path (caddr item)))
            (if (string=? sec "staged")
                (editor-message! "Unstage first before discarding (u)")
                (simple-minibuffer-start!
                 (string-append "Discard changes to " path "? (yes/no): ") "" 'git-discard
                 (lambda (ans)
                   (if (or (string-ci=? (string-trim ans) "yes")
                           (string-ci=? (string-trim ans) "y"))
                       (let ((res (editor-git-discard! git-repo-root path (string=? sec "untracked"))))
                         (if (eq? (car res) 'ok)
                             (begin
                               (git-refresh!)
                               (editor-message! (string-append "Discarded " path)))
                             (editor-message! (string-append "Discard failed: " (cadr res)))))
                       (editor-message! "Cancelled"))))))))))

(define-command 'magit-diff "Show unified diff for file at point or repository (d)."
  (lambda ()
    (let* ((item (git-current-item))
           (is-file? (and item (eq? (car item) 'file)))
           (sec (if is-file? (cadr item) "unstaged"))
           (path (if is-file? (caddr item) ""))
           (staged? (string=? sec "staged"))
           (res (editor-git-diff git-repo-root path staged?)))
      (if (not (eq? (car res) 'ok))
          (editor-message! (string-append "Diff error: " (cadr res)))
          (let ((diff-text (cadr res)))
            (if (= (string-length (string-trim diff-text)) 0)
                (editor-message! "No diff to show")
                (begin
                  (git-open-view-buffer! "*Git Diff*" diff-text)
                  (editor-message! "Git Diff (q to return)"))))))))

(define-command 'magit-commit "Commit staged changes with a message (c)."
  (lambda ()
    (simple-minibuffer-start!
     "Commit message: " "" 'git-commit
     (lambda (msg)
       (if (= (string-length (string-trim msg)) 0)
           (editor-message! "Cancelled (empty commit message)")
           (let ((res (editor-git-commit! git-repo-root msg)))
             (if (eq? (car res) 'ok)
                 (begin
                   (git-refresh!)
                   (editor-message! (string-append "Committed: " (string-trim msg))))
                 (editor-message! (string-append "Commit failed: " (cadr res))))))))))

(define-command 'magit-commit-amend "Amend the previous commit (C)."
  (lambda ()
    (simple-minibuffer-start!
     "Amend message (empty = --no-edit): " "" 'git-amend
     (lambda (msg)
       (let ((res (editor-git-amend! git-repo-root msg)))
         (if (eq? (car res) 'ok)
             (begin
               (git-refresh!)
               (editor-message! "Amended commit"))
             (editor-message! (string-append "Amend failed: " (cadr res)))))))))

(define (git-checkout-branch! name)
  (let* ((trimmed (string-trim name))
         (branches (editor-git-branches git-repo-root)))
    (if (= (string-length trimmed) 0)
        (editor-message! "Cancelled")
        (let* ((exists? (member trimmed branches))
               (res (editor-git-checkout! git-repo-root trimmed (not exists?))))
          (if (eq? (car res) 'ok)
              (begin
                (git-refresh!)
                (editor-message! (string-append (if exists? "Switched to " "Created branch ") trimmed)))
              (editor-message! (string-append "Checkout failed: " (cadr res))))))))

(define-command 'magit-branch "Switch to or create a Git branch with ido completion (b)."
  (lambda ()
    (if editor-ido-enabled
        (ido-start!
         "Branch (existing or new): "
         (lambda () (editor-git-branches git-repo-root))
         git-checkout-branch!
         (list (cons 'category 'git-branch)
               (cons 'literal-default? #t)))
        (simple-minibuffer-start!
         "Branch: " "" 'git-branch git-checkout-branch!))))

(define-command 'magit-log "Show Git commit log in *Git Log* (l)."
  (lambda ()
    (let ((res (editor-git-log git-repo-root 100)))
      (if (not (eq? (car res) 'ok))
          (editor-message! (string-append "Log error: " (cadr res)))
          (begin
            (git-open-view-buffer! "*Git Log*" (cadr res))
            (editor-message! "Git Log (RET show commit · q return)"))))))

(define-command 'magit-log-show-commit "Show the commit on the current line in *Git Log* (RET)."
  (lambda ()
    (let* ((ln (car (editor-point-line-col)))
           (line (string-trim (editor-buffer-line ln)))
           (n (string-length line))
           (sp (let loop ((i 0))
                 (cond ((>= i n) n)
                       ((char=? (string-ref line i) #\space) i)
                       (else (loop (+ i 1)))))))
      (if (= sp 0)
          (editor-message! "No commit on this line")
          (let* ((hash (substring line 0 sp))
                 (res (editor-git-show git-repo-root hash)))
            (if (eq? (car res) 'ok)
                (begin
                  (git-open-view-buffer! "*Git Show*" (cadr res))
                  (editor-message! (string-append "Commit " hash " (q to return)")))
                (editor-message! (string-append "Git show error: " (cadr res)))))))))

(define-command 'magit-log-quit "Close *Git Log* and return to *magit* (q)."
  (lambda ()
    (if (and (string? git-status-buf-name) (member git-status-buf-name (editor-list-buffers)))
        (begin
          (editor-switch-buffer! git-status-buf-name)
          (editor-init-mode!))
        (begin
          (editor-kill-buffer! "*Git Log*")
          (editor-init-mode!)))
    (editor-message! "")))

(define-command 'magit-pull "Pull from upstream remote (F)."
  (lambda ()
    (let ((res (editor-git-pull! git-repo-root)))
      (if (eq? (car res) 'ok)
          (begin
            (git-refresh!)
            (editor-message! (if (> (string-length (cadr res)) 0)
                                 (string-append "Pull: " (cadr res))
                                 "Pull complete")))
          (editor-message! (string-append "Pull failed: " (cadr res)))))))

(define-command 'magit-push "Push to upstream remote (P)."
  (lambda ()
    (let ((res (editor-git-push! git-repo-root)))
      (if (eq? (car res) 'ok)
          (begin
            (git-refresh!)
            (editor-message! (if (> (string-length (cadr res)) 0)
                                 (string-append "Push: " (cadr res))
                                 "Push complete")))
          (editor-message! (string-append "Push failed: " (cadr res)))))))

(define-command 'magit-quit "Quit *magit* and return to previous buffer (q)."
  (lambda ()
    (let ((prev git-prev-buffer)
          (bname (editor-buffer-name)))
      (if (and prev (not (string=? prev bname)) (member prev (editor-list-buffers)))
          (begin
            (editor-switch-buffer! prev)
            (editor-init-mode!))
          (begin
            (editor-kill-buffer! bname)
            (editor-init-mode!)))
      (editor-message! ""))))

;; Global C-x g entry point
(cx-set-key! "g" 'magit-status)

;; Magit status keymap (git-status-mode)
(mode-set-key! 'git-status-mode "n" 'magit-next-line)
(mode-set-key! 'git-status-mode "C-n" 'magit-next-line)
(mode-set-key! 'git-status-mode "DOWN" 'magit-next-line)
(mode-set-key! 'git-status-mode "p" 'magit-prev-line)
(mode-set-key! 'git-status-mode "C-p" 'magit-prev-line)
(mode-set-key! 'git-status-mode "UP" 'magit-prev-line)
(mode-set-key! 'git-status-mode "TAB" 'magit-toggle-diff)
(mode-set-key! 'git-status-mode "RET" 'magit-visit)
(mode-set-key! 'git-status-mode "s" 'magit-stage)
(mode-set-key! 'git-status-mode "S" 'magit-stage-all)
(mode-set-key! 'git-status-mode "u" 'magit-unstage)
(mode-set-key! 'git-status-mode "U" 'magit-unstage-all)
(mode-set-key! 'git-status-mode "k" 'magit-discard)
(mode-set-key! 'git-status-mode "d" 'magit-diff)
(mode-set-key! 'git-status-mode "l" 'magit-log)
(mode-set-key! 'git-status-mode "c" 'magit-commit)
(mode-set-key! 'git-status-mode "C" 'magit-commit-amend)
(mode-set-key! 'git-status-mode "b" 'magit-branch)
(mode-set-key! 'git-status-mode "F" 'magit-pull)
(mode-set-key! 'git-status-mode "P" 'magit-push)
(mode-set-key! 'git-status-mode "g" 'magit-refresh)
(mode-set-key! 'git-status-mode "q" 'magit-quit)

;; Git log keymap (git-log-mode)
(mode-set-key! 'git-log-mode "n" 'next-line)
(mode-set-key! 'git-log-mode "C-n" 'next-line)
(mode-set-key! 'git-log-mode "DOWN" 'next-line)
(mode-set-key! 'git-log-mode "p" 'previous-line)
(mode-set-key! 'git-log-mode "C-p" 'previous-line)
(mode-set-key! 'git-log-mode "UP" 'previous-line)
(mode-set-key! 'git-log-mode "RET" 'magit-log-show-commit)
(mode-set-key! 'git-log-mode "q" 'magit-log-quit)
