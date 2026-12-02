package ai

import (
	"regexp"
	"strings"
)

// Model contracts checked against the providers' reasoning/thinking guides on
// 2026-12-01. Only documented model limits are applied; unknown model IDs retain
// the requested effort so future releases are not silently downgraded.
// https://developers.openai.com/api/docs/guides/reasoning
// https://platform.claude.com/docs/en/build-with-claude/effort
// https://ai.google.dev/gemini-api/docs/thinking
var modelSnapshotSuffix = regexp.MustCompile(`-(?:\d{4}-\d{2}-\d{2}|\d{8})$`)

func effortModelID(model string) string {
	return modelSnapshotSuffix.ReplaceAllString(strings.ToLower(model), "")
}

// ultra is a harness preference, not an API effort value.
func apiEffort(effort string) string {
	if effort == "ultra" {
		return "max"
	}
	return effort
}

func openAIReasoningEffort(provider, model, effort string) string {
	effort = apiEffort(effort)
	if effort == "" {
		return ""
	}
	// OpenRouter has its own normalized effort contract, including max.
	// https://openrouter.ai/docs/guides/best-practices/reasoning-tokens
	if provider == "openrouter" {
		return effort
	}
	id := strings.TrimPrefix(effortModelID(model), "openai/")
	switch id {
	case "o1-mini", "o1-preview":
		return ""
	case "gpt-4", "gpt-4-turbo", "gpt-4-turbo-preview", "gpt-4-vision-preview", "gpt-4-32k",
		"gpt-4o", "gpt-4o-mini", "gpt-4o-search-preview", "gpt-4o-mini-search-preview", "chatgpt-4o-latest",
		"gpt-4.1", "gpt-4.1-mini", "gpt-4.1-nano", "gpt-3.5-turbo", "gpt-3.5-turbo-16k":
		return ""
	case "gpt-5-pro":
		return "high"
	case "gpt-5.2-pro", "gpt-5.4-pro", "gpt-5.5-pro":
		switch effort {
		case "none", "minimal", "low":
			return "medium"
		case "max":
			return "xhigh"
		}
	case "o1", "o3", "o3-mini", "o4-mini", "gpt-oss-20b", "gpt-oss-120b",
		"gpt-5.1", "gpt-5.1-codex", "gpt-5.1-codex-mini", "gpt-5-codex":
		switch effort {
		case "minimal":
			return "low"
		case "xhigh", "max":
			return "high"
		case "none":
			if id != "gpt-5.1" {
				return "low"
			}
		}
	case "gpt-5", "gpt-5-mini", "gpt-5-nano":
		switch effort {
		case "none":
			return "minimal"
		case "xhigh", "max":
			return "high"
		}
	case "gpt-5.1-codex-max", "gpt-5.2", "gpt-5.2-codex", "gpt-5.3-codex",
		"gpt-5.4", "gpt-5.4-mini", "gpt-5.4-nano", "gpt-5.5":
		if effort == "max" {
			return "xhigh"
		}
		if effort == "minimal" {
			return "low"
		}
	case "gpt-6-astra", "gpt-6.1-sol", "gpt-6.2-astra", "gpt-6.2-sol":
		if effort == "none" || effort == "minimal" {
			return "low"
		}
	case "gpt-5.6-sol", "gpt-5.6-terra", "gpt-5.6-luna", "gpt-6-sol", "gpt-6-luna", "gpt-6.1-terra":
		if effort == "minimal" {
			return "low"
		}
	}
	return effort
}

func claudeAdaptiveThinkingModel(model string) bool {
	id := effortModelID(model)
	switch id {
	case "claude-opus-4", "claude-opus-4-0", "claude-opus-4-1", "claude-opus-4-5",
		"claude-sonnet-4", "claude-sonnet-4-0", "claude-sonnet-4-5", "claude-haiku-4-5":
		return false
	}
	if strings.HasPrefix(id, "claude-3") || strings.HasPrefix(id, "claude-2") || strings.HasPrefix(id, "claude-instant") {
		return false
	}
	return strings.HasPrefix(id, "claude-")
}

func claudeOutputEffort(model, effort string) string {
	id := effortModelID(model)
	if effort == "" || !claudeAdaptiveThinkingModel(model) && id != "claude-opus-4-5" {
		return ""
	}
	effort = apiEffort(effort)
	if effort == "minimal" || effort == "none" {
		return "low"
	}
	if id == "claude-opus-4-5" && (effort == "max" || effort == "xhigh") {
		return "high"
	}
	if effort == "xhigh" && (id == "claude-opus-4-6" || id == "claude-sonnet-4-6" || id == "claude-mythos-preview") {
		return "high"
	}
	return effort
}

func adaptiveClaudeEffort(model, effort string) string {
	if !claudeAdaptiveThinkingModel(model) {
		return ""
	}
	return claudeOutputEffort(model, effort)
}

// The provider routes these deprecated IDs to their replacements as of
// 2026-12-01. Keep accepting the IDs, using the replacement's thinking contract.
func geminiThinkingModel(model string) string {
	switch id := strings.TrimPrefix(strings.ToLower(model), "models/"); id {
	case "gemini-2.5-pro":
		return "gemini-3.8-flash"
	case "gemini-2.5-flash":
		return "gemini-3.5-flash-lite"
	case "gemini-3.5-flash":
		return "gemini-3.6-flash"
	default:
		return id
	}
}

func geminiUsesThinkingBudget(model string) bool {
	return strings.HasPrefix(geminiThinkingModel(model), "gemini-2.5-")
}

func geminiThinkingLevel(model, effort string) string {
	effort = apiEffort(effort)
	id := geminiThinkingModel(model)
	switch id {
	case "gemini-4-hydrogen", "gemini-4-neon":
		if effort == "max" {
			return "xhigh"
		}
		if effort == "minimal" || effort == "none" {
			return "low"
		}
	case "gemini-4-carbon", "gemini-4-argon", "gemini-3.8-flash", "gemini-3.1-pro-preview", "gemini-3.1-pro-preview-customtools":
		if effort == "max" || effort == "xhigh" {
			return "high"
		}
		if effort == "minimal" || effort == "none" {
			return "low"
		}
	case "gemini-3-pro-preview":
		switch effort {
		case "none", "minimal":
			return "low"
		case "medium", "xhigh", "max":
			return "high"
		}
	case "gemini-3.1-flash-lite-image":
		if effort == "low" || effort == "none" {
			return "minimal"
		}
		if effort == "medium" || effort == "xhigh" || effort == "max" {
			return "high"
		}
	case "gemini-3.6-flash", "gemini-3.5-flash-lite", "gemini-3.1-flash-lite", "gemini-3-flash-preview":
		if effort == "max" || effort == "xhigh" {
			return "high"
		}
		if effort == "none" {
			return "minimal"
		}
	}
	if effort == "max" {
		// MAX is not a generateContent ThinkingLevel enum value. Future
		// models receive XHIGH rather than inheriting an older HIGH cap.
		return "xhigh"
	}
	return effort
}
