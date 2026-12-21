//go:build gui && !linux && !darwin && !freebsd && (!js || !wasm)

package gui

import (
	"fmt"
	"runtime"

	"calculator/editor"
)

type (
	Scancode uint32
	Keycode  uint32
	Keymod   uint16
)

const (
	KmodLShift Keymod = 0x0001
	KmodRShift Keymod = 0x0002
	KmodLCtrl  Keymod = 0x0040
	KmodRCtrl  Keymod = 0x0080
	KmodLAlt   Keymod = 0x0100
	KmodRAlt   Keymod = 0x0200
	KmodLGUI   Keymod = 0x0400
	KmodRGUI   Keymod = 0x0800
	KmodMode   Keymod = 0x4000
	KmodCtrl   Keymod = KmodLCtrl | KmodRCtrl
	KmodShift  Keymod = KmodLShift | KmodRShift
	KmodAlt    Keymod = KmodLAlt | KmodRAlt
	KmodGUI    Keymod = KmodLGUI | KmodRGUI

	KeyPlus Keycode = 0x0000002b

	ScancodeA            Scancode = 4
	ScancodeC            Scancode = 6
	ScancodeE            Scancode = 8
	ScancodeQ            Scancode = 20
	ScancodeV            Scancode = 25
	ScancodeX            Scancode = 27
	ScancodeZ            Scancode = 29
	Scancode1            Scancode = 30
	Scancode2            Scancode = 31
	Scancode3            Scancode = 32
	Scancode4            Scancode = 33
	Scancode5            Scancode = 34
	Scancode6            Scancode = 35
	Scancode7            Scancode = 36
	Scancode8            Scancode = 37
	Scancode9            Scancode = 38
	Scancode0            Scancode = 39
	ScancodeReturn       Scancode = 40
	ScancodeEscape       Scancode = 41
	ScancodeBackspace    Scancode = 42
	ScancodeTab          Scancode = 43
	ScancodeSpace        Scancode = 44
	ScancodeMinus        Scancode = 45
	ScancodeEquals       Scancode = 46
	ScancodeLeftBracket  Scancode = 47
	ScancodeRightBracket Scancode = 48
	ScancodeBackslash    Scancode = 49
	ScancodeNonUSHash    Scancode = 50
	ScancodeSemicolon    Scancode = 51
	ScancodeApostrophe   Scancode = 52
	ScancodeGrave        Scancode = 53
	ScancodeComma        Scancode = 54
	ScancodePeriod       Scancode = 55
	ScancodeSlash        Scancode = 56
	ScancodeF1           Scancode = 58
	ScancodeF2           Scancode = 59
	ScancodeF3           Scancode = 60
	ScancodeF4           Scancode = 61
	ScancodeF5           Scancode = 62
	ScancodeF6           Scancode = 63
	ScancodeF7           Scancode = 64
	ScancodeF8           Scancode = 65
	ScancodeF9           Scancode = 66
	ScancodeF10          Scancode = 67
	ScancodeF11          Scancode = 68
	ScancodeF12          Scancode = 69
	ScancodeInsert       Scancode = 73
	ScancodeHome         Scancode = 74
	ScancodePageUp       Scancode = 75
	ScancodeDelete       Scancode = 76
	ScancodeEnd          Scancode = 77
	ScancodePageDown     Scancode = 78
	ScancodeRight        Scancode = 79
	ScancodeLeft         Scancode = 80
	ScancodeDown         Scancode = 81
	ScancodeUp           Scancode = 82
	ScancodeKPEnter      Scancode = 88
)

func loadSDL3() error {
	return fmt.Errorf("direct purego SDL3 backend is not implemented on %s", runtime.GOOS)
}

func Run(_ *editor.Session, _ Options) error {
	return loadSDL3()
}
