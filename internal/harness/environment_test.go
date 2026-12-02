package harness

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRuntimeContextWithoutGit(t *testing.T) {
	t.Setenv("PATH", "")
	dir := t.TempDir()
	got := RuntimeContext(context.Background(), dir, dir)
	for _, expected := range []string{"OS: " + runtime.GOOS, "Working directory:", "Project directory:",
		time.Now().Format("2006-01-02"), "Git status: unavailable"} {
		if !strings.Contains(got, expected) {
			t.Errorf("runtime context missing %q: %s", expected, got)
		}
	}
	if runtime.GOOS == "windows" && !strings.Contains(got, "Git Bash") {
		t.Fatal("Windows context must identify Git Bash")
	}
}

func TestRuntimeContextIncludesGitState(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git unavailable")
	}
	dir := t.TempDir()
	if out, err := exec.Command("git", "init", "--quiet", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	_ = os.WriteFile(filepath.Join(dir, "pending.txt"), []byte("work in progress"), 0o644)
	got := RuntimeContext(context.Background(), dir, dir)
	if !strings.Contains(got, "?? pending.txt") || !utf8.ValidString(got) {
		t.Fatalf("missing uncommitted state: %s", got)
	}
}

func TestRuntimeSnapshotBoundsOutput(t *testing.T) {
	var out snapshotBuffer
	input := []byte(strings.Repeat("界", 10000))
	n, err := out.Write(input)
	if err != nil || n != len(input) || out.Len() > 6000 || !out.truncated {
		t.Fatalf("git output capture is not bounded: wrote=%d, retained=%d, truncated=%v, err=%v",
			n, out.Len(), out.truncated, err)
	}
	_, _ = out.Write(input)
	if out.Len() > 6000 {
		t.Fatal("repeated writes exceeded the capture limit")
	}
}
