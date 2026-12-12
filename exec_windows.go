package main

import "os"

// Windows has no exec(2), so the command runs as a child.
func launch(path string, args, env []string) error {
	code, err := runChild(path, args, env)
	if err != nil {
		return err
	}
	os.Exit(code)
	return nil
}
