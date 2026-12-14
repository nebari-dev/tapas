//go:build unix

package chatbridge

import (
	"os/exec"
	"syscall"
)

// ownGroup runs cmd in a process group of its own, and has its cancel stop
// the whole group: pdftotext and anything it starts.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
