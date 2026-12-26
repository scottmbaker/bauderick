package term

import (
	"testing"
)

var fuzzSeeds = []string{
	"plain text\r\nand more\ttabs\b\b\x07\x05",
	"\x1b[2;4r\x1b[?6h\x1b[3;3Hx\x1b[L\x1b[2M\x1b[3@\x1b[4P\x1b[5X\x1b[S\x1b[T\x1bM\x1bD\x1bE\x1b7\x1b8",
	"漢字\x1b[1;2Hx\x1b[@\x1b[P\x1b[K\x1b[4h漢\x1b[1K\x1b[1J\x1b[2J\x1b[3J\x1b[J",
	"\x1b[1;38;5;200;48:2::1:2:3m\x1b[58;5;1mtext\x1b[0m\x1b[7;4:3m",
	"\x1b[?1049h\x1b[?47l\x1b[?1047h\x1b[?1047l\x1b[?3h\x1b[?3l\x1b[?2lAB\x1bY  \x1b<\x1b[?7l0123456789012345678901234567890",
	"\x1b[c\x1b[>c\x1b[6n\x1b[?6n\x1b[18t\x1b[?2;1;0S\x1b[?25$p\x1bP$qm\x1b\\\x1b[x",
	"\x1b]0;title\x07\x1b]52;c;aGk=\x1b\\\x1b]P0123456\x1b]R\x1b_apc\x1b\\\x1b^pm\n\x1bXsos\x18",
	testImage,
	"\x1b[2;4r\x1b[4;3H" + testImage[:60],
	"\x1bP0;1q#1!40~-!30N-!50~-\"5;1;90;90#0;2;9;9;9~-~-~",
	"\x1bP0;1q\"2;1;30;40#1;1;120;50;100!20~-#300!3A$\x18\x1b[?80h\x1bPq~\x1b\\\x1b[?1070l\x1bPq#1;2;1;2;3~",
	"\x1b(0lqk\x0e\x1b)A#\x0f\x1bN\x1bO\x1bn\x1bo\x1b#8\x1b[!p\x1bc",
	"\x9b2J\x90q~\x9c\x9d0;x\x9c\xe2\x82\xac\xff\xc0\x80\xf0\x9f\x9a\x80",
	"\x1b[0;59;\"dir\";13p\x1b[|MFABC\x0e\x1b[999999999I\x1b[999999999b\x1b[99999;99999H",
	"\x1bH\x1b[3g\x1b[g\t\x1b[Z\x1b[2I\x1b[1;1H\x1b[5 q\x1b[20h\n\x1b[?1000h\x1b[?1006h",
}

// FuzzWrite feeds arbitrary output, with changes of size and of options
// between the pieces. A 0xFF in the data ends a piece; the two bytes after
// it say what happens there. Looking at the screen in between, where there may
// be an image that is not complete, must have no influence on anything.
func FuzzWrite(f *testing.F) {
	for i, s := range fuzzSeeds {
		f.Add([]byte(s+"\xff\x07\x03"+s+"\xff\x90\x05"+s), uint8(i), uint8(20), uint8(6))
	}
	f.Fuzz(func(t *testing.T, data []byte, mode, w, h uint8) {
		if len(data) > 1<<14 {
			return
		}
		o := DefaultOptions()
		o.Emulation, o.Charset = Emulation(mode%7), Charset(mode/7%3)
		o.Scrollback = []int{0, 1, 20, 1000}[mode/21%4]
		o.AllowClipboard, o.SixelAspect = true, mode&1 != 0
		tm := New(int(w)%100, int(h)%40, o)
		tm.SetCellSize(1+int(w)%12, 1+int(h)%24)
		quiet := New(int(w)%100, int(h)%40, o)
		quiet.SetCellSize(tm.cellW, tm.cellH)
		same := func() {
			t.Helper()
			invariants(t, tm)
			tm.sx.forget()
			f, q := *tm, *quiet
			f.Out, f.OnBell, f.OnTitle, f.OnClipboard, f.OnResize = nil, nil, nil, nil, nil
			q.OnResize = nil
			equal(t, "looked at", &f, &q)
			invariants(t, tm)
		}
		sent := 0
		tm.Out = func(b []byte) { sent += len(b) }
		tm.OnBell = func() {}
		tm.OnTitle = func(s string) {
			if !printable(s) || len(s) > 3*maxShort {
				t.Fatalf("title %q", s)
			}
		}
		tm.OnClipboard = func(string) {}
		tm.OnResize = func(c, r int) {
			tm.padAll()
			invariants(t, tm)
		}
		quiet.OnResize = func(c, r int) { quiet.padAll() }
		for len(data) > 0 {
			i := 0
			for i < len(data) && data[i] != 0xff {
				i++
			}
			tm.Write(data[:i])
			quiet.Write(data[:i])
			same()
			if i+2 >= len(data) {
				break
			}
			a, b := int(data[i+1]), int(data[i+2])
			data = data[i+3:]
			for _, tm := range []*Terminal{tm, quiet} {
				switch a % 8 {
				case 0:
					o.Charset = Charset(b % 3)
					tm.SetOptions(o)
				case 1:
					o.ShowControls = b&1 != 0
					o.Emulation = Emulation(b / 2 % 7)
					o.AutoWrap = b&32 == 0
					tm.SetOptions(o)
				case 2:
					tm.Write([]byte{0xff})
				case 3:
					if b&1 != 0 {
						tm.Reset()
					} else {
						tm.Interrupt()
					}
				case 4:
					if b&1 != 0 {
						tm.ClearScrollback()
					}
					tm.ClearScreen()
					tm.EncodeKey(Key(b%60), Mods(b%8))
					tm.EncodeMouse(b%3, b%5-1, a, b, 0)
				case 5:
					tm.SetCellSize(1+b%20, 1+b/8)
				default:
					tm.Resize(a/8*3, b%60)
				}
			}
			same()
		}
		if sent > 64*(1<<14) {
			t.Fatalf("%d bytes sent", sent)
		}
	})
}

// invariants must hold whatever was received.
func invariants(t *testing.T, tm *Terminal) {
	t.Helper()
	check(t, tm)
	cols, rows := tm.Size()
	if tm.top < 0 || tm.top > tm.bot || tm.bot >= rows || rows > 1 && tm.top == tm.bot {
		t.Fatalf("region %d-%d of %d rows", tm.top, tm.bot, rows)
	}
	if len(tm.tabs) != cols {
		t.Fatalf("%d tabs for %d columns", len(tm.tabs), cols)
	}
	if tm.wrapNext && tm.cx != cols-1 {
		t.Fatalf("a wrap is pending in column %d of %d", tm.cx, cols)
	}
	if s := tm.Text(); !printable(s) {
		t.Fatalf("text %q", s)
	}
	if len(tm.str) > maxStr || len(tm.inter) > maxInter+1 || len(tm.params) > maxParams || len(tm.params) != len(tm.sub) {
		t.Fatalf("parser holds %d, %d, %d", len(tm.str), len(tm.inter), len(tm.params))
	}
	seen := map[*Line]bool{}
	for y := -tm.ScrollbackLen(); y < rows; y++ {
		l := tm.Line(y)
		if seen[l] {
			t.Fatalf("line %d is there twice", y)
		}
		seen[l] = true
		for x, c := range l.Cells {
			if x+1 < len(l.Cells) && (c.A&AttrWide != 0) != (l.Cells[x+1].A&AttrWideCont != 0) || x == 0 && c.A&AttrWideCont != 0 {
				t.Fatalf("line %d: half a character at %d: %+v", y, x, l.Cells)
			}
			if c.A&AttrWide != 0 && x+1 == len(l.Cells) {
				t.Fatalf("line %d: half a character at the end", y)
			}
		}
		for x, f := range l.Img {
			if m := f.Img; m != nil && (len(m.Pix) != m.W*m.H || f.X >= m.W || f.Y >= m.H || m.CellW <= 0 || m.CellH <= 0) {
				t.Fatalf("line %d, column %d: fragment %d,%d of %dx%d", y, x, f.X, f.Y, m.W, m.H)
			}
		}
	}
	for _, l := range tm.free {
		if seen[l] {
			t.Fatal("a line is in use and free")
		}
	}
}

// FuzzSixel gives arbitrary data to the sixel decoder.
func FuzzSixel(f *testing.F) {
	for _, s := range []string{
		"\"1;1;150;40#1;2;100;0;0#1!150~-!150~", "\"2;1;5;5#1;1;120;50;100!3@$!3A-", "#0;2;0;0;0#300~!0~!99999~",
		"\"9999999;1;99999;99999~", "\"1;9999999~", "!9999999999?~", "-----~", "#;;;;;;;;;;;;~", "\"1;0;0;1~",
	} {
		f.Add([]byte(s), uint8(0), uint8(1), uint16(800))
	}
	f.Fuzz(func(t *testing.T, data []byte, p1, p2 uint8, maxW uint16) {
		if len(data) > 4096 {
			return
		}
		o := DefaultOptions()
		o.SixelAspect = p1&16 != 0
		tm := New(10, 3, o)
		tm.sixelPrivate = p1&32 == 0
		d := newSixelDec(tm, int(p1%16), int(p2%4))
		for _, b := range data {
			d.feed(b)
			if d.cap*d.stride > sixelMaxW*sixelMaxH || len(d.args) > 8 {
				t.Fatalf("%dx%d allocated, %d arguments", d.stride, d.cap, len(d.args))
			}
		}
		img, w, h := d.finish(1 + int(maxW)%1000)
		if w < 0 || w > sixelMaxW || h < 0 || h > sixelMaxH || (w == 0) != (h == 0) {
			t.Fatalf("area %dx%d", w, h)
		}
		if img == nil {
			return
		}
		if img.W <= 0 || img.H <= 0 || img.W > w || img.H > h || len(img.Pix) != img.W*img.H {
			t.Fatalf("image %dx%d in %dx%d", img.W, img.H, w, h)
		}
		for _, p := range img.Pix {
			if a := p >> 24; a != 0xff && p != 0 {
				t.Fatalf("pixel %08x", p)
			}
		}
	})
}
