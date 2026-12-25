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

func TestDecodeExtendedModifierKeys(t *testing.T) {
	cases := []struct {
		name string
		raw  []byte
		want []string
	}{
		{"Shift arrows", []byte("\x1b[1;2A\x1b[1;2B\x1b[1;2D\x1b[1;2C"), []string{"S-UP", "S-DOWN", "S-LEFT", "S-RIGHT"}},
		{"Ctrl/Meta arrows", []byte("\x1b[1;5D\x1b[1;5C\x1b[1;3D\x1b[1;3C\x1b[1;3A\x1b[1;3B"), []string{"C-LEFT", "C-RIGHT", "M-LEFT", "M-RIGHT", "M-UP", "M-DOWN"}},
		{"Ctrl-Shift arrows", []byte("\x1b[1;6D\x1b[1;6C"), []string{"C-S-LEFT", "C-S-RIGHT"}},
		{"Modified Home/End/PgUp/PgDn", []byte("\x1b[1;5H\x1b[1;5F\x1b[1;2H\x1b[1;2F\x1b[5;2~\x1b[6;2~"), []string{"C-HOME", "C-END", "S-HOME", "S-END", "S-PGUP", "S-PGDN"}},
		{"Function keys F1-F12", []byte("\x1bOP\x1bOQ\x1bOR\x1bOS\x1b[15~\x1b[17~\x1b[18~\x1b[19~\x1b[20~\x1b[21~\x1b[23~\x1b[24~"), []string{"F1", "F2", "F3", "F4", "F5", "F6", "F7", "F8", "F9", "F10", "F11", "F12"}},
		{"CSI F1-F4 and modified F5", []byte("\x1b[1;2P\x1b[1;5Q\x1b[1;3R\x1b[1;2S\x1b[15;2~"), []string{"S-F1", "C-F2", "M-F3", "S-F4", "S-F5"}},
		{"CSI u keys", []byte("\x1b[32;5u\x1b[13;3u\x1b[127;3u\x1b[127;5u\x1b[8;5u\x1b[9;2u\x1b[106;3u"), []string{"C-SPC", "M-RET", "M-DEL", "C-DEL", "C-BACKSPACE", "S-TAB", "M-j"}},
		{"CSI u shifted meta punctuation", []byte("\x1b[60;4u\x1b[62;4u\x1b[37;4u\x1b[58;4u"), []string{"M-<", "M->", "M-%", "M-:"}},
		{"CSI u Kitty release ignored", []byte("\x1b[97;1:1u\x1b[97;1:3u"), []string{"a"}},
		{"xterm modifyOtherKeys", []byte("\x1b[27;5;32~\x1b[27;3;13~\x1b[27;3;127~\x1b[27;5;127~\x1b[27;5;8~\x1b[27;2;9~\x1b[27;4;60~\x1b[27;3;106~"), []string{"C-SPC", "M-RET", "M-DEL", "C-DEL", "C-BACKSPACE", "S-TAB", "M-<", "M-j"}},
		{"ESC punctuation and M-RET", []byte("\x1b<\x1b>\x1b%\x1b:\x1bj\x1b\r"), []string{"M-<", "M->", "M-%", "M-:", "M-j", "M-RET"}},
		{"CPR not mistaken for F3", []byte("\x1b[24;10R"), []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			events := DecodeKeys(tc.raw)
			got := make([]string, len(events))
			for i, ev := range events {
				got[i] = ev.Key
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("DecodeKeys(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestDecodeSGRMouse(t *testing.T) {
	// Press left button at 1-based (10, 5) => 0-based (9, 4)
	evs := DecodeKeys([]byte("\x1b[<0;10;5M"))
	if len(evs) != 1 || evs[0].Key != "MOUSE" || evs[0].Mouse == nil {
		t.Fatalf("expected MOUSE event, got %+v", evs)
	}
	m := evs[0].Mouse
	if m.Button != 0 || m.Col != 9 || m.Row != 4 || !m.Press || m.Release || m.Drag || m.WheelUp || m.WheelDown {
		t.Fatalf("unexpected press MouseEvent: %+v", m)
	}

	// Release left button at (12, 6) => (11, 5)
	evs = DecodeKeys([]byte("\x1b[<0;12;6m"))
	if len(evs) != 1 || evs[0].Mouse == nil || !evs[0].Mouse.Release || evs[0].Mouse.Col != 11 || evs[0].Mouse.Row != 5 {
		t.Fatalf("unexpected release MouseEvent: %+v", evs)
	}

	// Drag with Ctrl+Shift (32 + 16 + 4 = 52)
	evs = DecodeKeys([]byte("\x1b[<52;15;8M"))
	if len(evs) != 1 || evs[0].Mouse == nil {
		t.Fatalf("expected drag MouseEvent, got %+v", evs)
	}
	m = evs[0].Mouse
	if !m.Drag || !m.Ctrl || !m.Shift || m.Meta || m.Button != 0 || m.Col != 14 || m.Row != 7 {
		t.Fatalf("unexpected drag MouseEvent: %+v", m)
	}

	// Wheel up (64) and wheel down (65) with Meta (+8)
	evs = DecodeKeys([]byte("\x1b[<64;3;4M\x1b[<73;3;4M"))
	if len(evs) != 2 || evs[0].Mouse == nil || !evs[0].Mouse.WheelUp || evs[1].Mouse == nil || !evs[1].Mouse.WheelDown || !evs[1].Mouse.Meta {
		t.Fatalf("unexpected wheel MouseEvents: %+v", evs)
	}

	// Streaming byte-by-byte SGR mouse sequence
	d := NewKeyDecoder()
	seq := []byte("\x1b[<32;20;10M")
	for i := 0; i < len(seq)-1; i++ {
		if out := d.Feed(seq[i : i+1]); len(out) != 0 {
			t.Fatalf("unexpected early event at byte %d: %+v", i, out)
		}
	}
	out := d.Feed(seq[len(seq)-1:])
	if len(out) != 1 || out[0].Key != "MOUSE" || out[0].Mouse == nil || !out[0].Mouse.Drag || out[0].Mouse.Col != 19 || out[0].Mouse.Row != 9 {
		t.Fatalf("streaming SGR mouse failed: %+v", out)
	}
}

func TestDecodeBracketedPaste(t *testing.T) {
	// Single-shot bracketed paste with CRLF, lone CR, UTF-8, and surrounding keys.
	raw := []byte("a\x1b[200~hello\r\n世界\rnext\x1b[201~b")
	evs := DecodeKeys(raw)
	if len(evs) != 3 {
		t.Fatalf("DecodeKeys bracketed paste got %d events: %+v", len(evs), evs)
	}
	if evs[0].Key != "a" || evs[2].Key != "b" {
		t.Fatalf("unexpected surrounding keys: %+v", evs)
	}
	if evs[1].Key != "PASTE" || evs[1].Paste != "hello\n世界\nnext" {
		t.Fatalf("unexpected paste event: %+v", evs[1])
	}

	// Empty bracketed paste emits no PASTE event.
	if empty := DecodeKeys([]byte("\x1b[200~\x1b[201~")); len(empty) != 0 {
		t.Fatalf("expected empty paste to emit nothing, got %+v", empty)
	}

	// Streaming splits across start marker, payload, and end marker.
	d := NewKeyDecoder()
	chunks := [][]byte{
		[]byte("\x1b[20"),
		[]byte("0~first\x1b"),
		[]byte("[201"),
		[]byte("x\x1b["),
		[]byte("201~z"),
	}
	var collected []KeyEvent
	for i, ch := range chunks {
		collected = append(collected, d.Feed(ch)...)
		if i < len(chunks)-1 && d.HasPending() {
			// While inside bracketed paste, HasPending should not trigger ESC flush timer.
			if i >= 1 && i <= 3 {
				t.Fatalf("chunk %d: HasPending() = true inside paste", i)
			}
		}
	}
	if len(collected) != 2 || collected[0].Key != "PASTE" || collected[0].Paste != "first\x1b[201x" || collected[1].Key != "z" {
		t.Fatalf("streaming bracketed paste failed: %+v", collected)
	}
}
