package ai

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/affer-dev/affer/internal/tools"
)

func TestReadContinuationSurvivesProviderReplay(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "large.txt"), []byte(strings.Repeat(strings.Repeat("x", 180)+"\n", 2000)), 0o644); err != nil {
		t.Fatal(err)
	}
	result := tools.NewRegistry().Run(&tools.Context{Root: dir}, "read", `{"path":"large.txt"}`)
	if result.IsErr || !strings.Contains(result.Output, "Continue with read offset=") {
		t.Fatalf("missing read continuation: err=%v", result.IsErr)
	}
	if replay := capReplay(result.Output); replay != result.Output {
		t.Fatal("read page was truncated on replay; its continuation would skip unseen content")
	}
}
