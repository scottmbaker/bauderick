package session

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"bauderick/internal/capture"
	"bauderick/internal/conn"
	"bauderick/internal/profile"
	"bauderick/internal/term"
)

// feed has the session receive data as one chunk.
func feed(s *Session, data string) {
	s.Lock()
	gen := s.gen
	s.Unlock()
	s.receive([]byte(data), gen)
}

// checkScreen compares the screen, scrollback, images and cursor of the session
// with those of an emulator that is given want.
func checkScreen(t *testing.T, what string, s *Session, want string) {
	t.Helper()
	s.Lock()
	defer s.Unlock()
	cols, rows := s.Term.Size()
	ref := term.New(cols, rows, s.Term.Options())
	ref.Write([]byte(want))
	x, y, _ := s.Term.Cursor()
	if wx, wy, _ := ref.Cursor(); x != wx || y != wy {
		t.Errorf("%s: cursor at %d, %d, want %d, %d", what, x, y, wx, wy)
	}
	if n, wn := s.Term.ScrollbackLen(), ref.ScrollbackLen(); n != wn {
		t.Errorf("%s: %d lines of scrollback, want %d", what, n, wn)
		return
	}
	for y := -ref.ScrollbackLen(); y < rows; y++ {
		if !reflect.DeepEqual(s.Term.Line(y), ref.Line(y)) {
			got := strings.TrimSpace(s.Term.Text())
			t.Errorf("%s: line %d differs; the screen shows %q, want %q", what, y, got, strings.TrimSpace(ref.Text()))
			return
		}
	}
}

func echoing(p *profile.Profile) { p.LocalEcho = true }

// cutCases are sequences of the device in two parts.
var cutCases = []struct{ name, head, tail string }{
	{"sixel", "\x1bPq\"1;1;40;40#1;2;100;0;0#1!40~-", "!40~-!40~\x1b\\"},
	{"sixel, at its end", "\x1bPq#1;2;100;0;0#1!40~\x1b", "\\"},
	{"CSI", "\x1b[1;3", "1m"},
	{"OSC", "\x1b]0;a ti", "tle\x07"},
	{"ESC", "\x1b", "[1m"},
	{"character set", "\x1b(", "0"},
	{"single shift", "\x1b*0\x1bN", "q"},
	{"UTF-8", "\xe2\x82", "\xac"},
}

// TestLocalTextWaits shows text of the program's own while the device is in the
// middle of a sequence.
func TestLocalTextWaits(t *testing.T) {
	note := func(s *Session) { s.Note("one") }
	echo := func(s *Session) { s.Send([]byte("typed\r")) }
	for _, c := range cutCases {
		for _, l := range []struct {
			name string
			show func(*Session)
			want string
		}{
			{"note", note, "\r\n[one]\r\n"},
			{"echo", echo, "typed\r\n"},
			{"note, echo, note", func(s *Session) { note(s); echo(s); s.Note("two") }, "\r\n[one]\r\ntyped\r\n\r[two]\r\n"},
			{"echo in pieces, note", func(s *Session) { s.Send([]byte("ty")); s.Send([]byte("ped")); note(s) }, "typed\r\n[one]\r\n"},
		} {
			name := c.name + ", " + l.name
			s, _ := fakeSession(t, echoing)
			feed(s, "ab"+c.head)
			l.show(s)
			checkScreen(t, name+", in the middle", s, "ab"+c.head)
			// what follows in the same chunk comes after the text
			feed(s, c.tail+"after")
			checkScreen(t, name, s, "ab"+c.head+c.tail+l.want+"after")
			if title := s.Status().Title; c.name == "OSC" && title != "a title" {
				t.Errorf("%s: title %q", name, title)
			}
		}
	}
}

// TestLocalTextAtOnce shows text between two sequences.
func TestLocalTextAtOnce(t *testing.T) {
	for _, c := range cutCases {
		s, _ := fakeSession(t, echoing)
		feed(s, "ab"+c.head+c.tail)
		s.Send([]byte("typed\r"))
		s.Note("one")
		checkScreen(t, c.name, s, "ab"+c.head+c.tail+"typed\r\n\r[one]\r\n")
	}
}

// TestLocalTextAfterEnd ends a sequence in other ways than by its last byte.
func TestLocalTextAfterEnd(t *testing.T) {
	const image = "\x1bPq#1;2;100;0;0#1!40~"
	const local = "\r\n[one]\r\ntyped\r\n"
	for _, c := range []struct {
		name, head string
		end        func(*Session)
		want       string
	}{
		{"disconnect", image, (*Session).Disconnect, image + "\x1b\\" + local},
		{"loss of the connection", image, func(s *Session) { s.lost(s.gen, conn.ErrClosed) }, image + "\x1b\\" + local},
		{"CAN", image, func(s *Session) { feed(s, "\x18") }, image + "\x18" + local},
		{"another sequence", image, func(s *Session) { feed(s, "\x1b[1m") }, image + "\x1b[1m" + local},
		{"line feed in a title", "\x1b]0;x", func(s *Session) { feed(s, "\n") }, "\n" + local},
		{"text in place of an image", image, func(s *Session) { feed(s, strings.Repeat("\xff", 8)) }, image + "\x18" + local},
		{"reset", image, (*Session).ResetTerminal, "\r[one]\r\ntyped\r\n"},
		{"control codes made visible", "\x1b[1", (*Session).ToggleControls, local},
		{"other character set", "\xe2\x82", func(s *Session) {
			p := s.Profile()
			p.Charset = "CP437"
			s.SetProfile(p)
		}, local},
	} {
		s, _ := fakeSession(t, func(p *profile.Profile) { p.LocalEcho, p.AutoReconnect = true, false })
		feed(s, "ab"+c.head)
		s.Note("one")
		s.Send([]byte("typed\r"))
		c.end(s)
		want := "ab" + c.want
		if c.name == "reset" {
			want = c.want
		}
		checkScreen(t, c.name, s, want)
	}
}

// TestLocalTextGap has a gap between two sequences only in the middle of a chunk.
func TestLocalTextGap(t *testing.T) {
	s, _ := fakeSession(t, echoing)
	feed(s, "\x1b[3")
	s.Send([]byte("typed"))
	feed(s, "1mred\x1b[4")
	checkScreen(t, "in the second sequence", s, "\x1b[31mtypedred\x1b[4")
	feed(s, "2mgreen")
	checkScreen(t, "at the end", s, "\x1b[31mtypedred\x1b[42mgreen")
}

// TestHeldNote has the device change what a note depends on while it is held.
func TestHeldNote(t *testing.T) {
	for _, c := range []struct{ name, head, tail, want string }{
		{"column", "ab\x1b[1", "G", "ab\x1b[1G\r[one]\r\n"},
		{"to the alternate screen", "ab\x1b[?104", "9h", "ab\x1b[?1049h"},
		{"from the alternate screen", "ab\x1b[?1049h\x1b[?104", "9l", "ab\x1b[?1049h\x1b[?1049l\r\n[one]\r\n"},
	} {
		s, _ := fakeSession(t, nil)
		feed(s, c.head)
		s.Note("one")
		feed(s, c.tail)
		checkScreen(t, c.name, s, c.want)
	}
}

func TestHeldLimit(t *testing.T) {
	s, _ := fakeSession(t, echoing)
	feed(s, "\x1b[1")
	piece := func(c string) string { return strings.Repeat(c, maxHeld/4) }
	for _, c := range []string{"a", "b", "c", "d"} {
		s.Send([]byte(piece(c)))
	}
	s.Note("one") // there is no room for this and the first piece
	feed(s, "m")
	checkScreen(t, "the newest", s, "\x1b[1m"+piece("b")+piece("c")+piece("d")+"\r\n[one]\r\n")

	s, _ = fakeSession(t, echoing)
	feed(s, "\x1b[1")
	s.Send([]byte("before"))
	big := strings.Repeat("x", maxHeld+1)
	s.Send([]byte(big))
	feed(s, "m")
	checkScreen(t, "a piece larger than the limit", s, "\x1b[1m"+big)
}

// TestEchoLeftOpen echoes the beginning of a sequence. Only more echo may
// complete it.
func TestEchoLeftOpen(t *testing.T) {
	send := func(b string) func(*Session) { return func(s *Session) { s.Send([]byte(b)) } }
	receive := func(b string) func(*Session) { return func(s *Session) { feed(s, b) } }
	note := func(s *Session) { s.Note("one") }
	for _, c := range []struct {
		name  string
		steps []func(*Session)
		want  string
	}{
		{"character in two pieces", []func(*Session){send("\xe2\x82"), send("\xac")}, "\xe2\x82\xac"},
		{"sequence in pieces", []func(*Session){send("\x1b"), send("[5"), send("Cx")}, "\x1b[5Cx"},
		{"output after Esc", []func(*Session){send("\x1b"), receive("menu")}, "menu"},
		{"note after Esc", []func(*Session){send("\x1b"), note}, "\r[one]\r\n"},
		{"held Esc", []func(*Session){receive("\x1b[3"), send("\x1b"), receive("1mmenu")}, "\x1b[31mmenu"},
		{"held Esc, note", []func(*Session){receive("\x1b[3"), send("\x1b"), note, receive("1m")}, "\x1b[31m\r[one]\r\n"},
	} {
		s, _ := fakeSession(t, echoing)
		for _, step := range c.steps {
			step(s)
		}
		checkScreen(t, c.name, s, c.want)
	}
}

// TestLocalTextNotRecorded checks that a held note goes to neither the capture
// nor the log, and held echo only to the capture, once, as what was sent.
func TestLocalTextNotRecorded(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log.txt")
	s, _ := fakeSession(t, echoing)
	if err := s.StartLog(path, capture.FormatText, false, false); err != nil {
		t.Fatal(err)
	}
	feed(s, "a\x1b[1")
	s.Note("one")
	s.Send([]byte("typed"))
	feed(s, "mb")
	s.StopLog()
	if got, _ := os.ReadFile(path); string(got) != "ab" {
		t.Errorf("logged %q", got)
	}
	s.Lock()
	defer s.Unlock()
	if got := s.Cap.Bytes(s.Cap.Start(), s.Cap.End()); string(got) != "a\x1b[1typedmb" {
		t.Errorf("captured %q", got)
	}
}
