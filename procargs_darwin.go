package main

import (
	"bytes"
	"encoding/binary"
	"errors"

	"golang.org/x/sys/unix"
)

func processLaunch(pid int) (args, env []string, err error) {
	b, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, nil, err
	}
	return parseProcargs(b)
}

func parseProcargs(b []byte) (args, env []string, err error) {
	bad := errors.New("cannot read how the process was started")
	if len(b) < 4 {
		return nil, nil, bad
	}
	argc := int(binary.LittleEndian.Uint32(b))
	_, rest, ok := bytes.Cut(b[4:], []byte{0})
	if !ok || argc < 1 {
		return nil, nil, bad
	}
	rest = bytes.TrimLeft(rest, "\x00")
	for range argc {
		arg, tail, ok := bytes.Cut(rest, []byte{0})
		if !ok {
			return nil, nil, bad
		}
		args, rest = append(args, string(arg)), tail
	}
	for {
		kv, tail, ok := bytes.Cut(rest, []byte{0})
		if !ok || len(kv) == 0 {
			break
		}
		env, rest = append(env, string(kv)), tail
	}
	if len(env) == 0 {
		return nil, nil, bad
	}
	return args, env, nil
}
