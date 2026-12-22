//go:build !unix

package engine

import "os/exec"

// preparePostScriptCommand is a no-op on platforms without Unix process
// groups.
func preparePostScriptCommand(cmd *exec.Cmd) {}

// killPostScriptCommand terminates the script process.
func killPostScriptCommand(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
