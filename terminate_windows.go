package main

import "errors"

func terminate(int) error {
	return errors.New("reload works on macOS and Linux")
}
