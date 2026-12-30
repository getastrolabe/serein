//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// detach keeps Ctrl-C for the first process.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

func minimized() bool { return false }
