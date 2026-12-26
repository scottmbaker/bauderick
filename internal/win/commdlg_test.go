//go:build windows

package win

import (
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

func TestSplitFiles(t *testing.T) {
	for in, want := range map[string][]string{
		"":                             nil,
		`C:\logs\a.txt` + "\x00":       {`C:\logs\a.txt`},
		"C:\\logs\x00a.txt\x00b c.txt": {`C:\logs\a.txt`, `C:\logs\b c.txt`},
		"C:\\\x00a.txt\x00\u00e9.txt":  {`C:\a.txt`, "C:\\\u00e9.txt"},
	} {
		// what follows the empty name is left over from before
		buf := append(utf16Of(in), 0, 0, 'x', 0)
		if got := splitFiles(buf); !slices.Equal(got, want) {
			t.Errorf("%q gave %q, want %q", in, got, want)
		}
	}
}

// utf16Of is s without a NUL at its end; it may have them inside.
func utf16Of(s string) (out []uint16) {
	for _, r := range s {
		if r == 0 {
			out = append(out, 0)
			continue
		}
		u, _ := windows.UTF16FromString(string(r))
		out = append(out, u[:len(u)-1]...)
	}
	return out
}
