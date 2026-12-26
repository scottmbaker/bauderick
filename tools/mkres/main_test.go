package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// TestCommitted compares the resources that the program is built with against
// the manifest and icon in this package.
func TestCommitted(t *testing.T) {
	files := objects()
	if len(files) != 2 {
		t.Errorf("%d object files, want 2", len(files))
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join("../../cmd/bauderick", name))
		if err != nil {
			t.Error(err)
		} else if !bytes.Equal(got, want) {
			t.Errorf("%s is out of date; run: go run ./tools/mkres ./cmd/bauderick", name)
		}
	}
}
