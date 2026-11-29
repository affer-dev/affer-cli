package commands

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func findGitBash() string {
	if gitPath, err := exec.LookPath("git"); err == nil {
		root := filepath.Dir(filepath.Dir(gitPath))
		for _, sub := range []string{filepath.Join("bin", "bash.exe"), filepath.Join("usr", "bin", "bash.exe")} {
			cand := filepath.Join(root, sub)
			if _, err := os.Stat(cand); err == nil {
				return cand
			}
		}
	}
	for _, cand := range []string{
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
		`C:\msys64\usr\bin\bash.exe`,
	} {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	if p, err := exec.LookPath("bash.exe"); err == nil {
		low := strings.ToLower(p)
		if !strings.Contains(low, "windowsapps") && !strings.HasSuffix(low, `\system32\bash.exe`) {
			return p
		}
	}
	return "bash.exe"
}

func shellExec(ctx context.Context, command, dir string) *exec.Cmd {
	bin := "bash"
	if runtime.GOOS == "windows" {
		bin = findGitBash()
	}
	c := exec.CommandContext(ctx, bin, "-c", command)
	if dir != "" {
		c.Dir = dir
	}
	return c
}
