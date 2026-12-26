//go:build windows

package gui

import "bauderick/internal/win"

// Line drawing and block characters are drawn here rather than by the
// font, so that they fill the cell exactly and join whatever the font is.

// boxArms gives the strokes of U+2500 to U+257F, four digits each: up,
// right, down and left; 0 none, 1 light, 2 heavy, 3 double. "...." is left
// to the font.
const boxArms = "" +
	"0101" + "0202" + "1010" + "2020" + "...." + "...." + "...." + "...." + // 2500
	"...." + "...." + "...." + "...." + "0110" + "0210" + "0120" + "0220" + // 2508
	"0011" + "0012" + "0021" + "0022" + "1100" + "1200" + "2100" + "2200" + // 2510
	"1001" + "1002" + "2001" + "2002" + "1110" + "1210" + "2110" + "1120" + // 2518
	"2120" + "2210" + "1220" + "2220" + "1011" + "1012" + "2011" + "1021" + // 2520
	"2021" + "2012" + "1022" + "2022" + "0111" + "0112" + "0211" + "0212" + // 2528
	"0121" + "0122" + "0221" + "0222" + "1101" + "1102" + "1201" + "1202" + // 2530
	"2101" + "2102" + "2201" + "2202" + "1111" + "1112" + "1211" + "1212" + // 2538
	"2111" + "1121" + "2121" + "2112" + "2211" + "1122" + "1221" + "2212" + // 2540
	"1222" + "2122" + "2221" + "2222" + "...." + "...." + "...." + "...." + // 2548
	"0303" + "3030" + "0310" + "0130" + "0330" + "0013" + "0031" + "0033" + // 2550
	"1300" + "3100" + "3300" + "1003" + "3001" + "3003" + "1310" + "3130" + // 2558
	"3330" + "1013" + "3031" + "3033" + "0313" + "0131" + "0333" + "1303" + // 2560
	"3101" + "3303" + "1313" + "3131" + "3333" + "0110" + "0011" + "1001" + // 2568, with round corners as square
	"1100" + "...." + "...." + "...." + "0001" + "1000" + "0100" + "0010" + // 2570
	"0002" + "2000" + "0200" + "0020" + "0201" + "1020" + "0102" + "2010" // 2578

// quadrants gives U+2596 to U+259F: bits for upper left, upper right,
// lower left and lower right.
var quadrants = [10]int{4, 8, 1, 1 | 4 | 8, 1 | 8, 1 | 2 | 4, 1 | 2 | 8, 2, 2 | 4, 2 | 4 | 8}

// drawBox draws r in the cell at (x, y) if it is a character handled here.
func drawBox(c *win.Canvas, r rune, x, y, w, h int, fg, bg uint32) bool {
	if r < 0x2500 || r > 0x259f {
		return false
	}
	fill := func(x0, y0, x1, y1 int, rgb uint32) {
		if x1 > x0 && y1 > y0 {
			c.Fill(win.Rect(x+x0, y+y0, x1-x0, y1-y0), rgb)
		}
	}
	if r >= 0x2580 {
		switch {
		case r == 0x2580:
			fill(0, 0, w, h/2, fg)
		case r <= 0x2588:
			fill(0, h-(int(r-0x2580)*h+4)/8, w, h, fg)
		case r <= 0x258f:
			fill(0, 0, (int(0x2590-r)*w+4)/8, h, fg)
		case r == 0x2590:
			fill(w/2, 0, w, h, fg)
		case r <= 0x2593:
			fill(0, 0, w, h, win.Mix(bg, fg, float64(r-0x2590)/4))
		case r == 0x2594:
			fill(0, 0, w, max((h+4)/8, 1), fg)
		case r == 0x2595:
			fill(w-max((w+4)/8, 1), 0, w, h, fg)
		default:
			q := quadrants[r-0x2596]
			for i := 0; i < 4; i++ {
				if q>>i&1 != 0 {
					x0, y0 := i&1*(w/2), i>>1*(h/2)
					x1, y1 := w/2, h/2
					if i&1 != 0 {
						x1 = w
					}
					if i>>1 != 0 {
						y1 = h
					}
					fill(x0, y0, x1, y1, fg)
				}
			}
		}
		return true
	}

	arms := boxArms[(r-0x2500)*4:][:4]
	if arms[0] == '.' {
		return false
	}
	up, right, down, left := arms[0]-'0', arms[1]-'0', arms[2]-'0', arms[3]-'0'
	t := max((w+4)/8, 1)   // light stroke
	g := max((w+2)/5, t+1) // from the centre to each stroke of a double line
	cx, cy := (w-t)/2, (h-t)/2

	// Each arm runs from the edge of the cell to where it meets the others.
	// meet finds that place for a stroke, as an offset from the centre
	// along the arm: near is the arm on the stroke's own side, far the one
	// across, and opposite the one straight on.
	meet := func(near, far byte) int {
		switch {
		case near == 3:
			return g
		case near != 0:
			return 0
		case far == 3:
			return -g
		}
		return 0
	}
	single := func(a, b, opposite byte) int {
		if opposite != 0 || a != 3 && b != 3 {
			return 0
		}
		if a == 3 && b == 3 {
			return g
		}
		return -g
	}
	// stroke draws one line of an arm: off is its place across the arm,
	// start its beginning along it, th its thickness
	stroke := func(arm, off, start, th int) {
		d := (th - t) / 2 // a heavy line is centred on the light one
		switch arm {
		case 0:
			fill(cx+off-d, 0, cx+off-d+th, cy-start+t+d, fg)
		case 1:
			fill(cx+start-d, cy+off-d, w, cy+off-d+th, fg)
		case 2:
			fill(cx+off-d, cy+start-d, cx+off-d+th, h, fg)
		case 3:
			fill(0, cy+off-d, cx-start+t+d, cy+off-d+th, fg)
		}
	}
	draw := func(arm int, kind, before, after, opposite byte) {
		// before is the arm on the side of negative offsets
		switch kind {
		case 1:
			stroke(arm, 0, single(before, after, opposite), t)
		case 2:
			stroke(arm, 0, single(before, after, opposite), t+2*max(t/2, 1))
		case 3:
			stroke(arm, -g, meet(before, after), t)
			stroke(arm, g, meet(after, before), t)
		}
	}
	draw(0, up, left, right, down)
	draw(1, right, up, down, left)
	draw(2, down, left, right, up)
	draw(3, left, up, down, right)
	return true
}
