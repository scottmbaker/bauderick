package term

import (
	"bytes"
	"fmt"
	"slices"
	"testing"
)

// BenchmarkWrite measures the throughput of output of several kinds. The
// blocks are about the size of a read from a fast port.
func BenchmarkWrite(b *testing.B) {
	dense := "\x1b[1;32mfile\x1b[0m\x1b[38;5;208m:\x1b[m\x1b[36m12\x1b[0m \x1b[38;2;10;200;30mint\x1b[39m " +
		"\x1b[4mmain\x1b[24m(\x1b[7mvoid\x1b[27m)\r\n"
	for _, k := range []struct {
		name string
		line []byte
	}{
		{"log", []byte("[   12.345678] usb 1-1.2: new high-speed USB device number 5 using xhci_hcd\r\n")},
		{"long", append(bytes.Repeat([]byte("0123456789abcdef"), 25), "\r\n"...)},
		{"sgr", []byte(dense)},
		{"utf8", []byte("│ température │ 21,5 °C │ ████████░░░░ │ 漢字 │\r\n")},
	} {
		b.Run(k.name, func(b *testing.B) {
			var block []byte
			for len(block) < 4096 {
				block = append(block, k.line...)
			}
			tm := New(80, 24, DefaultOptions())
			for i := 0; i < 300; i++ {
				tm.Write(block) // fill the scrollback
			}
			b.SetBytes(int64(len(block)))
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				tm.Write(block)
			}
		})
	}
}

// sixelBody is the sixel data of a w by h picture in 16 colours, with runs of
// many lengths, and every colour in every band.
func sixelBody(w, h int) []byte {
	var b []byte
	for y := 0; y < h; y += 6 {
		for c := 0; c < 16; c++ {
			b = fmt.Appendf(b, "#%d", c)
			for x := 0; x < w; {
				n := min(1+(x*7+y+c*13)%37, w-x)
				bits := byte(x*31+y*17+c*29) & 63 & byte(1<<(c%6)|1<<((c+x)%6))
				b = fmt.Appendf(b, "!%d%c", n, '?'+bits)
				x += n
			}
			b = append(b, '$')
		}
		b = append(b, '-')
	}
	return b
}

// BenchmarkSixel measures large images that arrive at once, in blocks as from
// a network, and in blocks with the screen looked at after each, which is far
// more often than a window does it.
func BenchmarkSixel(b *testing.B) {
	for _, size := range []int{1024, 4096} {
		data := fmt.Appendf(nil, "\x1bPq\"1;1;%d;%d%s\x1b\\", size, size, sixelBody(size, size))
		for _, k := range []struct {
			name  string
			block int
			look  bool
		}{
			{"whole", len(data), false}, {"blocks", 4096, false}, {"looked at", 4096, true},
		} {
			b.Run(fmt.Sprintf("%d/%s", size, k.name), func(b *testing.B) {
				tm := New(200, 50, DefaultOptions())
				b.SetBytes(int64(len(data)))
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					tm.Write([]byte("\x1b[H"))
					for p := range slices.Chunk(data, k.block) {
						tm.Write(p)
						for y := 0; k.look && y < 50; y++ {
							tm.Line(y)
						}
					}
				}
			})
		}
	}
}
