package script

import (
	"context"
	"errors"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// ceiling is the most that anything bounded may take in a test. It allows for
// a busy machine; what it guards against would take far longer or for ever.
const ceiling = 10 * time.Second

// fakeDevice is a Device whose replies are scripted.
type fakeDevice struct {
	reply map[string][]string // what to emit, in pieces, for each exact Send
	block chan struct{}       // if set, Connect waits for it

	mu      sync.Mutex
	readers []*fakeReader
	sent    []string
	calls   []string
	logged  []string
	online  bool
}

// fakeReader is an unbounded byte queue.
type fakeReader struct {
	mu     sync.Mutex
	chunks [][]byte
	wake   chan struct{}
	closed bool
}

func (r *fakeReader) push(b []byte) {
	r.mu.Lock()
	r.chunks = append(r.chunks, b)
	r.mu.Unlock()
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Read returns at most one pushed chunk, so tests control the boundaries.
func (r *fakeReader) Read(p []byte, timeout time.Duration) (int, error) {
	end := time.After(timeout)
	for {
		r.mu.Lock()
		if len(r.chunks) > 0 {
			n := copy(p, r.chunks[0])
			if r.chunks[0] = r.chunks[0][n:]; len(r.chunks[0]) == 0 {
				r.chunks = r.chunks[1:]
			}
			r.mu.Unlock()
			return n, nil
		}
		r.mu.Unlock()
		if timeout <= 0 {
			return 0, ErrTimeout
		}
		select {
		case <-r.wake:
		case <-end:
			return 0, ErrTimeout
		}
	}
}

func (r *fakeReader) Flush() {
	r.mu.Lock()
	r.chunks = nil
	r.mu.Unlock()
}

func (r *fakeReader) Close() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
}

func (d *fakeDevice) call(s string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, s)
	return nil
}

func (d *fakeDevice) emit(s string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, r := range d.readers {
		r.push([]byte(s))
	}
}

func (d *fakeDevice) Send(b []byte) error {
	d.mu.Lock()
	d.sent = append(d.sent, string(b))
	d.mu.Unlock()
	if string(b) == "FAIL" {
		return errors.New("not connected")
	}
	for _, s := range d.reply[string(b)] {
		d.emit(s)
	}
	return nil
}

func (d *fakeDevice) NewReader() Reader {
	r := &fakeReader{wake: make(chan struct{}, 1)}
	d.mu.Lock()
	d.readers = append(d.readers, r)
	d.mu.Unlock()
	return r
}

func onOffName(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (d *fakeDevice) SetDTR(_ context.Context, on bool) error {
	return d.call("dtr " + onOffName(on))
}
func (d *fakeDevice) SetRTS(_ context.Context, on bool) error {
	return d.call("rts " + onOffName(on))
}
func (d *fakeDevice) SendBreak(_ context.Context, t time.Duration) error {
	return d.call("break " + t.String())
}
func (d *fakeDevice) SetBaud(context.Context, int) error { return d.call("baud") }
func (d *fakeDevice) Signals(context.Context) (cts, dsr, dcd, ri bool, err error) {
	return true, false, true, false, nil
}

// Connect does not heed the context, as the worst of devices might not.
func (d *fakeDevice) Connect(context.Context) error {
	if d.block != nil {
		<-d.block
	}
	d.mu.Lock()
	d.online = true
	d.mu.Unlock()
	return nil
}

func (d *fakeDevice) Disconnect(context.Context) error {
	d.mu.Lock()
	d.online = false
	d.mu.Unlock()
	return nil
}

func (d *fakeDevice) Connected() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.online
}

func (d *fakeDevice) ScreenText() string { return "row one\nrow two" }

func (d *fakeDevice) Log(text string) {
	d.mu.Lock()
	d.logged = append(d.logged, text)
	d.mu.Unlock()
}

func (d *fakeDevice) SendFile(ctx context.Context, path, protocol string) error {
	if filepath.Base(path) == "endless.bin" {
		<-ctx.Done()
		return ctx.Err()
	}
	return d.call("send " + protocol + " " + path)
}

func (d *fakeDevice) ReceiveFile(_ context.Context, path, protocol string) ([]string, error) {
	return []string{path + " (1)"}, d.call("receive " + protocol + " " + path)
}

// harness is a Runner on a fake device with its output collected.
type harness struct {
	*Runner
	dev *fakeDevice
	mu  sync.Mutex
	out []Line
}

func newHarness() *harness {
	h := &harness{dev: &fakeDevice{reply: map[string][]string{
		"AT\r": {"AT\r\n", "O", "K\r\n"},
		"V\r":  {"version 12.", "34 build\r\nOK\r\n"},
		"BAD\r": {
			"BAD\r\nERROR\r\nOK\r\n"},
	}}}
	h.Runner = NewRunner(h.dev, func(l Line) {
		h.mu.Lock()
		h.out = append(h.out, l)
		h.mu.Unlock()
	})
	return h
}

// text joins the output of one kind since the last call and clears it all.
func (h *harness) text(k Kind) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var s []string
	for _, l := range h.out {
		if l.Kind == k {
			s = append(s, l.Text)
		}
	}
	h.out = nil
	return strings.Join(s, "\n")
}

// script runs src, which must succeed and print want.
func script(t *testing.T, src, want string) *harness {
	t.Helper()
	h := newHarness()
	if err := h.Run("test.star", src, ""); err != nil {
		t.Fatalf("Run: %v\n%s", err, h.text(Error))
	}
	if got := h.text(Print); got != want {
		t.Errorf("printed:\n%s\nwant:\n%s", got, want)
	}
	if !h.dev.readers[0].closed {
		t.Error("the reader was left open")
	}
	return h
}

func TestSendExpect(t *testing.T) {
	h := script(t, `
term.send("AT\r")
m = term.expect("OK\r\n")
print(m.index, repr(m.match), repr(m.before), m.groups)
print(term.expect("OK", timeout=0))
term.send_line("abc")
term.send_line("abc", end="\r\n")
term.send("\u00e9")
term.send(b"\xff\x00")
term.send_bytes([1, 0x80, 255])
term.send_bytes(b"\x02")
`, `0 "OK\r\n" "AT\r\n" ()`+"\nNone")
	want := []string{"AT\r", "abc\r", "abc\r\n", "\xc3\xa9", "\xff\x00", "\x01\x80\xff", "\x02"}
	if !slices.Equal(h.dev.sent, want) {
		t.Errorf("sent %q, want %q", h.dev.sent, want)
	}
}

func TestExpectListAndRegex(t *testing.T) {
	script(t, `
term.send("BAD\r")
m = term.expect(["OK", b"ERROR"])
print(m.index, m.match)
print(term.expect(("nope", "OK")).index)
term.flush()
term.send("V\r")
m = term.expect(["zzz", term.regex(r"version (\d+)\.(\d+) (x)?")])
print(m.index, m.match, m.groups)
print(repr(m.before))
`, "1 ERROR\n1\n1 version 12.34  (\"12\", \"34\", None)\n\"\"")
}

func TestExpectTimeout(t *testing.T) {
	start := time.Now()
	script(t, `
term.send("AT\r")
print(term.expect("never", timeout=0.05))
print(term.expect("OK").match) # a timeout consumes nothing
`, "None\nOK")
	if d := time.Since(start); d < 50*time.Millisecond || d > ceiling {
		t.Errorf("took %v", d)
	}
}

func TestExpectBufferCap(t *testing.T) {
	h := newHarness()
	h.dev.reply["flood"] = []string{"first" + strings.Repeat("x", 2*inputCap), "last"}
	err := h.Run("t", `
term.send("flood")
print(len(term.expect("last").before) + 4)
term.send("flood")
print(term.expect("nothing", timeout=0), term.expect("first", timeout=0))
`, "")
	if got := h.text(Print); err != nil || got != "1048576\nNone None" {
		t.Errorf("err %v, printed %q", err, got)
	}
}

func TestReadLineAndRead(t *testing.T) {
	h := newHarness()
	h.dev.reply["go"] = []string{"one\r\ntw", "o\nthree\r", "\nfour\rfive\r\n\r\npart"}
	err := h.Run("t", `
term.send("go")
for i in range(6):
    print(repr(term.read_line(timeout=1)))
print(term.read_line(timeout=0))
print(repr(term.read(timeout=0)), repr(term.read(timeout=0.01)))
term.send("go")
print(repr(term.read(max=3)), repr(term.read(timeout=5, max=4)))
`, "")
	want := `"one"
"two"
"three"
"four"
"five"
""
None
b"part" b""
b"one" b"\r\ntw"`
	if got := h.text(Print); err != nil || got != want {
		t.Errorf("err %v, printed:\n%s", err, got)
	}
}

func TestDialect(t *testing.T) {
	script(t, "\ufeff"+strings.ReplaceAll(`
n = 0
while n < 3:
    n += 1
if n == 3:
    n = "three"
def fact(k):
    return 1 if k < 2 else k * fact(k - 1)
for i in [5]:
    print(n, fact(i), len(set([1, 1, 2])))
print(math.sqrt(16.0), json.encode({"a": 1}), struct(x=1).x)
`, "\n", "\r\n"), "three 120 2\n4.0 {\"a\":1} 1")
}

func TestControls(t *testing.T) {
	h := script(t, `
term.dtr(True); term.rts(0); term.send_break(); term.send_break(ms=10)
term.set_baud(9600)
s = term.signals()
print(s.cts, s.dsr, s.dcd, s.ri)
print(term.connected()); term.connect(); print(term.connected())
term.disconnect(); print(term.connected())
print(term.screen_text())
term.log("note")
`, "True False True False\nFalse\nTrue\nFalse\nrow one\nrow two")
	want := []string{"dtr on", "rts off", "break 250ms", "break 10ms", "baud"}
	if !slices.Equal(h.dev.calls, want) || !slices.Equal(h.dev.logged, []string{"note"}) {
		t.Errorf("calls %q, logged %q", h.dev.calls, h.dev.logged)
	}
}

// inside reports whether some goroutine is in a call of the function, named as
// in a stack trace: "(*input).expect".
func inside(fn string) bool {
	buf := make([]byte, 1<<20)
	return strings.Contains(string(buf[:runtime.Stack(buf, true)]), "."+fn+"(")
}

func TestStop(t *testing.T) {
	for _, c := range []struct{ name, src, in string }{
		{"expect", `term.expect("never", timeout=None)`, "(*input).expect"},
		{"read", `term.read(timeout=60)`, "(*input).read"},
		{"read_line", `term.read_line(timeout=60)`, "(*input).readLine"},
		{"sleep", `time.sleep(1e300)`, "pause"},
		{"spin", "while True: pass", "(*Function).CallInternal"},
		{"connect", `term.connect()`, "(*fakeDevice).Connect"},
		{"transfer", `term.send_file("endless.bin")`, "(*fakeDevice).SendFile"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness()
			h.dev.block = make(chan struct{})
			defer close(h.dev.block)
			done := make(chan error, 1)
			go func() { done <- h.Run("t", c.src, "") }()
			waitFor(t, "the script in "+c.in, func() bool { return inside(c.in) })
			if !h.Running() {
				t.Fatal("not running")
			}
			if err := h.Prompt("1", ""); err != ErrBusy {
				t.Errorf("second script: %v, want ErrBusy", err)
			}
			h.Stop()
			select {
			case err := <-done:
				if err != ErrStopped {
					t.Errorf("Run returned %v", err)
				}
			case <-time.After(ceiling):
				t.Fatal("still running after Stop")
			}
			if h.Running() {
				t.Error("Running after the end")
			}
			if got := h.text(Info); got != "Stopped" {
				t.Errorf("info %q", got)
			}
			if err := h.Run("t", "print(1)", ""); err != nil {
				t.Errorf("run after Stop: %v", err)
			}
		})
	}
}

func TestPrompt(t *testing.T) {
	h := newHarness()
	for _, step := range []struct {
		src  string
		kind Kind
		want string
	}{
		{"", Result, ""},
		{"x = 20", Result, ""},
		{"x + 1", Result, "21"},
		{"_ * 2", Result, "42"},
		{"None", Result, ""},
		{"_", Result, "42"},
		{"def double(n):\n    return n * 2\n", Result, ""},
		{"x = double(x); y = [x]", Result, ""},
		{"y.append('a')", Result, ""},
		{"y", Result, `[40, "a"]`},
		{"for i in y:\n    print(i)\n", Print, "40\na"},
		{"print('hi')", Print, "hi"},
		{"z = 5; fail('oops')", Error, "Traceback (most recent call last):\n  <console>:1:12: in <toplevel>\nError in fail: oops"},
		{"z", Result, "5"},
		{"term.send('AT\\r'); m = term.expect('OK')", Result, ""},
		{"m.match", Result, `"OK"`},
		{"'\u00e9' * 9000", Result, `"` + strings.Repeat("\u00e9", 4999) + "... (8003 more bytes)"},
	} {
		err := h.Prompt(step.src, "")
		if (err != nil) != (step.kind == Error) {
			t.Errorf("%s: err = %v", step.src, err)
		}
		if got := h.text(step.kind); got != step.want {
			t.Errorf("%s: got %q, want %q", step.src, got, step.want)
		}
	}
	// a script does not see the prompt's variables
	if err := h.Run("t", "print(x)", ""); err == nil {
		t.Error("prompt variable visible in a script")
	}
}

// TestPromptKeepsInput sends in one input and reads the reply in the next.
func TestPromptKeepsInput(t *testing.T) {
	h := newHarness()
	prompt := func(src, want string) {
		t.Helper()
		if err := h.Prompt(src, ""); err != nil {
			t.Errorf("%s: %v", src, err)
		}
		if got := h.text(Result); got != want {
			t.Errorf("%s: got %q, want %q", src, got, want)
		}
	}
	h.dev.emit("before anything was typed\r\n")
	prompt(`term.send("AT\r")`, "")
	prompt(`term.read_line()`, `"AT"`)
	prompt(`term.expect("OK").match`, `"OK"`)
	h.dev.emit("\r\nnews\r\n")
	// a script begins afresh, and takes nothing away from the console
	if err := h.Run("t", `term.send("AT\r"); print(term.expect("OK").before)`, ""); err != nil {
		t.Error(err)
	}
	if got := h.text(Print); got != "AT\r\n" {
		t.Errorf("the script read %q", got)
	}
	prompt(`term.expect("news").before`, `"\r\n\r\n"`)
	prompt(`term.flush()`, "")
	prompt(`term.read(timeout=0)`, `b""`)
	// Stop ends an input, not the console
	go func() {
		for !h.Running() {
			time.Sleep(time.Millisecond)
		}
		h.Stop()
	}()
	if err := h.Prompt(`term.expect("never")`, ""); err != ErrStopped {
		t.Errorf("stopped: %v", err)
	}
	h.text(Result)
	prompt(`term.send("AT\r")`, "")
	prompt(`term.expect("OK").match`, `"OK"`)

	console := h.dev.readers[0]
	if len(h.dev.readers) != 2 || console.closed {
		t.Errorf("%d readers, the console's closed %v", len(h.dev.readers), console.closed)
	}
	h.Close()
	if !console.closed {
		t.Error("the console's reader was left open")
	}
	if err := h.Prompt("1", ""); err != ErrStopped {
		t.Errorf("after Close: %v", err)
	}
}

func TestComplete(t *testing.T) {
	for src, want := range map[string]bool{
		"":                              true,
		"x = 1":                         true,
		"print('a:')":                   true,
		"if x:":                         false,
		"if x:\n    y()":                false,
		"if x:\n    y()\n":              true,
		"if x:\n    y()\nelse:":         false,
		"def f():\n    return 1\n    ":  true,
		"if x:\n    y()\nz()":           true,
		"while True: pass":              false,
		"while True: pass\n":            true,
		"f(1,":                          false,
		"f(1,\n  2)":                    true,
		"x = [\n":                       false,
		"x = {'(': 1}":                  true,
		"x = 1 # (":                     true,
		"x = '''abc\n":                  false,
		"x = '''abc\n(\n'''":            true,
		`x = """a\"""`:                  false,
		"x = 'abc":                      true, // an error, not more input
		`x = 'it\'s ('`:                 true,
		"x = 1 + \\":                    false,
		"x = 1 + \\\n2":                 true,
		"x)":                            true,
		"iffy = 1":                      true,
		"def f(a,\n      b):\n    pass": false,
		"if x:\r\n    y()\r\n":          true,
	} {
		if got := Complete(src); got != want {
			t.Errorf("Complete(%q) = %v", src, got)
		}
	}
}

func TestErrors(t *testing.T) {
	for _, c := range []struct {
		name, src string
		line      int
		contains  []string
	}{
		{"runtime", "def f():\n    return 1 // 0\n\nf()\n", 2, []string{"Traceback", "a.star:4:2: in <toplevel>", "in f", "division by zero"}},
		{"builtin", "x = 1\n\nterm.send('FAIL')\n", 3, []string{"Error in term.send: not connected"}},
		{"argument", "\nterm.expect()\n", 2, []string{"Error in term.expect: missing argument for pattern"}},
		{"syntax", "x = 1\ny = = 2\n", 2, []string{"a.star:2:5"}},
		{"name", "x = 1\n\nprint(nope)\n", 3, []string{"undefined: nope"}},
		{"bad line state", "term.dtr('off')", 1, []string{"want True or False"}},
		{"bad byte", "term.send_bytes([1, 256])", 1, []string{"item 1 is 256"}},
		{"bad regex", "term.regex('(')", 1, []string{"missing closing )"}},
		{"empty pattern", "term.expect('')", 1, []string{"empty pattern"}},
		{"bad timeout", "term.expect('a', timeout=-1)", 1, []string{"not a valid number of seconds"}},
		{"no break", "term.send_break(0)", 1, []string{"Error in term.send_break: ms is 0, want 1 to 60000"}},
		{"long break", "term.send_break(60001)", 1, []string{"ms is 60001, want 1 to 60000"}},
		{"bad baud rate", "term.set_baud(0)", 1, []string{"Error in term.set_baud: 0 is not a baud rate"}},
		{"read nothing", "term.read(max=0)", 1, []string{"max is 0, want 1 to 1048576"}},
		{"bad polynomial", "crc16('x', poly=0x10000)", 1, []string{"must be from 0 to 0xFFFF"}},
		{"bad hex", "unhex('1B 5G')", 1, []string{`Error in unhex: "5G" is not hex`}},
		{"bad time code", "time.strftime('%q')", 1, []string{"unknown format code %q"}},
		{"half a time code", "time.strftime('%Y%')", 1, []string{"format ends in a lone %"}},
		{"bad time", "time.strftime('%Y', 'noon')", 1, []string{`"noon" is not a time in seconds`}},
		{"no such time", "time.strftime('%Y', float('nan'))", 1, []string{"nan is not a time in seconds"}},
		{"recursion", "def f(): f()\nf()", 1, []string{"overflow", "more calls"}},
		{"sandbox", "load('x.star', 'y')", 1, []string{"load"}},
		{"no files", "open('x')", 1, []string{"undefined: open"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness()
			if h.Run("a.star", c.src, "") == nil {
				t.Fatal("no error")
			}
			if len(h.out) != 1 {
				t.Fatalf("output %q", h.out)
			}
			l := h.out[0]
			if l.Kind != Error || l.File != "a.star" || l.Line != c.line {
				t.Errorf("got kind %d at %s:%d, want line %d", l.Kind, l.File, l.Line, c.line)
			}
			for _, s := range c.contains {
				if !strings.Contains(l.Text, s) {
					t.Errorf("message lacks %q:\n%s", s, l.Text)
				}
			}
		})
	}
}

func TestHelpers(t *testing.T) {
	script(t, `
print(hex("\x1b["), hex(b"\x00\xff"), hex([1, 2]), repr(hex("")))
print([unhex(s) for s in ["1b 5b", "0x1B,0x5b", "1b5B:7", "1B-5b;7h", ""]])
print(crc16("123456789") == 0x31C3, crc16("123456789", init=0xFFFF) == 0x29B1)
print(crc32(b"123456789") == 0xCBF43926, checksum([255, 3]))
a = time.monotonic(); time.sleep(0.01)
print(time.monotonic() > a, time.now() > 1.6e9)
print(time.strftime("%Y%%", 86400 * 370), len(time.strftime()), time.strftime("%f", 1.5))
`, `1B 5B 00 FF 01 02 ""
[b"\x1b[", b"\x1b[", b"\x1b[\a", b"\x1b[\a", b""]
True True
True 2
True True
1971% 19 500000`)
	for _, bad := range []string{"abc", "zz"} {
		if newHarness().Run("t", "unhex('"+bad+"')", "") == nil {
			t.Errorf("unhex(%q) succeeded", bad)
		}
	}
}

func TestHelp(t *testing.T) {
	h := newHarness()
	if err := h.Run("t", "help()", ""); err != nil {
		t.Fatal(err)
	}
	all := h.text(Print)
	for _, d := range Methods() {
		if d.Doc == "" || strings.Contains(d.Doc, "\n") || !strings.HasPrefix(d.Signature, d.Name+"(") {
			t.Errorf("bad entry %+v", d)
		}
		if !strings.Contains(all, d.Signature) || !strings.Contains(all, d.Doc) {
			t.Errorf("help() lacks %s", d.Name)
		}
	}
	h.Run("t", "help(term)", "")
	if s := h.text(Print); !strings.Contains(s, "term.send(data)") || strings.Contains(s, "crc16(") {
		t.Errorf("help(term) = %q", s)
	}
	h.Run("t", "help(term.send)", "")
	if s := h.text(Print); !strings.HasPrefix(s, "term.send(data)\n") || strings.Contains(s, "send_line(") {
		t.Errorf("help(term.send) = %q", s)
	}
}

func TestHelpItem(t *testing.T) {
	for src, want := range map[string]string{
		`help("term.send")`: "term.send(data)\n    Send a string (as UTF-8) or bytes exactly as given.",
		"def f():\n    \"\"\" Say hello. \"\"\"\nhelp(f)": "f\n    Say hello.",
		"def f(): pass\nhelp(f)":                          "f is a function defined by the script.",
		`help(5)`:                                         "A value of type int.",
		`help("nope")`:                                    "No help for nope.",
	} {
		script(t, src, want)
	}
	h := newHarness()
	h.Run("t", "help(math)", "")
	if s := h.text(Print); !strings.HasPrefix(s, "math contains: acos, ") || !strings.Contains(s, ", sqrt, ") {
		t.Errorf("help(math) = %q", s)
	}
}

// TestRegexValue uses a regex as a value. As a key it stands for itself only,
// not for others with the same pattern.
func TestRegexValue(t *testing.T) {
	script(t, `
r = term.regex(r'a\d"')
print(r, type(r), bool(r))
d = {r: "found"}
print(d[r], term.regex(r'a\d"') in d)
`, `term.regex("a\\d\"") regex True
found False`)
}

func TestFilePaths(t *testing.T) {
	h := newHarness()
	dir := t.TempDir()
	abs := filepath.Join(t.TempDir(), "abs.bin")
	src := "term.send_file('sub/a.bin')\n" +
		"print(term.receive_file('../b.bin', protocol='ZMODEM'))\n" +
		"term.send_file(r'" + abs + "', 'ymodem')\n"
	if err := h.Run("t", src, dir); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"send xmodem " + filepath.Join(dir, "sub", "a.bin"),
		"receive zmodem " + filepath.Join(filepath.Dir(dir), "b.bin"),
		"send ymodem " + abs,
	}
	if !slices.Equal(h.dev.calls, want) {
		t.Errorf("calls %q, want %q", h.dev.calls, want)
	}
	if got, want := h.text(Print), "["+strconv.Quote(filepath.Join(filepath.Dir(dir), "b.bin")+" (1)")+"]"; got != want {
		t.Errorf("receive_file returned %s, want %s", got, want)
	}
}
