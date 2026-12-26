package conn

import (
	"bytes"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"

	"bauderick/internal/appinfo"
	"bauderick/internal/serial"
)

// demo is a pretend device for trying the terminal without hardware. It
// echoes what is typed, runs a few commands that exercise the emulator,
// and behaves like a loopback plug: CTS follows RTS, DSR and DCD follow DTR.
type demo struct {
	mu       sync.Mutex
	cond     *sync.Cond
	buf      []byte
	closed   bool
	line     []byte
	cr       bool // the last byte written was a CR
	dtr, rts bool
	brk      uint32
}

// The size in pixels of the test card in the banner.
const demoCardW, demoCardH = 420, 160

func newDemo(dtr, rts bool) *demo {
	d := &demo{dtr: dtr, rts: rts}
	d.cond = sync.NewCond(&d.mu)
	d.emit(demoBanner())
	d.emit(TestCardSixel(demoCardW, demoCardH))
	d.emit([]byte("\r\n\r\nType \x1b[1mhelp\x1b[0m for the demo commands.\r\n"))
	d.prompt()
	return d
}

func (d *demo) String() string { return "demo" }

func (d *demo) emit(b []byte) {
	d.mu.Lock()
	d.buf = append(d.buf, b...)
	d.mu.Unlock()
	d.cond.Broadcast()
}

func (d *demo) prompt() { d.emit([]byte("\x1b[32mdemo>\x1b[0m ")) }

func (d *demo) Read(p []byte) (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for len(d.buf) == 0 && !d.closed {
		d.cond.Wait()
	}
	if d.closed {
		return 0, ErrClosed
	}
	n := copy(p, d.buf)
	d.buf = d.buf[n:]
	return n, nil
}

func (d *demo) Close() error {
	d.mu.Lock()
	d.closed = true
	d.mu.Unlock()
	d.cond.Broadcast()
	return nil
}

func (d *demo) Write(p []byte) (int, error) {
	for _, b := range p {
		wasCR := d.cr
		d.cr = b == '\r'
		switch {
		case b == '\n' && wasCR: // CR LF is one line end
		case b == '\r' || b == '\n':
			d.emit([]byte("\r\n"))
			cmd := strings.TrimSpace(string(d.line))
			d.line = d.line[:0]
			d.run(cmd)
			d.prompt()
		case b == 0x08 || b == 0x7f:
			if len(d.line) > 0 {
				d.line = d.line[:len(d.line)-1]
				d.emit([]byte("\b \b"))
			}
		case b == 0x03:
			d.line = d.line[:0]
			d.emit([]byte("^C\r\n"))
			d.prompt()
		case b >= 0x20:
			d.line = append(d.line, b)
			d.emit([]byte{b})
		}
	}
	return len(p), nil
}

func (d *demo) run(cmd string) {
	name, arg, _ := strings.Cut(cmd, " ")
	switch name {
	case "":
	case "help":
		d.emit([]byte("  banner      colours, attributes, line drawing and a sixel image\r\n" +
			"  sixel [w h] a sixel test card\r\n" +
			"  lines [n]   print n numbered lines (default 200)\r\n" +
			"  bytes       every byte value 20-FF, for character set checks\r\n" +
			"  bell        ring the bell\r\n" +
			"  title text  set the window title\r\n" +
			"  clear       clear the screen\r\n"))
	case "banner":
		d.emit(demoBanner())
		d.emit(TestCardSixel(demoCardW, demoCardH))
		d.emit([]byte("\r\n"))
	case "sixel":
		w, h := demoCardW, demoCardH
		if f := strings.Fields(arg); len(f) == 2 {
			w, _ = strconv.Atoi(f[0])
			h, _ = strconv.Atoi(f[1])
		}
		if w < 6 || h < 6 || w > 2000 || h > 2000 {
			d.emit([]byte("size must be between 6 and 2000\r\n"))
			return
		}
		d.emit(TestCardSixel(w, h))
		d.emit([]byte("\r\n"))
	case "lines":
		n, err := strconv.Atoi(arg)
		if err != nil || n < 1 || n > 100000 {
			n = 200
		}
		var b bytes.Buffer
		for i := 1; i <= n; i++ {
			fmt.Fprintf(&b, "line \x1b[36m%6d\x1b[0m  the quick brown fox jumps over the lazy dog\r\n", i)
		}
		d.emit(b.Bytes())
	case "bytes":
		var b bytes.Buffer
		for hi := 2; hi < 16; hi++ {
			fmt.Fprintf(&b, "%X0  ", hi)
			for lo := 0; lo < 16; lo++ {
				if c := hi<<4 | lo; c != 0x7f {
					b.WriteByte(byte(c))
				} else {
					b.WriteByte(' ')
				}
				b.WriteByte(' ')
			}
			b.WriteString("\r\n")
		}
		d.emit(b.Bytes())
	case "bell":
		d.emit([]byte{7})
	case "title":
		d.emit([]byte("\x1b]2;" + arg + "\x07"))
	case "clear":
		d.emit([]byte("\x1b[2J\x1b[H"))
	default:
		d.emit([]byte("unknown command; try help\r\n"))
	}
}

func (d *demo) SetDTR(on bool) error { d.mu.Lock(); d.dtr = on; d.mu.Unlock(); return nil }
func (d *demo) SetRTS(on bool) error { d.mu.Lock(); d.rts = on; d.mu.Unlock(); return nil }

func (d *demo) SetBreak(on bool) error {
	if on {
		d.mu.Lock()
		d.brk++
		d.mu.Unlock()
	}
	return nil
}

func (d *demo) Signals() (serial.Signals, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return serial.Signals{CTS: d.rts, DSR: d.dtr, DCD: d.dtr}, nil
}

func (d *demo) TakeErrors() serial.Errors {
	d.mu.Lock()
	defer d.mu.Unlock()
	e := serial.Errors{Break: d.brk}
	d.brk = 0
	return e
}

func (d *demo) SetConfig(serial.Config) error { return nil }

func demoBanner() []byte {
	var b bytes.Buffer
	b.WriteString("\x1b]2;" + appinfo.DisplayName + " demo\x07")
	b.WriteString("\x1b[1;97;44m " + appinfo.DisplayName + " demo device \x1b[0m  no hardware is attached to this session\r\n\r\n")
	b.WriteString("Colours   ")
	for i := 0; i < 16; i++ {
		fmt.Fprintf(&b, "\x1b[48;5;%dm  ", i)
		if i == 7 {
			b.WriteString("\x1b[0m ")
		}
	}
	b.WriteString("\x1b[0m\r\n256       ")
	for i := 16; i < 232; i += 3 {
		fmt.Fprintf(&b, "\x1b[48;5;%dm ", i)
	}
	b.WriteString("\x1b[0m\r\nTrue      ")
	for i := 0; i < 72; i++ {
		r, g, bl := hsv(float64(i)*5, 1, 1)
		fmt.Fprintf(&b, "\x1b[48;2;%d;%d;%dm ", r, g, bl)
	}
	b.WriteString("\x1b[0m\r\nStyles    \x1b[1mbold\x1b[0m \x1b[2mfaint\x1b[0m \x1b[3mitalic\x1b[0m \x1b[4munderline\x1b[0m " +
		"\x1b[7mreverse\x1b[0m \x1b[9mstrike\x1b[0m \x1b[5mblink\x1b[0m \x1b[31mred \x1b[32mgreen \x1b[33myellow \x1b[34mblue\x1b[0m\r\n")
	b.WriteString("Lines     \x1b(0lqqqwqqqk\x1b(B  ╔═══╦═══╗  ░▒▓█▓▒░\r\n")
	b.WriteString("          \x1b(0x   x   x\x1b(B  ║   ║   ║  αβγ ≤≥≠ ±°\r\n")
	b.WriteString("          \x1b(0mqqqvqqqj\x1b(B  ╚═══╩═══╝  ← ↑ → ↓\r\n\r\n")
	b.WriteString("Sixel     ")
	return b.Bytes()
}

func hsv(h, s, v float64) (r, g, b int) {
	h = math.Mod(h, 360) / 60
	c := v * s
	x := c * (1 - math.Abs(math.Mod(h, 2)-1))
	var rf, gf, bf float64
	switch int(h) {
	case 0:
		rf, gf = c, x
	case 1:
		rf, gf = x, c
	case 2:
		gf, bf = c, x
	case 3:
		gf, bf = x, c
	case 4:
		rf, bf = x, c
	default:
		rf, bf = c, x
	}
	m := v - c
	return int((rf + m) * 255), int((gf + m) * 255), int((bf + m) * 255)
}

// TestCardSixel returns a sixel image of the given size: a colour wheel
// sweep, a grey ramp, a border and a circle, which together show up wrong
// colours, wrong aspect and clipping.
func TestCardSixel(w, h int) []byte {
	// palette: a 6x6x6 colour cube then 24 greys
	quant := func(r, g, b int) int {
		if r == g && g == b {
			return 216 + r*23/255
		}
		return (r*5+127)/255*36 + (g*5+127)/255*6 + (b*5+127)/255
	}
	pix := make([]byte, w*h)
	cx, cy := float64(w)/2, float64(h)/2
	rad := math.Min(cx, cy) * 0.8
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var r, g, b int
			switch {
			case x == 0 || y == 0 || x == w-1 || y == h-1:
				r, g, b = 255, 255, 255
			case y >= h*3/4:
				v := x * 255 / (w - 1)
				v = v / 16 * 17
				r, g, b = v, v, v
			default:
				r, g, b = hsv(float64(x)*360/float64(w), 1, 1-float64(y)/float64(h)*0.9)
			}
			if d := math.Hypot(float64(x)-cx, float64(y)-cy); math.Abs(d-rad) < 1.2 {
				r, g, b = 255, 255, 255
			}
			pix[y*w+x] = byte(quant(r, g, b))
		}
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "\x1bP0;0;0q\"1;1;%d;%d", w, h)
	for i := 0; i < 240; i++ {
		var r, g, b int
		if i < 216 {
			r, g, b = i/36*20, i/6%6*20, i%6*20
		} else {
			r = (i - 216) * 100 / 23
			g, b = r, r
		}
		fmt.Fprintf(&out, "#%d;2;%d;%d;%d", i, r, g, b)
	}
	row := make([]byte, w)
	for y0 := 0; y0 < h; y0 += 6 {
		var used [256]bool
		for y := y0; y < y0+6 && y < h; y++ {
			for x := 0; x < w; x++ {
				used[pix[y*w+x]] = true
			}
		}
		first := true
		for c := 0; c < 256; c++ {
			if !used[c] {
				continue
			}
			for x := 0; x < w; x++ {
				var bits byte
				for i := 0; i < 6 && y0+i < h; i++ {
					if pix[(y0+i)*w+x] == byte(c) {
						bits |= 1 << i
					}
				}
				row[x] = bits + '?'
			}
			if !first {
				out.WriteByte('$')
			}
			first = false
			fmt.Fprintf(&out, "#%d", c)
			// run-length encode, dropping trailing empty columns
			end := w
			for end > 0 && row[end-1] == '?' {
				end--
			}
			for x := 0; x < end; {
				n := 1
				for x+n < end && row[x+n] == row[x] {
					n++
				}
				if n > 3 {
					fmt.Fprintf(&out, "!%d%c", n, row[x])
				} else {
					for i := 0; i < n; i++ {
						out.WriteByte(row[x])
					}
				}
				x += n
			}
		}
		out.WriteByte('-')
	}
	out.WriteString("\x1b\\")
	return out.Bytes()
}
