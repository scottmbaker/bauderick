package appinfo

import (
	"os"
	"regexp"
	"testing"
)

// The VERSION file is one line, and is what the program shows.
func TestVersion(t *testing.T) {
	b, err := os.ReadFile("../../VERSION")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`^(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?)\r?\n?$`).FindSubmatch(b)
	if m == nil {
		t.Fatalf("VERSION is %q, want one line such as 0.1.0", b)
	}
	if Version != string(m[1]) {
		t.Errorf("Version is %q, but the file says %q", Version, m[1])
	}
}
