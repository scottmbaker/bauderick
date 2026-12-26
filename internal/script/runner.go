package script

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"go.starlark.net/resolve"
	"go.starlark.net/starlark"
	"go.starlark.net/syntax"
)

// Kind says what a Line of script output is.
type Kind int

const (
	Print  Kind = iota // text the script printed
	Result             // the value of an expression typed at the prompt
	Error              // a syntax or run-time error
	Info               // a note from the runner, such as "Stopped"
	Input              // console input; for hosts that echo it, never sent by a Runner
)

// Line is one piece of script output. Text may hold several lines.
type Line struct {
	Kind Kind
	Text string
	// File and Line are the script position of an error, when known. File is
	// the name given to Run, or ConsoleName. Line counts from 1.
	File string
	Line int
}

// ConsoleName is the file name reported for errors in prompt input.
const ConsoleName = "<console>"

var (
	// ErrBusy is returned when a script is started while another runs.
	ErrBusy = errors.New("a script is already running")
	// ErrStopped is returned by Run and Prompt when Stop ended the script.
	ErrStopped = errors.New("script stopped")
)

const (
	maxResult     = 10000 // longest result shown, in bytes
	maxFrames     = 20    // most backtrace frames shown
	maxSyntaxErrs = 20    // most errors shown for one source file
	// stopGrace is how long a stopped file transfer is given to clean up,
	// and callGrace the same for other calls.
	stopGrace = time.Second
	callGrace = 200 * time.Millisecond
)

// dialect turns on what standard Starlark leaves off.
var dialect = &syntax.FileOptions{
	Set:             true,
	While:           true,
	TopLevelControl: true,
	GlobalReassign:  true,
	Recursion:       true,
}

// Runner runs scripts against one device, one at a time.
type Runner struct {
	dev Device
	out func(Line)

	mu  sync.Mutex
	cur *run

	// globals are the prompt's variables; only the active run touches them.
	globals starlark.StringDict
	// console is what the prompt's inputs have not read yet, from the first
	// input until Close. Only the active run touches what is in it.
	console *input
	closed  bool
}

// NewRunner returns a Runner for dev. Output goes to out, which is called on
// the goroutine that called Run or Prompt; nil discards it.
func NewRunner(dev Device, out func(Line)) *Runner {
	if out == nil {
		out = func(Line) {}
	}
	return &Runner{dev: dev, out: out}
}

// run is the state of one Run or Prompt.
type run struct {
	dev     Device
	ctx     context.Context
	cancel  context.CancelFunc
	thread  *starlark.Thread
	in      *input
	baseDir string
	limit   atomic.Pointer[string] // which limit ended the run, if one did
	runner  *Runner
	console bool // it is a prompt input
}

// runKey is the thread-local key under which builtins find their run.
const runKey = "bauderick.run"

// Run executes a whole script in a fresh module and blocks until it ends.
// name identifies the script in messages and baseDir is the folder against
// which its relative paths resolve. Errors other than ErrBusy have already
// been reported to the output function when Run returns them.
func (r *Runner) Run(name, src, baseDir string) error {
	return r.start(name, baseDir, func(t *starlark.Thread) error {
		src := strings.TrimPrefix(src, "\ufeff") // some editors add a BOM
		f, err := dialect.Parse(name, src, 0)
		if err != nil {
			return err
		}
		guardSyntax(f)
		env := predeclared()
		prog, err := starlark.FileProgram(f, env.Has)
		if err != nil {
			return err
		}
		_, err = prog.Init(t, env)
		return err
	})
}

// Prompt executes console input. Variables persist from one call to the
// next, separately from those of Run. If src is a lone expression its value,
// unless None, is shown as a Result and stored in the variable _.
//
// Data received from the first call on is kept, up to a limit, for this and
// later calls to read, so a send in one input and the expect for its reply in
// the next work. A function sees the globals as they were when it was defined.
func (r *Runner) Prompt(src, baseDir string) error {
	return r.start(ConsoleName, baseDir, func(t *starlark.Thread) error {
		if r.globals == nil {
			r.globals = predeclared()
		}
		f, err := dialect.Parse(ConsoleName, src, 0)
		if err != nil {
			return err
		}
		guardSyntax(f)
		if len(f.Stmts) == 1 {
			if e, ok := f.Stmts[0].(*syntax.ExprStmt); ok {
				v, err := starlark.EvalExprOptions(dialect, t, e.X, r.globals)
				if err != nil {
					return err
				}
				if v != starlark.None {
					r.globals["_"] = v
					if err := checkValue(v); err != nil {
						return err
					}
					r.out(Line{Kind: Result, Text: truncate(v.String(), maxResult)})
				}
				return nil
			}
		}
		defer func() { // let go of what they hold
			delete(r.globals, heldValue)
			delete(r.globals, heldIndex)
		}()
		return starlark.ExecREPLChunk(f, t, r.globals)
	})
}

// Stop cancels the running script, if any, including one blocked in a wait
// or file transfer. It does not wait for the script to end.
func (r *Runner) Stop() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cur != nil {
		r.cur.cancel()
		r.cur.thread.Cancel("stopped")
	}
}

// Close stops the running script, if any, and gives up the data kept for the
// prompt. The Runner cannot be used after that.
func (r *Runner) Close() {
	r.Stop()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	if r.cur == nil { // else its end does this
		r.closeConsole()
	}
}

// closeConsole ends the prompt's input. The caller holds mu.
func (r *Runner) closeConsole() {
	if r.console != nil {
		r.console.rd.Close()
		r.console = nil
	}
}

// consoleInput returns the prompt's input for a run.
func (r *Runner) consoleInput(ctx context.Context) *input {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.console == nil {
		rd := r.dev.NewReader()
		if l, ok := rd.(interface{ Limit(n int) }); ok {
			l.Limit(inputCap) // nobody may read for days
		}
		r.console = newInput(ctx, rd)
	}
	r.console.ctx = ctx
	return r.console
}

// Running reports whether a script is running.
func (r *Runner) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur != nil
}

// start runs body as the one active script and reports how it ended.
func (r *Runner) start(name, baseDir string, body func(*starlark.Thread) error) error {
	x := &run{dev: r.dev, baseDir: baseDir, runner: r, console: name == ConsoleName}
	x.ctx, x.cancel = context.WithCancel(context.Background())
	defer x.cancel()
	x.thread = &starlark.Thread{
		Name:  name,
		Print: func(_ *starlark.Thread, msg string) { r.out(Line{Kind: Print, Text: msg}) },
	}
	x.thread.SetLocal(runKey, x)

	r.mu.Lock()
	if r.cur != nil || r.closed {
		defer r.mu.Unlock()
		if r.closed {
			return ErrStopped
		}
		return ErrBusy
	}
	r.cur = x
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.cur = nil
		if r.closed {
			r.closeConsole()
		}
		r.mu.Unlock()
	}()

	limitMemory(x.thread, func() {
		x.exceeded(fmt.Sprintf("stopped, as the script was using more than %d MB of memory", maxMemory>>20))
	})
	err := x.exec(body)
	limit := x.limit.Load()
	switch {
	case err == nil:
		return nil
	case x.ctx.Err() != nil:
		r.out(Line{Kind: Info, Text: "Stopped"})
		return ErrStopped
	case limit != nil:
		r.report(err, *limit)
		return errors.New(*limit)
	}
	r.report(err, "")
	return err
}

// exceeded ends the run because of the limit that msg describes.
func (x *run) exceeded(msg string) {
	x.limit.CompareAndSwap(nil, &msg)
	x.thread.Cancel(msg)
}

// exec opens the input and calls body, turning a panic into an error so that
// a fault in a script cannot take the program down.
func (x *run) exec(body func(*starlark.Thread) error) (err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("internal error: %v\n%s", p, debug.Stack())
		}
	}()
	if x.console {
		x.in = x.runner.consoleInput(x.ctx)
	} else {
		rd := x.dev.NewReader()
		defer rd.Close()
		x.in = newInput(x.ctx, rd)
	}
	return body(x.thread)
}

// await runs fn, which may block without regard to Stop, on its own
// goroutine and returns early if the script is stopped. The call is then
// given grace to finish before being left behind.
func (x *run) await(grace time.Duration, fn func() error) error {
	done := make(chan error, 1)
	go func() {
		defer func() {
			if p := recover(); p != nil {
				done <- fmt.Errorf("internal error: %v", p)
			}
		}()
		done <- fn()
	}()
	select {
	case err := <-done:
		return err
	case <-x.ctx.Done():
	}
	if grace > 0 {
		select {
		case <-done:
		case <-time.After(grace):
		}
	}
	return ErrStopped
}

// sleep waits for d or until the script is stopped.
func (x *run) sleep(d time.Duration) error {
	if pause(x.ctx, d) != nil {
		return ErrStopped
	}
	return nil
}

// pause waits for d or until ctx ends, and then returns the context's error.
func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// report sends err to the output as Error lines. msg, if not empty, replaces
// the message of a run-time error.
func (r *Runner) report(err error, msg string) {
	var (
		eval   *starlark.EvalError
		syn    syntax.Error
		names  resolve.ErrorList
		single resolve.Error
	)
	at := func(pos syntax.Position, text string) {
		r.out(Line{Kind: Error, Text: fmt.Sprintf("%s: %s", pos, text), File: pos.Filename(), Line: int(pos.Line)})
	}
	switch {
	case errors.As(err, &eval):
		if msg == "" {
			msg = eval.Msg
		}
		l := Line{Kind: Error, Text: backtrace(eval.CallStack, msg)}
		for i := range eval.CallStack {
			// built-in functions have no line; the innermost frame that has
			// one is where the script was
			if pos := eval.CallStack.At(i).Pos; pos.Line > 0 {
				l.File, l.Line = pos.Filename(), int(pos.Line)
				break
			}
		}
		r.out(l)
	case errors.As(err, &syn):
		at(syn.Pos, syn.Msg)
	case errors.As(err, &names):
		for i, e := range names {
			if i == maxSyntaxErrs {
				r.out(Line{Kind: Error, Text: fmt.Sprintf("... and %d more errors", len(names)-i)})
				break
			}
			at(e.Pos, e.Msg)
		}
	case errors.As(err, &single):
		at(single.Pos, single.Msg)
	default:
		r.out(Line{Kind: Error, Text: err.Error()})
	}
}

// backtrace formats a call stack and message, leaving out the middle of a
// very deep stack.
func backtrace(stack starlark.CallStack, msg string) string {
	in := ""
	if n := len(stack); n > 0 && stack[n-1].Pos.Line == 0 {
		name := stack[n-1].Name
		stack = stack[:n-1]
		msg = strings.TrimPrefix(msg, name+": ")
		if !isHidden(name) {
			in = " in " + name
		}
	}
	var b strings.Builder
	if len(stack) > 0 {
		b.WriteString("Traceback (most recent call last):\n")
	}
	for i := 0; i < len(stack); i++ {
		if skip := len(stack) - maxFrames; skip > 0 && i == maxFrames/2 {
			fmt.Fprintf(&b, "  ... %d more calls ...\n", skip)
			i += skip
		}
		fmt.Fprintf(&b, "  %s: in %s\n", stack[i].Pos, stack[i].Name)
	}
	fmt.Fprintf(&b, "Error%s: %s", in, msg)
	return b.String()
}

// truncate shortens s to about limit bytes, saying how much was left out.
func truncate(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s... (%d more bytes)", s[:cut], len(s)-cut)
}
