//go:build !windows

package main

import (
	"io"
	"os"
)

func linkDir(src, dst string) error {
	return os.Symlink(src, dst)
}

func linkFile(src, dst string, _ io.Writer) error {
	return os.Symlink(src, dst)
}
