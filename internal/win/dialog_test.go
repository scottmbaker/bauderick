//go:build windows

package win

import (
	"encoding/binary"
	"runtime"
	"testing"
	"unicode/utf16"
)

// TestChildPage opens a modeless dialog with a page inside it, as an
// options dialog does, and checks its controls, Tab order and closing.
func TestChildPage(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	InitCommonControls()

	const idTree, idEdit, idCheck, idCombo = 100, 101, 102, 103
	selected, pageGone := -1, false
	page := &Dialog{W: 100, H: 60}
	page.Edit(idEdit, 5, 5, 60, 0).Check(idCheck, "Check", 5, 22, 60).Combo(idCombo, 5, 36, 60)
	page.OnInit = func(d *Dlg) {
		d.SetInt(idEdit, 42)
		d.SetChecked(idCheck, true)
		d.SetCombo(idCombo, []string{"one", "two"}, 1)
	}
	page.OnDestroy = func(*Dlg) { pageGone = true }

	box := &Dialog{Title: "Test", W: 200, H: 100}
	box.Add(Item{Class: WC_TREEVIEW, ID: idTree, X: 5, Y: 5, W: 80, H: 60, Style: WS_TABSTOP | TVS_HASBUTTONS}).OKCancel()
	box.OnNotify = func(d *Dlg, h *NMHDR, lp uintptr) uintptr {
		if h.ID == idTree && h.Code == TVN_SELCHANGED {
			selected = TreeSelected(lp)
		}
		return 0
	}
	d := box.Open(0)
	if d == nil {
		t.Fatal("no dialog")
	}
	x, y := d.Units(90, 5)
	p := page.Child(d.Hwnd, x, y)
	if p == nil {
		t.Fatal("no page")
	}
	p.Show(true)
	if n, ok := p.Int(idEdit); n != 42 || !ok || !p.Checked(idCheck) || p.ComboSel(idCombo) != 1 || p.Text(idCombo) != "two" {
		t.Error("the page's controls do not hold what OnInit set")
	}
	tree := d.Item(idTree)
	root := TreeAdd(tree, 0, "Root", 7)
	leaf := TreeAdd(tree, root, "Leaf", 8)
	TreeExpand(tree, root)
	if TreeSelect(tree, leaf); selected != 8 {
		t.Errorf("tree selection reported %d, want 8", selected)
	}

	// Tab must visit the page's controls as well as the dialog's own
	d.Focus(idTree)
	seen := map[HWND]bool{}
	for i := 0; i < 8; i++ {
		seen[GetFocus()] = true
		if !DialogMessage(&MSG{Hwnd: GetFocus(), Message: WM_KEYDOWN, WParam: VK_TAB}) {
			t.Fatal("Tab was not handled")
		}
	}
	for name, h := range map[string]HWND{"edit": p.Item(idEdit), "check": p.Item(idCheck), "combo": p.Item(idCombo), "tree": tree, "OK": d.Item(IDOK)} {
		if !seen[h] {
			t.Errorf("Tab never reached the %s", name)
		}
	}
	DialogMessage(&MSG{Hwnd: d.Item(IDOK), Message: WM_KEYDOWN, WParam: VK_ESCAPE})
	var m MSG
	for PeekMessage(&m, 0, 0, 0) {
		if !DialogMessage(&m) {
			DispatchMessage(&m)
		}
	}
	if d.Result != IDCANCEL || !pageGone || len(modeless) != 0 || len(dlgs) != 0 {
		t.Errorf("after Esc: result %d, page gone %v, %d modeless, %d open", d.Result, pageGone, len(modeless), len(dlgs))
	}
}

// TestTemplate reads a template back. Windows expects every item to begin at
// a multiple of 4 bytes, whatever the lengths of the texts before it.
func TestTemplate(t *testing.T) {
	d := &Dialog{Title: "Odd", W: 200, H: 100}
	for i, text := range []string{"", "a", "ab", "abc", "abcd", "\u00e9\U0001f600"} {
		d.Label(100+i, text, i, 2*i, 50)
	}
	b := d.template(0, 0)
	at := 0
	u16 := func() int { at += 2; return int(binary.LittleEndian.Uint16(b[at-2:])) }
	str := func() string {
		var u []uint16
		for {
			c := u16()
			if c == 0 {
				return string(utf16.Decode(u))
			}
			u = append(u, uint16(c))
		}
	}
	at = 16 // version, help ID and styles
	if n, x, y, w, h := u16(), u16(), u16(), u16(), u16(); n != len(d.Items) || x != 0 || y != 0 || w != 200 || h != 100 {
		t.Fatalf("%d items, at %d, %d, %d by %d", n, x, y, w, h)
	}
	at += 4 // no menu, standard class
	if s := str(); s != "Odd" {
		t.Errorf("title %q", s)
	}
	at += 6 // size, weight, italic and character set
	if s := str(); s != "Segoe UI" {
		t.Errorf("font %q", s)
	}
	for i, it := range d.Items {
		at = (at + 3) &^ 3
		at += 12 // help ID and styles
		x, y, w, h := u16(), u16(), u16(), u16()
		id := u16() | u16()<<16
		if x != it.X || y != it.Y || w != it.W || h != it.H || id != it.ID {
			t.Fatalf("item %d: control %d at %d, %d, %d by %d", i, id, x, y, w, h)
		}
		if class, text := str(), str(); class != it.Class || text != it.Text {
			t.Errorf("item %d: %q of class %q", i, text, class)
		}
		at += 2 // no creation data
	}
	if at != len(b) {
		t.Errorf("%d bytes, read %d", len(b), at)
	}
}
