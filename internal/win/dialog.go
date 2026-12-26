//go:build windows

package win

import (
	"encoding/binary"
	"strconv"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	pDialogBoxIndirectParamW    = user32.NewProc("DialogBoxIndirectParamW")
	pCreateDialogIndirectParamW = user32.NewProc("CreateDialogIndirectParamW")
	pEndDialog                  = user32.NewProc("EndDialog")
	pGetDlgItem                 = user32.NewProc("GetDlgItem")
	pIsDialogMessageW           = user32.NewProc("IsDialogMessageW")
	pMapDialogRect              = user32.NewProc("MapDialogRect")
	pSetWindowLongPtrW          = user32.NewProc("SetWindowLongPtrW")
)

// Item is one control of a dialog. Position and size are in dialog units.
type Item struct {
	Class      string
	ID         int // -1 for a control that is never addressed
	Text       string
	X, Y, W, H int
	Style      uint32 // WS_CHILD and WS_VISIBLE are added
	ExStyle    uint32
}

// Dialog describes a dialog box: its size in dialog units, its controls
// in tab order, and what to do on events. The callbacks run on the UI thread.
//
// The Label, Edit, Combo... methods append controls and return the dialog
// so that calls can be chained.
type Dialog struct {
	Title string
	W, H  int
	Style uint32 // extra window styles
	Items []Item

	// OnInit is called before the dialog is shown, to fill in the controls.
	OnInit func(d *Dlg)
	// OnCommand is called for buttons and control notifications (code is
	// BN_CLICKED, EN_CHANGE...). If it returns false, OK and Cancel close
	// the dialog with their ID as the result.
	OnCommand func(d *Dlg, id, code int) bool
	// OnNotify is called for WM_NOTIFY; its result goes back to the control.
	OnNotify func(d *Dlg, h *NMHDR, lp uintptr) uintptr
	// OnMessage sees every other message; ok reports that it was handled.
	OnMessage func(d *Dlg, msg uint32, wp, lp uintptr) (r uintptr, ok bool)
	// OnDestroy is called when the dialog window goes away.
	OnDestroy func(d *Dlg)
}

// Add appends a control of any class.
func (t *Dialog) Add(it Item) *Dialog {
	t.Items = append(t.Items, it)
	return t
}

// Label adds static text. A "&" in it gives the next control a shortcut.
func (t *Dialog) Label(id int, text string, x, y, w int) *Dialog {
	return t.Add(Item{Class: WC_STATIC, ID: id, Text: text, X: x, Y: y, W: w, H: 8})
}

// Group adds a titled frame. Add it before the controls it surrounds.
func (t *Dialog) Group(id int, text string, x, y, w, h int) *Dialog {
	return t.Add(Item{Class: WC_BUTTON, ID: id, Text: text, X: x, Y: y, W: w, H: h, Style: BS_GROUPBOX})
}

// Edit adds a one-line text field; style adds ES_ flags such as ES_NUMBER.
func (t *Dialog) Edit(id, x, y, w int, style uint32) *Dialog {
	return t.Add(Item{Class: WC_EDIT, ID: id, X: x, Y: y, W: w, H: 13, Style: WS_TABSTOP | ES_AUTOHSCROLL | style, ExStyle: WS_EX_CLIENTEDGE})
}

// Check adds a check box.
func (t *Dialog) Check(id int, text string, x, y, w int) *Dialog {
	return t.Add(Item{Class: WC_BUTTON, ID: id, Text: text, X: x, Y: y, W: w, H: 10, Style: WS_TABSTOP | BS_AUTOCHECKBOX})
}

// Radio adds a radio button; first starts a new group.
func (t *Dialog) Radio(id int, text string, x, y, w int, first bool) *Dialog {
	st := uint32(BS_AUTORADIOBUTTON)
	if first {
		st |= WS_GROUP | WS_TABSTOP
	}
	return t.Add(Item{Class: WC_BUTTON, ID: id, Text: text, X: x, Y: y, W: w, H: 10, Style: st})
}

// Combo adds a drop-down list.
func (t *Dialog) Combo(id, x, y, w int) *Dialog {
	return t.Add(Item{Class: WC_COMBOBOX, ID: id, X: x, Y: y, W: w, H: 160, Style: WS_TABSTOP | WS_VSCROLL | CBS_DROPDOWNLIST})
}

// ComboEdit adds a drop-down list whose text can also be typed.
func (t *Dialog) ComboEdit(id, x, y, w int) *Dialog {
	return t.Add(Item{Class: WC_COMBOBOX, ID: id, X: x, Y: y, W: w, H: 160, Style: WS_TABSTOP | WS_VSCROLL | CBS_DROPDOWN | CBS_AUTOHSCROLL})
}

// Button adds a push button.
func (t *Dialog) Button(id int, text string, x, y, w int) *Dialog {
	return t.Add(Item{Class: WC_BUTTON, ID: id, Text: text, X: x, Y: y, W: w, H: 14, Style: WS_TABSTOP})
}

// OKCancel adds the two usual buttons at the bottom right.
func (t *Dialog) OKCancel() *Dialog {
	t.Add(Item{Class: WC_BUTTON, ID: IDOK, Text: "OK", X: t.W - 114, Y: t.H - 21, W: 50, H: 14, Style: WS_TABSTOP | BS_DEFPUSHBUTTON})
	return t.Button(IDCANCEL, "Cancel", t.W-57, t.H-21, 50)
}

// List adds a list view that shows one selected row.
func (t *Dialog) List(id, x, y, w, h int, style uint32) *Dialog {
	return t.Add(Item{Class: WC_LISTVIEW, ID: id, X: x, Y: y, W: w, H: h, Style: WS_TABSTOP | LVS_REPORT | LVS_SINGLESEL | LVS_SHOWSELALWAYS | LVS_NOSORTHEADER | style, ExStyle: WS_EX_CLIENTEDGE})
}

// Multi adds a text field of several lines.
func (t *Dialog) Multi(id, x, y, w, h int, style uint32) *Dialog {
	return t.Add(Item{Class: WC_EDIT, ID: id, X: x, Y: y, W: w, H: h, ExStyle: WS_EX_CLIENTEDGE,
		Style: WS_TABSTOP | WS_VSCROLL | ES_MULTILINE | ES_AUTOVSCROLL | style})
}

// Para adds static text of a given height, which wraps.
func (t *Dialog) Para(id int, text string, x, y, w, h int) *Dialog {
	return t.Add(Item{Class: WC_STATIC, ID: id, Text: text, X: x, Y: y, W: w, H: h, Style: SS_NOPREFIX})
}

// Drawn adds an area that the dialog paints on WM_DRAWITEM.
func (t *Dialog) Drawn(id, x, y, w, h int) *Dialog {
	return t.Add(Item{Class: WC_STATIC, ID: id, X: x, Y: y, W: w, H: h, Style: SS_OWNERDRAW})
}

// Default makes the last item added the default button.
func (t *Dialog) Default() *Dialog {
	t.Items[len(t.Items)-1].Style |= BS_DEFPUSHBUTTON
	return t
}

// template builds the DLGTEMPLATEEX and its items.
func (t *Dialog) template(style, exStyle uint32) []byte {
	le := binary.LittleEndian
	var b []byte
	u16 := func(vs ...int) {
		for _, v := range vs {
			b = le.AppendUint16(b, uint16(v))
		}
	}
	u32 := func(vs ...uint32) {
		for _, v := range vs {
			b = le.AppendUint32(b, v)
		}
	}
	str := func(s string) {
		for _, c := range utf16.Encode([]rune(strings.ReplaceAll(s, "\x00", ""))) {
			b = le.AppendUint16(b, c)
		}
		b = append(b, 0, 0)
	}
	u16(1, 0xffff)
	u32(0, exStyle, style|DS_SHELLFONT)
	u16(len(t.Items), 0, 0, t.W, t.H)
	u16(0, 0) // no menu, standard class
	str(t.Title)
	u16(9, 400)
	b = append(b, 0, 1) // upright, default character set
	str("Segoe UI")
	for _, it := range t.Items {
		for len(b)%4 != 0 {
			b = append(b, 0)
		}
		u32(0, it.ExStyle, it.Style|WS_CHILD|WS_VISIBLE)
		u16(it.X, it.Y, it.W, it.H)
		u32(uint32(int32(it.ID)))
		str(it.Class)
		str(it.Text)
		u16(0)
	}
	return b
}

// Dlg is an open dialog.
type Dlg struct {
	Hwnd   HWND
	t      *Dialog
	modal  bool
	child  bool
	serial int // order of opening
	Result int // of a modeless dialog, once closed
}

// All of these are used on the UI thread only.
var (
	dlgs       = map[HWND]*Dlg{}
	dlgPending []*Dlg // created, but WM_INITDIALOG not yet seen
	modeless   []*Dlg
	dlgCB      uintptr
	dlgCount   int
)

func dlgCallback() uintptr {
	if dlgCB == 0 {
		dlgCB = windows.NewCallback(dlgProc)
	}
	return dlgCB
}

func dlgProc(h HWND, msg uint32, wp, lp uintptr) uintptr {
	d := dlgs[h]
	if msg == WM_INITDIALOG && d == nil && len(dlgPending) > 0 {
		d = dlgPending[len(dlgPending)-1]
		dlgPending = dlgPending[:len(dlgPending)-1]
		d.Hwnd = h
		dlgs[h] = d
		dlgCount++
		d.serial = dlgCount
		if !d.child {
			d.centre()
		}
		if d.t.OnInit != nil {
			d.t.OnInit(d)
		}
		if d.child {
			return 0 // leave the focus alone
		}
		return 1
	}
	if d == nil {
		return 0
	}
	result := func(r uintptr) uintptr {
		pSetWindowLongPtrW.Call(uintptr(h), 0, r) // DWLP_MSGRESULT
		return 1
	}
	switch msg {
	case WM_COMMAND:
		id, code := LoWord(wp), HiWord(wp)
		if d.t.OnCommand != nil && d.t.OnCommand(d, id, code) {
			return 1
		}
		if (id == IDOK || id == IDCANCEL) && code == BN_CLICKED && !d.child {
			d.End(id)
			return 1
		}
		return 0
	case WM_NOTIFY:
		if d.t.OnNotify != nil {
			return result(d.t.OnNotify(d, Notification(lp), lp))
		}
		return 0
	case WM_DESTROY:
		if d.t.OnDestroy != nil {
			d.t.OnDestroy(d)
		}
		delete(dlgs, h)
		for i, m := range modeless {
			if m == d {
				modeless = append(modeless[:i:i], modeless[i+1:]...)
				break
			}
		}
		return 0
	}
	if d.t.OnMessage != nil {
		if r, ok := d.t.OnMessage(d, msg, wp, lp); ok {
			switch msg {
			case WM_CTLCOLOREDIT, WM_CTLCOLORDLG, WM_CTLCOLORSTATIC:
				return r // these return their brush directly
			}
			return result(r)
		}
	}
	return 0
}

// centre puts the dialog over the middle of its owner.
func (d *Dlg) centre() {
	if Offscreen {
		SetWindowPos(d.Hwnd, 0, -20000, 0, 0, 0, SWP_NOSIZE|SWP_NOZORDER|SWP_NOACTIVATE)
		return
	}
	owner := Parent(d.Hwnd)
	if owner == 0 {
		return
	}
	o, r := WindowRect(owner), WindowRect(d.Hwnd)
	x, y := int(o.Left)+(o.W()-r.W())/2, int(o.Top)+(o.H()-r.H())/2
	if OnScreen(Rect(x, y, r.W(), 40)) { // the title bar must stay reachable
		SetWindowPos(d.Hwnd, 0, x, y, 0, 0, SWP_NOSIZE|SWP_NOZORDER|SWP_NOACTIVATE)
	}
}

// Run shows a modal dialog and returns the value given to End, or -1 if
// the dialog could not be created.
func (t *Dialog) Run(owner HWND) int {
	d := &Dlg{t: t, modal: true}
	b := t.template(t.Style|WS_POPUP|WS_CAPTION|WS_SYSMENU|DS_MODALFRAME|DS_CENTER, 0)
	n := len(dlgPending)
	dlgPending = append(dlgPending, d)
	r, _, _ := pDialogBoxIndirectParamW.Call(Instance(), uintptr(unsafe.Pointer(&b[0])), uintptr(owner), dlgCallback(), 0)
	dlgPending = dlgPending[:min(n, len(dlgPending))]
	return int(int32(r))
}

// Open shows a modeless dialog. It gets Tab, Enter and Esc handling as
// long as the message loop calls DialogMessage.
func (t *Dialog) Open(owner HWND) *Dlg {
	d := t.create(owner, t.Style|WS_POPUP|WS_CAPTION|WS_SYSMENU|DS_MODALFRAME|DS_CENTER, 0, false)
	if d != nil {
		modeless = append(modeless, d)
		if Offscreen {
			ShowWindow(d.Hwnd, SW_SHOWNA)
		} else {
			ShowWindow(d.Hwnd, SW_SHOW)
		}
	}
	return d
}

// Child creates the dialog as a borderless page inside another dialog or
// window, hidden, with its corner at (x, y) in pixels of the parent. Its
// controls take part in the parent dialog's tab order.
func (t *Dialog) Child(parent HWND, x, y int) *Dlg {
	d := t.create(parent, t.Style|WS_CHILD|DS_CONTROL, WS_EX_CONTROLPARENT, true)
	if d != nil {
		// on top of its siblings, so that a frame behind it does not cover it
		SetWindowPos(d.Hwnd, 0, x, y, 0, 0, SWP_NOSIZE|SWP_NOACTIVATE)
	}
	return d
}

func (t *Dialog) create(parent HWND, style, exStyle uint32, child bool) *Dlg {
	d := &Dlg{t: t, child: child}
	b := t.template(style, exStyle)
	n := len(dlgPending)
	dlgPending = append(dlgPending, d)
	r, _, _ := pCreateDialogIndirectParamW.Call(Instance(), uintptr(unsafe.Pointer(&b[0])), uintptr(parent), dlgCallback(), 0)
	dlgPending = dlgPending[:min(n, len(dlgPending))]
	if r == 0 {
		return nil
	}
	return d
}

// DialogKeys gives a window that holds controls the keyboard handling of a
// dialog: Tab, Alt+letter. It reports whether the message was used up.
func DialogKeys(h HWND, m *MSG) bool {
	r, _, _ := pIsDialogMessageW.Call(uintptr(h), uintptr(unsafe.Pointer(m)))
	return r != 0
}

// DialogMessage gives open modeless dialogs their keyboard handling; the
// message loop skips a message for which it returns true.
func DialogMessage(m *MSG) bool {
	for _, d := range modeless {
		if DialogKeys(d.Hwnd, m) {
			return true
		}
	}
	return false
}

// End closes the dialog; Run returns result.
func (d *Dlg) End(result int) {
	d.Result = result
	if d.modal {
		pEndDialog.Call(uintptr(d.Hwnd), uintptr(result))
	} else {
		DestroyWindow(d.Hwnd)
	}
}

// Units converts dialog units to pixels.
func (d *Dlg) Units(x, y int) (int, int) {
	r := RECT{Right: int32(x), Bottom: int32(y)}
	pMapDialogRect.Call(uintptr(d.Hwnd), uintptr(unsafe.Pointer(&r)))
	return int(r.Right), int(r.Bottom)
}

// Item is the window of a control.
func (d *Dlg) Item(id int) HWND {
	r, _, _ := pGetDlgItem.Call(uintptr(d.Hwnd), uintptr(id))
	return HWND(r)
}

// Show shows or hides the dialog window (for child pages).
func (d *Dlg) Show(on bool) { SetVisible(d.Hwnd, on) }

// Text gets the text of a control.
func (d *Dlg) Text(id int) string { return Text(d.Item(id)) }

// SetText sets the text of a control.
func (d *Dlg) SetText(id int, s string) { SetText(d.Item(id), s) }

// Int reads a control as a decimal number.
func (d *Dlg) Int(id int) (int, bool) {
	n, err := strconv.Atoi(strings.TrimSpace(d.Text(id)))
	return n, err == nil
}

// SetInt shows a number in a control.
func (d *Dlg) SetInt(id, n int) { d.SetText(id, strconv.Itoa(n)) }

// Checked reads a check box or radio button.
func (d *Dlg) Checked(id int) bool { return SendMessage(d.Item(id), BM_GETCHECK, 0, 0) == 1 }

// SetChecked sets a check box or radio button.
func (d *Dlg) SetChecked(id int, on bool) { SendMessage(d.Item(id), BM_SETCHECK, b2u(on), 0) }

// Enable enables or disables controls. The focus moves on from one that is
// disabled, or the keyboard would stop working in the dialog.
func (d *Dlg) Enable(on bool, ids ...int) {
	for _, id := range ids {
		h := d.Item(id)
		if !on && h != 0 {
			if f := GetFocus(); f == h || IsChild(h, f) {
				root := d.Hwnd
				if d.child {
					root = Parent(root)
				}
				SendMessage(root, WM_NEXTDLGCTL, 0, 0)
			}
		}
		Enable(h, on)
	}
}

// Enabled reports whether a control is enabled.
func (d *Dlg) Enabled(id int) bool { return IsEnabled(d.Item(id)) }

// Focus moves the focus to a control, selecting the text of an edit.
func (d *Dlg) Focus(id int) { SendMessage(d.Hwnd, WM_NEXTDLGCTL, uintptr(d.Item(id)), 1) }

// SetCombo replaces the choices of a combo box and selects one (-1: none).
func (d *Dlg) SetCombo(id int, items []string, sel int) {
	h := d.Item(id)
	// adding is slow otherwise: the control redraws, and fits the list to
	// its entries as long as fewer than the "minimum visible" are there
	visible := SendMessage(h, CB_GETMINVISIBLE, 0, 0)
	SendMessage(h, CB_SETMINVISIBLE, 1, 0)
	SendMessage(h, WM_SETREDRAW, 0, 0)
	SendMessage(h, CB_RESETCONTENT, 0, 0)
	for _, s := range items {
		SendString(h, CB_ADDSTRING, 0, s)
	}
	SendMessage(h, WM_SETREDRAW, 1, 0)
	SendMessage(h, CB_SETMINVISIBLE, visible, 0)
	SendMessage(h, CB_SETCURSEL, uintptr(sel), 0)
	Invalidate(h)
}

// ComboSel is the selected index of a combo box, or -1.
func (d *Dlg) ComboSel(id int) int { return int(int32(SendMessage(d.Item(id), CB_GETCURSEL, 0, 0))) }

// SetComboSel selects a choice of a combo box.
func (d *Dlg) SetComboSel(id, sel int) { SendMessage(d.Item(id), CB_SETCURSEL, uintptr(sel), 0) }

// Error shows a problem with the dialog's input and puts the focus on the
// control concerned (0: none).
func (d *Dlg) Error(id int, msg string) {
	if ErrorHook != nil {
		ErrorHook(msg)
	} else {
		MessageBox(d.Hwnd, msg, Text(d.Hwnd), MB_OK|MB_ICONWARNING)
	}
	if id != 0 {
		d.Focus(id)
	}
}

// Offscreen makes new dialogs appear far outside the screen and not take
// the focus. It is for tests.
var Offscreen bool

// ErrorHook, if set, takes the messages of Dlg.Error instead of a message
// box. It is for tests.
var ErrorHook func(msg string)

// ActiveDialog is the dialog opened last that is still open, pages left
// out, or nil. It is for tests.
func ActiveDialog() *Dlg {
	var last *Dlg
	for _, d := range dlgs {
		if !d.child && (last == nil || d.serial > last.serial) {
			last = d
		}
	}
	return last
}

// Template is what the dialog was made from.
func (d *Dlg) Template() *Dialog { return d.t }
