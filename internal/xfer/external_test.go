package xfer

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// toolsEnv names a folder that holds the programs rz and sz. If it is set,
// the tests in this file run them against us over pipes, in real time:
//
//	BAUDERICK_ZMODEM_TOOLS=/usr/bin go test -run TestTools ./internal/xfer
const toolsEnv = "BAUDERICK_ZMODEM_TOOLS"

// toolsFolder returns the folder with the programs, or skips the test.
func toolsFolder(t *testing.T) string {
	t.Helper()
	folder := os.Getenv(toolsEnv)
	if folder == "" {
		t.Skip(toolsEnv + " is not set")
	}
	return folder
}

// child is a Link to a program's standard input and output.
type child struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *pipe
	stderr bytes.Buffer
	ended  chan struct{} // its output has ended

	rng   *rand.Rand // damages what we send, if set
	every int
}

func (c *child) Read(b []byte, timeout time.Duration) (int, error) { return c.out.read(b, timeout) }

func (c *child) Write(b []byte) (int, error) {
	if c.rng != nil {
		b = bytes.Clone(b)
		for i := range b {
			if c.rng.Intn(c.every) == 0 {
				b[i] ^= byte(1 + c.rng.Intn(255))
			}
		}
	}
	return c.in.Write(b)
}

func startChild(t *testing.T, dir string, every int, prog string, args ...string) *child {
	t.Helper()
	folder := toolsFolder(t)
	if runtime.GOOS == "windows" {
		prog += ".exe"
	}
	c := &child{cmd: exec.Command(filepath.Join(folder, prog), args...), ended: make(chan struct{})}
	c.out = &pipe{notify: make(chan struct{}, 1), every: every}
	if every > 0 {
		c.rng, c.every = rand.New(rand.NewSource(1)), every
		c.out.rng = rand.New(rand.NewSource(2))
	}
	c.cmd.Dir, c.cmd.Stderr = dir, &c.stderr
	var err error
	if c.in, err = c.cmd.StdinPipe(); err != nil {
		t.Fatal(err)
	}
	out, err := c.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() {
		defer close(c.ended)
		buf := make([]byte, 4096)
		for {
			n, err := out.Read(buf)
			if n > 0 {
				c.out.write(buf[:n])
			}
			if err != nil {
				return
			}
		}
	}()
	return c
}

// wait waits for the program to end and returns how it did.
func (c *child) wait(t *testing.T) error {
	t.Helper()
	timer := time.AfterFunc(60*time.Second, func() { c.cmd.Process.Kill() })
	defer timer.Stop()
	<-c.ended
	return c.cmd.Wait()
}

func (c *child) log(t *testing.T) {
	s := strings.ReplaceAll(c.stderr.String(), "\r", "\n")
	if len(s) > 4000 {
		s = s[:2000] + "\n...\n" + s[len(s)-2000:]
	}
	t.Logf("%s says:\n%s", filepath.Base(c.cmd.Path), s)
}

// toolData mixes every byte value, long runs and text, and has a length that
// leaves a remainder in every block size.
func toolData(n int) []byte {
	b := randomBytes(n, 42)
	for i := n / 3; i < n/2; i++ {
		b[i] = byte(i / 700)
	}
	return b
}

func TestToolsReceives(t *testing.T) {
	toolsFolder(t)
	for _, c := range []struct {
		name  string
		proto Protocol
		args  []string
		every int
	}{
		{"rx", XModem, []string{"-X", "out.bin"}, 0},
		{"rx -c", XModemCRC, []string{"-X", "-c", "out.bin"}, 0},
		{"rx, asked for CRC", XModemCRC, []string{"-X", "out.bin"}, 0},
		{"rx -c, 1K", XModem1K, []string{"-X", "-c", "out.bin"}, 0},
		{"rx, 1K", XModem1K, []string{"-X", "out.bin"}, 0},
		{"rx -c, noisy", XModem1K, []string{"-X", "-c", "out.bin"}, 20000},
		{"rb", YModem, []string{"-g"}, 0},
		{"rb, noisy", YModem, []string{"-g"}, 20000},
		{"rz", ZModem, nil, 0},
		{"rz -e", ZModem, []string{"-e"}, 0},
		{"rz -A", ZModem, []string{"-A", "2048"}, 0},
		{"rz, noisy", ZModem, nil, 20000},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			files := map[string][]byte{"one.bin": toolData(300_001)}
			names := []string{"one.bin"}
			if c.proto >= YModem {
				files["empty"], files["Two Words.TXT"] = nil, toolData(2048)
				names = append(names, "empty", "Two Words.TXT")
			}
			var paths []string
			for _, n := range names {
				paths = append(paths, writeFile(t, n, files[n]))
			}
			dir := t.TempDir()
			ch := startChild(t, dir, c.every, "rz", c.args...)
			start := time.Now()
			var errs int
			err := Send(context.Background(), ch, c.proto, paths, func(p Progress) { errs = p.Errors })
			ch.in.Close()
			cerr := ch.wait(t)
			if err != nil || cerr != nil {
				t.Errorf("Send: %v; the program: %v", err, cerr)
				ch.log(t)
			}
			t.Logf("%v, %d retries, leftover %q", time.Since(start).Round(time.Millisecond), errs, ch.out.buf)
			for _, n := range names {
				path := filepath.Join(dir, n)
				if c.proto <= XModem1K {
					path = filepath.Join(dir, "out.bin")
				}
				checkFile(t, c.proto, path, files[n])
			}
		})
	}
}

func TestToolsSends(t *testing.T) {
	toolsFolder(t)
	for _, c := range []struct {
		name  string
		proto Protocol
		args  []string
		every int
	}{
		{"sx to checksum", XModem, []string{"-X"}, 0},
		{"sx to CRC", XModemCRC, []string{"-X"}, 0},
		{"sx -k", XModem1K, []string{"-X", "-k"}, 0},
		{"sx -k, noisy", XModem1K, []string{"-X", "-k"}, 20000},
		{"sb", YModem, []string{"-g"}, 0},
		{"sb -k", YModem, []string{"-g", "-k"}, 0},
		{"sb -k, noisy", YModem, []string{"-g", "-k"}, 20000},
		{"sz", ZModem, nil, 0},
		{"sz -e", ZModem, []string{"-e"}, 0},
		{"sz -o", ZModem, []string{"-o"}, 0},
		{"sz -w", ZModem, []string{"-w", "8192"}, 0},
		{"sz -8", ZModem, []string{"--start-8k"}, 0},
		{"sz -l", ZModem, []string{"-l", "512"}, 0},
		{"sz, noisy", ZModem, nil, 20000},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			src := t.TempDir()
			names := []string{"one.bin"}
			want := [][]byte{toolData(300_001)}
			if c.proto >= YModem {
				names = append(names, "empty", "Two Words.TXT")
				want = append(want, nil, toolData(2048))
			}
			for i, n := range names {
				if err := os.WriteFile(filepath.Join(src, n), want[i], 0o666); err != nil {
					t.Fatal(err)
				}
				setTime(t, filepath.Join(src, n), 1_000_000_000)
			}
			ch := startChild(t, src, c.every, "sz", append(c.args, names...)...)
			start := time.Now()
			var errs int
			paths, err := Receive(context.Background(), ch, c.proto, t.TempDir(), "out.bin", func(p Progress) { errs = p.Errors })
			ch.in.Close()
			cerr := ch.wait(t)
			if err != nil || cerr != nil {
				ch.log(t)
				t.Fatalf("Receive: %v; the program: %v", err, cerr)
			}
			t.Logf("%v, %d retries, leftover %q", time.Since(start).Round(time.Millisecond), errs, ch.out.buf)
			checkTransfer(t, c.proto, result{paths: paths}, want...)
			if c.proto >= YModem {
				for i, p := range paths {
					if filepath.Base(p) != names[i] {
						t.Errorf("%s arrived as %s", names[i], p)
					}
					fi, err := os.Stat(p)
					if err != nil {
						t.Fatal(err)
					}
					// Some C libraries on Windows are an hour out in summer.
					if off := fi.ModTime().Unix() - 1_000_000_000; off != 0 && (runtime.GOOS != "windows" || off != 3600 && off != -3600) {
						t.Errorf("%s: the time is off by %d s", p, off)
					}
				}
			}
		})
	}
}

// TestToolsSkips sends a file that is there already, which rz refuses.
func TestToolsSkips(t *testing.T) {
	toolsFolder(t)
	t.Parallel()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "fw.bin"), []byte("old"), 0o666)
	ch := startChild(t, dir, 0, "rz")
	err := Send(context.Background(), ch, ZModem, []string{writeFile(t, "fw.bin", []byte("new")), writeFile(t, "b", []byte("b"))}, nil)
	ch.in.Close()
	if cerr := ch.wait(t); cerr != nil {
		t.Errorf("the program: %v", cerr)
		ch.log(t)
	}
	if err == nil || !strings.Contains(err.Error(), "skipped fw.bin") {
		t.Errorf("Send: %v", err)
	}
	for name, want := range map[string]string{"fw.bin": "old", "b": "b"} {
		if got, _ := os.ReadFile(filepath.Join(dir, name)); string(got) != want {
			t.Errorf("%s holds %q", name, got)
		}
	}
}

// TestToolsCancel cancels on our side and expects the program to stop.
func TestToolsCancel(t *testing.T) {
	toolsFolder(t)
	for _, p := range allProtocols {
		for _, send := range []bool{true, false} {
			t.Run(fmt.Sprintf("%v/send=%v", p, send), func(t *testing.T) {
				t.Parallel()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				progress := func(p Progress) {
					if p.Done > 100_000 {
						cancel()
					}
				}
				flag := map[Protocol]string{XModem: "-X", XModemCRC: "-X", XModem1K: "-X", YModem: "-g", ZModem: "-Z"}[p]
				dir := t.TempDir()
				path := writeFile(t, "big.bin", toolData(3_000_000))
				var ch *child
				var err error
				if send {
					args := []string{flag}
					if p <= XModem1K {
						args = append(args, "out.bin")
					}
					ch = startChild(t, dir, 0, "rz", args...)
					err = Send(ctx, ch, p, []string{path}, progress)
				} else {
					ch = startChild(t, filepath.Dir(path), 0, "sz", flag, "big.bin")
					_, err = Receive(ctx, ch, p, dir, "out.bin", progress)
				}
				if err != ErrCancelled {
					t.Errorf("got %v", err)
				}
				start := time.Now()
				if cerr := ch.wait(t); cerr == nil {
					t.Error("the program thinks that all went well")
				}
				if d := time.Since(start); d > 5*time.Second {
					t.Errorf("it took %v to stop", d)
					ch.log(t)
				}
				if left, _ := os.ReadDir(dir); len(left) != 0 {
					t.Errorf("left %v", left)
				}
			})
		}
	}
}
