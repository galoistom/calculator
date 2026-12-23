;; stdlib/editor/lsp.scm — Generic LSP client commands, completion popup handler,
;; result buffer navigation, and keybindings (preconfigured for go-mode / gopls).

(define lsp-auto-start #t)
(define lsp-symbol-entries null)
(define lsp-action-entries null)
(define lsp-ws-symbol-entries null)
(define lsp-prev-buffer #f)

(define (lsp-enter-info-mode!)
  (let ((cur (editor-buffer-name)))
    (if (and (not (string=? cur "*LSP References*"))
             (not (string=? cur "*LSP Diagnostics*"))
             (not (string=? cur "*LSP Hover*"))
             (not (string=? cur "*LSP Log*")))
        (set! lsp-prev-buffer cur)
        #f))
  (set! editor-current-mode 'lsp-info-mode)
  (editor-mode-name! "LSP-Info"))

(define-command 'lsp-quit-window "Close the active LSP info/results window (q)."
  (lambda ()
    (if (> (editor-window-count) 1)
        (begin
          (editor-delete-window!)
          (editor-init-mode!))
        (if (and lsp-prev-buffer (member lsp-prev-buffer (editor-list-buffers)))
            (begin
              (editor-switch-buffer! lsp-prev-buffer)
              (editor-init-mode!))
            (begin
              (editor-kill-buffer!)
              (editor-init-mode!))))
    (editor-message! "")))

(define-command 'lsp-jump-result "Jump to the file:line:col location on the current line (RET)."
  (lambda ()
    (lsp-jump-result-line! (editor-buffer-name))))

(define (lsp-open-symbol-picker! entries)
  (set! lsp-symbol-entries entries)
  (ido-start!
   "LSP Symbol: "
   (lambda () (map car lsp-symbol-entries))
   (lambda (chosen)
     (let ((hit (assoc chosen lsp-symbol-entries)))
       (if hit
           (let* ((line (cadr hit))
                  (col (caddr hit))
                  (off (editor-line-col->offset line col)))
             (editor-set-point! off)
             (editor-recenter! 'center)
             (editor-message! (car hit)))
           (editor-message! "No matching symbol"))))
   (list (cons 'category 'lsp-symbol))))

(define (lsp-open-action-picker! entries)
  (set! lsp-action-entries entries)
  (ido-start!
   "LSP Action: "
   (lambda () (map car lsp-action-entries))
   (lambda (chosen)
     (let ((hit (assoc chosen lsp-action-entries)))
       (if hit
           (lsp-apply-action! (cadr hit))
           (editor-message! "No matching code action"))))
   (list (cons 'category 'lsp-action))))

(define (lsp-open-workspace-symbol-picker! entries)
  (set! lsp-ws-symbol-entries entries)
  (ido-start!
   "Workspace Symbol: "
   (lambda () (map car lsp-ws-symbol-entries))
   (lambda (chosen)
     (let ((hit (assoc chosen lsp-ws-symbol-entries)))
       (if hit
           (let ((uri (cadr hit))
                 (line (caddr hit))
                 (col (car (cdr (cdr (cdr hit))))))
             (lsp-jump-location! uri line col))
           (editor-message! "No matching workspace symbol"))))
   (list (cons 'category 'lsp-workspace-symbol))))

;; Register modal completion popup handler and result-buffer RET handlers.
(register-special-handler!
 'lsp-completion
 (lambda () (lsp-completion-active?))
 lsp-completion-handle-key!)

(register-buffer-ret-handler!
 "*LSP References*"
 (lambda () (lsp-jump-result-line! "*LSP References*")))

(register-buffer-ret-handler!
 "*LSP Diagnostics*"
 (lambda () (lsp-jump-result-line! "*LSP Diagnostics*")))

;; ---------------------------------------------------------------------------
;; LSP Commands
;; ---------------------------------------------------------------------------

(define-command 'lsp-start "Start the LSP server for the current buffer's mode."
  (lambda ()
    (let ((res (lsp-start!)))
      (if (and (pair? res) (eq? (car res) 'error))
          (editor-message! (string-append "LSP start error: " (cadr res)))
          (editor-message! "LSP starting...")))))

(define-command 'lsp-stop "Stop the LSP server for the current buffer's project."
  (lambda ()
    (if (lsp-stop!)
        (editor-message! "LSP stopped")
        (editor-message! "No active LSP server"))))

(define-command 'lsp-restart "Restart the LSP server for the current buffer's project (C-c d !)."
  (lambda ()
    (let ((res (lsp-restart!)))
      (if (and (pair? res) (eq? (car res) 'error))
          (editor-message! (string-append "LSP restart error: " (cadr res)))
          (editor-message! "LSP restarting...")))))

(define-command 'lsp-status "Open *LSP Log* showing active LSP clients and logs (C-c d ?)."
  (lambda () (lsp-status!)))

(define-command 'lsp-goto-definition "Jump to definition via LSP (M-. / C-c d d)."
  (lambda () (lsp-definition!)))

(define-command 'lsp-pop-mark "Return to previous position after LSP jump (M-, / C-c d b)."
  (lambda () (lsp-pop-mark!)))

(define-command 'lsp-references "List references via LSP in *LSP References* (M-? / C-c d r)."
  (lambda () (lsp-references!)))

(define-command 'lsp-hover "Show hover documentation via LSP (C-c d h)."
  (lambda () (lsp-hover!)))

(define-command 'lsp-complete "Trigger LSP completion popup at point (M-TAB / C-M-i / C-c d c)."
  (lambda () (lsp-complete!)))

(define-command 'lsp-format "Format current buffer via LSP (C-c d f)."
  (lambda () (lsp-format!)))

(define-command 'lsp-rename "Rename symbol at point across workspace via LSP (C-c d R)."
  (lambda ()
    (let ((sym (lsp-symbol-at-point)))
      (simple-minibuffer-start!
       "Rename to: " sym 'lsp-rename
       (lambda (new-name)
         (let ((trimmed (string-trim new-name)))
           (if (= (string-length trimmed) 0)
               (editor-message! "Cancelled")
               (lsp-rename! trimmed))))))))

(define-command 'lsp-symbols "Pick a document symbol via LSP (C-c d s)."
  (lambda () (lsp-symbols!)))

(define-command 'lsp-next-diagnostic "Jump to next LSP diagnostic (M-g d / C-c d n)."
  (lambda () (lsp-next-diagnostic!)))

(define-command 'lsp-prev-diagnostic "Jump to previous LSP diagnostic (M-g D / C-c d p)."
  (lambda () (lsp-prev-diagnostic!)))

(define-command 'lsp-show-diagnostic "Show LSP diagnostics on the current line (C-c d .)."
  (lambda () (lsp-show-diagnostic!)))

(define-command 'lsp-diagnostics "List all LSP diagnostics in *LSP Diagnostics* (C-c d l)."
  (lambda () (lsp-diagnostics-buffer!)))

(define-command 'lsp-code-action "List and apply LSP code actions at point or region (C-c d a)."
  (lambda () (lsp-code-action!)))

(define-command 'lsp-signature-help "Show LSP signature help at point (C-c d S)."
  (lambda () (lsp-signature-help!)))

(define-command 'lsp-workspace-symbols "Search workspace symbols via LSP (C-c d w)."
  (lambda ()
    (simple-minibuffer-start!
     "Workspace Symbol: " "" 'lsp-workspace-symbols
     (lambda (query)
       (lsp-workspace-symbols! query)))))

;; ---------------------------------------------------------------------------
;; Keybindings (collision-free with core, compile, eshell, dired, org, scheme)
;; ---------------------------------------------------------------------------

(global-set-key! "M-." 'lsp-goto-definition)
(global-set-key! "M-," 'lsp-pop-mark)
(global-set-key! "M-?" 'lsp-references)
(global-set-key! "M-TAB" 'lsp-complete)
(global-set-key! "C-M-i" 'lsp-complete)
(mg-set-key! "d" 'lsp-next-diagnostic)
(mg-set-key! "D" 'lsp-prev-diagnostic)

(global-set-key! "C-c d d" 'lsp-goto-definition)
(global-set-key! "C-c d b" 'lsp-pop-mark)
(global-set-key! "C-c d r" 'lsp-references)
(global-set-key! "C-c d h" 'lsp-hover)
(global-set-key! "C-c d c" 'lsp-complete)
(global-set-key! "C-c d f" 'lsp-format)
(global-set-key! "C-c d R" 'lsp-rename)
(global-set-key! "C-c d s" 'lsp-symbols)
(global-set-key! "C-c d a" 'lsp-code-action)
(global-set-key! "C-c d S" 'lsp-signature-help)
(global-set-key! "C-c d w" 'lsp-workspace-symbols)
(global-set-key! "C-c d n" 'lsp-next-diagnostic)
(global-set-key! "C-c d p" 'lsp-prev-diagnostic)
(global-set-key! "C-c d ." 'lsp-show-diagnostic)
(global-set-key! "C-c d l" 'lsp-diagnostics)
(global-set-key! "C-c d !" 'lsp-restart)
(global-set-key! "C-c d ?" 'lsp-status)

(mode-set-key! 'lsp-info-mode "q" 'lsp-quit-window)
(mode-set-key! 'lsp-info-mode "RET" 'lsp-jump-result)
