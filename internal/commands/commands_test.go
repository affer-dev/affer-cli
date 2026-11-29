package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadNamespacing(t *testing.T) {
	user := t.TempDir()
	proj := t.TempDir()
	os.MkdirAll(filepath.Join(user, "sub"), 0o755)
	os.WriteFile(filepath.Join(user, "simple.md"), []byte("do simple"), 0o644)
	os.WriteFile(filepath.Join(user, "sub", "deep.md"), []byte("deep"), 0o644)
	os.WriteFile(filepath.Join(proj, "fix.md"), []byte("---\ndescription: fix stuff\n---\nbody here"), 0o644)

	cmds := Load(user, proj)
	names := map[string]Command{}
	for _, c := range cmds {
		names[c.Name] = c
	}
	if _, ok := names["user:simple"]; !ok {
		t.Errorf("user:simple missing: %+v", names)
	}
	if _, ok := names["user:sub:deep"]; !ok {
		t.Errorf("user:sub:deep missing")
	}
	if _, ok := names["project:fix"]; !ok {
		t.Errorf("project:fix missing")
	}
	if names["project:fix"].Description != "fix stuff" {
		t.Errorf("description not parsed: %q", names["project:fix"].Description)
	}
}

func TestExpandArguments(t *testing.T) {
	cmd := Command{Name: "x", Body: "run $ARGUMENTS with $NAME"}
	out, err := Expand(cmd, ExpandOptions{Args: "fast mode"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "run fast mode with x") {
		t.Errorf("expansion wrong: %q", out)
	}
}

func TestExpandFileBounded(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "notes.md"), []byte("file body"), 0o644)
	cmd := Command{Name: "x", Body: "@notes.md"}
	out, _ := Expand(cmd, ExpandOptions{ProjectRoot: root})
	if !strings.Contains(out, "file body") {
		t.Errorf("in-root import failed: %q", out)
	}
	cmd2 := Command{Name: "x", Body: "@/etc/passwd"}
	out2, _ := Expand(cmd2, ExpandOptions{ProjectRoot: root})
	if strings.Contains(out2, "root:") {
		t.Errorf("escape must be refused: %q", out2)
	}
}

func TestExpandShellGate(t *testing.T) {
	cmd := Command{Name: "x", Body: "HEAD: !`echo hi`"}
	allowed := 0
	out, _ := Expand(cmd, ExpandOptions{
		ProjectRoot:  t.TempDir(),
		ConfirmShell: func(c string) bool { allowed++; return true },
	})
	if !strings.Contains(out, "hi") || allowed != 1 {
		t.Errorf("shell expansion failed: %q", out)
	}
	// declined
	out2, _ := Expand(cmd, ExpandOptions{
		ProjectRoot:  t.TempDir(),
		ConfirmShell: func(c string) bool { return false },
	})
	if strings.Contains(out2, "hi") && !strings.Contains(out2, "declined") {
		t.Errorf("declined shell still ran: %q", out2)
	}
	// nil gate = refuse
	out3, _ := Expand(cmd, ExpandOptions{ProjectRoot: t.TempDir()})
	if !strings.Contains(out3, "declined") {
		t.Errorf("nil gate must refuse: %q", out3)
	}
}

func TestLiteralReplacementNoRegexExpansion(t *testing.T) {
	// $1 and $& in args must not trigger regex-style substitution
	cmd := Command{Name: "x", Body: "value: $ARGUMENTS"}
	out, _ := Expand(cmd, ExpandOptions{Args: "$& $1 weird"})
	if !strings.Contains(out, "value: $& $1 weird") {
		t.Errorf("literal replacement violated: %q", out)
	}
}

func TestExpandPositionalBoundaryAndMetadata(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "deploy.md"), []byte(`---
description: Deploy service
argument-hint: "<env> <notes...>"
agent: ops
model: anthropic/claude-sonnet-4
---
Target: $1
Notes: $2
Keep: $PORTFOLIO value=$PORT`), 0o644)

	cmds := Load("", dir)
	if len(cmds) != 1 {
		t.Fatalf("want 1 command, got %d", len(cmds))
	}
	c := cmds[0]
	if c.ArgHint != "<env> <notes...>" || c.Agent != "ops" || c.Model != "anthropic/claude-sonnet-4" {
		t.Fatalf("metadata not parsed cleanly: %+v", c)
	}

	out, err := Expand(c, ExpandOptions{Args: `prod "rollout fast" PORT=8080`})
	if err != nil {
		t.Fatal(err)
	}
	want := "Target: prod\nNotes: rollout fast PORT=8080\nKeep: $PORTFOLIO value=8080"
	if out != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}

	// Templates without placeholders auto-append trailing args
	plain := Command{Name: "plain", Body: "Analyze carefully."}
	out2, err := Expand(plain, ExpandOptions{Args: "focus on auth"})
	if err != nil {
		t.Fatal(err)
	}
	if out2 != "Analyze carefully.\n\nfocus on auth" {
		t.Fatalf("auto-append mismatch: %q", out2)
	}
}
