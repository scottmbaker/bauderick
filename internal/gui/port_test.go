//go:build windows

package gui

import (
	"bytes"
	"fmt"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/session"
	"bauderick/internal/win"
)

// TestBoardReset records every state of the lines, as some of them last only
// a moment.
func TestBoardReset(t *testing.T) {
	a, _ := testApp(t)
	p := profile.Default()
	p.Type, p.PulseMs = profile.TypeDemo, 20
	tb := a.openTab(p, false)
	type lines struct{ dtr, rts bool }
	var mu sync.Mutex
	var seen []lines
	notify := tb.sess.Notify
	tb.sess.Notify = func(e session.Event) {
		if e == session.EvSignals {
			mu.Lock()
			st := tb.sess.Status()
			if l := (lines{st.DTR, st.RTS}); len(seen) == 0 || seen[len(seen)-1] != l {
				seen = append(seen, l)
			}
			mu.Unlock()
		}
		notify(e)
	}
	a.connect(tb)
	a.wait(t, func() bool { return tb.sess.Status().State == session.Connected })
	check := func(cmd int, want ...lines) {
		t.Helper()
		mu.Lock()
		seen = []lines{{true, true}} // how they are at rest
		mu.Unlock()
		a.runCommand(cmd)
		a.wait(t, func() bool {
			mu.Lock()
			defer mu.Unlock()
			return len(seen) > len(want)
		})
		if got := seen[1:]; !slices.Equal(got, want) {
			t.Errorf("DTR and RTS were %v, want %v", got, want)
		}
	}
	check(cmdPulseDTR, lines{false, true}, lines{true, true})
	check(cmdSeqFirst+3, lines{false, true}, lines{true, true}, lines{true, false}, lines{false, false}) // boot loader
}

func TestBaudMenu(t *testing.T) {
	a, tb := testApp(t)
	a.runCommand(cmdBaudFirst + 6)
	if _, on := a.commands[cmdBaudFirst+6].state(); !on || tb.sess.Profile().Serial.Baud != 9600 {
		t.Errorf("the baud menu set %d", tb.sess.Profile().Serial.Baud)
	}
}

func TestBaudOther(t *testing.T) {
	a, tb := testApp(t)
	a.dialog(func() { a.runCommand(cmdBaudOther) }, func(d *win.Dlg) {
		d.SetInt(idAsk, 12345)
		click(d, win.IDOK)
	})
	if b := tb.sess.Profile().Serial.Baud; b != 12345 {
		t.Errorf("baud rate %d", b)
	}
	if _, on := a.commands[cmdBaudOther].state(); !on {
		t.Error("Other is not marked")
	}
}

// TestTelnetSession checks a session with a Telnet host, and that the host
// hears of the window's size.
func TestTelnetSession(t *testing.T) {
	a, _ := testApp(t)
	tb, far := a.listener(t, profile.TypeTelnet)
	var got []byte
	read := func(until []byte) {
		t.Helper()
		far.SetReadDeadline(time.Now().Add(20 * time.Millisecond))
		a.longWait(t, func() bool {
			b := make([]byte, 100)
			far.SetReadDeadline(time.Now().Add(5 * time.Millisecond))
			n, _ := far.Read(b)
			got = append(got, b[:n]...)
			return bytes.Contains(got, until)
		})
	}
	size := func() []byte {
		tb.sess.Lock()
		defer tb.sess.Unlock()
		c, r := tb.sess.Term.Size()
		return []byte{255, 250, 31, byte(c >> 8), byte(c), byte(r >> 8), byte(r), 255, 240}
	}
	far.Write([]byte{255, 253, 31}) // DO NAWS
	read(size())
	was := size()
	r := win.WindowRect(a.hwnd)
	win.MoveWindow(a.hwnd, 0, 0, r.W()-200, r.H()-100)
	a.wait(t, func() bool { return !bytes.Equal(size(), was) })
	read(size())
	far.Write([]byte("login: "))
	a.wait(t, func() bool { return strings.Contains(screen(tb), "login:") })
	press(a, tb, 'A', 0)
	press(a, tb, win.VK_RETURN, 0)
	read([]byte("a\r"))
	far.Close()
	a.wait(t, func() bool { return tb.sess.Status().State == session.Disconnected && tb.mark == 0 })
}

// TestSignalTips checks that the tips of the signal bar are where its parts
// are.
func TestSignalTips(t *testing.T) {
	a, _ := testApp(t)
	for i, it := range a.signals.items {
		if it.tip == "" {
			continue
		}
		x, y := int(it.rect.Left+it.rect.Right)/2, int(it.rect.Top+it.rect.Bottom)/2
		if id, text := win.TooltipAt(a.signals.tip, a.signals.hwnd, x, y); id != i || text != it.tip {
			t.Errorf("tip at %s is %d %q", it.label, id, text)
		}
	}
}

// TestConnectFails opens a session with a host that is not listening: the
// user is told once.
func TestConnectFails(t *testing.T) {
	a, _ := testApp(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := profile.Default()
	p.Name, p.Type, p.Host, p.TCPPort = "Board", profile.TypeTCP, "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	tb := a.openSession(p)
	a.longWait(t, func() bool { return len(said) > 0 })
	edit(tb, func(p *profile.Profile) { p.FontSize++ }) // another change of state
	a.settle(50 * time.Millisecond)
	want := "Board: could not connect to " + p.Target() + ".\n\n"
	if len(said) != 1 || !strings.HasPrefix(said[0], want) || len(said[0]) == len(want) {
		t.Errorf("said %q", said)
	}
}

// TestSignalButtons clicks the buttons of the signal bar.
func TestSignalButtons(t *testing.T) {
	a, tb := testApp(t)
	b := a.signals
	rect := func(cmd int) win.RECT {
		for _, it := range b.items {
			if it.cmd == cmd {
				return it.rect
			}
		}
		t.Fatalf("no button for command %d", cmd)
		return win.RECT{}
	}
	mouse := func(msg uint32, r win.RECT) {
		win.SendMessage(b.hwnd, msg, 0, pointParam(int(r.Left+r.Right)/2, int(r.Top+r.Bottom)/2))
	}
	press := func(cmd int) {
		mouse(win.WM_LBUTTONDOWN, rect(cmd))
		mouse(win.WM_LBUTTONUP, rect(cmd))
	}
	edit(tb, func(p *profile.Profile) { p.BreakMs = 200 })
	a.tick()

	for _, want := range []bool{false, true} {
		press(cmdDTR)
		if st := tb.sess.Status(); st.DTR != want || !st.RTS || b.shown.dtr != want {
			t.Errorf("DTR clicked: DTR %v, RTS %v, shown %v", st.DTR, st.RTS, b.shown.dtr)
		}
	}
	press(cmdRTS)
	if st := tb.sess.Status(); !st.DTR || st.RTS || b.shown.rts {
		t.Errorf("RTS clicked: DTR %v, RTS %v, shown %v", st.DTR, st.RTS, b.shown.rts)
	}
	press(cmdSendBreak)
	if !tb.sess.Status().Break || !b.shown.brk {
		t.Error("BREAK clicked: no break")
	}
	a.wait(t, func() bool { return !tb.sess.Status().Break })

	// it lights up under the mouse, and not after the mouse has left
	mouse(win.WM_MOUSEMOVE, rect(cmdDTR))
	if i := b.shown.hot; i < 0 || b.items[i].cmd != cmdDTR {
		t.Errorf("under the mouse: %d", i)
	}
	win.SendMessage(b.hwnd, win.WM_MOUSELEAVE, 0, 0)
	if b.shown.hot != -1 {
		t.Errorf("under the mouse after it left: %d", b.shown.hot)
	}

	before := tb.sess.Status()
	mouse(win.WM_LBUTTONDOWN, rect(cmdDTR))
	if i := b.shown.active; i < 0 || b.items[i].cmd != cmdDTR {
		t.Errorf("pressed: %d", i)
	}
	mouse(win.WM_LBUTTONUP, rect(cmdRTS))
	if st := tb.sess.Status(); st.DTR != before.DTR || st.RTS != before.RTS || b.shown.active != -1 {
		t.Errorf("let go beside the button: DTR %v, RTS %v, pressed %d", st.DTR, st.RTS, b.shown.active)
	}

	net, _ := a.listener(t, profile.TypeTCP) // has no control lines
	a.tick()
	before = net.sess.Status()
	mouse(win.WM_LBUTTONDOWN, rect(cmdDTR))
	if b.shown.active != -1 {
		t.Error("a button can be pressed without control lines")
	}
	mouse(win.WM_LBUTTONUP, rect(cmdDTR))
	press(cmdSendBreak)
	if st := net.sess.Status(); st.DTR != before.DTR || st.Break || len(said) != 0 {
		t.Errorf("without control lines: DTR %v, break %v, said %q", st.DTR, st.Break, said)
	}
}

func TestPulseWidth(t *testing.T) {
	a, tb := testApp(t)
	a.dialog(func() { a.runCommand(cmdPulseWidth) }, func(d *win.Dlg) {
		d.SetInt(idAsk, 0)
		click(d, win.IDOK)
		if want := fmt.Sprintf("Enter a number from 1 to %d.", profile.MaxMs); len(said) != 1 || said[0] != want {
			t.Errorf("said %q, want %q", said, want)
		}
		d.SetInt(idAsk, 40)
		click(d, win.IDOK)
	})
	if n := tb.sess.Profile().PulseMs; n != 40 {
		t.Errorf("pulses of %d ms", n)
	}
}
