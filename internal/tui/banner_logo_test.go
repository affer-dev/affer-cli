package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

func TestBannerLogoFeaturesAndAlignment(t *testing.T) {
	if len(bannerLogo) != 7 {
		t.Fatalf("logo has %d lines, want 7", len(bannerLogo))
	}
	width := ansi.StringWidth(bannerLogo[0][0].text)
	for i, line := range bannerLogo {
		var plain strings.Builder
		w := 0
		for _, seg := range line {
			plain.WriteString(seg.text)
			w += ansi.StringWidth(seg.text)
		}
		if w != width {
			t.Errorf("logo line %d width = %d, want %d: %q", i, w, width, plain.String())
		}
	}
	plain := ""
	for _, line := range bannerLogo {
		for _, seg := range line {
			plain += seg.text
		}
	}
	for _, want := range []string{"╭╮  ╭╮", "●  ●", "╰──╯", "█", "╰─╯╰─╯"} {
		if !strings.Contains(plain, want) {
			t.Errorf("logo missing %q: %q", want, plain)
		}
	}
}

func TestBannerLogoTonesUseGreyAndOrange(t *testing.T) {
	for _, name := range ThemeNames() {
		t.Run(name, func(t *testing.T) {
			th := NewTheme(builtinPalettes[name], false)
			tones := bannerLogoTones(th)
			accent := lipgloss.Color(th.Palette.Accent)
			grey := lipgloss.Color(th.Palette.UserBar)
			ink := lipgloss.Color(th.Palette.SelectFg)
			checks := []struct {
				tone logoTone
				fg   lipgloss.TerminalColor
				bg   lipgloss.TerminalColor
			}{
				{logoOutline, accent, lipgloss.Color(th.Palette.Surface)},
				{logoFill, accent, grey},
				{logoCursor, ink, accent},
				{logoMuted, lipgloss.Color(th.Palette.Dim), lipgloss.Color(th.Palette.Surface)},
			}
			for _, c := range checks {
				st := tones[c.tone]
				if got := st.GetForeground(); got != c.fg {
					t.Errorf("%s tone %d foreground = %v, want %v", name, c.tone, got, c.fg)
				}
				if got := st.GetBackground(); got != c.bg {
					t.Errorf("%s tone %d background = %v, want %v", name, c.tone, got, c.bg)
				}
			}
			for _, banned := range []lipgloss.Color{
				lipgloss.Color(th.Palette.Success),
				lipgloss.Color(th.Palette.Strong),
				lipgloss.Color(th.Palette.Tool),
			} {
				for _, tone := range []logoTone{logoOutline, logoFill, logoCursor, logoMuted} {
					st := tones[tone]
					if st.GetForeground() == banned || st.GetBackground() == banned {
						t.Errorf("%s tone %d uses off-palette color %v", name, tone, banned)
					}
				}
			}
		})
	}
}

func TestBannerLogoRendersUnderNoColor(t *testing.T) {
	th := NewTheme(builtinPalettes["affer"], true)
	in := BannerInfo{AppName: "affer", Version: "0.0.3", Model: "test/model", Cwd: "/repo"}
	out := RenderBanner(in, th, 80)
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("no-color banner contains ANSI: %q", out)
	}
	for _, want := range []string{"●  ●", "╰──╯", "█"} {
		if !strings.Contains(out, want) {
			t.Errorf("no-color banner missing %q", want)
		}
	}
}
