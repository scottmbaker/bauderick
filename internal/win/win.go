//go:build windows

// Package win is a thin layer over the parts of the Win32 API the
// application uses: windows, menus, GDI, common controls, the clipboard,
// common dialogs, and dialogs built in memory. Names follow Win32. Nothing
// here is specific to the application.
package win

import (
	"os"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Handles.
type (
	HWND    uintptr
	HDC     uintptr
	HMENU   uintptr
	HGDIOBJ uintptr // fonts, brushes, pens and bitmaps
)

// POINT is a point in pixels.
type POINT struct{ X, Y int32 }

// SIZE is a size in pixels.
type SIZE struct{ CX, CY int32 }

// RECT is a rectangle in pixels; Right and Bottom are exclusive.
type RECT struct{ Left, Top, Right, Bottom int32 }

// W is the width.
func (r RECT) W() int { return int(r.Right - r.Left) }

// H is the height.
func (r RECT) H() int { return int(r.Bottom - r.Top) }

// Has reports whether (x, y) is inside.
func (r RECT) Has(x, y int) bool {
	return int32(x) >= r.Left && int32(x) < r.Right && int32(y) >= r.Top && int32(y) < r.Bottom
}

// Rect makes a RECT from a position and size.
func Rect(x, y, w, h int) RECT { return RECT{int32(x), int32(y), int32(x + w), int32(y + h)} }

// MSG is a queued message.
type MSG struct {
	Hwnd    HWND
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      POINT
	_       uint32
}

// WNDCLASSEX describes a window class.
type WNDCLASSEX struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background HGDIOBJ
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

// PAINTSTRUCT is filled by BeginPaint.
type PAINTSTRUCT struct {
	Hdc       HDC
	Erase     int32
	Paint     RECT
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

// WINDOWPLACEMENT is a window's normal position and show state.
type WINDOWPLACEMENT struct {
	Length  uint32
	Flags   uint32
	ShowCmd uint32
	MinPos  POINT
	MaxPos  POINT
	Normal  RECT
}

// SCROLLINFO describes a scroll bar.
type SCROLLINFO struct {
	Size     uint32
	Mask     uint32
	Min, Max int32
	Page     uint32
	Pos      int32
	TrackPos int32
}

// ACCEL is one keyboard accelerator.
type ACCEL struct {
	Virt byte
	_    byte
	Key  uint16
	Cmd  uint16
}

// MENUITEMINFO describes a menu item.
type MENUITEMINFO struct {
	Size      uint32
	Mask      uint32
	Type      uint32
	State     uint32
	ID        uint32
	SubMenu   HMENU
	Checked   HGDIOBJ
	Unchecked HGDIOBJ
	ItemData  uintptr
	TypeData  *uint16
	Cch       uint32
	Item      HGDIOBJ
}

// LOGFONT describes a font.
type LOGFONT struct {
	Height, Width, Escapement, Orientation, Weight       int32
	Italic, Underline, StrikeOut, CharSet                byte
	OutPrecision, ClipPrecision, Quality, PitchAndFamily byte
	FaceName                                             [32]uint16
}

// NONCLIENTMETRICS holds the system's caption, menu and message fonts.
type NONCLIENTMETRICS struct {
	Size                           uint32
	BorderWidth                    int32
	ScrollWidth, ScrollHeight      int32
	CaptionWidth, CaptionHeight    int32
	CaptionFont                    LOGFONT
	SmCaptionWidth, SmCaptionHeigh int32
	SmCaptionFont                  LOGFONT
	MenuWidth, MenuHeight          int32
	MenuFont, StatusFont           LOGFONT
	MessageFont                    LOGFONT
	PaddedBorderWidth              int32
}

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	comctl32 = windows.NewLazySystemDLL("comctl32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")

	pRegisterClassExW         = user32.NewProc("RegisterClassExW")
	pCreateWindowExW          = user32.NewProc("CreateWindowExW")
	pDefWindowProcW           = user32.NewProc("DefWindowProcW")
	pDestroyWindow            = user32.NewProc("DestroyWindow")
	pShowWindow               = user32.NewProc("ShowWindow")
	pMoveWindow               = user32.NewProc("MoveWindow")
	pSetWindowPos             = user32.NewProc("SetWindowPos")
	pGetClientRect            = user32.NewProc("GetClientRect")
	pGetWindowRect            = user32.NewProc("GetWindowRect")
	pMapWindowPoints          = user32.NewProc("MapWindowPoints")
	pGetMessageW              = user32.NewProc("GetMessageW")
	pPeekMessageW             = user32.NewProc("PeekMessageW")
	pTranslateMessage         = user32.NewProc("TranslateMessage")
	pDispatchMessageW         = user32.NewProc("DispatchMessageW")
	pPostQuitMessage          = user32.NewProc("PostQuitMessage")
	pPostMessageW             = user32.NewProc("PostMessageW")
	pSendMessageW             = user32.NewProc("SendMessageW")
	pInvalidateRect           = user32.NewProc("InvalidateRect")
	pUpdateWindow             = user32.NewProc("UpdateWindow")
	pBeginPaint               = user32.NewProc("BeginPaint")
	pEndPaint                 = user32.NewProc("EndPaint")
	pGetDC                    = user32.NewProc("GetDC")
	pReleaseDC                = user32.NewProc("ReleaseDC")
	pSetTimer                 = user32.NewProc("SetTimer")
	pKillTimer                = user32.NewProc("KillTimer")
	pSetFocus                 = user32.NewProc("SetFocus")
	pGetFocus                 = user32.NewProc("GetFocus")
	pSetCapture               = user32.NewProc("SetCapture")
	pReleaseCapture           = user32.NewProc("ReleaseCapture")
	pGetKeyState              = user32.NewProc("GetKeyState")
	pSetKeyboardState         = user32.NewProc("SetKeyboardState")
	pGetCursorPos             = user32.NewProc("GetCursorPos")
	pLoadCursorW              = user32.NewProc("LoadCursorW")
	pLoadImageW               = user32.NewProc("LoadImageW")
	pDestroyIcon              = user32.NewProc("DestroyIcon")
	pTrackMouseEvent          = user32.NewProc("TrackMouseEvent")
	pSetCursor                = user32.NewProc("SetCursor")
	pGetSystemMetricsForDpi   = user32.NewProc("GetSystemMetricsForDpi")
	pSystemParametersInfoW    = user32.NewProc("SystemParametersInfoW")
	pSystemParametersInfoForD = user32.NewProc("SystemParametersInfoForDpi")
	pGetDpiForWindow          = user32.NewProc("GetDpiForWindow")
	pGetDpiForSystem          = user32.NewProc("GetDpiForSystem")
	pSetWindowTextW           = user32.NewProc("SetWindowTextW")
	pGetWindowTextW           = user32.NewProc("GetWindowTextW")
	pGetWindowTextLengthW     = user32.NewProc("GetWindowTextLengthW")
	pEnableWindow             = user32.NewProc("EnableWindow")
	pIsWindowEnabled          = user32.NewProc("IsWindowEnabled")
	pIsWindowVisible          = user32.NewProc("IsWindowVisible")
	pGetParent                = user32.NewProc("GetParent")
	pMessageBoxW              = user32.NewProc("MessageBoxW")
	pMessageBeep              = user32.NewProc("MessageBeep")
	pGetWindowPlacement       = user32.NewProc("GetWindowPlacement")
	pSetWindowPlacement       = user32.NewProc("SetWindowPlacement")
	pMonitorFromRect          = user32.NewProc("MonitorFromRect")
	pSetScrollInfo            = user32.NewProc("SetScrollInfo")
	pGetScrollInfo            = user32.NewProc("GetScrollInfo")
	pCreateMenu               = user32.NewProc("CreateMenu")
	pCreatePopupMenu          = user32.NewProc("CreatePopupMenu")
	pAppendMenuW              = user32.NewProc("AppendMenuW")
	pDeleteMenu               = user32.NewProc("DeleteMenu")
	pDestroyMenu              = user32.NewProc("DestroyMenu")
	pSetMenu                  = user32.NewProc("SetMenu")
	pDrawMenuBar              = user32.NewProc("DrawMenuBar")
	pGetMenuItemCount         = user32.NewProc("GetMenuItemCount")
	pGetMenuItemID            = user32.NewProc("GetMenuItemID")
	pGetSubMenu               = user32.NewProc("GetSubMenu")
	pSetMenuItemInfoW         = user32.NewProc("SetMenuItemInfoW")
	pTrackPopupMenu           = user32.NewProc("TrackPopupMenu")
	pCreateAcceleratorTableW  = user32.NewProc("CreateAcceleratorTableW")
	pTranslateAcceleratorW    = user32.NewProc("TranslateAcceleratorW")
	pGetDoubleClickTime       = user32.NewProc("GetDoubleClickTime")
	pGetCaretBlinkTime        = user32.NewProc("GetCaretBlinkTime")
	pGetSysColor              = user32.NewProc("GetSysColor")
	pGetSysColorBrush         = user32.NewProc("GetSysColorBrush")
	pIsChild                  = user32.NewProc("IsChild")
	pFindWindowExW            = user32.NewProc("FindWindowExW")
	pShowScrollBar            = user32.NewProc("ShowScrollBar")
	pGetGuiResources          = user32.NewProc("GetGuiResources")

	pGetModuleHandleW = kernel32.NewProc("GetModuleHandleW")
	pGetTickCount64   = kernel32.NewProc("GetTickCount64")

	pInitCommonControlsEx = comctl32.NewProc("InitCommonControlsEx")
	pSetWindowSubclass    = comctl32.NewProc("SetWindowSubclass")
	pDefSubclassProc      = comctl32.NewProc("DefSubclassProc")

	pShellExecuteW = shell32.NewProc("ShellExecuteW")
)

// Ptr turns a message parameter that carries an address into a pointer.
func Ptr(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

// UTF16 converts s to a NUL-terminated UTF-16 string, cutting it at any
// embedded NUL.
func UTF16(s string) *uint16 {
	for i := 0; i < len(s); i++ {
		if s[i] == 0 {
			s = s[:i]
			break
		}
	}
	p, _ := windows.UTF16PtrFromString(s)
	return p
}

// LoWord and HiWord split a parameter, unsigned.
func LoWord(v uintptr) int { return int(uint16(v)) }

// HiWord is the upper half of the low 32 bits.
func HiWord(v uintptr) int { return int(uint16(v >> 16)) }

// PointParam unpacks signed coordinates from a mouse message's lParam.
func PointParam(lp uintptr) (x, y int) { return int(int16(lp)), int(int16(lp >> 16)) }

func b2u(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// Instance is the module handle of the program.
func Instance() uintptr {
	h, _, _ := pGetModuleHandleW.Call(0)
	return h
}

// InitCommonControls registers the common control classes.
func InitCommonControls() {
	icc := struct{ size, flags uint32 }{8, 0x0000ffff}
	pInitCommonControlsEx.Call(uintptr(unsafe.Pointer(&icc)))
}

// WndProc is a window procedure.
type WndProc func(h HWND, msg uint32, wp, lp uintptr) uintptr

// RegisterClass registers a window class. Callbacks are never freed, so
// call it once per class.
func RegisterClass(name string, style uint32, proc WndProc, icon uintptr, cursor uintptr, bg HGDIOBJ) bool {
	wc := WNDCLASSEX{
		Style: style, WndProc: windows.NewCallback(func(h HWND, msg uint32, wp, lp uintptr) uintptr { return proc(h, msg, wp, lp) }),
		Instance: Instance(), Icon: icon, IconSm: icon, Cursor: cursor, Background: bg, ClassName: UTF16(name),
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	r, _, _ := pRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	return r != 0
}

// CreateWindow creates a window or control. id is the control ID of a
// child window.
func CreateWindow(exStyle uint32, class, text string, style uint32, x, y, w, h int, parent HWND, id uintptr) HWND {
	r, _, _ := pCreateWindowExW.Call(uintptr(exStyle), uintptr(unsafe.Pointer(UTF16(class))), uintptr(unsafe.Pointer(UTF16(text))),
		uintptr(style), uintptr(x), uintptr(y), uintptr(w), uintptr(h), uintptr(parent), id, Instance(), 0)
	return HWND(r)
}

// DefWindowProc is the default message handling.
func DefWindowProc(h HWND, msg uint32, wp, lp uintptr) uintptr {
	r, _, _ := pDefWindowProcW.Call(uintptr(h), uintptr(msg), wp, lp)
	return r
}

// DestroyWindow destroys a window.
func DestroyWindow(h HWND) { pDestroyWindow.Call(uintptr(h)) }

// ShowWindow shows or hides a window (SW_ values).
func ShowWindow(h HWND, cmd int) { pShowWindow.Call(uintptr(h), uintptr(cmd)) }

// SetVisible shows or hides a child window without activating it.
func SetVisible(h HWND, on bool) {
	if on {
		ShowWindow(h, SW_SHOWNA)
	} else {
		ShowWindow(h, SW_HIDE)
	}
}

// MoveWindow positions a window and repaints it.
func MoveWindow(h HWND, x, y, w, ht int) {
	pMoveWindow.Call(uintptr(h), uintptr(x), uintptr(y), uintptr(max(w, 0)), uintptr(max(ht, 0)), 1)
}

// SetWindowPos positions a window (SWP_ flags).
func SetWindowPos(h, after HWND, x, y, w, ht int, flags uint32) {
	pSetWindowPos.Call(uintptr(h), uintptr(after), uintptr(x), uintptr(y), uintptr(w), uintptr(ht), uintptr(flags))
}

// ClientRect is the size of the client area.
func ClientRect(h HWND) RECT {
	var r RECT
	pGetClientRect.Call(uintptr(h), uintptr(unsafe.Pointer(&r)))
	return r
}

// WindowRect is the window's position on the screen.
func WindowRect(h HWND) RECT {
	var r RECT
	pGetWindowRect.Call(uintptr(h), uintptr(unsafe.Pointer(&r)))
	return r
}

// MapPoint converts a point between the client areas of two windows; 0
// stands for the screen.
func MapPoint(from, to HWND, x, y int) (int, int) {
	p := POINT{int32(x), int32(y)}
	pMapWindowPoints.Call(uintptr(from), uintptr(to), uintptr(unsafe.Pointer(&p)), 1)
	return int(p.X), int(p.Y)
}

// GetMessage waits for a message; it returns false on WM_QUIT.
func GetMessage(m *MSG) bool {
	r, _, _ := pGetMessageW.Call(uintptr(unsafe.Pointer(m)), 0, 0, 0)
	return int32(r) > 0
}

// PeekMessage takes a message of a given range if one is waiting.
func PeekMessage(m *MSG, h HWND, lo, hi uint32) bool {
	r, _, _ := pPeekMessageW.Call(uintptr(unsafe.Pointer(m)), uintptr(h), uintptr(lo), uintptr(hi), 1)
	return r != 0
}

// TranslateMessage turns key presses into character messages.
func TranslateMessage(m *MSG) { pTranslateMessage.Call(uintptr(unsafe.Pointer(m))) }

// DispatchMessage sends a message to its window.
func DispatchMessage(m *MSG) { pDispatchMessageW.Call(uintptr(unsafe.Pointer(m))) }

// PostQuitMessage ends the message loop.
func PostQuitMessage(code int) { pPostQuitMessage.Call(uintptr(code)) }

// PostMessage queues a message; it never blocks and may be called from
// any goroutine.
func PostMessage(h HWND, msg uint32, wp, lp uintptr) bool {
	r, _, _ := pPostMessageW.Call(uintptr(h), uintptr(msg), wp, lp)
	return r != 0
}

// SendMessage sends a message and waits for its result. An address
// converted to uintptr in the call itself stays valid during the call.
//
//go:uintptrescapes
func SendMessage(h HWND, msg uint32, wp, lp uintptr) uintptr {
	r, _, _ := pSendMessageW.Call(uintptr(h), uintptr(msg), wp, lp)
	return r
}

// SendString sends a message whose lParam is a string.
func SendString(h HWND, msg uint32, wp uintptr, s string) uintptr {
	p := UTF16(s)
	r := SendMessage(h, msg, wp, uintptr(unsafe.Pointer(p)))
	runtime.KeepAlive(p)
	return r
}

// Invalidate marks a window for repainting.
func Invalidate(h HWND) { pInvalidateRect.Call(uintptr(h), 0, 0) }

// InvalidateErase marks a window for repainting with its background.
func InvalidateErase(h HWND) { pInvalidateRect.Call(uintptr(h), 0, 1) }

// UpdateWindow repaints now if anything is marked.
func UpdateWindow(h HWND) { pUpdateWindow.Call(uintptr(h)) }

// BeginPaint starts handling WM_PAINT.
func BeginPaint(h HWND, ps *PAINTSTRUCT) HDC {
	r, _, _ := pBeginPaint.Call(uintptr(h), uintptr(unsafe.Pointer(ps)))
	return HDC(r)
}

// EndPaint finishes handling WM_PAINT.
func EndPaint(h HWND, ps *PAINTSTRUCT) { pEndPaint.Call(uintptr(h), uintptr(unsafe.Pointer(ps))) }

// GetDC gets a window's device context; release it with ReleaseDC.
func GetDC(h HWND) HDC {
	r, _, _ := pGetDC.Call(uintptr(h))
	return HDC(r)
}

// ReleaseDC releases a device context from GetDC.
func ReleaseDC(h HWND, dc HDC) { pReleaseDC.Call(uintptr(h), uintptr(dc)) }

// SetTimer starts or restarts a window timer.
func SetTimer(h HWND, id uintptr, ms int) { pSetTimer.Call(uintptr(h), id, uintptr(ms), 0) }

// KillTimer stops a window timer.
func KillTimer(h HWND, id uintptr) { pKillTimer.Call(uintptr(h), id) }

// SetFocus gives a window the keyboard focus.
func SetFocus(h HWND) { pSetFocus.Call(uintptr(h)) }

// GetFocus is the window with the focus, if it belongs to this thread.
func GetFocus() HWND {
	r, _, _ := pGetFocus.Call()
	return HWND(r)
}

// SetCapture sends all mouse input to a window until ReleaseCapture.
func SetCapture(h HWND) { pSetCapture.Call(uintptr(h)) }

// ReleaseCapture ends SetCapture.
func ReleaseCapture() { pReleaseCapture.Call() }

// KeyDown reports whether a key was down when the current message was sent.
func KeyDown(vk int) bool {
	r, _, _ := pGetKeyState.Call(uintptr(vk))
	return int16(r) < 0
}

// KeyToggled reports the state of CapsLock and the like.
func KeyToggled(vk int) bool {
	r, _, _ := pGetKeyState.Call(uintptr(vk))
	return r&1 != 0
}

// SetKeyState changes this thread's idea of which keys are down (0x80) or
// toggled (1); it is for tests.
func SetKeyState(keys *[256]byte) { pSetKeyboardState.Call(uintptr(unsafe.Pointer(keys))) }

// CursorPos is the mouse position on the screen.
func CursorPos() (x, y int) {
	var p POINT
	pGetCursorPos.Call(uintptr(unsafe.Pointer(&p)))
	return int(p.X), int(p.Y)
}

// LoadCursor loads a system cursor (IDC_ values).
func LoadCursor(id uintptr) uintptr {
	r, _, _ := pLoadCursorW.Call(0, id)
	return r
}

// SetCursor changes the mouse pointer.
func SetCursor(c uintptr) { pSetCursor.Call(c) }

// LoadIcon loads an icon resource of the program at a size; 0 if missing.
func LoadIcon(id uintptr, size int) uintptr {
	r, _, _ := pLoadImageW.Call(Instance(), id, 1, uintptr(size), uintptr(size), 0)
	return r
}

// DestroyIcon frees an icon from LoadIcon.
func DestroyIcon(i uintptr) { pDestroyIcon.Call(i) }

// TrackLeave asks for a WM_MOUSELEAVE when the mouse leaves the window.
func TrackLeave(h HWND) {
	t := struct {
		size, flags uint32
		hwnd        HWND
		hover       uint32
	}{flags: 2, hwnd: h}
	t.size = uint32(unsafe.Sizeof(t))
	pTrackMouseEvent.Call(uintptr(unsafe.Pointer(&t)))
}

// SystemMetric is GetSystemMetricsForDpi.
func SystemMetric(index, dpi int) int {
	r, _, _ := pGetSystemMetricsForDpi.Call(uintptr(index), uintptr(dpi))
	return int(int32(r))
}

// WheelLines is the user's setting for lines per wheel notch.
func WheelLines() int {
	var n uint32
	pSystemParametersInfoW.Call(0x0068, 0, uintptr(unsafe.Pointer(&n)), 0)
	if n == 0 || n > 100 {
		return 3
	}
	return int(n)
}

// MessageFont is the system's dialog font at a DPI.
func MessageFont(dpi int) LOGFONT {
	var m NONCLIENTMETRICS
	m.Size = uint32(unsafe.Sizeof(m))
	pSystemParametersInfoForD.Call(0x0029, uintptr(m.Size), uintptr(unsafe.Pointer(&m)), 0, uintptr(dpi))
	return m.MessageFont
}

// WindowDPI is the DPI a window is shown at.
func WindowDPI(h HWND) int {
	r, _, _ := pGetDpiForWindow.Call(uintptr(h))
	if r == 0 {
		return 96
	}
	return int(r)
}

// SystemDPI is the DPI of the primary monitor at logon.
func SystemDPI() int {
	r, _, _ := pGetDpiForSystem.Call()
	if r == 0 {
		return 96
	}
	return int(r)
}

// SetText sets a window's title or a control's text.
func SetText(h HWND, s string) {
	pSetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(UTF16(s))))
}

// Text gets a window's title or a control's text.
func Text(h HWND) string {
	n, _, _ := pGetWindowTextLengthW.Call(uintptr(h))
	b := make([]uint16, n+1)
	pGetWindowTextW.Call(uintptr(h), uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	return windows.UTF16ToString(b)
}

// Enable enables or disables a window.
func Enable(h HWND, on bool) { pEnableWindow.Call(uintptr(h), b2u(on)) }

// IsEnabled reports whether a window is enabled.
func IsEnabled(h HWND) bool {
	r, _, _ := pIsWindowEnabled.Call(uintptr(h))
	return r != 0
}

// IsVisible reports whether a window and its parents are shown.
func IsVisible(h HWND) bool {
	r, _, _ := pIsWindowVisible.Call(uintptr(h))
	return r != 0
}

// Parent is a window's parent or owner.
func Parent(h HWND) HWND {
	r, _, _ := pGetParent.Call(uintptr(h))
	return HWND(r)
}

// MessageBox shows a message and returns the button chosen (ID values).
func MessageBox(owner HWND, text, title string, flags uint32) int {
	r, _, _ := pMessageBoxW.Call(uintptr(owner), uintptr(unsafe.Pointer(UTF16(text))), uintptr(unsafe.Pointer(UTF16(title))), uintptr(flags))
	return int(r)
}

// MessageBeep plays the default sound.
func MessageBeep() { pMessageBeep.Call(0) }

// Placement gets a window's placement.
func Placement(h HWND) WINDOWPLACEMENT {
	var p WINDOWPLACEMENT
	p.Length = uint32(unsafe.Sizeof(p))
	pGetWindowPlacement.Call(uintptr(h), uintptr(unsafe.Pointer(&p)))
	return p
}

// SetPlacement sets a window's placement.
func SetPlacement(h HWND, p WINDOWPLACEMENT) {
	p.Length = uint32(unsafe.Sizeof(p))
	pSetWindowPlacement.Call(uintptr(h), uintptr(unsafe.Pointer(&p)))
}

// OnScreen reports whether any monitor shows part of r.
func OnScreen(r RECT) bool {
	m, _, _ := pMonitorFromRect.Call(uintptr(unsafe.Pointer(&r)), 0)
	return m != 0
}

// SetVScroll sets a window's vertical scroll bar: total lines, lines per
// page and the first line shown. The bar is disabled, not hidden, when
// everything fits.
func SetVScroll(h HWND, total, page, pos int) {
	si := SCROLLINFO{Mask: 0x1 | 0x2 | 0x4 | 0x8, Max: int32(max(total-1, 0)), Page: uint32(max(page, 0)), Pos: int32(pos)}
	si.Size = uint32(unsafe.Sizeof(si))
	pSetScrollInfo.Call(uintptr(h), 1, uintptr(unsafe.Pointer(&si)), 1)
}

// VScrollTrack is the position of the thumb while it is being dragged.
func VScrollTrack(h HWND) int {
	si := SCROLLINFO{Mask: 0x10}
	si.Size = uint32(unsafe.Sizeof(si))
	pGetScrollInfo.Call(uintptr(h), 1, uintptr(unsafe.Pointer(&si)))
	return int(si.TrackPos)
}

// SetHScroll sets a window's horizontal scroll bar and shows or hides it.
func SetHScroll(h HWND, show bool, total, page, pos int) {
	si := SCROLLINFO{Mask: 0x1 | 0x2 | 0x4, Max: int32(max(total-1, 0)), Page: uint32(max(page, 0)), Pos: int32(pos)}
	si.Size = uint32(unsafe.Sizeof(si))
	if show {
		pSetScrollInfo.Call(uintptr(h), SB_HORZ, uintptr(unsafe.Pointer(&si)), 1)
	}
	pShowScrollBar.Call(uintptr(h), SB_HORZ, b2u(show))
}

// HScrollTrack is the position of the horizontal thumb while it is dragged.
func HScrollTrack(h HWND) int {
	si := SCROLLINFO{Mask: 0x10}
	si.Size = uint32(unsafe.Sizeof(si))
	pGetScrollInfo.Call(uintptr(h), SB_HORZ, uintptr(unsafe.Pointer(&si)))
	return int(si.TrackPos)
}

// VScrollInfo reads the vertical scroll bar.
func VScrollInfo(h HWND) (total, page, pos int) {
	si := SCROLLINFO{Mask: 0x1 | 0x2 | 0x4}
	si.Size = uint32(unsafe.Sizeof(si))
	pGetScrollInfo.Call(uintptr(h), 1, uintptr(unsafe.Pointer(&si)))
	return int(si.Max), int(si.Page), int(si.Pos)
}

// CreateMenu makes an empty menu bar.
func CreateMenu() HMENU {
	r, _, _ := pCreateMenu.Call()
	return HMENU(r)
}

// CreatePopupMenu makes an empty drop-down menu.
func CreatePopupMenu() HMENU {
	r, _, _ := pCreatePopupMenu.Call()
	return HMENU(r)
}

// AppendMenu adds a command to a menu; an empty text adds a separator.
func AppendMenu(m HMENU, id int, text string) {
	if text == "" {
		pAppendMenuW.Call(uintptr(m), 0x800, 0, 0)
		return
	}
	pAppendMenuW.Call(uintptr(m), 0, uintptr(id), uintptr(unsafe.Pointer(UTF16(text))))
}

// AppendSubMenu adds a drop-down menu to a menu.
func AppendSubMenu(m, sub HMENU, text string) {
	pAppendMenuW.Call(uintptr(m), 0x10, uintptr(sub), uintptr(unsafe.Pointer(UTF16(text))))
}

// ClearMenu removes every item of a menu.
func ClearMenu(m HMENU) {
	for MenuCount(m) > 0 {
		if r, _, _ := pDeleteMenu.Call(uintptr(m), 0, 0x400); r == 0 {
			return
		}
	}
}

// DestroyMenu frees a menu that no window owns.
func DestroyMenu(m HMENU) { pDestroyMenu.Call(uintptr(m)) }

// SetMenu gives a window its menu bar.
func SetMenu(h HWND, m HMENU) { pSetMenu.Call(uintptr(h), uintptr(m)) }

// DrawMenuBar repaints a changed menu bar.
func DrawMenuBar(h HWND) { pDrawMenuBar.Call(uintptr(h)) }

// MenuCount is the number of items in a menu.
func MenuCount(m HMENU) int {
	r, _, _ := pGetMenuItemCount.Call(uintptr(m))
	return int(int32(r))
}

// MenuItemID is the command ID at a position; -1 for a submenu and 0 for
// a separator.
func MenuItemID(m HMENU, pos int) int {
	r, _, _ := pGetMenuItemID.Call(uintptr(m), uintptr(pos))
	return int(int32(r))
}

// SubMenu is the submenu at a position, or 0.
func SubMenu(m HMENU, pos int) HMENU {
	r, _, _ := pGetSubMenu.Call(uintptr(m), uintptr(pos))
	return HMENU(r)
}

// SetMenuItem sets the look of a command: enabled, checked, and whether
// the mark is a radio bullet.
func SetMenuItem(m HMENU, id int, enabled, checked, radio bool) {
	mi := MENUITEMINFO{Mask: 0x1 | 0x100, ID: uint32(id)} // MIIM_STATE | MIIM_FTYPE
	if !enabled {
		mi.State |= 0x3
	}
	if checked {
		mi.State |= 0x8
	}
	if radio {
		mi.Type |= 0x200
	}
	mi.Size = uint32(unsafe.Sizeof(mi))
	pSetMenuItemInfoW.Call(uintptr(m), uintptr(id), 0, uintptr(unsafe.Pointer(&mi)))
}

// TrackPopup shows a context menu at a screen position. The choice arrives
// as WM_COMMAND.
func TrackPopup(m HMENU, owner HWND, x, y int) {
	pTrackPopupMenu.Call(uintptr(m), 0x2, uintptr(x), uintptr(y), 0, uintptr(owner), 0)
}

// CreateAccelerators makes an accelerator table.
func CreateAccelerators(a []ACCEL) uintptr {
	if len(a) == 0 {
		return 0
	}
	r, _, _ := pCreateAcceleratorTableW.Call(uintptr(unsafe.Pointer(&a[0])), uintptr(len(a)))
	return r
}

// TranslateAccelerator handles a message that matches an accelerator.
func TranslateAccelerator(h HWND, table uintptr, m *MSG) bool {
	r, _, _ := pTranslateAcceleratorW.Call(uintptr(h), table, uintptr(unsafe.Pointer(m)))
	return r != 0
}

// DoubleClickTime is the double-click interval in milliseconds.
func DoubleClickTime() int {
	r, _, _ := pGetDoubleClickTime.Call()
	return int(r)
}

// CaretBlinkTime is the cursor blink interval in milliseconds, or 0 if the
// user has turned blinking off.
func CaretBlinkTime() int {
	r, _, _ := pGetCaretBlinkTime.Call()
	if uint32(r) == 0xffffffff {
		return 0
	}
	return int(r)
}

// SysColor is a system colour as 0xRRGGBB.
func SysColor(i int) uint32 {
	r, _, _ := pGetSysColor.Call(uintptr(i))
	return BGR(uint32(r))
}

// SysColorBrush is a shared brush of a system colour.
func SysColorBrush(i int) HGDIOBJ {
	r, _, _ := pGetSysColorBrush.Call(uintptr(i))
	return HGDIOBJ(r)
}

// TickCount is the time since boot in milliseconds.
func TickCount() int64 {
	r, _, _ := pGetTickCount64.Call()
	return int64(r)
}

// ShellOpen opens a file, folder or link as Explorer would.
func ShellOpen(owner HWND, target string) bool {
	r, _, _ := pShellExecuteW.Call(uintptr(owner), 0, uintptr(unsafe.Pointer(UTF16(target))), 0, 0, SW_SHOWNORMAL)
	return r > 32
}

// ShellReveal shows a file in a window of the Explorer.
func ShellReveal(owner HWND, path string) bool {
	r, _, _ := pShellExecuteW.Call(uintptr(owner), 0, uintptr(unsafe.Pointer(UTF16("explorer.exe"))),
		uintptr(unsafe.Pointer(UTF16(`/select,"`+path+`"`))), 0, SW_SHOWNORMAL)
	return r > 32
}

var (
	subclassProcs = map[uintptr]func(h HWND, msg uint32, wp, lp uintptr) (uintptr, bool){}
	subclassCB    uintptr
)

// Subclass lets f see a control's messages first; f returns false to pass
// a message on. Call it on the UI thread.
func Subclass(h HWND, f func(h HWND, msg uint32, wp, lp uintptr) (uintptr, bool)) {
	if subclassCB == 0 {
		subclassCB = windows.NewCallback(func(h HWND, msg uint32, wp, lp, id, ref uintptr) uintptr {
			if f := subclassProcs[uintptr(h)]; f != nil {
				if r, ok := f(h, msg, wp, lp); ok {
					return r
				}
			}
			if msg == WM_NCDESTROY {
				delete(subclassProcs, uintptr(h))
			}
			r, _, _ := pDefSubclassProc.Call(uintptr(h), uintptr(msg), wp, lp)
			return r
		})
	}
	subclassProcs[uintptr(h)] = f
	pSetWindowSubclass.Call(uintptr(h), subclassCB, 1, 0)
}

// NextChild is the child window of parent that comes after h, or the first
// for 0; it returns 0 after the last.
func NextChild(parent, h HWND) HWND {
	r, _, _ := pFindWindowExW.Call(uintptr(parent), uintptr(h), 0, 0)
	return HWND(r)
}

// IsChild reports whether h is a descendant of parent.
func IsChild(parent, h HWND) bool {
	r, _, _ := pIsChild.Call(uintptr(parent), uintptr(h))
	return r != 0
}

// Redirected reports whether f, a standard stream of the program, leads to a
// file or a pipe. A window program is often given none, or one that leads
// nowhere.
func Redirected(f *os.File) bool {
	t, err := windows.GetFileType(windows.Handle(f.Fd()))
	return err == nil && (t == windows.FILE_TYPE_DISK || t == windows.FILE_TYPE_PIPE)
}

// Resources counts the process's GDI and USER handles.
func Resources() (gdi, user int) {
	p := ^uintptr(0) // this process
	g, _, _ := pGetGuiResources.Call(p, 0)
	u, _, _ := pGetGuiResources.Call(p, 1)
	return int(g), int(u)
}
