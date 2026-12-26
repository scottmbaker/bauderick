//go:build windows

package gui

import (
	"time"

	"bauderick/internal/profile"
	"bauderick/internal/session"
)

// Board reset sequences. The names say what the lines do; what that means
// to the board depends on its wiring.
type lineSequence struct {
	name  string
	steps func(pulse time.Duration) []session.LineStep
}

var lineSequences = []lineSequence{
	// DTR coupled to reset through a capacitor, or driving it directly
	{"&DTR Pulse", func(d time.Duration) []session.LineStep {
		return []session.LineStep{{DTR: session.Off, Wait: d}, {DTR: session.On}}
	}},
	{"&RTS Pulse", func(d time.Duration) []session.LineStep {
		return []session.LineStep{{RTS: session.On, DTR: session.Off, Wait: d}, {RTS: session.Off}}
	}},
	{"DTR &and RTS Pulse", func(d time.Duration) []session.LineStep {
		return []session.LineStep{{DTR: session.Off, RTS: session.Off, Wait: d}, {DTR: session.On, RTS: session.On}}
	}},
	// RTS holds the board in reset, then DTR holds its boot select pin
	// while it starts
	{"&Enter Boot Loader (RTS, then DTR)", func(d time.Duration) []session.LineStep {
		return []session.LineStep{{DTR: session.Off, RTS: session.On, Wait: d}, {DTR: session.On, RTS: session.Off, Wait: d / 2}, {DTR: session.Off}}
	}},
}

// playLines runs a control line sequence in the background.
func (a *App) playLines(t *tab, name string, steps ...session.LineStep) {
	a.say(name)
	go func() {
		if err := t.sess.PlayLines(steps...); err != nil {
			a.post(func() { a.say(name + ": " + err.Error()) })
		}
	}()
}

// pulse flips a line for a moment.
func (a *App) pulse(t *tab, dtr bool) {
	st, wait := t.sess.Status(), time.Duration(t.sess.Profile().PulseMs)*time.Millisecond
	level := map[bool]session.Level{true: session.On, false: session.Off}
	if dtr {
		a.playLines(t, "DTR pulse", session.LineStep{DTR: level[!st.DTR], Wait: wait}, session.LineStep{DTR: level[st.DTR]})
	} else {
		a.playLines(t, "RTS pulse", session.LineStep{RTS: level[!st.RTS], Wait: wait}, session.LineStep{RTS: level[st.RTS]})
	}
}

// pulseWidthDialog changes the profile's pulse length.
func (a *App) pulseWidthDialog(t *tab) {
	p := t.sess.Profile()
	if n, ok := a.askNumber("Pulse Width", "&Length of DTR and RTS pulses:", "ms", p.PulseMs, 1, profile.MaxMs); ok {
		p = t.sess.Profile()
		p.PulseMs = n
		t.sess.SetProfile(p)
	}
}

// baudDialog sets a baud rate that is not in the menu.
func (a *App) baudDialog(t *tab) {
	n, ok := a.askNumber("Baud Rate", "&Baud rate:", "baud", t.sess.Profile().Serial.Baud, 1, 100_000_000)
	if !ok {
		return
	}
	if err := t.sess.SetBaud(n); err != nil {
		a.errorBox(plainError(err.Error()))
	}
}
