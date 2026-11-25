package tui

import (
	"testing"
)

func TestParseInputEmpty(t *testing.T) {
	for _, s := range []string{"", "   ", "\n", "  \n\n"} {
		p := ParseInput(s)
		if p.Kind != InputEmpty {
			t.Errorf("%q: want empty, got %d", s, p.Kind)
		}
	}
}

func TestParseInputPrompt(t *testing.T) {
	p := ParseInput("fix the bug")
	if p.Kind != InputPrompt || p.Text != "fix the bug" {
		t.Errorf("bad: %+v", p)
	}
}

func TestParseInputMultiline(t *testing.T) {
	p := ParseInput("line1\nline2")
	if p.Kind != InputMultiline || p.Text != "line1\nline2" {
		t.Errorf("bad: %+v", p)
	}
}

func TestParseInputSlash(t *testing.T) {
	cases := []struct {
		in, name, args string
	}{
		{"/help", "help", ""},
		{"/HELP", "help", ""},
		{"/theme catppuccin", "theme", "catppuccin"},
		{"/export   /tmp/out.md  ", "export", "/tmp/out.md"},
		{"/project:fix now", "project:fix", "now"},
	}
	for _, c := range cases {
		p := ParseInput(c.in)
		if p.Kind != InputSlash || p.Name != c.name || p.Args != c.args {
			t.Errorf("%q: got kind=%d name=%q args=%q", c.in, p.Kind, p.Name, p.Args)
		}
	}
}

func TestParseInputTrailingNewlineIsNotMultiline(t *testing.T) {
	p := ParseInput("/help\n")
	if p.Kind != InputSlash || p.Name != "help" {
		t.Errorf("bad: %+v", p)
	}
}
