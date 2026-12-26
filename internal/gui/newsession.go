//go:build windows

package gui

import (
	"strconv"
	"strings"

	"bauderick/internal/profile"
	"bauderick/internal/serial"
	"bauderick/internal/win"
)

// Controls of the New Session dialog.
const (
	idType = 100 + iota
	idName
	idPort
	idRefresh
	idBaud
	idDataBits
	idParity
	idStopBits
	idFlow
	idHost
	idTCPPort
	idLabels // static texts, numbered from here
)

// indexOf is the position of s in list, or def.
func indexOf(list []string, s string, def int) int {
	for i, x := range list {
		if x == s {
			return i
		}
	}
	return def
}

// newSessionDialog asks what to connect to and opens a session. It begins
// with what it was used for last.
func (a *App) newSessionDialog() {
	p := profile.Default()
	if l := a.settings.LastNew; l != nil {
		p = l.Clone()
	}
	ports := portBox{id: idPort}
	fill := func(d *win.Dlg, want string) {
		ports.fill(d, want)
		if want == "" {
			d.SetComboSel(idPort, 0)
		}
	}
	enable := func(d *win.Dlg) {
		typ := connTypes[max(d.ComboSel(idType), 0)]
		ser := typ == profile.TypeSerial
		net := typ == profile.TypeTCP || typ == profile.TypeTelnet
		d.Enable(ser, idPort, idRefresh, idBaud, idDataBits, idParity, idStopBits, idFlow,
			idLabels, idLabels+1, idLabels+2, idLabels+3, idLabels+4, idLabels+5, idLabels+6)
		d.Enable(net, idHost, idTCPPort, idLabels+7, idLabels+8, idLabels+9)
	}

	t := &win.Dialog{Title: "New Session", W: 270, H: 206}
	t.Label(-1, "Connection &type:", 8, 10, 60).Combo(idType, 72, 8, 80)
	t.Group(idLabels, "Serial port", 7, 27, 256, 82)
	t.Label(idLabels+1, "&Port:", 14, 41, 40).Combo(idPort, 58, 39, 148).Button(idRefresh, "R&efresh", 210, 38, 46)
	t.Label(idLabels+2, "&Baud rate:", 14, 58, 40).ComboEdit(idBaud, 58, 56, 60)
	t.Label(idLabels+3, "&Data bits:", 134, 58, 44).Combo(idDataBits, 186, 56, 70)
	t.Label(idLabels+4, "P&arity:", 14, 75, 40).Combo(idParity, 58, 73, 60)
	t.Label(idLabels+5, "&Stop bits:", 134, 75, 44).Combo(idStopBits, 186, 73, 70)
	t.Label(idLabels+6, "&Flow control:", 14, 92, 44).Combo(idFlow, 58, 90, 60)
	t.Group(idLabels+7, "Network", 7, 113, 256, 32)
	t.Label(idLabels+8, "&Host:", 14, 127, 40).Edit(idHost, 58, 125, 120, 0)
	t.Label(idLabels+9, "P&ort:", 186, 127, 20).Edit(idTCPPort, 208, 125, 48, win.ES_NUMBER)
	t.Label(-1, "Session &name:", 8, 155, 60).Edit(idName, 72, 153, 134, 0)
	t.Label(-1, "Leave empty to use the port or host.", 72, 169, 180)
	t.OKCancel()

	t.OnInit = func(d *win.Dlg) {
		d.SetCombo(idType, connLabels, indexOf(connTypes, p.Type, 0))
		fill(d, p.Port)
		d.SetCombo(idBaud, baudStrings(), -1)
		d.SetText(idBaud, strconv.Itoa(p.Serial.Baud))
		d.SetText(idHost, p.Host)
		d.SetCombo(idDataBits, dataBits, indexOf(dataBits, strconv.Itoa(p.Serial.DataBits), 3))
		d.SetCombo(idParity, serial.Parities(), indexOf(serial.Parities(), string(p.Serial.Parity), 0))
		d.SetCombo(idStopBits, serial.StopBitsList(), indexOf(serial.StopBitsList(), p.Serial.StopBits, 0))
		d.SetCombo(idFlow, serial.Flows(), indexOf(serial.Flows(), string(p.Serial.Flow), 0))
		d.SetInt(idTCPPort, p.TCPPort)
		enable(d)
	}
	t.OnMessage = func(d *win.Dlg, msg uint32, wp, lp uintptr) (uintptr, bool) {
		if msg == win.WM_DEVICECHANGE {
			fill(d, ports.chosen(d))
			return 1, true
		}
		return 0, false
	}
	t.OnCommand = func(d *win.Dlg, id, code int) bool {
		switch {
		case id == idType && code == win.CBN_SELCHANGE:
			enable(d)
			return true
		case id == idRefresh && code == win.BN_CLICKED:
			fill(d, ports.chosen(d))
			return true
		case id != win.IDOK || code != win.BN_CLICKED:
			return false
		}
		// check the input; the dialog stays open while something is wrong
		bad := func(id int, msg string) bool {
			if msg != "" {
				d.Error(id, msg)
			}
			return msg != ""
		}
		p.Type = connTypes[max(d.ComboSel(idType), 0)]
		name := strings.TrimSpace(d.Text(idName))
		switch p.Type {
		case profile.TypeSerial:
			if p.Port = ports.chosen(d); p.Port == "" {
				d.Error(idPort, noPort)
				return true
			}
			if bad(idBaud, readBaud(d, idBaud, &p.Serial.Baud)) {
				return true
			}
			p.Serial.DataBits, _ = strconv.Atoi(d.Text(idDataBits))
			p.Serial.Parity = serial.Parity(d.Text(idParity))
			p.Serial.StopBits = d.Text(idStopBits)
			p.Serial.Flow = serial.Flow(d.Text(idFlow))
			if bad(idStopBits, checkStopBits(p.Serial)) {
				return true
			}
			p.Name = p.Port
		case profile.TypeTCP, profile.TypeTelnet:
			p.Host = strings.TrimSpace(d.Text(idHost))
			if bad(idHost, checkHost(p.Host)) || bad(idTCPPort, readNumber(d, idTCPPort, &p.TCPPort, 1, 65535, "The TCP port")) {
				return true
			}
			p.Name = p.Host
		default:
			p.Name = "Demo"
		}
		if name != "" {
			p.Name = name
		}
		d.End(win.IDOK)
		return true
	}
	switch t.Run(a.hwnd) {
	case win.IDOK:
		last := p.Clone()
		a.settings.LastNew = &last
		a.openSession(p)
	case -1:
		a.errorBox("The New Session dialog could not be opened.")
	}
}
