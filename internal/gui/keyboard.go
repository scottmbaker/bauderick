//go:build windows

package gui

import (
	"strings"
	"unicode"
	"unicode/utf16"

	"bauderick/internal/term"
	"bauderick/internal/win"
)

// specialKeys are the keys that send a sequence rather than a character.
var specialKeys = map[int]term.Key{
	win.VK_UP: term.KeyUp, win.VK_DOWN: term.KeyDown, win.VK_LEFT: term.KeyLeft, win.VK_RIGHT: term.KeyRight,
	win.VK_HOME: term.KeyHome, win.VK_END: term.KeyEnd, win.VK_INSERT: term.KeyInsert, win.VK_DELETE: term.KeyDelete,
	win.VK_PRIOR: term.KeyPageUp, win.VK_NEXT: term.KeyPageDown,
	win.VK_BACK: term.KeyBackspace, win.VK_TAB: term.KeyTab, win.VK_ESCAPE: term.KeyEscape,
	win.VK_DECIMAL: term.KeyKPDecimal, win.VK_DIVIDE: term.KeyKPDivide, win.VK_MULTIPLY: term.KeyKPMultiply,
	win.VK_SUBTRACT: term.KeyKPMinus, win.VK_ADD: term.KeyKPPlus,
}

// ctrlKeys are the control codes Windows does not translate itself, or
// only on some keyboard layouts.
var ctrlKeys = map[int]byte{
	win.VK_SPACE: 0, '2': 0, '3': 0x1b, '4': 0x1c, '5': 0x1d, '6': 0x1e, '7': 0x1f, '8': 0x7f,
	win.VK_OEM_MINUS: 0x1f, // with Shift; without, it is Zoom Out
}

// isMnemonic reports whether Alt with this letter opens a menu.
func (a *App) isMnemonic(r rune) bool {
	return strings.ContainsRune(a.mnemonic, unicode.ToLower(r))
}

// preKey sees key messages for the view before they are translated to
// characters. A key it handles (true) goes no further, so nothing can be
// sent twice.
func (v *view) preKey(m *win.MSG) bool {
	vk := int(m.WParam)
	switch m.Message {
	case win.WM_KEYDOWN, win.WM_SYSKEYDOWN:
	case win.WM_KEYUP, win.WM_SYSKEYUP:
		if vk == win.VK_MENU && v.altUsed {
			v.altUsed = false
			return true // or releasing Alt would open the menu bar
		}
		return m.Message == win.WM_SYSKEYUP && vk == win.VK_F10
	default:
		return false
	}
	if v.sess == nil {
		return false
	}
	md := mods()
	shift, alt, ctrl := md&term.ModShift != 0, md&term.ModAlt != 0, md&term.ModCtrl != 0
	extended := m.LParam>>24&1 != 0
	if vk == win.VK_MENU {
		if m.LParam>>30&1 == 0 { // not a repeat
			v.altUsed = false
		}
		return false
	}
	if alt {
		v.altUsed = true
		if vk == win.VK_F4 || vk == win.VK_SPACE {
			return false
		}
	}

	page := max(v.bar[1]-1, 1)
	if shift && !alt && !ctrl || v.hex && !alt {
		moved := true
		switch {
		case vk == win.VK_PRIOR:
			v.scrollBy(-page)
		case vk == win.VK_NEXT:
			v.scrollBy(page)
		case vk == win.VK_HOME && (shift || ctrl):
			v.scrollBy(-v.bar[0])
		case vk == win.VK_END && (shift || ctrl):
			v.toBottom()
		default:
			moved = false
		}
		if moved {
			return true
		}
	}

	if vk == win.VK_RETURN {
		v.enter(extended, alt)
		return true
	}
	if k, ok := specialKeys[vk]; ok {
		v.sentKey(v.sess.SendKey(k, md))
		return true
	}
	if vk >= win.VK_NUMPAD0 && vk <= win.VK_NUMPAD9 && !alt { // Alt+digits types a character code
		v.sentKey(v.sess.SendKey(term.KeyKP0+term.Key(vk-win.VK_NUMPAD0), md))
		return true
	}
	if vk >= win.VK_F1 && vk <= win.VK_F12 {
		v.sentKey(v.sess.SendKey(term.KeyF1+term.Key(vk-win.VK_F1), md))
		return true
	}
	if ctrl && !alt { // Ctrl+Alt is AltGr, which types characters
		if b, ok := ctrlKeys[vk]; ok {
			v.send([]byte{b})
			return true
		}
	}
	return false
}

// enter sends the main or keypad Enter key.
func (v *view) enter(keypad, alt bool) {
	k := term.KeyEnter
	if keypad {
		// the keypad's own sequence, but only in the application keypad mode of a
		// DEC terminal; otherwise it is an Enter with the profile's line end
		v.sess.Lock()
		if b := v.sess.Term.EncodeKey(term.KeyKPEnter, 0); len(b) > 0 && b[0] == 0x1b {
			k = term.KeyKPEnter
		}
		v.sess.Unlock()
	}
	if alt {
		v.sess.Send([]byte{0x1b})
	}
	v.sentKey(v.sess.SendKey(k, 0))
}

// char sends a typed character, after an ESC if Alt was held.
func (v *view) char(r rune, alt bool) {
	if v.sess == nil {
		return
	}
	if utf16.IsSurrogate(r) {
		if r < 0xdc00 {
			v.surrogate = r
			return
		}
		r = utf16.DecodeRune(v.surrogate, r)
		v.surrogate = 0
	}
	b := v.charset().Encode(string(r))
	if len(b) == 0 {
		return // not in the device's character set
	}
	if alt {
		b = append([]byte{0x1b}, b...)
	}
	v.send(b)
}
