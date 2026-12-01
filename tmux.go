package main

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
)

const maxAncestry = 64

// parsePanes reads `tmux list-panes -a -F "#{pane_pid} #{session_name}"` into pane process -> session name.
func parsePanes(out string) map[int]string {
	panes := map[int]string{}
	for _, line := range strings.Split(out, "\n") {
		pid, name, ok := strings.Cut(strings.TrimSpace(line), " ")
		if n, err := strconv.Atoi(pid); ok && err == nil && name != "" {
			panes[n] = name
		}
	}
	return panes
}

// sessionOf finds the tmux session a process runs in: the one whose pane process
// is the process or one of its ancestors.
func sessionOf(pid int, panes map[int]string, parent func(int) int) (string, bool) {
	for depth := 0; pid > 1 && depth < maxAncestry; depth++ {
		if name, ok := panes[pid]; ok {
			return name, true
		}
		pid = parent(pid)
	}
	return "", false
}

func parentPID(pid int) int {
	out, err := exec.Command("ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return n
}

// tmuxSession returns the tmux session a live Claude process runs in, if any.
func tmuxSession(pid int) (string, bool) {
	if runtime.GOOS == "windows" {
		return "", false
	}
	out, err := exec.Command("tmux", "list-panes", "-a", "-F", "#{pane_pid} #{session_name}").Output()
	if err != nil {
		return "", false
	}
	return sessionOf(pid, parsePanes(string(out)), parentPID)
}

// attachTmux shows a running tmux session in this terminal, switching to it when already inside tmux.
func attachTmux(name string) error {
	path, err := exec.LookPath("tmux")
	if err != nil {
		return errors.New("tmux not found on PATH")
	}
	args := []string{"attach-session", "-t", "=" + name}
	if os.Getenv("TMUX") != "" {
		args = []string{"switch-client", "-t", "=" + name}
	}
	return launch(path, args, os.Environ())
}

// attachTmuxWindow shows a running tmux session in a new Ghostty window.
func attachTmuxWindow(name string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("--window needs macOS and Ghostty")
	}
	tmux, err := exec.LookPath("tmux")
	if err != nil {
		return errors.New("tmux not found on PATH")
	}
	if out, err := exec.Command("open", "-na", "Ghostty", "--args", "-e", tmux, "attach-session", "-t", "="+name).CombinedOutput(); err != nil {
		return errors.New("opening Ghostty: " + strings.TrimSpace(string(out)))
	}
	return nil
}
