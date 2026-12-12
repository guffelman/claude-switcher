//go:build !windows

package sessions

import "syscall"

var deviceOf = func(path string) (uint64, bool) {
	var st syscall.Stat_t
	if syscall.Lstat(path, &st) != nil {
		return 0, false
	}
	return uint64(st.Dev), true
}
