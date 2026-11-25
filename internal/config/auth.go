package config

import (
	"fmt"
	"os"
	"strings"
)

// AuthStore maps provider names to API keys.
type AuthStore map[string]string

// LoadAuth reads the auth.json store at path, enforcing 0600 file mode:
// if the file has group/other permission bits set they are tightened to
// 0600 before reading. A missing file yields an empty store.
func LoadAuth(path string) (AuthStore, error) {
	store := AuthStore{}
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return store, nil
		}
		return nil, err
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, fmt.Errorf("tighten auth file mode: %w", err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	root, perr := parseJSONC(data)
	if perr != nil {
		return nil, fmt.Errorf("parse %s: %v", path, perr)
	}
	for _, k := range root.Keys {
		if v := root.Props[k]; v != nil && v.Kind == kindString {
			store[k] = v.Str
		}
	}
	return store, nil
}

// SaveAuth writes the auth.json store atomically with mode 0600.
func SaveAuth(path string, store AuthStore) error {
	var sb strings.Builder
	sb.WriteString("{\n")
	keys := sortedKeys(store)
	for i, k := range keys {
		keyJSON, _ := jsonQuote(k)
		valJSON, _ := jsonQuote(store[k])
		sb.WriteString("  " + keyJSON + ": " + valJSON)
		if i < len(keys)-1 {
			sb.WriteByte(',')
		}
		sb.WriteByte('\n')
	}
	sb.WriteString("}\n")
	return atomicWrite(path, []byte(sb.String()), 0o600)
}

// ResolveResult reports where a key came from.
type ResolveResult struct {
	Key string
	// Literal is true when the key came from the apiKey field in the
	// config file, so the caller can warn about a plaintext secret.
	Literal bool
}

// presetProviderEnvs maps provider name/type substrings to the preset
// environment variables checked in order.
var presetProviderEnvs = map[string][]string{
	"anthropic":  {"ANTHROPIC_API_KEY"},
	"openai":     {"OPENAI_API_KEY"},
	"gemini":     {"GEMINI_API_KEY", "GOOGLE_API_KEY"},
	"google":     {"GEMINI_API_KEY", "GOOGLE_API_KEY"},
	"groq":       {"GROQ_API_KEY"},
	"deepseek":   {"DEEPSEEK_API_KEY"},
	"openrouter": {"OPENROUTER_API_KEY"},
}

// providerEnvCandidates returns the environment variable names to probe
// for a provider, in priority order: the AFFER_<PROVIDER>_API_KEY
// override first, then preset variables for the provider name and its
// configured type.
func providerEnvCandidates(provider string, cfg *Config) []string {
	upper := strings.ToUpper(strings.ReplaceAll(provider, "-", "_"))
	var out []string
	seen := map[string]bool{}
	add := func(names ...string) {
		for _, n := range names {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	add("AFFER_" + upper + "_API_KEY")

	matches := func(s string) []string {
		for prefix, envs := range presetProviderEnvs {
			if strings.EqualFold(s, prefix) || strings.HasPrefix(strings.ToLower(s), prefix) {
				return envs
			}
		}
		return nil
	}
	add(matches(provider)...)
	if cfg != nil {
		if p, ok := cfg.Providers[provider]; ok && p != nil {
			add(matches(string(p.Type))...)
		}
	}
	return out
}

// ResolveKey resolves the API key for provider: the
// AFFER_<PROVIDER>_API_KEY env var, then preset provider env vars, then
// auth.json, then the literal apiKey in the config (flagged via
// Literal so the caller can warn).
func ResolveKey(provider string, cfg *Config, auth AuthStore, path string) ResolveResult {
	get := os.Getenv
	for _, env := range providerEnvCandidates(provider, cfg) {
		if v := get(env); v != "" {
			return ResolveResult{Key: v}
		}
	}
	if auth == nil && path != "" {
		auth, _ = LoadAuth(path)
	}
	if auth != nil {
		if v, ok := auth[provider]; ok && v != "" {
			return ResolveResult{Key: v}
		}
	}
	if cfg != nil {
		if p, ok := cfg.Providers[provider]; ok && p != nil && p.APIKey != "" {
			return ResolveResult{Key: p.APIKey, Literal: true}
		}
	}
	return ResolveResult{}
}
