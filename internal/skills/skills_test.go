package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadAndFindSkills(t *testing.T) {
	user := t.TempDir()
	proj := t.TempDir()

	// Nested SKILL.md under user dir
	if err := os.MkdirAll(filepath.Join(user, "review"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(user, "review", "SKILL.md"), []byte(`---
name: code-review
description: Deep PR review helper
disable-model-invocation: true
---
Check edge cases carefully.`), 0o644); err != nil {
		t.Fatal(err)
	}

	// Project skill overriding user skill with same name, plus top-level .md skill
	if err := os.MkdirAll(filepath.Join(proj, "override"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "override", "SKILL.md"), []byte(`---
name: code-review
description: Project specific reviewer
---
Project review guide.`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, "quick.md"), []byte("---\ndescription: Quick checklist\n---\nCheck tests."), 0o644); err != nil {
		t.Fatal(err)
	}

	// Hidden directories must be ignored
	if err := os.MkdirAll(filepath.Join(proj, ".hidden"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj, ".hidden", "SKILL.md"), []byte("hidden"), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded := Load(user, proj)
	if len(loaded) != 3 {
		t.Fatalf("expected 3 loaded skills (excluding .hidden), got %d: %+v", len(loaded), loaded)
	}

	sk, ok := Find(loaded, "code-review")
	if !ok {
		t.Fatal("expected to find code-review skill")
	}
	if sk.Source != "project" || !strings.Contains(sk.Body, "Project review guide.") {
		t.Fatalf("expected project skill to override user skill, got %+v", sk)
	}

	qk, ok := Find(loaded, "quick")
	if !ok || qk.Description != "Quick checklist" {
		t.Fatalf("expected top-level .md skill, got %+v ok=%v", qk, ok)
	}
}
