package editor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsSVGFile(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"formula.svg", true},
		{"FORMULA.SVG", true},
		{"/tmp/dir/chart.Svg", true},
		{" /tmp/x.svg ", true},
		{"photo.png", false},
		{"formula.svg.png", false},
		{"readme.md", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsSVGFile(tc.path); got != tc.want {
			t.Errorf("IsSVGFile(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestDecodeSVGConfig(t *testing.T) {
	cases := []struct {
		name    string
		svg     string
		wantW   int
		wantH   int
		wantErr bool
	}{
		{
			name:  "explicit_px",
			svg:   `<svg xmlns="http://www.w3.org/2000/svg" width="120px" height="45px" viewBox="0 0 120 45"></svg>`,
			wantW: 120,
			wantH: 45,
		},
		{
			name:  "xml_decl_and_viewbox_only",
			svg:   "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<!-- comment -->\n<svg xmlns=\"http://www.w3.org/2000/svg\" viewBox=\"0, -750, 200, 80\"></svg>",
			wantW: 200,
			wantH: 80,
		},
		{
			name:  "mathjax_ex_units",
			svg:   `<svg style="vertical-align: -0.566ex;" xmlns="http://www.w3.org/2000/svg" width="6.224ex" height="2.343ex" viewBox="0 -750 2751.2 1035.7"><g fill="currentColor"></g></svg>`,
			wantW: 38,
			wantH: 15,
		},
		{
			name:  "pt_units",
			svg:   `<svg xmlns="http://www.w3.org/2000/svg" width="72pt" height="36pt"></svg>`,
			wantW: 96,
			wantH: 48,
		},
		{
			name:  "percentage_falls_back_to_viewbox",
			svg:   `<svg xmlns="http://www.w3.org/2000/svg" width="100%" height="50" viewBox="0 0 200 100"></svg>`,
			wantW: 100,
			wantH: 50,
		},
		{
			name:  "utf8_bom_and_namespace",
			svg:   "\xef\xbb\xbf<svg:svg xmlns:svg=\"http://www.w3.org/2000/svg\" width=\"2in\" height=\"1in\"></svg:svg>",
			wantW: 192,
			wantH: 96,
		},
		{
			name:    "missing_dims",
			svg:     `<svg xmlns="http://www.w3.org/2000/svg"><rect width="10" height="10"/></svg>`,
			wantErr: true,
		},
		{
			name:    "non_svg_root",
			svg:     `<html><body>hi</body></html>`,
			wantErr: true,
		},
		{
			name:    "empty",
			svg:     ``,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := DecodeSVGConfig(strings.NewReader(tc.svg))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %+v", cfg)
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodeSVGConfig failed: %v", err)
			}
			if cfg.Width != tc.wantW || cfg.Height != tc.wantH {
				t.Fatalf("got %dx%d, want %dx%d", cfg.Width, cfg.Height, tc.wantW, tc.wantH)
			}
		})
	}
}

func TestDecodeSVGConfigFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.svg")
	if err := os.WriteFile(path, []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="64" height="32"></svg>`), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := DecodeSVGConfigFile(path)
	if err != nil {
		t.Fatalf("DecodeSVGConfigFile: %v", err)
	}
	if cfg.Width != 64 || cfg.Height != 32 {
		t.Fatalf("got %dx%d, want 64x32", cfg.Width, cfg.Height)
	}
}
