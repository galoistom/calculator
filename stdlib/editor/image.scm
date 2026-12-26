;; stdlib/editor/image.scm — Image major mode, floating image preview at point,
;; and inline image toggle for Org/Markdown/Text buffers.

;; Register display name for image-mode in the mode-line table.
(set! editor-mode-display-names
      (cons (cons "image-mode" "Image") editor-mode-display-names))

;; ---------------------------------------------------------------------------
;; Image-mode commands & keymap (Plan A: standalone image viewer)
;; ---------------------------------------------------------------------------

(define-command 'image-mode "Enable Image major mode."
  (lambda ()
    (set-editor-mode! 'image-mode)
    (editor-message! "Enabled image-mode")))

(define-command 'image-zoom-in "Zoom in the current image buffer by 1.25x (+ / =)."
  (lambda ()
    (if (editor-image-buffer?)
        (let ((z (editor-image-zoom! 1.25)))
          (editor-message! (string-append "Zoom: " (number->string z) "x")))
        (editor-message! "Not in an image buffer"))))

(define-command 'image-zoom-out "Zoom out the current image buffer by 0.8x (-)."
  (lambda ()
    (if (editor-image-buffer?)
        (let ((z (editor-image-zoom! 0.8)))
          (editor-message! (string-append "Zoom: " (number->string z) "x")))
        (editor-message! "Not in an image buffer"))))

(define-command 'image-reset "Reset zoom and pan in the current image buffer (0)."
  (lambda ()
    (if (editor-image-buffer?)
        (begin
          (editor-image-reset!)
          (editor-message! "Image reset (1.0x)"))
        (editor-message! "Not in an image buffer"))))

(define-command 'image-pan-left "Pan left in the current image buffer (h / LEFT)."
  (lambda ()
    (if (editor-image-buffer?)
        (editor-image-pan! -2 0)
        (editor-message! "Not in an image buffer"))))

(define-command 'image-pan-right "Pan right in the current image buffer (l / RIGHT)."
  (lambda ()
    (if (editor-image-buffer?)
        (editor-image-pan! 2 0)
        (editor-message! "Not in an image buffer"))))

(define-command 'image-pan-up "Pan up in the current image buffer (k / UP)."
  (lambda ()
    (if (editor-image-buffer?)
        (editor-image-pan! 0 -1)
        (editor-message! "Not in an image buffer"))))

(define-command 'image-pan-down "Pan down in the current image buffer (j / DOWN)."
  (lambda ()
    (if (editor-image-buffer?)
        (editor-image-pan! 0 1)
        (editor-message! "Not in an image buffer"))))

(define-command 'image-quit "Close the current image buffer (q)."
  (lambda ()
    (let ((name (editor-buffer-name)))
      (editor-kill-buffer! name)
      (editor-init-mode!)
      (editor-message! (string-append "Killed " name)))))

(mode-set-key! 'image-mode "+" 'image-zoom-in)
(mode-set-key! 'image-mode "=" 'image-zoom-in)
(mode-set-key! 'image-mode "-" 'image-zoom-out)
(mode-set-key! 'image-mode "0" 'image-reset)
(mode-set-key! 'image-mode "h" 'image-pan-left)
(mode-set-key! 'image-mode "LEFT" 'image-pan-left)
(mode-set-key! 'image-mode "l" 'image-pan-right)
(mode-set-key! 'image-mode "RIGHT" 'image-pan-right)
(mode-set-key! 'image-mode "k" 'image-pan-up)
(mode-set-key! 'image-mode "UP" 'image-pan-up)
(mode-set-key! 'image-mode "j" 'image-pan-down)
(mode-set-key! 'image-mode "DOWN" 'image-pan-down)
(mode-set-key! 'image-mode "q" 'image-quit)

;; ---------------------------------------------------------------------------
;; Plan B: Inline images toggle
;; ---------------------------------------------------------------------------

(define (inline-images-toggle!)
  (if (editor-inline-images-enabled?)
      (begin
        (editor-inline-images-enable! #f)
        (editor-message! "Inline images disabled"))
      (begin
        (editor-inline-images-enable! #t)
        (let ((count (editor-inline-images-scan!)))
          (editor-message!
           (string-append "Inline images enabled (" (number->string count) " found)"))))))

(define-command 'inline-images-toggle "Toggle inline image display in the current buffer."
  (lambda () (inline-images-toggle!)))

;; ---------------------------------------------------------------------------
;; Plan A: Floating image preview at point
;; ---------------------------------------------------------------------------

(define image-preview-active #f)

(define (image-string-find haystack needle start)
  (let ((nh (string-length haystack))
        (nn (string-length needle)))
    (if (= nn 0)
        start
        (let ((limit (- nh nn)))
          (let loop ((i start))
            (cond ((> i limit) #f)
                  ((string=? (substring haystack i (+ i nn)) needle) i)
                  (else (loop (+ i 1)))))))))

(define (image-file-ext? path)
  (or (string-suffix-ci? path ".png")
      (string-suffix-ci? path ".jpg")
      (string-suffix-ci? path ".jpeg")
      (string-suffix-ci? path ".gif")
      (string-suffix-ci? path ".svg")))

(define (image-strip-md-title target)
  (let ((n (string-length target)))
    (let loop ((i 0))
      (cond ((>= i n) target)
            ((char-whitespace? (string-ref target i)) (substring target 0 i))
            (else (loop (+ i 1)))))))

(define (image-extract-org-link line start)
  (let ((open (image-string-find line "[[" start)))
    (if (not open)
        #f
        (let ((close (image-string-find line "]]" (+ open 2))))
          (if (not close)
              #f
              (let* ((inner (substring line (+ open 2) close))
                     (sep (image-string-find inner "][" 0))
                     (raw (if sep (substring inner 0 sep) inner))
                     (trimmed (string-trim raw))
                     (target (if (string-starts-with? trimmed "file:")
                                 (substring trimmed 5 (string-length trimmed))
                                 trimmed)))
                (if (image-file-ext? target)
                    target
                    (image-extract-org-link line (+ close 2)))))))))

(define (image-extract-md-link line start)
  (let ((open (image-string-find line "![" start)))
    (if (not open)
        #f
        (let ((mid (image-string-find line "](" (+ open 2))))
          (if (not mid)
              #f
              (let ((close (image-string-find line ")" (+ mid 2))))
                (if (not close)
                    #f
                    (let* ((raw (string-trim (substring line (+ mid 2) close)))
                           (target
                            (cond
                             ((string-starts-with? raw "<")
                              (let ((end-ang (image-string-find raw ">" 1)))
                                (if end-ang (substring raw 1 end-ang) raw)))
                             ((image-file-ext? raw) raw)
                             (else (image-strip-md-title raw)))))
                      (if (image-file-ext? target)
                          target
                          (image-extract-md-link line (+ close 1)))))))))))

(define (image-extract-link-from-line line)
  (or (image-extract-org-link line 0)
      (image-extract-md-link line 0)))

(define (image-current-line-text)
  (editor-buffer-line (car (editor-point-line-col))))

(define (image-resolve-path target)
  (let ((buf-path (editor-buffer-path)))
    (if (or (= (string-length target) 0)
            (string-starts-with? target "/")
            (string-starts-with? target "~")
            (image-string-find target "://" 0)
            (= (string-length buf-path) 0))
        target
        (let* ((dir (editor-path-dir buf-path))
               (nd (string-length dir)))
          (cond ((or (= nd 0) (string=? dir ".")) target)
                ((char=? (string-ref dir (- nd 1)) #\/) (string-append dir target))
                (else (string-append dir "/" target)))))))

(define (image-preview-close!)
  (set! image-preview-active #f)
  (editor-float-close!)
  (editor-message! ""))

(define-command 'image-preview-close "Close the floating image preview."
  (lambda () (image-preview-close!)))

(define (image-preview-handle-key key)
  (if (or (string=? key "q") (string=? key "ESC") (string=? key "C-g"))
      (image-preview-close!)
      #f))

(register-special-handler!
 'image-preview
 (lambda () (and image-preview-active (editor-float-visible?)))
 image-preview-handle-key)

(define-command 'image-preview-at-point "Open a floating preview for the image link on the current line."
  (lambda ()
    (let* ((line (image-current-line-text))
           (link (image-extract-link-from-line line)))
      (if (not link)
          (editor-message! "No image link on current line")
          (let ((resolved (image-resolve-path link)))
            (editor-float-open-image!
             resolved
             (list (cons 'title (editor-path-base resolved))))
            (set! image-preview-active #t)
            (editor-message! (string-append "Preview: " resolved)))))))

(global-set-key! "C-c v t" 'inline-images-toggle)
(global-set-key! "C-c v p" 'image-preview-at-point)
