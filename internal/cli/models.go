package cli

import (
	"context"
	"encoding/json"
	"fmt"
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
		if active := c.resolveModel(cfg, "", nil); active != "" {
			provider, _ = ai.ParseModelRef(active)
		}
	}
	if provider == "" && !all {
		fmt.Fprintln(c.out(), "no connected providers or configured model (use --provider, --all, or `affer auth login <provider>`)")
		return ExitOK
	}

	catalog := ai.EffectiveCatalog(cfg.Data.Directory)
	if catalog == nil {
		catalog = map[string]schema.ModelPrice{}
	}
	// Configured custom IDs are discoverable even when the provider has no
	// builtin catalog entry. Their price remains explicitly unknown.
	if provider != "" {
		if p := cfg.Providers[provider]; p != nil {
			for _, id := range p.Models {
				id = strings.TrimSpace(id)
				if id == "" {
					continue
				}
				if pref, bare := ai.ParseModelRef(id); pref == provider && bare != "" {
					id = bare
				}
				ref := provider + "/" + id
				if _, ok := catalog[ref]; !ok {
					catalog[ref] = schema.ModelPrice{ContextWindow: 200000, DefaultMaxTokens: 8192, PricingUnknown: true}
				}
			}
		}
	}
	if refresh || len(catalog) == 0 {
		fetched := c.fetchCatalog(cfg, provider)
		if len(fetched) > 0 {
			// /models commonly omits rates and capability fields. Merge partial
			// records so refresh cannot erase authoritative builtin/cache data or
			// turn a known paid model into a free one.
			catalog = ai.MergeCatalog(catalog, fetched)
			_ = ai.SaveCatalog(cfg.Data.Directory, catalog)
		}
	}

	var keys []string
	if all {
		for k := range catalog {
			keys = append(keys, k)
		}
	} else {
		for k := range catalog {
			if strings.HasPrefix(k, provider+"/") {
				keys = append(keys, k)
			}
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
		if p.PricingUnknown {
			fmt.Fprintf(c.out(), "%s  ctx=%d  pricing=unknown\n", k, p.ContextWindow)
			continue
		}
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
	if !aiCfg.NoAuth && aiCfg.APIKey == "" {
		if rr := config.ResolveKey(provider, cfg, auth, paths.AuthPath()); rr.Key != "" {
			aiCfg.APIKey = rr.Key
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return ai.FetchCatalog(ctx, aiCfg)
}
