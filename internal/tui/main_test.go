package tui

import (
	"os"
	"testing"
)

// TestMain keeps default-on telemetry from reaching the hosted collector
// while tests construct and close real Apps.
func TestMain(m *testing.M) {
	if os.Getenv("AFFER_TELEMETRY") == "" {
		_ = os.Setenv("AFFER_TELEMETRY", "off")
	}
	os.Exit(m.Run())
}
