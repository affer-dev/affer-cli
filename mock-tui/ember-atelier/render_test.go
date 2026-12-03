package main

import (
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestSnapshotsRespectWidthAndHeight(t *testing.T) {
	scenes := []string{"welcome", "transcript", "connect", "commands"}
	for _, width := range []int{40, 48, 56, 72, 110, 130} {
		for _, sceneName := range scenes {
			t.Run(sceneName+"/"+strconv.Itoa(width), func(t *testing.T) {
				frame, err := snapshotForScene(sceneName, width, 30, true)
				if err != nil {
					t.Fatal(err)
				}
				lines := splitLines(frame)
				if len(lines) != 30 {
					t.Fatalf("height = %d, want 30", len(lines))
				}
				for i, line := range lines {
					if got := ansi.StringWidth(line); got != width {
						t.Fatalf("line %d width = %d, want %d: %q", i, got, width, line)
					}
				}
			})
		}
	}
}

func TestSceneContentInvariants(t *testing.T) {
	tests := []struct {
		scene string
		want  []string
	}{
		{"welcome", []string{"affer v0.0.3 · ember atelier", "Welcome back, arkyyf!", "Tips for getting started", "/help", "Ask anything"}},
		{"transcript", []string{"fix the failing layout tests", "read", "edit", "The regression is spacing, not structure.", "diff — visual language"}},
		{"connect", []string{"Connect an integration", "POPULAR", "Google Gemini", "PROVIDERS", "Configure key enter"}},
		{"commands", []string{"Commands", "/add-dir <dir>", "/connect", "Select enter", "Complete tab"}},
	}
	for _, tt := range tests {
		t.Run(tt.scene, func(t *testing.T) {
			frame, err := snapshotForScene(tt.scene, 110, 34, true)
			if err != nil {
				t.Fatal(err)
			}
			plain := ansi.Strip(frame)
			for _, want := range tt.want {
				if !strings.Contains(plain, want) {
					t.Errorf("%s snapshot missing %q", tt.scene, want)
				}
			}
			for _, structural := range []string{"context 0 tokens", "bypass permissions on", "/model", "/session"} {
				if !strings.Contains(plain, structural) {
					t.Errorf("%s snapshot missing persistent chrome %q", tt.scene, structural)
				}
			}
		})
	}
}

func TestThemeTokensAreComplete(t *testing.T) {
	p := emberAtelierPalette
	tokens := map[string]string{
		"accent": p.Accent, "dim": p.Dim, "secondary": p.Secondary,
		"warning": p.Warning, "error": p.Error, "success": p.Success,
		"border": p.Border, "text": p.Text, "surface": p.Surface,
		"select foreground": p.SelectFg, "tool": p.Tool,
	}
	for name, value := range tokens {
		if strings.TrimSpace(value) == "" {
			t.Errorf("empty %s token", name)
		}
	}
	th := NewTheme(p, true)
	if !th.NoColor {
		t.Error("NoColor theme did not retain NoColor flag")
	}
	if th.Palette.Accent != "" {
		t.Error("NoColor palette should strip accent color")
	}
}
