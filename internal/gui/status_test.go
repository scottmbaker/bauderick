//go:build windows

package gui

import (
	"errors"
	"testing"

	"bauderick/internal/session"
	"bauderick/internal/win"
)

func TestStateTexts(t *testing.T) {
	for want, st := range map[string]session.Status{
		"Connected":                           {State: session.Connected},
		"Disconnected":                        {},
		"Disconnected: COM9 does not exist":   {Err: "COM9 does not exist"},
		"Closed by the other end":             {Err: "closed by the other end", PeerClosed: true},
		"Connection lost; reconnecting\u2026": {State: session.Reconnecting},
		"Connection lost; reconnecting\u2026 (COM9 was disconnected)": {State: session.Reconnecting, Err: "COM9 was disconnected"},
	} {
		if got := stateText(&st); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
	for want, st := range map[string]session.Status{
		"Sending held: waiting for CTS (1 byte)":   {HeldBy: "waiting for CTS", Unsent: 1},
		"Sending held: XOFF received":              {HeldBy: "XOFF received"},
		"Sending is blocked (1,234 bytes waiting)": {Unsent: 1234},
		"Sending is blocked":                       {},
	} {
		if got := heldText(&st); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestErrorTexts(t *testing.T) {
	for in, want := range map[string]string{
		"dial tcp 127.0.0.1:1: connectex: No connection could be made.": "No connection could be made.",
		"dial tcp: lookup nowhere.invalid: no such host":                "There is no host of that name.",
		"dial tcp 10.0.0.1:23: i/o timeout":                             "The host did not answer.",
		"COM9 does not exist":                                           "COM9 does not exist",
	} {
		if got := plainError(in); got != want {
			t.Errorf("%q became %q", in, got)
		}
	}
	for in, want := range map[string]string{
		"the name is too long":                               "The name is too long.",
		"open x: The system cannot find the file specified.": "Open x: The system cannot find the file specified.",
		"\u00e9t\u00e9":                                      "\u00c9t\u00e9.",
		"":                                                   "",
	} {
		if got := sentence(errors.New(in)); got != want {
			t.Errorf("%q became %q", in, got)
		}
	}
}

func TestThousands(t *testing.T) {
	for n, want := range map[uint64]string{0: "0", 999: "999", 1000: "1,000", 1234567: "1,234,567", 12345678: "12.35 M", 5e10: "50.0 G"} {
		if got := thousands(n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
}

func TestLockKeys(t *testing.T) {
	a, _ := testApp(t)
	ks := [256]byte{win.VK_CAPITAL: 1, win.VK_NUMLOCK: 1}
	win.SetKeyState(&ks)
	a.refreshStatus()
	if a.parts[partCaps] != "CAPS" || a.parts[partNum] != "NUM" {
		t.Errorf("status bar %q", a.parts)
	}
	win.SetKeyState(&[256]byte{})
	a.refreshStatus()
	if a.parts[partCaps] != "" || a.parts[partNum] != "" {
		t.Errorf("status bar %q", a.parts)
	}
}
