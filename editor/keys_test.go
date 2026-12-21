package editor

import (
	"reflect"
	"testing"
)

func TestDecodeKeysEmacsTable(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want []string
	}{
		{"C-f", []byte{0x06}, []string{"C-f"}},
		{"C-b", []byte{0x02}, []string{"C-b"}},
		{"C-n", []byte{0x0e}, []string{"C-n"}},
		{"C-p", []byte{0x10}, []string{"C-p"}},
		{"C-a", []byte{0x01}, []string{"C-a"}},
		{"C-e", []byte{0x05}, []string{"C-e"}},
		{"C-k", []byte{0x0b}, []string{"C-k"}},
		{"C-d", []byte{0x04}, []string{"C-d"}},
		{"C-g", []byte{0x07}, []string{"C-g"}},
		{"C-x", []byte{0x18}, []string{"C-x"}},
		{"C-SPC", []byte{0x00}, []string{"C-SPC"}},
		{"C-_", []byte{0x1f}, []string{"C-_"}},
		{"M-x", []byte{0x1b, 'x'}, []string{"M-x"}},
		{"M-:", []byte{0x1b, ':'}, []string{"M-:"}},
		{"C-M-f", []byte{0x1b, 0x06}, []string{"C-M-f"}},
		{"M-DEL", []byte{0x1b, 0x7f}, []string{"M-DEL"}},
		{"RET", []byte{0x0d}, []string{"RET"}},
		{"TAB", []byte{0x09}, []string{"TAB"}},
		{"DEL", []byte{0x7f}, []string{"DEL"}},
		{"ESC", []byte{0x1b}, []string{"ESC"}},
		{"UP", []byte("\x1b[A"), []string{"UP"}},
		{"DOWN", []byte("\x1b[B"), []string{"DOWN"}},
		{"RIGHT", []byte("\x1b[C"), []string{"RIGHT"}},
		{"LEFT", []byte("\x1b[D"), []string{"LEFT"}},
		{"SS3 arrows", []byte("\x1bOA\x1bOB\x1bOC\x1bOD"), []string{"UP", "DOWN", "RIGHT", "LEFT"}},
		{"HOME/END CSI", []byte("\x1b[H\x1b[F\x1b[1~\x1b[4~"), []string{"HOME", "END", "HOME", "END"}},
		{"PGUP/PGDN", []byte("\x1b[5~\x1b[6~"), []string{"PGUP", "PGDN"}},
		{"DELETE/S-TAB", []byte("\x1b[3~\x1b[Z"), []string{"DELETE", "S-TAB"}},
		{"Modified CSI", []byte("\x1b[1;5C\x1b[1;3D"), []string{"C-RIGHT", "M-LEFT"}},
		{"ASCII + UTF-8/CJK", []byte("a你😀"), []string{"a", "你", "😀"}},
		{"Mixed chord stream", []byte{0x18, 0x06, 0x1b, 'x', 'q', 0x0d}, []string{"C-x", "C-f", "M-x", "q", "RET"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events := DecodeKeys(tc.raw)
			got := make([]string, len(events))
			for i, ev := range events {
				got[i] = ev.Key
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DecodeKeys(%x) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestKeyDecoderStreamingSplits(t *testing.T) {
	d := NewKeyDecoder()

	// Split a CSI sequence across three Feed calls: ESC, '[', '5', '~' -> PGUP.
	if evs := d.Feed([]byte{0x1b}); len(evs) != 0 || !d.HasPending() {
		t.Fatalf("expected ESC pending, got %v pending=%v", evs, d.HasPending())
	}
	if evs := d.Feed([]byte{'['}); len(evs) != 0 || !d.HasPending() {
		t.Fatalf("expected ESC[ pending, got %v", evs)
	}
	if evs := d.Feed([]byte{'5'}); len(evs) != 0 || !d.HasPending() {
		t.Fatalf("expected ESC[5 pending, got %v", evs)
	}
	evs := d.Feed([]byte{'~'})
	if len(evs) != 1 || evs[0].Key != "PGUP" || d.HasPending() {
		t.Fatalf("expected PGUP, got %v pending=%v", evs, d.HasPending())
	}

	// Split a 3-byte UTF-8 CJK rune across Feed calls.
	runeBytes := []byte("世")
	if evs := d.Feed(runeBytes[:1]); len(evs) != 0 || !d.HasPending() {
		t.Fatalf("expected partial UTF-8 pending")
	}
	if evs := d.Feed(runeBytes[1:2]); len(evs) != 0 || !d.HasPending() {
		t.Fatalf("expected partial UTF-8 still pending")
	}
	evs = d.Feed(runeBytes[2:])
	if len(evs) != 1 || evs[0].Key != "世" || evs[0].Rune != '世' {
		t.Fatalf("expected rune 世, got %+v", evs)
	}

	// Bare ESC resolved by Flush.
	if evs := d.Feed([]byte{0x1b}); len(evs) != 0 || !d.HasPending() {
		t.Fatalf("expected bare ESC buffered")
	}
	evs = d.Flush()
	if len(evs) != 1 || evs[0].Key != "ESC" || d.HasPending() {
		t.Fatalf("expected ESC on Flush, got %+v pending=%v", evs, d.HasPending())
	}
}
