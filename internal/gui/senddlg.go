//go:build windows

package gui

import (
	"fmt"
	"strings"

	"bauderick/internal/profile"
	"bauderick/internal/win"
)

// Controls of the Send dialog.
const (
	idSendText = 100 + iota
	idSendAsText
	idSendAsHex
	idSendInfo
	idSendEnd
	idSendRepeat
	idSendMs
	idSendRecent
)

// sendDialog opens the dialog that sends text with escapes or hex bytes, or
// brings it to the front. It stays open for more, and sends to the tab that
// is current at the time.
func (a *App) sendDialog() {
	if a.sendDlg != nil {
		win.SetFocus(a.sendDlg.Item(idSendText))
		return
	}
	s := &a.settings
	var target *tab // while repeating
	repeating := false

	t := &win.Dialog{Title: "Send Text or Hex", W: 290, H: 172}
	t.Radio(idSendAsText, "&Text, with \\r \\n \\t \\e \\033 \\xHH", 8, 8, 140, true)
	t.Radio(idSendAsHex, "&Hex bytes, such as 1B 5B 41", 152, 8, 130, false)
	t.Multi(idSendText, 8, 22, 274, 68, win.ES_WANTRETURN|win.WS_GROUP)
	t.Add(win.Item{Class: win.WC_STATIC, ID: idSendInfo, X: 8, Y: 94, W: 274, H: 9, Style: win.SS_NOPREFIX | win.SS_ENDELLIPSIS})
	t.Label(-1, "&Recent:", 8, 110, 40).Combo(idSendRecent, 52, 108, 230)
	t.Label(-1, "Line e&nd:", 8, 128, 40).Combo(idSendEnd, 52, 126, 50)
	t.Check(idSendRepeat, "Re&peat every", 118, 128, 58).Edit(idSendMs, 178, 126, 34, win.ES_NUMBER).Label(-1, "ms", 216, 128, 20)
	t.Button(win.IDOK, "&Send", 178, 151, 50).Default().Button(win.IDCANCEL, "Close", 232, 151, 50)

	end := func(d *win.Dlg) string { return lineEnds[max(d.ComboSel(idSendEnd), 0)] }
	data := func(d *win.Dlg, tb *tab) (b []byte, err error) {
		text := d.Text(idSendText)
		switch {
		case d.Checked(idSendAsHex):
			b, err = profile.ParseHex(text)
		case tb == nil:
			b, err = profile.Unescape(strings.ReplaceAll(text, "\r\n", "\r"))
		default:
			enter := lineEndBytes[tb.sess.Profile().EnterSends]
			b, err = expand(tb, strings.ReplaceAll(text, "\r\n", enter))
		}
		return append(b, lineEndBytes[end(d)]...), err
	}
	refresh := func(d *win.Dlg) {
		b, err := data(d, a.current)
		if err != nil {
			d.SetText(idSendInfo, "Not valid: "+err.Error())
		} else {
			info := count(len(b), "byte")
			if n := min(len(b), 24); n > 0 {
				info += fmt.Sprintf(":  % X", b[:n])
				if n < len(b) {
					info += " \u2026"
				}
			}
			d.SetText(idSendInfo, info)
		}
		d.Enable(repeating || err == nil && len(b) > 0, win.IDOK)
	}
	recent := func(d *win.Dlg) []string {
		if d.Checked(idSendAsHex) {
			return s.HexHistory
		}
		return s.SendHistory
	}
	fill := func(d *win.Dlg) {
		var shown []string
		for _, x := range recent(d) {
			shown = append(shown, strings.ReplaceAll(x, "\r\n", " \u23ce "))
		}
		d.SetCombo(idSendRecent, shown, -1)
	}
	stop := func(d *win.Dlg) {
		repeating, target = false, nil
		win.KillTimer(d.Hwnd, 1)
		d.SetText(win.IDOK, "&Send")
		d.Enable(true, idSendText, idSendAsText, idSendAsHex, idSendRecent, idSendEnd, idSendRepeat, idSendMs)
		refresh(d)
	}
	send := func(d *win.Dlg, tb *tab) bool {
		if tb == nil || a.tabIndex(tb) < 0 {
			d.SetText(idSendInfo, "No session is open.")
			return false
		}
		b, err := data(d, tb)
		if err == nil {
			err = tb.sess.Send(b)
		}
		if err != nil {
			d.SetText(idSendInfo, "Not sent: "+err.Error())
			win.MessageBeep()
			return false
		}
		tb.view.toBottom()
		return true
	}
	save := func(d *win.Dlg) {
		s.SendDlgHex = d.Checked(idSendAsHex)
		s.SendDlgEnd = end(d)
		if n, ok := d.Int(idSendMs); ok && n >= 10 && n <= 3600_000 {
			s.SendRepeatMs = n
		}
	}
	t.OnInit = func(d *win.Dlg) {
		d.SetChecked(idSendAsHex, s.SendDlgHex)
		d.SetChecked(idSendAsText, !s.SendDlgHex)
		d.SetCombo(idSendEnd, lineEndNames, indexOf(lineEnds, s.SendDlgEnd, 3))
		d.SetInt(idSendMs, s.SendRepeatMs)
		fill(d)
		refresh(d)
	}
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		switch {
		case id == idSendText && code == win.EN_CHANGE, id == idSendEnd && code == win.CBN_SELCHANGE:
			refresh(d)
		case (id == idSendAsText || id == idSendAsHex) && code == win.BN_CLICKED:
			fill(d)
			refresh(d)
		case id == idSendRecent && code == win.CBN_SELCHANGE:
			if i, l := d.ComboSel(idSendRecent), recent(d); i >= 0 && i < len(l) {
				d.SetText(idSendText, l[i])
				refresh(d)
			}
		case id == win.IDOK && code == win.BN_CLICKED:
			if repeating {
				stop(d)
				return true
			}
			ms, ok := d.Int(idSendMs)
			if rep := d.Checked(idSendRepeat); rep && (!ok || ms < 10 || ms > 3600_000) {
				d.Error(idSendMs, "The interval must be from 10 to 3,600,000 milliseconds.")
				return true
			}
			tb := a.current
			if !send(d, tb) {
				return true
			}
			save(d)
			if text := d.Text(idSendText); text != "" {
				if d.Checked(idSendAsHex) {
					s.HexHistory = profile.AddRecent(s.HexHistory, text, 50)
				} else {
					s.SendHistory = profile.AddRecent(s.SendHistory, text, 50)
				}
				fill(d)
			}
			if d.Checked(idSendRepeat) {
				repeating, target = true, tb
				win.SetTimer(d.Hwnd, 1, ms)
				d.SetText(win.IDOK, "&Stop")
				d.Enable(false, idSendText, idSendAsText, idSendAsHex, idSendRecent, idSendEnd, idSendRepeat, idSendMs)
			}
		default:
			return false
		}
		return true
	}
	t.OnMessage = func(d *win.Dlg, msg uint32, wp, lp uintptr) (uintptr, bool) {
		if msg == win.WM_TIMER && repeating {
			if !send(d, target) {
				info := d.Text(idSendInfo)
				stop(d)
				d.SetText(idSendInfo, info)
			}
			return 0, true
		}
		return 0, false
	}
	t.OnDestroy = func(d *win.Dlg) {
		save(d)
		a.sendDlg = nil
	}
	if a.sendDlg = t.Open(a.hwnd); a.sendDlg != nil {
		a.sendDlg.Focus(idSendText) // not the first control: typing would press the buttons
	}
}
