package config

import (
	"path/filepath"
	"testing"
)

func TestResponsesProviderLoadsAndResolvesKey(t *testing.T) {
	home, dir := isolate(t)
	write(t, filepath.Join(home, "affer", "affer.json"), `{
		"providers": {
			"responses-relay": {
				"type": "openai-responses",
				"baseURL": "https://relay.example/v1",
				"models": ["gpt-6.1-sol"]
			}
		}
	}`)
	cfg, err := Load(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	provider := cfg.Providers["responses-relay"]
	if provider == nil || provider.Type != ProviderOpenAIResponses || provider.BaseURL != "https://relay.example/v1" {
		t.Fatalf("Responses provider = %+v", provider)
	}
	t.Setenv("AFFER_RESPONSES_RELAY_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "responses-test-key")
	if got := ResolveKey("responses-relay", cfg, AuthStore{}, ""); got.Key != "responses-test-key" || got.Literal {
		t.Fatalf("Responses key resolution = %+v", got)
	}
}

func TestUltraEffortLoadsAndInherits(t *testing.T) {
	home, dir := isolate(t)
	write(t, filepath.Join(home, "affer", "affer.json"), `{
		"agents": {
			"main": {"reasoningEffort": "ultra"},
			"quick": {"reasoningEffort": "low"}
		}
	}`)
	cfg, err := Load(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.AgentTuning("task").ReasoningEffort; got != "ultra" {
		t.Fatalf("helper effort = %q, want ultra", got)
	}
	if got := cfg.AgentTuning("quick").ReasoningEffort; got != "low" {
		t.Fatalf("explicit helper effort = %q, want low", got)
	}
}

func TestAgentTuningInheritsAndOverrides(t *testing.T) {
	cfg := &Config{Agents: map[string]AgentConfig{
		"main":  {MaxTokens: 16384, ReasoningEffort: "high"},
		"quick": {ReasoningEffort: "low"},
		"deep":  {MaxTokens: 32768},
	}}
	for _, tc := range []struct {
		name   string
		tokens int
		effort string
	}{
		{"main", 16384, "high"}, {"", 16384, "high"}, {"task", 16384, "high"},
		{"quick", 16384, "low"}, {"deep", 32768, "high"},
	} {
		got := cfg.AgentTuning(tc.name)
		if got.MaxTokens != tc.tokens || got.ReasoningEffort != tc.effort {
			t.Errorf("slot %q: got %+v, want tokens=%d, effort=%s", tc.name, got, tc.tokens, tc.effort)
		}
	}
	if cfg.Agents["quick"].MaxTokens != 0 || cfg.Agents["deep"].ReasoningEffort != "" {
		t.Fatal("tuning lookup mutated configuration")
	}
	var unset *Config
	if got := unset.AgentTuning("main"); got.MaxTokens != 0 || got.ReasoningEffort != "" {
		t.Fatalf("nil config: %+v", got)
	}
}
