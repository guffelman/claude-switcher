//go:build !darwin && !linux

package main

import "errors"

func processLaunch(int) (args, env []string, err error) {
	return nil, nil, errors.New("reload works on macOS and Linux")
}
