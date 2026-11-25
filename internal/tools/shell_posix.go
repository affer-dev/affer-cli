//go:build !windows

package tools

import (
	"os/exec"
	"syscall"
)

// procAttrGroup sets a POSIX process group so timeouts kill children too.
func procAttrGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	// negative pid kills the whole group
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
