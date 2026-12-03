package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/config"
	"github.com/affer-dev/affer/internal/harness"
	"github.com/affer-dev/affer/internal/modelselect"
	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/rsi"
	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
	"github.com/affer-dev/affer/internal/telemetry"
)

func loadConfigOf(p string) (*config.Config, error) {
	return config.Load(config.Options{ExtraPath: p})
}

func TestConfiguredOpenAIMetadataReachesProviderAndPriceResolution(t *testing.T) {
	dataDir := t.TempDir()
	cfg := config.NewDefault()
	cfg.Data.Directory = dataDir
	cfg.Providers = map[string]*config.ProviderConfig{
		"openai": {Type: config.ProviderOpenAIResponses, BaseURL: "https://api.openai.com/v1", Models: []string{"gpt-4o"}},
	}
	aiCfg := aiProviderConfig("openai", cfg.Providers["openai"], dataDir)
	adapterPrice, ok := aiCfg.Models["gpt-4o"]
	if !ok || adapterPrice.PricingUnknown || adapterPrice.ContextWindow <= 0 || adapterPrice.Input <= 0 {
		t.Fatalf("configured OpenAI adapter metadata missing: ok=%v price=%+v", ok, adapterPrice)
	}
	resolved := modelPrice(cfg, aiCfg, "openai", "gpt-4o")
	if resolved != adapterPrice {
		t.Fatalf("resolved price differs from adapter metadata: resolved=%+v adapter=%+v", resolved, adapterPrice)
	}
}

func TestModelsRefreshPreservesBuiltinPricingWhenModelsOmitsIt(t *testing.T) {
	tmp := t.TempDir()
	dataDir := filepath.Join(tmp, "data")
	cfgPath := filepath.Join(tmp, "affer.json")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Fatalf("models endpoint path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"}]}`))
	}))
	defer server.Close()
	configJSON := `{"providers":{"openai":{"type":"openai-responses","baseURL":"` + server.URL + `","apiKey":"test-key"}}}`
	if err := os.WriteFile(cfgPath, []byte(configJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut strings.Builder
	c := New(IO{Stdout: &out, Stderr: &errOut, Stdin: strings.NewReader("")}, []string{
		"--config", cfgPath, "--data-dir", dataDir, "models", "--provider", "openai", "--refresh", "--json",
	})
	if code := c.Run(); code != ExitOK {
		t.Fatalf("models refresh exit=%d stdout=%s stderr=%s", code, out.String(), errOut.String())
	}
	var got map[string]schema.ModelPrice
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatalf("models JSON: %v\n%s", err, out.String())
	}
	price, ok := got["openai/gpt-4o"]
	if !ok || price.PricingUnknown || price.Input <= 0 || price.Output <= 0 || price.ContextWindow <= 0 {
		t.Fatalf("refresh erased builtin metadata: ok=%v price=%+v", ok, price)
	}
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
	if !strings.Contains(out, "affer "+Version) {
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
		{"1.0.0-rc.1", "1.0.0", -1}, // prerelease < release
		{"1.0.0", "1.0.0-rc.1", 1},  // release > prerelease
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

func TestMCPGetShowsTransportHeadersAndDashArgs(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "affer.json")
	if err := os.WriteFile(cfgPath, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp, "data"))
	t.Setenv("HOME", tmp)
	var out, errOut strings.Builder
	run := func(args ...string) int {
		out.Reset()
		errOut.Reset()
		return New(IO{Stdout: &out, Stderr: &errOut, Stdin: strings.NewReader("")}, append([]string{"--config", cfgPath}, args...)).Run()
	}
	if code := run("mcp", "add", "remote", "--transport", "http", "--url", "https://mcp.example.test", "--header", "Authorization=Bearer test"); code != ExitOK {
		t.Fatalf("mcp add http exit=%d stderr=%s", code, errOut.String())
	}
	if code := run("mcp", "add", "dashcmd", "--", "python", "-m", "server", "--flag"); code != ExitOK {
		t.Fatalf("mcp add dash args exit=%d stderr=%s", code, errOut.String())
	}
	if code := run("mcp", "get", "remote"); code != ExitOK {
		t.Fatalf("mcp get exit=%d stderr=%s", code, errOut.String())
	}
	for _, want := range []string{`"transport": "http"`, `"Authorization": "Bearer test"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("mcp get missing %s:\n%s", want, out.String())
		}
	}
	if code := run("mcp", "get", "dashcmd"); code != ExitOK {
		t.Fatalf("mcp get dashcmd exit=%d stderr=%s", code, errOut.String())
	}
	for _, want := range []string{`"-m"`, `"--flag"`} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("dash-prefixed arg missing %s:\n%s", want, out.String())
		}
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

func TestTier4CLIFixes(t *testing.T) {
	// 1. models --all deduplicates entries across presets.
	code, out := runMain(t, "models", "--all")
	if code != ExitOK {
		t.Fatalf("models --all failed (%d): %s", code, out)
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		id := strings.Fields(line)[0]
		if seen[id] {
			t.Fatalf("duplicate model in models --all: %q", id)
		}
		seen[id] = true
	}

	// 2. doctor --json still returns ExitError when any check fails (bad config).
	badCfg := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(badCfg, []byte(`{"unknownRootField": 1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out = runMain(t, "--config", badCfg, "doctor", "--json")
	if code != ExitError || !strings.Contains(out, `"FAIL"`) {
		t.Fatalf("doctor --json on invalid config: exit=%d out=%s", code, out)
	}

	// 3. subcommand --help succeeds with targeted usage.
	code, out = runMain(t, "serve", "--help")
	if code != ExitOK || !strings.Contains(out, "3457") {
		t.Fatalf("serve --help wrong: exit=%d out=%q", code, out)
	}

	// 4. parseRunFlags wires allowed/disallowed tools, add-dir, resume, fork.
	flags, rc := parseRunFlagsWithDiscard([]string{
		"--allowed-tools", "read,glob",
		"--disallowed-tools", "bash",
		"--add-dir", "/extra",
		"--image", "shot.png",
		"--image=chart.png",
		"--resume", "sess_123",
		"--fork", "sess_src",
		"--append-system-prompt", "be brief",
		"hello",
	})
	if rc >= 0 {
		t.Fatalf("parseRunFlags failed with code %d", rc)
	}
	if flags.Resume != "sess_123" || flags.Fork != "sess_src" || !flags.ForkSet ||
		len(flags.AllowedTools) != 2 || len(flags.DisallowedTools) != 1 ||
		len(flags.AddDirs) != 1 || len(flags.Images) != 2 || flags.Images[1] != "chart.png" ||
		flags.AppendSystemPrompt != "be brief" || flags.Prompt != "hello" {
		t.Fatalf("parsed flags mismatch: %+v", flags)
	}
}

func TestRSICLIHarvestStatusShowMark(t *testing.T) {
	tmp := t.TempDir()
	cfgHome := filepath.Join(tmp, "cfg")
	dataDir := filepath.Join(tmp, "data")
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("AFFER_DATA_DIR", dataDir)
	t.Setenv("HOME", tmp)
	t.Setenv("NO_COLOR", "1")

	st, err := store.Open(paths.DefaultDBPath(dataDir))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateSession(&schema.Session{
		ID: "s-rsi-cli", ProjectDir: tmp, Model: "gemini/gemini-3.8-flash",
		PermissionMode: "plan", TimeCreated: 1000, TimeUpdated: 1000,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.AppendMessage(&schema.Message{
		ID: "m1", SessionID: "s-rsi-cli", Role: schema.RoleUser, TimeCreated: 1001,
		Parts: []schema.Part{{
			ID: "p1", Type: schema.PartToolResult, CallID: "c1", Tool: "bash",
			Output: "[permission denied]: plan mode denies mutating tools", IsError: true,
		}},
	}); err != nil {
		t.Fatal(err)
	}
	st.Close()

	run := func(args ...string) (int, string) {
		var sb strings.Builder
		c := New(IO{Stdout: &sb, Stderr: &sb, Stdin: strings.NewReader("")}, args)
		return c.Run(), sb.String()
	}

	code, out := run("rsi", "harvest", "--all", "--json")
	if code != ExitOK {
		t.Fatalf("rsi harvest failed (%d): %s", code, out)
	}
	var rep rsi.HarvestReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("unmarshal harvest report: %v\nout=%s", err, out)
	}
	if rep.EntriesCreated != 1 || len(rep.TopEntries) != 1 {
		t.Fatalf("expected 1 SIM entry created, got %+v", rep)
	}
	simID := rep.TopEntries[0].ID

	// Second harvest is idempotent.
	code, out2 := run("rsi", "harvest", "--all", "--json")
	if code != ExitOK || !strings.Contains(out2, `"entriesCreated": 0`) {
		t.Fatalf("expected idempotent 2nd harvest (%d): %s", code, out2)
	}

	// status / show / mark round-trip.
	code, stOut := run("rsi", "status", "--class", "plan_mode_denial")
	if code != ExitOK || !strings.Contains(stOut, simID) {
		t.Fatalf("rsi status failed (%d): %s", code, stOut)
	}
	code, showOut := run("rsi", "show", simID[:8], "--json")
	if code != ExitOK || !strings.Contains(showOut, `"plan_mode_denial"`) {
		t.Fatalf("rsi show failed (%d): %s", code, showOut)
	}
	code, markOut := run("rsi", "mark", simID, "verified")
	if code != ExitOK || !strings.Contains(markOut, "status=verified") {
		t.Fatalf("rsi mark failed (%d): %s", code, markOut)
	}

	// Bad subcommand or invalid status returns ExitUsage.
	if cBad, _ := run("rsi", "unknown"); cBad != ExitUsage {
		t.Fatalf("expected ExitUsage for bogus rsi subcommand, got %d", cBad)
	}
	if cBadStatus, _ := run("rsi", "mark", simID, "bogus"); cBadStatus != ExitUsage {
		t.Fatalf("expected ExitUsage for bogus status, got %d", cBadStatus)
	}
}

func TestRSICLIHarnessShowAndInit(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp, "data"))
	t.Setenv("HOME", tmp)
	t.Setenv("NO_COLOR", "1")

	run := func(args ...string) (int, string) {
		var sb strings.Builder
		c := New(IO{Stdout: &sb, Stderr: &sb, Stdin: strings.NewReader("")}, args)
		return c.Run(), sb.String()
	}

	code, showOut := run("rsi", "harness", "show", "--model", "gemini/gemini-2.5-flash", "--json")
	if code != ExitOK {
		t.Fatalf("rsi harness show failed (%d): %s", code, showOut)
	}
	var payload struct {
		Version        string `json:"version"`
		GlobalDir      string `json:"globalDir"`
		ModelFamily    string `json:"modelFamily"`
		ComposedPrompt string `json:"composedPrompt"`
	}
	if err := json.Unmarshal([]byte(showOut), &payload); err != nil {
		t.Fatalf("unmarshal harness show: %v\nout=%s", err, showOut)
	}
	if !strings.HasPrefix(payload.Version, "hrn_") || payload.ModelFamily != "gemini" || !strings.Contains(payload.ComposedPrompt, "You are affer") {
		t.Fatalf("unexpected default harness show payload: %+v", payload)
	}

	code, initOut := run("rsi", "harness", "init", "--global", "--json")
	if code != ExitOK || !strings.Contains(initOut, payload.Version) {
		t.Fatalf("rsi harness init --global failed (%d): %s", code, initOut)
	}

	// Edit global gemini hint and verify show picks up new version & hint only for gemini.
	gemHintPath := filepath.Join(payload.GlobalDir, "models", "gemini.md")
	if err := os.WriteFile(gemHintPath, []byte("Always double-check Windows paths."), 0o644); err != nil {
		t.Fatal(err)
	}
	code, gemOut := run("rsi", "harness", "show", "--model", "gemini/gemini-2.5-flash", "--json")
	if code != ExitOK {
		t.Fatalf("rsi harness show after edit failed (%d): %s", code, gemOut)
	}
	var gemPayload struct {
		Version        string `json:"version"`
		ComposedPrompt string `json:"composedPrompt"`
	}
	if err := json.Unmarshal([]byte(gemOut), &gemPayload); err != nil {
		t.Fatal(err)
	}
	if gemPayload.Version == payload.Version || !strings.Contains(gemPayload.ComposedPrompt, "Always double-check Windows paths.") {
		t.Fatalf("expected updated version & gemini hint, got %+v (old ver %q)", gemPayload, payload.Version)
	}

	code, orOut := run("rsi", "harness", "show", "--model", "openrouter/model", "--json")
	if code != ExitOK {
		t.Fatalf("rsi harness show openrouter failed (%d): %s", code, orOut)
	}
	var orPayload struct {
		ModelFamily    string `json:"modelFamily"`
		ComposedPrompt string `json:"composedPrompt"`
	}
	if err := json.Unmarshal([]byte(orOut), &orPayload); err != nil {
		t.Fatal(err)
	}
	if orPayload.ModelFamily != "openrouter" || strings.Contains(orPayload.ComposedPrompt, "Always double-check Windows paths.") {
		t.Fatalf("gemini hint leaked into openrouter composedPrompt: %+v", orPayload)
	}
}

func TestNoDefaultModelUsesConnectedRecentInCLI(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	dataDir := filepath.Join(tmp, "data")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("AFFER_DATA_DIR", dataDir)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("NO_COLOR", "1")
	for _, k := range []string{
		"ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
		"OPENAI_API_KEY", "OPENROUTER_API_KEY", "GROQ_API_KEY", "DEEPSEEK_API_KEY",
	} {
		t.Setenv(k, "")
	}

	run := func(args ...string) (int, string) {
		var sb strings.Builder
		c := New(IO{Stdout: &sb, Stderr: &sb, Stdin: strings.NewReader("")}, args)
		return c.Run(), sb.String()
	}

	code, showEmpty := run("rsi", "harness", "show", "--json")
	if code != ExitOK {
		t.Fatalf("harness show disconnected failed (%d): %s", code, showEmpty)
	}
	var pEmpty struct {
		Model       string `json:"model"`
		ModelFamily string `json:"modelFamily"`
	}
	if err := json.Unmarshal([]byte(showEmpty), &pEmpty); err != nil {
		t.Fatal(err)
	}
	if pEmpty.Model != "" || pEmpty.ModelFamily != "none" {
		t.Fatalf("expected no default model when disconnected, got %+v", pEmpty)
	}

	// Connecting openrouter + recording a recent model makes CLI pick it automatically.
	t.Setenv("OPENROUTER_API_KEY", "or-key")
	modelselect.RecordRecentModel(dataDir, "openrouter/recursive/flint-v1.0:free")

	code, showOR := run("rsi", "harness", "show", "--json")
	if code != ExitOK {
		t.Fatalf("harness show connected failed (%d): %s", code, showOR)
	}
	var pOR struct {
		Model       string `json:"model"`
		ModelFamily string `json:"modelFamily"`
	}
	if err := json.Unmarshal([]byte(showOR), &pOR); err != nil {
		t.Fatal(err)
	}
	if pOR.Model != "openrouter/recursive/flint-v1.0:free" || pOR.ModelFamily != "openrouter" {
		t.Fatalf("expected connected recent model, got %+v", pOR)
	}
}

func TestRSICLIEvalSuiteInitAndFromSIM(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	dataDir := filepath.Join(tmp, "data")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("AFFER_DATA_DIR", dataDir)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("NO_COLOR", "1")

	run := func(args ...string) (int, string) {
		var sb strings.Builder
		c := New(IO{Stdout: &sb, Stderr: &sb, Stdin: strings.NewReader("")}, args)
		return c.Run(), sb.String()
	}

	// Default builtin eval run passes offline with ExitOK.
	code, out := run("rsi", "eval", "run", "--json")
	if code != ExitOK {
		t.Fatalf("rsi eval run failed (%d): %s", code, out)
	}
	var rep rsi.EvalReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("unmarshal eval report: %v\nout=%s", err, out)
	}
	if !rep.GatePassed || rep.TotalCases < 5 || rep.FailedCases != 0 {
		t.Fatalf("unexpected builtin eval report: %+v", rep)
	}

	// `init` scaffolds custom starter suite and `list` surfaces it.
	code, initOut := run("rsi", "eval", "init", "--json")
	if code != ExitOK || !strings.Contains(initOut, `"written": true`) {
		t.Fatalf("rsi eval init failed (%d): %s", code, initOut)
	}
	code, listOut := run("rsi", "eval", "list")
	if code != ExitOK || !strings.Contains(listOut, "custom_harness_identity") {
		t.Fatalf("rsi eval list missing scaffolded case (%d): %s", code, listOut)
	}

	// Seed a SIM ledger entry and verify `from-sim` exports a replay suite.
	ledgerPath := paths.SimLedgerPath(dataDir)
	l, err := rsi.OpenLedger(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	l.Upsert([]rsi.Signal{{
		EvidenceID:  "ev-cli-1",
		SessionID:   "sess-1",
		Model:       "openrouter/recursive/flint-v1.0:free",
		ModelFamily: "openrouter",
		Class:       rsi.FailurePlanModeDenial,
		Tool:        "bash",
		Signature:   "[permission denied]: plan mode denies mutating tools",
		Summary:     "Plan mode blocked bash",
		Timestamp:   1000,
	}})
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}

	code, simOut := run("rsi", "eval", "from-sim", "--json")
	if code != ExitOK || !strings.Contains(simOut, `"cases": 1`) {
		t.Fatalf("rsi eval from-sim failed (%d): %s", code, simOut)
	}

	// Second run includes custom + sim-exported cases + records baseline comparison.
	code, out2 := run("rsi", "eval", "--compare-default", "--json")
	if code != ExitOK {
		t.Fatalf("rsi eval --compare-default failed (%d): %s", code, out2)
	}
	var rep2 rsi.EvalReport
	if err := json.Unmarshal([]byte(out2), &rep2); err != nil {
		t.Fatal(err)
	}
	if !rep2.GatePassed || !rep2.HasBaseline || rep2.TotalCases < 7 {
		t.Fatalf("expected 7+ cases passing with baseline, got %+v", rep2)
	}
}

func TestRSICLIProposeApplyLoopRollback(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	dataDir := filepath.Join(tmp, "data")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("AFFER_DATA_DIR", dataDir)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("NO_COLOR", "1")

	run := func(args ...string) (int, string) {
		var sb strings.Builder
		c := New(IO{Stdout: &sb, Stderr: &sb, Stdin: strings.NewReader("")}, args)
		return c.Run(), sb.String()
	}

	// Seed 2 actionable open SIM entries.
	ledgerPath := paths.SimLedgerPath(dataDir)
	l, err := rsi.OpenLedger(ledgerPath)
	if err != nil {
		t.Fatal(err)
	}
	l.Upsert([]rsi.Signal{
		{
			EvidenceID:   "cli-loop-ev-1",
			SessionID:    "sess-cli-1",
			Model:        "gemini/gemini-4-hydrogen",
			ModelFamily:  "gemini",
			Class:        rsi.FailureInvalidToolArgs,
			Tool:         "ls",
			Signature:    "invalid_json_args:ls",
			Summary:      "invalid JSON args",
			TraceExcerpt: `fail: ls raw={"path":"a"}{"path":"b"}`,
			Timestamp:    1000,
		},
		{
			EvidenceID:  "cli-loop-ev-2",
			SessionID:   "sess-cli-2",
			Model:       "openrouter/eval-model",
			ModelFamily: "openrouter",
			Class:       rsi.FailureToolError,
			Tool:        "ls",
			Signature:   "<path> is a file (use read)",
			Summary:     "ls called on file",
			Timestamp:   2000,
		},
	})
	if err := l.Save(); err != nil {
		t.Fatal(err)
	}

	// 1. `propose --dry-run` creates preview without touching proposals.jsonl or .affer/harness.
	code, dryOut := run("rsi", "propose", "--dry-run", "--json")
	if code != ExitOK || !strings.Contains(dryOut, `"dryRun": true`) {
		t.Fatalf("rsi propose --dry-run failed (%d): %s", code, dryOut)
	}
	if _, err := os.Stat(paths.SimProposalsPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("propose --dry-run should not write proposals.jsonl")
	}

	// 2. `propose` saves a pending proposal without modifying harness files.
	code, propOut := run("rsi", "propose", "--json")
	if code != ExitOK || !strings.Contains(propOut, `"created": true`) {
		t.Fatalf("rsi propose failed (%d): %s", code, propOut)
	}
	var propPayload struct {
		Created  bool         `json:"created"`
		Proposal rsi.Proposal `json:"proposal"`
	}
	if err := json.Unmarshal([]byte(propOut), &propPayload); err != nil {
		t.Fatal(err)
	}
	if propPayload.Proposal.Status != rsi.ProposalPending {
		t.Fatalf("expected pending status, got %s", propPayload.Proposal.Status)
	}
	if _, err := os.Stat(filepath.Join(tmp, ".affer", "harness")); !os.IsNotExist(err) {
		t.Fatalf("propose alone should not create harness files on disk")
	}

	// 3. `proposals list` & `proposals show` inspect saved proposal.
	code, listOut := run("rsi", "proposals", "list", "--json")
	if code != ExitOK || !strings.Contains(listOut, propPayload.Proposal.ID) {
		t.Fatalf("rsi proposals list failed (%d): %s", code, listOut)
	}
	code, showOut := run("rsi", "proposals", "show", propPayload.Proposal.ID[:8], "--json")
	if code != ExitOK || !strings.Contains(showOut, propPayload.Proposal.ID) {
		t.Fatalf("rsi proposals show failed (%d): %s", code, showOut)
	}

	// 4. `apply` applies pending proposal, gates via offline eval + SIM, and promotes verified.
	code, applyOut := run("rsi", "apply", "--from-sim", "--json")
	if code != ExitOK {
		t.Fatalf("rsi apply failed (%d): %s", code, applyOut)
	}
	var applyRes rsi.LoopStepResult
	if err := json.Unmarshal([]byte(applyOut), &applyRes); err != nil {
		t.Fatal(err)
	}
	if !applyRes.Promoted || applyRes.RolledBack || applyRes.Proposal.Status != rsi.ProposalVerified {
		t.Fatalf("expected verified promotion, got %+v", applyRes)
	}

	// 5. `rollback` reverts files cleanly back to baseline default version and restores SIM to open.
	code, rbOut := run("rsi", "rollback", "--json")
	if code != ExitOK {
		t.Fatalf("rsi rollback failed (%d): %s", code, rbOut)
	}
	var rbRes rsi.RollbackResult
	if err := json.Unmarshal([]byte(rbOut), &rbRes); err != nil {
		t.Fatal(err)
	}
	if rbRes.RestoredVersion != harness.DefaultSpec().Version || rbRes.Proposal.Status != rsi.ProposalRolledBack {
		t.Fatalf("unexpected rollback result: %+v", rbRes)
	}

	// 6. Full automated `loop --from-sim` re-proposes, verifies, promotes, and second `loop` converges cleanly.
	code, loopOut := run("rsi", "loop", "--from-sim", "--json")
	if code != ExitOK {
		t.Fatalf("rsi loop failed (%d): %s", code, loopOut)
	}
	var loopRep rsi.LoopReport
	if err := json.Unmarshal([]byte(loopOut), &loopRep); err != nil {
		t.Fatal(err)
	}
	if loopRep.PromotedCount != 1 || loopRep.RollbackCount != 0 {
		t.Fatalf("expected 1 promoted step in loop, got %+v", loopRep)
	}

	code, loopOut2 := run("rsi", "loop", "--json")
	if code != ExitOK || !strings.Contains(loopOut2, `"no_actionable_sim"`) {
		t.Fatalf("expected second loop pass to report no_actionable_sim (%d): %s", code, loopOut2)
	}
}

func parseRunFlagsWithDiscard(args []string) (*RunFlags, int) {
	return parseRunFlags(args, io.Discard, io.Discard)
}

func TestCLITelemetryLifecycleStatsAndCloudflareFlush(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)
	dataDir := filepath.Join(tmp, "data")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("AFFER_DATA_DIR", dataDir)
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("NO_COLOR", "1")
	t.Setenv("DO_NOT_TRACK", "")
	t.Setenv("AFFER_TELEMETRY", "")
	t.Setenv("AFFER_TELEMETRY_ENDPOINT", "")

	run := func(args ...string) (int, string) {
		var sb strings.Builder
		c := New(IO{Stdout: &sb, Stderr: &sb, Stdin: strings.NewReader("")}, args)
		return c.Run(), sb.String()
	}

	// Telemetry is on by default (remote). Point that default at the mock
	// collector so this test never touches the hosted worker.
	flushedBatches := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var env telemetry.BatchEnvelope
		if err := json.NewDecoder(r.Body).Decode(&env); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if env.Schema != 1 || len(env.Events) == 0 {
			http.Error(w, "empty", http.StatusBadRequest)
			return
		}
		flushedBatches++
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	t.Setenv("AFFER_TELEMETRY", "")
	t.Setenv("AFFER_TELEMETRY_ENDPOINT", srv.URL+"/v1/events")

	code, stOut := run("telemetry", "status", "--json")
	if code != ExitOK || !strings.Contains(stOut, `"enabled": false`) || !strings.Contains(stOut, `"mode": "off"`) {
		t.Fatalf("expected telemetry disabled/off by default (%d): %s", code, stOut)
	}

	// Turning it on is explicit and points at the mock Cloudflare Worker.
	code, enOut := run("telemetry", "enable", "--mode", "remote", "--endpoint", srv.URL+"/v1/events", "--global", "--json")
	if code != ExitOK || !strings.Contains(enOut, `"enabled": true`) {
		t.Fatalf("telemetry enable failed (%d): %s", code, enOut)
	}

	// Opting out is immediate and persistent (the /telemetry off contract).
	code, offOut := run("telemetry", "disable", "--global", "--json")
	if code != ExitOK || !strings.Contains(offOut, `"enabled": false`) {
		t.Fatalf("telemetry disable failed (%d): %s", code, offOut)
	}
	code, offStatus := run("telemetry", "status", "--json")
	if code != ExitOK || !strings.Contains(offStatus, `"enabled": false`) {
		t.Fatalf("expected disabled status after opt-out (%d): %s", code, offStatus)
	}

	// Enable remote mode pointing to mock Cloudflare Worker.
	code, enOut = run("telemetry", "enable", "--mode", "remote", "--endpoint", srv.URL+"/v1/events", "--global", "--json")
	if code != ExitOK || !strings.Contains(enOut, `"enabled": true`) {
		t.Fatalf("telemetry re-enable failed (%d): %s", code, enOut)
	}

	// Subsequent CLI calls record cli_command + flush cleanly, unless --no-telemetry is passed.
	beforeBatches := flushedBatches
	code, docOut := run("doctor", "--json")
	if code != ExitOK || !strings.Contains(docOut, `"name": "telemetry"`) {
		t.Fatalf("doctor missing telemetry row (%d): %s", code, docOut)
	}
	if flushedBatches <= beforeBatches {
		t.Fatalf("expected doctor command to flush telemetry batch to worker endpoint")
	}

	beforeBatches = flushedBatches
	code, _ = run("--no-telemetry", "models")
	if code != ExitOK || flushedBatches != beforeBatches {
		t.Fatalf("--no-telemetry must suppress telemetry flush (got before=%d after=%d)", beforeBatches, flushedBatches)
	}

	// Verify inspect, stats, rsi, clear, and disable.
	code, statsOut := run("telemetry", "stats", "--json")
	if code != ExitOK || !strings.Contains(statsOut, `"cliCommands"`) {
		t.Fatalf("telemetry stats failed (%d): %s", code, statsOut)
	}
	code, rsiOut := run("telemetry", "rsi", "--json")
	if code != ExitOK || !strings.Contains(rsiOut, `"eventsPath"`) {
		t.Fatalf("telemetry rsi failed (%d): %s", code, rsiOut)
	}
	code, inspOut := run("telemetry", "inspect", "--limit", "5", "--json")
	if code != ExitOK || !strings.Contains(inspOut, `"cli_command"`) {
		t.Fatalf("telemetry inspect failed (%d): %s", code, inspOut)
	}
	code, flushOut := run("telemetry", "flush", "--json")
	if code != ExitOK || !strings.Contains(flushOut, `"sent":`) {
		t.Fatalf("telemetry flush failed (%d): %s", code, flushOut)
	}
	code, clrOut := run("telemetry", "clear", "--json")
	if code != ExitOK || !strings.Contains(clrOut, `"cleared": true`) {
		t.Fatalf("telemetry clear failed (%d): %s", code, clrOut)
	}
	if _, err := os.Stat(paths.TelemetryEventsPath(dataDir)); !os.IsNotExist(err) {
		t.Fatalf("expected events.jsonl gone immediately after clear")
	}

	code, disOut := run("telemetry", "disable", "--global", "--json")
	if code != ExitOK || !strings.Contains(disOut, `"enabled": false`) {
		t.Fatalf("telemetry disable failed (%d): %s", code, disOut)
	}
}
