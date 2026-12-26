//go:build windows

package gui

import (
	"regexp"

	"bauderick/internal/profile"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// Controls of the find bar.
const (
	idFindText = 100 + iota
	idFindNext
	idFindPrev
	idFindCase
	idFindRegex
	idFindClose
)

// findBar looks for text in the screen and scrollback of the current tab.
// While it is open every match in view is marked, and F3 belongs to it
// rather than to the device.
type findBar struct {
	*strip
	open                                 bool
	label, edit, next, prev, cs, rx, end win.HWND
	msg                                  win.HWND
	history                              int
}

func newFindBar(a *App) *findBar {
	b := &findBar{strip: newStrip(a), history: -1}
	b.label = b.add(win.WC_STATIC, "Find:", -1, win.SS_RIGHT|win.SS_CENTERIMAGE, 0)
	b.edit = b.add(win.WC_EDIT, "", idFindText, win.WS_TABSTOP|win.ES_AUTOHSCROLL, win.WS_EX_CLIENTEDGE)
	b.next = b.add(win.WC_BUTTON, "&Next", idFindNext, win.WS_TABSTOP, 0)
	b.prev = b.add(win.WC_BUTTON, "&Previous", idFindPrev, win.WS_TABSTOP, 0)
	b.cs = b.add(win.WC_BUTTON, "Match &case", idFindCase, win.WS_TABSTOP|win.BS_AUTOCHECKBOX, 0)
	b.rx = b.add(win.WC_BUTTON, "Rege&x", idFindRegex, win.WS_TABSTOP|win.BS_AUTOCHECKBOX, 0)
	b.msg = b.add(win.WC_STATIC, "", -1, win.SS_ENDELLIPSIS|win.SS_CENTERIMAGE, 0)
	b.end = b.add(win.WC_BUTTON, "\u2715", idFindClose, win.WS_TABSTOP, 0)
	win.SendMessage(b.cs, win.BM_SETCHECK, b2u(a.settings.FindCase), 0)
	win.SendMessage(b.rx, win.BM_SETCHECK, b2u(a.settings.FindRegex), 0)
	b.layout = func(w, h int) {
		b.row(w, h, rowItem{h: b.label, w: 34}, rowItem{h: b.edit, w: 260}, rowItem{h: b.next, w: 60}, rowItem{h: b.prev, w: 70},
			rowItem{h: b.cs, w: 90}, rowItem{h: b.rx, w: 62}, rowItem{h: b.msg}, rowItem{h: b.end, w: 26})
	}
	b.command = func(id, code int) {
		switch {
		case id == idFindText && code == win.EN_CHANGE:
			b.changed()
		case id == idFindCase || id == idFindRegex:
			b.changed()
			win.SetFocus(b.edit)
		case id == idFindNext:
			b.find(1)
		case id == idFindPrev:
			b.find(-1)
		case id == idFindClose:
			b.show(false)
		}
	}
	b.key = func(h win.HWND, vk int, m term.Mods) bool {
		switch {
		case vk == win.VK_ESCAPE:
			b.show(false)
		case h == b.edit && vk == win.VK_RETURN && m&^term.ModShift == 0:
			if m == 0 {
				b.find(1)
			} else {
				b.find(-1)
			}
		case h == b.edit && (vk == win.VK_UP || vk == win.VK_DOWN):
			recall(b.edit, a.settings.FindHistory, &b.history, vk == win.VK_UP)
		default:
			return false
		}
		return true
	}
	return b
}

func b2u(b bool) uintptr {
	if b {
		return 1
	}
	return 0
}

// recall steps through a history list in a text box; the newest entry is
// first, and at is where the box is in the list, -1 for not in it.
func recall(edit win.HWND, list []string, at *int, older bool) {
	n := *at - 1
	if older {
		n = *at + 1
	}
	if n >= len(list) || n < -1 {
		return
	}
	s := ""
	if n >= 0 {
		s = list[n]
	}
	win.SetText(edit, s)
	win.SendMessage(edit, win.EM_SETSEL, 1<<20, 1<<20)
	*at = n // EN_CHANGE may have reset it
}

func (b *findBar) fontChanged() {
	b.setFont(b.label, b.edit, b.next, b.prev, b.cs, b.rx, b.msg, b.end)
}

// show opens or closes the bar. Opening takes the selection, if it is part
// of one line, as what to look for.
func (b *findBar) show(on bool) {
	a := b.app
	b.open = on
	if on {
		if t := a.current; t != nil && !t.view.hex && t.view.sel.from.line == t.view.sel.to.line {
			if s := t.view.selText(); s != "" {
				win.SetText(b.edit, s)
			}
		}
	}
	a.layout()
	b.changed()
	if on {
		win.SetFocus(b.edit)
		win.SendMessage(b.edit, win.EM_SETSEL, 0, ^uintptr(0))
	} else {
		a.focusView()
	}
}

// watch marks the matches in a tab that was opened later.
func (b *findBar) watch(v *view) {
	if re, err := b.pattern(); b.open && err == nil {
		v.found = re
	}
}

// changed follows what is typed: the matches in view are marked at once.
func (b *findBar) changed() {
	s := &b.app.settings
	s.FindCase = win.SendMessage(b.cs, win.BM_GETCHECK, 0, 0) == 1
	s.FindRegex = win.SendMessage(b.rx, win.BM_GETCHECK, 0, 0) == 1
	b.history = -1
	win.SetText(b.msg, "")
	re, err := b.pattern()
	if err != nil && win.Text(b.edit) != "" {
		win.SetText(b.msg, err.Error())
	}
	if !b.open {
		re = nil
	}
	for _, t := range b.app.tabs {
		t.view.found = re
		t.view.changed()
	}
}

func (b *findBar) pattern() (*regexp.Regexp, error) {
	return profile.Pattern(win.Text(b.edit), b.app.settings.FindRegex, b.app.settings.FindCase)
}

// find goes to the next (1) or previous (-1) match.
func (b *findBar) find(dir int) {
	t := b.app.current
	if t == nil {
		return
	}
	re, err := b.pattern()
	if err != nil {
		win.SetText(b.msg, err.Error())
		return
	}
	s := &b.app.settings
	s.FindHistory = profile.AddRecent(s.FindHistory, win.Text(b.edit), 20)
	b.history = -1
	if t.view.hex {
		t.view.setHex(false)
	}
	switch found, wrapped := t.view.find(re, dir); {
	case !found:
		win.SetText(b.msg, "Not found")
		win.MessageBeep()
	case wrapped && dir > 0:
		win.SetText(b.msg, "Continued from the top")
	case wrapped:
		win.SetText(b.msg, "Continued from the bottom")
	default:
		win.SetText(b.msg, "")
	}
}

// searchRows is how many rows are searched before the session gets a
// chance to go on.
const searchRows = 2000

// logicalLine is a line of text as sent, before the terminal wrapped it.
type logicalLine struct {
	first, last int64 // rows
	text        []byte
	cell        []int // cell of each byte, counted on from row to row
	cols        int
}

func (l *logicalLine) pos(cell int) position {
	return position{l.first + int64(cell/l.cols), cell % l.cols}
}

// lineAround collects the logical line that row n is part of. The session
// must be locked.
func lineAround(t *term.Terminal, n int64) logicalLine {
	const maxRows = 500 // a device that never sends a newline
	l := logicalLine{first: n, last: n}
	l.cols, _ = t.Size()
	for i := 0; i < maxRows; i++ {
		p := rowAt(t, l.first-1)
		if p == nil || !p.Wrapped {
			break
		}
		l.first--
	}
	for row := l.first; ; row++ {
		r := rowAt(t, row)
		if r == nil {
			break
		}
		l.last = row
		l.text, l.cell = appendCells(l.text, l.cell, r.Cells, int(row-l.first)*l.cols)
		if !r.Wrapped || row-l.first > 2*maxRows {
			break
		}
	}
	return l
}

// find selects the next (1) or previous (-1) match from the selection, or
// from the text in view, and brings it into view. It goes round at the ends.
func (v *view) find(re *regexp.Regexp, dir int) (found, wrapped bool) {
	s := v.sess
	s.Lock()
	defer s.Unlock()
	t := s.Term
	var rows int
	var oldest, newest int64
	measure := func() {
		var cols int
		cols, rows = t.Size()
		v.checkSel(cols)
		v.follow(t.Pushed())
		oldest = int64(t.Pushed()) - int64(t.ScrollbackLen())
		newest = int64(t.Pushed()) + int64(rows) - 1
	}
	measure()

	// from is where the last match began, exclusive
	from := position{int64(t.Pushed()) - int64(v.scroll), -1}
	if dir < 0 {
		from = position{newest + 1, 0}
	}
	if !v.sel.empty() {
		from = v.sel.from
	}
	from.line = min(max(from.line, oldest), newest+1)

	row, count := from.line, 0
	for left := newest - oldest + 2; left >= -1; {
		if row > newest {
			row, wrapped = oldest, true
		}
		if row < oldest {
			row, wrapped = newest, true
		}
		l := lineAround(t, row)
		var a, b position
		ok := false
		for _, m := range re.FindAllIndex(l.text, -1) {
			if m[0] == m[1] {
				continue
			}
			p := l.pos(l.cell[m[0]])
			q := l.pos(l.cell[m[1]-1])
			q.col++
			if dir > 0 {
				if wrapped || from.before(p) {
					a, b, ok = p, q, true
					break
				}
			} else if wrapped || p.before(from) {
				a, b, ok = p, q, true // the last one that qualifies
			}
		}
		if ok {
			v.sel = selection{from: a, to: b, anchor: a, anchorEnd: b}
			v.reveal(a, b, rows, int64(t.Pushed()))
			return true, wrapped
		}
		n := l.last - l.first + 1
		left -= n
		if dir > 0 {
			row = l.last + 1
		} else {
			row = l.first - 1
		}
		if count += int(n); count > searchRows {
			count = 0
			s.Unlock() // let output through
			s.Lock()
			was := newest
			measure()
			left += newest - was
		}
	}
	return false, false
}

// reveal scrolls so that a range of text is in view.
func (v *view) reveal(a, b position, rows int, pushed int64) {
	shown := min(max(v.h/v.cellH, 1), rows)
	top := pushed + int64(rows-shown-v.scroll)
	if a.line < top || b.line >= top+int64(shown) {
		want := a.line - int64(shown/2)
		v.scroll = max(int(pushed+int64(rows-shown)-want), 0) // drawing limits it
		v.lastPushed = uint64(pushed)
	}
	if page := v.hpage(); v.hbar.on && (a.col < v.hpos || b.col > v.hpos+page) {
		v.followX = false
		v.hpos = max(a.col-page/4, 0)
	}
	v.changed()
}
