package term

// Resizing.
//
// The scrollback and the primary screen are one history of rows. Rows joined
// by Line.Wrapped form a logical line, and a change of width wraps each
// logical line again. What is and is not text matters here:
//
//   - Trailing blanks of a logical line's last row are not text, unless they
//     have an attribute that shows (reverse, underline...). They never make
//     a row of their own.
//   - A cell with R == 0 at the end of a Wrapped row is filler: the place
//     left when a wide character did not fit, or padding. It is dropped when
//     rows are joined.
//   - A row that is a whole logical line and fits the new width is kept as
//     it is, whatever the length of its Cells. That makes a resize cheap,
//     and brings back a coloured background that was cut off.
//
// A row that shows part of an image is never wrapped again: that would shear
// the picture, whose rows must stay aligned. Such a row is a barrier between
// the logical lines around it, and keeps all of its cells and fragments when
// the grid gets narrower. Those beyond the right edge are only hidden, and
// are there again when the grid widens.
//
// The alternate screen is not wrapped again, as the programs that use it
// repaint. Its rows keep their hidden cells in the same way; rows that no
// longer fit are lost.
//
// So len(Cells) may be more than the width anywhere, and in the scrollback
// it may be less until Terminal.Line pads it.

// point is a position that follows its text through a resize.
type point struct {
	x, row int
	wrap   bool // just after x, waiting to wrap

	off      int // offset in the logical line
	newX     int
	newRow   int
	newWrap  bool
	belongs  bool // to the logical line being wrapped
	attached bool // newX and newRow are set
}

// Resize changes the grid size. The primary screen and the scrollback are
// wrapped to the new width; the cursor stays on its character.
//
// If the text no longer fits, rows go from the top of the screen to the
// scrollback, after any blank rows at the bottom are used up. No text is
// dropped to keep the cursor's row on the screen: when there is more than a
// screenful from the cursor down, the cursor is left on the top row. A
// taller grid takes rows back from the scrollback.
//
// Rows in excess of Options.Scrollback are discarded, oldest first. See
// Pushed for what a scrolled-back view should do.
func (t *Terminal) Resize(cols, rows int) {
	cols, rows = max(cols, 2), max(rows, 1)
	if cols == t.cols && rows == t.rows {
		return
	}
	t.sx.forget()
	var saved *point
	if s := &t.saved[0]; s.set {
		saved = &point{x: s.cx, row: s.cy, wrap: s.wrap}
	}
	if t.onAlt {
		t.scr, t.cy = resizeAlt(t.scr, t.cy, cols, rows)
		// the cursor that a program will come back to is the saved one
		t.other = t.resizePrimary(t.other, cols, rows, saved, nil)
		t.wrapNext = false
	} else {
		cur := &point{x: min(t.cx, t.cols-1), row: t.cy, wrap: t.wrapNext}
		t.scr = t.resizePrimary(t.scr, cols, rows, cur, saved)
		t.cx, t.cy, t.wrapNext = cur.x, cur.row, cur.wrap
		t.other, _ = resizeAlt(t.other, 0, cols, rows)
	}
	if saved != nil {
		t.saved[0].cx, t.saved[0].cy, t.saved[0].wrap = saved.x, saved.row, saved.wrap
	}
	oldTabs := t.tabs
	t.cols, t.rows = cols, rows
	t.resetTabs()
	copy(t.tabs, oldTabs)
	t.top, t.bot = 0, rows-1
	t.clampCursor()
}

// resizeAlt resizes the alternate screen, keeping the cursor's row.
func resizeAlt(s []*Line, cy, cols, rows int) ([]*Line, int) {
	if n := len(s) - rows; n > 0 {
		drop := min(max(cy-rows+1, 0), n)
		s, cy = s[drop:drop+rows], cy-drop
	}
	s = append([]*Line(nil), s...)
	for len(s) < rows {
		s = append(s, newLine(cols, Cell{R: ' '}))
	}
	for _, l := range s {
		l.pad(cols)
	}
	return s, cy
}

// resizePrimary resizes the primary screen scr and the scrollback, and
// returns the new screen. cur, which may be nil, is the cursor; it and
// saved are moved with the text. Their rows count from the top of the screen.
func (t *Terminal) resizePrimary(scr []*Line, cols, rows int, cur, saved *point) []*Line {
	hist := len(t.sb)
	all := make([]*Line, 0, hist+len(scr))
	all = append(append(all, t.sb...), scr...)

	top := &point{row: hist}
	pts := []*point{top}
	for _, p := range []*point{cur, saved} {
		if p != nil {
			p.row += hist
			pts = append(pts, p)
		}
	}
	// used is the number of rows down to the last with text or the cursor
	used := func() int {
		n := len(all)
		for n > 0 && (cur == nil || n-1 > cur.row) && all[n-1].blank() {
			n--
		}
		return n
	}
	full := used() == len(all)
	if cols != t.cols {
		all = rewrap(all, t.cols, cols, hist, pts)
	}

	// Choose the first row of the screen. A screen in use down to its last
	// row stays so. Otherwise its top row stays at the top (so that what was
	// scrolled out by clearing the screen does not come back), except that
	// rows are taken from the scrollback to fill a taller grid.
	first := used() - rows
	if !full {
		first = max(first, top.row-max(rows-len(scr), 0))
	}
	first = max(first, 0)
	all = all[:min(len(all), first+rows)] // only blank rows are cut

	for _, p := range pts[1:] {
		if p.row -= first; p.row < 0 {
			p.row, p.wrap = 0, false
		}
		p.row = min(p.row, rows-1)
	}

	scr = append(make([]*Line, 0, rows), all[first:]...)
	for len(scr) < rows {
		scr = append(scr, newLine(cols, Cell{R: ' '}))
	}
	for _, l := range scr {
		l.pad(cols)
	}
	if t.opt.Scrollback > 0 {
		clear(all[first:]) // the screen's rows are not the scrollback's to keep
		t.sb = all[:first]
		t.pushed += uint64(first) - uint64(hist) // may go down
		t.trimScrollback()
	}
	return scr
}

// rewrap wraps rows, which were made for oldCols columns, to cols. The
// points are moved too; none of them is above row firstPt.
func rewrap(rows []*Line, oldCols, cols, firstPt int, pts []*point) []*Line {
	out := make([]*Line, 0, len(rows)+len(rows)/4)
	var buf []Cell
	starts := []int{0} // offset of each new row in the logical line
	for i := 0; i < len(rows); {
		l := rows[i]
		if l.hasImage() {
			for _, p := range pts {
				if p.row == i && !p.attached {
					p.newX, p.newRow, p.attached = min(p.x, cols-1), len(out), true
				}
			}
			out = append(out, l)
			i++
			continue
		}
		j := i // the last row of the logical line
		for rows[j].Wrapped && j+1 < len(rows) && !rows[j+1].hasImage() {
			j++
		}
		starts = starts[:1]
		if i == j && !l.Wrapped && l.fits(cols) {
			l.Img = nil
			if i >= firstPt {
				for _, p := range pts {
					p.attach(i, 0)
				}
				place(pts, len(l.text()), len(out), cols, starts)
			}
			out = append(out, l)
			i++
			continue
		}

		// the text of the logical line
		var text []Cell
		var pad Cell
		buf = buf[:0]
		for k := i; k <= j; k++ {
			r := rows[k]
			var part []Cell
			if r.Wrapped {
				part = r.wrappedText(oldCols)
			} else {
				part = r.text()
				if n := len(r.Cells); n > len(part) {
					pad.Bg = r.Cells[n-1].Bg // the line was erased to the edge in this
				}
			}
			if k >= firstPt {
				for _, p := range pts {
					p.attach(k, len(buf))
					if p.belongs && p.row == k && k < j {
						p.off = min(p.off, len(buf)+len(part))
					}
				}
			}
			if i == j {
				text = part // no need to copy it twice
			} else {
				buf = append(buf, part...)
				text = buf
			}
		}

		n := len(text)
		at := 0
		for n-at > cols {
			at += cols
			if text[at].A&AttrWideCont != 0 && text[at-1].A&AttrWide != 0 {
				at--
			}
			starts = append(starts, at)
		}
		if j >= firstPt {
			place(pts, n, len(out), cols, starts)
		}
		// The rows share one array. The last is only as long as its text,
		// unless it has a background; it is padded when it is needed.
		last := len(starts) - 1
		size := last*cols + n - at
		if pad != (Cell{}) {
			size = len(starts) * cols
		}
		cells := make([]Cell, size)
		lines := make([]Line, len(starts))
		for k, from := range starts {
			to, a, b := n, k*cols, size
			if k < last {
				to, b = starts[k+1], a+cols
			}
			row := cells[a:b:b]
			m := copy(row, text[from:to])
			if m > 0 && row[m-1].R == 0 {
				row[m-1].R = ' ' // text after a gap: not to be taken for filler
			}
			if k == last && pad != (Cell{}) {
				for x := m; x < len(row); x++ {
					row[x] = pad
				}
			}
			lines[k] = Line{Cells: row, Wrapped: k < last || rows[j].Wrapped}
			out = append(out, &lines[k])
		}
		i = j + 1
	}
	for _, p := range pts {
		p.x, p.row, p.wrap = p.newX, p.newRow, p.newWrap
	}
	return out
}

// attach notes that p is in the logical line being wrapped if it is on row,
// whose text starts at offset start.
func (p *point) attach(row, start int) {
	if p.row != row || p.attached {
		return
	}
	p.belongs, p.off = true, start+p.x
	if p.wrap {
		p.off++
	}
}

// place finds the new position of the points in a logical line of n cells
// whose rows begin at the offsets starts, the first being row base.
func place(pts []*point, n, base, cols int, starts []int) {
	for _, p := range pts {
		if !p.belongs {
			continue
		}
		k := len(starts) - 1
		for k > 0 && p.off < starts[k] {
			k--
		}
		p.newRow, p.newX = base+k, p.off-starts[k]
		if p.newX >= cols {
			// Beyond the text: do not make a row for it. What is typed next
			// belongs on the next row if the text, or the blanks between it
			// and the cursor (as after a prompt), end just at the edge.
			p.newX, p.newWrap = cols-1, p.newX == cols || n-starts[k] == cols
		}
		p.belongs, p.attached = false, true
	}
}

// isBlank reports whether c looks like an erased cell, but for its background.
func (c *Cell) isBlank() bool { return (c.R == 0 || c.R == ' ') && c.A == 0 }

// text is the cells of l without the trailing blanks.
func (l *Line) text() []Cell {
	n := len(l.Cells)
	for n > 0 && l.Cells[n-1].isBlank() {
		n--
	}
	return l.Cells[:n]
}

// wrappedText is the cells of l, which continues on the next row, without
// the filler. Cells hidden beyond the edge were not part of what wrapped.
func (l *Line) wrappedText(cols int) []Cell {
	c := l.Cells[:min(len(l.Cells), cols)]
	for len(c) > 0 && c[len(c)-1].R == 0 {
		c = c[:len(c)-1]
	}
	return c
}

// fits reports whether there are only blanks from column cols on.
func (l *Line) fits(cols int) bool {
	for i := len(l.Cells) - 1; i >= cols; i-- {
		if !l.Cells[i].isBlank() {
			return false
		}
	}
	return true
}

// hasImage reports whether l shows a part of an image, hidden or not.
func (l *Line) hasImage() bool {
	for i := range l.Img {
		if l.Img[i].Img != nil {
			return true
		}
	}
	return false
}

func (l *Line) blank() bool { return l.fits(0) && !l.hasImage() }

// pad makes l at least cols wide. R is 0 in the padding, so that it can be
// told from text.
func (l *Line) pad(cols int) {
	if n := len(l.Cells); n < cols {
		c := make([]Cell, cols)
		copy(c, l.Cells)
		l.Cells = c
	}
	if l.Img != nil && len(l.Img) < len(l.Cells) {
		m := make([]ImgFrag, len(l.Cells))
		copy(m, l.Img)
		l.Img = m
	}
}
