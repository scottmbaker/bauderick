//go:build windows

package win

import "unsafe"

// ToolButton is a button of a toolbar; one without Cmd is a separator.
type ToolButton struct {
	Cmd   int
	Image int
	Tip   *uint16 // kept by the caller as long as the toolbar exists
}

type tbButton struct {
	bitmap, cmd  int32
	state, style byte
	_            [6]byte
	data, str    uintptr
}

// NewToolbar makes a flat toolbar whose buttons show their Tip as a tooltip.
func NewToolbar(parent HWND, buttons []ToolButton) HWND {
	const (
		flat, tips, list             = 0x0800, 0x0100, 0x1000
		noResize, noAlign, noDivider = 0x04, 0x08, 0x40
	)
	h := CreateWindow(0, "ToolbarWindow32", "", WS_CHILD|WS_CLIPSIBLINGS|flat|tips|list|noResize|noAlign|noDivider, 0, 0, 0, 0, parent, 0)
	SendMessage(h, TB_BUTTONSTRUCTSIZE, unsafe.Sizeof(tbButton{}), 0)
	SendMessage(h, TB_SETEXTENDEDSTYLE, 0, 0x08|0x80) // mixed buttons: text only as tips; double buffer
	bs := make([]tbButton, len(buttons))
	for i, b := range buttons {
		if b.Cmd == 0 {
			bs[i] = tbButton{bitmap: 8, style: 1}
		} else {
			bs[i] = tbButton{bitmap: int32(b.Image), cmd: int32(b.Cmd), state: TBSTATE_ENABLED, str: uintptr(unsafe.Pointer(b.Tip))}
		}
	}
	SendMessage(h, TB_ADDBUTTONS, uintptr(len(bs)), uintptr(unsafe.Pointer(&bs[0])))
	return h
}

// ToolbarImages sets a toolbar's images and the size of its buttons.
func ToolbarImages(h HWND, images uintptr, w, ht int) {
	SendMessage(h, TB_SETIMAGELIST, 0, images)
	SendMessage(h, TB_SETBUTTONSIZE, 0, uintptr(ht<<16|w))
}

// ToolRect is the position of the button at an index.
func ToolRect(h HWND, i int) RECT {
	var r RECT
	SendMessage(h, TB_GETITEMRECT, uintptr(i), uintptr(unsafe.Pointer(&r)))
	return r
}
