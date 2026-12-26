package serial

import (
	"strings"
	"testing"
)

// TestRefusedSettings asks for what Linux cannot do. The port has no
// descriptor, so settings that are not refused fail for another reason.
func TestRefusedSettings(t *testing.T) {
	flow, stop := DefaultConfig(), DefaultConfig()
	flow.Flow = FlowDSRDTR
	stop.DataBits, stop.StopBits = 5, StopOneHalf
	for want, cfg := range map[string]Config{"DSR/DTR flow control": flow, "1.5 stop bits": stop} {
		p := &Port{fd: -1, name: "fake"}
		if err := p.SetConfig(cfg); err == nil || !strings.Contains(err.Error(), "Linux has no") || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", cfg, err)
		}
	}
}
