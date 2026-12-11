//go:build unix

package jfsclient

import (
	"os/exec"
	"syscall"
)

func detachMountProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
