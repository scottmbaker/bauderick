//go:build windows

package win

import (
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var msftedit = windows.NewLazySystemDLL("msftedit.dll")

// NewRichEdit makes a read-only text area whose text can be coloured.
func NewRichEdit(parent HWND) HWND {
	if msftedit.Load() != nil {
		return 0
	}
	h := CreateWindow(0, "RICHEDIT50W", "", WS_CHILD|WS_CLIPSIBLINGS|WS_VSCROLL|WS_TABSTOP|ES_MULTILINE|ES_READONLY|ES_AUTOVSCROLL,
		0, 0, 0, 0, parent, 0)
	SendMessage(h, EM_EXLIMITTEXT, 0, 0x7ffffffe)
	return h
}

type charFormat struct {
	size, mask, effects uint32
	height, offset      int32
	color               uint32
	charset, pitch      byte
	face                [32]uint16
	_                   uint16
}

// RichFont sets the font of all text, and of text added later.
func RichFont(h HWND, face string, points float64) {
	cf := charFormat{mask: 0x20000000 | 0x80000000, height: int32(points * 20)}
	copy(cf.face[:31], utf16.Encode([]rune(face)))
	cf.size = uint32(unsafe.Sizeof(cf))
	SendMessage(h, EM_SETCHARFORMAT, 4, uintptr(unsafe.Pointer(&cf))) // everything
	SendMessage(h, EM_SETCHARFORMAT, 0, uintptr(unsafe.Pointer(&cf))) // what is typed next
}

// RichSel gets the selection as character positions.
func RichSel(h HWND) (from, to int) {
	var r [2]int32
	SendMessage(h, EM_EXGETSEL, 0, uintptr(unsafe.Pointer(&r[0])))
	return int(r[0]), int(r[1])
}

// RichSelect selects text; -1 for both ends is the end of the text.
func RichSelect(h HWND, from, to int) {
	r := [2]int32{int32(from), int32(to)}
	SendMessage(h, EM_EXSETSEL, 0, uintptr(unsafe.Pointer(&r[0])))
}

// RichAppend adds text in a colour at the end and returns where it begins
// and ends.
func RichAppend(h HWND, s string, rgb uint32) (from, to int) {
	RichSelect(h, 0x7fffffff, 0x7fffffff)
	from, _ = RichSel(h)
	cf := charFormat{mask: 0x40000000, color: BGR(rgb)}
	cf.size = uint32(unsafe.Sizeof(cf))
	SendMessage(h, EM_SETCHARFORMAT, 1, uintptr(unsafe.Pointer(&cf)))
	SendString(h, EM_REPLACESEL, 0, s)
	_, to = RichSel(h)
	return from, to
}

// RichDelete removes the text between two positions.
func RichDelete(h HWND, from, to int) {
	RichSelect(h, from, to)
	SendString(h, EM_REPLACESEL, 0, "")
}

// RichScroll gets the scroll position in pixels.
func RichScroll(h HWND) (x, y int) {
	var p POINT
	SendMessage(h, EM_GETSCROLLPOS, 0, uintptr(unsafe.Pointer(&p)))
	return int(p.X), int(p.Y)
}

// RichSetScroll sets the scroll position in pixels.
func RichSetScroll(h HWND, x, y int) {
	p := POINT{int32(x), int32(y)}
	SendMessage(h, EM_SETSCROLLPOS, 0, uintptr(unsafe.Pointer(&p)))
}

// RichBackground sets the background colour.
func RichBackground(h HWND, rgb uint32) { SendMessage(h, EM_SETBKGNDCOLOR, 0, uintptr(BGR(rgb))) }

// RichCharAt is the character position at a point of the client area.
func RichCharAt(h HWND, x, y int) int {
	p := POINT{int32(x), int32(y)}
	return int(int32(SendMessage(h, EM_CHARFROMPOS, 0, uintptr(unsafe.Pointer(&p)))))
}
