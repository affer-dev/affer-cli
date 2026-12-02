package harness

import (
	"context"
	"fmt"
	"os/exec"
	"runtime"
	"strings"
	"time"
)

// RuntimeContext records a bounded environment snapshot once per user turn.
// Keep dynamic data separate from the versioned, cacheable harness defaults.
func RuntimeContext(ctx context.Context, root, cwd string) string {
	shell := "Bash"
	if runtime.GOOS == "windows" {
		shell = "Git Bash (Bash syntax, not PowerShell or cmd.exe)"
	}
	now := time.Now()
	text := fmt.Sprintf("[Runtime context at turn start]\nOS: %s/%s\nShell: %s\nProject directory: %q\nWorking directory: %q\nLocal date and time: %s\n",
		runtime.GOOS, runtime.GOARCH, shell, root, cwd, now.Format(time.RFC3339))
	if root == "" {
		return text + "Git status: unavailable (no project directory)."
	}
	gitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(gitCtx, "git", "--no-optional-locks", "status", "--short", "--branch", "--untracked-files=normal", "--", ".")
	cmd.Dir = root
	var out snapshotBuffer
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return text + "Git status: unavailable (not a repository, git unavailable, or status timed out)."
	}
	text += "Git status (snapshot; recheck before committing):\n" + strings.ToValidUTF8(out.String(), "\uFFFD")
	if out.truncated {
		text += "\n[Git status truncated; run a scoped git status for the full details.]"
	}
	return text
}

type snapshotBuffer struct {
	strings.Builder
	truncated bool
}

func (b *snapshotBuffer) Write(p []byte) (int, error) {
	const limit = 6000
	n := len(p)
	if remaining := limit - b.Len(); n > remaining {
		p = p[:remaining]
		b.truncated = true
	}
	_, _ = b.Builder.Write(p)
	return n, nil
}
