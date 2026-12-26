package xfer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
)

// record runs both sides to completion and returns the progress of each.
func record(t *testing.T, p Protocol, paths []string) (r result, sent, received []Progress) {
	t.Helper()
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		a, b := newLink(0, 0)
		done := make(chan struct{})
		go func() {
			defer close(done)
			r.paths, r.recvErr = Receive(context.Background(), b, p, dir, "out.bin", func(pr Progress) { received = append(received, pr) })
		}()
		r.sendErr = Send(context.Background(), a, p, paths, func(pr Progress) { sent = append(sent, pr) })
		<-done
	})
	if r.sendErr != nil || r.recvErr != nil || len(r.paths) != len(paths) {
		t.Fatalf("send: %v; receive: %v; files: %q", r.sendErr, r.recvErr, r.paths)
	}
	return r, sent, received
}

// checkFinal checks the last update of each file, given the sizes and names
// of the files, and that the updates of one file precede those of the next.
func checkFinal(t *testing.T, got []Progress, names []string, sizes []int64) {
	t.Helper()
	var final []Progress
	for _, pr := range got {
		if pr.File == "" { // nothing has begun
			continue
		}
		n := len(final)
		if n > 0 && final[n-1].Index == pr.Index {
			final[n-1] = pr
			continue
		}
		if pr.Index != n {
			t.Fatalf("file %d follows %d files: %+v", pr.Index, n, pr)
		}
		if pr.Done != 0 || pr.Status == "done" {
			t.Errorf("first progress of file %d: %+v", n, pr)
		}
		final = append(final, pr)
	}
	if len(final) != len(sizes) {
		t.Fatalf("progress of %d files, want %d", len(final), len(sizes))
	}
	for i, pr := range final {
		if pr.File != names[i] || pr.Done != sizes[i] || pr.Total >= 0 && pr.Total != pr.Done || pr.Status != "done" {
			t.Errorf("final progress %+v, want %d bytes of %s done", pr, sizes[i], names[i])
		}
	}
}

// TestFinalProgress checks that the end of every file is reported, however
// little time has passed since the update before.
func TestFinalProgress(t *testing.T) {
	batches := [][]int{{14592}, {5000}, {1}, {0}, {14592, 0, 5000, 1}}
	for _, p := range allProtocols {
		for _, sizes := range batches {
			if len(sizes) > 1 && p < YModem {
				continue
			}
			t.Run(fmt.Sprintf("%v/%v", p, sizes), func(t *testing.T) {
				var paths, names []string
				var want []int64
				for i, n := range sizes {
					names = append(names, fmt.Sprintf("file%d.bin", i))
					paths = append(paths, writeFile(t, names[i], randomBytes(n, 1)))
					want = append(want, int64(n))
				}
				r, sent, received := record(t, p, paths)
				t.Run("send", func(t *testing.T) {
					checkFinal(t, sent, names, want)
					if last := sent[len(sent)-1]; last.Count != len(sizes) || last.Total != want[len(want)-1] {
						t.Errorf("final progress %+v", last)
					}
				})
				t.Run("receive", func(t *testing.T) {
					for i, path := range r.paths { // with the padding of XMODEM
						fi, err := os.Stat(path)
						if err != nil {
							t.Fatal(err)
						}
						names[i], want[i] = filepath.Base(path), fi.Size()
					}
					checkFinal(t, received, names, want)
				})
			})
		}
	}
}

// TestFailedProgress checks that a transfer that fails reports how far it got
// and does not claim to be done.
func TestFailedProgress(t *testing.T) {
	broken := errors.New("unplugged")
	for _, p := range allProtocols {
		for _, want := range []string{"cancelled", "failed"} {
			run(t, fmt.Sprintf("%v/%s", p, want), func(t *testing.T) {
				path := writeFile(t, "x", randomBytes(500_000, 1))
				for _, send := range []bool{true, false} {
					a, b := newLink(0, 0)
					ctx, cancel := context.WithCancel(context.Background())
					l := &breakLink{Link: a}
					if !send {
						l.Link = b
					}
					var last Progress
					stop := func(pr Progress) {
						if last = pr; pr.Done > 0 && want == "failed" {
							l.err = broken
						} else if pr.Done > 0 {
							cancel()
						}
					}
					octx, ocancel := context.WithCancel(context.Background())
					other := make(chan struct{})
					dir := t.TempDir()
					var err error
					if send {
						go func() { defer close(other); Receive(octx, b, p, dir, "x", nil) }()
						err = Send(ctx, l, p, []string{path}, stop)
					} else {
						go func() { defer close(other); Send(octx, a, p, []string{path}, nil) }()
						_, err = Receive(ctx, l, p, dir, "x", stop)
					}
					cancel()
					ocancel()
					<-other
					if err == nil || last.Status != want || last.Done <= 0 || last.Done >= 500_000 {
						t.Errorf("send %v: %v, final progress %+v", send, err, last)
					}
				}
			})
		}
	}
}

// breakLink fails once err is set, which its user does between calls.
type breakLink struct {
	Link
	err error
}

func (l *breakLink) Write(p []byte) (int, error) {
	if l.err != nil {
		return 0, l.err
	}
	return l.Link.Write(p)
}
