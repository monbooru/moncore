package desktop

import (
	"os/exec"
	"strconv"
)

func OwnTree(*exec.Cmd) {}

// KillTree has taskkill walk the tree: Windows has no process group to signal.
func KillTree(cmd *exec.Cmd) error {
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	HideConsole(kill)
	if kill.Run() == nil {
		return nil
	}
	return cmd.Process.Kill()
}
