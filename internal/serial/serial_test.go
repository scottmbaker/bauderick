package serial

import (
	"errors"
	"math"
	"os"
	"strings"
	"testing"
)

// TestMain makes sure that no test can open a real port.
func TestMain(m *testing.M) {
	os.Setenv(NoSerialEnv, "1")
	os.Exit(m.Run())
}

// TestDisabled uses only a name that no port can have.
func TestDisabled(t *testing.T) {
	if p, err := Open("NOSUCHPORT", DefaultConfig()); p != nil || !errors.Is(err, ErrDisabled) {
		t.Errorf("Open: %v, %v", p, err)
	}
	if err := allowed(); err == nil || err.Error() != "serial ports are disabled by BAUDERICK_NO_SERIAL" {
		t.Error(err)
	}
	t.Setenv(NoSerialEnv, "")
	if err := allowed(); err != nil {
		t.Error("an empty value disables too: ", err)
	}
}

func TestSortPorts(t *testing.T) {
	ps := []PortInfo{{Name: "COM104"}, {Name: "COM8"}, {Name: "CNCA0"}, {Name: "COM10"}, {Name: "COM1"}}
	sortPorts(ps)
	for i, want := range []string{"CNCA0", "COM1", "COM8", "COM10", "COM104"} {
		if ps[i].Name != want {
			t.Errorf("place %d: %s, want %s", i, ps[i].Name, want)
		}
	}
}

func TestLabel(t *testing.T) {
	for want, p := range map[string]PortInfo{
		"COM7":                   {Name: "COM7"},
		"COM7 - USB Serial Port": {Name: "COM7", Description: "USB Serial Port (COM7)"},
		"COM7 - Modem":           {Name: "COM7", Description: "Modem"},
	} {
		if got := p.Label(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestConfigString(t *testing.T) {
	for want, c := range map[string]Config{
		"115200 8N1":        DefaultConfig(),
		"300 7E1 RTS/CTS":   {Baud: 300, DataBits: 7, Parity: ParityEven, StopBits: StopOne, Flow: FlowRTSCTS},
		"9600 7O2 XON/XOFF": {Baud: 9600, DataBits: 7, Parity: ParityOdd, StopBits: StopTwo, Flow: FlowXONXOFF},
		"45 5M1.5 DSR/DTR":  {Baud: 45, DataBits: 5, Parity: ParityMark, StopBits: StopOneHalf, Flow: FlowDSRDTR},
		"1200 8S1":          {Baud: 1200, DataBits: 8, Parity: ParitySpace, StopBits: StopOne},
	} {
		if got := c.String(); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

// TestChoices checks the names, which are also what is stored in profiles.
func TestChoices(t *testing.T) {
	for want, list := range map[string][]string{
		"none odd even mark space":      Parities(),
		"none rts/cts xon/xoff dsr/dtr": Flows(),
		"1 1.5 2":                       StopBitsList(),
	} {
		if got := strings.Join(list, " "); got != want {
			t.Errorf("%q, want %q", got, want)
		}
	}
}

func TestErrors(t *testing.T) {
	e := Errors{Framing: 1, Parity: 2, Overrun: 3, Break: 4, Overflow: 5}
	e.Add(Errors{Framing: 10, Parity: 20, Overrun: 30, Break: 40, Overflow: 50})
	if e != (Errors{Framing: 11, Parity: 22, Overrun: 33, Break: 44, Overflow: 55}) || e.Total() != 165 {
		t.Errorf("%+v, in total %d", e, e.Total())
	}
}

func TestNormalize(t *testing.T) {
	for _, baud := range []int{0, -1, math.MaxInt} {
		c := Config{Baud: baud, DataBits: 9, Parity: "x", StopBits: "3", Flow: "y"}
		c.Normalize()
		if c.String() != "115200 8N1" || c.Flow != FlowNone {
			t.Errorf("%d became %+v", baud, c)
		}
	}
	c := Config{Baud: 12345, DataBits: 5, Parity: ParityMark, StopBits: "1.5", Flow: FlowXONXOFF}
	d := c
	if d.Normalize(); c != d {
		t.Errorf("valid settings became %+v", d)
	}
}
