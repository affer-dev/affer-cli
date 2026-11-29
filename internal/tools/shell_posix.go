//go:build !windows

package tools

import (
	"os/exec"
	"syscall"
)

func findBash() string {
	return "bash"
}

// procAttrGroup sets a POSIX process group so timeouts kill children too.
func procAttrGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

type procGroup struct{}

func assignProcessGroup(*exec.Cmd) *procGroup { return &procGroup{} }

func (pg *procGroup) kill(cmd *exec.Cmd) {
	killProcessGroup(cmd)
}

func (pg *procGroup) release() {}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// negative pid kills the whole group
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
