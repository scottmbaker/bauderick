//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"bauderick/internal/gui"
	"bauderick/internal/serial"
)

// asProgram makes the test program behave as bauderick itself.
const asProgram = "BAUDERICK_TEST_MAIN"

func TestMain(m *testing.M) {
	os.Setenv(serial.NoSerialEnv, "1")
	if os.Getenv(asProgram) != "" {
		main()
	}
	os.Exit(m.Run())
}

func TestParse(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(t.TempDir(), "x.star")
	for _, c := range []struct {
		args string // separated by blanks
		want gui.Options
	}{
		{"", gui.Options{}},
		{"-demo", gui.Options{Demo: true}},
		{"-profile Board -config D:/cfg", gui.Options{Profile: "Board", ConfigDir: "D:/cfg"}},
		{"--profile=Board", gui.Options{Profile: "Board"}},
		{"-demo -script sub/x.star", gui.Options{Demo: true, Script: filepath.Join(dir, "sub", "x.star")}},
		{"-script " + abs + " -exit -profile Board", gui.Options{Profile: "Board", Script: abs, Exit: true}},
	} {
		if got, usage := parse(strings.Fields(c.args)); got != c.want || usage != "" {
			t.Errorf("%q: %+v %q, want %+v", c.args, got, usage, c.want)
		}
	}
}

func TestUsageErrors(t *testing.T) {
	for args, want := range map[string]string{
		"-h":                       "Options:\n",
		"-nope":                    "flag provided but not defined: -nope\n\nOptions:\n",
		"-profile":                 "flag needs an argument: -profile\n\nOptions:\n",
		"-demo x.star":             "unexpected argument: x.star\n\nOptions:\n",
		"-exit":                    "-exit needs -script\n\nOptions:\n",
		"-exit -demo":              "-exit needs -script\n\nOptions:\n",
		"-script x.star":           "-script needs -profile or -demo\n\nOptions:\n",
		"-script x.star -exit":     "-script needs -profile or -demo\n\nOptions:\n",
		"-script x.star -config .": "-script needs -profile or -demo\n\nOptions:\n",
	} {
		_, usage := parse(strings.Fields(args))
		if !strings.HasPrefix(usage, want) {
			t.Errorf("%q: %q, want %q", args, usage, want)
		}
		for _, option := range []string{"-config", "-demo", "-exit", "-profile", "-script"} {
			if !strings.Contains(usage, "\n  "+option) {
				t.Errorf("%q: the usage lacks %s", args, option)
			}
		}
	}
}

// TestUsageExit runs the program with a wrong command line. As its standard
// error is a pipe, the message goes there and no box waits for an answer.
func TestUsageExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-demo", "-exit")
	cmd.Env = append(os.Environ(), asProgram+"=1")
	var errout bytes.Buffer
	cmd.Stderr = &errout
	var exit *exec.ExitError
	if err := cmd.Run(); !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Errorf("ended with %v, want exit code 2", err)
	}
	if !strings.HasPrefix(errout.String(), "-exit needs -script") {
		t.Errorf("standard error: %q", errout.String())
	}
}

// TestDocumented compares the options with those in docs/command-line.md.
func TestDocumented(t *testing.T) {
	doc, err := os.ReadFile("../../docs/command-line.md")
	if err != nil {
		t.Fatal(err)
	}
	names := func(pattern, s string) (out []string) {
		for _, m := range regexp.MustCompile(pattern).FindAllStringSubmatch(s, -1) {
			out = append(out, m[1])
		}
		slices.Sort(out)
		return out
	}
	_, usage := parse([]string{"-h"})
	got, want := names("(?m)^\\| `-(\\w+)", string(doc)), names(`(?m)^  -(\w+)`, usage)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("docs/command-line.md describes the options %q, the program has %q", got, want)
	}
}
