package script

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/session"
)

// TestSessionDevice drives a real session on the built-in demo connection.
func TestSessionDevice(t *testing.T) {
	p := profile.Default()
	p.Type = profile.TypeDemo
	s := session.New(p, 80, 24, nil)
	defer s.Close()

	var logged, printed []string
	dev := NewSessionDevice(s, TransferFuncs{Log: func(l string) { logged = append(logged, l) }})
	r := NewRunner(dev, func(l Line) {
		if l.Kind == Error {
			t.Log(l.Text)
		}
		printed = append(printed, l.Text)
	})
	err := r.Run("demo", `
print(term.connected())
term.connect()
print(term.connected())
print(term.expect("demo>", timeout=5) != None)
term.send_line("lines 2")
print(term.expect(term.regex(r"line \S+ +(\d+)"), timeout=5).groups)
term.expect("demo>", timeout=5)
term.dtr(False)
term.set_baud(9600)
term.send_break(20)
print("lazy dog" in term.screen_text())
term.log("noted")
term.disconnect()
print(term.connected())
`, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(printed, ","); got != `False,True,True,("1",),True,False` {
		t.Errorf("printed %s", got)
	}
	if len(logged) != 1 || logged[0] != "noted" {
		t.Errorf("logged %q", logged)
	}
	if st := s.Status(); st.DTR || s.Profile().Serial.Baud != 9600 {
		t.Errorf("DTR %v, baud %d after the script", st.DTR, s.Profile().Serial.Baud)
	}

	printed = nil
	for src, want := range map[string]string{
		"term.send('x')":                    "not connected",
		"term.signals()":                    "not connected",
		"term.send_file('a')":               "not available",
		"term.receive_file('a')":            "not available",
		"print(repr(term.read(timeout=0)))": `b""`,
	} {
		r.Run("t", src, "")
		if got := printed[len(printed)-1]; !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", src, got, want)
		}
	}
}

// demoRunner returns a runner on a session with the demo device, and the
// output it collects.
func demoRunner(t *testing.T, change func(*profile.Profile)) (*session.Session, *Runner, func() string) {
	t.Helper()
	p := profile.Default()
	p.Type = profile.TypeDemo
	if change != nil {
		change(&p)
	}
	s := session.New(p, 80, 24, nil)
	t.Cleanup(s.Close)
	var mu sync.Mutex
	var out []string
	r := NewRunner(NewSessionDevice(s, TransferFuncs{
		Send: func(ctx context.Context, path, protocol string) error {
			return errors.New("no response from the remote side")
		},
	}), func(l Line) {
		mu.Lock()
		out = append(out, l.Text)
		mu.Unlock()
	})
	return s, r, func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(out, "\n")
	}
}

// TestSignalsAreFresh reads the lines right after changing them. On the demo
// device CTS follows RTS, and DSR and DCD follow DTR.
func TestSignalsAreFresh(t *testing.T) {
	_, r, out := demoRunner(t, nil)
	if err := r.Run("t", `
term.connect()
def show():
    s = term.signals()
    print(s.cts, s.dsr, s.dcd)
show()
for i in range(3):
    term.rts(False); show()
    term.dtr(False); show()
    term.rts(True); term.dtr(True); show()
`, ""); err != nil {
		t.Fatal(out())
	}
	want := "True True True" + strings.Repeat("\nFalse True True\nFalse False False\nTrue True True", 3)
	if out() != want {
		t.Errorf("got\n%s\nwant\n%s", out(), want)
	}
}

// TestNoSignals asks for the lines of a connection that has none.
func TestNoSignals(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	_, r, out := demoRunner(t, func(p *profile.Profile) {
		p.Type, p.Host, p.TCPPort = profile.TypeTCP, "127.0.0.1", ln.Addr().(*net.TCPAddr).Port
	})
	r.Run("t", "term.connect(); term.signals()", "")
	if !strings.Contains(out(), "Error in term.signals: this connection has no control lines") {
		t.Error(out())
	}
}

// TestStopEndsBreak stops a script in the middle of a long break.
func TestStopEndsBreak(t *testing.T) {
	s, r, out := demoRunner(t, nil)
	done := make(chan error, 1)
	go func() { done <- r.Run("t", "term.connect(); term.send_break(30000)", "") }()
	waitFor(t, "the break", func() bool { return s.Status().Break })
	r.Stop()
	if err := <-done; err != ErrStopped {
		t.Errorf("%v: %s", err, out())
	}
	if s.Status().Break {
		t.Error("the line is still in break")
	}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(ceiling); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("no sign of " + what)
		}
	}
}

// TestLinesFollowData changes a line only after all that was sent before,
// and not at all if the script is stopped while it waits for that.
func TestLinesFollowData(t *testing.T) {
	s, r, out := demoRunner(t, func(p *profile.Profile) { p.CharDelayMs = 20 })
	start := time.Now()
	if err := r.Run("t", "term.connect(); term.send('0123456789'); term.rts(False)", ""); err != nil {
		t.Fatal(out())
	}
	if took := time.Since(start); took < 180*time.Millisecond || s.Status().RTS {
		t.Errorf("RTS %v after %v", s.Status().RTS, took)
	}
	done := make(chan error, 1)
	go func() { done <- r.Run("t", "term.send('0123456789' * 5); term.rts(True)", "") }()
	waitFor(t, "the wait for the data", func() bool { return inside("(*sessionDevice).waitSent") })
	r.Stop()
	if err := <-done; err != ErrStopped {
		t.Error(err)
	}
	// Run may leave the call behind
	waitFor(t, "the end of the call", func() bool { return !inside("(*sessionDevice).afterSend") })
	if s.Status().RTS {
		t.Error("RTS was raised after Stop")
	}
}

// TestSessionEndsUnderScript closes the connection and then the session
// while a script waits for data.
func TestSessionEndsUnderScript(t *testing.T) {
	s, r, out := demoRunner(t, nil)
	done := make(chan error, 1)
	go func() {
		done <- r.Run("t", "term.connect()\nterm.expect('demo>')\nprint('ready')\nterm.expect('never', timeout=None)", "")
	}()
	waitFor(t, "the last wait", func() bool { return out() == "ready" && inside("(*input).expect") })
	s.Disconnect() // the device may come back, so the script goes on
	select {
	case err := <-done:
		t.Fatalf("ended with %v: %s", err, out())
	case <-time.After(100 * time.Millisecond):
	}
	s.Close()
	if err := <-done; err == nil || !strings.Contains(out(), "Error in term.expect: the session has been closed") {
		t.Errorf("%v: %s", err, out())
	}
}

func TestConnectFails(t *testing.T) {
	_, r, out := demoRunner(t, func(p *profile.Profile) { p.Type, p.Host = profile.TypeTCP, "" })
	r.Run("t", "term.connect()", "")
	if !strings.Contains(out(), "Error in term.connect: the session has no host name") {
		t.Error(out())
	}
	r.Run("t", "term.rts(True)", "")
	if !strings.Contains(out(), "Error in term.rts: not connected") {
		t.Error(out())
	}
}

// TestExamples runs every example against the demo device, which knows few
// of the commands they send: each must say what is wrong and not fall over.
func TestExamples(t *testing.T) {
	want := map[string][]string{
		"at_probe.star":        {"Attention:", "FAILED", "unknown command"},
		"baud_scan.star":       {"The device talks at 115200 baud."},
		"boot_login.star":      {"demo device; no login is needed"},
		"capture_output.star":  {"12 lines", "banner"},
		"checksums.star":       {"checks out   True"},
		"production_test.star": {"PASS  CTS follows RTS", "PASS  reports 3 lines", "RESULT: PASS"},
		"reset_board.star":     {"sent nothing after the reset", "CTS False"},
		"send_xmodem.star":     {"The device said: unknown command; try help"},
	}
	files, _ := filepath.Glob("../../examples/*.star")
	if len(files) != len(want) {
		t.Errorf("found %d examples, want %d", len(files), len(want))
	}
	for _, path := range files {
		name := filepath.Base(path)
		t.Run(name, func(t *testing.T) {
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(string(src), "# ") || strings.Contains(string(src), "\t") {
				t.Error("no introduction, or tabs")
			}
			for _, connected := range []bool{true, false} {
				s, r, out := demoRunner(t, nil)
				if connected {
					s.Connect()
					// a prompt that came later would pass for the reply to the first command
					waitFor(t, "the prompt", func() bool {
						s.Lock()
						defer s.Unlock()
						return strings.Contains(s.Term.Text(), "demo>")
					})
				}
				start := time.Now()
				if err := r.Run(name, string(src), filepath.Dir(path)); err != nil {
					t.Errorf("connected %v: %v\n%s", connected, err, out())
				}
				if took := time.Since(start); took > time.Minute {
					t.Errorf("took %v", took)
				}
				for _, w := range want[name] {
					if !strings.Contains(out(), w) {
						t.Errorf("connected %v: no %q in\n%s", connected, w, out())
					}
				}
			}
		})
	}
}
