package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

// Junctions need no admin rights or Developer Mode, unlike symlinks.
func linkDir(src, dst string) error {
	out, err := exec.Command("cmd", "/c", "mklink", "/J", dst, src).CombinedOutput()
	if err != nil {
		return fmt.Errorf("mklink /J: %s", out)
	}
	return nil
}

func linkFile(src, dst string, log io.Writer) error {
	if os.Symlink(src, dst) == nil {
		return nil
	}
	fmt.Fprintf(log, "copied %s instead of linking it (symlinks need Developer Mode); later edits to the original won't carry over\n", src)
	return copyFile(src, dst)
}
