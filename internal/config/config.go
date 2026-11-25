// Package config loads, validates, merges and mutates affer.json
// configuration with layered precedence and JSONC support.
package config

// Default model identifiers baked into the binary.
const (
	DefaultModel      = "anthropic/claude-sonnet-5-5"
	DefaultSmallModel = "groq/openai/gpt-oss-20b"
	DefaultTheme      = "affer"
)

// ProviderType enumerates the supported provider kinds.
type ProviderType string

const (
	ProviderAnthropic        ProviderType = "anthropic"
	ProviderOpenAICompatible ProviderType = "openai-compatible"
	ProviderGemini           ProviderType = "gemini"
)

// ValidProviderTypes is the closed set of provider types.
var ValidProviderTypes = []ProviderType{ProviderAnthropic, ProviderOpenAICompatible, ProviderGemini}

// ValidThemes is the closed set of TUI themes.
var ValidThemes = []string{"affer", "catppuccin", "gruvbox", "tokyonight"}

// ModelRef is a model reference: provider id plus model id. It accepts
// either a "provider/id" string or an object {provider, id} in config.
type ModelRef struct {
	Provider string `json:"provider,omitempty"`
	ID       string `json:"id,omitempty"`
}

// String renders "provider/id".
func (m ModelRef) String() string {
	if m.Provider == "" && m.ID == "" {
		return ""
	}
	if m.Provider == "" {
		return m.ID
	}
	if m.ID == "" {
		return m.Provider
	}
	return m.Provider + "/" + m.ID
}

// IsZero reports whether the reference is unset.
func (m ModelRef) IsZero() bool { return m.Provider == "" && m.ID == "" }

// ParseModelRef splits "provider/id" on the first slash.
func ParseModelRef(s string) ModelRef {
	for i := 0; i < len(s); i++ {
		if s[i] == '/' {
			return ModelRef{Provider: s[:i], ID: s[i+1:]}
		}
	}
	return ModelRef{Provider: s}
}

// AgentConfig is one agent slot tuning.
type AgentConfig struct {
	Model           ModelRef `json:"model,omitempty"`
	MaxTokens       int      `json:"maxTokens,omitempty"`
	ReasoningEffort string   `json:"reasoningEffort,omitempty"`
}

// ProviderConfig is one provider endpoint definition.
type ProviderConfig struct {
	Type     ProviderType      `json:"type,omitempty"`
	BaseURL  string            `json:"baseURL,omitempty"`
	APIKey   string            `json:"apiKey,omitempty"`
	Disabled bool              `json:"disabled,omitempty"`
	Models   []string          `json:"models,omitempty"`
	Headers  map[string]string `json:"headers,omitempty"` // ${VAR} expanded at resolve time
}

// ResolveHeaders returns headers with ${VAR} references expanded from
// the current environment; unset variables expand to the empty string.
func (p *ProviderConfig) ResolveHeaders(environ func(string) string) map[string]string {
	if p == nil {
		return nil
	}
	get := environ
	if get == nil {
		get = getenv
	}
	out := make(map[string]string, len(p.Headers))
	for k, v := range p.Headers {
		out[k] = expandEnvVars(v, get)
	}
	return out
}

// PermissionsRules is the rule list triple.
type PermissionsRules struct {
	Allow []string `json:"allow,omitempty"`
	Ask   []string `json:"ask,omitempty"`
	Deny  []string `json:"deny,omitempty"`
}

// PermissionsConfig controls tool gating.
type PermissionsConfig struct {
	Modes                 map[string]string `json:"modes,omitempty"`
	BashAllow             []string          `json:"bashAllow,omitempty"`
	Rules                 PermissionsRules  `json:"rules,omitempty"`
	AdditionalDirectories []string          `json:"additionalDirectories,omitempty"`
	DefaultMode           string            `json:"defaultMode,omitempty"`
}

// TUIConfig is terminal UI appearance.
type TUIConfig struct {
	Theme string `json:"theme,omitempty"`
}

// ShellConfig overrides the shell used to run commands.
type ShellConfig struct {
	Path string   `json:"path,omitempty"`
	Args []string `json:"args,omitempty"`
}

// BashConfig tunes the bash tool.
type BashConfig struct {
	Banned          []string `json:"banned,omitempty"`
	SafeRead        []string `json:"safeRead,omitempty"`
	DefaultTimeoutMs int     `json:"defaultTimeoutMs,omitempty"`
	MaxTimeoutMs     int     `json:"maxTimeoutMs,omitempty"`
}

// MCPServerConfig is one MCP server entry. Recognized fields are typed;
// anything else lands in Extra and survives file round-trips.
type MCPServerConfig struct {
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	URL     string            `json:"url,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Extra   map[string]any    `json:"-"`
}

// DataConfig is the data directory override.
type DataConfig struct {
	Directory string `json:"directory,omitempty"`
}

// Config is the fully resolved affer configuration.
type Config struct {
	Schema       string                      `json:"$schema,omitempty"`
	Model        ModelRef                    `json:"model"`
	SmallModel   ModelRef                    `json:"smallModel"`
	Agents       map[string]AgentConfig      `json:"agents,omitempty"`
	Providers    map[string]*ProviderConfig  `json:"providers,omitempty"`
	Permissions  PermissionsConfig           `json:"permissions,omitempty"`
	ContextPaths []string                    `json:"contextPaths,omitempty"`
	AutoCompact  bool                        `json:"autoCompact"`
	TUI          TUIConfig                   `json:"tui,omitempty"`
	Shell        ShellConfig                 `json:"shell,omitempty"`
	Bash         BashConfig                  `json:"bash,omitempty"`
	MCPServers   map[string]*MCPServerConfig `json:"mcpServers,omitempty"`
	LSP          map[string]map[string]any   `json:"lsp,omitempty"`
	Hooks        map[string]any              `json:"hooks,omitempty"`
	Data         DataConfig                  `json:"data,omitempty"`
}

// TopLevelKeys is the closed set of accepted affer.json top-level keys.
var TopLevelKeys = map[string]bool{
	"$schema": true, "model": true, "smallModel": true, "agents": true,
	"providers": true, "permissions": true, "contextPaths": true,
	"autoCompact": true, "tui": true, "shell": true, "bash": true,
	"mcpServers": true, "lsp": true, "hooks": true, "data": true,
}

// DefaultBannedCommands is the baseline bash blocklist.
var DefaultBannedCommands = []string{"curl", "wget", "nc"}

const (
	DefaultBashTimeoutMs = 120000
	DefaultBashMaxMs     = 600000
)

// NewDefault returns the builtin default configuration.
func NewDefault() *Config {
	return &Config{
		Model:      ParseModelRef(DefaultModel),
		SmallModel: ParseModelRef(DefaultSmallModel),
		AutoCompact: true,
		TUI:        TUIConfig{Theme: DefaultTheme},
		Bash: BashConfig{
			Banned:           append([]string(nil), DefaultBannedCommands...),
			DefaultTimeoutMs: DefaultBashTimeoutMs,
			MaxTimeoutMs:     DefaultBashMaxMs,
		},
	}
}

func getenv(k string) string { return "" }
