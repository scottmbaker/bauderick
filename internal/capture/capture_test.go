package capture

import (
	"bytes"
	"math/rand"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var t0 = time.Date(2030, 1, 2, 3, 4, 5, 6e6, time.Local)

func TestAt(t *testing.T) {
	b := NewBuffer(0)
	if d, at := b.At(0); d != RX || !at.IsZero() {
		t.Error("an empty buffer knows a byte")
	}
	b.Add(RX, []byte("abc"), t0)
	b.Add(RX, []byte("d"), t0.Add(time.Millisecond)) // soon enough to count as the same
	b.Add(TX, []byte("ef"), t0.Add(time.Millisecond))
	b.Add(TX, []byte("g"), t0.Add(time.Second))
	for off, want := range []struct {
		d  Dir
		at time.Duration
	}{{RX, 0}, {RX, 0}, {RX, 0}, {RX, 0}, {TX, time.Millisecond}, {TX, time.Millisecond}, {TX, time.Second}} {
		if d, at := b.At(uint64(off)); d != want.d || at.Sub(t0) != want.at {
			t.Errorf("byte %d: %v at %v", off, d, at.Sub(t0))
		}
	}
	if s := string(b.Bytes(2, 100)); s != "cdefg" {
		t.Errorf("Bytes: %q", s)
	}
	b.Clear()
	if b.Start() != 7 || b.End() != 7 || b.Bytes(0, 100) != nil {
		t.Error("offsets did not carry on after Clear")
	}
	b.Add(TX, []byte("h"), t0)
	if from, to := b.Range(OnlyTX); from != 3 || to != 4 {
		t.Errorf("sent bytes after Clear: %d to %d", from, to)
	}
}

// TestWrap fills the buffer several times over and compares all it says,
// filtered and not, with a plain record of what was added.
func TestWrap(t *testing.T) {
	type rec struct {
		c  byte
		d  Dir
		at time.Time
	}
	b := NewBuffer(4096)
	var all []rec
	r := rand.New(rand.NewSource(1))
	at := t0
	check := func() {
		t.Helper()
		start, end := b.Range(Both)
		if start != b.Start() || end != uint64(len(all)) || end-start > 4096*3/2 {
			t.Fatalf("holds %d to %d of %d", start, end, len(all))
		}
		for _, f := range []Filter{Both, OnlyRX, OnlyTX} {
			var want []rec
			first := uint64(0) // position of want[0]
			for i, x := range all {
				if f == OnlyRX && x.d != RX || f == OnlyTX && x.d != TX {
					continue
				}
				if uint64(i) < start {
					first++
				} else {
					want = append(want, x)
				}
			}
			lo, hi := b.Range(f)
			if lo != first || hi != first+uint64(len(want)) {
				t.Fatalf("filter %d: range %d to %d, want %d to %d", f, lo, hi, first, first+uint64(len(want)))
			}
			if lo == hi {
				continue
			}
			from := lo + uint64(r.Intn(int(hi-lo)))
			to := from + uint64(r.Intn(int(hi-from))) + 1
			next := from
			b.Each(f, from, to, func(pos uint64, p []byte, d Dir, when time.Time) {
				if pos != next {
					t.Fatalf("filter %d: run at %d, want %d", f, pos, next)
				}
				for i, c := range p {
					w := want[pos-first+uint64(i)]
					if c != w.c || d != w.d || when.After(w.at) || w.at.Sub(when) > 2*time.Millisecond {
						t.Fatalf("filter %d: byte %d is %q %v %v, want %+v", f, pos+uint64(i), c, d, when, w)
					}
				}
				next = pos + uint64(len(p))
			})
			if next != to {
				t.Fatalf("filter %d: stopped at %d of %d", f, next, to)
			}
		}
	}
	for i := 0; i < 400; i++ {
		p := make([]byte, 1+r.Intn(200))
		r.Read(p)
		d := Dir(r.Intn(2))
		b.Add(d, p, at)
		for _, c := range p {
			all = append(all, rec{c, d, at})
		}
		at = at.Add(time.Duration(r.Intn(4)) * time.Millisecond)
		check()
	}
}

func TestLogger(t *testing.T) {
	const stampText = "2030-01-02 03:04:05.006"
	in := "\x1b[1;32mok\x1b[0m\ttab\r\n\x1b]0;title\x07two\x1b(B\x07\r\n"
	for _, tc := range []struct {
		format string
		stamps bool
		want   string
	}{
		{FormatRaw, true, in},
		{FormatText, false, "ok\ttab\r\ntwo\r\n"},
		{FormatText, true, "[" + stampText + "] ok\ttab\r\n[" + stampText + "] two\r\n"},
		{FormatHex, false, "RX  1B 5B 31 3B 33 32 6D 6F  6B 1B 5B 30 6D 09 74 61  .[1;32mok.[0m.ta\r\n" +
			"RX  62 0D 0A 1B 5D 30 3B 74  69 74 6C 65 07 74 77 6F  b...]0;title.two\r\n" +
			"RX  1B 28 42 07 0D 0A                                 .(B...\r\n" +
			"TX  41                                                A\r\n"},
	} {
		path := filepath.Join(t.TempDir(), "log")
		os.WriteFile(path, []byte("old"), 0o644)
		l, err := OpenLog(path, tc.format, tc.stamps, true)
		if err != nil {
			t.Fatal(err)
		}
		l.Write(RX, []byte(in), t0)
		l.Write(TX, []byte("A"), t0)
		l.Close()
		if got, _ := os.ReadFile(path); string(got) != "old"+tc.want {
			t.Errorf("%s, timestamps %v:\n%q\nwant\n%q", tc.format, tc.stamps, got, "old"+tc.want)
		}
		if l, err = OpenLog(path, tc.format, false, false); err != nil {
			t.Fatal(err)
		}
		l.Close()
		if got, _ := os.ReadFile(path); len(got) != 0 {
			t.Error("the log was not started afresh")
		}
	}
	// an escape sequence cut in two
	path := filepath.Join(t.TempDir(), "log")
	l, _ := OpenLog(path, FormatText, false, false)
	for _, c := range []byte(in) {
		l.Write(RX, []byte{c}, t0)
	}
	l.Close()
	if got, _ := os.ReadFile(path); !bytes.Equal(got, []byte("ok\ttab\r\ntwo\r\n")) {
		t.Errorf("byte by byte: %q", got)
	}
}

// TestSlowBytes adds single bytes far apart, as a slow line does. Each has a
// time of its own to keep, so fewer bytes are kept than otherwise.
func TestSlowBytes(t *testing.T) {
	b := NewBuffer(1 << 16)
	for i := 0; i < 50000; i++ {
		b.Add(Dir(i%2), []byte{byte(i)}, t0.Add(time.Duration(i)*time.Second))
	}
	if n := len(b.chunks); n > 10000 {
		t.Errorf("%d chunks", n)
	}
	if b.End() != 50000 || b.End()-b.Start() < 5000 {
		t.Errorf("holds %d to %d", b.Start(), b.End())
	}
	for off := b.Start(); off < b.End(); off++ {
		if d, at := b.At(off); d != Dir(off%2) || at.Sub(t0) != time.Duration(off)*time.Second || b.Bytes(off, off+1)[0] != byte(off) {
			t.Fatalf("byte %d: %v %v", off, d, at)
		}
	}
	if from, to := b.Range(OnlyTX); to != 25000 || to-from != (b.End()+1-b.Start())/2 {
		t.Errorf("sent bytes %d to %d", from, to)
	}
}

func TestLoggerErrors(t *testing.T) {
	if _, err := OpenLog(filepath.Join(t.TempDir(), "no", "such"), FormatRaw, false, true); err == nil {
		t.Error("opened a log in a folder that does not exist")
	}
	l, err := OpenLog(filepath.Join(t.TempDir(), "log"), FormatRaw, false, true)
	if err != nil {
		t.Fatal(err)
	}
	l.f.Close() // as good as a full disk
	l.Write(RX, []byte("x"), t0)
	l.Flush()
	if l.Err() == nil || l.Close() == nil {
		t.Error("a failed write was not reported")
	}
}
