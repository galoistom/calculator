package editor

import (
	"path/filepath"
	"strings"
)

// IsImageFile reports whether path has a supported image file extension
// (case-insensitive .png, .jpg, .jpeg, .gif, .svg).
func IsImageFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".svg":
		return true
	default:
		return false
	}
}

// ImageViewState holds pan/zoom and source dimensions for a standalone image-mode buffer.
type ImageViewState struct {
	Path      string
	Zoom      float64
	PanX      float64
	PanY      float64
	ImgWidth  int
	ImgHeight int
}

// InlineImage describes an image embedded below a logical buffer line.
type InlineImage struct {
	Line int
	Path string
	Rows int
}

func (img InlineImage) effectiveRows() int {
	if img.Rows <= 0 {
		return 8
	}
	return img.Rows
}

// ImagePlacement describes a rendered image rectangle in terminal cell coordinates
// for GUI/graphical backends to overlay onto the cell grid.
type ImagePlacement struct {
	Path     string
	CellX    int
	CellY    int
	CellW    int
	CellH    int
	Zoom     float64 // 0 or <=0 means 1.0 (fit)
	PanX     float64 // pan offset in cell units (e.g., +1 shifts image right by 1 cell)
	PanY     float64 // pan offset in cell units
	ClipX    int
	ClipY    int
	ClipW    int
	ClipH    int
	IsInline bool

	// Optional pixel-accurate formula / conceal placement fields.
	// Zero-valued preserves existing image-mode, float preview, and below-line InlineImage behavior.
	PixelW   int     // target pixel width (>0 when ExactFit is true)
	PixelH   int     // target pixel height (>0 when ExactFit is true)
	OffsetX  int     // horizontal pixel adjustment relative to placement origin
	OffsetY  int     // vertical pixel adjustment relative to placement origin
	Baseline float64 // optional vertical ascent/baseline ratio (0..1; <=0 vertically centers)
	Centered bool    // horizontally center image inside target cell rect (CellX..CellX+CellW)
	ExactFit bool    // render at PixelW x PixelH (fit down only if > targetRect; never upscale)
}

// extractInlineImageLink scans a single line for an Org or Markdown image link
// and returns the raw target path if found.
func extractInlineImageLink(line string) (string, bool) {
	// 1. Org-mode links: [[file:PATH]], [[PATH]], [[file:PATH][desc]], [[PATH][desc]]
	search := line
	for {
		idx := strings.Index(search, "[[")
		if idx < 0 {
			break
		}
		rest := search[idx+2:]
		end := strings.Index(rest, "]]")
		if end < 0 {
			break
		}
		inner := rest[:end]
		target := inner
		if sep := strings.Index(inner, "]["); sep >= 0 {
			target = inner[:sep]
		}
		target = strings.TrimSpace(target)
		if strings.HasPrefix(target, "file:") {
			target = strings.TrimPrefix(target, "file:")
		}
		if IsImageFile(target) {
			return target, true
		}
		search = rest[end+2:]
	}

	// 2. Markdown image links: ![alt](PATH) or ![alt](PATH "title") or ![alt](<PATH>)
	search = line
	for {
		idx := strings.Index(search, "![")
		if idx < 0 {
			break
		}
		rest := search[idx+2:]
		mid := strings.Index(rest, "](")
		if mid < 0 {
			break
		}
		after := rest[mid+2:]
		end := strings.IndexByte(after, ')')
		if end < 0 {
			break
		}
		target := strings.TrimSpace(after[:end])
		if strings.HasPrefix(target, "<") {
			if closeAngle := strings.IndexByte(target, '>'); closeAngle > 0 {
				target = target[1:closeAngle]
			}
		} else if !IsImageFile(target) {
			// Strip optional Markdown title after whitespace, e.g. ![alt](img.png "title").
			if sp := strings.IndexAny(target, " \t"); sp > 0 {
				target = target[:sp]
			}
		}
		if IsImageFile(target) {
			return target, true
		}
		search = after[end+1:]
	}

	return "", false
}
