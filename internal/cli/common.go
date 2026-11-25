package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/affer-dev/affer/internal/ai"
	"github.com/affer-dev/affer/internal/config"
	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/schema"
)

// loadConfig builds the effective config honoring --config/--data-dir.
func (c *CLI) loadConfig() (*config.Config, error) {
	cfg, err := config.Load(config.Options{ExtraPath: c.Config})
	if err != nil {
		return nil, err
	}
	if c.DataDir != "" {
		cfg.Data.Directory = c.DataDir
	}
	return cfg, nil
}

// dbPath returns the session database path for cfg, creating the dir.
func dbPath(cfg *config.Config) string {
	return paths.DefaultDBPath(cfg.Data.Directory)
}

// aiProviderConfig maps a config provider entry to an ai.ProviderConfig.
func aiProviderConfig(name string, p *config.ProviderConfig) ai.ProviderConfig {
	out := ai.ProviderConfig{Name: name}
	if p != nil {
		out.Type = string(p.Type)
		out.BaseURL = p.BaseURL
		out.APIKey = p.APIKey
		out.Headers = p.ResolveHeaders(os.Getenv)
		out.Disabled = p.Disabled
		out.Models = map[string]schema.ModelPrice{}
	}
	if preset, ok := ai.Presets[name]; ok {
		if out.Type == "" {
			out.Type = preset.Type
		}
		if out.BaseURL == "" {
			out.BaseURL = preset.BaseURL
		}
		if out.EnvVar == "" {
			out.EnvVar = preset.EnvVar
		}
		out.NoAuth = preset.NoAuth
	}
	if out.Type == "" {
		out.Type = "openai-compatible"
	}
	return out
}

// resolveProvider builds a provider for a "provider/model" reference,
// resolving the API key via env -> auth.json -> config literal.
func (c *CLI) resolveProvider(cfg *config.Config, modelRef string) (ai.Provider, schema.ModelPrice, error) {
	providerName, modelID := ai.ParseModelRef(modelRef)
	if providerName == "" {
		return nil, schema.ModelPrice{}, fmt.Errorf("model %q is missing a provider prefix (want provider/model)", modelRef)
	}
	auth, _ := config.LoadAuth(paths.AuthPath())
	provCfg, hasProv := cfg.Providers[providerName]
	aiCfg := aiProviderConfig(providerName, provCfg)
	if hasProv && provCfg != nil && provCfg.Disabled {
		return nil, schema.ModelPrice{}, fmt.Errorf("provider %q is disabled in config", providerName)
	}
	if !aiCfg.NoAuth && aiCfg.APIKey == "" {
		rr := config.ResolveKey(providerName, cfg, auth, paths.AuthPath())
		if rr.Key == "" {
			hint := aiCfg.EnvVar
			if hint == "" {
				hint = "AFFER_" + upper(providerName) + "_API_KEY"
			}
			return nil, schema.ModelPrice{}, fmt.Errorf("no API key for provider %q; set %s or run `affer auth login %s`", providerName, hint, providerName)
		}
		aiCfg.APIKey = rr.Key
	}
	prov, err := ai.NewProvider(aiCfg)
	if err != nil {
		return nil, schema.ModelPrice{}, err
	}
	price := modelPrice(cfg, aiCfg, providerName, modelID)
	return prov, price, nil
}

// modelPrice looks up pricing from the catalog then provider overrides.
func modelPrice(cfg *config.Config, aiCfg ai.ProviderConfig, providerName, modelID string) schema.ModelPrice {
	catalog := ai.LoadCatalog(cfg.Data.Directory)
	if p, ok := catalog[providerName+"/"+modelID]; ok {
		return p
	}
	if p, ok := aiCfg.Models[modelID]; ok {
		return p
	}
	return schema.ModelPrice{ContextWindow: 200000, DefaultMaxTokens: 8192}
}

func upper(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if r >= 'a' && r <= 'z' {
			r -= 32
		}
		out = append(out, r)
	}
	return string(out)
}

// writeJSONLine writes v as one compact JSON line.
func writeJSONLine(w *os.File, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = w.Write(append(data, '\n'))
	return err
}

// isTTY reports whether f is an interactive terminal.
func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}

// projectDir returns the effective project directory.
func projectDir() string {
	if root := paths.FindProjectRoot("."); root != "" {
		return root
	}
	wd, _ := os.Getwd()
	return wd
}

// aiPrice aliases schema.ModelPrice (readability at call sites).
type aiPrice = schema.ModelPrice

// resolveVia resolves any model ref against cfg, falling back to the
// primary provider's credentials for empty refs.
func resolveVia(cfg *config.Config, modelRef string) (ai.Provider, schema.ModelPrice, error) {
	if modelRef == "" {
		modelRef = cfg.Model.String()
	}
	providerName, _ := ai.ParseModelRef(modelRef)
	auth, _ := config.LoadAuth(paths.AuthPath())
	provCfg := cfg.Providers[providerName]
	aiCfg := aiProviderConfig(providerName, provCfg)
	if !aiCfg.NoAuth && aiCfg.APIKey == "" {
		rr := config.ResolveKey(providerName, cfg, auth, paths.AuthPath())
		if rr.Key == "" {
			return nil, schema.ModelPrice{}, fmt.Errorf("no API key for provider %q; set %s", providerName, envHint(cfg, providerName))
		}
		aiCfg.APIKey = rr.Key
	}
	prov, err := ai.NewProvider(aiCfg)
	if err != nil {
		return nil, schema.ModelPrice{}, err
	}
	catalog := ai.LoadCatalog(cfg.Data.Directory)
	price := schema.ModelPrice{ContextWindow: 200000, DefaultMaxTokens: 8192}
	if p, ok := catalog[modelRef]; ok {
		price = p
	}
	return prov, price, nil
}

// expandHome expands a leading ~ in paths.
func expandHome(p string) string {
	if p == "~" || filepath.IsAbs(p) || len(p) < 2 || p[:2] != "~/" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[2:])
}
