//go:build windows

// Command bauderick is a serial terminal for hardware developers. The name shown
// to the user comes from internal/appinfo.
//
// Build it as a window program:
//
//	go build -trimpath -ldflags "-H windowsgui -s -w" -o bauderick.exe ./cmd/bauderick
//
// The .syso files next to this one hold the manifest and icon; tools/mkres
// makes them.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"bauderick/internal/appinfo"
	"bauderick/internal/gui"
	"bauderick/internal/win"
)

func main() {
	opt, usage := parse(os.Args[1:])
	if usage != "" {
		if win.Redirected(os.Stderr) {
			fmt.Fprintln(os.Stderr, usage)
		} else {
			win.MessageBox(0, usage, appinfo.DisplayName, win.MB_OK|win.MB_ICONINFORMATION)
		}
		os.Exit(2)
	}
	if win.Redirected(os.Stdout) {
		opt.Stdout = os.Stdout
	}
	if win.Redirected(os.Stderr) {
		opt.Stderr = os.Stderr
	}
	os.Exit(gui.Run(opt))
}

// parse reads the command line. usage is empty, or what to tell the user
// instead of starting.
func parse(args []string) (opt gui.Options, usage string) {
	fs := flag.NewFlagSet(appinfo.Name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	opt.Flags(fs)
	err := fs.Parse(args)
	switch {
	case err != nil:
	case fs.NArg() > 0:
		err = errors.New("unexpected argument: " + fs.Arg(0))
	case opt.Exit && opt.Script == "":
		err = errors.New("-exit needs -script")
	case opt.Script != "" && opt.Profile == "" && !opt.Demo:
		err = errors.New("-script needs -profile or -demo")
	case opt.Script != "":
		opt.Script, err = filepath.Abs(opt.Script)
	}
	if err == nil {
		return opt, ""
	}
	var b strings.Builder
	if err != flag.ErrHelp {
		b.WriteString(err.Error() + "\n\n")
	}
	b.WriteString("Options:\n")
	fs.SetOutput(&b)
	fs.PrintDefaults()
	return opt, b.String()
}
