package main

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
)

// runChild runs a command attached to this terminal and returns its exit status.
// Ctrl+C reaches the child directly through the shared terminal; the switcher only waits.
func runChild(path string, args, env []string) (int, error) {
	cmd := exec.Command(path, args...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	signal.Ignore(os.Interrupt)

	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 0, err
}
