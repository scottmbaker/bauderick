//go:build windows

package gui

import (
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// cellAt converts a client position to a cell of the grid part shown,
// clamped to it.
func (v *view) cellAt(x, y int) (col, row int) {
	f := &v.frame
	return min(max((x-f.x0)/v.cellW, 0), max(f.cols-1, 0)), min(max((y-f.y0)/v.cellH, 0), max(f.shown-1, 0))
}

// unitAt finds the text position under the mouse, as both ends of the
// character boundary, word or line there.
func (v *view) unitAt(x, y, unit int) (from, to position) {
	col, row := v.cellAt(x, y)
	n := v.frame.firstLine + int64(row)
	v.sess.Lock()
	defer v.sess.Unlock()
	t := v.sess.Term
	at := func(n int64) *term.Line { return rowAt(t, n) }
	l := at(n)
	switch unit {
	case selWords:
		a, b := wordAt(l, col)
		return position{n, a}, position{n, b}
	case selLines:
		first, last := n, n
		for p := at(first - 1); p != nil && p.Wrapped; p = at(first - 1) {
			first--
		}
		for l != nil && l.Wrapped && at(last+1) != nil {
			last++
			l = at(last)
		}
		width := v.frame.cols
		if l != nil {
			width = len(l.Cells)
		}
		return position{first, 0}, position{last, width}
	}
	// the nearer edge of the character
	c := min(max((x-v.frame.x0+v.cellW/2)/v.cellW, 0), v.frame.cols)
	if l != nil && c < len(l.Cells) && l.Cells[c].A&term.AttrWideCont != 0 {
		c++
	}
	return position{n, c}, position{n, c}
}

func mods() term.Mods {
	var m term.Mods
	if win.KeyDown(win.VK_SHIFT) {
		m |= term.ModShift
	}
	if win.KeyDown(win.VK_MENU) {
		m |= term.ModAlt
	}
	if win.KeyDown(win.VK_CONTROL) {
		m |= term.ModCtrl
	}
	return m
}

func (v *view) mouse(msg uint32, x, y int) {
	if v.sess == nil {
		return
	}
	switch msg {
	case win.WM_LBUTTONDOWN, win.WM_LBUTTONDBLCLK, win.WM_RBUTTONDOWN, win.WM_MBUTTONDOWN:
		win.SetFocus(v.hwnd)
	}
	m := mods()
	if v.mouseBtn >= 0 || !v.hex && !v.selecting && v.frame.mouse != 0 && m&term.ModShift == 0 {
		v.reportMouse(msg, x, y, m)
		return
	}
	if v.hex {
		v.hexMouse(msg, x, y, m)
		return
	}
	switch msg {
	case win.WM_LBUTTONDOWN, win.WM_LBUTTONDBLCLK:
		// count clicks ourselves, to know a triple one
		now := win.TickCount()
		near := func(a, b int) bool { return a-b <= 4 && b-a <= 4 }
		if now-v.clickAt <= int64(win.DoubleClickTime()) && near(x, v.clickX) && near(y, v.clickY) {
			v.clicks = v.clicks%3 + 1
		} else {
			v.clicks = 1
		}
		v.clickAt, v.clickX, v.clickY = now, x, y
		if v.clicks == 1 && m&term.ModShift != 0 && !v.sel.empty() {
			v.sel.unit = selChars
			p, end := v.unitAt(x, y, selChars)
			v.sel.extend(p, end)
		} else {
			unit := v.clicks - 1
			from, to := v.unitAt(x, y, unit)
			v.sel = selection{from: from, to: to, anchor: from, anchorEnd: to, unit: unit, block: unit == selChars && m&term.ModAlt != 0}
			if v.sel.block {
				v.altUsed = true
			}
		}
		v.selecting = true
		win.SetCapture(v.hwnd)
		v.changed()
	case win.WM_MOUSEMOVE:
		if v.selecting {
			v.dragTo(x, y)
			if y < 0 || y >= v.h {
				win.SetTimer(v.hwnd, timerScroll, 40)
			} else {
				win.KillTimer(v.hwnd, timerScroll)
			}
		}
	case win.WM_LBUTTONUP:
		if v.selecting {
			v.dragTo(x, y)
			v.selecting = false
			win.ReleaseCapture()
		}
	case win.WM_RBUTTONUP:
		v.contextMenu(x, y)
	}
}

func (v *view) contextMenu(x, y int) {
	x, y = win.MapPoint(v.hwnd, 0, x, y)
	if v.hex {
		v.app.popup(hexMenu, x, y)
	} else {
		v.app.popup(viewMenu, x, y)
	}
}

func (v *view) dragTo(x, y int) {
	if v.hex {
		v.hexDrag(x, y)
		return
	}
	from, to := v.unitAt(x, y, v.sel.unit)
	old := v.sel
	v.sel.extend(from, to)
	if v.sel != old {
		v.changed()
	}
}

// dragScroll scrolls while the mouse is held beyond the edge.
func (v *view) dragScroll() {
	x, y := win.CursorPos()
	x, y = win.MapPoint(0, v.hwnd, x, y)
	if !v.selecting || y >= 0 && y < v.h {
		win.KillTimer(v.hwnd, timerScroll)
		return
	}
	if y < 0 {
		v.scrollBy(-(1 + -y/v.cellH))
	} else {
		v.scrollBy(1 + (y-v.h)/v.cellH)
	}
	win.UpdateWindow(v.hwnd) // unitAt works from the frame drawn last
	v.dragTo(x, y)
}

// reportMouse sends a mouse event to a device that asked for them.
func (v *view) reportMouse(msg uint32, x, y int, m term.Mods) {
	kind, btn := term.MouseMove, v.mouseBtn
	switch msg {
	case win.WM_LBUTTONDOWN, win.WM_LBUTTONDBLCLK:
		kind, btn = term.MousePress, 0
	case win.WM_MBUTTONDOWN:
		kind, btn = term.MousePress, 1
	case win.WM_RBUTTONDOWN:
		kind, btn = term.MousePress, 2
	case win.WM_LBUTTONUP:
		kind, btn = term.MouseRelease, 0
	case win.WM_MBUTTONUP:
		kind, btn = term.MouseRelease, 1
	case win.WM_RBUTTONUP:
		kind, btn = term.MouseRelease, 2
	}
	col, row := v.cellAt(x, y)
	switch kind {
	case term.MousePress:
		v.mouseBtn = btn
		win.SetCapture(v.hwnd)
	case term.MouseRelease:
		v.mouseBtn = -1
		win.ReleaseCapture()
	default:
		if col == v.mouseX && row == v.mouseY {
			return
		}
	}
	v.mouseX, v.mouseY = col, row
	v.sess.Lock()
	b := v.sess.Term.EncodeMouse(kind, btn, col, row+v.frame.top, m)
	v.sess.Unlock()
	v.sess.Send(b)
}

func (v *view) mouseWheel(delta int, lp uintptr) {
	if v.sess == nil {
		return
	}
	v.wheel += delta
	notches := v.wheel / 120
	v.wheel -= notches * 120
	if notches == 0 {
		return
	}
	m := mods()
	if m&term.ModCtrl != 0 {
		v.app.zoom(notches)
		return
	}
	if !v.hex && v.frame.mouse != 0 && m&term.ModShift == 0 {
		x, y := win.PointParam(lp)
		x, y = win.MapPoint(0, v.hwnd, x, y)
		col, row := v.cellAt(x, y)
		btn, n := 64, notches
		if n < 0 {
			btn, n = 65, -n
		}
		v.sess.Lock()
		b := v.sess.Term.EncodeMouse(term.MousePress, btn, col, row+v.frame.top, m)
		v.sess.Unlock()
		for ; n > 0; n-- {
			v.sess.Send(b)
		}
		return
	}
	v.scrollBy(-notches * win.WheelLines())
}

func (v *view) selectAll() {
	if v.hex {
		v.sess.Lock()
		from, to := v.sess.Cap.Range(v.hexFilter())
		v.sess.Unlock()
		v.hexSel = hexSelection{from: from, to: to, anchor: from}
		v.changed()
		return
	}
	v.sess.Lock()
	t := v.sess.Term
	width, rows := t.Size()
	end := int64(t.Pushed())
	last := rows - 1
	for last > 0 && len(term.LineText(t.Line(last), 0, width)) == 0 {
		last-- // leave out the empty bottom of the screen
	}
	first := end - int64(t.ScrollbackLen())
	v.checkSel(width)
	v.sess.Unlock()
	a, b := position{first, 0}, position{end + int64(last), width}
	v.sel = selection{from: a, to: b, anchor: a, anchorEnd: b}
	v.changed()
}
