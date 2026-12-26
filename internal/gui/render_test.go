//go:build windows

package gui

import (
	"strings"
	"testing"

	"bauderick/internal/profile"
	"bauderick/internal/win"
)

// TestWhites checks the two whites of the palette in a light scheme: they are
// dark as text on the plain background, and white next to a colour.
func TestWhites(t *testing.T) {
	a, tb := testApp(t)
	v := tb.view
	show := func(scheme string, want map[string][2]uint32) {
		t.Helper()
		edit(tb, func(p *profile.Profile) { p.Scheme = scheme })
		a.pump()
		pal := newPalette(&v.scheme, v.prof.BoldBright)
		for sgr, w := range want {
			feed(tb, "\x1b[2J\x1b[H\x1b["+sgr+"mx\x1b[0m")
			v.drawFor(t)
			k := v.look(&pal, &v.frame.lines[0].cells[0], v.scheme.Fg, v.scheme.Bg)
			if k.fg != w[0] || k.bg != w[1] {
				t.Errorf("%s, SGR %s: %06x on %06x, want %06x on %06x", scheme, sgr, k.fg, k.bg, w[0], w[1])
			}
		}
	}
	const white, bright = 0xd9d9d9, 0xf7f7f7
	light, dark := profile.Schemes["Light"], profile.Schemes["Dark"]
	show("Light", map[string][2]uint32{
		"37":    {light.ANSI[7], light.Bg},
		"97":    {light.ANSI[15], light.Bg},
		"47":    {light.Fg, white},
		"107":   {light.Fg, bright},
		"37;44": {white, light.ANSI[4]},
		"97;41": {bright, light.ANSI[1]},
		"31;47": {light.ANSI[1], white},
	})
	show("Dark", map[string][2]uint32{
		"37":    {dark.ANSI[7], dark.Bg},
		"47":    {dark.Fg, dark.ANSI[7]},
		"97;41": {dark.ANSI[15], dark.ANSI[1]},
	})
}

// TestBoxDrawing probes a cell of 16 by 20 pixels. The five columns and rows
// of a picture are the margin, the first line of a double stroke, the centre,
// the second line and the other margin.
func TestBoxDrawing(t *testing.T) {
	const w, h, fg, bg = 16, 20, 0xffffff, 0x000000
	c := win.NewCanvas(w, h)
	if c == nil {
		t.Fatal("no canvas")
	}
	defer c.Free()
	draw := func(r rune) {
		t.Helper()
		c.Fill(win.Rect(0, 0, w, h), bg)
		if !drawBox(c, r, 0, 0, w, h, fg, bg) {
			t.Errorf("U+%04X is left to the font", r)
		}
		c.Flush()
	}
	picture := func(xs, ys []int) string {
		var b strings.Builder
		for i, y := range ys {
			if i > 0 {
				b.WriteByte('/')
			}
			for _, x := range xs {
				if c.Pix[y*w+x]&0xffffff == fg {
					b.WriteByte('#')
				} else {
					b.WriteByte('.')
				}
			}
		}
		return b.String()
	}
	for r, want := range map[rune]string{
		0x2596: "../#.", 0x2597: "../.#", 0x2598: "#./..", 0x2599: "#./##", 0x259a: "#./.#",
		0x259b: "##/#.", 0x259c: "##/.#", 0x259d: ".#/..", 0x259e: ".#/#.", 0x259f: ".#/##",
	} {
		draw(r)
		// at the corners and next to the centre, as a quadrant has no gaps
		for _, at := range [][2][]int{{{0, w - 1}, {0, h - 1}}, {{w/2 - 1, w / 2}, {h/2 - 1, h / 2}}} {
			if got := picture(at[0], at[1]); got != want {
				t.Errorf("U+%04X at %v is %s, want %s", r, at, got, want)
			}
		}
	}
	for r, part := range map[rune]float64{0x2591: 0.25, 0x2592: 0.5, 0x2593: 0.75} {
		draw(r)
		for i, p := range c.Pix {
			if p&0xffffff != win.Mix(bg, fg, part) {
				t.Errorf("U+%04X: pixel %d is %06x", r, i, p&0xffffff)
				break
			}
		}
	}
	xs, ys := []int{1, 4, 8, 10, 14}, []int{1, 6, 9, 12, 18}
	for r, want := range map[rune]string{
		0x2550: "...../#####/...../#####/.....",
		0x2551: ".#.#./.#.#./.#.#./.#.#./.#.#.",
		0x2554: "...../.####/.#.../.#.##/.#.#.",
		0x255d: ".#.#./##.#./...#./####./.....",
		0x255f: ".#.#./.#.#./.#.##/.#.#./.#.#.",
		0x2560: ".#.#./.#.##/.#.../.#.##/.#.#.",
		0x2566: "...../#####/...../##.##/.#.#.",
		0x256a: "..#../#####/..#../#####/..#..",
		0x256c: ".#.#./##.##/...../##.##/.#.#.",
	} {
		draw(r)
		if got := picture(xs, ys); got != want {
			t.Errorf("U+%04X is %s, want %s", r, got, want)
		}
	}
}

// TestEmptyWindow draws the window with no session open.
func TestEmptyWindow(t *testing.T) {
	a, tb := testApp(t)
	a.showOff(900, 600)
	a.closeTab(tb)
	a.pump()
	win.UpdateWindow(a.hwnd)
	c := win.Capture(a.hwnd)
	if c == nil {
		t.Fatal("no picture")
	}
	defer c.Free()
	frame, r := win.WindowRect(a.hwnd), win.ClientRect(a.hwnd)
	x0, y0 := win.MapPoint(a.hwnd, 0, 0, 0)
	x0, y0 = x0-int(frame.Left), y0-int(frame.Top)
	// two lines of text, the second half a line further down
	font := win.NewCanvas(1, 1)
	defer font.Free()
	font.SetFont(a.uiFont)
	_, lineH := font.TextSize("X")
	face, top := win.SysColor(win.COLOR_BTNFACE), y0+r.H()*2/5
	inked := func(from, to int) (n int) {
		for y := top + from; y < top+to; y++ {
			for x := x0; x < x0+r.W(); x++ {
				if c.Pix[y*c.W+x]&0xffffff != face {
					n++
				}
			}
		}
		return n
	}
	first, second := inked(0, lineH), inked(lineH*3/2, lineH*5/2)
	if first < 100 || second <= first {
		t.Errorf("the hint has %d and %d pixels", first, second)
	}
	if n := inked(lineH*3, lineH*5); n != 0 {
		t.Errorf("%d pixels below the hint", n)
	}
}
