package session

// Text of the program's own on the screen: notes and the local echo.
//
// The emulator has one parser, which cannot tell this text from the device's. In
// the middle of a sequence of the device the text would become part of it, and
// in an image, which can take minutes to arrive, it would be drawn as pixels. So
// it is held until the emulator is between sequences. There is no time limit, as
// a device may pause in the middle of a sequence for as long as flow control or
// its own work takes. A sequence that never ends is given up by the emulator
// when more output shows that it is none, or by the user with a reset.

// localText is a piece of such text.
type localText struct {
	text string
	note bool // else it is echo
}

// maxHeld is about how much text is held. Beyond it the oldest pieces are
// dropped: echo is the bulk of it, and the capture has what was sent.
const maxHeld = 64 << 10

// Note shows a line of the program's own on the screen, between lines of
// output. It is not part of the capture or the log. If the device is in the
// middle of a sequence or an image, the line appears after that.
func (s *Session) Note(text string) {
	s.mu.Lock()
	s.showLocal(localText{text, true})
	s.mu.Unlock()
	s.notify(EvOutput)
}

// showLocal shows l as soon as that does no harm. The session must be locked.
func (s *Session) showLocal(l localText) {
	s.held = append(s.held, l)
	s.heldSize += len(l.text)
	for s.heldSize > maxHeld && len(s.held) > 1 {
		s.heldSize -= len(s.held[0].text)
		s.held = s.held[1:]
	}
	s.release()
}

// release writes the text that is held, unless the device is in the middle of a
// sequence. It has to be called after everything that may end one. The session
// must be locked.
func (s *Session) release() {
	if len(s.held) == 0 || s.Term.MidSequence() && !s.echoOpen {
		return
	}
	held := s.held
	s.held, s.heldSize = nil, 0
	for _, l := range held {
		if l.note {
			s.writeNote(l.text)
		} else {
			s.writeEcho(l.text)
		}
		s.echoOpen = s.Term.MidSequence()
	}
	s.notify(EvOutput)
}

// writeNote writes a note to the emulator. The session must be locked.
func (s *Session) writeNote(text string) {
	s.endEcho()
	if s.Term.AltScreen() { // a full-screen program's display is left alone
		return
	}
	nl := "\r\n"
	if x, _, _ := s.Term.Cursor(); x == 0 {
		nl = "\r"
	}
	s.Term.Write([]byte(nl + "[" + text + "]\r\n"))
}

// writeEcho writes what was sent to the emulator. CR, LF and CR LF all end a
// line, whatever the profile has the emulator do with them. The session must be
// locked.
func (s *Session) writeEcho(text string) {
	out := make([]byte, 0, len(text)+8)
	for _, c := range []byte(text) {
		switch {
		case c == '\n' && s.echoCR: // the line has ended already
		case c != '\r' && c != '\n':
			out = append(out, c)
		case s.Term.Options().CRImpliesLF:
			out = append(out, '\r')
		default:
			out = append(out, '\r', '\n')
		}
		s.echoCR = c == '\r'
	}
	s.Term.Write(out)
}

// endEcho gives up a sequence that the local echo has begun, such as that of the
// Esc key, so that what comes next is not taken for the rest. More echo may
// complete it, as a file is sent in pieces. The session must be locked.
func (s *Session) endEcho() {
	if s.echoOpen {
		s.Term.Interrupt()
		s.echoOpen = false
	}
}

// showOutput gives received bytes to the emulator. While text is held they go
// one by one, so that a gap between two sequences is not missed. The session
// must be locked.
func (s *Session) showOutput(p []byte) {
	for len(p) > 0 {
		n := len(p)
		if len(s.held) > 0 {
			n = 1
		}
		s.endEcho()
		s.Term.Write(p[:n])
		p = p[n:]
		s.release()
	}
}

// ResetTerminal resets the emulator, as the user's command.
func (s *Session) ResetTerminal() {
	s.mu.Lock()
	s.Term.Reset()
	s.release()
	s.mu.Unlock()
}

// ToggleControls switches between obeying control codes and showing them.
func (s *Session) ToggleControls() {
	s.mu.Lock()
	o := s.Term.Options()
	o.ShowControls = !o.ShowControls
	s.Term.SetOptions(o)
	s.release()
	s.mu.Unlock()
}
