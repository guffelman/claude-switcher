package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

func processLaunch(pid int) (args, env []string, err error) {
	read := func(name string) ([]string, error) {
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/%s", pid, name))
		if err != nil {
			return nil, err
		}
		return strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00"), nil
	}
	if args, err = read("cmdline"); err != nil {
		return nil, nil, err
	}
	if env, err = read("environ"); err != nil {
		return nil, nil, err
	}
	if args[0] == "" || env[0] == "" {
		return nil, nil, errors.New("cannot read how the process was started")
	}
	return args, env, nil
}
