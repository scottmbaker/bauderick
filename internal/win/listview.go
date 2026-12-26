//go:build windows

package win

import (
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

type lvColumn struct {
	mask                    uint32
	fmt, cx                 int32
	text                    *uint16
	textMax                 int32
	subItem, image, order   int32
	minWidth, defWid, ideal int32
}

type lvItem struct {
	mask             uint32
	item, sub        int32
	state, stateMask uint32
	text             *uint16
	textMax, image   int32
	param            uintptr
	_                [5]uintptr
}

// ListColumns sets up a list view: whole rows select, and the columns have
// the given titles and widths in pixels.
func ListColumns(h HWND, titles []string, widths []int) {
	const extStyle = 0x20 | 0x10000 | 0x4000 // full row, double buffer, tips for cut-off text
	SendMessage(h, LVM_SETEXTENDEDLISTVIEWSTYLE, extStyle, extStyle)
	for i, t := range titles {
		c := lvColumn{mask: 0x2 | 0x4, cx: int32(widths[i]), text: UTF16(t)}
		SendMessage(h, LVM_INSERTCOLUMN, uintptr(i), uintptr(unsafe.Pointer(&c)))
		runtime.KeepAlive(&c)
	}
}

// ListAdd appends a row and returns its index.
func ListAdd(h HWND, cells ...string) int {
	it := lvItem{mask: 1, item: 1 << 30, text: UTF16("")}
	row := int(int32(SendMessage(h, LVM_INSERTITEM, 0, uintptr(unsafe.Pointer(&it)))))
	runtime.KeepAlive(&it)
	for i, s := range cells {
		ListSet(h, row, i, s)
	}
	return row
}

// ListSet changes the text of a cell.
func ListSet(h HWND, row, col int, s string) {
	it := lvItem{mask: 1, sub: int32(col), text: UTF16(s)}
	SendMessage(h, LVM_SETITEMTEXT, uintptr(row), uintptr(unsafe.Pointer(&it)))
	runtime.KeepAlive(&it)
}

// ListText reads a cell.
func ListText(h HWND, row, col int) string {
	buf := make([]uint16, 1024)
	it := lvItem{mask: 1, sub: int32(col), text: &buf[0], textMax: int32(len(buf))}
	SendMessage(h, LVM_GETITEMTEXT, uintptr(row), uintptr(unsafe.Pointer(&it)))
	runtime.KeepAlive(&it)
	return windows.UTF16ToString(buf)
}

// ListClear removes all rows.
func ListClear(h HWND) { SendMessage(h, LVM_DELETEALLITEMS, 0, 0) }

// ListCount is the number of rows.
func ListCount(h HWND) int { return int(int32(SendMessage(h, LVM_GETITEMCOUNT, 0, 0))) }

// ListSelected is the selected row, or -1.
func ListSelected(h HWND) int { return int(int32(SendMessage(h, LVM_GETNEXTITEM, ^uintptr(0), 2))) }

// ListSelect selects a row and scrolls it into view.
func ListSelect(h HWND, row int) {
	it := lvItem{state: 3, stateMask: 3} // focused and selected
	SendMessage(h, LVM_SETITEMSTATE, uintptr(row), uintptr(unsafe.Pointer(&it)))
	SendMessage(h, LVM_ENSUREVISIBLE, uintptr(row), 0)
}

// ListColor answers a NM_CUSTOMDRAW notification of a list view, giving
// each row its own text colour. The result goes back to the control.
func ListColor(lp uintptr, color func(row int) uint32) uintptr {
	n := (*struct {
		hdr   NMHDR
		stage uint32
		dc    HDC
		rect  RECT
		item  uintptr
		state uint32
		param uintptr
		text  uint32
		back  uint32
	})(Ptr(lp))
	switch n.stage {
	case 1: // before painting: ask for each row
		return 0x20
	case 0x10001: // before a row
		n.text = BGR(color(int(n.item)))
		return 2
	}
	return 0
}
