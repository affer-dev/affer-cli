package modelselect

import (
	"path/filepath"
	"testing"

	"github.com/affer-dev/affer/internal/ai"
	"github.com/affer-dev/affer/internal/config"
)

func isolateModelEnv(t *testing.T) (cfg *config.Config, dataDir string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", tmp)
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "cfg"))
	t.Setenv("AFFER_DATA_DIR", filepath.Join(tmp, "data"))
	for _, k := range []string{
		"ANTHROPIC_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY",
		"OPENAI_API_KEY", "OPENROUTER_API_KEY", "GROQ_API_KEY", "DEEPSEEK_API_KEY",
		"AFFER_MODEL", "AFFER_SMALL_MODEL", "AFFER_LOCAL_ENDPOINT",
	} {
		t.Setenv(k, "")
	}
	cfg, err := config.Load(config.Options{Dir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	return cfg, filepath.Join(tmp, "data")
}

func TestNoDefaultModelWhenDisconnected(t *testing.T) {
	cfg, dataDir := isolateModelEnv(t)
	if !cfg.Model.IsZero() {
		t.Fatalf("expected zero cfg.Model when unset, got %+v", cfg.Model)
	}
	got := ResolveInitial(ResolveOptions{Cfg: cfg, DataDir: dataDir})
	if got != "" {
		t.Fatalf("expected empty resolved model with no connected providers, got %q", got)
	}
}

func TestPrefersRecentConnectedModelAcrossProviders(t *testing.T) {
	cfg, dataDir := isolateModelEnv(t)
	t.Setenv("GEMINI_API_KEY", "gem-key")
	t.Setenv("OPENROUTER_API_KEY", "or-key")
	t.Setenv("ANTHROPIC_API_KEY", "ant-key")

	// Recent state lists a disconnected provider first, then an openrouter model.
	SaveState(dataDir, State{
		LastModel: "openai/gpt-4o",
		Recent:    []string{"openai/gpt-4o", "openrouter/recursive/flint-v1.0:free", "gemini/gemini-2.5-flash"},
	})

	got := ResolveInitial(ResolveOptions{Cfg: cfg, DataDir: dataDir})
	if got != "openrouter/recursive/flint-v1.0:free" {
		t.Fatalf("expected recent connected model openrouter/recursive/flint-v1.0:free, got %q", got)
	}
}

func TestPickModelForProviderUsesRecentBeforeStarter(t *testing.T) {
	cfg, dataDir := isolateModelEnv(t)
	RecordRecentModel(dataDir, "gemini/gemini-2.5-flash")
	RecordRecentModel(dataDir, "openrouter/recursive/flint-v1.0:free")

	// Connecting gemini again should pick its recent model, not overwrite with starter.
	got := PickModelForProvider(cfg, dataDir, "gemini", nil)
	if got != "gemini/gemini-2.5-flash" {
		t.Fatalf("expected provider recent model gemini/gemini-2.5-flash, got %q", got)
	}

	// Connecting a provider with no recent model falls back to its starter model.
	gotOpenAI := PickModelForProvider(cfg, dataDir, "openai", nil)
	if want := ai.DefaultModelForProvider("openai"); gotOpenAI != want {
		t.Fatalf("expected openai starter %q, got %q", want, gotOpenAI)
	}
}

func TestFallsBackToSessionModelsAndConnectedProvider(t *testing.T) {
	cfg, dataDir := isolateModelEnv(t)
	t.Setenv("OPENROUTER_API_KEY", "or-key")

	// No tui-state.json; uses connected session model first.
	gotSess := ResolveInitial(ResolveOptions{
		Cfg:           cfg,
		DataDir:       dataDir,
		SessionModels: []string{"anthropic/claude-sonnet-5-5", "openrouter/qwen/qwen3-coder:free"},
	})
	if gotSess != "openrouter/qwen/qwen3-coder:free" {
		t.Fatalf("expected connected session model openrouter/qwen/qwen3-coder:free, got %q", gotSess)
	}

	// With neither tui-state nor sessions, picks connected provider's starter model.
	gotStarter := ResolveInitial(ResolveOptions{Cfg: cfg, DataDir: dataDir})
	if want := ai.DefaultModelForProvider("openrouter"); gotStarter != want {
		t.Fatalf("expected connected openrouter starter model %q, got %q", want, gotStarter)
	}
}
