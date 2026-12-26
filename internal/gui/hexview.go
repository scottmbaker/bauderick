//go:build windows

package gui

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf16"

	"bauderick/internal/capture"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// Columns of the hex view, in characters.
const (
	hexColTime = 10
	hexTimeW   = 14 // the time column with its gap, left out if narrow
)

// hexSelection is a selected range of the hex view, in positions as
// capture.Buffer counts them for the current filter.
type hexSelection struct {
	from, to uint64 // to is exclusive
	anchor   uint64 // the byte where the drag began
}

var hexFilters = map[string]capture.Filter{"both": capture.Both, "rx": capture.OnlyRX, "tx": capture.OnlyTX}

func (v *view) hexFilter() capture.Filter { return hexFilters[v.app.settings.HexFilter] }

// hexCols are the first column of the hex bytes and of their text for rows
// of n bytes, and whether times are shown.
func (v *view) hexCols(n int) (colHex, colASCII int, timed bool) {
	colHex = hexColTime
	bytesW := 3*n + n/8
	timed = v.app.settings.HexTime && (v.w-v.pad())/v.cellW >= hexColTime+hexTimeW+bytesW+n
	if timed {
		colHex += hexTimeW
	}
	return colHex, colHex + bytesW, timed
}

// hexWidth is the number of columns of a row of n bytes.
func (v *view) hexWidth(n int) int {
	_, colASCII, _ := v.hexCols(n)
	return colASCII + n
}

// hexX0 is where column 0 is in the window, which may be scrolled.
func (v *view) hexX0() int { return v.pad() - v.hexPos*v.cellW }

// hexCol is the column of byte i of a row, from the first.
func hexCol(i int) int { return i*3 + i/8 }

// snapshotHex copies the rows to show from the capture buffer.
func (v *view) snapshotHex(rows int) {
	f := &v.frame
	f.hexRow = v.app.settings.HexRow
	n := uint64(f.hexRow)
	v.sess.Lock()
	cp, flt := v.sess.Cap, v.hexFilter()
	start, stop := cp.Range(flt)
	first, end := start/n, (stop+n-1)/n
	last := first // topmost row that still fills the window
	if end > first+uint64(rows) {
		last = end - uint64(rows)
	}
	if v.hexFollow || v.hexTop > last {
		v.hexTop = last
	}
	v.hexTop = max(v.hexTop, first)
	f.hexFirst = first
	f.hexOff = max(v.hexTop*n, start)
	f.hexEnd = max(min((v.hexTop+uint64(rows))*n, stop), f.hexOff)
	f.hexBytes, f.hexDir, f.hexTime = f.hexBytes[:0], f.hexDir[:0], f.hexTime[:0]
	cp.Each(flt, f.hexOff, f.hexEnd, func(pos uint64, p []byte, dir capture.Dir, t time.Time) {
		for i, b := range p {
			if o := pos + uint64(i); o == f.hexOff || o%n == 0 {
				f.hexTime = append(f.hexTime, t.Format("15:04:05.000"))
			}
			f.hexBytes = append(f.hexBytes, b)
			f.hexDir = append(f.hexDir, byte(dir))
		}
	})
	// what mouse and cursor handling use belongs to the terminal
	f.cols, f.rows = v.sess.Term.Size()
	v.lastPushed = v.sess.Term.Pushed()
	v.checkSel(f.cols)
	v.sess.Unlock()
	v.scroll = 0
	v.setBar(int(end-first), rows, int(v.hexTop-first))
}

// drawHex renders the hex dump into the canvas.
func (v *view) drawHex() {
	c := v.canvas
	rows := max(v.h/v.cellH-1, 1) // one for the heading
	v.hexVisible = rows
	v.snapshotHex(rows)
	f := &v.frame
	f.blinks = false
	s := &v.scheme
	rx, tx := s.ANSI[10], s.ANSI[11]
	if isLight(s) {
		rx, tx = s.ANSI[2], s.ANSI[1]
	}
	dim := win.Mix(s.Fg, s.Bg, 0.5)
	c.Fill(win.Rect(0, 0, v.w, v.h), s.Bg)
	c.SetFont(v.fonts[0])

	v.hexPos = min(max(v.hexPos, 0), max(v.hexWidth(f.hexRow)-v.hpage(), 0))
	x0 := v.hexX0()
	text := func(col, row int, str string, rgb uint32) {
		u := utf16.Encode([]rune(str))
		f.dx = f.dx[:0]
		for range u {
			f.dx = append(f.dx, int32(v.cellW))
		}
		c.TextRun(x0+col*v.cellW, row*v.cellH, u, f.dx, rgb, nil)
	}
	n := f.hexRow
	colHex, colASCII, timed := v.hexCols(n)

	c.Fill(win.Rect(0, 0, v.w, v.cellH), win.Mix(s.Bg, s.Fg, 0.12))
	text(0, 0, "Offset", dim)
	if timed {
		text(hexColTime, 0, "Time", dim)
	}
	for i := 0; i < n; i++ {
		text(colHex+hexCol(i), 0, fmt.Sprintf("%02X", i), dim)
	}
	col := colASCII
	if v.app.settings.HexFilter != "tx" {
		text(col, 0, "\u25a0RX", rx)
		col += 4
	}
	if v.app.settings.HexFilter != "rx" {
		text(col, 0, "\u25a0TX", tx)
	}

	const digits = "0123456789ABCDEF"
	color := func(o uint64) uint32 {
		if capture.Dir(f.hexDir[o-f.hexOff]) == capture.TX {
			return tx
		}
		return rx
	}
	rowN, line := uint64(n), 0
	for o := f.hexOff; o < f.hexEnd; line++ {
		rowStart := o / rowN * rowN
		rowEnd := min(rowStart+rowN, f.hexEnd)
		row := int(rowStart/rowN-v.hexTop) + 1
		text(0, row, fmt.Sprintf("%08X", rowStart), dim)
		if timed {
			text(hexColTime, row, f.hexTime[line], dim)
		}
		if a, b := max(v.hexSel.from, o), min(v.hexSel.to, rowEnd); a < b {
			i, j := int(a-rowStart), int(b-rowStart)
			fill := func(from, to int) {
				c.Fill(win.Rect(x0+from*v.cellW, row*v.cellH, (to-from)*v.cellW, v.cellH), s.SelBg)
			}
			fill(colHex+hexCol(i), colHex+hexCol(j-1)+2)
			fill(colASCII+i, colASCII+j)
		}
		for o < rowEnd {
			// bytes of one direction in one go; a gap ends a run too
			start, rgb := int(o-rowStart), color(o)
			var hx, asc []byte
			for ; o < rowEnd && color(o) == rgb && (int(o-rowStart) == start || (o-rowStart)%8 != 0); o++ {
				b := f.hexBytes[o-f.hexOff]
				hx = append(hx, digits[b>>4], digits[b&15], ' ')
				if b < 0x20 || b > 0x7e {
					b = '.'
				}
				asc = append(asc, b)
			}
			text(colHex+hexCol(start), row, string(hx), rgb)
			text(colASCII+start, row, string(asc), rgb)
		}
	}
	if f.hexOff == f.hexEnd {
		text(0, 1, map[string]string{"both": "Nothing sent or received yet", "rx": "Nothing received yet", "tx": "Nothing sent yet"}[v.app.settings.HexFilter], dim)
	}
}

// hexAt is the position of the byte nearest to a point; ok is false if
// there are no bytes.
func (v *view) hexAt(x, y int) (pos uint64, ok bool) {
	f := &v.frame
	if f.hexOff >= f.hexEnd || f.hexRow == 0 {
		return 0, false
	}
	n := f.hexRow
	colHex, colASCII, _ := v.hexCols(n)
	col := (x - v.hexX0()) / v.cellW
	i := col - colASCII
	if col < colASCII {
		for i = n - 1; i > 0 && colHex+hexCol(i) > col; {
			i--
		}
	}
	i = min(max(i, 0), n-1)
	row := min(max(y/v.cellH-1, 0), max(v.hexVisible-1, 0))
	pos = (v.hexTop+uint64(row))*uint64(n) + uint64(i)
	return min(max(pos, f.hexOff), f.hexEnd-1), true
}

func (v *view) hexMouse(msg uint32, x, y int, m term.Mods) {
	switch msg {
	case win.WM_LBUTTONDOWN, win.WM_LBUTTONDBLCLK:
		pos, ok := v.hexAt(x, y)
		if !ok {
			return
		}
		if m&term.ModShift == 0 || v.hexSel.from == v.hexSel.to {
			v.hexSel = hexSelection{anchor: pos, from: pos, to: pos}
		}
		v.selecting = true
		win.SetCapture(v.hwnd)
		if m&term.ModShift != 0 || msg == win.WM_LBUTTONDBLCLK {
			v.hexDrag(x, y)
		}
		v.changed()
	case win.WM_MOUSEMOVE:
		if v.selecting {
			v.hexDrag(x, y)
			if y < v.cellH || y >= v.h {
				win.SetTimer(v.hwnd, timerScroll, 40)
			} else {
				win.KillTimer(v.hwnd, timerScroll)
			}
		}
	case win.WM_LBUTTONUP:
		if v.selecting {
			v.selecting = false
			win.ReleaseCapture()
		}
	case win.WM_RBUTTONUP:
		v.contextMenu(x, y)
	}
}

func (v *view) hexDrag(x, y int) {
	if pos, ok := v.hexAt(x, y); ok {
		s := &v.hexSel
		s.from, s.to = min(s.anchor, pos), max(s.anchor, pos)+1
		v.changed()
	}
}

// hexText is the selection of the hex view as hex, a line per row, or as
// the characters themselves with a dot for those that cannot be shown.
func (v *view) hexText(ascii bool) string {
	n := uint64(v.app.settings.HexRow)
	var b strings.Builder
	v.sess.Lock()
	defer v.sess.Unlock()
	start, _ := v.sess.Cap.Range(v.hexFilter())
	from := max(v.hexSel.from, start)
	v.sess.Cap.Each(v.hexFilter(), from, v.hexSel.to, func(pos uint64, p []byte, _ capture.Dir, _ time.Time) {
		for i, c := range p {
			o := pos + uint64(i)
			switch {
			case ascii:
				if c >= 0x20 && c < 0x7f || c == '\n' || c == '\r' || c == '\t' {
					b.WriteByte(c)
				} else {
					b.WriteByte('.')
				}
				continue
			case o == from:
			case (o-from)%n == 0:
				b.WriteString("\r\n")
			default:
				b.WriteByte(' ')
			}
			fmt.Fprintf(&b, "%02X", c)
		}
	})
	return b.String()
}

// hexChanged follows a change of the hex view's settings.
func (a *App) hexChanged(keepSel bool) {
	for _, t := range a.tabs {
		if !keepSel {
			t.view.hexSel = hexSelection{} // its positions count other bytes now
		}
		t.view.hexFollow = true
		t.view.changed()
	}
}
