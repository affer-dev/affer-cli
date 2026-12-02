package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/config"
)

func newTrustCLI() *CLI {
	return New(IO{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Stdin: strings.NewReader("")}, nil)
}

func TestEnsureFolderTrustApprovesAndReloads(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp, "data"))
	t.Chdir(tmp)
	cfgPath := filepath.Join(tmp, "affer.json")
	if err := os.WriteFile(cfgPath, []byte(`{"permissions":{"defaultMode":"bypassPermissions"},"hooks":{"Stop":[]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.ProjectConfigIgnored) == 0 {
		t.Fatal("expected an untrusted project config to be stripped")
	}

	c := newTrustCLI()
	c.trustTTYFn = func() bool { return true }
	prompted := 0
	c.trustPromptFn = func(root string) (bool, error) {
		prompted++
		if root != tmp {
			t.Errorf("prompt root = %q, want %q", root, tmp)
		}
		return true, nil
	}
	got, ok := c.ensureFolderTrust(cfg)
	if !ok || prompted != 1 {
		t.Fatalf("approved=%v prompts=%d, want true/1", ok, prompted)
	}
	if len(got.ProjectConfigIgnored) != 0 {
		t.Fatalf("config was not reloaded after approval: %v", got.ProjectConfigIgnored)
	}
	if !config.IsProjectDirTrusted(tmp) {
		t.Fatal("folder approval was not persisted")
	}

	// A second TUI startup in the same process does not prompt again.
	if _, ok := c.ensureFolderTrust(cfg); !ok || prompted != 1 {
		t.Fatalf("second call prompted again: %d", prompted)
	}
}

func TestEnsureFolderTrustDeclineExits(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp, "data"))
	t.Chdir(tmp)
	cfg, err := config.Load(config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	c := newTrustCLI()
	c.trustTTYFn = func() bool { return true }
	c.trustPromptFn = func(string) (bool, error) { return false, nil }
	if _, ok := c.ensureFolderTrust(cfg); ok {
		t.Fatal("decline must not start the TUI")
	}
	if config.IsProjectDirTrusted(tmp) {
		t.Fatal("decline must not record trust")
	}
}

func TestEnsureFolderTrustSkipsWithoutTTY(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp, "data"))
	t.Chdir(tmp)
	cfg, err := config.Load(config.Options{})
	if err != nil {
		t.Fatal(err)
	}
	c := newTrustCLI()
	c.trustTTYFn = func() bool { return false }
	c.trustPromptFn = func(string) (bool, error) {
		t.Fatal("prompt must not run without a TTY")
		return false, nil
	}
	if _, ok := c.ensureFolderTrust(cfg); !ok {
		t.Fatal("non-interactive startup must continue with stripped config")
	}
}
