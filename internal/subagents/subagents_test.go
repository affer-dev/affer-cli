package subagents

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFrontmatterParse(t *testing.T) {
	d := parseContent(`---
name: refactorer
description: refactors code
tools: [read, grep, edit]
model: anthropic/claude-sonnet-5-5
maxRounds: 8
---
You refactor carefully.
`, "project")
	if d.Name != "refactorer" || d.Description != "refactors code" || d.MaxRounds != 8 {
		t.Errorf("meta wrong: %+v", d)
	}
	if len(d.Tools) != 3 || d.Tools[0] != "read" {
		t.Errorf("tools wrong: %v", d.Tools)
	}
	if !strings.Contains(d.System, "You refactor carefully.") {
		t.Errorf("system wrong: %q", d.System)
	}
}

func TestNameValidation(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, Definition{Name: "sub/dir", System: "x"}); err == nil {
		t.Error("/ in name must be rejected")
	}
	if err := Save(dir, Definition{Name: "..", System: "x"}); err == nil {
		t.Error(".. in name must be rejected")
	}
	if err := Save(dir, Definition{Name: "ok-agent", System: "body"}); err != nil {
		t.Errorf("valid save failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "ok-agent.md")); err != nil {
		t.Error("file not written")
	}
}

func TestLoadAllPrecedence(t *testing.T) {
	user := t.TempDir()
	proj := t.TempDir()
	os.WriteFile(filepath.Join(user, "a.md"), []byte("user version"), 0o644)
	os.WriteFile(filepath.Join(proj, "a.md"), []byte("project version"), 0o644)
	os.WriteFile(filepath.Join(proj, "b.md"), []byte("only project"), 0o644)
	agents := LoadAll(user, proj)
	byName := map[string]Definition{}
	for _, a := range agents {
		byName[a.Name] = a
	}
	if byName["a"].Source != "project" || !strings.Contains(byName["a"].System, "project version") {
		t.Errorf("project must override user: %+v", byName["a"])
	}
	if _, ok := byName["task"]; !ok {
		t.Error("builtin task agent missing")
	}
	if _, ok := byName["b"]; !ok {
		t.Error("project-only agent missing")
	}
}

func TestInvalidNamesNeverLoad(t *testing.T) {
	proj := t.TempDir()
	os.WriteFile(filepath.Join(proj, "bad..md"), []byte("---\nname: bad/..x\n---\nbody"), 0o644)
	agents := LoadAll("", proj)
	for _, a := range agents {
		if strings.ContainsAny(a.Name, `/\`) || strings.Contains(a.Name, "..") {
			t.Errorf("invalid name loaded: %q", a.Name)
		}
	}
}

func TestDelete(t *testing.T) {
	dir := t.TempDir()
	Save(dir, Definition{Name: "temp", System: "x"})
	if err := Delete(dir, "temp"); err != nil {
		t.Errorf("delete failed: %v", err)
	}
	if err := Delete(dir, "../escape"); err == nil {
		t.Error("path traversal in delete must fail")
	}
}

func TestRoundBudgetsAreNotSilentlyClamped(t *testing.T) {
	dir := t.TempDir()
	if err := Save(dir, Definition{Name: "deep", MaxRounds: 75, System: "Investigate."}); err != nil {
		t.Fatal(err)
	}
	def, ok := Get("", dir, "deep")
	if !ok || def.MaxRounds != 75 {
		t.Fatalf("explicit helper limit was clamped: %+v", def)
	}
	if got := parseContent("A task.", "project").MaxRounds; got != DefaultMaxRounds || got <= 10 {
		t.Fatalf("unexpected default helper budget: %d", got)
	}
	if got := Builtin().MaxRounds; got != DefaultMaxRounds {
		t.Fatalf("builtin and custom defaults differ: %d", got)
	}
}
