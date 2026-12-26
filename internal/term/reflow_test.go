package term

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

// allRows is the scrollback and the screen, without the blank rows at the end.
func allRows(t *Terminal) []*Line {
	var out []*Line
	for y := -t.ScrollbackLen(); y < t.rows; y++ {
		out = append(out, t.Line(y))
	}
	for len(out) > 0 && out[len(out)-1].blank() {
		out = out[:len(out)-1]
	}
	return out
}

// history describes every row at the current width, with colours and attributes.
func history(t *Terminal) []string {
	var out []string
	for _, l := range allRows(t) {
		var b strings.Builder
		cells := l.text()
		if l.Wrapped && !l.hasImage() {
			cells = l.wrappedText(t.cols)
		}
		for _, c := range cells {
			if c.R == 0 {
				c.R = ' '
			}
			fmt.Fprintf(&b, "%c", c.R)
			if c.Fg != 0 || c.Bg != 0 || c.A != 0 {
				fmt.Fprintf(&b, "{%x,%x,%x}", c.Fg, c.Bg, c.A)
			}
		}
		if l.hasImage() {
			for x, f := range l.Img {
				if f.Img != nil {
					fmt.Fprintf(&b, "[%d:%d,%d]", x, f.X, f.Y)
				}
			}
		}
		if l.Wrapped {
			b.WriteString("+")
		}
		out = append(out, b.String())
	}
	return out
}

// logical is the text of the logical lines, which no resize may change.
func logical(t *Terminal) []string {
	var out []string
	cur := ""
	rows := allRows(t)
	for i, l := range rows {
		cells := l.Cells
		if l.Wrapped && !l.hasImage() {
			cells = l.wrappedText(t.cols)
		}
		for _, c := range cells {
			if c.A&AttrWideCont != 0 {
				continue
			}
			if c.R == 0 {
				c.R = ' '
			}
			cur += string(c.R)
		}
		if l.Wrapped && !l.hasImage() && i+1 < len(rows) && !rows[i+1].hasImage() {
			continue
		}
		out = append(out, strings.TrimRight(cur, " "))
		cur = ""
	}
	return out
}

// tidy reports whether every wrapped row is full. One that is not was next to
// an image that has been erased since; the text then moves up into it. Nor is
// a last row of nothing but blanks, which is not kept.
func tidy(t *Terminal) bool {
	rows := allRows(t)
	for i, l := range rows {
		if !l.Wrapped && !l.hasImage() && !l.fits(t.cols) {
			return false // it had an image, and text hidden beyond the edge
		}
		if l.Wrapped && i+1 == len(rows) {
			return false // allRows left out the blank one
		}
		if l.Wrapped && !l.hasImage() && i+1 < len(rows) && !rows[i+1].hasImage() {
			n := len(l.wrappedText(t.cols))
			if n < t.cols && !(n == t.cols-1 && rows[i+1].Cells[0].A&AttrWide != 0) || !rows[i+1].Wrapped && rows[i+1].blank() {
				return false
			}
		}
	}
	return true
}

func check(t *testing.T, tm *Terminal) {
	t.Helper()
	cols, rows := tm.Size()
	x, y, _ := tm.Cursor()
	if x < 0 || x >= cols || y < 0 || y >= rows || tm.cx != x {
		t.Fatalf("cursor %d,%d (cx %d) in %dx%d", x, y, tm.cx, cols, rows)
	}
	if len(tm.scr) != rows || len(tm.other) != rows {
		t.Fatalf("%d and %d rows, want %d", len(tm.scr), len(tm.other), rows)
	}
	if tm.pushed != tm.sbDropped+uint64(len(tm.sb)) {
		t.Fatalf("pushed %d, dropped %d, held %d", tm.pushed, tm.sbDropped, len(tm.sb))
	}
	// lines pushed by an image that is not complete are not counted in sbDropped
	if a, b := tm.Pushed()-uint64(tm.ScrollbackLen()), tm.sbDropped; a < b || a > b && tm.Pushed() == tm.pushed {
		t.Fatalf("pushed %d, dropped %d, shown %d", tm.Pushed(), tm.sbDropped, tm.ScrollbackLen())
	}
	if n := tm.ScrollbackLen(); n > max(tm.opt.Scrollback, 0)+256 {
		t.Fatalf("scrollback %d", n)
	}
	for y := -tm.ScrollbackLen(); y < rows; y++ {
		l := tm.Line(y)
		if len(l.Cells) < cols || l.Img != nil && len(l.Img) != len(l.Cells) {
			t.Fatalf("line %d: %d cells, %d fragments for %d columns", y, len(l.Cells), len(l.Img), cols)
		}
	}
}

func same(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s:\n got %q\nwant %q", what, got, want)
	}
}

const testImage = "\x1bPq\"1;1;150;40#1;2;100;0;0#1!150~-!150~-!150~-!150~-!150~-!150~-!150!~\x1b\\"

func TestReflowRoundTrip(t *testing.T) {
	para := strings.Repeat("The quick brown fox jumps over it. ", 4) + "End"
	var many strings.Builder
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&many, "line %d %s\r\n", i, strings.Repeat("abcdefghi ", i%7))
	}
	cases := []struct{ name, in string }{
		{"empty", ""},
		{"plain", "one\r\n\r\ntwo two two two\r\n  three"},
		{"full rows", strings.Repeat("0123456789", 2) + "\r\n" + strings.Repeat("abcdefghij", 2) + "\r\nx"},
		{"paragraph", "$ cat\r\n" + para + "\r\n$ "},
		{"attributes", "\x1b[1;31mred bold \x1b[7;44mreverse on blue   \x1b[0m\x1b[4m    \x1b[0m tail \x1b[38;2;1;2;3mrgb"},
		{"erased to a background", "\x1b[44mblue\x1b[K\x1b[0m\r\nplain"},
		{"wide", strings.Repeat("漢字かな", 6) + "\r\na" + strings.Repeat("漢字", 12) + "\r\nend"},
		{"scrollback", many.String() + "$ "},
		{"wide scrollback", strings.Repeat("x漢字か"+para+"\r\n", 9)},
		{"image", "before the image goes\r\n" + testImage + "\r\nafter the image, some more\r\n$ "},
	}
	for _, c := range cases {
		for _, w := range []int{2, 3, 7, 10, 19, 21, 33, 200} {
			for _, h := range []int{8, 3, 20} {
				t.Run(fmt.Sprintf("%s/%dx%d", c.name, w, h), func(t *testing.T) {
					tm, _ := newTest(20, 8)
					tm.Write([]byte(c.in))
					rows, text := history(tm), logical(tm)
					x, y, _ := tm.Cursor()
					screen := tm.Text()
					tm.Resize(w, h)
					check(t, tm)
					same(t, "text at the new width", logical(tm), text)
					tm.Resize(20, 8)
					check(t, tm)
					same(t, "rows at the old width", history(tm), rows)
					if s := tm.Text(); s != screen {
						t.Errorf("screen is\n%swant\n%s", s, screen)
					}
					if x2, y2, _ := tm.Cursor(); x2 != x || y2 != y {
						t.Errorf("cursor %d,%d, want %d,%d", x2, y2, x, y)
					}
				})
			}
		}
	}
}

func TestReflowRows(t *testing.T) {
	for _, c := range []struct {
		name, in string
		cols     int
		want     []string // + marks a wrapped row
	}{
		{"narrower", "abcdefgh\r\nxy", 3, []string{"abc+", "def+", "gh", "xy"}},
		{"wider", "0123456789ABCDEFGHIJKL\r\nxy", 15, []string{"0123456789ABCDE+", "FGHIJKL", "xy"}},
		{"wider, whole", "0123456789ABC\r\nxy", 15, []string{"0123456789ABC", "xy"}},
		{"exact fit", "abcdef\r\nxy", 6, []string{"abcdef", "xy"}},
		{"padding", "ab\x1b[1;10H\r\nxy", 3, []string{"ab", "xy"}},
		{"gap", "ab\x1b[1;9Hcd\r\nxy", 4, []string{"ab  +", "    +", "cd", "xy"}},
		{"full row, newline", "0123456789\r\nxy", 20, []string{"0123456789", "xy"}},
		// readline and full-screen programs rewrite rows that had wrapped
		{"erased continuation", "0123456789ABC\x1b[2;1H\x1b[Kxy", 20, []string{"0123456789", "xy"}},
		{"cleared", "0123456789ABC\x1b[2J\x1b[Hab\r\nxy", 20, []string{"ab", "xy"}},
		{"rewritten row", "0123456789ABC\x1b[1;1Habcdefghij\x1b[2;1Hxy", 20, []string{"abcdefghij", "xyC"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tm, _ := newTest(10, 12)
			tm.Write([]byte(c.in))
			tm.Resize(c.cols, 12)
			check(t, tm)
			same(t, "rows", history(tm), c.want)
		})
	}
}

func TestReflowWide(t *testing.T) {
	tm, _ := newTest(10, 6)
	tm.Write([]byte("漢字漢字漢字"))
	tm.Resize(5, 6)
	for y, want := range []string{"漢字", "漢字", "漢字"} {
		if s := row(tm, y); s != want {
			t.Errorf("row %d %q", y, s)
		}
	}
	if l := tm.Line(0); l.Cells[4].R != 0 || l.Cells[4].A != 0 || l.Cells[2].A&AttrWide == 0 || l.Cells[3].A&AttrWideCont == 0 {
		t.Errorf("cells %+v", l.Cells)
	}
	// the place left by one that did not fit when it was printed
	tm, _ = newTest(5, 6)
	tm.Write([]byte("漢字漢字"))
	tm.Resize(10, 6)
	if s := row(tm, 0); s != "漢字漢字" {
		t.Errorf("joined %q", s)
	}
}

func TestWideNotHalved(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"漢字\x1b[1;2H\x1b[@", "   字"},
		{"漢字\x1b[1;2H\x1b[P", " 字"},
		{"漢字\x1b[1;1H\x1b[P", " 字"},
		{"漢字\x1b[1;2H\x1b[X", "  字"},
		{"漢字\x1b[1;4H\x1b[K", "漢"},
		{"漢字\x1b[1;1H\x1b[1K", "  字"},
		{"漢字かx\x1b[1;1H\x1b[@", " 漢字か"},
		{"漢字かx\x1b[1;1H\x1b[2@", "  漢字"},
	} {
		tm, _ := newTest(7, 3)
		tm.Write([]byte(c.in))
		l := tm.Line(0)
		for x := range l.Cells {
			if wide := l.Cells[x].A&AttrWide != 0; wide != (x+1 < len(l.Cells) && l.Cells[x+1].A&AttrWideCont != 0) {
				t.Errorf("%q: half a character at %d", c.in, x)
			}
		}
		if s := row(tm, 0); s != c.want {
			t.Errorf("%q: %q, want %q", c.in, s, c.want)
		}
	}
}

func TestReflowCursor(t *testing.T) {
	under := func(tm *Terminal) rune {
		x, y, _ := tm.Cursor()
		return tm.Line(y).Cells[x].R
	}
	for _, c := range []struct {
		name, in string
		want     rune
	}{
		{"in a paragraph", "abcdefghijklmnopqrstuvwxyz0123456789\x1b[2;4H", 'n'},
		{"on the last character", "abcdefghijklmnopqrstuvwxyz0123456789\x1b[D", '9'},
		{"start of a line", "abcdefghijklmnop\r\nQR\x1b[2D", 'k'},
		{"below scrollback", strings.Repeat("some longer line\r\n", 30) + "QRS\x1b[2D", 'R'},
	} {
		tm, _ := newTest(10, 5)
		tm.Write([]byte(c.in))
		if c.name == "start of a line" {
			tm.Write([]byte("\x1b[2;1H"))
		}
		if under(tm) != c.want {
			t.Fatalf("%s: the test starts on %q", c.name, under(tm))
		}
		for _, w := range []int{9, 7, 13, 40, 11, 10} {
			tm.Resize(w, 5)
			check(t, tm)
			if r := under(tm); r != c.want {
				t.Errorf("%s: at width %d the cursor is on %q, want %q", c.name, w, r, c.want)
			}
		}
	}

	// after the text, output goes on where it would have
	for _, w := range []int{4, 5, 6, 8, 10, 12, 16, 17} {
		for _, in := range []string{"abcdefgh", "0123456789", "0123456789abcdef"} {
			tm, _ := newTest(10, 5)
			tm.Write([]byte(in))
			tm.Resize(w, 5)
			tm.Write([]byte("XY"))
			tm.Resize(50, 5)
			if s := row(tm, 0); s != in+"XY" {
				t.Errorf("width %d: %q, want %q", w, s, in+"XY")
			}
		}
	}

	// off the screen: the text is kept and the cursor is clamped
	tm, _ := newTest(10, 3)
	tm.Write([]byte("aaaaaaaaaa\r\nbbbbbbbbbb\r\ncccccccccc\x1b[H"))
	tm.Resize(5, 3)
	if x, y, _ := tm.Cursor(); x != 0 || y != 0 || tm.ScrollbackLen() != 3 {
		t.Errorf("cursor %d,%d, scrollback %d", x, y, tm.ScrollbackLen())
	}
}

func TestResize(t *testing.T) {
	tm, _ := newTest(10, 4)
	tm.Write([]byte("1\r\n2\r\n3\r\n4"))
	tm.Resize(6, 2)
	if row(tm, 0) != "3" || row(tm, 1) != "4" || row(tm, -1) != "2" {
		t.Errorf("got %q %q above %q", row(tm, 0), row(tm, 1), row(tm, -1))
	}
	tm.Resize(8, 5)
	tm.Write([]byte("\x1b[5;8HX"))
	if row(tm, 4) != "       X" {
		t.Errorf("got %q", row(tm, 4))
	}
}

func TestResizeHeight(t *testing.T) {
	tm, _ := newTest(10, 5)
	for i := 0; i < 10; i++ {
		fmt.Fprintf(writer{tm}, "%d\r\n", i)
	}
	tm.Write([]byte("$"))
	expect := func(when string, sb int, first, last string, cy int) {
		t.Helper()
		check(t, tm)
		_, y, _ := tm.Cursor()
		if tm.ScrollbackLen() != sb || tm.Pushed() != uint64(sb) || row(tm, 0) != first || row(tm, tm.rows-1) != last || y != cy {
			t.Fatalf("%s: scrollback %d pushed %d first %q last %q cursor row %d", when, tm.ScrollbackLen(), tm.Pushed(), row(tm, 0), row(tm, tm.rows-1), y)
		}
	}
	expect("start", 6, "6", "$", 4)
	tm.Resize(10, 3)
	expect("shorter", 8, "8", "$", 2)
	tm.Resize(10, 7)
	expect("taller", 4, "4", "$", 6)
	tm.Resize(10, 14)
	expect("taller than the text", 0, "0", "", 10)
	tm.Resize(10, 12)
	expect("blank rows go first", 0, "0", "", 10)
	tm.Resize(10, 5)
	expect("back", 6, "6", "$", 4)

	// a cleared screen stays clear when only the width changes
	tm.Write([]byte("\x1b[2J\x1b[Hnew"))
	tm.Resize(7, 5)
	expect("cleared, narrower", 6, "new", "", 0)
	tm.Resize(7, 3)
	expect("cleared, shorter", 6, "new", "", 0)
	tm.Resize(7, 4)
	expect("cleared, taller", 5, "5", "", 1)
}

type writer struct{ t *Terminal }

func (w writer) Write(b []byte) (int, error) { w.t.Write(b); return len(b), nil }

func TestReflowPushed(t *testing.T) {
	tm, _ := newTest(10, 2)
	tm.Write([]byte("0123456789\r\n0123456789\r\na\r\nb"))
	if tm.Pushed() != 2 {
		t.Fatal(tm.Pushed())
	}
	tm.Resize(5, 2)
	if tm.Pushed() != 4 || tm.ScrollbackLen() != 4 {
		t.Errorf("narrow: %d, %d", tm.Pushed(), tm.ScrollbackLen())
	}
	tm.Resize(10, 2)
	if tm.Pushed() != 2 || tm.ScrollbackLen() != 2 {
		t.Errorf("wide: %d, %d", tm.Pushed(), tm.ScrollbackLen())
	}
}

func TestReflowScrollbackLimit(t *testing.T) {
	for _, limit := range []int{0, 1, 50} {
		o := DefaultOptions()
		o.Scrollback = limit
		tm := New(20, 5, o)
		for i := 0; i < 100; i++ {
			fmt.Fprintf(writer{tm}, "%d %s\r\n", i, strings.Repeat("x", 15))
		}
		tm.Write([]byte("last"))
		tm.Resize(6, 5)
		check(t, tm)
		if n := tm.ScrollbackLen(); n != limit {
			t.Errorf("limit %d: scrollback %d", limit, n)
		}
		if row(tm, 4) != "last" || row(tm, 3) != "xxxxxx" {
			t.Errorf("limit %d: %q %q", limit, row(tm, 3), row(tm, 4))
		}
	}
}

func TestReflowImage(t *testing.T) {
	tm, _ := newTest(20, 10)
	tm.SetCellSize(10, 20)
	tm.Write([]byte("a line above the img\r\nab" + testImage + "\x1b[2;18Hxyz\x1b[5;1Hbelow the image too"))
	img := func(when string) {
		t.Helper()
		n := 0
		for _, l := range allRows(tm) {
			if !l.hasImage() {
				continue
			}
			for c := 0; c < 15; c++ {
				if f := l.Img[2+c]; f.Img == nil || f.X != c*10 || f.Y != n*20 {
					t.Fatalf("%s: image row %d column %d is %+v", when, n, c, f)
				}
			}
			n++
		}
		if n < 2 {
			t.Fatalf("%s: %d image rows", when, n)
		}
	}
	img("placed")
	before := history(tm)
	tm.Resize(8, 10)
	check(t, tm)
	img("narrow")
	if l := tm.Line(3); !l.hasImage() || len(l.Cells) != 20 || string(LineText(l, 0, 8)) != "ab" {
		t.Errorf("first image row: %d cells, %q", len(l.Cells), string(LineText(l, 0, 99)))
	}
	tm.Resize(20, 10)
	img("wide again")
	same(t, "rows", history(tm), before)

	// erasing to the edge erases what is hidden there
	tm.Resize(8, 10)
	for y := 1; y <= 10; y++ {
		fmt.Fprintf(writer{tm}, "\x1b[%d;3H\x1b[K", y)
	}
	tm.Resize(20, 10)
	for i, l := range allRows(tm) {
		if n := len(l.text()); n > 2 || l.hasImage() {
			t.Errorf("row %d still has %d cells", i, n)
		}
	}
}

func TestResizeAlt(t *testing.T) {
	tm, _ := newTest(20, 6)
	tm.Write([]byte("a long line that wraps around\r\nprompt"))
	before := history(tm)
	tm.Write([]byte("\x1b[?1049h\x1b[2J\x1b[HALT SCREEN IS HERE!\x1b[6;1Hstatus"))
	for _, s := range [][2]int{{5, 2}, {2, 1}, {40, 20}, {9, 3}, {20, 6}} {
		tm.Resize(s[0], s[1])
		check(t, tm)
		tm.Write([]byte("\x1b[H\x1b[Kab漢\x1b[999;999Hz漢\n"))
		check(t, tm)
	}
	tm.Write([]byte("\x1b[?1049l"))
	same(t, "primary screen", history(tm), before)
	if x, y, _ := tm.Cursor(); x != 6 || y != 2 {
		t.Errorf("cursor %d,%d", x, y)
	}
	// the hidden part of a row comes back here too
	tm.Write([]byte("\x1b[?1049h0123456789"))
	tm.Resize(4, 6)
	tm.Resize(20, 6)
	if !strings.Contains(tm.Text(), "0123456789") {
		t.Errorf("alternate screen %q", tm.Text())
	}
}

func TestResizeTabsAndRegion(t *testing.T) {
	tm, _ := newTest(20, 6)
	tm.Write([]byte("\x1b[1;4H\x1bH\x1b[2;4r"))
	tm.Resize(30, 6)
	if !tm.tabs[3] || !tm.tabs[24] || tm.top != 0 || tm.bot != 5 {
		t.Errorf("tabs %v region %d-%d", tm.tabs, tm.top, tm.bot)
	}
}

// randomOutput is what a device might send, sensible or not.
func randomOutput(r *rand.Rand, t *Terminal) string {
	var b strings.Builder
	for n := r.Intn(60); n >= 0; n-- {
		switch k := r.Intn(30); {
		case k < 10:
			for i := r.Intn(30); i >= 0; i-- {
				b.WriteByte("abcdefghij  XYZ"[r.Intn(15)])
			}
		case k < 13:
			for i := r.Intn(12); i >= 0; i-- {
				b.WriteRune([]rune("漢字かなx")[r.Intn(5)])
			}
		case k < 18:
			b.WriteString("\r\n")
		case k == 18:
			fmt.Fprintf(&b, "\x1b[%d;%dH", 1+r.Intn(t.rows), 1+r.Intn(t.cols))
		case k == 19:
			fmt.Fprintf(&b, "\x1b[%d%c", r.Intn(3), "JKXPLMST@ABCDb"[r.Intn(14)])
		case k == 20:
			fmt.Fprintf(&b, "\x1b[%d;%dm", 30+r.Intn(20), r.Intn(9))
		case k == 21:
			b.WriteString("\x1b[m")
		case k == 22:
			b.WriteString(testImage)
		case k == 23:
			fmt.Fprintf(&b, "\x1b[%d;%dr", 1+r.Intn(4), 1+r.Intn(t.rows))
		case k == 24:
			b.WriteString([]string{"\x1b7", "\x1b8", "\x1bM", "\x1bD", "\x1b[4h", "\x1b[4l", "\x1b[?7l", "\x1b[?7h"}[r.Intn(8)])
		case k == 25:
			b.WriteString([]string{"\x1b[?1049h", "\x1b[?1049l", "\x1b[?1049l", "\x1b[?47l"}[r.Intn(4)])
		case k == 26:
			b.WriteString("\b\b\t")
		default:
			b.WriteString("\r\n")
		}
	}
	return b.String()
}

func TestResizeRandom(t *testing.T) {
	seeds := 3000
	if testing.Short() {
		seeds = 300
	}
	for seed := 0; seed < seeds; seed++ {
		r := rand.New(rand.NewSource(int64(seed)))
		o := DefaultOptions()
		o.Scrollback = 1 << 20
		tm := New(2+r.Intn(40), 1+r.Intn(12), o)
		for round := 0; round < 4; round++ {
			out := randomOutput(r, tm)
			tm.Write([]byte(out))
			check(t, tm)
			alt := tm.AltScreen()
			if alt { // look at the primary screen, which is what must be kept
				tm.scr, tm.other, tm.onAlt = tm.other, tm.scr, false
			}
			rows, text, tidy := history(tm), logical(tm), tidy(tm)
			cols0, rows0 := tm.Size()
			flip := func() {
				if alt {
					tm.scr, tm.other, tm.onAlt = tm.other, tm.scr, !tm.onAlt
				}
			}
			for i := r.Intn(4); i >= 0; i-- {
				x, y, _ := tm.Cursor()
				under := tm.Line(y).Cells[x]
				hard := tm.Line(y).hasImage() || tm.wrapNext // then it is after the character
				flip()
				tm.Resize(1+r.Intn(60), 1+r.Intn(14))
				check(t, tm)
				flip()
				if got := logical(tm); !reflect.DeepEqual(got, text) {
					t.Fatalf("seed %d round %d: text changed at %dx%d from %dx%d after %q:\n got %q\nwant %q", seed, round, tm.cols, tm.rows, cols0, rows0, out, got, text)
				}
				x, y, _ = tm.Cursor()
				if now := tm.Line(y).Cells[x]; !alt && !hard && y > 0 && !under.isBlank() && now != under {
					t.Fatalf("seed %d round %d: cursor was on %+v, now %+v", seed, round, under, now)
				}
			}
			flip()
			tm.Resize(cols0, rows0)
			check(t, tm)
			flip()
			if got := history(tm); tidy && !reflect.DeepEqual(got, rows) {
				t.Fatalf("seed %d round %d: rows changed after %q:\n got %q\nwant %q", seed, round, out, got, rows)
			}
			flip()
			if r.Intn(2) == 0 {
				tm.Resize(2+r.Intn(60), 1+r.Intn(14))
			}
		}
	}
}

func BenchmarkResize(b *testing.B) {
	for _, kind := range []struct {
		name string
		line string
	}{
		{"log", "Jan  1 00:00:00 host daemon[123]: a line of ordinary length\r\n"},
		{"mixed", "short\r\n" + strings.Repeat("0123456789", 7) + "\r\n" + strings.Repeat("0123456789", 20) + "\r\n"},
		{"full", strings.Repeat("0123456789", 8) + "\r\n"},
	} {
		for _, n := range []int{10000, 100000} {
			b.Run(fmt.Sprintf("%s/%d", kind.name, n), func(b *testing.B) {
				o := DefaultOptions()
				o.Scrollback = n
				tm := New(80, 24, o)
				for tm.Pushed() < uint64(n) {
					tm.Write([]byte(kind.line))
				}
				tm.trimScrollback()
				// room for the rows that wrapping adds, so that each pass is alike
				tm.opt.Scrollback = 4 * n
				b.ReportAllocs()
				b.ResetTimer()
				for i := 0; i < b.N; i++ {
					// one resize is one iteration: narrower, then wider
					if i%2 == 0 {
						tm.Resize(60, 24)
					} else {
						tm.Resize(80, 24)
					}
				}
			})
		}
	}
}
