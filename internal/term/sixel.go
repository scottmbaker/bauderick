package term

// Limits on a single sixel image, in pixels.
const (
	sixelMaxW = 4096
	sixelMaxH = 4096
)

// DefaultSixelMemory is the default limit, in MB, on the memory for the images
// of a session. There has to be one: a few bytes of sixel can ask for a large
// image, and the scrollback may hold thousands.
const DefaultSixelMemory = 256

// limitImages drops the oldest images if all together have become larger than
// the limit. It goes down to three quarters of that, as looking for them takes
// a while in a long scrollback.
func (t *Terminal) limitImages() {
	mb := t.opt.SixelMemory
	if mb <= 0 {
		mb = DefaultSixelMemory
	}
	limit := mb << 20 / 4 // in pixels of four bytes
	if t.imgTotal > limit {
		t.dropImages(limit / 4 * 3)
	}
}

// sixelDec decodes a sixel data stream one byte at a time, so a large image
// arriving slowly over a serial line never has to be buffered as text.
type sixelDec struct {
	pal         *[256]uint32
	own         [256]uint32
	pix         []uint32
	stride, cap int // allocated width and height
	w, h        int // extent actually drawn
	decW, decH  int // extent declared by raster attributes
	x, y        int
	color       uint32
	repeat      int
	transparent bool // P2 = 1: unset pixels stay clear
	pan, pad    int  // pixel aspect, vertical : horizontal
	drawn       int  // counts the changes to pix

	seen []partialRow // what has been shown of it; see partial.go

	cmd  byte // '"', '#', '!' while their parameters are collected
	args []int
	have bool
}

func newSixelDec(t *Terminal, p1, p2 int) *sixelDec {
	d := &sixelDec{transparent: p2 == 1, pan: 1, pad: 1, repeat: 1}
	if t.sixelPrivate {
		d.own = defaultSixelPalette()
		d.pal = &d.own
	} else {
		d.pal = &t.sixelPal
	}
	if t.opt.SixelAspect {
		// the macro parameter of a real VT340: 2:1 unless told otherwise
		switch p1 {
		case 2:
			d.pan = 5
		case 3, 4:
			d.pan = 3
		case 7, 8, 9:
			d.pan = 1
		default:
			d.pan = 2
		}
	}
	// Data that selects no colour is drawn in the text colour of a VT340.
	// Register 0 is its background, on which nothing would be seen.
	d.color = d.pal[7]
	return d
}

func (d *sixelDec) feed(b byte) {
	if b <= ' ' || b >= 0x7f {
		// Line breaks and the like are ignored anywhere, even inside a
		// number: some programs break the data into lines of equal length.
		return
	}
	if d.cmd != 0 {
		switch {
		case b >= '0' && b <= '9':
			if !d.have {
				if len(d.args) < 8 {
					d.args = append(d.args, 0)
				}
				d.have = true
			}
			if i := len(d.args) - 1; d.args[i] < 1<<20 {
				d.args[i] = d.args[i]*10 + int(b-'0')
			}
			return
		case b == ';':
			if !d.have && len(d.args) < 8 {
				d.args = append(d.args, 0)
			}
			d.have = false
			return
		}
		d.endCmd()
	}
	switch {
	case b == '"', b == '#', b == '!':
		d.cmd, d.args, d.have = b, d.args[:0], false
	case b == '$':
		d.x, d.repeat = 0, 1
	case b == '-':
		d.x, d.repeat = 0, 1
		d.y += 6
	case b >= '?' && b <= '~':
		d.draw(b-'?', d.repeat)
		d.repeat = 1
	}
}

// sixelJunk reports whether b is printable but has no place in sixel data.
func sixelJunk(b byte) bool {
	switch {
	case b <= ' ' || b == 0x7f, b >= '?' && b <= '~', b >= '0' && b <= '9',
		b == ';', b == '"', b == '#', b == '!', b == '$', b == '-':
		return false
	}
	return true
}

func (d *sixelDec) endCmd() {
	a := func(i int) int {
		if i < len(d.args) {
			return d.args[i]
		}
		return 0
	}
	switch d.cmd {
	case '"':
		if a(0) > 0 && a(1) > 0 {
			d.pan, d.pad = a(0), a(1)
		}
		if w, h := a(2), a(3); w > 0 && h > 0 {
			// nothing is allocated for a size that is only claimed
			d.decW, d.decH = max(d.decW, min(w, sixelMaxW)), max(d.decH, min(h, sixelMaxH))
		}
	case '#':
		n := a(0) & 0xff
		if len(d.args) >= 2 { // components left out are 0
			switch a(1) {
			case 1:
				d.pal[n] = hlsColor(a(2), a(3), a(4))
			case 2:
				c := func(v int) uint32 { return uint32(min(v, 100)*255+50) / 100 }
				d.pal[n] = 0xff000000 | c(a(2))<<16 | c(a(3))<<8 | c(a(4))
			}
		}
		d.color = d.pal[n]
	case '!':
		d.repeat = max(a(0), 1)
	}
	d.cmd = 0
}

// grow makes the buffer at least w by h.
func (d *sixelDec) grow(w, h int) {
	if w <= d.stride && h <= d.cap {
		return
	}
	ns, nc := d.stride, d.cap
	for ns < w {
		ns = max(ns*2, 256)
	}
	for nc < h {
		nc = max(nc*2, 96)
	}
	ns, nc = min(ns, sixelMaxW), min(nc, sixelMaxH)
	np := make([]uint32, ns*nc)
	for y := 0; y < d.h && y < d.cap; y++ {
		copy(np[y*ns:y*ns+d.stride], d.pix[y*d.stride:(y+1)*d.stride])
	}
	d.pix, d.stride, d.cap = np, ns, nc
}

func (d *sixelDec) draw(bits byte, n int) {
	if d.x >= sixelMaxW || d.y+6 > sixelMaxH {
		return
	}
	if d.x+n > sixelMaxW {
		n = sixelMaxW - d.x
	}
	if bits != 0 {
		d.grow(d.x+n, d.y+6)
		for i := 0; i < 6; i++ {
			if bits&(1<<i) == 0 {
				continue
			}
			row := d.pix[(d.y+i)*d.stride:]
			for x := d.x; x < d.x+n; x++ {
				row[x] = d.color
			}
			d.h = max(d.h, d.y+i+1)
		}
		d.w = max(d.w, d.x+n)
		d.drawn++
	}
	d.x += n
}

// sixelSize is how large an image comes out.
type sixelSize struct {
	scale        int // rows of the image for each one drawn
	w, h         int // the image, cropped to the width there is room for
	areaW, areaH int // what it is to occupy; larger if more was declared than drawn
}

// size returns the size of the image with what has been decoded, as if decH
// rows had been declared. There is no image if w or h is 0, and the area is
// empty if there is nothing at all.
func (d *sixelDec) size(maxW, decH int) sixelSize {
	// vertical stretch for non-square pixels
	s := sixelSize{scale: 1}
	if d.pan > d.pad {
		s.scale = min((d.pan+d.pad/2)/d.pad, sixelMaxH)
	}
	s.areaW, s.areaH = max(d.w, d.decW), min(max(d.h, decH)*s.scale, sixelMaxH)
	if s.areaW == 0 || s.areaH == 0 {
		return sixelSize{}
	}
	s.w, s.h = min(d.w, maxW), min(d.h*s.scale, sixelMaxH)
	if !d.transparent {
		s.w, s.h = max(s.w, min(d.decW, maxW)), max(s.h, min(decH*s.scale, sixelMaxH))
	}
	return s
}

// render returns the pixels of rows [y0, y1) of an image of size s.
func (d *sixelDec) render(s sixelSize, y0, y1 int) []uint32 {
	pix := make([]uint32, s.w*(y1-y0))
	n := min(s.w, d.w)
	for y := y0; y < y1; y++ {
		row := pix[(y-y0)*s.w : (y-y0+1)*s.w]
		sy := y / s.scale
		if sy < d.h {
			copy(row, d.pix[sy*d.stride:sy*d.stride+n])
		}
		if !d.transparent && sy < d.decH {
			// As on a VT340 (and in xterm), pixels of the declared area that
			// were not set have the colour of register 0.
			for x := range row[:min(d.decW, s.w)] {
				if row[x] == 0 {
					row[x] = d.pal[0]
				}
			}
		}
	}
	return pix
}

// finish returns the decoded image cropped to maxW, and the size of the area
// it is to occupy, which is larger than the image if more was declared than
// drawn. The image is nil if there is nothing to show, and the area is empty
// if there was no image at all.
func (d *sixelDec) finish(maxW int) (img *Image, areaW, areaH int) {
	if d.cmd != 0 {
		d.endCmd()
	}
	s := d.size(maxW, d.decH)
	if s.w > 0 && s.h > 0 {
		img = &Image{W: s.w, H: s.h, Pix: d.render(s, 0, s.h)}
	}
	return img, s.areaW, s.areaH
}

// finishSixel ends the sixel data being received and shows the image.
func (t *Terminal) finishSixel() {
	d := t.sx
	t.sx = nil
	if d == nil {
		return
	}
	d.forget()
	x0 := t.cx
	if t.sixelDisplayMode {
		x0 = 0
	}
	img, w, h := d.finish((t.cols - x0) * t.cellW)
	if w > 0 {
		t.placeImage(img, w, h, d.transparent)
	}
}

// placeImage puts a decoded image on the screen at the cursor, or at the top
// left in sixel display mode. The cursor ends on the last row the image
// occupies, in the column where it began; in display mode it does not move.
//
// An opaque image replaces the text under its area. A transparent one leaves
// it, and what is there of older images, to be seen through the gaps.
func (t *Terminal) placeImage(img *Image, areaW, areaH int, transparent bool) {
	cw, ch := t.cellW, t.cellH
	ncols, nrows := (areaW+cw-1)/cw, (areaH+ch-1)/ch
	x0 := t.cx
	if t.sixelDisplayMode {
		x0 = 0
	}
	end := min(x0+ncols, t.cols)
	imgCols, imgRows := 0, 0
	if img != nil {
		img.CellW, img.CellH = cw, ch
		imgCols, imgRows = (img.W+cw-1)/cw, (img.H+ch-1)/ch
	}
	t.wrapNext = false
	for r := 0; r < nrows; r++ {
		y := r
		if t.sixelDisplayMode {
			if r >= t.rows {
				break
			}
		} else {
			if r > 0 {
				if t.cy == t.rows-1 && t.cy != t.bot {
					break // no room is made below the scroll region
				}
				t.index()
			}
			y = t.cy
		}
		n := 0
		if r < imgRows {
			n = imgCols
		}
		t.cover(t.scr[y], img, n, r*ch, x0, end, transparent)
	}
	if img != nil {
		t.imgTotal += len(img.Pix)
		t.limitImages()
	}
}

// cover puts the rows of img from y on in the cells [x0, end) of l. Only the
// first imgCols of them show the image; the others are the rest of its area.
func (t *Terminal) cover(l *Line, img *Image, imgCols, y, x0, end int, transparent bool) {
	if !transparent {
		l.splitWide(x0)
		l.splitWide(end)
	}
	for x := x0; x < end; x++ {
		c := x - x0
		if c < imgCols {
			if l.Img == nil {
				l.Img = make([]ImgFrag, len(l.Cells))
			}
			f := ImgFrag{Img: img, X: c * t.cellW, Y: y}
			if l.Img[x].Img != nil {
				img.under(f, l.Img[x], transparent)
			}
			l.Img[x] = f
		} else if l.Img != nil && !transparent {
			l.Img[x] = ImgFrag{}
		}
		if !transparent {
			l.Cells[x] = t.blank()
		}
	}
}

// under copies the part of an older image in a cell to the pixels that the
// new image leaves clear there, so that drawing over an image adds to it.
// f is the fragment of m that takes the place of old.
func (m *Image) under(f, old ImgFrag, transparent bool) {
	if old.Img.CellW != m.CellW || old.Img.CellH != m.CellH {
		return
	}
	if !transparent && f.X+m.CellW <= m.W && f.Y+m.CellH <= m.H {
		return
	}
	// nobody else has seen the new image yet, so it can still be changed
	for y := 0; y < m.CellH && old.Y+y < old.Img.H; y++ {
		for x := 0; x < m.CellW && old.X+x < old.Img.W; x++ {
			p := old.Img.Pix[(old.Y+y)*old.Img.W+old.X+x]
			if p == 0 {
				continue
			}
			if f.X+x >= m.W || f.Y+y >= m.H {
				m.pad()
			}
			if q := &m.Pix[(f.Y+y)*m.W+f.X+x]; *q == 0 {
				*q = p
			}
		}
	}
}

// pad extends the image to whole cells.
func (m *Image) pad() {
	w := (m.W + m.CellW - 1) / m.CellW * m.CellW
	h := (m.H + m.CellH - 1) / m.CellH * m.CellH
	pix := make([]uint32, w*h)
	for y := 0; y < m.H; y++ {
		copy(pix[y*w:], m.Pix[y*m.W:(y+1)*m.W])
	}
	m.W, m.H, m.Pix = w, h, pix
}

// dropImages removes the oldest images until the rest has no more than keep
// pixels. The newest always stays.
func (t *Terminal) dropImages(keep int) {
	held := map[*Image]bool{} // whether it stays
	total, full := 0, false
	visit := func(l *Line) {
		left := false
		for i, f := range l.Img {
			if f.Img == nil {
				continue
			}
			stays, seen := held[f.Img]
			if !seen {
				full = full || len(held) > 0 && total+len(f.Img.Pix) > keep
				if stays = !full; stays {
					total += len(f.Img.Pix)
				}
				held[f.Img] = stays
				if !stays {
					f.Img.dropped.Store(true)
				}
			}
			if stays {
				left = true
			} else {
				l.Img[i] = ImgFrag{}
			}
		}
		if !left {
			l.Img = nil
		}
	}
	for _, s := range [][]*Line{t.scr, t.other, t.sb} {
		for i := len(s) - 1; i >= 0; i-- {
			visit(s[i])
		}
	}
	t.imgTotal = total
}

// defaultSixelPalette is the VT340's 16 colours followed by the xterm
// 256-colour ramp for the rest.
func defaultSixelPalette() [256]uint32 {
	var p [256]uint32
	vt := [16][3]int{
		{0, 0, 0}, {20, 20, 80}, {80, 13, 13}, {20, 80, 20},
		{80, 20, 80}, {20, 80, 80}, {80, 80, 20}, {53, 53, 53},
		{26, 26, 26}, {33, 33, 60}, {60, 26, 26}, {33, 60, 33},
		{60, 33, 60}, {33, 60, 60}, {60, 60, 33}, {80, 80, 80},
	}
	for i, c := range vt {
		p[i] = 0xff000000 | uint32(c[0]*255/100)<<16 | uint32(c[1]*255/100)<<8 | uint32(c[2]*255/100)
	}
	for i := 16; i < 256; i++ {
		p[i] = 0xff000000 | Palette256(i)
	}
	return p
}

// Palette256 returns the standard RGB value (0xRRGGBB) of xterm colour i
// for i >= 16: the 6x6x6 cube and the grey ramp.
func Palette256(i int) uint32 {
	if i >= 232 {
		v := uint32(8 + (i-232)*10)
		return v<<16 | v<<8 | v
	}
	i -= 16
	lv := func(n int) uint32 {
		if n == 0 {
			return 0
		}
		return uint32(55 + n*40)
	}
	return lv(i/36)<<16 | lv(i/6%6)<<8 | lv(i%6)
}

// hlsColor converts DEC HLS (hue 0-360 with blue at 0, lightness and
// saturation 0-100) to an opaque pixel.
func hlsColor(h, l, s int) uint32 {
	hh := float64((h+240)%360) / 360
	ll, ss := float64(min(l, 100))/100, float64(min(s, 100))/100
	var q float64
	if ll < 0.5 {
		q = ll * (1 + ss)
	} else {
		q = ll + ss - ll*ss
	}
	p := 2*ll - q
	f := func(t float64) uint32 {
		if t < 0 {
			t++
		}
		if t > 1 {
			t--
		}
		var v float64
		switch {
		case t < 1.0/6:
			v = p + (q-p)*6*t
		case t < 0.5:
			v = q
		case t < 2.0/3:
			v = p + (q-p)*(2.0/3-t)*6
		default:
			v = p
		}
		return uint32(v*255 + 0.5)
	}
	return 0xff000000 | f(hh+1.0/3)<<16 | f(hh)<<8 | f(hh-1.0/3)
}
