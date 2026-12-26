package capture

import (
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"bauderick/internal/term"
)

// TestLoggerNoise checks that the start of a sequence in line noise does not
// swallow the lines that follow it.
func TestLoggerNoise(t *testing.T) {
	for in, want := range map[string]string{
		"a\x1b]xx\r\nb\r\n":           "a\r\nb\r\n",
		"a\x1b_xx\nb\n":               "a\r\nb\r\n",
		"a\x1bPxx\x1b[mb\n":           "ab\r\n",
		"a\x1bPxx\x18b\n":             "ab\r\n",
		"a\x1b[12\x1b[mb\n":           "ab\r\n",
		"a\x1bP0q#1~~-\n~~\x1b\\b\n":  "ab\r\n",
		"a\x1b]0;title\x1b\\b\n":      "ab\r\n",
		"caf\xc3\xa9 \x1b(0q\x1b(B\n": "caf\xc3\xa9 ─\r\n",
		"a\x1b[1\xc3\xa9b\n":          "aéb\r\n",
	} {
		path := filepath.Join(t.TempDir(), "log")
		l, err := OpenLog(path, FormatText, false, false)
		if err != nil {
			t.Fatal(err)
		}
		l.Write(RX, []byte(in), t0)
		if err := l.Close(); err != nil {
			t.Error(err)
		}
		if got, _ := os.ReadFile(path); string(got) != want {
			t.Errorf("%q logged as %q, want %q", in, got, want)
		}
	}
}

// logged is what a text log says of a session's output.
func logged(t *testing.T, o TextOptions, stamps bool, in ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "log")
	l, err := OpenLog(path, FormatText, stamps, false)
	if err != nil {
		t.Fatal(err)
	}
	l.SetText(o)
	for i, s := range in {
		l.Write(RX, []byte(s), t0.Add(time.Duration(i)*time.Second))
	}
	l.Close()
	got, _ := os.ReadFile(path)
	return string(got)
}

// TestTextLines checks that a text log says what was left on the screen.
func TestTextLines(t *testing.T) {
	long := strings.Repeat("0123456789", 3)
	for _, tc := range []struct {
		what string
		o    TextOptions
		in   string
		want string
	}{
		{"line drawing", TextOptions{}, "\x1b(0lqk\x1b(B lqk\r\n\x1b)0\x0ex\x0fx\r\n", "┌─┐ lqk\r\n│x\r\n"},
		{"British set", TextOptions{}, "\x1b(A#1\x1b(B#\n", "£1#\r\n"},
		{"single shift", TextOptions{}, "\x1b*0\x1bNqq\n", "─q\r\n"},
		{"backspace and overwrite", TextOptions{}, "lss\b\bs -l\r\n", "ls -l\r\n"},
		{"rubbing out", TextOptions{}, "$ lsx\b \b\b \b\b \b\r\n", "$\r\n"},
		{"blanks that were sent stay", TextOptions{}, "ok  \r\n", "ok  \r\n"},
		{"a progress count", TextOptions{}, " 10%\r 50%\r100%\r\ndone\r\n", "100%\r\ndone\r\n"},
		{"CR and erase", TextOptions{}, "a long line\r\x1b[Kshort\r\n", "short\r\n"},
		{"erase to the start", TextOptions{}, "abc\x1b[1Kd\n", "   d\r\n"},
		{"insert and delete", TextOptions{}, "acd\b\b\x1b[@b\r\x1b[Pxy\n", "xyd\r\n"},
		{"forward over what is there", TextOptions{}, "abc\r\x1b[2CX\n", "abX\r\n"},
		{"only CR", TextOptions{}, "one\rtwo\rthree\r", "three"},
		{"CR adds LF", TextOptions{CREnds: true}, "one\rtwo\r\nthree\r", "one\r\ntwo\r\nthree\r\n"},
		{"CR adds LF, blank line", TextOptions{CREnds: true}, "one\r\rtwo\r", "one\r\n\r\ntwo\r\n"},
		{"CP437", TextOptions{Charset: term.CharsetCP437}, "\xda\xc4\xbf \x82\n", "┌─┐ é\r\n"},
		{"Latin-1", TextOptions{Charset: term.CharsetLatin1}, "\xe9\x9b1m\xfc\x85x\n", "éü\r\nx\r\n"},
		{"7 bits", TextOptions{Strip8: true}, "\xc1\xc2\n", "AB\r\n"},
		{"broken UTF-8", TextOptions{}, "a\xc3b\xffc\n", "a\ufffdb\ufffdc\r\n"},
		{"wide characters", TextOptions{}, "漢字\b\b x\n", "漢 x\r\n"},
		{"combining marks", TextOptions{}, "e\u0301x\n", "e\u0301x\r\n"},
		{"tabs", TextOptions{}, "a\tb\r\tc\r\n", "a\tc\r\n"},
		{"in a tab", TextOptions{}, "a\tb\r\x1b[3Cx\n", "a  x    b\r\n"},
		{"full screen program", TextOptions{}, "\x1b[2J\x1b[HName\x1b[5;1HPort\x1b[1;9Hx", "Name\r\nPort\r\nx"},
		{"longer than the screen", TextOptions{Cols: 10}, long + "\r\n", long + "\r\n"},
		// a shell forces the wrap with a blank and a CR, and goes back up to edit
		{"wrapped input", TextOptions{Cols: 10}, "0123456789 \rabc\r\n", "0123456789abc\r\n"},
		{"back over a wrap", TextOptions{Cols: 10}, "0123456789 \rabc\x1b[A\x1b[3DX\r\x1b[BY\r\n", "X123456789Ybc\r\n"},
		{"erase in a wrapped line", TextOptions{Cols: 10}, "0123456789abc\x1b[A\x1b[K\x1b[Bd\r\n", "012       abcd\r\n"},
	} {
		if got := logged(t, tc.o, false, tc.in); got != tc.want {
			t.Errorf("%s: %q logged as %q, want %q", tc.what, tc.in, got, tc.want)
		}
		var pieces []string
		for i := range len(tc.in) {
			pieces = append(pieces, tc.in[i:i+1])
		}
		if got := logged(t, tc.o, false, pieces...); got != tc.want {
			t.Errorf("%s, byte by byte: %q logged as %q, want %q", tc.what, tc.in, got, tc.want)
		}
	}
	// the time is that of the line's first character
	if got := logged(t, TextOptions{}, true, "a", "b\r", "c\n\n", "d\n"); got != "[2030-01-02 03:04:05.006] cb\r\n\r\n[2030-01-02 03:04:08.006] d\r\n" {
		t.Errorf("with times: %q", got)
	}
	// a line without end is neither kept back for ever nor lost
	big := strings.Repeat("x", 3*maxLine+5)
	if got := logged(t, TextOptions{Cols: 80}, false, big, "y\n"); got != big+"y\r\n" {
		t.Errorf("a long line came out with %d characters", len(got))
	}
}

func TestTextInterrupt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	l, _ := OpenLog(path, FormatText, false, false)
	l.Write(RX, []byte("half a line \x1b[3"), t0)
	l.Interrupt()
	l.Interrupt()
	l.Write(RX, []byte("mnew\n"), t0)
	l.Close()
	if got, _ := os.ReadFile(path); string(got) != "half a line \r\nmnew\r\n" {
		t.Errorf("%q", got)
	}
}

// TestTextNoise feeds random bytes, which must neither crash it nor make it
// write anything but UTF-8.
func TestTextNoise(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	const likely = "\x1b[[[;?0123456789KPX@CDGABJHm\b\b\r\n\t \xc3\xa9\xe6\xbc\xa2(0)N\x0e\x0fabc"
	for i := 0; i < 300; i++ {
		in := make([]byte, 5000)
		for j := range in {
			if in[j] = likely[r.Intn(len(likely))]; r.Intn(20) == 0 {
				in[j] = byte(r.Intn(256))
			}
		}
		o := TextOptions{Charset: term.Charset(r.Intn(3)), CREnds: r.Intn(2) == 0, Cols: r.Intn(4) * r.Intn(20)}
		if got := logged(t, o, r.Intn(2) == 0, string(in[:2500]), string(in[2500:])); !utf8.ValidString(got) {
			t.Fatal("not UTF-8")
		}
	}
}
