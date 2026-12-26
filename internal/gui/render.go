//go:build windows

package gui

import (
	"unicode/utf16"

	"bauderick/internal/profile"
	"bauderick/internal/term"
	"bauderick/internal/win"
)

// frame is a copy of what a view shows, taken with the session locked and
// drawn without. Its slices are reused from one frame to the next.
type frame struct {
	cols, rows int // the grid
	shown      int // rows of the grid that fit in the window
	top        int // grid row of the first one shown; negative is scrollback
	firstLine  int64
	lines      []frameLine

	x0, y0         int // pixel position of the grid
	curX, curY     int // curY counts from the first row shown
	curOn          bool
	curStyle       term.CursorStyle
	curBlink       bool
	reverse        bool
	blinks         bool // something on the screen blinks
	mouse          int
	hexFirst       uint64 // hex view: first row still held
	units          []uint16
	dx             []int32
	hexBytes       []byte
	hexDir         []byte
	hexTime        []string
	hexRow         int    // bytes per row
	hexOff, hexEnd uint64 // positions of what is shown
	lineText       []byte // for finding patterns in a row
	lineCol        []int
}

type frameLine struct {
	cells []term.Cell
	img   []term.ImgFrag
}

// snapshot fills v.frame from the session.
func (v *view) snapshot() {
	f := &v.frame
	v.sess.Lock()
	t := v.sess.Term
	f.cols, f.rows = t.Size()
	v.checkSel(f.cols)
	f.shown = min(max(v.h/v.cellH, 1), f.rows)
	hist, pushed := t.ScrollbackLen(), t.Pushed()
	v.follow(pushed)
	v.scroll = max(min(v.scroll, hist+f.rows-f.shown), 0)
	cx, cy, on := t.Cursor()
	f.top = f.rows - f.shown - v.scroll
	if v.scroll == 0 {
		f.top = min(f.top, cy) // a grid taller than the window
	}
	f.firstLine = int64(pushed) + int64(f.top)
	f.curX, f.curY = cx, cy-f.top
	f.curOn = on && f.curY >= 0 && f.curY < f.shown
	f.curStyle, f.curBlink = t.CursorShape()
	chosen := t.CursorStyleSet()
	f.reverse = t.ReverseVideo()
	f.mouse = t.MouseMode()
	for len(f.lines) < f.shown {
		f.lines = append(f.lines, frameLine{})
	}
	for i := 0; i < f.shown; i++ {
		fl := &f.lines[i]
		fl.cells, fl.img = fl.cells[:0], fl.img[:0]
		if l := gridLine(t, f.top+i); l != nil {
			fl.cells = append(fl.cells, l.Cells...)
			fl.img = append(fl.img, l.Img...)
			// the other half of a wide character may lie beyond the grid
			if n := len(fl.cells); n > 0 && fl.cells[n-1].A&term.AttrWide != 0 {
				fl.cells[n-1].R, fl.cells[n-1].A = ' ', fl.cells[n-1].A&^term.AttrWide
			}
		}
	}
	v.sess.Unlock()

	if !chosen { // the device has not asked for a cursor, so the profile does
		f.curBlink = v.prof.CursorBlink
		switch v.prof.CursorStyle {
		case "underline":
			f.curStyle = term.CursorUnderline
		case "bar":
			f.curStyle = term.CursorBar
		default:
			f.curStyle = term.CursorBlock
		}
	}
	f.x0, f.y0 = v.pad(), 0
	if v.prof.FitWindow {
		v.hpos = 0
	} else if page := v.hpage(); page < f.cols {
		if v.followX && v.scroll == 0 {
			if cx < v.hpos {
				v.hpos = max(cx-page/4, 0)
			} else if cx >= v.hpos+page {
				v.hpos = cx - page + 1 + page/4
			}
		}
		v.hpos = min(max(v.hpos, 0), f.cols-page)
		f.x0 -= v.hpos * v.cellW
	} else {
		v.hpos = 0
		f.x0 = max((v.w-f.cols*v.cellW)/2, 0)
	}
	if !v.prof.FitWindow {
		f.y0 = max((v.h-f.rows*v.cellH)/2, 0)
	}
	v.setBar(hist+f.rows, f.shown, hist+f.top)
}

// follow keeps a view that is scrolled back on the same text. pushed is
// Terminal.Pushed now; a resize can also make it smaller.
func (v *view) follow(pushed uint64) {
	if v.scroll > 0 {
		v.scroll += int(int64(pushed) - int64(v.lastPushed))
	}
	v.lastPushed = pushed
}

// gridLine is a row of the emulator without the cells it keeps hidden
// beyond the last column. The session must be locked.
func gridLine(t *term.Terminal, y int) *term.Line {
	l := t.Line(y)
	if cols, _ := t.Size(); l != nil && len(l.Cells) > cols {
		c := *l
		c.Cells = l.Cells[:cols]
		if l.Img != nil {
			c.Img = l.Img[:min(len(l.Img), cols)]
		}
		return &c
	}
	return l
}

// rowAt is gridLine by the row numbers that selections use.
func rowAt(t *term.Terminal, n int64) *term.Line { return gridLine(t, int(n-int64(t.Pushed()))) }

// palette resolves cell colours for one frame.
type palette struct {
	*profile.Scheme
	boldBright bool
	light      bool // a scheme with a light background, whose whites are dark
}

func newPalette(s *profile.Scheme, boldBright bool) palette {
	return palette{s, boldBright, isLight(s)}
}

// isLight reports whether a scheme has a light background.
func isLight(s *profile.Scheme) bool { return s.Bg>>8&0xff > 0x80 }

// white is what a light scheme shows for the two whites of the palette next
// to a colour: as text on the plain background they have to be dark.
func (p *palette) white(c term.Color) (uint32, bool) {
	if i, ok := c.Index(); ok && p.light && (i == 7 || i == 15) {
		if i == 7 {
			return 0xd9d9d9, true
		}
		return 0xf7f7f7, true
	}
	return 0, false
}

func (p *palette) color(c term.Color, def uint32, bold bool) uint32 {
	if c.IsDefault() {
		return def
	}
	if i, ok := c.Index(); ok {
		if bold && p.boldBright && i < 8 {
			i += 8
		}
		if i < 16 {
			return p.ANSI[i]
		}
		return term.Palette256(i)
	}
	r, g, b, _ := c.RGB()
	return uint32(r)<<16 | uint32(g)<<8 | uint32(b)
}

// look is how one cell is drawn.
type look struct {
	fg, bg uint32
	font   int
	lines  term.Attr // underline and strike
	hidden bool      // no text: invisible, or in the dark half of a blink
}

func (v *view) look(p *palette, c *term.Cell, defFg, defBg uint32) look {
	bold := c.A&term.AttrBold != 0
	k := look{fg: p.color(c.Fg, defFg, bold), bg: p.color(c.Bg, defBg, false), lines: c.A & (term.AttrUnderline | term.AttrStrike)}
	if w, ok := p.white(c.Bg); ok {
		k.bg = w
	} else if w, ok := p.white(c.Fg); ok && !c.Bg.IsDefault() {
		k.fg = w
	}
	if c.A&term.AttrReverse != 0 {
		k.fg, k.bg = k.bg, k.fg
	}
	if c.A&term.AttrFaint != 0 {
		k.fg = win.Mix(k.fg, k.bg, 0.45)
	}
	if bold {
		k.font |= fontBold
	}
	if c.A&term.AttrItalic != 0 {
		k.font |= fontItalic
	}
	if c.A&term.AttrBlink != 0 {
		v.frame.blinks = true
		k.hidden = v.blinkOff
	}
	if c.A&term.AttrInvisible != 0 {
		k.hidden = true
	}
	if k.hidden {
		k.lines = 0
	}
	return k
}

// drawTerminal renders the grid into the canvas.
func (v *view) drawTerminal() {
	v.snapshot()
	f, c := &v.frame, v.canvas
	cw, ch := v.cellW, v.cellH
	pal := newPalette(&v.scheme, v.prof.BoldBright)
	defFg, defBg := v.scheme.Fg, v.scheme.Bg
	if f.reverse {
		defFg, defBg = defBg, defFg
	}
	f.blinks = f.curOn && f.curBlink && v.focused
	c.Fill(win.Rect(0, 0, v.w, v.h), defBg)
	v.images.begin()

	looks := make([]look, f.cols)
	for row := 0; row < f.shown; row++ {
		cells := f.lines[row].cells
		n := min(len(cells), f.cols)
		cells = cells[:n]
		y := f.y0 + row*ch
		line := f.firstLine + int64(row)
		selFrom, selTo := v.sel.span(line, n)

		for x := range cells {
			looks[x] = v.look(&pal, &cells[x], defFg, defBg)
		}
		if len(v.marks) > 0 || v.found != nil {
			v.mark(cells, looks)
		}
		for x := selFrom; x < selTo && x < n; x++ {
			looks[x].bg = v.scheme.SelBg
		}
		// backgrounds first, so that no glyph is cut by its neighbour's
		for x := 0; x < n; {
			end := x + 1
			for end < n && looks[end].bg == looks[x].bg {
				end++
			}
			if looks[x].bg != defBg {
				c.Fill(win.Rect(f.x0+x*cw, y, (end-x)*cw, ch), looks[x].bg)
			}
			x = end
		}
		for x := 0; x < n; {
			end := x + 1
			for end < n && looks[end] == looks[x] {
				end++
			}
			if !looks[x].hidden {
				v.drawCells(cells[x:end], f.x0+x*cw, y, looks[x])
			}
			x = end
		}
		if img := f.lines[row].img; len(img) > 0 {
			v.drawImages(img[:min(len(img), n)], f.x0, y)
			for x := selFrom; x < selTo && x < len(img); x++ {
				if img[x].Img != nil {
					v.images.tint(c, v.scheme.SelBg, f.x0+x*cw, y, cw, ch)
				}
			}
		}
	}
	v.images.sweep()
	v.drawCursor(&pal, defFg, defBg)
}

// drawCells draws a run of cells that look the same. The background is
// already there; k.bg is only used to mix shades from.
func (v *view) drawCells(cells []term.Cell, x, y int, k look) {
	f, c := &v.frame, v.canvas
	f.units, f.dx = f.units[:0], f.dx[:0]
	blank, at := true, x
	for _, cell := range cells {
		if cell.A&term.AttrWideCont != 0 {
			continue
		}
		r, w := cell.R, v.cellW
		if cell.A&term.AttrWide != 0 {
			w *= 2
		}
		if r < ' ' {
			r = ' '
		}
		if drawBox(c, r, at, y, w, v.cellH, k.fg, k.bg) {
			r = ' '
		}
		if v.ctl != 0 && r >= 0x2400 && r <= 0x2426 {
			box := win.Rect(at, y, w, v.cellH)
			c.SetFont(v.ctl)
			c.TextRun(at, y, []uint16{uint16(r)}, nil, k.fg, &box)
			r = ' '
		}
		at += w
		if r != ' ' {
			blank = false
		}
		if r > 0xffff {
			hi, lo := utf16.EncodeRune(r)
			f.units = append(f.units, uint16(hi), uint16(lo))
			f.dx = append(f.dx, int32(w), 0)
		} else {
			f.units = append(f.units, uint16(r))
			f.dx = append(f.dx, int32(w))
		}
	}
	if !blank {
		c.SetFont(v.fonts[k.font])
		c.TextRun(x, y, f.units, f.dx, k.fg, nil)
	}
	if k.lines != 0 {
		th := max(v.cellH/16, 1)
		w := len(cells) * v.cellW
		if k.lines&term.AttrUnderline != 0 {
			c.Fill(win.Rect(x, y+min(v.ascent+th, v.cellH-th), w, th), k.fg)
		}
		if k.lines&term.AttrStrike != 0 {
			c.Fill(win.Rect(x, y+v.ascent*2/3, w, th), k.fg)
		}
	}
}

// drawImages draws a row's image fragments, neighbours in one piece.
func (v *view) drawImages(img []term.ImgFrag, x0, y int) {
	cw, ch := v.cellW, v.cellH
	for x := 0; x < len(img); {
		fr := img[x]
		if fr.Img == nil || fr.Img.CellW <= 0 || fr.Img.CellH <= 0 {
			x++
			continue
		}
		end := x + 1
		for end < len(img) && img[end].Img == fr.Img && img[end].Y == fr.Y && img[end].X == fr.X+(end-x)*fr.Img.CellW {
			end++
		}
		if b := v.images.get(fr.Img, cw, ch); b != nil {
			// the bitmap may have another cell size than the image and the
			// screen; the last cells of an image are only partly covered
			sx, sy := fr.X/fr.Img.CellW*b.cellW, fr.Y/fr.Img.CellH*b.cellH
			sw, sh := min((end-x)*b.cellW, b.c.W-sx), min(b.cellH, b.c.H-sy)
			if sw > 0 && sh > 0 {
				dw, dh := max(sw*cw/b.cellW, 1), max(sh*ch/b.cellH, 1)
				win.AlphaBlend(v.canvas.DC, x0+x*cw, y, dw, dh, b.c.DC, sx, sy, sw, sh, 255)
			}
		}
		x = end
	}
}

func (v *view) drawCursor(p *palette, defFg, defBg uint32) {
	f, c := &v.frame, v.canvas
	if !f.curOn || f.curX >= f.cols {
		return
	}
	if v.focused && f.curBlink && v.blinkOff {
		return
	}
	cell := term.Cell{R: ' '}
	if cells := f.lines[f.curY].cells; f.curX < len(cells) {
		cell = cells[f.curX]
	}
	w := v.cellW
	if cell.A&term.AttrWide != 0 {
		w *= 2
	}
	x, y, h := f.x0+f.curX*v.cellW, f.y0+f.curY*v.cellH, v.cellH
	col := v.scheme.Cursor
	th := max(2*v.dpi/96, 1)
	switch {
	case !v.focused:
		t := max(v.dpi/96, 1)
		c.Fill(win.Rect(x, y, w, t), col)
		c.Fill(win.Rect(x, y+h-t, w, t), col)
		c.Fill(win.Rect(x, y, t, h), col)
		c.Fill(win.Rect(x+w-t, y, t, h), col)
	case f.curStyle == term.CursorUnderline:
		c.Fill(win.Rect(x, y+h-th, w, th), col)
	case f.curStyle == term.CursorBar:
		c.Fill(win.Rect(x, y, th, h), col)
	default:
		c.Fill(win.Rect(x, y, w, h), col)
		k := v.look(p, &cell, defFg, defBg)
		k.fg, k.bg = v.scheme.Bg, col
		if !k.hidden {
			v.drawCells([]term.Cell{cell}, x, y, k)
		}
	}
}
