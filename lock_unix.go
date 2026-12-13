//go:build !windows

package main

import (
	"os"
	"syscall"
)

// lockFile takes an exclusive lock on f without waiting. The lock belongs to
// the open file, so a child that inherits f holds it until it exits.
func lockFile(f *os.File) bool {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) == nil
}
