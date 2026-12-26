//go:build !js || !wasm

package editor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const svgRasterTimeout = 10 * time.Second

// Package-level hooks for binary discovery (overridable in tests).
var (
	lookupRsvgConvert = findRsvgConvert
	lookupMagick      = findMagick
)

func findRsvgConvert() (string, error) {
	const systemPath = "/usr/bin/rsvg-convert"
	if info, err := os.Stat(systemPath); err == nil && !info.IsDir() {
		return systemPath, nil
	}
	return exec.LookPath("rsvg-convert")
}

func findMagick() (string, error) {
	if p, err := exec.LookPath("magick"); err == nil {
		return p, nil
	}
	const systemPath = "/usr/bin/magick"
	if info, err := os.Stat(systemPath); err == nil && !info.IsDir() {
		return systemPath, nil
	}
	return "", exec.ErrNotFound
}

// RasterizeSVGBytes rasterizes raw SVG bytes into outPNGPath as a transparent PNG.
// If fgHex is non-empty (e.g. "#f8f8f2"), SVG currentColor resolves to fgHex.
// If targetW and/or targetH are > 0, output is fitted preserving aspect ratio;
// if both are <= 0, the SVG's intrinsic dimensions are used.
func RasterizeSVGBytes(svgData []byte, outPNGPath string, targetW, targetH int, fgHex string) (width int, height int, err error) {
	if len(svgData) == 0 {
		return 0, 0, errors.New("editor: empty svg data")
	}
	return rasterizeSVG("", svgData, outPNGPath, targetW, targetH, fgHex)
}

// RasterizeSVGToPNG rasterizes the SVG file at svgPath into outPNGPath as a transparent PNG.
// If fgHex is non-empty (e.g. "#f8f8f2"), SVG currentColor resolves to fgHex.
// If targetW and/or targetH are > 0, output is fitted preserving aspect ratio;
// if both are <= 0, the SVG's intrinsic dimensions are used.
func RasterizeSVGToPNG(svgPath, outPNGPath string, targetW, targetH int, fgHex string) (width int, height int, err error) {
	if strings.TrimSpace(svgPath) == "" {
		return 0, 0, errors.New("editor: empty svg path")
	}
	return rasterizeSVG(svgPath, nil, outPNGPath, targetW, targetH, fgHex)
}

func rasterizeSVG(svgPath string, svgData []byte, outPNGPath string, targetW, targetH int, fgHex string) (int, int, error) {
	if strings.TrimSpace(outPNGPath) == "" {
		return 0, 0, errors.New("editor: empty output png path")
	}
	normFG, err := normalizeHexColor(fgHex)
	if err != nil {
		return 0, 0, err
	}

	outDir := filepath.Dir(outPNGPath)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return 0, 0, fmt.Errorf("editor: create output dir: %w", err)
	}

	inputPath := svgPath
	if inputPath == "" {
		tmpIn, err := os.CreateTemp("", "calc-svg-*.svg")
		if err != nil {
			return 0, 0, fmt.Errorf("editor: create temp svg: %w", err)
		}
		inputPath = tmpIn.Name()
		_, writeErr := tmpIn.Write(svgData)
		closeErr := tmpIn.Close()
		defer os.Remove(inputPath)
		if writeErr != nil {
			return 0, 0, fmt.Errorf("editor: write temp svg: %w", writeErr)
		}
		if closeErr != nil {
			return 0, 0, fmt.Errorf("editor: close temp svg: %w", closeErr)
		}
	}

	tmpOut, err := os.CreateTemp(outDir, ".calc-svg-*.png")
	if err != nil {
		return 0, 0, fmt.Errorf("editor: create temp png: %w", err)
	}
	tmpOutPath := tmpOut.Name()
	_ = tmpOut.Close()
	cleanupTmpOut := true
	defer func() {
		if cleanupTmpOut {
			_ = os.Remove(tmpOutPath)
		}
	}()

	var errs []string
	rendered := false

	if rsvgBin, err := lookupRsvgConvert(); err == nil && rsvgBin != "" {
		if err := runRsvgConvert(rsvgBin, inputPath, tmpOutPath, targetW, targetH, normFG); err == nil {
			rendered = true
		} else {
			errs = append(errs, err.Error())
		}
	} else if err != nil {
		errs = append(errs, "rsvg-convert: "+err.Error())
	}

	if !rendered {
		if magickBin, err := lookupMagick(); err == nil && magickBin != "" {
			if err := runMagickSVG(magickBin, inputPath, svgData, tmpOutPath, targetW, targetH, normFG); err == nil {
				rendered = true
			} else {
				errs = append(errs, err.Error())
			}
		} else if err != nil {
			errs = append(errs, "magick: "+err.Error())
		}
	}

	if !rendered {
		return 0, 0, fmt.Errorf("editor: svg rasterization failed (%s)", strings.Join(errs, "; "))
	}

	f, err := os.Open(tmpOutPath)
	if err != nil {
		return 0, 0, fmt.Errorf("editor: open rasterized png: %w", err)
	}
	cfg, err := png.DecodeConfig(f)
	_ = f.Close()
	if err != nil {
		return 0, 0, fmt.Errorf("editor: decode rasterized png dimensions: %w", err)
	}

	if err := os.Rename(tmpOutPath, outPNGPath); err != nil {
		return 0, 0, fmt.Errorf("editor: finalize png %q: %w", outPNGPath, err)
	}
	cleanupTmpOut = false
	return cfg.Width, cfg.Height, nil
}

func runRsvgConvert(bin, svgPath, outPNGPath string, targetW, targetH int, fgHex string) error {
	args := []string{"-b", "none"}
	if fgHex != "" {
		cssFile, err := os.CreateTemp("", "calc-svg-*.css")
		if err != nil {
			return fmt.Errorf("rsvg-convert css: %w", err)
		}
		cssPath := cssFile.Name()
		_, writeErr := fmt.Fprintf(cssFile, ":root, svg { color: %s !important; }\n", fgHex)
		closeErr := cssFile.Close()
		defer os.Remove(cssPath)
		if writeErr != nil {
			return fmt.Errorf("rsvg-convert write css: %w", writeErr)
		}
		if closeErr != nil {
			return fmt.Errorf("rsvg-convert close css: %w", closeErr)
		}
		args = append(args, "-s", cssPath)
	}

	if targetW > 0 && targetH > 0 {
		args = append(args, "-w", strconv.Itoa(targetW), "-h", strconv.Itoa(targetH), "-a")
	} else if targetW > 0 {
		args = append(args, "-w", strconv.Itoa(targetW))
	} else if targetH > 0 {
		args = append(args, "-h", strconv.Itoa(targetH))
	}
	args = append(args, "-o", outPNGPath, svgPath)

	ctx, cancel := context.WithTimeout(context.Background(), svgRasterTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("rsvg-convert: %w: %s", err, msg)
		}
		return fmt.Errorf("rsvg-convert: %w", err)
	}
	return nil
}

func runMagickSVG(bin, svgPath string, rawSVG []byte, outPNGPath string, targetW, targetH int, fgHex string) error {
	inPath := svgPath
	var raw []byte
	if len(rawSVG) > 0 {
		raw = rawSVG
	} else if fgHex != "" || targetW > 0 || targetH > 0 {
		if b, err := os.ReadFile(svgPath); err == nil {
			raw = b
		}
	}

	if fgHex != "" && len(raw) > 0 {
		patched := replaceCurrentColorCaseInsensitive(raw, fgHex)
		tmpIn, err := os.CreateTemp("", "calc-magick-*.svg")
		if err != nil {
			return fmt.Errorf("magick temp svg: %w", err)
		}
		inPath = tmpIn.Name()
		_, writeErr := tmpIn.Write(patched)
		closeErr := tmpIn.Close()
		defer os.Remove(inPath)
		if writeErr != nil {
			return fmt.Errorf("magick write temp svg: %w", writeErr)
		}
		if closeErr != nil {
			return fmt.Errorf("magick close temp svg: %w", closeErr)
		}
	}

	args := []string{"-background", "none"}
	if (targetW > 0 || targetH > 0) && len(raw) > 0 {
		if cfg, err := DecodeSVGConfigBytes(raw); err == nil && cfg.Width > 0 && cfg.Height > 0 {
			scale := 1.0
			if targetW > 0 {
				if sw := float64(targetW) / float64(cfg.Width); sw > scale {
					scale = sw
				}
			}
			if targetH > 0 {
				if sh := float64(targetH) / float64(cfg.Height); sh > scale {
					scale = sh
				}
			}
			density := int(math.Ceil(96.0 * scale))
			if density < 96 {
				density = 96
			} else if density > 1200 {
				density = 1200
			}
			args = append(args, "-density", strconv.Itoa(density))
		}
	}

	args = append(args, inPath)
	switch {
	case targetW > 0 && targetH > 0:
		args = append(args, "-resize", fmt.Sprintf("%dx%d", targetW, targetH))
	case targetW > 0:
		args = append(args, "-resize", fmt.Sprintf("%dx", targetW))
	case targetH > 0:
		args = append(args, "-resize", fmt.Sprintf("x%d", targetH))
	}
	args = append(args, "PNG32:"+outPNGPath)

	ctx, cancel := context.WithTimeout(context.Background(), svgRasterTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return fmt.Errorf("magick: %w: %s", err, msg)
		}
		return fmt.Errorf("magick: %w", err)
	}
	return nil
}

func normalizeHexColor(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	hex := strings.TrimPrefix(s, "#")
	if len(hex) != 3 && len(hex) != 6 {
		return "", fmt.Errorf("editor: invalid foreground color %q", raw)
	}
	for i := 0; i < len(hex); i++ {
		c := hex[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return "", fmt.Errorf("editor: invalid foreground color %q", raw)
		}
	}
	if len(hex) == 3 {
		hex = string([]byte{hex[0], hex[0], hex[1], hex[1], hex[2], hex[2]})
	}
	return "#" + strings.ToLower(hex), nil
}

func replaceCurrentColorCaseInsensitive(data []byte, replacement string) []byte {
	const needle = "currentcolor"
	lower := bytes.ToLower(data)
	var out bytes.Buffer
	pos := 0
	for {
		idx := bytes.Index(lower[pos:], []byte(needle))
		if idx < 0 {
			if pos == 0 {
				return data
			}
			out.Write(data[pos:])
			return out.Bytes()
		}
		out.Write(data[pos : pos+idx])
		out.WriteString(replacement)
		pos += idx + len(needle)
	}
}
