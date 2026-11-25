//go:build windows

package tools

import (
	"os/exec"
	"syscall"
)

// procAttrGroup on Windows uses a CREATE_NEW_PROCESS_GROUP flag so children
// are separable; full job-object control is handled by killProcessGroup.
func procAttrGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: 0x200} // CREATE_NEW_PROCESS_GROUP
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	// taskkill /T kills the whole tree on Windows
	_ = exec.Command("taskkill", "/F", "/T", "/PID", itoa(cmd.Process.Pid)).Run()
	_ = cmd.Process.Kill()
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	neg := i < 0
	if neg {
		i = -i
	}
	var b [20]byte
	pos := len(b)
	for i > 0 {
		pos--
		b[pos] = byte('0' + i%10)
		i /= 10
	}
	if neg {
		pos--
		b[pos] = '-'
	}
	return string(b[pos:])
}
