package main

import (
	"errors"
	"os"
	"os/exec"
	"os/signal"
)

// Windows has no exec(2), so claude runs as a child. Ctrl+C reaches it
// directly through the shared console; the switcher only waits.
func launch(path string, args, env []string) error {
	cmd := exec.Command(path, args...)
	cmd.Env = env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	signal.Ignore(os.Interrupt)

	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		os.Exit(exit.ExitCode())
	}
	if err != nil {
		return err
	}
	os.Exit(0)
	return nil
}
