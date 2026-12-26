package editor

import (
	"bufio"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrSVGUnsupported is returned when SVG rasterization is unavailable on the current target.
var ErrSVGUnsupported = errors.New("editor: svg rasterization unavailable on this platform")

// IsSVGFile reports whether path has a case-insensitive .svg extension.
func IsSVGFile(path string) bool {
	return strings.ToLower(filepath.Ext(strings.TrimSpace(path))) == ".svg"
}

// DecodeSVGConfig parses the root <svg> element's width, height, and viewBox attributes
// and returns the intrinsic pixel dimensions as an image.Config.
func DecodeSVGConfig(r io.Reader) (image.Config, error) {
	if r == nil {
		return image.Config{}, errors.New("editor: nil svg reader")
	}
	br := bufio.NewReader(r)
	if bom, err := br.Peek(3); err == nil && len(bom) == 3 && bom[0] == 0xef && bom[1] == 0xbb && bom[2] == 0xbf {
		_, _ = br.Discard(3)
	}
	dec := xml.NewDecoder(br)
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err != nil {
			if err == io.EOF {
				return image.Config{}, errors.New("editor: missing <svg> root element")
			}
			return image.Config{}, fmt.Errorf("editor: parse svg header: %w", err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		if !strings.EqualFold(se.Name.Local, "svg") {
			return image.Config{}, fmt.Errorf("editor: expected <svg> root element, got <%s>", se.Name.Local)
		}
		w, h, err := parseSVGStartElementDims(se)
		if err != nil {
			return image.Config{}, err
		}
		return image.Config{
			ColorModel: color.NRGBAModel,
			Width:      w,
			Height:     h,
		}, nil
	}
}

// DecodeSVGConfigBytes parses SVG dimensions from raw SVG bytes.
func DecodeSVGConfigBytes(data []byte) (image.Config, error) {
	if len(data) == 0 {
		return image.Config{}, errors.New("editor: empty svg data")
	}
	return DecodeSVGConfig(bytes.NewReader(data))
}

// DecodeSVGConfigFile opens path and parses its SVG dimensions.
func DecodeSVGConfigFile(path string) (image.Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return image.Config{}, err
	}
	defer f.Close()
	return DecodeSVGConfig(f)
}

func parseSVGStartElementDims(se xml.StartElement) (int, int, error) {
	var rawW, rawH, rawVB string
	for _, attr := range se.Attr {
		switch {
		case strings.EqualFold(attr.Name.Local, "width"):
			rawW = attr.Value
		case strings.EqualFold(attr.Name.Local, "height"):
			rawH = attr.Value
		case strings.EqualFold(attr.Name.Local, "viewBox"):
			rawVB = attr.Value
		}
	}

	w, hasW := parseSVGLength(rawW)
	h, hasH := parseSVGLength(rawH)
	vbW, vbH, hasVB := parseSVGViewBox(rawVB)

	switch {
	case hasW && hasH:
		// Both explicit dimensions present.
	case hasW && hasVB:
		h = w * (vbH / vbW)
	case hasH && hasVB:
		w = h * (vbW / vbH)
	case hasVB:
		w, h = vbW, vbH
	default:
		return 0, 0, errors.New("editor: svg missing width/height/viewBox dimensions")
	}

	iw := svgFloatToPixel(w)
	ih := svgFloatToPixel(h)
	if iw <= 0 || ih <= 0 {
		return 0, 0, fmt.Errorf("editor: invalid svg dimensions %dx%d", iw, ih)
	}
	return iw, ih, nil
}

func svgFloatToPixel(v float64) int {
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	n := int(math.Ceil(v - 1e-9))
	if n < 1 {
		n = 1
	}
	return n
}

// parseSVGLength parses a CSS/SVG absolute or font-relative length into CSS pixels (96 DPI).
// Percentage values (e.g. "100%") return (0, false) so callers fall back to viewBox.
func parseSVGLength(raw string) (float64, bool) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" || strings.HasSuffix(s, "%") {
		return 0, false
	}

	scale := 1.0
	unitSuffixes := []struct {
		suffix string
		factor float64
	}{
		{"px", 1.0},
		{"pt", 96.0 / 72.0},
		{"pc", 16.0},
		{"in", 96.0},
		{"cm", 96.0 / 2.54},
		{"mm", 96.0 / 25.4},
		{"q", 96.0 / 101.6},
		{"em", 12.0},
		{"ex", 6.0},
	}
	for _, u := range unitSuffixes {
		if strings.HasSuffix(s, u.suffix) {
			s = strings.TrimSpace(strings.TrimSuffix(s, u.suffix))
			scale = u.factor
			break
		}
	}

	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		return 0, false
	}
	return v * scale, true
}

func parseSVGViewBox(raw string) (w, h float64, ok bool) {
	s := strings.ReplaceAll(strings.TrimSpace(raw), ",", " ")
	fields := strings.Fields(s)
	if len(fields) != 4 {
		return 0, 0, false
	}
	for i := 0; i < 4; i++ {
		if _, err := strconv.ParseFloat(fields[i], 64); err != nil {
			return 0, 0, false
		}
	}
	vw, errW := strconv.ParseFloat(fields[2], 64)
	vh, errH := strconv.ParseFloat(fields[3], 64)
	if errW != nil || errH != nil || math.IsNaN(vw) || math.IsNaN(vh) || math.IsInf(vw, 0) || math.IsInf(vh, 0) || vw <= 0 || vh <= 0 {
		return 0, 0, false
	}
	return vw, vh, true
}
