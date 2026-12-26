//go:build windows

package win

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRedirected(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	file, err := os.Create(filepath.Join(t.TempDir(), "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	nul, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer nul.Close()
	check := func(what string, f *os.File, want bool) {
		t.Helper()
		if got := Redirected(f); got != want {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	check("pipe", w, true)
	check("file", file, true)
	check("NUL", nul, false)
	check("no stream", nil, false)
	check("handle 0", os.NewFile(0, "none"), false)
	file.Close()
	check("closed file", file, false)
}
