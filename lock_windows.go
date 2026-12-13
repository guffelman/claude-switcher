package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// lockFile takes an exclusive lock on f without waiting. Windows locks stay
// with this process, which runs Claude as a child, so the lock lasts until Claude exits.
// Windows enforces locks on reads and writes from other handles, so the locked
// byte sits far past any data the file will hold.
func lockFile(f *os.File) bool {
	ol := windows.Overlapped{Offset: 0xFFFFFFFF, OffsetHigh: 0x7FFFFFFF}
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol) == nil
}
