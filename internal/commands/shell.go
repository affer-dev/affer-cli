package commands

import (
	"context"
	"os/exec"
	"runtime"
	"time"
)

func shellExec(ctx context.Context, command, dir string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.CommandContext(ctx, "bash.exe", "-c", command)
	}
	_ = dir
	_ = time.Second
	c := exec.CommandContext(ctx, "bash", "-c", command)
	c.Dir = dir
	return c
}
