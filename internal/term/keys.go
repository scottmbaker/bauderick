package term

import "fmt"

// Key is a non-character key.
type Key int

const (
	KeyNone Key = iota
	KeyUp
	KeyDown
	KeyRight
	KeyLeft
	KeyHome
	KeyEnd
	KeyInsert
	KeyDelete
	KeyPageUp
	KeyPageDown
	KeyEnter
	KeyBackspace
	KeyTab
	KeyEscape
	KeyF1 // F1..F12 follow consecutively
	KeyF2
	KeyF3
	KeyF4
	KeyF5
	KeyF6
	KeyF7
	KeyF8
	KeyF9
	KeyF10
	KeyF11
	KeyF12
	KeyKP0 // keypad digits follow consecutively
	KeyKP1
	KeyKP2
	KeyKP3
	KeyKP4
	KeyKP5
	KeyKP6
	KeyKP7
	KeyKP8
	KeyKP9
	KeyKPDecimal
	KeyKPDivide
	KeyKPMultiply
	KeyKPMinus
	KeyKPPlus
	KeyKPEnter
)

// Mods is a set of modifier keys.
type Mods int

const (
	ModShift Mods = 1 << iota
	ModAlt
	ModCtrl
)

// EncodeKey returns the bytes a key press sends in the current modes.
func (t *Terminal) EncodeKey(k Key, m Mods) []byte {
	if t.vt52 {
		return t.encodeVT52(k)
	}
	mod := 1
	if m&ModShift != 0 {
		mod += 1
	}
	if m&ModAlt != 0 {
		mod += 2
	}
	if m&ModCtrl != 0 {
		mod += 4
	}
	legacy := t.opt.Emulation != EmuXterm // older terminals have no modifier encoding
	if legacy {
		mod = 1
	}
	letter := func(c byte, ss3 bool) []byte {
		if mod > 1 {
			return []byte(fmt.Sprintf("\x1b[1;%d%c", mod, c))
		}
		if ss3 {
			return []byte{0x1b, 'O', c}
		}
		return []byte{0x1b, '[', c}
	}
	tilde := func(n int) []byte {
		if mod > 1 {
			return []byte(fmt.Sprintf("\x1b[%d;%d~", n, mod))
		}
		return []byte(fmt.Sprintf("\x1b[%d~", n))
	}
	if t.opt.Emulation == EmuANSI { // what BBS and ANSI.SYS-style programs know
		switch k {
		case KeyHome:
			return []byte("\x1b[H")
		case KeyEnd:
			return []byte("\x1b[K")
		case KeyInsert:
			return []byte("\x1b[@")
		case KeyDelete:
			return []byte{0x7f}
		case KeyPageUp:
			return []byte("\x1b[V")
		case KeyPageDown:
			return []byte("\x1b[U")
		}
	}
	switch k {
	case KeyUp:
		return letter('A', t.appCursor)
	case KeyDown:
		return letter('B', t.appCursor)
	case KeyRight:
		return letter('C', t.appCursor)
	case KeyLeft:
		return letter('D', t.appCursor)
	case KeyHome:
		if legacy {
			return tilde(1)
		}
		return letter('H', t.appCursor)
	case KeyEnd:
		if legacy {
			return tilde(4)
		}
		return letter('F', t.appCursor)
	case KeyInsert:
		return tilde(2)
	case KeyDelete:
		return tilde(3)
	case KeyPageUp:
		return tilde(5)
	case KeyPageDown:
		return tilde(6)
	case KeyEnter, KeyKPEnter:
		if k == KeyKPEnter && t.appKeypad && legacy {
			return []byte("\x1bOM")
		}
		if t.newLine {
			return []byte("\r\n")
		}
		return []byte("\r")
	case KeyBackspace:
		b := byte(0x08)
		if t.opt.BackspaceDEL != (m&ModCtrl != 0) {
			b = 0x7f
		}
		if m&ModAlt != 0 {
			return []byte{0x1b, b}
		}
		return []byte{b}
	case KeyTab:
		if m&ModShift != 0 && !legacy { // DEC keyboards have no back tab
			return []byte("\x1b[Z")
		}
		return []byte("\t")
	case KeyEscape:
		return []byte{0x1b}
	}
	if k >= KeyF1 && k <= KeyF4 {
		return letter(byte('P'+int(k-KeyF1)), true)
	}
	if k >= KeyF5 && k <= KeyF12 {
		return tilde([]int{15, 17, 18, 19, 20, 21, 23, 24}[k-KeyF5])
	}
	if k >= KeyKP0 && k <= KeyKPPlus {
		plain := "0123456789./*-+"[k-KeyKP0]
		// As xterm does with NumLock on, the xterm emulation sends what is
		// printed on the key even in application keypad mode, which many
		// programs turn on without meaning to lose the digits. With NumLock
		// off, Windows reports the keypad digits as cursor keys, so they are
		// seen here only with it on. The DEC terminals have no NumLock, and
		// their programs expect the sequences.
		if t.appKeypad && legacy {
			return []byte{0x1b, 'O', "pqrstuvwxynojmk"[k-KeyKP0]}
		}
		return []byte{plain}
	}
	return nil
}

func (t *Terminal) encodeVT52(k Key) []byte {
	switch k {
	case KeyUp:
		return []byte("\x1bA")
	case KeyDown:
		return []byte("\x1bB")
	case KeyRight:
		return []byte("\x1bC")
	case KeyLeft:
		return []byte("\x1bD")
	case KeyHome:
		return []byte("\x1bH")
	case KeyEnter, KeyKPEnter:
		if k == KeyKPEnter && t.appKeypad {
			return []byte("\x1b?M")
		}
		return []byte("\r")
	case KeyBackspace:
		if t.opt.BackspaceDEL {
			return []byte{0x7f}
		}
		return []byte{0x08}
	case KeyTab:
		return []byte("\t")
	case KeyEscape:
		return []byte{0x1b}
	case KeyDelete:
		return []byte{0x7f}
	}
	if k >= KeyF1 && k <= KeyF4 {
		return []byte{0x1b, byte('P' + int(k-KeyF1))}
	}
	if k >= KeyKP0 && k <= KeyKPPlus {
		if t.appKeypad {
			return []byte{0x1b, '?', "pqrstuvwxynojmk"[k-KeyKP0]}
		}
		return []byte{"0123456789./*-+"[k-KeyKP0]}
	}
	return nil
}

// Mouse event kinds for EncodeMouse.
const (
	MousePress = iota
	MouseRelease
	MouseMove
)

// EncodeMouse returns the report for a mouse event at cell (x, y), or nil
// if the current mode does not report it. button is 0-2 for left, middle,
// right, 64 and 65 for wheel up and down.
func (t *Terminal) EncodeMouse(kind, button, x, y int, m Mods) []byte {
	switch t.mouseMode {
	case 0:
		return nil
	case 9:
		if kind != MousePress || button > 2 {
			return nil
		}
		m = 0 // X10 mode does not tell the modifiers
	case 1000:
		if kind == MouseMove {
			return nil
		}
	case 1002:
		if kind == MouseMove && button < 0 {
			return nil
		}
	}
	cb := button
	if cb < 0 {
		cb = 3
	}
	if kind == MouseMove {
		cb += 32
	}
	if m&ModShift != 0 {
		cb += 4
	}
	if m&ModAlt != 0 {
		cb += 8
	}
	if m&ModCtrl != 0 {
		cb += 16
	}
	if t.mouseSGR {
		c := 'M'
		if kind == MouseRelease {
			c = 'm'
		}
		return []byte(fmt.Sprintf("\x1b[<%d;%d;%d%c", cb, x+1, y+1, c))
	}
	if kind == MouseRelease {
		cb = cb&^3 | 3
	}
	if x > 222 || y > 222 {
		return nil
	}
	return []byte{0x1b, '[', 'M', byte(32 + cb), byte(33 + x), byte(33 + y)}
}

// EncodePaste wraps pasted text for the current paste mode. Line ends
// become carriage returns, as if typed.
func (t *Terminal) EncodePaste(s string) []byte {
	out := make([]byte, 0, len(s)+12)
	if t.bracketedPaste {
		out = append(out, "\x1b[200~"...)
	}
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\r':
			out = append(out, '\r')
			if i+1 < len(s) && s[i+1] == '\n' {
				i++
			}
		case '\n':
			out = append(out, '\r')
		case 0x1b:
			if !t.bracketedPaste {
				out = append(out, c)
			}
		default:
			out = append(out, c)
		}
	}
	if t.bracketedPaste {
		out = append(out, "\x1b[201~"...)
	}
	return out
}

// FocusEvent returns the report for the window gaining or losing focus,
// or nil if the device has not asked for them.
func (t *Terminal) FocusEvent(gained bool) []byte {
	if !t.focusEvents {
		return nil
	}
	if gained {
		return []byte("\x1b[I")
	}
	return []byte("\x1b[O")
}
