package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/config"
)

func loadConfigOf(p string) (*config.Config, error) {
	return config.Load(config.Options{ExtraPath: p})
}

// runMain invokes cli.Main with isolated config/data env.
func runMain(t *testing.T, args ...string) (int, string) {
	t.Helper()
	tmp := t.TempDir()
	cfgHome := filepath.Join(tmp, "cfg")
	dataDir := filepath.Join(tmp, "data")
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("AFFER_DATA_DIR", dataDir)
	t.Setenv("HOME", tmp)
	t.Setenv("NO_COLOR", "1")
	var sb strings.Builder
	c := New(IO{Stdout: &sb, Stderr: &sb, Stdin: strings.NewReader("")}, args)
	code := c.Run()
	return code, sb.String()
}

func TestExitCodes(t *testing.T) {
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"unknown command", []string{"bogus"}, ExitUsage},
		{"unknown flag", []string{"--nope"}, ExitUsage},
		{"unknown run flag", []string{"run", "--bogus-flag"}, ExitUsage},
		{"completion bad shell", []string{"completion", "tcsh"}, ExitUsage},
		{"version long", []string{"--version"}, ExitOK},
		{"version sub", []string{"version"}, ExitOK},
		{"completion bash", []string{"completion", "bash"}, ExitOK},
		{"completion zsh", []string{"completion", "zsh"}, ExitOK},
		{"completion fish", []string{"completion", "fish"}, ExitOK},
		{"sessions no db", []string{"sessions", "list"}, ExitOK},
		{"mcp list empty", []string{"mcp", "list"}, ExitOK},
		{"config get model", []string{"config", "get", "model"}, ExitOK},
		{"config get missing", []string{"config", "get", "no.such.key"}, ExitError},
		{"doctor ok", []string{"doctor"}, ExitOK},
		{"models", []string{"models"}, ExitOK},
		{"auth status", []string{"auth", "status"}, ExitOK},
		{"run no prompt", []string{"run"}, ExitUsage},
		{"sessions bad sub", []string{"sessions", "bogus"}, ExitUsage},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, _ := runMain(t, tc.args...)
			if code != tc.want {
				t.Fatalf("exit = %d, want %d", code, tc.want)
			}
		})
	}
}

func TestVersionOutput(t *testing.T) {
	code, out := runMain(t, "--version")
	if code != ExitOK {
		t.Fatalf("exit = %d", code)
	}
	if !strings.Contains(out, "affer 0.2.0") {
		t.Fatalf("output %q does not contain version", out)
	}
}

func TestCompletionScriptsNonEmpty(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		code, out := runMain(t, "completion", shell)
		if code != ExitOK || len(strings.TrimSpace(out)) < 50 {
			t.Fatalf("%s: exit=%d len=%d", shell, code, len(out))
		}
	}
}

func TestUnknownCommandPrintsUsage(t *testing.T) {
	code, out := runMain(t, "frobnicate")
	if code != ExitUsage || !strings.Contains(out, "Usage: affer") {
		t.Fatalf("exit=%d out=%q", code, out)
	}
}

func TestSemverCompare(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.0.0-rc.1", "1.0.0", -1},   // prerelease < release
		{"1.0.0", "1.0.0-rc.1", 1},    // release > prerelease
		{"1.0.0-rc.1", "1.0.0-rc.2", -1},
		{"1.0.0-rc.1", "1.0.0-rc.1", 0},
		{"1.0.0-rc.1", "1.0.0-beta.2", 1}, // rc > beta (lexically)
		{"0.2.0", "0.2.0", 0},
		{"0.2.0", "0.10.0", -1}, // numeric not lexical
		{"1.2.3", "1.2.4", -1},
		{"2.0.0", "1.9.9", 1},
		{"1.0.0-alpha.1", "1.0.0-alpha", 1}, // more fields > fewer
		{"v1.0.0", "1.0.0", 0},              // v prefix tolerated
		{"1.0.0-1", "1.0.0-alpha", -1},      // numeric id < alpha id
	}
	for _, tc := range cases {
		got := semverCompare(tc.a, tc.b)
		if got != tc.want {
			t.Errorf("semverCompare(%q,%q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestConfigSetHonorsComments(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "affer.json")
	content := `{
  // my favorite model
  "model": "anthropic/claude-sonnet-5-5"
}
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	tmp2 := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp2, "cfg"))
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp2, "data"))
	t.Setenv("HOME", tmp2)
	t.Setenv("NO_COLOR", "1")
	c := New(IO{Stdout: os.Stdout, Stderr: os.Stderr, Stdin: strings.NewReader("")},
		[]string{"--config", cfgPath, "config", "set", "tui.theme", "gruvbox"})
	if code := c.Run(); code != ExitOK {
		t.Fatalf("config set exit = %d", code)
	}
	data, _ := os.ReadFile(cfgPath)
	s := string(data)
	if !strings.Contains(s, "// my favorite model") {
		t.Fatalf("comment lost:\n%s", s)
	}
	if !strings.Contains(s, "gruvbox") {
		t.Fatalf("value not set:\n%s", s)
	}
	// Still parses.
	if _, err := loadConfigOf(cfgPath); err != nil {
		t.Fatalf("config no longer parses: %v", err)
	}
}

func TestMCPAddRemoveRoundTrip(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "affer.json")
	if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tmp2 := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp2, "cfg"))
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp2, "data"))
	t.Setenv("HOME", tmp2)
	t.Setenv("NO_COLOR", "1")

	c := New(IO{Stdout: os.Stdout, Stderr: os.Stderr, Stdin: strings.NewReader("")},
		[]string{"--config", cfgPath, "mcp", "add", "echo", "--", "/bin/echo", "hi"})
	if code := c.Run(); code != ExitOK {
		t.Fatalf("mcp add exit = %d", code)
	}
	c = New(IO{Stdout: os.Stdout, Stderr: os.Stderr, Stdin: strings.NewReader("")},
		[]string{"--config", cfgPath, "mcp", "remove", "echo"})
	if code := c.Run(); code != ExitOK {
		t.Fatalf("mcp remove exit = %d", code)
	}
	data, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(data), "echo") {
		t.Fatalf("server not removed:\n%s", data)
	}
}

func TestDoctorEmitsCheckLines(t *testing.T) {
	code, out := runMain(t, "doctor")
	if code != ExitOK {
		t.Fatalf("doctor exit = %d: %s", code, out)
	}
	for _, want := range []string{"PASS", "config", "database", "data-dir"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor output missing %q:\n%s", want, out)
		}
	}
}
