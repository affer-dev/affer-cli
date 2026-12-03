package main

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func snapshotForTest(scene sceneKind, overlay overlayKind, width, height int) string {
	st := defaultMockState()
	st.scene = scene
	st.overlay = overlay
	if overlay == overlayCommands {
		st.input = "/"
	}
	return renderMock(st, width, height, newTheme(true))
}

func assertCanvasInvariant(t *testing.T, out string, width, height int) {
	t.Helper()
	lines := strings.Split(out, "\n")
	if len(lines) != height {
		t.Fatalf("line count = %d, want %d", len(lines), height)
	}
	for i, ln := range lines {
		if w := ansi.StringWidth(ln); w != width {
			t.Errorf("line %d width = %d, want %d: %q", i, w, width, ansi.Strip(ln))
		}
	}
}

func TestCanvasWidthHeightInvariantAcrossScenes(t *testing.T) {
	for _, tc := range []struct {
		name    string
		scene   sceneKind
		overlay overlayKind
		width   int
		height  int
	}{
		{"welcome_100x32", sceneWelcome, overlayNone, 100, 32},
		{"welcome_80x24", sceneWelcome, overlayNone, 80, 24},
		{"transcript_100x32", sceneTranscript, overlayNone, 100, 32},
		{"commands_100x32", sceneWelcome, overlayCommands, 100, 32},
		{"connect_80x24", sceneWelcome, overlayConnect, 80, 24},
		{"narrow_60x24", sceneWelcome, overlayNone, 60, 24},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := snapshotForTest(tc.scene, tc.overlay, tc.width, tc.height)
			assertCanvasInvariant(t, out, tc.width, tc.height)
		})
	}
}

func TestWelcomePreservesWorkspaceArchitecture(t *testing.T) {
	plain := ansi.Strip(snapshotForTest(sceneWelcome, overlayNone, 100, 32))
	for _, want := range []string{
		"affer v0.0.3",
		"Welcome back, arkyyf!",
		"Focus notes",
		"context 0 tokens · $0.0000",
		"openrouter/baidu/ernie-5.5-flash-preview:free",
		`Ask anything...  try "fix the failing tests"`,
		"▸▸ bypass permissions on",
		"/help",
		"/model",
		"/session",
		"ctrl+p",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("welcome snapshot missing %q", want)
		}
	}
}

func TestConnectAndCommandSurfaces(t *testing.T) {
	connect := ansi.Strip(snapshotForTest(sceneWelcome, overlayConnect, 100, 32))
	for _, want := range []string{
		"Connect an integration",
		"Google Gemini",
		"ANTHROPIC_API_KEY",
		"Ollama (Local)",
		"Configure key enter   Back esc",
	} {
		if !strings.Contains(connect, want) {
			t.Errorf("connect snapshot missing %q", want)
		}
	}

	commands := ansi.Strip(snapshotForTest(sceneWelcome, overlayCommands, 100, 32))
	for _, want := range []string{
		"Commands",
		"/add-dir <dir>",
		"add an additional directory to session context",
		"/connect",
		"Select enter   Complete tab   Close esc",
		"> /▏",
	} {
		if !strings.Contains(commands, want) {
			t.Errorf("command snapshot missing %q", want)
		}
	}
}

func TestTranscriptUsesEditorialMeasureAndToolRows(t *testing.T) {
	plain := ansi.Strip(snapshotForTest(sceneTranscript, overlayNone, 100, 32))
	for _, want := range []string{
		"Tighten the empty-state layout",
		"● read internal/tui/render.go",
		"└ 42 lines inspected",
		"Design decisions",
		"paper only for elevated cards and the composer",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("transcript snapshot missing %q", want)
		}
	}
}
