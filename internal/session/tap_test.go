package session

import (
	"bytes"
	"testing"
	"time"

	"bauderick/internal/profile"
)

// drain reads until nothing more arrives for a moment.
func drain(tap *Tap) []byte {
	var got []byte
	buf := make([]byte, 100)
	for {
		n, err := tap.Read(buf, 50*time.Millisecond)
		if err != nil {
			return got
		}
		got = append(got, buf[:n]...)
	}
}

func TestTap(t *testing.T) {
	s := demoSession(t, nil)
	tap := s.NewTap()
	s.Send([]byte("lines 3\r"))
	wait(t, "the output", shows(s, "     3  the quick"))
	if got := drain(tap); !bytes.HasPrefix(got, []byte("lines 3\r\nline ")) {
		t.Errorf("the tap saw %q", got)
	}
	tap.Close()
	if _, err := tap.Read(make([]byte, 100), time.Second); err != ErrTapClosed {
		t.Errorf("reading a closed tap: %v", err)
	}
}

func TestTapLimit(t *testing.T) {
	tap := New(profile.Default(), 80, 24, nil).NewTap()
	tap.Limit(100)
	for i := range 1000 {
		tap.push([]byte{byte(i), byte(i >> 8)})
	}
	got := drain(tap)
	if n := len(got); n < 100 || n > 200 || got[n-2] != 999&0xff || got[n-1] != 999>>8 {
		t.Errorf("a limited tap kept %d bytes, ending in % x", n, got[max(n-2, 0):])
	}
}

// TestTapMax fills a tap that nobody reads.
func TestTapMax(t *testing.T) {
	tap := New(profile.Default(), 80, 24, nil).NewTap()
	tap.buf = make([]byte, tapMax-1, tapMax+10) // spare room, so that it is not copied
	tap.push([]byte("ab"))                      // the last that is taken
	tap.push([]byte("cd"))
	if n := len(tap.buf); n != tapMax+1 || tap.buf[n-1] != 'b' {
		t.Errorf("kept %d bytes, ending in %q", n, tap.buf[n-1])
	}
}

func TestTapFlush(t *testing.T) {
	tap := New(profile.Default(), 80, 24, nil).NewTap()
	tap.push([]byte("old"))
	tap.Flush()
	if n, err := tap.Read(make([]byte, 10), time.Millisecond); n != 0 || err != ErrTimeout {
		t.Errorf("after Flush: %d bytes, %v", n, err)
	}
	tap.push([]byte("new"))
	if got := drain(tap); string(got) != "new" {
		t.Errorf("then read %q", got)
	}
}
