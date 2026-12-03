package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func requireFrameGeometry(t *testing.T, width, height int, surface surfaceMode, theme Theme) string {
	t.Helper()
	out := renderFrame(width, height, surface, theme, 0)
	lines := strings.Split(out, "\n")
	wantHeight := height
	if wantHeight < 24 {
		wantHeight = 24
	}
	wantWidth := width
	if wantWidth < 40 {
		wantWidth = 40
	}
	if len(lines) != wantHeight {
		t.Fatalf("%s frame height = %d lines, want %d", surfaceName(surface), len(lines), wantHeight)
	}
	for i, line := range lines {
		if w := ansi.StringWidth(line); w > wantWidth {
			t.Fatalf("%s frame line %d width = %d, want <= %d: %q", surfaceName(surface), i+1, w, wantWidth, ansi.Strip(line))
		}
	}
	return out
}

func TestFrameWidthInvariants(t *testing.T) {
	for _, noColor := range []bool{false, true} {
		theme := NewTheme(noColor)
		for _, surface := range []surfaceMode{surfaceConsole, surfaceCommands, surfaceConnect} {
			requireFrameGeometry(t, 100, 32, surface, theme)
		}
	}
}

func TestConsoleSurfacePreservesAfferArchitecture(t *testing.T) {
	out := requireFrameGeometry(t, 100, 32, surfaceConsole, NewTheme(true))
	plain := ansi.Strip(out)
	for _, want := range []string{
		"Welcome back, operator!",
		"OPS BRIEFING",
		"run a preflight audit before the release",
		"scan.repository",
		"RELEASE GATE",
		`Ask anything...  try "fix the failing tests"`,
		"shift+tab",
		"/help",
		"/model",
		"/session",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("console frame missing %q", want)
		}
	}
}

func TestCommandSurfaceContent(t *testing.T) {
	out := requireFrameGeometry(t, 100, 32, surfaceCommands, NewTheme(true))
	plain := ansi.Strip(out)
	for _, want := range []string{
		"COMMANDS",
		"/add-dir <dir>",
		"/archive [session-id]",
		"connect a provider API key",
		"Select enter   Complete tab   Close esc",
		"> /",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("commands frame missing %q", want)
		}
	}
}

func TestConnectSurfaceContent(t *testing.T) {
	out := requireFrameGeometry(t, 100, 32, surfaceConnect, NewTheme(true))
	plain := ansi.Strip(out)
	for _, want := range []string{
		"Connect an integration",
		"Popular",
		"Google Gemini",
		"ANTHROPIC_API_KEY",
		"OpenRouter",
		"Providers",
		"Ollama (Local)",
		"Configure key enter   Back esc",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("connect frame missing %q", want)
		}
	}
}

func TestResponsiveWidthsStayInFrame(t *testing.T) {
	theme := NewTheme(false)
	for _, width := range []int{64, 80, 120} {
		for _, surface := range []surfaceMode{surfaceConsole, surfaceCommands, surfaceConnect} {
			requireFrameGeometry(t, width, 34, surface, theme)
		}
	}
}

func TestThemeAccentTokensAreDistinct(t *testing.T) {
	p := neonOperationsPalette
	accents := map[string]string{
		"cyan":    p.Cyan,
		"violet":  p.Violet,
		"magenta": p.Magenta,
	}
	seen := map[string]string{}
	for name, value := range accents {
		if value == "" {
			t.Errorf("%s accent is empty", name)
		}
		if other, exists := seen[value]; exists {
			t.Errorf("%s and %s share accent token %s", other, name, value)
		}
		seen[value] = name
	}
}

func TestRenderIsDeterministic(t *testing.T) {
	theme := NewTheme(false)
	a := renderFrame(100, 32, surfaceConnect, theme, 0)
	b := renderFrame(100, 32, surfaceConnect, theme, 0)
	if a != b {
		t.Fatal("connect frame is not deterministic for a fixed pulse frame")
	}
}
