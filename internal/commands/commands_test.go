package commands

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsPathsStayLiteralAndExpansionsAreBounded(t *testing.T) {
	got := SplitArgs(`C:\work\file.go "C:\work dir\file.go" plain\ value`)
	want := []string{`C:\work\file.go`, `C:\work dir\file.go`, "plain value"}
	if len(got) != len(want) {
		t.Fatalf("tokens = %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("token %d = %q, want %q", i, got[i], want[i])
		}
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "huge.txt"), []byte(strings.Repeat("x", 256*1024+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := Expand(Command{Name: "x", Body: "@huge.txt"}, ExpandOptions{ProjectRoot: root})
	if err != nil || !strings.Contains(out, "exceeds 256 KiB") {
		t.Fatalf("unbounded import: %q, %v", out, err)
	}
	buf := &syncOut{}
	n, err := buf.Write([]byte(strings.Repeat("x", 512*1024)))
	if n != 512*1024 || err != nil || buf.b.Len() != 256*1024 || !buf.truncated {
		t.Fatalf("capture: n=%d bytes=%d truncated=%v err=%v", n, buf.b.Len(), buf.truncated, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = Expand(Command{Name: "x", Body: "!`echo must-not-run`"}, ExpandOptions{Context: ctx, ConfirmShell: func(string) bool { t.Fatal("canceled expansion ran"); return true }})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation = %v", err)
	}
}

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

func TestExpandArgumentsCannotCreateDirectives(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "secret.txt"), []byte("TOP SECRET"), 0o644)
	ran := 0
	confirm := func(string) bool { ran++; return true }
	cmd := Command{Name: "x", Body: "Review:\n$ARGUMENTS"}
	out, err := Expand(cmd, ExpandOptions{ProjectRoot: root, Args: "@secret.txt\n!`echo pwned`", ConfirmShell: confirm})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "TOP SECRET") || strings.Contains(out, "pwned\n") || ran != 0 {
		t.Fatalf("arguments were expanded as directives (ran=%d): %q", ran, out)
	}
	if !strings.Contains(out, "@secret.txt") || !strings.Contains(out, "!`echo pwned`") {
		t.Fatalf("arguments should stay literal: %q", out)
	}
}

func TestExpandDirectivesNeverSeeArguments(t *testing.T) {
	root := t.TempDir()
	os.WriteFile(filepath.Join(root, "tmpl.md"), []byte("keep $ARGUMENTS and $1 literal"), 0o644)
	var seen []string
	cmd := Command{Name: "x", Body: "@tmpl.md\nlog: !`echo $1`\nargs: $1"}
	out, _ := Expand(cmd, ExpandOptions{ProjectRoot: root, Args: "main", ConfirmShell: func(c string) bool {
		seen = append(seen, c)
		return false
	}})
	if len(seen) != 1 || seen[0] != "echo $1" {
		t.Fatalf("shell gate saw %q, want the unsubstituted template command", seen)
	}
	if !strings.Contains(out, "keep $ARGUMENTS and $1 literal") {
		t.Fatalf("imported file content must not be substituted: %q", out)
	}
	if !strings.Contains(out, "args: main") {
		t.Fatalf("plain template lines still substitute: %q", out)
	}
}

func TestExpandShellKeepsIndentAndHandlesEdgeCases(t *testing.T) {
	cmd := Command{Name: "x", Body: "  - HEAD: !`echo hi` and !`echo there`\n!`\n!``\ntext"}
	out, _ := Expand(cmd, ExpandOptions{ProjectRoot: t.TempDir(), ConfirmShell: func(string) bool { return true }})
	lines := strings.Split(out, "\n")
	if lines[0] != "  - HEAD: hi and there" {
		t.Fatalf("indented inline commands mangled: %q", lines[0])
	}
	if lines[1] != "!`" || lines[2] != "!``" || lines[3] != "text" {
		t.Fatalf("empty shell markers must stay literal: %q", out)
	}
}
