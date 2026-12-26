package term

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// imageMemory is the memory held by the images of all lines, in bytes, and
// their number. Cells hidden beyond the edge of the grid count too.
func (t *Terminal) imageMemory() (bytes, n int) {
	seen := map[*Image]bool{}
	for _, s := range [][]*Line{t.scr, t.other, t.sb[:cap(t.sb)], t.free[:cap(t.free)]} {
		for _, l := range s {
			if l == nil {
				continue
			}
			for _, f := range l.Img {
				if f.Img != nil && !seen[f.Img] {
					seen[f.Img] = true
					bytes += len(f.Img.Pix) * 4
				}
			}
		}
	}
	return bytes, len(seen)
}

// TestImageMemory sends far more large images than may be kept, with a
// scrollback that would hold them all, and resizes in between.
func TestImageMemory(t *testing.T) {
	heap := func() int {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return int(m.HeapAlloc)
	}
	before := heap()
	o := DefaultOptions()
	o.SixelMemory = 64
	tm := New(200, 50, o)
	tm.SetCellSize(10, 20)
	big := []byte("\x1bPq#1" + strings.Repeat("!2000~-", 2000/6) + "\x1b\\\r\n")
	most, placed := 0, 0
	for i := 0; i < 60; i++ { // 16 MB each
		tm.Write([]byte(fmt.Sprintf("image %d\r\n", i)))
		tm.Write(big)
		placed++
		switch i % 10 {
		case 3:
			tm.Resize(90, 40) // hides more than half of each image
		case 6:
			tm.Resize(200, 50)
		case 9:
			tm.Write([]byte("\x1b[?1049h" + string(big) + "\x1b[?1049l")) // on the other screen
			placed++
		}
		held, n := tm.imageMemory()
		most = max(most, held)
		if held > 64<<20 || n == 0 {
			t.Fatalf("after %d images: %d kept, %d MB", placed, n, held>>20)
		}
	}
	used := heap() - before
	if tm.ScrollbackLen() < 60*100 {
		t.Errorf("only %d lines in the scrollback", tm.ScrollbackLen())
	}
	t.Logf("%d images: at most %d MB in images, %d MB of heap at the end", placed, most>>20, used>>20)
	if used > 160<<20 {
		t.Errorf("%d MB in use", used>>20)
	}
	// the newest is there, the oldest is not, and its text is
	var first, last *Image
	text := false
	for y := -tm.ScrollbackLen(); y < 50; y++ {
		l := tm.Line(y)
		text = text || strings.HasPrefix(string(LineText(l, 0, 20)), "image 0")
		if l.hasImage() {
			for _, f := range l.Img {
				if f.Img != nil {
					if first == nil {
						first = f.Img
					}
					last = f.Img
				}
			}
		}
	}
	if !text || last == nil || last.Dropped() {
		t.Errorf("text %v, last image %v", text, last != nil)
	}
	// a lower limit takes effect at once
	o.SixelMemory = 16
	tm.SetOptions(o)
	if held, n := tm.imageMemory(); held > 17<<20 || n != 1 || !first.Dropped() {
		t.Errorf("after lowering the limit: %d images, %d MB, the oldest dropped %v", n, held>>20, first.Dropped())
	}
	runtime.KeepAlive(tm)
}

const (
	black = 0xff000000
	red   = 0xffff0000
	green = 0xff00ff00
	blue  = 0xff0000ff
	white = 0xffffffff
)

// decode returns the image that data (from the parameters on) makes at the
// top left of an 80x24 screen of 10x20 cells.
func decode(t *testing.T, o Options, data string) (*Terminal, *Image) {
	t.Helper()
	tm := New(80, 24, o)
	tm.Write([]byte("\x1bP" + data + "\x1b\\"))
	check(t, tm)
	if l := tm.Line(0); l.Img != nil {
		return tm, l.Img[0].Img
	}
	return tm, nil
}

func TestSixelDecode(t *testing.T) {
	aspect := DefaultOptions()
	aspect.SixelAspect = true
	const r = "#1;2;100;0;0"
	for _, c := range []struct {
		name, data string
		w, h       int
		x, y       int // a pixel
		pix        uint32
		opt        *Options
	}{
		{"one sixel", "q" + r + "~", 1, 6, 0, 5, red, nil},
		{"height follows the bits", "q" + r + "@", 1, 1, 0, 0, red, nil},
		{"raster as drawn", "q\"1;1;3;6" + r + "!3~", 3, 6, 2, 5, red, nil},
		{"raster larger, opaque", "0;0q\"1;1;5;12" + r + "!3~", 5, 12, 4, 11, black, nil},
		{"the background is register 0", "0;2q\"1;1;5;12#0;2;100;100;100" + r + "!3~", 5, 12, 4, 11, white, nil},
		{"raster larger, transparent", "0;1q\"1;1;5;12" + r + "!3~", 3, 6, 2, 5, red, nil},
		{"raster smaller", "q\"1;1;2;2" + r + "!3~", 3, 6, 2, 5, red, nil},
		{"no raster, gap", "q" + r + "~?~", 3, 6, 1, 0, 0, nil},
		{"raster in the wrong order of size", "q\"1;1" + r + "~", 1, 6, 0, 0, red, nil},
		{"P3 is ignored", "0;1;40q" + r + "~", 1, 6, 0, 0, red, nil},
		{"repeat 0 is 1", "q" + r + "!0~", 1, 6, 0, 0, red, nil},
		{"repeat without a number", "q" + r + "!~", 1, 6, 0, 0, red, nil},
		{"huge repeat", "q" + r + "!99999999999~", 800, 6, 799, 5, red, nil}, // cut at the edge of the screen
		{"repeated blanks", "q" + r + "!5?~", 6, 6, 5, 0, red, nil},
		{"repeat lapses", "q" + r + "!5$~", 1, 6, 0, 0, red, nil},
		{"CR and NL", "q" + r + "~$#2;2;0;0;100?~-~", 2, 12, 0, 6, blue, nil},
		{"redefined later", "q" + r + "~" + "#1;2;0;0;100~", 2, 6, 0, 0, red, nil},
		{"register selected again", "q" + r + "#2;2;0;0;100~#1~", 2, 6, 1, 0, red, nil},
		{"register 257 is 1", "q#257;2;100;0;0#1~", 1, 6, 0, 0, red, nil},
		{"percentages too high", "q#1;2;200;0;0~", 1, 6, 0, 0, red, nil},
		{"components left out", "q#1;2;100~", 1, 6, 0, 0, red, nil},
		{"unknown colour space", "q#3;7;1;1;1~", 1, 6, 0, 0, defaultSixelPalette()[3], nil},
		{"default register", "q#2~", 1, 6, 0, 0, 0xffcc2121, nil},
		{"no colour selected", "q~", 1, 6, 0, 0, 0xff878787, nil},
		{"line breaks", "q\r\n#1;2;10\r\n0;0;\n0!\n1\r\n2~\r\n", 12, 6, 11, 5, red, nil},
		{"unknown characters", "q" + r + "~*%~", 2, 6, 1, 0, red, nil},
		{"8-bit and DEL", "q" + r + "~\x7f\xff~", 2, 6, 1, 0, red, nil},
		{"aspect from raster", "q\"2;1" + r + "@A", 2, 4, 1, 3, red, nil},
		{"aspect 1:1 in tens", "q\"10;10" + r + "~", 1, 6, 0, 0, red, nil},
		{"aspect absurd", "0;1q\"999999;1" + r + "@", 1, 4096, 0, 4095, red, nil},
		{"P1 is 2:1", "0q" + r + "~", 1, 12, 0, 11, red, &aspect},
		{"P1 is 5:1", "2q" + r + "~", 1, 30, 0, 29, red, &aspect},
		{"P1 is 1:1", "9q" + r + "~", 1, 6, 0, 5, red, &aspect},
		{"raster beats P1", "0q\"1;1" + r + "~", 1, 6, 0, 5, red, &aspect},
	} {
		o := DefaultOptions()
		if c.opt != nil {
			o = *c.opt
		}
		_, img := decode(t, o, c.data)
		if img == nil || img.W != c.w || img.H != c.h || len(img.Pix) != c.w*c.h {
			t.Errorf("%s: no image of %dx%d", c.name, c.w, c.h)
			if img != nil {
				t.Errorf("  but %dx%d", img.W, img.H)
			}
			continue
		}
		if p := img.Pix[c.y*c.w+c.x]; p != c.pix {
			t.Errorf("%s: pixel %d,%d is %08x, want %08x", c.name, c.x, c.y, p, c.pix)
		}
	}
	for _, data := range []string{"q", "q??", "q#1", "q$-$-", "1;1q\"1;1;0;0"} {
		if tm, img := decode(t, DefaultOptions(), data); img != nil || tm.cy != 0 {
			t.Errorf("%q makes an image", data)
		}
	}
}

func TestSixelRepeatAndHLS(t *testing.T) {
	tm, _ := newTest(10, 3)
	tm.Write([]byte("\x1bP0;1q#5;1;120;50;100!3@$!3A\x1b\\"))
	img := tm.Line(0).Img[0].Img
	if img == nil || img.W != 3 || img.H != 2 {
		t.Fatalf("image %+v", img)
	}
	if img.Pix[0] != 0xffff0000 { // HLS 120 is red in DEC's wheel
		t.Errorf("pixel %08x", img.Pix[0])
	}
}

// The hues of the DEC colour wheel, with blue at 0 degrees.
func TestSixelHLS(t *testing.T) {
	for _, c := range []struct {
		h, l, s int
		want    uint32
	}{
		{0, 50, 100, blue}, {60, 50, 100, 0xffff00ff}, {120, 50, 100, red}, {180, 50, 100, 0xffffff00},
		{240, 50, 100, green}, {300, 50, 100, 0xff00ffff}, {360, 50, 100, blue},
		{77, 0, 100, black}, {77, 100, 100, white}, {200, 50, 0, 0xff808080}, {120, 25, 100, 0xff800000},
		{120, 46, 28, 0xff965454}, // register 10 of a VT340
	} {
		if p := hlsColor(c.h, c.l, c.s); p != c.want {
			t.Errorf("HLS %d,%d,%d is %08x, want %08x", c.h, c.l, c.s, p, c.want)
		}
	}
}

func TestSixelRegisters(t *testing.T) {
	// private: a definition does not outlive its image
	tm := New(80, 24, DefaultOptions())
	tm.Write([]byte("\x1bPq#1;2;100;0;0~\x1b\\\r\n\x1bPq#1~\x1b\\"))
	if p := tm.Line(1).Img[0].Img.Pix[0]; p == red {
		t.Errorf("private register %08x", p)
	}
	// shared
	tm.Write([]byte("\x1b[?1070l\r\n\x1bPq#1;2;100;0;0~\x1b\\\r\n\x1bPq#1~\x1b\\"))
	if p := tm.Line(3).Img[0].Img.Pix[0]; p != red {
		t.Errorf("shared register %08x", p)
	}
}

func TestSixelPlacement(t *testing.T) {
	// 30x50 pixels, 3 columns by 3 rows of 10x20
	const img = "\x1bPq\"1;1;30;50#1!30~-!30~-!30~-!30~-!30~-!30~-!30~-!30~-!30B\x1b\\"
	rowsWith := func(tm *Terminal) string {
		s := ""
		for y := 0; y < tm.rows; y++ {
			if tm.Line(y).hasImage() {
				s += fmt.Sprint(y)
			}
		}
		return s
	}
	for _, c := range []struct {
		name, in string
		rows     string
		x, y, sb int
	}{
		// the cursor is left on the last row of the image, in its first column
		{"in the middle", "\x1b[2;3H" + img, "123", 2, 3, 0},
		{"at the bottom", "\x1b[5;3H" + img, "234", 2, 4, 2},
		{"with a line feed after", "\x1b[5;1H" + img + "\r\n", "123", 0, 4, 3},
		{"in a region", "\x1b[2;4r\x1b[4;1H" + img, "123", 0, 3, 0},
		{"below a region", "\x1b[1;3r\x1b[4;1H" + img, "34", 0, 4, 0},
		{"display mode", "\x1b[?80h\x1b[4;3H" + img, "012", 2, 3, 0},
		{"display mode off", "\x1b[?80h\x1b[?80l\x1b[2;1H" + img, "123", 0, 3, 0},
		{"after a full row", full + img, "012", 9, 2, 0},
		{"erased", img + "\x1b[2J", "", 0, 2, 0},
		{"one row erased", img + "\x1b[2K", "01", 0, 2, 0},
		{"on the alternate screen", "\x1b[?1049h" + img + "\x1b[?1049l", "", 0, 0, 0},
		{"cancelled", "\x1bPq#1!30~\x18", "0", 0, 0, 0},
		{"cut short by CSI", "\x1bPq#1!30~\x1b[3;1H", "0", 0, 2, 0},
	} {
		tm, _ := newTest(10, 5)
		tm.Write([]byte(c.in))
		check(t, tm)
		if s := rowsWith(tm); s != c.rows || tm.cx != c.x || tm.cy != c.y || tm.ScrollbackLen() != c.sb {
			t.Errorf("%s: rows %s, cursor %d,%d, scrollback %d", c.name, s, tm.cx, tm.cy, tm.ScrollbackLen())
		}
	}

	// in the scrollback, whole
	tm, _ := newTest(10, 5)
	tm.Write([]byte(img + strings.Repeat("\r\n", 10)))
	for y := 0; y < 3; y++ {
		if f := tm.Line(y - tm.ScrollbackLen()).Img[2]; f.Img == nil || f.X != 20 || f.Y != y*20 {
			t.Errorf("scrollback row %d: %+v", y, f)
		}
	}

	// off
	o := DefaultOptions()
	o.Sixel = false
	tm = New(10, 5, o)
	tm.Write([]byte("a" + img + "b"))
	if rowsWith(tm) != "" || screen(tm) != "ab" {
		t.Errorf("sixel off: %q", screen(tm))
	}
}

func TestSixel(t *testing.T) {
	tm, _ := newTest(20, 6)
	tm.SetCellSize(10, 20)
	// 12 wide, 12 high: a red band of 6 rows then a blue band of 6
	tm.Write([]byte("ab\x1bPq\"1;1;12;12#1;2;100;0;0#2;2;0;0;100#1!12~-#2!12~\x1b\\"))
	l := tm.Line(0)
	if l.Img == nil || l.Img[2].Img == nil || l.Img[3].Img == nil || l.Img[4].Img != nil {
		t.Fatalf("fragments not placed where expected")
	}
	img := l.Img[2].Img
	if img.W != 12 || img.H != 12 {
		t.Fatalf("size %dx%d", img.W, img.H)
	}
	if img.Pix[0] != 0xffff0000 || img.Pix[11*12+11] != 0xff0000ff {
		t.Errorf("pixels %08x %08x", img.Pix[0], img.Pix[11*12+11])
	}
	if l.Img[3].X != 10 || l.Img[3].Y != 0 {
		t.Errorf("fragment origin %d,%d", l.Img[3].X, l.Img[3].Y)
	}
	if x, y, _ := tm.Cursor(); x != 2 || y != 0 {
		t.Errorf("cursor %d,%d", x, y)
	}
	// text written over the image removes that fragment
	tm.Write([]byte("Z"))
	if tm.Line(0).Img[2].Img != nil || tm.Line(0).Img[3].Img == nil {
		t.Error("overwriting a cell should clear only its fragment")
	}
}

func TestSixelScrolls(t *testing.T) {
	tm, _ := newTest(10, 3)
	tm.SetCellSize(10, 10)
	// 6 pixel rows per band, 5 bands = 30 pixels = 3 rows, starting on the last row
	tm.Write([]byte("\x1b[3;1H\x1bPq#1~-~-~-~-~\x1b\\"))
	if tm.ScrollbackLen() != 2 {
		t.Fatalf("scrollback %d", tm.ScrollbackLen())
	}
	// the two blank lines above scrolled away; the image fills the screen
	for y := 0; y <= 2; y++ {
		if l := tm.Line(y); l.Img == nil || l.Img[0].Img == nil || l.Img[0].Y != y*10 {
			t.Errorf("line %d has no fragment in order", y)
		}
	}
}

func TestSixelOverText(t *testing.T) {
	// opaque: the text goes, whole characters of it
	tm, _ := newTest(10, 5)
	tm.Write([]byte("漢字漢字漢\x1b[1;2H\x1bPq\"1;1;20;20#1~\x1b\\"))
	if s := row(tm, 0); s != "    漢字漢" {
		t.Errorf("opaque: %q", s)
	}
	for x, c := range tm.Line(0).Cells {
		if wide := c.A&AttrWide != 0; wide != (x+1 < 10 && tm.Line(0).Cells[x+1].A&AttrWideCont != 0) {
			t.Errorf("half a character at %d", x)
		}
	}
	// transparent: it stays, and so does an image
	tm, _ = newTest(10, 5)
	tm.Write([]byte("abc\r\x1bP0;1q#1;2;100;0;0!12~\x1b\\\x1bP0;1q#2;2;0;0;100!3@!12?!3@\x1b\\"))
	if s := row(tm, 0); s != "abc" {
		t.Errorf("transparent: %q", s)
	}
	at := func(x, y int) uint32 {
		f := tm.Line(y / 20).Img[x/10]
		if f.Img == nil || f.X+x%10 >= f.Img.W || f.Y+y%20 >= f.Img.H {
			return 0
		}
		return f.Img.Pix[(f.Y+y%20)*f.Img.W+f.X+x%10]
	}
	for _, c := range []struct {
		x, y int
		want uint32
	}{{0, 0, blue}, {0, 1, red}, {5, 0, red}, {11, 5, red}, {12, 0, 0}, {15, 0, blue}, {15, 1, 0}, {0, 6, 0}} {
		if p := at(c.x, c.y); p != c.want {
			t.Errorf("pixel %d,%d is %08x, want %08x", c.x, c.y, p, c.want)
		}
	}
	// an opaque image smaller than its last cell leaves the rest of the cell
	tm.Write([]byte("\x1bPq\"1;1;3;3#3;2;0;100;0!3F\x1b\\"))
	if a, b := at(2, 2), at(5, 2); a != green || b != red {
		t.Errorf("small image: %08x beside %08x", a, b)
	}
}

// A board that is reset while it sends an image goes on with text, which has
// no ST. The text must appear again before long.
func TestSixelTurnsIntoText(t *testing.T) {
	const boot = "\r\nU-Boot 2024.01 (Jan 08 2024 - 15:37:48 +0000)\r\n\r\nCPU:   BCM2835 (rev. 3.1), at 700 MHz\r\nDRAM:  448 MiB\r\n" +
		"Core:  71 devices, 13 uclasses, devicetree: board\r\nMMC:   mmc@7e300000: 0\r\nLoading Environment from FAT... OK\r\nIn:    serial,usbkbd\r\n"
	for _, sixel := range []bool{true, false} {
		o := DefaultOptions()
		o.Sixel = sixel
		tm := New(80, 24, o)
		tm.Write([]byte("\x1bPq\"1;1;300;200#1;2;100;0;0!150~" + boot + "=> "))
		if s := screen(tm); !strings.Contains(s, "In:    serial,usbkbd|=>") {
			t.Errorf("sixel %v: %q", sixel, s)
		}
		// but a few errors on the line do not stop an image
		tm = New(80, 24, o)
		tm.Write([]byte("\x1bPq" + strings.Repeat("#1!50~%$#2~~~AAAAA!20B?????~~~~~~~-", 40) + "\x1b\\$"))
		if s := strings.Trim(screen(tm), "| "); s != "$" {
			t.Errorf("sixel %v with errors: %q", sixel, s)
		}
	}
}

func TestSixelMemory(t *testing.T) {
	held := func() uint64 {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		return m.HeapAlloc >> 20
	}
	before := held()
	tm := New(200, 5, DefaultOptions())
	for i := 0; i < 60; i++ { // each is 25 MB, from 40 bytes
		tm.Write([]byte("\x1bPq\"1;1;99999;99999#1!99999~\x1b\\"))
	}
	check(t, tm)
	if n := held() - before; n > 400 {
		t.Errorf("%d MiB held", n)
	}
	if !tm.Line(0).hasImage() {
		t.Error("the image on the screen is gone")
	}
	runtime.KeepAlive(tm)
}
