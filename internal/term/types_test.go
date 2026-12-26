package term

import (
	"reflect"
	"testing"
)

// Profiles are saved with these names, so they must not change.
func TestNames(t *testing.T) {
	names := EmulationNames()
	if want := []string{"xterm", "VT340", "VT220", "VT102", "VT100", "VT52", "ANSI"}; !reflect.DeepEqual(names, want) {
		t.Errorf("emulations %q", names)
	}
	for e := EmuXterm; e <= EmuANSI; e++ {
		if e.String() != names[e] || ParseEmulation(e.String()) != e {
			t.Errorf("emulation %d is %v, read as %v", int(e), e, ParseEmulation(e.String()))
		}
	}
	names[0] = "other"
	if EmulationNames()[0] != "xterm" || EmuXterm.String() != "xterm" {
		t.Error("the caller changed the emulations")
	}

	names = CharsetNames()
	if want := []string{"UTF-8", "CP437", "Latin-1"}; !reflect.DeepEqual(names, want) {
		t.Errorf("character sets %q", names)
	}
	for c := CharsetUTF8; c <= CharsetLatin1; c++ {
		if c.String() != names[c] || ParseCharset(c.String()) != c {
			t.Errorf("character set %d is %v, read as %v", int(c), c, ParseCharset(c.String()))
		}
	}
	names[0] = "other"
	if CharsetNames()[0] != "UTF-8" || CharsetUTF8.String() != "UTF-8" {
		t.Error("the caller changed the character sets")
	}

	for _, s := range []string{"", "?", "vt100", "other"} {
		if e, c := ParseEmulation(s), ParseCharset(s); e != EmuXterm || c != CharsetUTF8 {
			t.Errorf("%q is %v and %v", s, e, c)
		}
	}
	if e, c := Emulation(99).String(), Charset(99).String(); e != "?" || c != "?" {
		t.Errorf("out of range: %q and %q", e, c)
	}
}
