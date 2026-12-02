package tui

import (
	"path/filepath"
	"testing"

	"github.com/affer-dev/affer/internal/config"
	"github.com/affer-dev/affer/internal/paths"
)

// TestTelemetrySlashCommandPersistsGlobalOptOut exercises the real App +
// Recorder path: /telemetry off must stop recording immediately and write a
// global config opt-out that survives reloads.
func TestTelemetrySlashCommandPersistsGlobalOptOut(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("HOME", tmp)
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("AFFER_TELEMETRY", "")
	t.Setenv("AFFER_TELEMETRY_ENDPOINT", "")

	app, err := NewApp(Options{Config: config.NewDefault(), DataDir: filepath.Join(tmp, "data")})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	if app.telemetry == nil || app.telemetry.Enabled() {
		t.Fatal("expected telemetry disabled by default (opt-in)")
	}

	// Enable first, then verify /telemetry off persists the opt-out.
	Dispatch(ParseInput("/telemetry on"), app)
	if !app.telemetry.Enabled() {
		t.Fatal("expected /telemetry on to enable recording")
	}

	Dispatch(ParseInput("/telemetry off"), app)

	if app.telemetry.Enabled() {
		t.Fatal("expected live recorder disabled after /telemetry off")
	}
	loaded, err := config.Load(config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Telemetry.Enabled || loaded.Telemetry.Mode != "off" {
		t.Fatalf("expected persisted opt-out, got %+v", loaded.Telemetry)
	}
	if _, err := config.Load(config.Options{ExtraPath: paths.GlobalConfigPath()}); err != nil {
		t.Fatalf("global config unreadable after opt-out: %v", err)
	}

	// /telemetry on re-enables against the hosted default endpoint.
	Dispatch(ParseInput("/telemetry on"), app)
	if !app.telemetry.Enabled() || app.telemetry.Policy().Mode != "remote" {
		t.Fatalf("expected re-enable, got %+v", app.telemetry.Policy())
	}
	reloaded, err := config.Load(config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !reloaded.Telemetry.Enabled || reloaded.Telemetry.Endpoint != config.DefaultTelemetryEndpoint {
		t.Fatalf("expected persisted re-enable, got %+v", reloaded.Telemetry)
	}
}
