//go:build !windows

package main

import (
	"fmt"
	"os"

	"bauderick/internal/appinfo"
)

func main() {
	fmt.Fprintln(os.Stderr, appinfo.Name+": the graphical front end is only available on Windows")
	os.Exit(1)
}
