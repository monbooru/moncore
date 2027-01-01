//go:build !windows

package desktop

import (
	"os/exec"
	"syscall"
)

// OwnTree, called before Start, is what lets KillTree reach the children of
// cmd: a wrapper script's, or the interpreter of a one-file build.
func OwnTree(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func KillTree(cmd *exec.Cmd) error {
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
