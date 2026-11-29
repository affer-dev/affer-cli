package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsLocalHost(t *testing.T) {
	local := []string{
		"localhost",
		"LOCALHOST",
		"localhost.",
		"localhost:11434",
		"127.0.0.1",
		"127.0.1.1:8080",
		"::1",
		"[::1]:8080",
		"10.0.0.5",
		"192.168.1.42",
		"172.16.0.1",
		"172.31.255.254",
		"ollama.local",
		"llm-box",
	}
	for _, h := range local {
		if !IsLocalHost(h) {
			t.Errorf("IsLocalHost(%q) = false, want true", h)
		}
	}

	remote := []string{
		"",
		"   ",
		"10.attacker.com",
		"127.evil.org",
		"192.168.evil.com",
		"172.16.evil.com",
		"172.32.0.1",
		"172.15.0.1",
		"8.8.8.8",
		"api.openai.com",
		"api.anthropic.com:443",
		"2001:4860:4860::8888",
	}
	for _, h := range remote {
		if IsLocalHost(h) {
			t.Errorf("IsLocalHost(%q) = true, want false", h)
		}
	}
}

func TestFindProjectConfigStopsAtRootAndTemp(t *testing.T) {
	outer := t.TempDir()
	// Outer affer.json above a nested .git repo must not be leaked into subdirs of the repo.
	if err := os.WriteFile(filepath.Join(outer, "affer.json"), []byte(`{"model":"x/y"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(outer, "repo")
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git"), []byte("gitdir: x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := FindProjectConfig(sub); got != "" {
		t.Fatalf("FindProjectConfig escaped .git boundary: %q", got)
	}

	cfgPath := filepath.Join(repo, "affer.json")
	if err := os.WriteFile(cfgPath, []byte(`{"model":"a/b"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := FindProjectConfig(sub); got != cfgPath {
		t.Fatalf("FindProjectConfig = %q, want %q", got, cfgPath)
	}
}

func TestFindProjectRootAbsFallback(t *testing.T) {
	tmp := t.TempDir()
	got := FindProjectRoot(tmp)
	if !filepath.IsAbs(got) {
		t.Fatalf("FindProjectRoot(%q) = %q, want absolute path", tmp, got)
	}
}
