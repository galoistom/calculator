;; stdlib/editor/video.scm — Video major mode, keybindings, and floating video popup.

;; Register display name for video-mode in the mode-line table.
(set! editor-mode-display-names
      (cons (cons "video-mode" "Video") editor-mode-display-names))

;; ---------------------------------------------------------------------------
;; Video-mode commands & keymap
;; ---------------------------------------------------------------------------

(define-command 'video-mode "Enable Video major mode."
  (lambda ()
    (set-editor-mode! 'video-mode)
    (editor-message! "Enabled video-mode")))

(define-command 'video-toggle-pause "Toggle pause/play in the active video (SPC / p)."
  (lambda ()
    (let ((paused (editor-video-toggle-pause!)))
      (editor-message! (if paused "Video: Paused" "Video: Playing")))))

(define-command 'video-seek-backward "Seek backward 5 seconds in the active video (LEFT / h)."
  (lambda ()
    (editor-video-seek! -5)
    (editor-message! "Video: -5s")))

(define-command 'video-seek-forward "Seek forward 5 seconds in the active video (RIGHT / l)."
  (lambda ()
    (editor-video-seek! 5)
    (editor-message! "Video: +5s")))

(define-command 'video-volume-up "Increase video volume by 5 (UP / +)."
  (lambda ()
    (let* ((info (editor-video-info))
           (cur (alist-get info 'volume))
           (base (if (number? cur) cur 0))
           (raw (+ base 5))
           (next (if (< raw 0) 0 raw)))
      (editor-video-set-volume! next)
      (editor-message! (string-append "Volume: " (number->string next))))))

(define-command 'video-volume-down "Decrease video volume by 5 (DOWN / -)."
  (lambda ()
    (let* ((info (editor-video-info))
           (cur (alist-get info 'volume))
           (base (if (number? cur) cur 0))
           (raw (- base 5))
           (next (if (< raw 0) 0 raw)))
      (editor-video-set-volume! next)
      (editor-message! (string-append "Volume: " (number->string next))))))

(define-command 'video-speed-up "Increase video playback speed by 0.25x (])."
  (lambda ()
    (let* ((info (editor-video-info))
           (cur (alist-get info 'speed))
           (base (if (and (number? cur) (> cur 0)) cur 1.0))
           (next (+ base 0.25)))
      (editor-video-set-speed! next)
      (editor-message! (string-append "Speed: " (number->string next) "x")))))

(define-command 'video-speed-down "Decrease video playback speed by 0.25x ([)."
  (lambda ()
    (let* ((info (editor-video-info))
           (cur (alist-get info 'speed))
           (base (if (and (number? cur) (> cur 0)) cur 1.0))
           (raw (- base 0.25))
           (next (if (< raw 0.25) 0.25 raw)))
      (editor-video-set-speed! next)
      (editor-message! (string-append "Speed: " (number->string next) "x")))))

(define-command 'video-quit "Stop video playback and close the current video buffer (q)."
  (lambda ()
    (let ((name (editor-buffer-name)))
      (editor-video-stop!)
      (editor-kill-buffer! name)
      (editor-init-mode!)
      (editor-message! (string-append "Stopped " name)))))

(mode-set-key! 'video-mode "SPC" 'video-toggle-pause)
(mode-set-key! 'video-mode "p" 'video-toggle-pause)
(mode-set-key! 'video-mode "LEFT" 'video-seek-backward)
(mode-set-key! 'video-mode "h" 'video-seek-backward)
(mode-set-key! 'video-mode "RIGHT" 'video-seek-forward)
(mode-set-key! 'video-mode "l" 'video-seek-forward)
(mode-set-key! 'video-mode "UP" 'video-volume-up)
(mode-set-key! 'video-mode "+" 'video-volume-up)
(mode-set-key! 'video-mode "DOWN" 'video-volume-down)
(mode-set-key! 'video-mode "-" 'video-volume-down)
(mode-set-key! 'video-mode "]" 'video-speed-up)
(mode-set-key! 'video-mode "[" 'video-speed-down)
(mode-set-key! 'video-mode "q" 'video-quit)

;; ---------------------------------------------------------------------------
;; Floating video popup (C-c v v)
;; ---------------------------------------------------------------------------

(define video-popup-active #f)

(define (video-popup-quit!)
  (set! video-popup-active #f)
  (editor-float-close!)
  (editor-video-stop!)
  (editor-message! ""))

(define-command 'video-popup-quit "Close the floating video popup and stop playback."
  (lambda () (video-popup-quit!)))

(define (video-popup-handle-key key)
  (cond
   ((or (string=? key "q") (string=? key "ESC") (string=? key "C-g"))
    (video-popup-quit!))
   ((or (string=? key "SPC") (string=? key "p"))
    (call-command 'video-toggle-pause))
   ((or (string=? key "LEFT") (string=? key "h"))
    (call-command 'video-seek-backward))
   ((or (string=? key "RIGHT") (string=? key "l"))
    (call-command 'video-seek-forward))
   ((or (string=? key "UP") (string=? key "+"))
    (call-command 'video-volume-up))
   ((or (string=? key "DOWN") (string=? key "-"))
    (call-command 'video-volume-down))
   ((string=? key "]")
    (call-command 'video-speed-up))
   ((string=? key "[")
    (call-command 'video-speed-down))
   (else #f)))

(register-special-handler!
 'video-popup
 (lambda () (and video-popup-active (editor-float-visible?)))
 video-popup-handle-key)

(define (video-open-popup-path! path)
  (let ((trimmed (string-trim path)))
    (if (= (string-length trimmed) 0)
        (editor-message! "No video path given")
        (begin
          (editor-float-open-video!
           trimmed
           (list (cons 'title (editor-path-base trimmed))))
          (editor-video-play! trimmed)
          (set! video-popup-active #t)
          (editor-message! (string-append "Video: " trimmed))))))

(define-command 'video-open-popup "Open a floating video popup for a video file."
  (lambda ()
    (simple-minibuffer-start!
     "Video file: " "" 'video-file
     (lambda (input)
       (video-open-popup-path! input)))))

(global-set-key! "C-c v v" 'video-open-popup)
