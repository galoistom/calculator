package editorapp

import (
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"calculator/editor"
	"calculator/internal/scheme"
)

func writeTestPNG(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
	}
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{R: 100, G: 150, B: 200, A: 255})
		}
	}
	f, err := os.Create(p)
	if err != nil {
		t.Fatalf("create %s: %v", p, err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatalf("encode png %s: %v", p, err)
	}
	return p
}

func TestEditorFloatImageExtensions(t *testing.T) {
	app := newTestEditorApp(t, "*scratch*", "hello")
	sess := app.Session()

	// editor-float-open! with 'image and 'image-zoom opts
	evalFloatExpr(t, app, `(editor-float-open! '("caption") (list (cons 'image "/tmp/pic.png") (cons 'image-zoom 1.5) (cons 'title "Pic")))`)
	fw := sess.GetFloat()
	if fw == nil {
		t.Fatalf("expected active float")
	}
	if fw.ImagePath != "/tmp/pic.png" {
		t.Fatalf("ImagePath = %q, want /tmp/pic.png", fw.ImagePath)
	}
	if math.Abs(fw.ImageZoom-1.5) > 1e-6 {
		t.Fatalf("ImageZoom = %v, want 1.5", fw.ImageZoom)
	}
	if fw.Title != "Pic" {
		t.Fatalf("Title = %q, want Pic", fw.Title)
	}

	// editor-float-open-image! defaults
	evalFloatExpr(t, app, `(editor-float-open-image! "/tmp/preview.jpg")`)
	fw = sess.GetFloat()
	if fw == nil {
		t.Fatalf("expected active float from editor-float-open-image!")
	}
	if fw.ImagePath != "/tmp/preview.jpg" {
		t.Fatalf("ImagePath = %q, want /tmp/preview.jpg", fw.ImagePath)
	}
	if fw.Anchor != editor.FloatAnchorCursor || !fw.Border || !fw.AutoCursor {
		t.Fatalf("unexpected defaults: anchor=%v border=%v autoCursor=%v", fw.Anchor, fw.Border, fw.AutoCursor)
	}

	// editor-float-open-image! with explicit row/col disables AutoCursor
	evalFloatExpr(t, app, `(editor-float-open-image! "/tmp/a.gif" (list (cons 'row 3) (cons 'col 5) (cons 'image-zoom 2)))`)
	fw = sess.GetFloat()
	if fw == nil || fw.AutoCursor || fw.Row != 3 || fw.Col != 5 || math.Abs(fw.ImageZoom-2.0) > 1e-6 {
		t.Fatalf("unexpected custom float image: %+v", fw)
	}

	// Invalid arg checks
	evalFloatExpectErr(t, app, `(editor-float-open! '() (list (cons 'image 123)))`)
	evalFloatExpectErr(t, app, `(editor-float-open! '() (list (cons 'image-zoom "bad")))`)
	evalFloatExpectErr(t, app, `(editor-float-open-image!)`)
	evalFloatExpectErr(t, app, `(editor-float-open-image! 42)`)
	evalFloatExpectErr(t, app, `(editor-float-open-image! "/tmp/a.png" (list (cons 'unknown 1)))`)
}

func TestEditorImageModeAndPrimitives(t *testing.T) {
	dir := t.TempDir()
	pngPath := writeTestPNG(t, dir, "sample.png", 32, 16)

	app := newTestEditorApp(t, "*scratch*", "hello")
	sess := app.Session()

	// Text buffer: not an image buffer
	if got := evalFloatExpr(t, app, `(editor-image-buffer?)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("editor-image-buffer? on text = %v, want #f", got)
	}
	if got := evalFloatExpr(t, app, `(editor-image-info)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("editor-image-info on text = %v, want #f", got)
	}

	// Open real PNG file and initialize mode
	evalFloatExpr(t, app, `(begin (editor-open-file! "`+filepath.ToSlash(pngPath)+`") (editor-init-mode!))`)

	if got := evalFloatExpr(t, app, `(editor-image-buffer?)`); !editorExprEqual(got, scheme.Boolean(true)) {
		t.Fatalf("editor-image-buffer? on PNG = %v, want #t", got)
	}
	if got := evalFloatExpr(t, app, `editor-current-mode`); !editorExprEqual(got, scheme.NewSymbol("image-mode")) {
		t.Fatalf("editor-current-mode = %v, want image-mode", got)
	}
	if got := evalFloatExpr(t, app, `(alist-get (editor-image-info) 'width)`); !editorExprEqual(got, scheme.Integer(32)) {
		t.Fatalf("image width = %v, want 32", got)
	}
	if got := evalFloatExpr(t, app, `(alist-get (editor-image-info) 'height)`); !editorExprEqual(got, scheme.Integer(16)) {
		t.Fatalf("image height = %v, want 16", got)
	}

	// Direct primitives: zoom, pan, reset
	evalFloatExpr(t, app, `(editor-image-zoom! 2.0)`)
	buf := sess.ActiveBuffer()
	if buf == nil || buf.ImageView == nil || math.Abs(buf.ImageView.Zoom-2.0) > 1e-6 {
		t.Fatalf("expected Zoom=2.0, got %+v", buf.ImageView)
	}
	evalFloatExpr(t, app, `(editor-image-pan! 3.5 -1.5)`)
	if math.Abs(buf.ImageView.PanX-3.5) > 1e-6 || math.Abs(buf.ImageView.PanY-(-1.5)) > 1e-6 {
		t.Fatalf("expected Pan=(3.5,-1.5), got (%v,%v)", buf.ImageView.PanX, buf.ImageView.PanY)
	}
	evalFloatExpr(t, app, `(editor-image-reset!)`)
	if math.Abs(buf.ImageView.Zoom-1.0) > 1e-6 || buf.ImageView.PanX != 0 || buf.ImageView.PanY != 0 {
		t.Fatalf("expected reset to (1.0, 0, 0), got %+v", buf.ImageView)
	}

	// Keybindings in image-mode: +, =, -, 0, h/l/k/j, LEFT/RIGHT/UP/DOWN, q
	sendKeys(app, "+")
	if math.Abs(buf.ImageView.Zoom-1.25) > 1e-6 {
		t.Fatalf("after '+': Zoom = %v, want 1.25", buf.ImageView.Zoom)
	}
	sendKeys(app, "=")
	if math.Abs(buf.ImageView.Zoom-1.5625) > 1e-6 {
		t.Fatalf("after '=': Zoom = %v, want 1.5625", buf.ImageView.Zoom)
	}
	sendKeys(app, "-")
	if math.Abs(buf.ImageView.Zoom-1.25) > 1e-6 {
		t.Fatalf("after '-': Zoom = %v, want 1.25", buf.ImageView.Zoom)
	}
	sendKeys(app, "l")
	sendKeys(app, "RIGHT")
	sendKeys(app, "h")
	if math.Abs(buf.ImageView.PanX-2.0) > 1e-6 {
		t.Fatalf("after l/RIGHT/h: PanX = %v, want 2.0", buf.ImageView.PanX)
	}
	sendKeys(app, "j")
	sendKeys(app, "DOWN")
	sendKeys(app, "k")
	if math.Abs(buf.ImageView.PanY-1.0) > 1e-6 {
		t.Fatalf("after j/DOWN/k: PanY = %v, want 1.0", buf.ImageView.PanY)
	}
	sendKeys(app, "0")
	if math.Abs(buf.ImageView.Zoom-1.0) > 1e-6 || buf.ImageView.PanX != 0 || buf.ImageView.PanY != 0 {
		t.Fatalf("after '0': expected reset, got %+v", buf.ImageView)
	}

	// 'q' kills the image buffer and returns to *scratch*
	sendKeys(app, "q")
	if sess.ActiveBuffer().Name() != "*scratch*" {
		t.Fatalf("after 'q': active buffer = %q, want *scratch*", sess.ActiveBuffer().Name())
	}

	// Invalid args
	evalFloatExpectErr(t, app, `(editor-image-zoom! "bad")`)
	evalFloatExpectErr(t, app, `(editor-image-pan! 1 "bad")`)
}

func TestEditorInlineImagesAndOrgToggle(t *testing.T) {
	dir := t.TempDir()
	orgPath := filepath.Join(dir, "notes.org")
	content := "* Heading\n[[file:a.png]]\nSome text\n![b](sub/b.jpg)\n"
	if err := os.WriteFile(orgPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write org file: %v", err)
	}

	app := newTestEditorApp(t, "*scratch*", "")
	evalFloatExpr(t, app, `(begin (editor-open-file! "`+filepath.ToSlash(orgPath)+`") (editor-init-mode!))`)

	buf := app.Session().ActiveBuffer()
	if got := evalFloatExpr(t, app, `(editor-inline-images-enabled?)`); !editorExprEqual(got, scheme.Boolean(false)) {
		t.Fatalf("initial enabled? = %v, want #f", got)
	}

	// Direct set/remove/clear primitives
	evalFloatExpr(t, app, `(editor-inline-image-set! 0 "/tmp/custom.png" 5)`)
	img, ok := buf.InlineImageAt(0)
	if !ok || img.Path != "/tmp/custom.png" || img.Rows != 5 {
		t.Fatalf("InlineImageAt(0) = %+v, %v", img, ok)
	}
	evalFloatExpr(t, app, `(editor-inline-image-remove! 0)`)
	if _, ok := buf.InlineImageAt(0); ok {
		t.Fatalf("expected line 0 inline image removed")
	}
	evalFloatExpr(t, app, `(editor-inline-image-set! 0 "/tmp/custom.png")`)
	evalFloatExpr(t, app, `(editor-inline-image-clear!)`)
	if len(buf.InlineImages) != 0 {
		t.Fatalf("expected InlineImages cleared, got %d", len(buf.InlineImages))
	}

	// Enable via primitive auto-scans when empty
	evalFloatExpr(t, app, `(editor-inline-images-enable! #t)`)
	if !buf.InlineImagesEnabled || len(buf.InlineImages) != 2 {
		t.Fatalf("expected enabled with 2 scanned images, got enabled=%v len=%d", buf.InlineImagesEnabled, len(buf.InlineImages))
	}
	evalFloatExpr(t, app, `(editor-inline-images-enable! #f)`)

	// Toggle via org-mode keybinding C-c C-x C-v
	sendKeys(app, "C-c")
	sendKeys(app, "C-x")
	sendKeys(app, "C-v")
	if !buf.InlineImagesEnabled || len(buf.InlineImages) != 2 {
		t.Fatalf("after C-c C-x C-v: enabled=%v len=%d", buf.InlineImagesEnabled, len(buf.InlineImages))
	}
	if !strings.Contains(app.Session().Message(), "2 found") {
		t.Fatalf("echo message = %q, want '2 found'", app.Session().Message())
	}

	// Toggle off
	sendKeys(app, "C-c")
	sendKeys(app, "C-x")
	sendKeys(app, "C-v")
	if buf.InlineImagesEnabled {
		t.Fatalf("expected inline images disabled after second toggle")
	}
	if !strings.Contains(app.Session().Message(), "disabled") {
		t.Fatalf("echo message = %q, want 'disabled'", app.Session().Message())
	}
}

func TestEditorImagePreviewAtPoint(t *testing.T) {
	dir := t.TempDir()
	docPath := filepath.Join(dir, "readme.md")
	content := "No link here\n[[file:diagram.png]]\n![photo](pics/shot.jpg \"cap\")\n"
	if err := os.WriteFile(docPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write md file: %v", err)
	}

	app := newTestEditorApp(t, "*scratch*", "")
	sess := app.Session()
	evalFloatExpr(t, app, `(begin (editor-open-file! "`+filepath.ToSlash(docPath)+`") (editor-init-mode!))`)

	// Line 0: no link
	evalFloatExpr(t, app, `(editor-set-point! (editor-line-col->offset 0 0))`)
	evalFloatExpr(t, app, `(call-command 'image-preview-at-point)`)
	if sess.FloatVisible() {
		t.Fatalf("expected no float on line without image link")
	}

	// Line 1: Org link [[file:diagram.png]]
	evalFloatExpr(t, app, `(editor-set-point! (editor-line-col->offset 1 0))`)
	evalFloatExpr(t, app, `(call-command 'image-preview-at-point)`)
	fw := sess.GetFloat()
	if fw == nil || fw.ImagePath != filepath.Join(dir, "diagram.png") {
		t.Fatalf("Org preview ImagePath = %v, want %q", fw, filepath.Join(dir, "diagram.png"))
	}

	// 'q' closes preview via special handler
	sendKeys(app, "q")
	if sess.FloatVisible() {
		t.Fatalf("expected 'q' to close image preview")
	}

	// Line 2: Markdown link ![photo](pics/shot.jpg "cap")
	evalFloatExpr(t, app, `(editor-set-point! (editor-line-col->offset 2 0))`)
	evalFloatExpr(t, app, `(call-command 'image-preview-at-point)`)
	fw = sess.GetFloat()
	if fw == nil || fw.ImagePath != filepath.Join(dir, "pics", "shot.jpg") {
		t.Fatalf("Markdown preview ImagePath = %v, want %q", fw, filepath.Join(dir, "pics", "shot.jpg"))
	}

	// ESC closes preview via special handler
	sendKeys(app, "ESC")
	if sess.FloatVisible() {
		t.Fatalf("expected ESC to close image preview")
	}
}
