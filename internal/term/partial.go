package term

import "slices"

// Images that are still being received.
//
// An image can take minutes on a serial line, so what has arrived of it is
// shown. The grid itself is left alone until the image is complete: where it
// ends up depends on things that may come late (the pixel aspect, the width,
// the colour of register 0, a resize by the user), and scrolling cannot be
// taken back. Instead, the methods that tell what is on the screen (Line,
// Cursor, Pushed, ScrollbackLen and Text) work out what the grid would look
// like if the image ended with the last row drawn.
//
// That costs nothing when nobody looks. Lines that show the image are kept, as
// most of it does not change from one look to the next. Each has an Image of
// its own, one cell high, so that a finished part is never copied again, and
// so that no Image changes once it has been handed out: a view may read its
// pixels at any time, even while the Terminal is in use elsewhere.

// partial describes the screen with the image being received on it.
type partial struct {
	sixelSize
	at       int // screen row of the first row of the image, before scrolling
	rows     int // text rows it takes up
	x0, end  int // columns it takes up
	top, bot int // the rows that scroll, inclusive
	up       int // rows scrolled
	pushed   int // how many of them go to the scrollback
	cy       int // the cursor
}

// partialRow is a line with a row of the image on it.
type partialRow struct {
	key  partialKey
	line *Line
	img  *Image
}

// partialKey is what a partialRow was made from, apart from the line that the
// image covers. That changes only by what calls forget.
type partialKey struct {
	w, h, scale  int
	decW, decH   int
	x0, end      int
	cellW, cellH int
	bg           uint32 // register 0
	unwrap       bool
	drawn        int // sixelDec.drawn, or -1 if nothing can be added
}

// partial returns what there is of an image being received, if anything. The
// height that is only declared does not count, or an image that is taller than
// the screen would be out of sight until the end.
func (t *Terminal) partial() (p partial, ok bool) {
	d := t.sx
	if d == nil || d.h == 0 {
		return p, false
	}
	p.at, p.x0, p.top, p.bot = t.cy, t.cx, t.top, t.bot
	if t.sixelDisplayMode {
		p.at, p.x0 = 0, 0
	}
	p.sixelSize = d.size((t.cols-p.x0)*t.cellW, min(d.decH, d.h))
	p.end = min(p.x0+(p.areaW+t.cellW-1)/t.cellW, t.cols)
	p.rows = (p.areaH + t.cellH - 1) / t.cellH
	if t.sixelDisplayMode || p.at > p.bot { // nothing scrolls
		p.top, p.bot = 0, t.rows-1
		p.rows = min(p.rows, t.rows-p.at)
	}
	p.up = max(p.at+p.rows-1-p.bot, 0)
	if p.top == 0 && !t.onAlt && t.opt.Scrollback > 0 {
		p.pushed = p.up
	}
	p.cy = t.cy
	if !t.sixelDisplayMode {
		p.cy = p.at + p.rows - 1 - p.up
	}
	return p, true
}

// partialLine is Line with the image being received.
func (t *Terminal) partialLine(p partial, y int) *Line {
	if y >= t.rows || y < -t.scrollbackLen(p.pushed) {
		return nil
	}
	// y becomes the row where the line was before scrolling. It is beyond bot
	// for the lines that scrolling adds, all of which have some of the image.
	scrolls := y >= p.top && y <= p.bot
	if scrolls {
		y += p.up
	} else if y < 0 {
		if y += p.pushed; y < 0 {
			return t.line(y)
		}
		scrolls = true
	}
	// scrolling ends the wrapping at the edges of the region; see scrollUp
	unwrap := p.up > 0 && (scrolls && y >= p.bot || !scrolls && y == p.top-1)
	r := y - p.at
	if r < 0 || r >= p.rows || !scrolls && y > p.bot {
		l := t.scr[y]
		if unwrap && l.Wrapped {
			c := *l
			c.Wrapped = false
			return &c
		}
		return l
	}
	var under *Line
	if y < t.rows && (y <= p.bot || !scrolls) {
		under = t.scr[y]
	}
	return t.partialRow(p, r, under, unwrap)
}

// partialRow returns the line with row r of the image over the line under,
// which is nil for one that scrolling adds.
func (t *Terminal) partialRow(p partial, r int, under *Line, unwrap bool) *Line {
	d := t.sx
	y0, y1 := r*t.cellH, min((r+1)*t.cellH, p.h)
	key := partialKey{
		w: p.w, h: y1 - y0, scale: p.scale, decW: d.decW, decH: d.decH, x0: p.x0, end: p.end,
		cellW: t.cellW, cellH: t.cellH, bg: d.pal[0], unwrap: unwrap, drawn: d.drawn,
	}
	if (y1-1)/p.scale < d.y {
		key.drawn = -1
	}
	for len(d.seen) <= r {
		d.seen = append(d.seen, partialRow{})
	}
	s := &d.seen[r]
	if s.line != nil && s.key == key {
		return s.line
	}
	if s.img != nil {
		s.img.dropped.Store(true)
	}
	var l *Line
	if under == nil {
		l = newLine(t.cols, t.blank())
	} else {
		l = &Line{Cells: slices.Clone(under.Cells), Img: slices.Clone(under.Img), Wrapped: under.Wrapped && !unwrap}
	}
	img := &Image{W: p.w, H: y1 - y0, Pix: d.render(p.sixelSize, y0, y1), CellW: t.cellW, CellH: t.cellH}
	t.cover(l, img, (p.w+t.cellW-1)/t.cellW, 0, p.x0, p.end, d.transparent)
	*s = partialRow{key, l, img}
	return l
}

// forget gives up the lines made by partialRow, because the image is complete
// or the grid under it is about to change. There may be no decoder.
func (d *sixelDec) forget() {
	if d == nil {
		return
	}
	for _, s := range d.seen {
		if s.img != nil {
			s.img.dropped.Store(true)
		}
	}
	d.seen = nil
}
