//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func launch(path string, args, env []string) error {
	return syscall.Exec(path, append([]string{path}, args...), env)
}

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
