package term

import (
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// imageCase is output with images in it, for a screen of 20 by 6 cells of
// 10 by 20 pixels.
type imageCase struct {
	name string
	in   string
	opt  func(*Options)
}

// imageCases are images of all kinds in all places.
func imageCases() []imageCase {
	const st = "\x1b\\"
	aspect := func(o *Options) { o.SixelAspect = true }
	short := func(n int) func(*Options) { return func(o *Options) { o.Scrollback = n } }
	latin := func(o *Options) { o.Charset = CharsetLatin1 }
	pic := func(p, raster string, w, h int) string { return "\x1bP" + p + "q" + raster + string(sixelBody(w, h)) }
	text := ""
	for i := range 9 {
		text += fmt.Sprintf("\x1b[4%dmline %d 漢字漢字 and a long tail\x1b[m\r\n", i%8, i)
	}
	wrapped := strings.Repeat("0123456789", 11)
	small, tall := pic("", "\"1;1;47;50", 47, 50), pic("", "", 63, 400)
	clear := pic("0;1", "", 55, 75)
	colours := "\x1bPq\"1;1;40;60#1;2;100;0;0#1!30~-#1;2;0;100;0#1!30~-#0;2;0;0;100#2;1;120;50;100#2!20N-!30~"
	return []imageCase{
		{"at the cursor", "ab\r\ncd" + small + st + "x", nil},
		{"after text", text + "\x1b[2;4H" + small + st + "x", nil},
		{"after a full row", wrapped + "\x1b[3;1H" + wrapped[:20] + small + st + "x", nil},
		{"on the last row", text + "abc" + small + st + "\r\nx", nil},
		{"taller than the screen", text + tall + st + "\r\nx", nil},
		{"taller, declared", text + pic("", "\"1;1;63;400", 63, 400) + st, nil},
		{"over wrapped text", wrapped + "\x1b[2;3H" + tall + st, nil},
		{"no scrollback", text + tall + st, short(0)},
		{"short scrollback", text + tall + st + text, short(3)},
		{"scrollback trimmed on the way", strings.Repeat("line\r\n", 262) + tall + st, short(3)},
		{"scrollback trimmed twice", strings.Repeat("line\r\n", 255) + pic("0", "\"9;1", 9, 400) + st + tall + st + tall + st + tall + st, short(1)},
		{"in a region", text + "\x1b[2;4r\x1b[3;2H" + tall + st, nil},
		{"region at the top", text + wrapped + "\x1b[1;4r\x1b[4;2H" + tall + st, nil},
		{"at the bottom of a region", text + "\x1b[2;4r\x1b[4;2H" + small + st, nil},
		{"above a region", wrapped + "\x1b[3;4r\x1b[1;2H" + tall + st, nil},
		{"below a region", text + "\x1b[1;3r\x1b[5;2H" + tall + st, nil},
		{"on the last row, below a region", text + "\x1b[1;3r\x1b[6;2H" + small + st, nil},
		{"display mode", text + "\x1b[?80h\x1b[4;8H" + small + st + "x", nil},
		{"display mode, tall", text + "\x1b[2;3r\x1b[?80h\x1b[4;8H" + tall + st + "x", nil},
		{"transparent over text", text + "\x1b[2;4H" + clear + st, nil},
		{"transparent over an image", small + st + "\x1b[2;3H" + clear + st, nil},
		{"transparent, tall, over an image", tall + st + "\x1b[2;3H" + pic("0;1", "", 90, 300) + st, nil},
		{"transparent and declared", small + st + "\x1b[2;3H" + pic("0;1", "\"1;1;80;90", 55, 32) + st, nil},
		{"opaque over an image", tall + st + "\x1b[2;3H" + small + st, nil},
		{"small over an image", tall + st + "\x1b[2;3H" + pic("", "", 13, 11) + st, nil},
		{"over an image of other cells", "\x1b[H" + small + st + "\xff\x1b[H" + clear + st, nil},
		{"over wide characters", "漢字漢字漢字\r\n漢字漢字漢字\x1b[1;4H" + pic("", "", 45, 30) + st, nil},
		{"declared larger", text + "\x1b[2;1H" + pic("", "\"1;1;130;170", 47, 50) + st, nil},
		{"declared smaller", text + "\x1b[2;1H" + pic("", "\"1;1;20;20", 47, 50) + st, nil},
		{"declared wider, lower", text + "\x1b[2;1H" + pic("", "\"1;1;90;13", 47, 50) + st, nil},
		{"nothing drawn", text + "\x1b[2;1H\x1bPq\"1;1;50;70" + st, nil},
		{"nothing drawn, transparent", text + "\x1b[2;1H\x1bP0;1q\"1;1;50;70" + st, nil},
		{"declared late", text + pic("", "", 47, 50) + "\"1;1;80;90!3~" + st, nil},
		{"VT340 aspect", text + "\x1b[2;1H" + small[:2] + "0q" + string(sixelBody(47, 100)) + st, aspect},
		{"aspect of P1", text + "\x1b[2;1H" + pic("2", "", 47, 30) + st, aspect},
		{"aspect declared", text + "\x1b[2;1H" + pic("", "\"3;1;47;30", 47, 40) + st, nil},
		{"aspect grows late", text + pic("", "", 47, 50) + "\"7;1#3!9~" + st, nil},
		{"aspect shrinks late", text + pic("", "\"9;1", 47, 60) + "\"1;1#3!9~-" + string(sixelBody(47, 90)) + st, nil},
		{"wider than the room", text + "\x1b[2;13H" + pic("", "", 300, 50) + st, nil},
		{"declared wider than the room", text + "\x1b[2;13H" + pic("0;1", "\"1;1;900;40", 30, 50) + st, nil},
		{"in the last column", text + "\x1b[2;20H" + pic("", "", 300, 50) + st, nil},
		{"palette changes", text + colours + st, nil},
		{"shared palette", "\x1b[?1070l" + colours + st + "\r\n\x1bPq#1!9~#2!9~#0!9~" + st, nil},
		{"private palette", colours + st + "\r\n\x1bPq#1!9~#2!9~#0!9~" + st, nil},
		{"empty", text + "\x1bPq" + st + "a\x1bPq#1" + st + "b\x1bPq????-??" + st + "c", nil},
		{"cancelled", text + small[:len(small)/2] + "\x18x", nil},
		{"substituted", text + tall[:len(tall)/2] + "\x1ax", nil},
		{"cut short by CSI", text + tall[:len(tall)/2] + "\x1b[3;1Hx", nil},
		{"cut short by another image", text + tall[:len(tall)/3] + clear + st, nil},
		{"cut short by a C1 control", text + tall[:len(tall)/2] + "\x85x", latin},
		{"ended by a C1 control", text + tall + "\x9cx", latin},
		{"turns into text", text + tall[:len(tall)/2] + "\r\nCPU: BCM2835 (rev. 3.1), at 700 MHz = {*}\r\nDRAM: 448 MiB (*)\r\n=> ", nil},
		{"not complete", text + tall[:len(tall)/2], nil},
		{"on the alternate screen", text + "\x1b[?1049h\x1b[4;1H" + tall + st + "x\x1b[?1049l", nil},
		{"left on the alternate screen", wrapped + "\x1b[?1049h\x1b[4;1H" + wrapped + small + st, nil},
		{"control codes shown", small + st, func(o *Options) { o.ShowControls = true }},
	}
}

// terminal makes the terminal for the case.
func (c *imageCase) terminal() *Terminal {
	o := DefaultOptions()
	if c.opt != nil {
		c.opt(&o)
	}
	return New(20, 6, o)
}

// write writes p, in which 0xff stands for a change of the cell size.
func (c *imageCase) write(tm *Terminal, p []byte) {
	for i, part := range strings.Split(string(p), "\xff") {
		if i > 0 {
			tm.SetCellSize(8, 16)
		}
		tm.Write([]byte(part))
	}
}

// padAll has the same effect on the scrollback as looking at all of it.
func (t *Terminal) padAll() {
	for y := -len(t.sb); y < 0; y++ {
		t.line(y)
	}
}

// equal compares all there is to two terminals.
func equal(t *testing.T, what string, got, want *Terminal) {
	t.Helper()
	got.padAll()
	want.padAll()
	if reflect.DeepEqual(got, want) {
		return
	}
	a, b := reflect.ValueOf(got).Elem(), reflect.ValueOf(want).Elem()
	for i := range a.NumField() {
		if x, y := fmt.Sprintf("%+v", a.Field(i)), fmt.Sprintf("%+v", b.Field(i)); x != y && len(x)+len(y) < 200 {
			t.Errorf("%s: %s is %s, want %s", what, a.Type().Field(i).Name, x, y)
		}
	}
	for y := -max(len(got.sb), len(want.sb)); y < min(got.rows, want.rows); y++ {
		if !reflect.DeepEqual(got.line(y), want.line(y)) {
			t.Errorf("%s: line %d differs", what, y)
		}
	}
	t.Fatalf("%s: the terminals differ", what)
}

// cellPixels is what a cell shows of an image, without the pixels at the end
// that are clear.
func cellPixels(f ImgFrag) []uint32 {
	var out []uint32
	if f.Img == nil {
		return nil
	}
	for y := range f.Img.CellH {
		for x := range f.Img.CellW {
			p := uint32(0)
			if f.X+x < f.Img.W && f.Y+y < f.Img.H {
				p = f.Img.Pix[(f.Y+y)*f.Img.W+f.X+x]
			}
			out = append(out, p)
		}
	}
	for len(out) > 0 && out[len(out)-1] == 0 {
		out = out[:len(out)-1]
	}
	return out
}

// looksLike compares what a view would see of two terminals.
func looksLike(t *testing.T, what string, got, want *Terminal) {
	t.Helper()
	if got.ScrollbackLen() != want.ScrollbackLen() || got.Pushed() != want.Pushed() {
		t.Fatalf("%s: scrollback %d of %d, want %d of %d", what, got.ScrollbackLen(), got.Pushed(), want.ScrollbackLen(), want.Pushed())
	}
	x1, y1, on1 := got.Cursor()
	x2, y2, on2 := want.Cursor()
	if x1 != x2 || y1 != y2 || on1 != on2 {
		t.Fatalf("%s: cursor %d,%d, want %d,%d", what, x1, y1, x2, y2)
	}
	if a, b := got.Text(), want.Text(); a != b {
		t.Fatalf("%s: text %q, want %q", what, a, b)
	}
	for y := -got.ScrollbackLen() - 1; y <= got.rows; y++ {
		a, b := got.Line(y), want.Line(y)
		if (a == nil) != (b == nil) {
			t.Fatalf("%s: line %d is there: %v", what, y, a != nil)
		}
		if a == nil {
			continue
		}
		// the cells hidden beyond the edge are of no concern to a view
		if !slices.Equal(a.Cells[:got.cols], b.Cells[:got.cols]) || a.Wrapped != b.Wrapped || a.hasImage() != b.hasImage() {
			t.Fatalf("%s: line %d is\n%+v\nwant\n%+v", what, y, a, b)
		}
		for x := range min(len(a.Img), got.cols) {
			if a.hasImage() && !slices.Equal(cellPixels(a.Img[x]), cellPixels(b.Img[x])) {
				t.Fatalf("%s: line %d, column %d has other pixels", what, y, x)
			}
		}
	}
}

// endNow completes the image being received as if nothing more had been
// declared than is there.
func (t *Terminal) endNow() {
	if d := t.sx; d != nil {
		d.cmd, d.decH = 0, min(d.decH, d.h)
		t.finishSixel()
	}
}

// watcher looks at a terminal like a view, and keeps the images it was given.
type watcher map[*Image]watched

type watched struct {
	pix  []uint32
	part bool // of an image that was not complete
}

func (w watcher) look(tm *Terminal) {
	tm.Cursor()
	for y := -tm.ScrollbackLen(); y < tm.rows; y++ {
		for _, f := range tm.Line(y).Img {
			if f.Img != nil && w[f.Img].pix == nil {
				w[f.Img] = watched{pix: slices.Clone(f.Img.Pix)}
			}
		}
	}
	if tm.sx != nil {
		for _, s := range tm.sx.seen {
			if s.img != nil {
				w[s.img] = watched{w[s.img].pix, true}
			}
		}
	}
}

// check reports images that have changed, and parts of images that a view
// would keep in memory though the image is complete.
func (w watcher) check(t *testing.T, what string, tm *Terminal) {
	t.Helper()
	held := watcher{}
	held.look(tm)
	for img, was := range w {
		if was.pix != nil && !slices.Equal(img.Pix, was.pix) {
			t.Errorf("%s: an image has changed", what)
		}
		if was.part && !img.Dropped() {
			t.Errorf("%s: a part of an image is not marked as dropped", what)
		}
	}
	for img := range held {
		if img.Dropped() {
			t.Errorf("%s: a dropped image is on the screen", what)
		}
	}
}

// TestPartialEnd checks that it makes no difference for the result in what
// pieces an image comes, and whether anyone looks at it on the way.
func TestPartialEnd(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for _, c := range imageCases() {
		want := c.terminal()
		c.write(want, []byte(c.in))
		check(t, want)
		for _, k := range []struct {
			name string
			size func() int
			look bool
		}{
			{"bytes", func() int { return 1 }, true},
			{"bytes, not looked at", func() int { return 1 }, false},
			{"small pieces", func() int { return 1 + rnd.Intn(40) }, true},
			{"pieces", func() int { return 1 + rnd.Intn(2000) }, true},
		} {
			what := c.name + ", " + k.name
			tm, w := c.terminal(), watcher{}
			for in := []byte(c.in); len(in) > 0; {
				n := min(k.size(), len(in))
				c.write(tm, in[:n])
				if in = in[n:]; k.look {
					w.look(tm)
				}
			}
			check(t, tm)
			looksLike(t, what, tm, want)
			if want.sx != nil { // not complete: what is kept of it may differ
				tm.sx.forget()
				want.sx.forget()
			}
			equal(t, what, tm, want)
			if tm.sx == nil && !strings.Contains(c.in, "\xff") {
				w.check(t, what, tm)
			}
		}
	}
}

// TestPartialView checks what is on the screen while an image comes: just what
// would be there if it ended.
func TestPartialView(t *testing.T) {
	rnd := rand.New(rand.NewSource(2))
	for _, c := range imageCases() {
		in, tm := []byte(c.in), c.terminal()
		shown := 0
		for at := 0; at < len(in); {
			n := min(1+rnd.Intn(1+len(in)/25), len(in)-at)
			c.write(tm, in[at:at+n])
			at += n
			if tm.sx == nil {
				continue
			}
			want := c.terminal()
			c.write(want, in[:at])
			want.endNow()
			check(t, tm)
			looksLike(t, fmt.Sprintf("%s, %d of %d bytes", c.name, at, len(in)), tm, want)
			if tm.sx.h > 0 {
				shown++
			}
		}
		if shown < 5 && strings.Contains(c.name, "tall") {
			t.Errorf("%s: seen only %d times", c.name, shown)
		}
	}
}

// TestPartialScrolls follows an image that starts near the bottom, row by row.
func TestPartialScrolls(t *testing.T) {
	for _, declared := range []string{"", "\"1;1;40;200"} {
		tm := New(20, 6, DefaultOptions())
		tm.SetCellSize(10, 12) // two bands to a row
		tm.Write([]byte("\x1b[4;3Htext\x1b[4;3H\x1bPq" + declared + "#1;2;100;0;0"))
		if x, y, _ := tm.Cursor(); x != 2 || y != 3 || tm.Line(3).hasImage() || row(tm, 3) != "  text" {
			t.Fatalf("before the first pixel: cursor %d,%d, row %q", x, y, row(tm, 3))
		}
		for n := 1; n <= 12; n++ {
			tm.Write([]byte("#1!40~-!40~-"))
			up := max(n-3, 0)
			if _, y, _ := tm.Cursor(); y != min(2+n, 5) || tm.ScrollbackLen() != up || tm.Pushed() != uint64(up) {
				t.Fatalf("%d rows: cursor in row %d, scrollback %d", n, y, tm.ScrollbackLen())
			}
			for r := range n {
				l := tm.Line(3 + r - up)
				if row(tm, 3+r-up) != "" {
					t.Fatalf("%d rows: text %q in row %d", n, row(tm, 3+r-up), r)
				}
				for x := range l.Img {
					want := x >= 2 && x < 6
					if p := cellPixels(l.Img[x]); (len(p) == 120 && p[0] == red && p[119] == red) != want {
						t.Fatalf("%d rows: column %d of row %d has %d pixels", n, x, r, len(p))
					}
				}
			}
			if l := tm.Line(3 + n - up); l != nil && l.hasImage() {
				t.Fatalf("%d rows: one more has an image", n)
			}
			if len(tm.sb) != 0 || tm.scr[3].hasImage() {
				t.Fatal("the grid was changed before the image was complete")
			}
		}
	}
}

// TestPartialKeepsLines checks that the finished part of an image is not made
// again each time that it is looked at.
func TestPartialKeepsLines(t *testing.T) {
	tm := New(80, 24, DefaultOptions())
	tm.Write([]byte("\x1bPq\"1;1;600;800"))
	w := watcher{}
	for range 60 { // 18 rows
		for range 10 {
			tm.Write([]byte("#1!60~"))
			w.look(tm)
		}
		tm.Write([]byte("-"))
	}
	pixels := 0
	for img := range w {
		pixels += len(img.Pix)
	}
	if whole := 600 * 360; pixels > 50*whole {
		t.Errorf("%d pixels made for an image of %d", pixels, whole)
	}
	last := tm.Line(3)
	tm.Write([]byte("#2!600~"))
	if tm.Line(3) != last {
		t.Error("a line was made again")
	}
}

// TestPartialUser has the user do things while an image is coming. What they
// do must have the same result whether the image was looked at or not, and the
// screen must agree with it on the way.
func TestPartialUser(t *testing.T) {
	acts := map[string]func(*Terminal){
		"wider":            func(tm *Terminal) { tm.Resize(33, 6) },
		"narrower":         func(tm *Terminal) { tm.Resize(7, 6) },
		"higher":           func(tm *Terminal) { tm.Resize(20, 13) },
		"lower":            func(tm *Terminal) { tm.Resize(20, 2) },
		"tiny":             func(tm *Terminal) { tm.Resize(2, 1) },
		"clear screen":     (*Terminal).ClearScreen,
		"clear scrollback": (*Terminal).ClearScrollback,
		"reset":            (*Terminal).Reset,
		"disconnect":       (*Terminal).Interrupt,
		"cell size":        func(tm *Terminal) { tm.SetCellSize(7, 13) },
		"less memory":      func(tm *Terminal) { o := tm.opt; o.SixelMemory = 1; tm.SetOptions(o) },
		"less scrollback":  func(tm *Terminal) { o := tm.opt; o.Scrollback = 2; tm.SetOptions(o) },
		"no scrollback":    func(tm *Terminal) { o := tm.opt; o.Scrollback = 0; tm.SetOptions(o) },
		"no sixel":         func(tm *Terminal) { o := tm.opt; o.Sixel = false; tm.SetOptions(o) },
		"control codes":    func(tm *Terminal) { o := tm.opt; o.ShowControls = true; tm.SetOptions(o) },
	}
	for _, c := range imageCases() {
		if c.opt != nil || strings.Contains(c.in, "\xff") {
			continue
		}
		for name, act := range acts {
			what := c.name + ", " + name
			tm, quiet, w := c.terminal(), c.terminal(), watcher{}
			const parts = 6
			half, at := len(c.in)/2, 0
			for i := 1; i <= parts; i++ {
				to := len(c.in) * i / parts
				tm.Write([]byte(c.in[at:to]))
				quiet.Write([]byte(c.in[at:to]))
				at = to
				w.look(tm)
				if at == half {
					act(tm)
					act(quiet)
				}
				w.look(tm)
				invariants(t, tm)
				if tm.sx == nil {
					continue
				}
				want := c.terminal()
				want.Write([]byte(c.in[:min(at, half)]))
				if at >= half {
					act(want)
					want.Write([]byte(c.in[half:at]))
				}
				want.endNow()
				looksLike(t, fmt.Sprintf("%s, part %d", what, i), tm, want)
			}
			tm.sx.forget()
			equal(t, what, tm, quiet)
			if tm.sx == nil {
				w.check(t, what, tm)
			}
			tm.endNow()
			quiet.endNow()
			equal(t, what+", ended", tm, quiet)
		}
	}
}

// TestPartialOverDropped lowers the memory limit while an image comes in over
// one that is then given up.
func TestPartialOverDropped(t *testing.T) {
	tm := New(80, 24, DefaultOptions())
	tm.Write([]byte("\x1bPq#1;2;100;0;0" + strings.Repeat("!700~-", 70) + "\x1b\\\r\n\x1bPq!9~\x1b\\"))
	tm.Write([]byte("\x1b[2;2H\x1bP0;1q#2;2;0;0;100!30@-!30@"))
	old := tm.scr[1].Img[1].Img
	if p := cellPixels(tm.Line(1).Img[1]); p[0] != blue || p[199] != red {
		t.Fatalf("over the image: %08x and %08x", p[0], p[199])
	}
	o := tm.Options()
	o.SixelMemory = 1
	tm.SetOptions(o)
	if p := cellPixels(tm.Line(1).Img[1]); !old.Dropped() || p[0] != blue || p[10] != 0 {
		t.Errorf("dropped: %v, %08x and %08x are left", old.Dropped(), p[0], p[10])
	}
}
