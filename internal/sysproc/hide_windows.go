//go:build windows

package sysproc

import (
	"os/exec"
	"syscall"
)

// HideWindow prevents spawned CLI tools from flashing a console window on Windows.
func HideWindow(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}
