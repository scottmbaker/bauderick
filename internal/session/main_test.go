package session

import (
	"os"
	"testing"

	"bauderick/internal/serial"
)

// TestMain makes sure that no test can open a real port.
func TestMain(m *testing.M) {
	os.Setenv(serial.NoSerialEnv, "1")
	os.Exit(m.Run())
}
