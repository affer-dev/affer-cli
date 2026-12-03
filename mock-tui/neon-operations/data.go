package main

const mockModelRef = "openrouter/baidu/ernie-5.5-flash-preview:free"
const mockWorkspace = `C:\Users\arkyyf`

type commandItem struct {
	Name string
	Desc string
	Meta string
}

var mockCommands = []commandItem{
	{Name: "/add-dir <dir>", Desc: "add an additional directory to session context", Meta: "IO·SAFE"},
	{Name: "/agent", Desc: "list configured agents and subagents", Meta: "SYS"},
	{Name: "/archive [session-id]", Desc: "archive the current session", Meta: "STATE"},
	{Name: "/backfill", Desc: "reconcile disk rollouts into SQLite", Meta: "SYNC"},
	{Name: "/clear", Desc: "clear the conversation view", Meta: "VIEW"},
	{Name: "/compact", Desc: "compact the session context", Meta: "MEM"},
	{Name: "/config", Desc: "show effective config", Meta: "SYS"},
	{Name: "/connect", Desc: "connect a provider API key", Meta: "AUTH"},
}

type providerItem struct {
	Name      string
	Badge     string
	Connected bool
	Header    bool
}

var mockProviders = []providerItem{
	{Header: true, Name: "Popular"},
	{Name: "Google Gemini", Badge: "connected · 91ms", Connected: true},
	{Name: "Anthropic", Badge: "ANTHROPIC_API_KEY"},
	{Name: "OpenAI", Badge: "OPENAI_API_KEY"},
	{Name: "OpenRouter", Badge: "connected · 7 routes", Connected: true},
	{Header: true, Name: "Providers"},
	{Name: "DeepSeek", Badge: "DEEPSEEK_API_KEY"},
	{Name: "Groq", Badge: "GROQ_API_KEY"},
	{Name: "Ollama (Local)", Badge: "local / no key", Connected: true},
}
