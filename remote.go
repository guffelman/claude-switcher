package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const rcUsage = `usage:
  claude-switcher rc                                   list running Remote Control servers
  claude-switcher rc <profile> [dir] [-- options]      start one for the profile in dir (default: here)
  claude-switcher rc stop <profile> [dir]
A server runs ` + "`claude remote-control`" + ` in a detached tmux session named rc-<profile>-<dir>,
so it outlives this terminal. Options after -- go to claude remote-control, e.g. -- --spawn worktree.`

const rcPrefix = "rc-"

// startWait is how long a new server has to fail before it counts as started.
const startWait = 3 * time.Second

// stopWait is how long a stopped server gets to sign off, since a new one in
// the same directory is refused until it has.
const stopWait = 15 * time.Second

// envFileWait is how long a detached pane gets to read its environment file before it is removed.
const envFileWait = 5 * time.Second

// planServer is a detached tmux session running `claude remote-control` under the profile's login.
func planServer(p Profile, dir string, extra []string, h host) (plan, string, error) {
	if !remoteCapable(p.Provider) {
		return plan{}, "", fmt.Errorf("%s uses provider %s; remote control needs a Claude account", p.Name, p.Provider.Name)
	}
	tmux, err := h.look("tmux")
	if err != nil {
		return plan{}, "", errors.New("rc needs tmux on PATH")
	}
	path, err := commandPath(cmp.Or(p.Provider.Command, "claude"), h)
	if err != nil {
		return plan{}, "", err
	}
	name := serverName(p.Account.Name, dir)
	args := []string{"new-session", "-d", "-s", name, "-c", strings.ReplaceAll(dir, "#", "##"),
		tmuxLiteral(h.exe), "pane-exec", envFileArg, tmuxLiteral(path), "remote-control"}
	if !slices.ContainsFunc(extra, choosesSession) {
		args = append(args, "--spawn", "same-dir")
	}
	for _, a := range extra {
		args = append(args, tmuxLiteral(a))
	}
	args = append(args, ";", "set-option", "-w", "-t", "="+name+":", "remain-on-exit", "on")
	return plan{Path: tmux, Args: args, Env: profileEnv(p, h), EnvFile: true}, name, nil
}

// choosesSession reports an option that picks the spawn mode or the session,
// which Claude would otherwise ask about on a pane nobody is watching.
func choosesSession(a string) bool {
	return slices.Contains([]string{"--spawn", "--session-id", "-c", "--continue"}, strings.SplitN(a, "=", 2)[0])
}

func serverName(profile, dir string) string {
	return rcPrefix + unsafeName.ReplaceAllString(profile+"-"+filepath.Base(dir), "-")
}

func rcCmd(cfg *Config, home string, args []string, out io.Writer) error {
	var extra []string
	if i := slices.Index(args, "--"); i >= 0 {
		args, extra = args[:i], args[i+1:]
	}
	if len(args) == 0 || args[0] == "list" {
		return listServers(out)
	}
	stop := args[0] == "stop"
	if stop {
		args = args[1:]
	}
	if len(args) == 0 || len(args) > 2 {
		return errors.New(rcUsage)
	}
	p, err := cfg.Profile(args[0])
	if err != nil {
		return err
	}
	h := currentHost(home)
	dir := h.cwd
	if len(args) == 2 {
		if dir, err = filepath.Abs(expandHome(args[1], home)); err != nil {
			return err
		}
	}
	name := serverName(p.Account.Name, dir)
	if stop {
		return stopServer(name, out)
	}
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	if tmuxValue(name, "#{pane_dead}") == "1" {
		exec.Command("tmux", "kill-session", "-t", "="+name).Run()
	}
	if exec.Command("tmux", "has-session", "-t", "="+name).Run() == nil {
		fmt.Fprintf(out, "%s is already running; see it with: tmux attach -t %s\n", name, name)
		return nil
	}
	pl, name, err := planServer(p, dir, extra, h)
	if err != nil {
		return err
	}
	if err := runDetached(pl); err != nil {
		return err
	}
	if err := checkStarted(name); err != nil {
		return err
	}
	fmt.Fprintf(out, "started %s in %s\nconnect from claude.ai/code or the Claude app; the first server on an account asks\nto enable Remote Control, answer it with: tmux attach -t %s\n", name, dir, name)
	return nil
}

// runDetached runs a plan that returns at once and leaves its pane running.
// The pane removes the environment file itself once it has read it.
func runDetached(pl plan) error {
	file, err := writeTemp(strings.Join(pl.Env, "\x00"))
	if err != nil {
		return err
	}
	defer os.Remove(file)
	args := slices.Clone(pl.Args)
	args[slices.Index(args, envFileArg)] = file
	if b, err := exec.Command(pl.Path, args...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %s", filepath.Base(pl.Path), cmp.Or(strings.TrimSpace(string(b)), err.Error()))
	}
	for deadline := time.Now().Add(envFileWait); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
			break
		}
	}
	return nil
}

func tmuxValue(name, format string) string {
	b, _ := exec.Command("tmux", "display-message", "-p", "-t", "="+name+":", format).Output()
	return strings.TrimSpace(string(b))
}

// checkStarted reports a server that exited right away, such as one refused
// because another is running in the directory, with its last output.
func checkStarted(name string) error {
	for deadline := time.Now().Add(startWait); time.Now().Before(deadline); time.Sleep(200 * time.Millisecond) {
		if tmuxValue(name, "#{pane_dead}") != "1" {
			continue
		}
		b, _ := exec.Command("tmux", "capture-pane", "-p", "-J", "-S", "-", "-t", "="+name+":").Output()
		exec.Command("tmux", "kill-session", "-t", "="+name).Run()
		text, _, _ := strings.Cut(string(b), "Pane is dead")
		return fmt.Errorf("claude remote-control exited: %s", lastLines(text, 3))
	}
	return nil
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}

// stopServer ends the session and waits for Claude to exit.
func stopServer(name string, out io.Writer) error {
	pid, _ := strconv.Atoi(tmuxValue(name, "#{pane_pid}"))
	if err := exec.Command("tmux", "kill-session", "-t", "="+name).Run(); err != nil {
		return fmt.Errorf("no remote control server %s", name)
	}
	for deadline := time.Now().Add(stopWait); pid > 0 && alive(pid) && time.Now().Before(deadline); {
		time.Sleep(100 * time.Millisecond)
	}
	fmt.Fprintln(out, "stopped", name)
	return nil
}

func alive(pid int) bool {
	p, err := os.FindProcess(pid)
	return err == nil && p.Signal(syscall.Signal(0)) == nil
}

func listServers(out io.Writer) error {
	b, _ := exec.Command("tmux", "list-sessions", "-F", "#{session_name}\t#{session_path}\t#{?pane_dead,exited,}").Output()
	found := false
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Split(line, "\t"); len(f) == 3 && strings.HasPrefix(f[0], rcPrefix) {
			fmt.Fprintf(out, "%-32s %s %s\n", f[0], f[1], f[2])
			found = true
		}
	}
	if !found {
		fmt.Fprintln(out, "no remote control servers running")
	}
	return nil
}
