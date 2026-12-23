;; stdlib/editor/project.scm — Project-level fuzzy file finder, grep, and root navigation
;; (C-x p f, C-x p g, C-x p d).

(define project-cached-files null)

(define-command 'project-find-file "Fuzzy-find a file in the current project root (C-x p f)."
  (lambda ()
    (let ((root (project-root)))
      (set! project-cached-files (project-files))
      (ido-start!
       (string-append "Project file (" root "): ")
       (lambda () project-cached-files)
       (lambda (chosen)
         (let ((trimmed (string-trim chosen)))
           (if (= (string-length trimmed) 0)
               (editor-message! "Cancelled")
               (begin
                 (project-open-file! trimmed)
                 (editor-message! (string-append "Opened " trimmed))))))
       (list (cons 'category 'project-file))))))

(define-command 'project-grep "Search text across files in the current project root (C-x p g)."
  (lambda ()
    (simple-minibuffer-start!
     "Project grep: " "" 'project-grep
     (lambda (query)
       (let ((trimmed (string-trim query)))
         (if (= (string-length trimmed) 0)
             (editor-message! "Cancelled")
             (let ((count (project-grep! trimmed)))
               (editor-message!
                (string-append "Project grep: "
                               (number->string count)
                               (if (= count 1) " match" " matches")
                               " for \"" trimmed "\"")))))))))

(define-command 'project-dired "Open Dired at the current project root (C-x p d)."
  (lambda ()
    (let ((root (project-root)))
      (dired-open-dir! root)
      (editor-message! (string-append "Project root: " root)))))

(global-set-key! "C-x p f" 'project-find-file)
(global-set-key! "C-x p g" 'project-grep)
(global-set-key! "C-x p d" 'project-dired)
