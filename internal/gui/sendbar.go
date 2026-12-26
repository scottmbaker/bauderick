//go:build windows

package gui

import (
	"fmt"
	"slices"

	"bauderick/internal/profile"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// Controls of the send bar.
const (
	idBarText = 100 + iota
	idBarEnd
	idBarHex
	idBarSend
	idMacroFirst = 200 // buttons of the macro bar
)

var (
	lineEnds     = []string{"cr", "lf", "crlf", "none"}
	lineEndNames = []string{"CR", "LF", "CR LF", "None"}
	lineEndBytes = map[string]string{"cr": "\r", "lf": "\n", "crlf": "\r\n", "none": ""}
)

// sendBar is a line to type in full before it is sent.
type sendBar struct {
	*strip
	label, edit, endLabel, end, hex, send win.HWND
	history                               int
}

func newSendBar(a *App) *sendBar {
	b := &sendBar{strip: newStrip(a), history: -1}
	b.label = b.add(win.WC_STATIC, "Send:", -1, win.SS_RIGHT|win.SS_CENTERIMAGE, 0)
	b.edit = b.add(win.WC_EDIT, "", idBarText, win.WS_TABSTOP|win.ES_AUTOHSCROLL, win.WS_EX_CLIENTEDGE)
	b.endLabel = b.add(win.WC_STATIC, "Line end:", -1, win.SS_RIGHT|win.SS_CENTERIMAGE, 0)
	b.end = b.add(win.WC_COMBOBOX, "", idBarEnd, win.WS_TABSTOP|win.CBS_DROPDOWNLIST, 0)
	b.hex = b.add(win.WC_BUTTON, "He&x", idBarHex, win.WS_TABSTOP|win.BS_AUTOCHECKBOX, 0)
	b.send = b.add(win.WC_BUTTON, "&Send", idBarSend, win.WS_TABSTOP, 0)
	for _, s := range lineEndNames {
		win.SendString(b.end, win.CB_ADDSTRING, 0, s)
	}
	win.SendMessage(b.hex, win.BM_SETCHECK, b2u(a.settings.SendHex), 0)
	b.layout = func(w, h int) {
		b.row(w, h, rowItem{h: b.label, w: 34}, rowItem{h: b.edit}, rowItem{h: b.endLabel, w: 54},
			rowItem{h: b.end, w: 70, combo: true}, rowItem{h: b.hex, w: 46}, rowItem{h: b.send, w: 64})
	}
	b.command = func(id, code int) {
		switch {
		case id == idBarSend:
			b.sendNow()
			win.SetFocus(b.edit)
		case id == idBarHex:
			a.settings.SendHex = win.SendMessage(b.hex, win.BM_GETCHECK, 0, 0) == 1
			b.history = -1
			b.refresh()
			win.SetFocus(b.edit)
		case id == idBarEnd && code == win.CBN_SELCHANGE:
			i := int(int32(win.SendMessage(b.end, win.CB_GETCURSEL, 0, 0)))
			if t := a.current; t != nil && i >= 0 {
				p := t.sess.Profile()
				p.SendLineEnd = lineEnds[i]
				t.sess.SetProfile(p)
			}
		}
	}
	b.key = func(h win.HWND, vk int, m term.Mods) bool {
		if h != b.edit || m != 0 {
			return false
		}
		switch vk {
		case win.VK_RETURN:
			b.sendNow()
		case win.VK_UP, win.VK_DOWN:
			recall(b.edit, *b.list(), &b.history, vk == win.VK_UP)
		default:
			return false
		}
		return true
	}
	b.refresh()
	return b
}

// list is the history that applies now.
func (b *sendBar) list() *[]string {
	if b.app.settings.SendHex {
		return &b.app.settings.HexHistory
	}
	return &b.app.settings.SendHistory
}

func (b *sendBar) fontChanged() { b.setFont(b.label, b.edit, b.endLabel, b.end, b.hex, b.send) }

// refresh shows the settings of the current tab.
func (b *sendBar) refresh() {
	cue := "Text to send; Enter sends it"
	if b.app.settings.SendHex {
		cue = "Hex bytes, such as 1B 5B 41"
	}
	win.SendString(b.edit, win.EM_SETCUEBANNER, 1, cue)
	if t := b.app.current; t != nil && t.sess != nil {
		p := t.sess.Profile()
		win.SendMessage(b.end, win.CB_SETCURSEL, uintptr(indexOf(lineEnds, p.SendLineEnd, 0)), 0)
	}
}

func (b *sendBar) sendNow() {
	a := b.app
	t := a.current
	if t == nil {
		return
	}
	s := win.Text(b.edit)
	var data []byte
	if a.settings.SendHex {
		var err error
		if data, err = profile.ParseHex(s); err != nil {
			a.say("Not sent: " + err.Error())
			win.MessageBeep()
			return
		}
	} else {
		data = t.view.charset().Encode(s)
	}
	data = append(data, lineEndBytes[t.sess.Profile().SendLineEnd]...)
	if len(data) == 0 {
		return
	}
	if err := t.sess.Send(data); err != nil {
		a.say("Not sent: " + err.Error())
		win.MessageBeep()
		return
	}
	t.view.toBottom()
	if s != "" {
		*b.list() = profile.AddRecent(*b.list(), s, 50)
	}
	b.history = -1
	win.SetText(b.edit, "")
	a.say(fmt.Sprintf("Sent %s", count(len(data), "byte")))
}

// count writes a number with its noun.
func count(n int, noun string) string {
	if n != 1 {
		noun += "s"
	}
	return thousands(uint64(n)) + " " + noun
}

// macroBar has a button for each macro of the current profile.
type macroBar struct {
	*strip
	macros  []profile.Macro
	buttons []win.HWND
	widths  []int
	empty   win.HWND
}

func newMacroBar(a *App) *macroBar {
	b := &macroBar{strip: newStrip(a)}
	b.empty = b.add(win.WC_STATIC, "This session has no macros. Choose Macros > Edit Macros\u2026 to add some.", -1, win.SS_CENTERIMAGE, 0)
	b.layout = func(w, h int) {
		x, y, ch := a.scale(8), (h-a.scale(24)+1)/2, a.scale(24)
		win.MoveWindow(b.empty, x, y, w-x, ch)
		win.SetVisible(b.empty, len(b.buttons) == 0)
		for i, btn := range b.buttons {
			win.SetVisible(btn, x+b.widths[i] <= w-a.scale(4))
			win.MoveWindow(btn, x, y, b.widths[i], ch)
			x += b.widths[i] + a.scale(6)
		}
	}
	b.command = func(id, code int) {
		if i := id - idMacroFirst; i >= 0 && i < len(b.macros) {
			a.sendMacro(i)
			a.focusView()
		}
	}
	return b
}

// refresh follows the current tab's macros.
func (b *macroBar) refresh(force bool) {
	var ms []profile.Macro
	if t := b.app.current; t != nil && t.sess != nil {
		ms = t.sess.Profile().Macros
	}
	if !force && slices.Equal(ms, b.macros) {
		return
	}
	for _, h := range b.buttons {
		win.DestroyWindow(h)
	}
	b.macros, b.buttons, b.widths = slices.Clone(ms), nil, nil
	b.setFont(b.empty)
	c := win.NewCanvas(1, 1)
	if c == nil {
		return
	}
	defer c.Free()
	c.SetFont(b.app.uiFont)
	for i, m := range ms {
		w, _ := c.TextSize(m.Name)
		b.widths = append(b.widths, min(max(w+b.app.scale(20), b.app.scale(48)), b.app.scale(200)))
		b.buttons = append(b.buttons, b.add(win.WC_BUTTON, tabText(m.Name), idMacroFirst+i, win.WS_TABSTOP, 0))
	}
	r := win.ClientRect(b.hwnd)
	b.layout(r.W(), r.H())
}

// sendMacro sends a macro of the current tab's profile.
func (a *App) sendMacro(i int) {
	t := a.current
	if t == nil {
		return
	}
	ms := t.sess.Profile().Macros
	if i >= len(ms) {
		return
	}
	b, err := expand(t, ms[i].Text)
	if err == nil {
		err = t.sess.Send(b)
	}
	if err != nil {
		a.say(ms[i].Name + " was not sent: " + err.Error())
		win.MessageBeep()
		return
	}
	t.view.toBottom()
	a.say("Sent " + ms[i].Name)
}

// expand turns text with escapes into bytes in the session's character set.
func expand(t *tab, s string) ([]byte, error) {
	// encoding first leaves the escapes alone, as they are ASCII, and keeps
	// the bytes that they stand for from being encoded
	return profile.Unescape(string(t.view.charset().Encode(s)))
}
