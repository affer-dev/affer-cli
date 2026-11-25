package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/affer-dev/affer/internal/ai"
	"github.com/affer-dev/affer/internal/config"
	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/schema"
)

// cmdModels implements `affer models`.
func (c *CLI) cmdModels(args []string) int {
	provider := ""
	all := false
	asJSON := false
	refresh := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--provider":
			if i+1 >= len(args) {
				fmt.Fprintln(c.err(), "affer models: --provider requires a value")
				return ExitUsage
			}
			i++
			provider = args[i]
		case a == "--all":
			all = true
		case a == "--json":
			asJSON = true
		case a == "--refresh":
			refresh = true
		default:
			fmt.Fprintf(c.err(), "affer models: unknown flag %q\n", a)
			return ExitUsage
		}
	}

	cfg, err := c.loadConfig()
	if err != nil {
		fmt.Fprintf(c.err(), "affer: %v\n", err)
		return ExitError
	}
	if provider == "" {
		provider = cfg.Model.Provider
	}
	if provider == "" {
		fmt.Fprintln(c.err(), "affer models: no provider configured; use --provider")
		return ExitUsage
	}

	catalog := ai.LoadCatalog(cfg.Data.Directory)
	if catalog == nil {
		catalog = map[string]schema.ModelPrice{}
	}
	if refresh || len(catalog) == 0 {
		fetched := c.fetchCatalog(cfg, provider)
		for k, v := range fetched {
			catalog[k] = v
		}
		// Always include the builtin preset entries so `affer models`
		// works offline; the fetch result is merged on top.
		for k, v := range builtinCatalog(provider) {
			if _, ok := catalog[k]; !ok {
				catalog[k] = v
			}
		}
		_ = ai.SaveCatalog(cfg.Data.Directory, catalog)
	}

	var keys []string
	for k := range catalog {
		if strings.HasPrefix(k, provider+"/") {
			keys = append(keys, k)
		}
	}
	if all {
		for k := range catalog {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		fmt.Fprintf(c.out(), "no models for provider %q in catalog\n", provider)
		return ExitOK
	}
	if asJSON {
		out := map[string]schema.ModelPrice{}
		for _, k := range keys {
			out[k] = catalog[k]
		}
		enc := json.NewEncoder(c.out())
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return ExitOK
	}
	for _, k := range keys {
		p := catalog[k]
		fmt.Fprintf(c.out(), "%s  ctx=%d  in=$%.2f/1M  out=$%.2f/1M\n", k, p.ContextWindow, p.Input, p.Output)
	}
	return ExitOK
}

// fetchCatalog attempts a live /models fetch from the provider; failures
// are non-fatal (offline environments fall back to builtins).
func (c *CLI) fetchCatalog(cfg *config.Config, provider string) map[string]schema.ModelPrice {
	auth, _ := config.LoadAuth(paths.AuthPath())
	var provCfg *config.ProviderConfig
	if cfg != nil {
		provCfg = cfg.Providers[provider]
	}
	aiCfg := aiProviderConfig(provider, provCfg)
	if aiCfg.BaseURL == "" {
		return nil
	}
	if !aiCfg.NoAuth && aiCfg.APIKey == "" {
		if rr := config.ResolveKey(provider, cfg, auth, paths.AuthPath()); rr.Key != "" {
			aiCfg.APIKey = rr.Key
		}
	}
	url := strings.TrimSuffix(aiCfg.BaseURL, "/") + "/models"
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	if aiCfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+aiCfg.APIKey)
	}
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body); err != nil {
		return nil
	}
	out := map[string]schema.ModelPrice{}
	for _, m := range body.Data {
		if m.ID == "" {
			continue
		}
		out[provider+"/"+m.ID] = schema.ModelPrice{ContextWindow: 128000, DefaultMaxTokens: 4096}
	}
	return out
}

// builtinCatalog returns preset model entries for a provider.
func builtinCatalog(provider string) map[string]schema.ModelPrice {
	out := map[string]schema.ModelPrice{}
	if _, ok := ai.Presets[provider]; ok {
		switch provider {
		case "anthropic":
			out["anthropic/claude-sonnet-5-5"] = schema.ModelPrice{
				Input: 3, Output: 15, ContextWindow: 200000, DefaultMaxTokens: 8192,
				CanReason: true, SupportsAttachments: true,
			}
		case "openai":
			out["openai/gpt-4o"] = schema.ModelPrice{
				Input: 2.5, Output: 10, ContextWindow: 128000, DefaultMaxTokens: 4096,
				CanReason: false, SupportsAttachments: true,
			}
		case "groq":
			out["groq/openai/gpt-oss-20b"] = schema.ModelPrice{
				Input: 0.1, Output: 0.5, ContextWindow: 131072, DefaultMaxTokens: 8192,
			}
		}
	}
	return out
}

var _ = time.Now
var _ = os.Getenv
