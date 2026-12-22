//go:build unix

package engine

import (
	"os/exec"
	"syscall"
)

// preparePostScriptCommand puts the script in its own process group so a
// timeout or cancellation also stops processes the script started.
func preparePostScriptCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killPostScriptCommand kills the script's whole process group.
func killPostScriptCommand(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}
