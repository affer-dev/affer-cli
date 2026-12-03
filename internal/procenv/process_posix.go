//go:build !windows

package procenv

import (
	"os/exec"
	"syscall"
)

// PrepareTree puts the child in its own process group so the whole tree can
// be terminated later. Call before cmd.Start.
func PrepareTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// KillTree terminates the child and descendants best-effort.
func KillTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
