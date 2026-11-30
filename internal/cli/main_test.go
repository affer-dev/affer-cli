package cli

import (
	"os"
	"testing"
)

// TestMain keeps default-on telemetry out of the hosted collector during
// tests. Tests that exercise telemetry opt back in with t.Setenv (usually
// pointing AFFER_TELEMETRY_ENDPOINT at an httptest server).
func TestMain(m *testing.M) {
	if os.Getenv("AFFER_TELEMETRY") == "" {
		_ = os.Setenv("AFFER_TELEMETRY", "off")
	}
	os.Exit(m.Run())
}
