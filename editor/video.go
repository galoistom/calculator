package editor

import (
	"path/filepath"
	"strings"
)

// IsVideoFile reports whether path has a supported video file extension
// (case-insensitive .mp4, .mkv, .webm, .mov, .avi, .m4v, .flv, .wmv, .ts).
func IsVideoFile(path string) bool {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".mp4", ".mkv", ".webm", ".mov", ".avi", ".m4v", ".flv", ".wmv", ".ts":
		return true
	default:
		return false
	}
}

// VideoViewState holds metadata for a standalone video-mode buffer.
type VideoViewState struct {
	Path string
}

// VideoState describes the current playback state reported by a VideoBackend.
type VideoState struct {
	Path     string
	Paused   bool
	Position float64
	Duration float64
	Volume   float64
	Speed    float64
	Width    int
	Height   int
	Error    string
}

// VideoPlacement describes a rendered video rectangle in terminal cell coordinates
// for GUI/graphical backends to overlay onto the cell grid.
type VideoPlacement struct {
	Path    string
	CellX   int
	CellY   int
	CellW   int
	CellH   int
	ClipX   int
	ClipY   int
	ClipW   int
	ClipH   int
	IsFloat bool
}

// VideoBackend abstracts an embedded video player (such as libmpv in GUI builds).
type VideoBackend interface {
	Open(path string) error
	Close()
	TogglePause() bool
	Seek(deltaSec float64)
	SetVolume(vol float64)
	SetSpeed(speed float64)
	State() VideoState
}
