package tui

import (
	"os"
	"testing"
)

func TestAllThemesHaveNonZeroPalettes(t *testing.T) {
	for _, name := range ThemeNames() {
		th := NewTheme(builtinPalettes[name], false)
		p := th.Palette
		for _, c := range []string{p.Accent, p.Secondary, p.Dim, p.Warning, p.Error, p.Success, p.Border, p.Text, p.Bg} {
			if c == "" {
				t.Errorf("theme %s has an empty color", name)
			}
		}
		if p.Name != name {
			t.Errorf("theme %s palette name mismatch: %s", name, p.Name)
		}
	}
}

func TestGetThemeUnknownFallsBack(t *testing.T) {
	th := GetTheme("nope")
	if th.Palette.Name != "affer" {
		t.Errorf("want fallback to affer, got %s", th.Palette.Name)
	}
}

func TestNoColorYieldsZeroColors(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	th := GetTheme("catppuccin")
	if !th.NoColor {
		t.Error("NoColor not detected")
	}
	p := th.Palette
	for _, c := range []string{p.Accent, p.Secondary, p.Dim, p.Warning, p.Error, p.Success, p.Border, p.Text, p.Bg} {
		if c != "" {
			t.Errorf("NO_COLOR but color %q set", c)
		}
	}
	// Rendered output must not contain ANSI escapes.
	out := renderAssistantText("plain **text**", th, 80)
	for _, b := range out {
		if b == '\x1b' {
			t.Errorf("NO_COLOR output contains escape sequences: %q", out)
			break
		}
	}
}

func TestNoColorZeroValueEnv(t *testing.T) {
	os.Setenv("NO_COLOR", "")
	defer os.Unsetenv("NO_COLOR")
	if NoColor() {
		t.Error("empty NO_COLOR should not disable color")
	}
}
