package term

import (
	"fmt"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

// The expectations here are taken from the behaviour of xterm (its source and
// ctlseqs) and the manuals of the DEC terminals, not from this implementation.

func newTest(cols, rows int) (*Terminal, *strings.Builder) {
	t := New(cols, rows, DefaultOptions())
	var out strings.Builder
	t.Out = func(b []byte) { out.Write(b) }
	return t, &out
}

func row(t *Terminal, y int) string { return string(LineText(t.Line(y), 0, 1000)) }

// screen is the text of the screen with rows separated by '|', without the
// blank rows at the end.
func screen(t *Terminal) string {
	return strings.ReplaceAll(strings.TrimRight(t.Text(), "\n"), "\n", "|")
}

func emu(e Emulation, cs Charset) *Options {
	o := DefaultOptions()
	o.Emulation, o.Charset = e, cs
	return &o
}

type conformCase struct {
	name string
	in   string
	want string // the screen
	x, y int    // the cursor
	out  string // what is sent back
	sb   int    // lines in the scrollback
	opt  *Options
}

func runConform(t *testing.T, cases []conformCase) {
	t.Helper()
	for _, c := range cases {
		// all at once, and a byte at a time
		for _, step := range []int{len(c.in), 1} {
			o := DefaultOptions()
			if c.opt != nil {
				o = *c.opt
			}
			tm := New(10, 5, o)
			var out strings.Builder
			tm.Out = func(b []byte) { out.Write(b) }
			for i := 0; i < len(c.in); i += max(step, 1) {
				tm.Write([]byte(c.in[i:min(i+step, len(c.in))]))
			}
			if s := screen(tm); s != c.want {
				t.Errorf("%s: %q\n got %q\nwant %q", c.name, c.in, s, c.want)
			}
			if x, y, _ := tm.Cursor(); x != c.x || y != c.y {
				t.Errorf("%s: %q: cursor %d,%d, want %d,%d", c.name, c.in, x, y, c.x, c.y)
			}
			if out.String() != c.out {
				t.Errorf("%s: %q: sent %q, want %q", c.name, c.in, out.String(), c.out)
			}
			if n := tm.ScrollbackLen(); n != c.sb {
				t.Errorf("%s: %q: scrollback %d, want %d", c.name, c.in, n, c.sb)
			}
			check(t, tm)
		}
	}
}

const (
	full = "0123456789"
	five = "a\r\nb\r\nc\r\nd\r\ne" // a full screen of rows
)

func TestConformWrap(t *testing.T) {
	// what X does after a full row and something else
	runConform(t, []conformCase{
		{name: "pending", in: full, want: full, x: 9},
		{name: "wraps", in: full + "X", want: full + "|X", x: 1, y: 1},
		{name: "CR", in: full + "\rX", want: "X123456789", x: 1},
		{name: "CR LF", in: full + "\r\nX", want: full + "|X", x: 1, y: 1},
		{name: "LF", in: full + "\nX", want: full + "|         X", x: 9, y: 1},
		{name: "BS", in: full + "\bX", want: "01234567X9", x: 9},
		{name: "HT keeps it", in: full + "\tX", want: full + "|X", x: 1, y: 1},
		{name: "SGR keeps it", in: full + "\x1b[1;31mX", want: full + "|X", x: 1, y: 1},
		{name: "SO keeps it", in: full + "\x0e\x0fX", want: full + "|X", x: 1, y: 1},
		{name: "IRM keeps it", in: full + "\x1b[4hX", want: full + "|X", x: 1, y: 1},
		{name: "BEL keeps it", in: full + "\x07X", want: full + "|X", x: 1, y: 1},
		{name: "CPR keeps it", in: full + "\x1b[6nX", want: full + "|X", x: 1, y: 1, out: "\x1b[1;10R"},
		{name: "CUP", in: full + "\x1b[1;10HX", want: "012345678X", x: 9},
		{name: "CHA", in: full + "\x1b[10GX", want: "012345678X", x: 9},
		{name: "VPA", in: full + "\x1b[1dX", want: "012345678X", x: 9},
		{name: "CUU", in: full + "\x1b[AX", want: "012345678X", x: 9},
		{name: "CUD", in: full + "\x1b[BX", want: full + "|         X", x: 9, y: 1},
		{name: "CUF", in: full + "\x1b[CX", want: "012345678X", x: 9},
		{name: "CUB", in: full + "\x1b[DX", want: "01234567X9", x: 9},
		{name: "EL 0", in: full + "\x1b[KX", want: "012345678X", x: 9},
		{name: "EL 1", in: full + "\x1b[1KX", want: "         X", x: 9},
		{name: "EL 2", in: full + "\x1b[2KX", want: "         X", x: 9},
		{name: "ED 0", in: full + "\x1b[JX", want: "012345678X", x: 9},
		{name: "ED 2", in: full + "\x1b[2JX", want: "         X", x: 9},
		{name: "ECH", in: full + "\x1b[XX", want: "012345678X", x: 9},
		{name: "ICH", in: full + "\x1b[@X", want: "012345678X", x: 9},
		{name: "DCH", in: full + "\x1b[PX", want: "012345678X", x: 9},
		{name: "IL", in: full + "\x1b[LX", want: "X|" + full, x: 1},
		{name: "DL", in: full + "\x1b[2;1H" + full + "\x1b[MX", want: full + "|X", x: 1, y: 1},
		{name: "IND", in: full + "\x1bDX", want: full + "|         X", x: 9, y: 1},
		{name: "RI", in: full + "\x1bMX", want: "         X|" + full, x: 9},
		{name: "NEL", in: full + "\x1bEX", want: full + "|X", x: 1, y: 1},
		{name: "DECSTBM", in: full + "\x1b[rX", want: "X123456789", x: 1},
		{name: "DECSC keeps it", in: full + "\x1b7\x1b[3;3H\x1b8X", want: full + "|X", x: 1, y: 1},
		{name: "DECRST 7", in: full + "\x1b[?7l\x1b[?7hX", want: "012345678X", x: 9},
		{name: "off", in: "\x1b[?7l" + full + "XYZ", want: "012345678Z", x: 9},
		{name: "off, at the end", in: "\x1b[?7l\x1b[1;10HXYZ", want: "         Z", x: 9},
		{name: "off, wide", in: "\x1b[?7l12345678漢字", want: "12345678漢", x: 9},
		{name: "no reverse wrap", in: full + "ab\b\b\b\bX", want: full + "|Xb", x: 1, y: 1},
		{name: "wide at the edge", in: "123456789漢", want: "123456789|漢", x: 2, y: 1},
		{name: "wraps at the bottom", in: "\x1b[5;1H" + full + "X", want: "|||" + full + "|X", x: 1, y: 4, sb: 1},
		{name: "wraps in a region", in: "\x1b[1;2r\x1b[4;1Hs\x1b[2;1H" + full + "X", want: full + "|X||s", x: 1, y: 1, sb: 1},
		{name: "wraps below a region", in: "\x1b[1;2r\x1b[5;1H" + full + "X", want: "||||X123456789", x: 1, y: 4},
	})
}

func TestPrintAndWrap(t *testing.T) {
	tm, _ := newTest(5, 3)
	tm.Write([]byte("abcdefg"))
	if row(tm, 0) != "abcde" || row(tm, 1) != "fg" {
		t.Fatalf("got %q %q", row(tm, 0), row(tm, 1))
	}
	if !tm.Line(0).Wrapped {
		t.Error("first line should be marked wrapped")
	}
	x, y, _ := tm.Cursor()
	if x != 2 || y != 1 {
		t.Errorf("cursor %d,%d", x, y)
	}
}

func TestConformCursor(t *testing.T) {
	runConform(t, []conformCase{
		{name: "home", in: "\x1b[3;4H\x1b[H", x: 0},
		{name: "CUP", in: "\x1b[3;4H", x: 3, y: 2},
		{name: "HVP", in: "\x1b[3;4f", x: 3, y: 2},
		{name: "CUP 0;0", in: "\x1b[3;3H\x1b[0;0H"},
		{name: "CUP beyond", in: "\x1b[99;99H", x: 9, y: 4},
		{name: "CUP row only", in: "\x1b[3;3H\x1b[2H", y: 1},
		{name: "CUP column only", in: "\x1b[3;3H\x1b[;5H", x: 4},
		{name: "CUU 0 is 1", in: "\x1b[3;3H\x1b[0A", x: 2, y: 1},
		{name: "CUU clamps", in: "\x1b[3;3H\x1b[99A", x: 2},
		{name: "CUD clamps", in: "\x1b[99B", y: 4},
		{name: "CUF clamps", in: "\x1b[99C", x: 9},
		{name: "CUB clamps", in: "\x1b[1;5H\x1b[99D"},
		{name: "CNL", in: "\x1b[1;5H\x1b[2E", y: 2},
		{name: "CPL", in: "\x1b[4;5H\x1b[2F", y: 1},
		{name: "CHA", in: "\x1b[2;2H\x1b[7G", x: 6, y: 1},
		{name: "HPA", in: "\x1b[2;2H\x1b[7`", x: 6, y: 1},
		{name: "HPR", in: "\x1b[2;2H\x1b[3a", x: 4, y: 1},
		{name: "VPA", in: "\x1b[2;2H\x1b[4d", x: 1, y: 3},
		{name: "VPR", in: "\x1b[2;2H\x1b[2e", x: 1, y: 3},
		// the region holds the cursor if it starts inside or on the way in
		{name: "CUU stops at the top margin", in: "\x1b[2;4r\x1b[3;1H\x1b[9A", y: 1},
		{name: "CUU above the region", in: "\x1b[3;4r\x1b[2;1H\x1b[9A", y: 0},
		{name: "CUU from below", in: "\x1b[2;3r\x1b[5;1H\x1b[9A", y: 1},
		{name: "CUD stops at the bottom margin", in: "\x1b[2;4r\x1b[3;1H\x1b[9B", y: 3},
		{name: "CUD below the region", in: "\x1b[1;2r\x1b[4;1H\x1b[9B", y: 4},
		{name: "CUD from above", in: "\x1b[2;3r\x1b[1;1H\x1b[9B", y: 2},
		{name: "VPR passes the margin", in: "\x1b[2;3r\x1b[2;1H\x1b[3e", y: 4},
		{name: "CUP leaves the region", in: "\x1b[2;3r\x1b[5;5H", x: 4, y: 4},
		// origin mode
		{name: "DECOM homes", in: "\x1b[2;4r\x1b[4;4H\x1b[?6h", y: 1},
		{name: "DECOM CUP", in: "\x1b[2;4r\x1b[?6h\x1b[2;3H\x1b[6n", x: 2, y: 2, out: "\x1b[2;3R"},
		{name: "DECOM CUP clamps", in: "\x1b[2;4r\x1b[?6h\x1b[9;3H", x: 2, y: 3},
		{name: "DECOM VPA", in: "\x1b[2;4r\x1b[?6h\x1b[2d", y: 2},
		{name: "DECOM DECXCPR", in: "\x1b[2;4r\x1b[?6h\x1b[3;3H\x1b[?6n", x: 2, y: 3, out: "\x1b[?3;3R"},
		{name: "DECOM off homes", in: "\x1b[2;4r\x1b[?6h\x1b[?6l", y: 0},
		{name: "DECOM and DECSTBM", in: "\x1b[?6h\x1b[3;4r", y: 2},
		// margins
		{name: "one row is no region", in: "\x1b[2;2H\x1b[3;3r", x: 1, y: 1},
		{name: "upside down", in: "\x1b[2;2H\x1b[4;2r", x: 1, y: 1},
		{name: "bottom beyond", in: "\x1b[2;99r\x1b[5;1H\n\x1b[1;1Hs", want: "s", x: 1},
		// saving
		{name: "DECRC without DECSC", in: "\x1b[3;3H\x1b8"},
		{name: "SCO save", in: "\x1b[3;3H\x1b[s\x1b[H\x1b[u", x: 2, y: 2},
		{name: "DECRC origin", in: "\x1b[2;4r\x1b[?6h\x1b[2;2H\x1b7\x1b[?6l\x1b8\x1b[1;1H", y: 1},
		{name: "DECRC brings the set", in: "\x1b(0\x1b7\x1b(B\x1b8q", want: "─", x: 1},
		{name: "DECSTR forgets DECSC", in: "\x1b[3;3H\x1b7\x1b[!p\x1b8"},
		{name: "DECSTR keeps the cursor", in: "ab\x1b[3;3H\x1b[!p", want: "ab", x: 2, y: 2},
	})
}

func TestConformScroll(t *testing.T) {
	runConform(t, []conformCase{
		{name: "LF", in: five + "\n", want: "b|c|d|e", x: 1, y: 4, sb: 1},
		{name: "VT and FF", in: "a\x0bb\x0cc", want: "a| b|  c", x: 3, y: 2},
		{name: "LNM", in: "\x1b[20ha\nb", want: "a|b", x: 1, y: 1},
		{name: "LF in a region", in: five + "\x1b[2;4r\x1b[4;1H\n", want: "a|c|d||e", y: 3},
		{name: "LF above a region", in: five + "\x1b[2;4r\x1b[1;1H\n", want: "a|b|c|d|e", y: 1},
		{name: "LF at the last row below a region", in: five + "\x1b[2;4r\x1b[5;1H\n", want: "a|b|c|d|e", y: 4},
		{name: "a region from the top saves lines", in: five + "\x1b[1;3r\x1b[3;1H\n", want: "b|c||d|e", y: 2, sb: 1},
		{name: "RI", in: five + "\x1b[1;1H\x1bM", want: "|a|b|c|d"},
		{name: "RI in a region", in: five + "\x1b[2;4r\x1b[2;1H\x1bM", want: "a||b|c|e", y: 1},
		{name: "RI above a region", in: five + "\x1b[2;4r\x1b[1;1H\x1bM", want: "a|b|c|d|e"},
		{name: "SU", in: five + "\x1b[2;2H\x1b[2S", want: "c|d|e", x: 1, y: 1, sb: 2},
		{name: "SU in a region", in: five + "\x1b[2;4r\x1b[S", want: "a|c|d||e"},
		{name: "SU too far", in: five + "\x1b[2;4r\x1b[99S", want: "a||||e"},
		{name: "SD", in: five + "\x1b[2T", want: "||a|b|c", x: 1, y: 4},
		{name: "SD, ECMA-48 as printed", in: five + "\x1b[2^", want: "||a|b|c", x: 1, y: 4},
		{name: "mouse tracking is no SD", in: five + "\x1b[1;1;1;1;1T", want: "a|b|c|d|e", x: 1, y: 4},
		{name: "IL", in: five + "\x1b[2;2H\x1b[2L", want: "a|||b|c", y: 1},
		{name: "IL in a region", in: five + "\x1b[2;4r\x1b[3;2H\x1b[L", want: "a|b||c|e", y: 2},
		{name: "IL outside", in: five + "\x1b[2;4r\x1b[5;2H\x1b[L", want: "a|b|c|d|e", x: 1, y: 4},
		{name: "DL", in: five + "\x1b[2;2H\x1b[2M", want: "a|d|e", y: 1},
		{name: "DL in a region", in: five + "\x1b[2;4r\x1b[3;2H\x1b[9M", want: "a|b|||e", y: 2},
		{name: "DL outside", in: five + "\x1b[2;4r\x1b[1;2H\x1b[M", want: "a|b|c|d|e", x: 1},
		{name: "DL of the top row", in: five + "\x1b[1;1H\x1b[M", want: "b|c|d|e", sb: 1}, // so does xterm
		{name: "the alternate screen saves nothing", in: "\x1b[?1049h" + five + "\n\n\x1b[1;1H\x1b[M", want: "d|e"},
		{name: "DECALN", in: "\x1b[2;4r\x1b[?6h\x1b[31m\x1b#8\x1b[1;1Hx",
			want: "xEEEEEEEEE|EEEEEEEEEE|EEEEEEEEEE|EEEEEEEEEE|EEEEEEEEEE", x: 1},
	})
}

func TestScrollback(t *testing.T) {
	tm, _ := newTest(10, 2)
	tm.Write([]byte("one\r\ntwo\r\nthree"))
	if tm.ScrollbackLen() != 1 || row(tm, -1) != "one" || row(tm, 0) != "two" || row(tm, 1) != "three" {
		t.Fatalf("sb=%d %q %q %q", tm.ScrollbackLen(), row(tm, -1), row(tm, 0), row(tm, 1))
	}
}

func TestConformEdit(t *testing.T) {
	const at = "\x1b[1;4H" // on the 3
	runConform(t, []conformCase{
		{name: "EL 0", in: full + at + "\x1b[K", want: "012", x: 3},
		{name: "EL 1", in: full + at + "\x1b[1K", want: "    456789", x: 3},
		{name: "EL 2", in: full + at + "\x1b[2K", x: 3},
		{name: "EL 3 is nothing", in: full + at + "\x1b[3K", want: full, x: 3},
		{name: "DECSEL", in: full + at + "\x1b[?K", want: "012", x: 3},
		{name: "ED 0", in: five + "\x1b[3;1H\x1b[J", want: "a|b", y: 2},
		{name: "ED 1", in: five + "\x1b[3;1H\x1b[1J", want: "|||d|e", y: 2},
		{name: "ED 2 leaves the cursor", in: five + "\x1b[3;3H\x1b[2J", x: 2, y: 2},
		{name: "ED ignores the region", in: five + "\x1b[2;3r\x1b[2J"},
		{name: "ED 3", in: five + "\n\n\x1b[3J", want: "c|d|e", x: 1, y: 4},
		{name: "DECSED", in: five + "\x1b[3;1H\x1b[?0J", want: "a|b", y: 2},
		{name: "ECH", in: full + at + "\x1b[2X", want: "012  56789", x: 3},
		{name: "ECH too many", in: full + at + "\x1b[99X", want: "012", x: 3},
		{name: "ICH", in: full + at + "\x1b[2@", want: "012  34567", x: 3},
		{name: "ICH too many", in: full + at + "\x1b[99@", want: "012", x: 3},
		{name: "DCH", in: full + at + "\x1b[2P", want: "01256789", x: 3},
		{name: "DCH too many", in: full + at + "\x1b[99P", want: "012", x: 3},
		{name: "IRM", in: full + at + "\x1b[4hab\x1b[4l", want: "012ab34567", x: 5},
		{name: "IRM wide", in: "漢字漢字漢" + at + "\x1b[4hx", want: "漢 x 漢字", x: 4},
		{name: "IRM at the end", in: full + "\x1b[1;10H\x1b[4hab", want: "012345678a|b", x: 1, y: 1},
		{name: "REP", in: "ab\x1b[3b", want: "abbbb", x: 5},
		{name: "REP of a graphic", in: "\x1b(0q\x1b(B\x1b[2b", want: "───", x: 3},
		{name: "REP of nothing", in: "\x1b[3b"},
		// tabs
		{name: "HT", in: "\tx", want: "        x", x: 9},
		{name: "HT at the end", in: "\t\t\tx", want: "         x", x: 9},
		{name: "HTS", in: "\x1b[1;4H\x1bH\r\tx", want: "   x", x: 4},
		{name: "TBC 0", in: "\x1b[1;9H\x1b[g\r\tx", want: "         x", x: 9},
		{name: "TBC 3", in: "\x1b[1;4H\x1bH\x1b[3g\r\tx", want: "         x", x: 9},
		{name: "CHT", in: "\x1b[1;4H\x1bH\r\x1b[2Ix", want: "        x", x: 9},
		{name: "CBT", in: "\x1b[1;4H\x1bH\x1b[1;10H\x1b[2Zx", want: "   x", x: 4},
		{name: "CBT to the start", in: "\x1b[1;4H\x1b[99Zx", want: "x", x: 1},
		{name: "huge counts", in: "\x1b[999999999I\x1b[999999999Z\x1b[999999999b"},
	})
}

func TestConformParser(t *testing.T) {
	long := "\x1b[" + strings.Repeat("1;", 200) + "1mx"
	runConform(t, []conformCase{
		{name: "CAN", in: "\x1b[3\x18Cx", want: "Cx", x: 2},
		{name: "SUB", in: "\x1b[3\x1aCx", want: "Cx", x: 2},
		{name: "CAN in an ignored sequence", in: "\x1b[1<2\x18Cx", want: "Cx", x: 2},
		{name: "ESC inside CSI", in: "\x1b[3\x1b[2Cx", want: "  x", x: 3},
		{name: "C0 inside CSI", in: "ab\x1b[\r2Cx", want: "abx", x: 3},
		{name: "C0 inside ESC", in: "ab\x1b\r[2Cx", want: "abx", x: 3},
		{name: "C0 inside an ignored sequence", in: "ab\x1b[1<\r2Cx", want: "xb", x: 1},
		{name: "DEL inside CSI", in: "\x1b[\x7f2\x7fCx", want: "  x", x: 3},
		{name: "DEL inside ESC", in: "\x1b\x7f[2Cx", want: "  x", x: 3},
		{name: "DEL inside a designation", in: "\x1b(\x7f0q", want: "─", x: 1},
		{name: "DEL", in: "a\x7fb", want: "ab", x: 2},
		{name: "NUL", in: "a\x00b", want: "ab", x: 2},
		{name: "private marker in the middle", in: "\x1b[2?Cx", want: "x", x: 1},
		{name: "two private markers", in: "\x1b[??25lx", want: "x", x: 1},
		{name: "unknown private", in: "\x1b[>4;2m\x1b[=5u\x1b[<ux", want: "x", x: 1},
		{name: "parameter after an intermediate", in: "\x1b[$2Cx", want: "x", x: 1},
		{name: "unknown intermediate", in: "\x1b[2*Cx", want: "x", x: 1},
		{name: "sub-parameters where there are none", in: "\x1b[2:3Cx", want: "x", x: 1},
		{name: "overflow", in: "\x1b[99999999999999999999Cx", want: "         x", x: 9},
		{name: "many parameters", in: long, want: "x", x: 1},
		{name: "UTF-8 breaks CSI", in: "\x1b[2éx", want: "éx", x: 2},
		{name: "UTF-8 breaks ESC", in: "\x1béx", want: "éx", x: 2},
		{name: "unknown ESC", in: "\x1bk\x1b~\x1b%Gx", want: "x", x: 1},
		// strings
		{name: "OSC BEL", in: "\x1b]0;t\x07x", want: "x", x: 1},
		{name: "OSC ST", in: "\x1b]0;t\x1b\\x", want: "x", x: 1},
		{name: "OSC CAN", in: "\x1b]0;t\x18x", want: "x", x: 1},
		{name: "OSC and another sequence", in: "\x1b]0;t\x1b[2Cx", want: "  x", x: 3},
		{name: "OSC LF", in: "\x1b]0;noise\r\nx", want: "|x", x: 1, y: 1},
		{name: "OSC of the Linux console", in: "\x1b]R\x1b]P0123456ab", want: "ab", x: 2},
		{name: "OSC P cut short", in: "\x1b]P12xy", want: "xy", x: 2},
		{name: "APC", in: "\x1b_abc\x1b\\x", want: "x", x: 1},
		{name: "PM", in: "\x1b^abc\x1b\\x", want: "x", x: 1},
		{name: "SOS", in: "\x1bXabc\x1b\\x", want: "x", x: 1},
		{name: "APC LF", in: "\x1b_abc\r\nx", want: "|x", x: 1, y: 1},
		{name: "DCS", in: "\x1bP1;2|abc\x1b\\x", want: "x", x: 1},
		{name: "DCS LF", in: "\x1bPabc\r\nx", want: "|x", x: 1, y: 1},
		{name: "DCS with odd header", in: "\x1bP\x7f1:2\x0a?zabc\x1b\\x", want: "x", x: 1},
		{name: "DCS CAN", in: "\x1bPq#1~\x18", want: "", x: 0},
		{name: "DECDHL is ignored", in: "\x1b#3a\x1b#5b", want: "ab", x: 2},
	})
}

func TestConformCharsets(t *testing.T) {
	latin, cp, ansi := emu(EmuVT220, CharsetLatin1), emu(EmuVT102, CharsetCP437), emu(EmuANSI, CharsetCP437)
	bad := string(utf8.RuneError)
	runConform(t, []conformCase{
		{name: "graphics", in: "\x1b(0`afgjklmno", want: "◆▒°±┘┐┌└┼⎺", x: 9},
		{name: "graphics 2", in: "\x1b(0pqrstuvwx", want: "⎻─⎼⎽├┤┴┬│", x: 9},
		{name: "graphics 3", in: "\x1b(0yz{|}~A_b", want: "≤≥π≠£·A ␉", x: 9},
		{name: "graphics and back", in: "\x1b(0lqk\x1b(B€", want: "┌─┐€", x: 4},
		{name: "SO SI", in: "\x1b)0q\x0eq\x0fq", want: "q─q", x: 3},
		{name: "LS2 LS3", in: "\x1b*0\x1b+A#\x1bnq\x1bo#\x0f#", want: "#─£#", x: 4},
		{name: "SS2 SS3", in: "\x1b*0\x1b+A\x1bNqq\x1bO##", want: "─q£#", x: 4},
		{name: "UK", in: "\x1b(A#$\x1b(B#", want: "£$#", x: 3},
		{name: "unknown set", in: "\x1b(%5q\x1b(<q", want: "qq", x: 2},
		{name: "UTF-8 with graphics on", in: "\x1b(0é", want: "é", x: 1},
		{name: "RIS", in: "\x1b(0\x1bcq", want: "q", x: 1},
		{name: "DECSTR", in: "\x1b(0\x1b[!pq", want: "q", x: 1},
		// UTF-8
		{name: "overlong", in: "\xc0\x80x", want: bad + bad + "x", x: 3},
		{name: "beyond Unicode", in: "\xf5x", want: bad + "x", x: 2},
		{name: "cut short", in: "\xe2\x82x", want: bad + "x", x: 2},
		{name: "cut short by a control", in: "\xe2\x82\r\nx", want: bad + "|x", x: 1, y: 1},
		{name: "cut short by ESC", in: "\xe2\x1b[2Cx", want: bad + "  x", x: 4},
		{name: "cut short by another", in: "\xe2\x82é", want: bad + "é", x: 2},
		{name: "stray continuation", in: "a\x82b", want: "a" + bad + "b", x: 3},
		{name: "C1 in UTF-8", in: "a\u009b2Cb", want: "a2Cb", x: 4},
		{name: "combining", in: "e\u0301x\u200b\ufe0fy", want: "exy", x: 3},
		{name: "emoji", in: "🚀✅x", want: "🚀✅x", x: 5},
		// one byte
		{name: "Latin-1", in: "\xe9\xa3\xff", want: "é£ÿ", x: 3, opt: latin},
		{name: "8-bit CSI", in: "\x9b2Cx", want: "  x", x: 3, opt: latin},
		{name: "8-bit CSI inside CSI", in: "\x1b[4\x9b2Cx", want: "  x", x: 3, opt: latin},
		{name: "8-bit NEL and IND", in: "a\x85b\x84c", want: "a|b| c", x: 2, y: 2, opt: latin},
		{name: "8-bit OSC ST", in: "\x9d0;t\x9cx", want: "x", x: 1, opt: latin},
		{name: "8-bit DCS ends in CSI", in: "\x90abc\x9b2Cx", want: "  x", x: 3, opt: latin},
		{name: "CP437", in: "\xb0\xc4\xe1\xfe\x9b", want: "░─ß■¢", x: 5, opt: cp},
		{name: "CP437 box", in: "\xc9\xcd\xbb", want: "╔═╗", x: 3, opt: cp},
		{name: "CP437 controls", in: "\x01\x02\x03\x10\x1c\x1fx", want: "x", x: 1, opt: cp},
		{name: "CP437 DEL", in: "a\x7fb", want: "ab", x: 2, opt: cp},
		{name: "ANSI.SYS DEL", in: "a\x7fb", want: "a⌂b", x: 3, opt: ansi},
	})
	if len(cp437) != 128 || len(decGraphics) != 32 {
		t.Errorf("tables of %d and %d", len(cp437), len(decGraphics))
	}
	for i, r := range cp437 {
		if b := CharsetCP437.Encode(string(r)); len(b) != 1 || b[0] != byte(0x80+i) || RuneWidth(r) != 1 {
			t.Errorf("CP437 %q: %x, width %d", r, b, RuneWidth(r))
		}
	}
	if s := CharsetLatin1.Encode("aé€ÿ"); string(s) != "a\xe9\xff" {
		t.Errorf("Latin-1 %x", s)
	}
	if s := CharsetCP437.Encode("aé€"); string(s) != "a\x82" {
		t.Errorf("CP437 %x", s)
	}
	o := DefaultOptions()
	o.Strip8 = true
	runConform(t, []conformCase{{name: "strip", in: "\xe1b\x8d\x8ac", want: "ab|c", x: 1, y: 1, opt: &o}})
	for i := 1; i < len(wideRunes); i++ {
		if wideRunes[i][0] <= wideRunes[i-1][1] {
			t.Errorf("wideRunes out of order at %x", wideRunes[i][0])
		}
	}
}

func TestCharsetDecode(t *testing.T) {
	for b := 0x80; b <= 0xff; b++ {
		r := CharsetCP437.Decode(byte(b))
		tm := New(10, 5, *emu(EmuXterm, CharsetCP437))
		tm.Write([]byte{byte(b)})
		if r != cp437[b-0x80] || r != tm.Line(0).Cells[0].R {
			t.Errorf("CP437 %x: %q, drawn as %q", b, r, tm.Line(0).Cells[0].R)
		}
		want := rune(b)
		if b < 0xa0 { // the 8-bit controls
			want = 0
		}
		if r := CharsetLatin1.Decode(byte(b)); r != want {
			t.Errorf("Latin-1 %x: %q", b, r)
		}
		if r := CharsetUTF8.Decode(byte(b)); r != 0 {
			t.Errorf("UTF-8 %x: %q", b, r)
		}
	}
	for _, c := range []Charset{CharsetUTF8, CharsetCP437, CharsetLatin1} {
		if r := c.Decode('A'); r != 0 {
			t.Errorf("%v: 7-bit byte is %q", c, r)
		}
	}
}

func TestConformEmulations(t *testing.T) {
	ansi, vt52 := emu(EmuANSI, CharsetCP437), emu(EmuVT52, CharsetUTF8)
	runConform(t, []conformCase{
		// ANSI.SYS
		{name: "ED 2 homes", in: "abc\r\n\x1b[2Jx", want: "x", x: 1, opt: ansi},
		{name: "save and restore", in: "\x1b[2;2H\x1b[s\x1b[H\x1b[ux", want: "| x", x: 2, y: 1, opt: ansi},
		{name: "key definition", in: "\x1b[0;59;\"DIR C:\";13px", want: "x", x: 1, opt: ansi},
		{name: "two strings", in: "\x1b['a';\"b]H\"px", want: "x", x: 1, opt: ansi},
		{name: "unfinished string", in: "\x1b[\"abc\r\nx", want: "|x", x: 1, y: 1, opt: ansi},
		{name: "screen mode", in: "\x1b[=3h\x1b[=7lx", want: "x", x: 1, opt: ansi},
		{name: "music", in: "\x1b[|MFT120L8CDE\x0ex\x1b[NO3C\x0ey", want: "xy", x: 2, opt: ansi},
		{name: "music without an end", in: "\x1b[|MFCDE\r\nx", want: "|x", x: 1, y: 1, opt: ansi},
		// VT52
		{name: "VT52 cursor", in: "\x1bY\"$x\x1bA\x1bB\x1bC\x1bDy", want: "||    xy", x: 6, y: 2, opt: vt52},
		{name: "VT52 C at the end", in: "\x1bY )\x1bCx", want: "         x", x: 9, opt: vt52},
		{name: "VT52 cancels a wrap", in: full + "\x1bCx", want: "012345678x", x: 9, opt: vt52},
		{name: "VT52 out of range", in: "\x1bY\x7f\x7fx", want: "||||         x", x: 9, y: 4, opt: vt52},
		{name: "VT52 Y cut short", in: "\x1bY\"\x1bHx", want: "x", x: 1, opt: vt52},
		{name: "VT52 Y cancelled", in: "\x1bY\x18x", want: "x", x: 1, opt: vt52},
		{name: "VT52 erase", in: "abc\x1bH\x1bC\x1bKx\x1bJ", want: "ax", x: 2, opt: vt52},
		{name: "VT52 graphics", in: "\x1bFq\x1bGq", want: "─q", x: 2, opt: vt52},
		{name: "VT52 reverse LF", in: "a\x1bH\x1bIb", want: "b|a", x: 1, opt: vt52},
		{name: "VT52 identify", in: "\x1bZ", out: "\x1b/Z", opt: vt52},
		{name: "VT52 has no CSI", in: "\x1b[5n", want: "5n", x: 2, opt: vt52},
		{name: "VT52 stays", in: "\x1b<\x1bZ", out: "\x1b/Z", opt: vt52},
		{name: "VT52 has no 8-bit controls", in: "a\x9f\x85b", want: "ab", x: 2, opt: emu(EmuVT52, CharsetLatin1)},
		{name: "VT52 mode and back", in: "\x1b(0\x1b[?2lq\x1bZ\x1b<q\x1b[5n", want: "q─", x: 2, out: "\x1b/Z\x1b[0n"},
		{name: "VT52 mode ends the list", in: "\x1b[?2;25l\x1b<\x1b[?25$p", out: "\x1b[?25;1$y"},
		{name: "VT52 mode has no origin", in: "\x1b[2;4r\x1b[?6h\x1b[?2l\x1bY  x\x1b<\x1b[1;1Hy", want: "x|y", x: 1, y: 1},
		{name: "ESC < in ANSI mode", in: "\x1b<x", want: "x", x: 1},
	})
}

func TestConformModes(t *testing.T) {
	runConform(t, []conformCase{
		{name: "1049", in: "ab\x1b[?1049hcd", want: "  cd", x: 4},
		{name: "1049 and back", in: "ab\x1b[?1049h\x1b[3;3Hcd\x1b[?1049lx", want: "abx", x: 3},
		{name: "1049 clears", in: "\x1b[?1049hcd\x1b[?1049l\x1b[?1049h", x: 0},
		{name: "1049 twice clears", in: "\x1b[?1049hcd\x1b[?1049h", x: 2},
		{name: "47 keeps the cursor and the text", in: "ab\x1b[?47hcd\x1b[?47l\x1b[?47h", want: "  cd", x: 4},
		{name: "1047 clears on the way out", in: "\x1b[?1047hcd\x1b[?1047l\x1b[?47h", x: 2},
		{name: "1048", in: "ab\x1b[?1048h\r\x1b[?1048lx", want: "abx", x: 3},
		{name: "a saved cursor for each screen", in: "ab\x1b7\x1b[?47h\x1b[3;3H\x1b7\x1b[?47l\x1b8x", want: "abx", x: 3},
		{name: "DECRQM", in: "\x1b[?7$p\x1b[?1$p\x1b[?1003h\x1b[?1003$p\x1b[?1000$p\x1b[4$p\x1b[?4711$p\x1b[99$p",
			out: "\x1b[?7;1$y\x1b[?1;2$y\x1b[?1003;1$y\x1b[?1000;2$y\x1b[4;2$y\x1b[?4711;0$y\x1b[99;0$y"},
		{name: "DECRQM of the alternate screen", in: "\x1b[?1049h\x1b[?1049$p", out: "\x1b[?1049;1$y"},
	})
}

// Every mode answers DECRQM with what it was last set to.
func TestDECRQM(t *testing.T) {
	for _, mode := range []string{
		"?1", "?3", "?5", "?6", "?7", "?9", "?12", "?25", "?47", "?66", "?80", "?1000", "?1002", "?1003",
		"?1004", "?1006", "?1047", "?1049", "?1070", "?2004", "4", "20",
	} {
		tm, out := newTest(10, 5)
		for _, c := range []struct{ final, value string }{{"h", "1"}, {"l", "2"}} {
			out.Reset()
			tm.Write([]byte("\x1b[" + mode + c.final + "\x1b[" + mode + "$p"))
			if want := "\x1b[" + mode + ";" + c.value + "$y"; out.String() != want {
				t.Errorf("%s%s: sent %q, want %q", mode, c.final, out.String(), want)
			}
		}
	}
	runConform(t, []conformCase{
		{name: "unknown", in: "\x1b[?4711h\x1b[?4711$p\x1b[99h\x1b[99$p", out: "\x1b[?4711;0$y\x1b[99;0$y"},
		{name: "private and ANSI numbers are apart", in: "\x1b[?4$p\x1b[1$p", out: "\x1b[?4;0$y\x1b[1;0$y"},
		// VT52 mode has no DECRQM, so the answer is never that it is on
		{name: "DECANM", in: "\x1b[?2$p\x1b[?2l\x1b<\x1b[?2$p", out: "\x1b[?2;1$y\x1b[?2;1$y"},
		// 1048 tells whether a cursor is saved, which restoring it does not change
		{name: "1048", in: "\x1b[?1048$p\x1b[?1048h\x1b[?1048$p\x1b[?1048l\x1b[?1048$p", out: "\x1b[?1048;2$y\x1b[?1048;1$y\x1b[?1048;1$y"},
	})
}

func TestConformColumnMode(t *testing.T) {
	tm, _ := newTest(20, 5)
	tm.Write([]byte(five + "\x1b[2;3r\x1b[?3h"))
	if c, _ := tm.Size(); c != 132 || screen(tm) != "" || tm.top != 0 || tm.bot != 4 {
		t.Errorf("DECCOLM: %d columns, %q, region %d-%d", c, screen(tm), tm.top, tm.bot)
	}
	tm.Write([]byte(five + "\x1b[2;3r\x1b[1;17H\x1bH\x1b[?3h")) // no change of size
	if x, y, _ := tm.Cursor(); x != 0 || y != 0 || screen(tm) != "" || tm.bot != 4 || !tm.tabs[16] || !tm.tabs[128] {
		t.Errorf("DECCOLM again: cursor %d,%d, %q, region %d-%d", x, y, screen(tm), tm.top, tm.bot)
	}
	o := DefaultOptions()
	o.AllowColumnSwitch = false
	tm = New(20, 5, o)
	tm.Write([]byte("abc\x1b[?3h"))
	if c, _ := tm.Size(); c != 20 || screen(tm) != "abc" { // as xterm without mode 40
		t.Errorf("DECCOLM not allowed: %d columns, %q", c, screen(tm))
	}
}

func TestColumnSwitch(t *testing.T) {
	tm, _ := newTest(132, 5)
	tm.Write([]byte(strings.Repeat("x", 600) + "\x1b[?3l"))
	if c, _ := tm.Size(); c != 80 || tm.ScrollbackLen() != 0 || strings.TrimSpace(tm.Text()) != "" {
		t.Errorf("%d columns, scrollback %d, screen %q", c, tm.ScrollbackLen(), tm.Text())
	}
}

func TestConformScreenMode(t *testing.T) {
	tm, _ := newTest(10, 5)
	tm.Write([]byte("\x1b[?5h\x1b[?25l\x1b[?1004h"))
	if _, _, on := tm.Cursor(); on || !tm.ReverseVideo() || string(tm.FocusEvent(true)) != "\x1b[I" || string(tm.FocusEvent(false)) != "\x1b[O" {
		t.Error("DECSCNM, DECTCEM or focus events")
	}
}

func TestConformRIS(t *testing.T) {
	tm, _ := newTest(10, 5)
	tm.Write([]byte("\x1b[?5h\x1b[?25l\x1b[?1004h\x1bc"))
	if _, _, on := tm.Cursor(); !on || tm.ReverseVideo() || tm.FocusEvent(true) != nil {
		t.Error("RIS")
	}
}

// Reset must work whatever the device was in the middle of.
func TestReset(t *testing.T) {
	for _, c := range []struct {
		e    Emulation
		part string // of a sequence
	}{
		{EmuXterm, ""}, {EmuXterm, "\x1b"}, {EmuXterm, "\x1b[1"}, {EmuXterm, "\x1b(0\x1b("}, {EmuXterm, "\x1b*0\x1bN"},
		{EmuXterm, "\x1b]0;abc"}, {EmuXterm, "\x1b_x\x1b"}, {EmuXterm, "\x1bP$q"}, {EmuXterm, "\x1bPq#1!20~"},
		{EmuXterm, "\xe2\x82"}, {EmuXterm, "\x1b[?2l\x1bY"}, {EmuANSI, "\x1b[0;59;\"dir"}, {EmuANSI, "\x1b[|MFCDE"},
	} {
		tm := New(10, 5, *emu(c.e, CharsetUTF8))
		tm.Write([]byte(five + "\r\nf\x1b[1;1H" + testImage + "\x1b[2;4r\x1b[?6h\x1b[?7l\x1b[4h\x1b[?1h\x1b[?1003h\x1b[?2004h\x1b[1;44m"))
		tm.Write([]byte("\x1b[?1049hfull\x1b[1;1H" + testImage + c.part))
		tm.Reset()
		check(t, tm)
		if tm.AltScreen() || screen(tm) != "" || tm.top != 0 || tm.bot != 4 {
			t.Errorf("%q: alternate %v, %q, region %d-%d", c.part, tm.AltScreen(), screen(tm), tm.top, tm.bot)
		}
		if tm.origin || !tm.autoWrap || tm.insert || tm.appCursor || tm.MouseMode() != 0 || tm.bracketedPaste {
			t.Errorf("%q: a mode is left", c.part)
		}
		for y := range tm.scr {
			if tm.scr[y].hasImage() || tm.other[y].hasImage() {
				t.Errorf("%q: an image is left in row %d", c.part, y)
			}
		}
		if tm.ScrollbackLen() != 1 || row(tm, -1) != "a" {
			t.Errorf("%q: scrollback %d, %q", c.part, tm.ScrollbackLen(), row(tm, -1))
		}
		tm.Write([]byte("\x1b[Cq"))
		if g := tm.Line(0).Cells[1]; screen(tm) != " q" || g != (Cell{R: 'q'}) {
			t.Errorf("%q: then %q, %+v", c.part, screen(tm), g)
		}
	}
}

func TestClearScreen(t *testing.T) {
	tm, out := newTest(10, 5)
	tm.Write([]byte("\x1b[44m" + strings.Repeat(full, 6) + "\x1b[3;1H" + testImage + "\x1b[5;1H" + full))
	if !tm.Line(-1).Wrapped || !tm.Line(2).hasImage() {
		t.Fatal("the test needs a wrapped row and an image")
	}
	tm.ClearScreen()
	check(t, tm)
	for y := 0; y < 5; y++ {
		l := tm.Line(y)
		if l.hasImage() || l.Wrapped || l.Cells[0] != (Cell{R: ' '}) {
			t.Errorf("row %d: image %v, wrapped %v, %+v", y, l.hasImage(), l.Wrapped, l.Cells[0])
		}
	}
	if tm.ScrollbackLen() != 1 || row(tm, -1) != full || tm.Line(-1).Wrapped {
		t.Errorf("scrollback %d, %q, wrapped %v", tm.ScrollbackLen(), row(tm, -1), tm.Line(-1).Wrapped)
	}
	tm.Write([]byte("x"))
	if x, y, _ := tm.Cursor(); x != 1 || y != 0 || screen(tm) != "x" {
		t.Errorf("cursor %d,%d, %q", x, y, screen(tm))
	}
	// in origin mode home is the top margin
	tm.Write([]byte("\x1b[2;4r\x1b[?6h\x1b[3;3H"))
	tm.ClearScreen()
	tm.Write([]byte("\x1b[6n"))
	if _, y, _ := tm.Cursor(); y != 1 || out.String() != "\x1b[1;1R" {
		t.Errorf("origin mode: row %d, sent %q", y, out.String())
	}
}

func TestCursorStyleSet(t *testing.T) {
	tm, _ := newTest(10, 3)
	for _, c := range []struct {
		in    string
		style CursorStyle
		blink bool
		set   bool
	}{
		{"", CursorBlock, true, false},
		{"\x1b[1 q", CursorBlock, true, true},
		{"\x1b[0 q", CursorBlock, true, false},
		{"\x1b[6 q", CursorBar, false, true},
		{"\x1b[ q", CursorBlock, true, false},
		{"\x1b[3 q", CursorUnderline, true, true},
		{"\x1b[!p", CursorBlock, true, false},
		{"\x1b[2 q", CursorBlock, false, true},
		{"\x1bc", CursorBlock, true, false},
	} {
		tm.Write([]byte(c.in))
		if s, b := tm.CursorShape(); s != c.style || b != c.blink || tm.CursorStyleSet() != c.set {
			t.Errorf("after %q: %v %v set %v", c.in, s, b, tm.CursorStyleSet())
		}
	}
}

// Options that a profile changes take effect at once, but only those.
func TestSetOptions(t *testing.T) {
	o := DefaultOptions()
	tm := New(10, 5, o)
	tm.Write([]byte("\x1b[20h"))
	o.AutoWrap = false
	tm.SetOptions(o)
	tm.Write([]byte(full + "X\nY"))
	if s := screen(tm); s != "012345678X|Y" {
		t.Errorf("SetOptions: %q", s)
	}
}

func TestConformReports(t *testing.T) {
	const ask = "\x1b[c\x1bZ\x1b[>c\x1b[5n\x1b[1x"
	for _, c := range []struct {
		e    Emulation
		want string
	}{
		{EmuXterm, "\x1b[?64;1;2;4;6;9;15;22c\x1b[?64;1;2;4;6;9;15;22c\x1b[>41;380;0c\x1b[0n"},
		{EmuVT340, "\x1b[?63;1;2;4;6;8;9;15c\x1b[?63;1;2;4;6;8;9;15c\x1b[>19;10;0c\x1b[0n"},
		{EmuVT220, "\x1b[?62;1;2;6;8;9;15c\x1b[?62;1;2;6;8;9;15c\x1b[>1;10;0c\x1b[0n"},
		{EmuVT102, "\x1b[?6c\x1b[?6c\x1b[0n\x1b[3;1;1;120;120;1;0x"},
		{EmuVT100, "\x1b[?1;2c\x1b[?1;2c\x1b[0n\x1b[3;1;1;120;120;1;0x"},
	} {
		runConform(t, []conformCase{{name: c.e.String(), in: ask, out: c.want, opt: emu(c.e, CharsetUTF8)}})
	}
	ack := DefaultOptions()
	ack.Answerback = "me\r"
	noSixel := DefaultOptions()
	noSixel.Sixel = false
	runConform(t, []conformCase{
		{name: "ENQ without an answer", in: "\x05"},
		{name: "ENQ", in: "\x05", out: "me\r", opt: &ack},
		{name: "DA with a parameter", in: "\x1b[1c\x1b[>1c"},
		{name: "size", in: "\x1b[14t\x1b[16t\x1b[18t", out: "\x1b[4;100;100t\x1b[6;20;10t\x1b[8;5;10t"},
		{name: "other window operations", in: "\x1b[22;0t\x1b[8;24;80t\x1b[21t"},
		{name: "sixel registers and size", in: "\x1b[?1;1;0S\x1b[?2;1;0S\x1b[?2;4;0S", out: "\x1b[?1;0;256S\x1b[?2;0;100;100S\x1b[?2;0;4096;4096S"},
		{name: "sixel settings refused", in: "\x1b[?2;3;9;9S\x1b[?1;9;0S\x1b[?3;1;0S", out: "\x1b[?2;3S\x1b[?1;2S\x1b[?3;1S"},
		{name: "sixel off", in: "\x1b[?2;1;0S\x1b[c", out: "\x1b[?2;3S\x1b[?64;1;2;6;9;15;22c", opt: &noSixel},
		{name: "DECRQSS margins", in: "\x1b[2;4r\x1bP$qr\x1b\\", out: "\x1bP1$r2;4r\x1b\\"},
		{name: "DECRQSS SGR", in: "\x1b[1;4;31;48;5;200m\x1bP$qm\x1b\\\x1b[0;95;48;2;1;2;3m\x1bP$qm\x1b\\",
			out: "\x1bP1$r0;1;4;31;48;5;200m\x1b\\\x1bP1$r0;95;48;2;1;2;3m\x1b\\"},
		{name: "DECRQSS cursor", in: "\x1b[4 q\x1bP$q q\x1b\\", out: "\x1bP1$r4 q\x1b\\"},
		{name: "DECRQSS unknown", in: "\x1bP$qz\x1b\\", out: "\x1bP0$r\x1b\\"},
		{name: "nothing asked", in: "\x1bP+q544e\x1b\\\x1b[>q\x1b]11;?\x07"},
	})
}

func TestConformSGR(t *testing.T) {
	all := AttrBold | AttrFaint | AttrItalic | AttrUnderline | AttrBlink | AttrReverse | AttrInvisible | AttrStrike
	const on = "1;2;3;4;5;7;8;9"
	for _, c := range []struct {
		in     string
		a      Attr
		fg, bg Color
	}{
		{on, all, 0, 0},
		{on + ";0", 0, 0, 0},
		{on + ";", 0, 0, 0},
		{on + ";22", all &^ (AttrBold | AttrFaint), 0, 0},
		{on + ";23", all &^ AttrItalic, 0, 0},
		{on + ";24", all &^ AttrUnderline, 0, 0},
		{on + ";25", all &^ AttrBlink, 0, 0},
		{on + ";27", all &^ AttrReverse, 0, 0},
		{on + ";28", all &^ AttrInvisible, 0, 0},
		{on + ";29", all &^ AttrStrike, 0, 0},
		{"6;21", AttrBlink | AttrUnderline, 0, 0},
		{"31;42", 0, Indexed(1), Indexed(2)},
		{"91;102", 0, Indexed(9), Indexed(10)},
		{"31;42;39", 0, 0, Indexed(2)},
		{"31;42;49", 0, Indexed(1), 0},
		{"1;31;44", AttrBold, Indexed(1), Indexed(4)},
		{"1;31;44;0", 0, 0, 0},
		{"38;5;200;1", AttrBold, Indexed(200), 0},
		{"48;5;0;1", AttrBold, 0, Indexed(0)},
		{"38;2;1;2;3;1", AttrBold, RGB(1, 2, 3), 0},
		{"38:5:200;1", AttrBold, Indexed(200), 0},
		{"38:2:1:2:3;1", AttrBold, RGB(1, 2, 3), 0},
		{"38:2::1:2:3;1", AttrBold, RGB(1, 2, 3), 0},
		{"38:2:9:1:2:3:0:0;1", AttrBold, RGB(1, 2, 3), 0},
		{"38;2;300;0;0", 0, RGB(255, 0, 0), 0},
		// malformed
		{"38", 0, 0, 0},
		{"38;5", 0, 0, 0},
		{"38;2;1;2", 0, 0, 0},
		{"38;5;256;1", AttrBold, 0, 0},
		{"38:2:1:2;1", AttrBold, 0, 0},
		{"38:5;1", AttrBold, 0, 0},
		{"38;9;1", AttrBold, 0, 0},
		// unknown codes, and underlines with a style and a colour
		{"53;1;73;200", AttrBold, 0, 0},
		{"4:3", AttrUnderline, 0, 0},
		{"4;4:0", 0, 0, 0},
		{"58;5;1", 0, 0, 0},
		{"58;2;1;5;7;3", AttrItalic, 0, 0},
		{"58:2::1:5:7;3", AttrItalic, 0, 0},
		{"99:1:5;3", AttrItalic, 0, 0},
	} {
		tm, _ := newTest(10, 2)
		tm.Write([]byte("\x1b[" + c.in + "mx"))
		if g := tm.Line(0).Cells[0]; g.A != c.a || g.Fg != c.fg || g.Bg != c.bg {
			t.Errorf("SGR %s: %x %x %x, want %x %x %x", c.in, g.A, g.Fg, g.Bg, c.a, c.fg, c.bg)
		}
	}
}

// Erased cells take the background colour, but no attributes.
func TestConformBackground(t *testing.T) {
	blue := Cell{R: ' ', Bg: Indexed(4)}
	for _, c := range []struct {
		in   string
		x, y int
	}{
		{"\x1b[K", 9, 0}, {"\x1b[1K", 0, 0}, {"\x1b[J", 5, 4}, {"\x1b[2J", 0, 0}, {"\x1b[X", 1, 0},
		{"\x1b[@", 1, 0}, {"\x1b[P", 9, 0}, {"\x1b[L", 5, 0}, {"\x1b[M", 5, 4}, {"\x1b[S", 5, 4},
		{"\x1b[T", 5, 0}, {"\x1bM", 5, 0}, {"\x1b[5;1H\n", 5, 4},
	} {
		tm, _ := newTest(10, 5)
		tm.Write([]byte("abc\x1b[1;2H\x1b[1;4;7;31;44m" + c.in))
		if g := tm.Line(c.y).Cells[c.x]; g != blue {
			t.Errorf("%q: %+v", c.in, g)
		}
	}
}

func TestStringLimits(t *testing.T) {
	junk := strings.Repeat("no end in sight ", 1<<17) // 2 MiB
	for _, start := range []string{"\x1b]0;", "\x1b]", "\x1bX", "\x1b^", "\x1b_", "\x1bP$q", "\x1bPz"} {
		tm, out := newTest(80, 5)
		title := ""
		tm.OnTitle = func(s string) { title = s }
		tm.Write([]byte(start + junk + "\r\nlogin:"))
		if s := screen(tm); !strings.HasSuffix(s, "login:") || title != "" || out.Len() > 0 {
			t.Errorf("%q: %.50q", start, s)
		}
		if len(tm.str) != 0 || cap(tm.str) > 2*maxStr {
			t.Errorf("%q: holds %d bytes", start, cap(tm.str))
		}
	}
	tm, _ := newTest(10, 2)
	tm.Write([]byte("\x1b[" + strings.Repeat(" ", 1<<16) + "qx\x1b" + strings.Repeat("(", 1<<16) + "0y"))
	if cap(tm.inter) > 64 || screen(tm) != "xy" {
		t.Errorf("%d intermediates, %q", cap(tm.inter), screen(tm))
	}
}

func TestStrings(t *testing.T) {
	o := DefaultOptions()
	o.AllowClipboard = true
	o.Charset = CharsetLatin1
	tm := New(10, 2, o)
	var title, clip string
	tm.OnTitle = func(s string) { title = s }
	tm.OnClipboard = func(s string) { clip = s }
	tm.Write([]byte("\x1b]2;caf\xe9;1\x07"))
	if title != "café;1" {
		t.Errorf("title %q", title)
	}
	for _, in := range []string{"aGVsbG8=", "aGVsbG8", "aGVs\r\nbG8="} {
		clip = ""
		tm.Write([]byte("\x1b]52;c;" + in + "\x1b\\"))
		if clip != "hello" {
			t.Errorf("clipboard %q from %q", clip, in)
		}
	}
	tm.Write([]byte("\x1b]2;a\x7f\tb\x07"))
	if title != "ab" {
		t.Errorf("title %q", title)
	}
	// cut short by another sequence: it has no effect
	title = ""
	tm.Write([]byte("\x1b]2;half\x1b[mx"))
	if title != "" || screen(tm) != "x" {
		t.Errorf("title %q, screen %q", title, screen(tm))
	}
}

// The options decide what the device may do to the window title and the clipboard.
func TestPermissions(t *testing.T) {
	def := DefaultOptions()
	noTitle, clip := def, def
	noTitle.AllowTitle = false
	clip.AllowClipboard = true
	for _, c := range []struct {
		name, in string
		opt      Options
		want     string // the calls made
	}{
		{"OSC 0", "\x1b]0;hello\x07", def, "title hello;"},
		{"OSC 2", "\x1b]2;world\x1b\\", def, "title world;"},
		{"OSC 0 refused", "\x1b]0;hello\x07", noTitle, ""},
		{"OSC 2 refused", "\x1b]2;world\x1b\\", noTitle, ""},
		{"OSC 52", "\x1b]52;c;aGVsbG8=\x07", clip, "clipboard hello;"},
		{"OSC 52 refused", "\x1b]52;c;aGVsbG8=\x07", def, ""},
		// the clipboard is never sent to the device
		{"OSC 52 query", "\x1b]52;c;?\x07\x1b]52;c;?\x1b\\", clip, ""},
		{"OSC 52 query refused", "\x1b]52;c;?\x07\x1b]52;c;?\x1b\\", def, ""},
	} {
		tm := New(10, 2, c.opt)
		got := ""
		tm.Out = func(b []byte) { got += "sent " + string(b) + ";" }
		tm.OnTitle = func(s string) { got += "title " + s + ";" }
		tm.OnClipboard = func(s string) { got += "clipboard " + s + ";" }
		tm.Write([]byte(c.in + "x"))
		if got != c.want || screen(tm) != "x" {
			t.Errorf("%s: %q, want %q, screen %q", c.name, got, c.want, screen(tm))
		}
	}
}

func TestInterrupt(t *testing.T) {
	for _, in := range []string{"\x1b[1", "\x1b", "\x1b]0;abc", "\x1b_x", "\x1bP1$", "\xe2\x82", "\x1b(", "\x1bN"} {
		tm, _ := newTest(20, 3)
		tm.Write([]byte(in))
		tm.Interrupt()
		tm.Write([]byte("[lost]"))
		if s := screen(tm); s != "[lost]" {
			t.Errorf("after %q: %q", in, s)
		}
	}
	tm, _ := newTest(20, 3)
	tm.Write([]byte("\x1bPq#1!20~"))
	tm.Interrupt()
	tm.Write([]byte("\r\n[lost]"))
	if !tm.Line(0).hasImage() || row(tm, 1) != "[lost]" {
		t.Errorf("image %v, %q", tm.Line(0).hasImage(), screen(tm))
	}
}

func TestMidSequence(t *testing.T) {
	latin := func(o *Options) { o.Charset = CharsetLatin1 }
	for _, c := range []struct {
		in   string
		want bool
		opt  func(*Options)
	}{
		{"", false, nil},
		{"text\r\n", false, nil},
		{"\x1b", true, nil},
		{"\x1b(", true, nil},
		{"\x1b(0", false, nil},
		{"\x1b[", true, nil},
		{"\x1b[1;3", true, nil},
		{"\x1b[1;3\r", true, nil}, // a control does not end it
		{"\x1b[1;31m", false, nil},
		{"\x1b[1;3\x18", false, nil},
		{"\x1b[1<2", true, nil}, // not valid, but it has an end all the same
		{"\x1b[1<2h", false, nil},
		{"\x1b[0;59;\"di", true, func(o *Options) { o.Emulation = EmuANSI }},
		{"\x1b]0;title", true, nil},
		{"\x1b]0;title\x1b", true, nil},
		{"\x1b]0;title\x1b\\", false, nil},
		{"\x1b]0;title\x07", false, nil},
		{"\x1b]0;title\n", false, nil},
		{"\x1b_ignored", true, nil},
		{"\x1bP0;1", true, nil},
		{"\x1bP$qm", true, nil},
		{"\x1bPq", true, nil},
		{"\x1bPq#1!20~-\r\n", true, nil},
		{"\x1bPq#1!20~\x1b", true, nil},
		{"\x1bPq#1!20~\x1b\\", false, nil},
		{"\x1bPq#1!20~\x9c", false, latin},
		{"\x1bPq#1!20~", true, func(o *Options) { o.Sixel = false }},
		{"\xe2", true, nil},
		{"\xe2\x82", true, nil},
		{"\xe2\x82\xac", false, nil},
		{"\xe2x", false, nil},
		{"\xe2", false, latin},
		{"\x1bN", true, nil},
		{"\x1bNx", false, nil},
		{"\x1b[?2l\x1bY ", true, nil},
		{"\x1b[?2l\x1bY  ", false, nil},
		{"\x1b[1", false, func(o *Options) { o.ShowControls = true }},
	} {
		o := DefaultOptions()
		if c.opt != nil {
			c.opt(&o)
		}
		tm := New(20, 3, o)
		tm.Write([]byte(c.in))
		if got := tm.MidSequence(); got != c.want {
			t.Errorf("after %q: %v", c.in, got)
		}
		tm.Interrupt()
		if tm.MidSequence() {
			t.Errorf("after %q and Interrupt", c.in)
		}
		tm.Write([]byte(c.in))
		tm.Reset()
		if tm.MidSequence() {
			t.Errorf("after %q and Reset", c.in)
		}
	}
}

func TestShowControls(t *testing.T) {
	o := DefaultOptions()
	o.ShowControls = true
	bad := string(utf8.RuneError)
	runConform(t, []conformCase{
		{name: "sequence", in: "a\x1b[1m\r\nb", want: "a␛[1m␍␊|b", x: 1, y: 1, opt: &o},
		{name: "LF", in: "a\nb", want: "a␊|b", x: 1, y: 1, opt: &o},
		{name: "LF at the edge", in: "123456789\nb", want: "123456789␊|b", x: 1, y: 1, opt: &o},
		{name: "LF at the bottom", in: "\n\n\n\n\nb", want: "␊|␊|␊|␊|b", x: 1, y: 4, sb: 1, opt: &o},
		{name: "CR", in: "a\rb", want: "a␍b", x: 3, opt: &o},
		{name: "UTF-8", in: "é漢", want: "é漢", x: 3, opt: &o},
		{name: "UTF-8 cut short", in: "\xe2\x82x", want: bad + "x", x: 2, opt: &o},
		{name: "UTF-8 cut short by LF", in: "\xe2\nx", want: bad + "␊|x", x: 1, y: 1, opt: &o},
	})
}

func TestShowControlsActsOnNothing(t *testing.T) {
	o := DefaultOptions()
	o.ShowControls, o.Charset = true, CharsetLatin1
	tm := New(20, 3, o)
	sent := ""
	tm.Out = func(b []byte) { sent += string(b) }
	tm.Write([]byte("a\x05\x1b[c\x7f\x9a\x8d"))
	if want := "a␅␛[c␡" + strings.Repeat(string(utf8.RuneError), 2); screen(tm) != want || sent != "" {
		t.Errorf("%q, sent %q", screen(tm), sent)
	}
	// switched on in the middle of a sequence, and off again
	o.ShowControls = false
	tm = New(20, 3, o)
	tm.Write([]byte("\x1b[1"))
	o.ShowControls = true
	tm.SetOptions(o)
	tm.Write([]byte("m"))
	o.ShowControls = false
	tm.SetOptions(o)
	tm.Write([]byte("5C"))
	if s := screen(tm); s != "m5C" {
		t.Errorf("%q", s)
	}
}

func TestEncodeKeys(t *testing.T) {
	xt, v340, v220, v102, v100, v52, an := EmuXterm, EmuVT340, EmuVT220, EmuVT102, EmuVT100, EmuVT52, EmuANSI
	decs := []Emulation{v340, v220, v102, v100}
	legacy := append([]Emulation{an}, decs...)
	all := append([]Emulation{xt, v52}, legacy...)
	for _, c := range []struct {
		es   []Emulation
		in   string // sent by the device before
		k    Key
		m    Mods
		want string
	}{
		{[]Emulation{xt, v340, v220, v102, v100, an}, "", KeyUp, 0, "\x1b[A"},
		{[]Emulation{xt, v340, v220, v102, v100, an}, "\x1b[?1h", KeyUp, 0, "\x1bOA"},
		{[]Emulation{xt, v340, v220, v102, v100, an}, "\x1b[?1h", KeyDown, 0, "\x1bOB"},
		{[]Emulation{xt}, "\x1b[?1h", KeyRight, ModCtrl, "\x1b[1;5C"},
		{legacy, "", KeyLeft, ModCtrl, "\x1b[D"},
		{[]Emulation{xt}, "", KeyLeft, ModShift | ModAlt, "\x1b[1;4D"},
		{[]Emulation{xt}, "", KeyHome, 0, "\x1b[H"},
		{[]Emulation{xt}, "", KeyEnd, 0, "\x1b[F"},
		{[]Emulation{xt}, "\x1b[?1h", KeyHome, 0, "\x1bOH"},
		{[]Emulation{xt}, "", KeyEnd, ModCtrl, "\x1b[1;5F"},
		{decs, "", KeyHome, 0, "\x1b[1~"}, // Find
		{decs, "", KeyEnd, 0, "\x1b[4~"},  // Select
		{append([]Emulation{xt}, decs...), "", KeyInsert, 0, "\x1b[2~"},
		{append([]Emulation{xt}, decs...), "", KeyDelete, 0, "\x1b[3~"},
		{append([]Emulation{xt}, decs...), "", KeyPageUp, 0, "\x1b[5~"},
		{append([]Emulation{xt}, decs...), "", KeyPageDown, 0, "\x1b[6~"},
		{[]Emulation{xt}, "", KeyDelete, ModCtrl, "\x1b[3;5~"},
		{[]Emulation{an}, "", KeyHome, 0, "\x1b[H"},
		{[]Emulation{an}, "", KeyEnd, 0, "\x1b[K"},
		{[]Emulation{an}, "", KeyInsert, 0, "\x1b[@"},
		{[]Emulation{an, v52}, "", KeyDelete, 0, "\x7f"},
		{[]Emulation{an}, "", KeyPageUp, 0, "\x1b[V"},
		{[]Emulation{an}, "", KeyPageDown, 0, "\x1b[U"},
		{append([]Emulation{xt}, legacy...), "", KeyF1, 0, "\x1bOP"},
		{append([]Emulation{xt}, legacy...), "", KeyF4, 0, "\x1bOS"},
		{[]Emulation{xt}, "", KeyF1, ModShift, "\x1b[1;2P"},
		{append([]Emulation{xt}, legacy...), "", KeyF5, 0, "\x1b[15~"},
		{[]Emulation{xt}, "", KeyF5, ModShift, "\x1b[15;2~"},
		{append([]Emulation{xt}, legacy...), "", KeyF5 + 1, 0, "\x1b[17~"},
		{append([]Emulation{xt}, legacy...), "", KeyF10, 0, "\x1b[21~"},
		{append([]Emulation{xt}, legacy...), "", KeyF11, 0, "\x1b[23~"},
		{append([]Emulation{xt}, legacy...), "", KeyF12, 0, "\x1b[24~"},
		{[]Emulation{xt}, "", KeyF12, ModCtrl, "\x1b[24;5~"},
		{all, "", KeyTab, 0, "\t"},
		{[]Emulation{xt}, "", KeyTab, ModShift, "\x1b[Z"},
		{append([]Emulation{v52}, legacy...), "", KeyTab, ModShift, "\t"},
		{all, "", KeyEscape, 0, "\x1b"},
		{all, "", KeyEnter, 0, "\r"},
		{all, "", KeyKPEnter, 0, "\r"},
		{[]Emulation{xt, v100}, "\x1b[20h", KeyEnter, 0, "\r\n"},
		{legacy, "\x1b=", KeyKPEnter, 0, "\x1bOM"},
		{[]Emulation{xt}, "\x1b=", KeyKPEnter, 0, "\r"},
		{[]Emulation{xt}, "\x1b=", KeyKP5, 0, "5"},
		{[]Emulation{xt}, "\x1b=", KeyKPDecimal, 0, "."},
		{[]Emulation{xt}, "\x1b=", KeyKPPlus, 0, "+"},
		{[]Emulation{xt}, "\x1b[?66h", KeyKPDivide, 0, "/"},
		{all, "", KeyKP0, 0, "0"},
		{all, "", KeyKPDecimal, 0, "."},
		{legacy, "\x1b=", KeyKP5, 0, "\x1bOu"},
		{legacy, "\x1b=", KeyKPDecimal, 0, "\x1bOn"},
		{legacy, "\x1b=", KeyKPMinus, 0, "\x1bOm"},
		{legacy, "\x1b[?66h", KeyKP9, 0, "\x1bOy"},
		{all, "\x1b=\x1b>", KeyKP9, 0, "9"},
		{[]Emulation{v52}, "", KeyUp, ModCtrl, "\x1bA"},
		{[]Emulation{v52}, "", KeyDown, 0, "\x1bB"},
		{[]Emulation{v52}, "", KeyRight, 0, "\x1bC"},
		{[]Emulation{v52}, "", KeyLeft, 0, "\x1bD"},
		{[]Emulation{v52}, "", KeyHome, 0, "\x1bH"},
		{[]Emulation{v52}, "", KeyEnd, 0, ""},
		{[]Emulation{v52}, "", KeyF5, 0, ""},
		{[]Emulation{v52}, "", KeyKP9, 0, "9"},
		{[]Emulation{v52}, "", KeyKPDivide, 0, "/"},
		{[]Emulation{v52}, "", KeyKPPlus, 0, "+"},
		{[]Emulation{v52}, "", KeyF1, 0, "\x1bP"},
		{[]Emulation{v52}, "\x1b=", KeyKP5, 0, "\x1b?u"},
		{[]Emulation{v52}, "\x1b=", KeyKPEnter, 0, "\x1b?M"},
		{[]Emulation{xt, v100}, "\x1b[?2l", KeyUp, 0, "\x1bA"}, // VT52 mode
		{[]Emulation{xt, v100}, "\x1b[?2l", KeyTab, ModShift, "\t"},
		{[]Emulation{xt, v100}, "\x1b[?2l", KeyEscape, 0, "\x1b"},
		{[]Emulation{xt, v100}, "\x1b[?2l", KeyBackspace, 0, "\b"},
		{[]Emulation{xt, v100}, "\x1b[?2l\x1b<", KeyUp, 0, "\x1b[A"},
		{all, "", KeyBackspace, 0, "\b"},
		{append([]Emulation{xt}, legacy...), "", KeyBackspace, ModCtrl, "\x7f"},
		{append([]Emulation{xt}, legacy...), "", KeyBackspace, ModAlt, "\x1b\b"},
	} {
		for _, e := range c.es {
			tm := New(10, 5, *emu(e, CharsetUTF8))
			tm.Write([]byte(c.in))
			if s := string(tm.EncodeKey(c.k, c.m)); s != c.want {
				t.Errorf("%v after %q: key %d with %d sends %q, want %q", e, c.in, c.k, c.m, s, c.want)
			}
		}
	}
	for _, e := range all {
		o := *emu(e, CharsetUTF8)
		o.BackspaceDEL = true
		if s := string(New(10, 5, o).EncodeKey(KeyBackspace, 0)); s != "\x7f" {
			t.Errorf("%v: Backspace as DEL is %q", e, s)
		}
		tm := New(10, 5, o)
		tm.Write([]byte("\x1b[?2l"))
		if s := string(tm.EncodeKey(KeyBackspace, 0)); s != "\x7f" {
			t.Errorf("%v in VT52 mode: Backspace as DEL is %q", e, s)
		}
	}
}

func TestEncodeMouse(t *testing.T) {
	for _, c := range []struct {
		modes        string
		kind, button int
		x, y         int
		m            Mods
		want         string
	}{
		{"", MousePress, 0, 1, 2, 0, ""},
		{"9", MousePress, 0, 1, 2, ModCtrl, "\x1b[M \"#"},
		{"9", MouseRelease, 0, 1, 2, 0, ""},
		{"9", MousePress, 64, 1, 2, 0, ""},
		{"1000", MousePress, 2, 1, 2, 0, "\x1b[M\"\"#"},
		{"1000", MouseRelease, 2, 1, 2, 0, "\x1b[M#\"#"},
		{"1000", MouseMove, 0, 1, 2, 0, ""},
		{"1000", MousePress, 64, 0, 0, 0, "\x1b[M`!!"},
		{"1000", MousePress, 0, 222, 222, 0, "\x1b[M \xff\xff"},
		{"1000", MousePress, 0, 223, 0, 0, ""},
		{"1002", MouseMove, -1, 1, 2, 0, ""},
		{"1002", MouseMove, 0, 1, 2, 0, "\x1b[M@\"#"},
		{"1003", MouseMove, -1, 1, 2, 0, "\x1b[MC\"#"},
		{"1000;1006", MousePress, 0, 300, 2, ModShift, "\x1b[<4;301;3M"},
		{"1000;1006", MouseRelease, 2, 1, 2, ModAlt, "\x1b[<10;2;3m"},
		{"1003;1006", MouseMove, -1, 1, 2, ModCtrl, "\x1b[<51;2;3M"},
		{"1000;1006", MousePress, 65, 1, 2, 0, "\x1b[<65;2;3M"},
	} {
		tm, _ := newTest(10, 5)
		tm.Write([]byte("\x1b[?" + c.modes + "h"))
		if s := string(tm.EncodeMouse(c.kind, c.button, c.x, c.y, c.m)); s != c.want {
			t.Errorf("mode %s, %+v: %q", c.modes, c, s)
		}
	}
	tm, _ := newTest(10, 5)
	tm.Write([]byte("\x1b[?1003h\x1b[?1003l"))
	if tm.MouseMode() != 0 {
		t.Error("mouse still on")
	}
}

func TestEncodePaste(t *testing.T) {
	tm, _ := newTest(10, 5)
	if s := string(tm.EncodePaste("a\nb\r\nc\rd")); s != "a\rb\rc\rd" {
		t.Errorf("%q", s)
	}
	tm.Write([]byte("\x1b[?2004h"))
	if s := string(tm.EncodePaste("a\r\nb")); s != "\x1b[200~a\rb\x1b[201~" {
		t.Errorf("%q", s)
	}
	if s := string(tm.EncodePaste("a\x1b[201~b")); s != "\x1b[200~a[201~b\x1b[201~" {
		t.Errorf("%q", s)
	}
}

// putRun is a faster way to do what put does.
func TestPutRun(t *testing.T) {
	setup := []string{
		"", "漢字漢字漢", "x漢字漢字", "\x1b[?7l", "\x1b[5;7H", "\x1b[1;2r\x1b[2;9H", "\x1b[5;1H" + full,
		"\x1b[1;31m\x1b[2;3H", testImage + "\x1b[1;3H", "漢字漢字漢\x1b[1;2H", "漢字漢字漢\x1b[1;4H", "\x1b[?7l漢字漢字漢\x1b[1;4H",
	}
	for _, s := range setup {
		for n := 1; n < 70; n++ {
			text := strings.Repeat("abcdefghijklm", 6)[:n]
			fast, _ := newTest(10, 5)
			fast.Write([]byte(s + text + "\x1b[b"))
			slow, _ := newTest(10, 5)
			slow.Write([]byte(s))
			for _, r := range text {
				slow.put(r)
			}
			slow.Write([]byte("\x1b[b"))
			same(t, fmt.Sprintf("%q and %q", s, text), history(fast), history(slow))
			if fast.cx != slow.cx || fast.cy != slow.cy || fast.wrapNext != slow.wrapNext {
				t.Fatalf("%q and %q: cursor %d,%d and %d,%d", s, text, fast.cx, fast.cy, slow.cx, slow.cy)
			}
		}
	}
}

// Lines that are used again must not bring anything along.
func TestLineReuse(t *testing.T) {
	o := DefaultOptions()
	o.Scrollback = 3
	tm := New(10, 3, o)
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(writer{tm}, "\x1b[4%dmline %d%s\x1b[m\r\n", i%8, i, strings.Repeat("漢", i%9))
		if i == 1000 {
			tm.Resize(20, 3)
		}
		if i == 1500 {
			tm.Resize(8, 3)
		}
		check(t, tm)
		_, y, _ := tm.Cursor()
		for _, c := range tm.Line(y).Cells {
			if c != (Cell{R: ' '}) && c != (Cell{}) {
				t.Fatalf("line %d: %+v", i, c)
			}
		}
		if tm.Line(y).Wrapped || tm.Line(y) == tm.Line(y-1) {
			t.Fatalf("line %d", i)
		}
	}
	seen := map[*Line]bool{}
	for y := -tm.ScrollbackLen(); y < 3; y++ {
		if l := tm.Line(y); seen[l] {
			t.Fatal("a line is shown twice")
		} else {
			seen[l] = true
		}
	}
	for _, l := range tm.free {
		if seen[l] {
			t.Fatal("a line is in use and free")
		}
	}
}

func printable(s string) bool {
	return utf8.ValidString(s) && strings.IndexFunc(s, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }) < 0
}
