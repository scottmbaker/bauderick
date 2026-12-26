//go:build windows

package gui

import (
	"fmt"
	"strconv"
	"strings"

	"bauderick/internal/profile"
	"bauderick/internal/serial"
	"bauderick/internal/win"
)

// What New Session and the options have in common: the choices of a
// connection, and the checks on them. A check returns what is wrong, or "".

var (
	connTypes  = []string{profile.TypeSerial, profile.TypeTCP, profile.TypeTelnet, profile.TypeDemo}
	connLabels = []string{"Serial port", "Raw TCP", "Telnet", "Demo device"}
	dataBits   = []string{"5", "6", "7", "8"}
)

const noPort = "Choose a serial port. If the adapter was just plugged in, press Refresh."

// portBox is a combo box that lists the serial ports.
type portBox struct {
	id    int
	names []string // in the order shown
}

// fill lists the ports and selects want, or nothing if want is empty. A port
// that is not there now stays in the list: choosing another one instead could
// reach the wrong device.
func (b *portBox) fill(d *win.Dlg, want string) {
	ports, _ := serial.List()
	var labels []string
	b.names = nil
	for _, p := range ports {
		b.names, labels = append(b.names, p.Name), append(labels, p.Label())
	}
	sel := indexOf(b.names, want, -1)
	if sel < 0 && want != "" {
		sel = len(b.names)
		b.names, labels = append(b.names, want), append(labels, want+" - not present")
	}
	if len(labels) == 0 {
		labels = []string{"(no serial ports found)"}
	}
	d.SetCombo(b.id, labels, sel)
}

// chosen is the name of the selected port, or "".
func (b *portBox) chosen(d *win.Dlg) string {
	if i := d.ComboSel(b.id); i >= 0 && i < len(b.names) {
		return b.names[i]
	}
	return ""
}

func baudStrings() []string {
	var out []string
	for _, b := range serial.CommonBauds {
		out = append(out, strconv.Itoa(b))
	}
	return out
}

// readBaud reads a baud rate that was typed or chosen into v.
func readBaud(d *win.Dlg, id int, v *int) string {
	n, err := strconv.Atoi(strings.ReplaceAll(strings.TrimSpace(d.Text(id)), ",", ""))
	if err != nil || n <= 0 || n > 100_000_000 {
		return "The baud rate must be a whole number, such as 115200."
	}
	*v = n
	return ""
}

// readNumber reads a number from lo to hi into v; what begins the message.
func readNumber(d *win.Dlg, id int, v *int, lo, hi int, what string) string {
	n, ok := d.Int(id)
	if !ok || n < lo || n > hi {
		return fmt.Sprintf("%s must be a number from %d to %d.", what, lo, hi)
	}
	*v = n
	return ""
}

func checkHost(host string) string {
	if host == "" || strings.ContainsAny(host, " \t/") {
		return "Enter the host's name or address, such as 192.168.1.20."
	}
	return ""
}

// checkStopBits refuses combinations that serial hardware does not have.
func checkStopBits(c serial.Config) string {
	switch {
	case c.StopBits == "1.5" && c.DataBits != 5:
		return "1.5 stop bits can only be used with 5 data bits."
	case c.StopBits == "2" && c.DataBits == 5:
		return "2 stop bits cannot be used with 5 data bits; choose 1 or 1.5."
	}
	return ""
}
