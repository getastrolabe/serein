package main

import (
	"os/exec"
	"syscall"
)

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// minimized says whether the program that started this one asked for a
// minimized window.
func minimized() bool {
	const showMinimized, minimize, showMinNoActive = 2, 6, 7
	var s syscall.StartupInfo
	if syscall.GetStartupInfo(&s) != nil || s.Flags&syscall.STARTF_USESHOWWINDOW == 0 {
		return false
	}
	return s.ShowWindow == showMinimized || s.ShowWindow == minimize || s.ShowWindow == showMinNoActive
}
