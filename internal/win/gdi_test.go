//go:build windows

package win

import "testing"

func TestBGR(t *testing.T) {
	if c := BGR(0x123456); c != 0x563412 {
		t.Errorf("%06x", c)
	}
	if c := BGR(BGR(0xabcdef)); c != 0xabcdef {
		t.Errorf("there and back: %06x", c)
	}
}

func TestMix(t *testing.T) {
	for _, c := range []struct {
		a, b uint32
		t    float64
		want uint32
	}{
		{0x102030, 0xffeedd, 0, 0x102030},
		{0x102030, 0xffeedd, 1, 0xffeedd},
		{0x000000, 0xff8040, 0.5, 0x804020},
		{0xff0000, 0x0000ff, 0.2, 0xcc0033}, // no part runs over into the next
	} {
		if got := Mix(c.a, c.b, c.t); got != c.want {
			t.Errorf("%06x and %06x at %v: %06x, want %06x", c.a, c.b, c.t, got, c.want)
		}
	}
}
