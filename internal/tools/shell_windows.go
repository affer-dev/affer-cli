//go:build windows

package tools

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func findBash() string {
	if gitPath, err := exec.LookPath("git"); err == nil {
		root := filepath.Dir(filepath.Dir(gitPath))
		for _, sub := range []string{filepath.Join("bin", "bash.exe"), filepath.Join("usr", "bin", "bash.exe")} {
			cand := filepath.Join(root, sub)
			if _, err := os.Stat(cand); err == nil {
				return cand
			}
		}
	}
	var cands []string
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		cands = append(cands, filepath.Join(pf, "Git", "bin", "bash.exe"), filepath.Join(pf, "Git", "usr", "bin", "bash.exe"))
	}
	if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
		cands = append(cands, filepath.Join(pf86, "Git", "bin", "bash.exe"), filepath.Join(pf86, "Git", "usr", "bin", "bash.exe"))
	}
	if la := os.Getenv("LocalAppData"); la != "" {
		cands = append(cands, filepath.Join(la, "Programs", "Git", "bin", "bash.exe"))
	}
	if up := os.Getenv("UserProfile"); up != "" {
		cands = append(cands, filepath.Join(up, "scoop", "apps", "git", "current", "bin", "bash.exe"))
	}
	if pd := os.Getenv("ProgramData"); pd != "" {
		cands = append(cands, filepath.Join(pd, "chocolatey", "lib", "git", "tools", "bin", "bash.exe"))
	}
	cands = append(cands,
		`C:\Program Files\Git\bin\bash.exe`,
		`C:\Program Files\Git\usr\bin\bash.exe`,
		`C:\msys64\usr\bin\bash.exe`,
	)
	for _, cand := range cands {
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

// procAttrGroup on Windows sets CREATE_NEW_PROCESS_GROUP; full tree lifecycle
// is managed by a Windows Job Object created in assignProcessGroup.
func procAttrGroup() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP}
}

type procGroup struct {
	mu  sync.Mutex
	job windows.Handle
}

func assignProcessGroup(cmd *exec.Cmd) *procGroup {
	pg := &procGroup{}
	if cmd == nil || cmd.Process == nil {
		return pg
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return pg
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return pg
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = windows.CloseHandle(job)
		return pg
	}
	defer windows.CloseHandle(proc)
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		_ = windows.CloseHandle(job)
		return pg
	}
	pg.job = job
	return pg
}

func (pg *procGroup) kill(cmd *exec.Cmd) {
	if pg != nil {
		pg.mu.Lock()
		job := pg.job
		pg.job = 0
		pg.mu.Unlock()
		if job != 0 {
			_ = windows.TerminateJobObject(job, 1)
			_ = windows.CloseHandle(job)
			return
		}
	}
	killProcessGroup(cmd)
}

func (pg *procGroup) release() {
	if pg == nil {
		return
	}
	pg.mu.Lock()
	job := pg.job
	pg.job = 0
	pg.mu.Unlock()
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	// taskkill /T kills the whole tree as a fallback when Job Object assignment fails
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
