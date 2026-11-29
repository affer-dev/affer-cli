package ai

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/affer-dev/affer/internal/schema"
)

// catalogTTL is how long a saved catalog stays fresh.
const catalogTTL = 12 * time.Hour

type catalogFile struct {
	UpdatedAt int64                        `json:"updatedAt"`
	Prices    map[string]schema.ModelPrice `json:"prices"`
}

// LoadCatalog reads dataDir/model-catalog.json, returning nil when the file
// is missing, corrupt or older than the 12h TTL.
func LoadCatalog(dataDir string) map[string]schema.ModelPrice {
	if dataDir == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "model-catalog.json"))
	if err != nil {
		return nil
	}
	var cf catalogFile
	if err := json.Unmarshal(raw, &cf); err != nil {
		return nil
	}
	if cf.UpdatedAt <= 0 || time.Since(time.Unix(cf.UpdatedAt, 0)) > catalogTTL {
		return nil
	}
	if len(cf.Prices) == 0 {
		return nil
	}
	return cf.Prices
}

// SaveCatalog writes the price map to dataDir/model-catalog.json atomically.
func SaveCatalog(dataDir string, prices map[string]schema.ModelPrice) error {
	if dataDir == "" {
		return os.ErrInvalid
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return err
	}
	cf := catalogFile{UpdatedAt: time.Now().Unix(), Prices: prices}
	raw, err := json.Marshal(cf)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dataDir, "model-catalog-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	_ = tmp.Sync()
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, 0o644); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, filepath.Join(dataDir, "model-catalog.json"))
}

// DefaultModelForProvider returns the recommended starter model ref for a preset provider.
func DefaultModelForProvider(provider string) string {
	switch provider {
	case "anthropic":
		return "anthropic/claude-sonnet-5-5"
	case "gemini":
		return "gemini/gemini-3.8-flash"
	case "openai":
		return "openai/gpt-4o"
	case "groq":
		return "groq/openai/gpt-oss-20b"
	case "deepseek":
		return "deepseek/deepseek-chat"
	case "openrouter":
		return "openrouter/anthropic/claude-sonnet-4.5"
	case "ollama":
		return "ollama/llama3.2"
	default:
		return ""
	}
}

// BuiltinCatalog returns built-in preset model pricing entries for provider.
func BuiltinCatalog(provider string) map[string]schema.ModelPrice {
	out := map[string]schema.ModelPrice{}
	switch provider {
	case "anthropic":
		out["anthropic/claude-sonnet-5-5"] = schema.ModelPrice{
			Input: 3, Output: 15, ContextWindow: 200000, DefaultMaxTokens: 8192,
			CanReason: true, SupportsAttachments: true,
		}
		out["anthropic/claude-sonnet-4-6"] = schema.ModelPrice{
			Input: 3, Output: 15, ContextWindow: 200000, DefaultMaxTokens: 8192,
			CanReason: true, SupportsAttachments: true,
		}
		out["anthropic/claude-opus-4-6"] = schema.ModelPrice{
			Input: 15, Output: 75, ContextWindow: 200000, DefaultMaxTokens: 8192,
			CanReason: true, SupportsAttachments: true,
		}
		out["anthropic/claude-haiku-4-5"] = schema.ModelPrice{
			Input: 1, Output: 5, ContextWindow: 200000, DefaultMaxTokens: 8192,
			CanReason: true, SupportsAttachments: true,
		}
	case "openai":
		out["openai/gpt-4o"] = schema.ModelPrice{
			Input: 2.5, Output: 10, ContextWindow: 128000, DefaultMaxTokens: 4096,
			CanReason: false, SupportsAttachments: true,
		}
		out["openai/gpt-4.1"] = schema.ModelPrice{
			Input: 2, Output: 8, ContextWindow: 1000000, DefaultMaxTokens: 16384,
			CanReason: false, SupportsAttachments: true,
		}
		out["openai/o3-mini"] = schema.ModelPrice{
			Input: 1.1, Output: 4.4, ContextWindow: 200000, DefaultMaxTokens: 16384,
			CanReason: true, SupportsAttachments: false,
		}
		out["openai/o4-mini"] = schema.ModelPrice{
			Input: 1.1, Output: 4.4, ContextWindow: 200000, DefaultMaxTokens: 16384,
			CanReason: true, SupportsAttachments: true,
		}
	case "gemini":
		out["gemini/gemini-4-hydrogen"] = schema.ModelPrice{
			ContextWindow: 1048576, DefaultMaxTokens: 65536,
			CanReason: true, SupportsAttachments: true,
		}
		out["gemini/gemini-4-carbon"] = schema.ModelPrice{
			ContextWindow: 1048576, DefaultMaxTokens: 32768,
			CanReason: true, SupportsAttachments: true,
		}
		out["gemini/gemini-4-argon"] = schema.ModelPrice{
			ContextWindow: 1048576, DefaultMaxTokens: 32768,
			CanReason: true, SupportsAttachments: true,
		}
		out["gemini/gemini-4-neon"] = schema.ModelPrice{
			ContextWindow: 1048576, DefaultMaxTokens: 65536,
			CanReason: true, SupportsAttachments: true,
		}
		out["gemini/gemini-3.8-flash"] = schema.ModelPrice{
			ContextWindow: 1048576, DefaultMaxTokens: 65536,
			CanReason: true, SupportsAttachments: true,
		}
		out["gemini/gemini-3.5-flash"] = schema.ModelPrice{
			ContextWindow: 1048576, DefaultMaxTokens: 65536,
			CanReason: true, SupportsAttachments: true,
		}
		out["gemini/gemini-3.5-flash-lite"] = schema.ModelPrice{
			ContextWindow: 1048576, DefaultMaxTokens: 65536,
			CanReason: false, SupportsAttachments: true,
		}
		out["gemini/gemini-3.1-pro-preview"] = schema.ModelPrice{
			ContextWindow: 1048576, DefaultMaxTokens: 65536,
			CanReason: true, SupportsAttachments: true,
		}
		out["gemini/gemini-2.5-pro"] = schema.ModelPrice{
			Input: 1.25, Output: 10, ContextWindow: 1000000, DefaultMaxTokens: 8192,
			CanReason: true, SupportsAttachments: true,
		}
		out["gemini/gemini-2.5-flash"] = schema.ModelPrice{
			Input: 0.15, Output: 0.6, ContextWindow: 1000000, DefaultMaxTokens: 8192,
			CanReason: true, SupportsAttachments: true,
		}
		out["gemini/gemini-2.5-flash-lite"] = schema.ModelPrice{
			Input: 0.1, Output: 0.4, ContextWindow: 1000000, DefaultMaxTokens: 8192,
			CanReason: true, SupportsAttachments: true,
		}
		out["gemini/gemini-2.0-flash"] = schema.ModelPrice{
			Input: 0.1, Output: 0.4, ContextWindow: 1000000, DefaultMaxTokens: 8192,
			CanReason: false, SupportsAttachments: true,
		}
	case "groq":
		out["groq/openai/gpt-oss-20b"] = schema.ModelPrice{
			Input: 0.1, Output: 0.5, ContextWindow: 131072, DefaultMaxTokens: 8192,
		}
		out["groq/llama-3.3-70b-versatile"] = schema.ModelPrice{
			Input: 0.59, Output: 0.79, ContextWindow: 128000, DefaultMaxTokens: 8192,
		}
	case "deepseek":
		out["deepseek/deepseek-chat"] = schema.ModelPrice{
			Input: 0.27, Output: 1.1, ContextWindow: 65536, DefaultMaxTokens: 8192,
		}
		out["deepseek/deepseek-reasoner"] = schema.ModelPrice{
			Input: 0.55, Output: 2.19, ContextWindow: 65536, DefaultMaxTokens: 8192,
			CanReason: true,
		}
	case "openrouter":
		out["openrouter/anthropic/claude-sonnet-4.5"] = schema.ModelPrice{
			Input: 3, Output: 15, ContextWindow: 200000, DefaultMaxTokens: 8192,
			CanReason: true, SupportsAttachments: true,
		}
		out["openrouter/google/gemini-2.5-pro"] = schema.ModelPrice{
			Input: 1.25, Output: 10, ContextWindow: 1000000, DefaultMaxTokens: 8192,
			CanReason: true, SupportsAttachments: true,
		}
		out["openrouter/deepseek/deepseek-r1"] = schema.ModelPrice{
			Input: 0.55, Output: 2.19, ContextWindow: 64000, DefaultMaxTokens: 8192,
			CanReason: true,
		}
	case "ollama":
		out["ollama/llama3.2"] = schema.ModelPrice{
			ContextWindow: 128000, DefaultMaxTokens: 8192,
		}
		out["ollama/qwen2.5-coder:7b"] = schema.ModelPrice{
			ContextWindow: 32768, DefaultMaxTokens: 8192,
		}
	}
	return out
}

// AllBuiltinCatalog returns built-in model entries across all preset providers.
func AllBuiltinCatalog() map[string]schema.ModelPrice {
	out := map[string]schema.ModelPrice{}
	for name := range Presets {
		for k, v := range BuiltinCatalog(name) {
			out[k] = v
		}
	}
	return out
}

// FetchCatalog queries the provider's /models endpoint to discover live models.
// Non-fatal: returns nil on network/auth errors.
func FetchCatalog(ctx context.Context, cfg ProviderConfig) map[string]schema.ModelPrice {
	if cfg.BaseURL == "" || cfg.Disabled {
		return nil
	}
	provider := cfg.Name
	if provider == "" {
		provider = cfg.Type
	}
	url := strings.TrimSuffix(cfg.BaseURL, "/") + "/models"
	if cfg.Type == "gemini" {
		url = strings.TrimSuffix(cfg.BaseURL, "/") + "/models?pageSize=100"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil
	}
	if cfg.APIKey != "" {
		switch cfg.Type {
		case "anthropic":
			req.Header.Set("x-api-key", cfg.APIKey)
			req.Header.Set("anthropic-version", "2023-06-01")
		case "gemini":
			req.Header.Set("x-goog-api-key", cfg.APIKey)
		default:
			req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
		}
	}
	client := &http.Client{Timeout: 3 * time.Second}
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
		Models []struct {
			Name                       string   `json:"name"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
			InputTokenLimit            int      `json:"inputTokenLimit"`
			OutputTokenLimit           int      `json:"outputTokenLimit"`
		} `json:"models"`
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
	for _, m := range body.Models {
		id := strings.TrimPrefix(m.Name, "models/")
		if id == "" {
			continue
		}
		if len(m.SupportedGenerationMethods) > 0 {
			supportsChat := false
			for _, meth := range m.SupportedGenerationMethods {
				if meth == "generateContent" {
					supportsChat = true
					break
				}
			}
			if !supportsChat {
				continue
			}
		}
		ctxWin := m.InputTokenLimit
		if ctxWin <= 0 {
			ctxWin = 1000000
		}
		maxTok := m.OutputTokenLimit
		if maxTok <= 0 || maxTok > 65536 {
			maxTok = 8192
		}
		out[provider+"/"+id] = schema.ModelPrice{
			ContextWindow:       ctxWin,
			DefaultMaxTokens:    maxTok,
			SupportsAttachments: true,
		}
	}
	return out
}
