//go:build windows

package win

import (
	"errors"
	"runtime"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// NMHDR begins every WM_NOTIFY structure.
type NMHDR struct {
	From HWND
	ID   uintptr
	Code int32
	_    int32
}

// Notification reads the header of a WM_NOTIFY message.
func Notification(lp uintptr) *NMHDR { return (*NMHDR)(Ptr(lp)) }

type tcItem struct {
	mask, state, stateMask uint32
	text                   *uint16
	textMax, image         int32
	param                  uintptr
}

// Tab control operations.

// TabInsert adds a tab.
func TabInsert(h HWND, pos int, text string, image int) {
	it := tcItem{mask: 3, text: UTF16(text), image: int32(image)}
	SendMessage(h, TCM_INSERTITEM, uintptr(pos), uintptr(unsafe.Pointer(&it)))
	runtime.KeepAlive(&it)
}

// TabSet changes a tab's text and image.
func TabSet(h HWND, pos int, text string, image int) {
	it := tcItem{mask: 3, text: UTF16(text), image: int32(image)}
	SendMessage(h, TCM_SETITEM, uintptr(pos), uintptr(unsafe.Pointer(&it)))
	runtime.KeepAlive(&it)
}

// TabHit is the tab at a client position, or -1.
func TabHit(h HWND, x, y int) int {
	ht := struct {
		pt    POINT
		flags uint32
	}{pt: POINT{int32(x), int32(y)}}
	return int(int32(SendMessage(h, TCM_HITTEST, 0, uintptr(unsafe.Pointer(&ht)))))
}

// TabStripHeight is the height a tab control needs to show only its tabs.
func TabStripHeight(h HWND) int {
	r := RECT{0, 0, 1000, 1000}
	SendMessage(h, TCM_ADJUSTRECT, 0, uintptr(unsafe.Pointer(&r)))
	return int(r.Top)
}

// StatusParts sets the right edges of a status bar's parts; -1 extends to
// the end.
func StatusParts(h HWND, edges []int32) {
	SendMessage(h, SB_SETPARTS, uintptr(len(edges)), uintptr(unsafe.Pointer(&edges[0])))
}

type toolInfo struct {
	size, flags uint32
	hwnd        HWND
	id          uintptr
	rect        RECT
	inst        uintptr
	text        *uint16
	param       uintptr
	reserved    uintptr
}

// NewTooltip makes a tooltip window for a parent's areas.
func NewTooltip(parent HWND) HWND {
	h := CreateWindow(WS_EX_TOPMOST, WC_TOOLTIP, "", WS_POPUP|TTS_ALWAYSTIP|TTS_NOPREFIX,
		CW_USEDEFAULT, CW_USEDEFAULT, CW_USEDEFAULT, CW_USEDEFAULT, parent, 0)
	SendMessage(h, TTM_SETMAXTIP, 0, 400)
	return h
}

// TooltipAdd gives a rectangle of the parent a tip.
func TooltipAdd(tip, parent HWND, id int, r RECT, text string) {
	ti := toolInfo{flags: TTF_SUBCLASS, hwnd: parent, id: uintptr(id), rect: r, text: UTF16(text)}
	ti.size = uint32(unsafe.Sizeof(ti))
	SendMessage(tip, TTM_ADDTOOL, 0, uintptr(unsafe.Pointer(&ti)))
	runtime.KeepAlive(&ti)
}

// TooltipMove changes the rectangle of a tip.
func TooltipMove(tip, parent HWND, id int, r RECT) {
	ti := toolInfo{hwnd: parent, id: uintptr(id), rect: r}
	ti.size = uint32(unsafe.Sizeof(ti))
	SendMessage(tip, TTM_NEWTOOLRECT, 0, uintptr(unsafe.Pointer(&ti)))
}

// TooltipAt is the tip at a point of the parent: its ID, or -1, and text.
func TooltipAt(tip, parent HWND, x, y int) (int, string) {
	buf := make([]uint16, 200)
	ht := struct {
		parent HWND
		pt     POINT
		ti     toolInfo
	}{parent: parent, pt: POINT{int32(x), int32(y)}, ti: toolInfo{text: &buf[0]}}
	ht.ti.size = uint32(unsafe.Sizeof(ht.ti))
	if SendMessage(tip, TTM_HITTEST, 0, uintptr(unsafe.Pointer(&ht))) == 0 {
		return -1, ""
	}
	ht.ti.text = &buf[0] // the hit test may have changed it
	SendMessage(tip, TTM_GETTEXT, uintptr(len(buf)), uintptr(unsafe.Pointer(&ht.ti)))
	runtime.KeepAlive(buf)
	return int(ht.ti.id), windows.UTF16ToString(buf)
}

type tvInsert struct {
	parent, after uintptr
	mask          uint32
	item          uintptr
	state, stMask uint32
	text          *uint16
	textMax       int32
	image, selImg int32
	children      int32
	param         uintptr
	_             [4]uintptr // TVITEMEX fields that mask leaves out
}

// TreeAdd appends an item to a tree view and returns its handle. parent is
// 0 for a top-level item; param comes back from TreeSelected.
func TreeAdd(h HWND, parent uintptr, text string, param int) uintptr {
	if parent == 0 {
		parent = TVI_ROOT
	}
	ti := tvInsert{parent: parent, after: TVI_LAST, mask: 1 | 4, text: UTF16(text), param: uintptr(param)}
	r := SendMessage(h, TVM_INSERTITEM, 0, uintptr(unsafe.Pointer(&ti)))
	runtime.KeepAlive(&ti)
	return r
}

// TreeExpand opens an item's children.
func TreeExpand(h HWND, item uintptr) { SendMessage(h, TVM_EXPAND, TVE_EXPAND, item) }

// TreeSelect selects an item.
func TreeSelect(h HWND, item uintptr) { SendMessage(h, TVM_SELECTITEM, TVGN_CARET, item) }

// TreeSelected reads the param of the newly selected item from a
// TVN_SELCHANGED notification.
func TreeSelected(lp uintptr) int {
	type item struct {
		mask          uint32
		item          uintptr
		state, stMask uint32
		text          *uint16
		textMax       int32
		image, selImg int32
		children      int32
		param         uintptr
	}
	n := (*struct {
		hdr      NMHDR
		action   uint32
		old, new item
	})(Ptr(lp))
	return int(n.new.param)
}

var (
	pOpenClipboard    = user32.NewProc("OpenClipboard")
	pCloseClipboard   = user32.NewProc("CloseClipboard")
	pEmptyClipboard   = user32.NewProc("EmptyClipboard")
	pSetClipboardData = user32.NewProc("SetClipboardData")
	pGetClipboardData = user32.NewProc("GetClipboardData")
	pIsClipboardFmt   = user32.NewProc("IsClipboardFormatAvailable")
	pGlobalAlloc      = kernel32.NewProc("GlobalAlloc")
	pGlobalFree       = kernel32.NewProc("GlobalFree")
	pGlobalLock       = kernel32.NewProc("GlobalLock")
	pGlobalUnlock     = kernel32.NewProc("GlobalUnlock")
	pGlobalSize       = kernel32.NewProc("GlobalSize")
	pSleep            = kernel32.NewProc("Sleep")
)

const cfUnicodeText = 13

// openClipboard retries for a moment, because clipboard viewers hold the
// clipboard briefly after every change.
func openClipboard(h HWND) bool {
	for i := 0; i < 10; i++ {
		if r, _, _ := pOpenClipboard.Call(uintptr(h)); r != 0 {
			return true
		}
		pSleep.Call(10)
	}
	return false
}

// SetClipboard puts text on the clipboard.
func SetClipboard(h HWND, s string) error {
	u := append(utf16.Encode([]rune(strings.ReplaceAll(s, "\x00", ""))), 0)
	if !openClipboard(h) {
		return errors.New("the clipboard is in use by another program")
	}
	defer pCloseClipboard.Call()
	pEmptyClipboard.Call()
	m, _, _ := pGlobalAlloc.Call(2, uintptr(len(u)*2))
	if m == 0 {
		return errors.New("not enough memory")
	}
	p, _, _ := pGlobalLock.Call(m)
	copy(unsafe.Slice((*uint16)(Ptr(p)), len(u)), u)
	pGlobalUnlock.Call(m)
	if r, _, err := pSetClipboardData.Call(cfUnicodeText, m); r == 0 {
		pGlobalFree.Call(m)
		return err
	}
	return nil
}

// HasClipboardText reports whether there is text to paste.
func HasClipboardText() bool {
	r, _, _ := pIsClipboardFmt.Call(cfUnicodeText)
	return r != 0
}

// Clipboard gets the text on the clipboard, or "".
func Clipboard(h HWND) string {
	if !openClipboard(h) {
		return ""
	}
	defer pCloseClipboard.Call()
	m, _, _ := pGetClipboardData.Call(cfUnicodeText)
	if m == 0 {
		return ""
	}
	p, _, _ := pGlobalLock.Call(m)
	if p == 0 {
		return ""
	}
	defer pGlobalUnlock.Call(m)
	n, _, _ := pGlobalSize.Call(m)
	return windows.UTF16ToString(unsafe.Slice((*uint16)(Ptr(p)), n/2))
}
