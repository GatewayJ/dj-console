//go:build !unix

package jfsclient

import "os/exec"

func detachMountProcess(*exec.Cmd) {}
