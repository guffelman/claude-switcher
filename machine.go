package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const machineUsage = `usage:
  claude-switcher machine                       list machines and check each one
  claude-switcher machine add <name> <ssh target> [--as user] [--command path]
                                                --as runs it as another user there, through sudo
  claude-switcher machine remove <name>`

const probeWait = 30 * time.Second

var (
	validMachine = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]*$`)
	validUser    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
	drivePath    = regexp.MustCompile(`^[A-Za-z]:[\\/]`)
)

// commandPlaces are tried in order when a machine is added without --command.
var commandPlaces = []string{"claude-switcher", "~/.local/bin/claude-switcher"}

// shellCommand is what the machine's login shell runs. sudo resets PATH, so
// for another user the usual install dir is added back.
func (m Machine) shellCommand(payload string, tty bool) string {
	command := cmp.Or(m.Command, "claude-switcher") + " rpc " + payload
	if m.RunAs == "" {
		return command
	}
	ask := ""
	if !tty {
		ask = "-n "
	}
	return "sudo " + ask + "-u " + m.RunAs + " -H sh -c " + posix.quote(`PATH="$PATH:$HOME/.local/bin"; exec `+command)
}

// shareArgs keep one connection per machine open for a while, so a key that
// asks for a touch asks once and not for every session read.
func shareArgs() []string {
	if runtime.GOOS == "windows" {
		return nil
	}
	return []string{"-o", "ControlMaster=auto", "-o", "ControlPath=~/.ssh/cs-%C", "-o", "ControlPersist=10m",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3"}
}

// splitTarget reads [machine:]rest. A Windows path is not a machine, though d:/x is one anywhere but on Windows.
func splitTarget(s string) (machine, rest string) {
	m, rest, found := strings.Cut(s, ":")
	if !found || m == "" || drivePath.MatchString(s) && (runtime.GOOS == "windows" || s[2] == '\\') || strings.ContainsAny(m, `/\~`) {
		return "", s
	}
	return m, rest
}

// remoteDir makes a directory typed here mean the same thing on another
// machine: one that is neither absolute nor under ~ is taken from its home.
func remoteDir(dir string) string {
	if dir == "" {
		return "~"
	}
	if strings.HasPrefix(dir, "/") || dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) || drivePath.MatchString(dir) {
		return dir
	}
	return "~/" + dir
}

// prepareRemote fills in what a bare ssh command lacks compared with a login
// terminal: the usual install dirs on PATH, a UTF-8 locale and a TERM this
// machine knows.
func prepareRemote(home string) {
	exe, _ := os.Executable()
	path := filepath.SplitList(os.Getenv("PATH"))
	for _, dir := range []string{filepath.Dir(exe), filepath.Join(home, ".local", "bin"), filepath.Join(home, ".local", "share", "mise", "shims"), "/opt/homebrew/bin", "/usr/local/bin"} {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() && !slices.Contains(path, dir) {
			path = append(path, dir)
		}
	}
	os.Setenv("PATH", strings.Join(path, string(os.PathListSeparator)))
	if runtime.GOOS == "windows" {
		return
	}
	if !strings.Contains(strings.ToUpper(cmp.Or(os.Getenv("LC_ALL"), os.Getenv("LC_CTYPE"), os.Getenv("LANG"))), "UTF") {
		os.Unsetenv("LC_ALL")
		os.Setenv("LC_CTYPE", "C.UTF-8")
		if runtime.GOOS == "darwin" {
			os.Setenv("LC_CTYPE", "en_US.UTF-8")
		}
	}
	if infocmp, err := exec.LookPath("infocmp"); err == nil && isTerminal(os.Stdout) && exec.Command(infocmp, os.Getenv("TERM")).Run() != nil {
		os.Setenv("TERM", "xterm-256color")
	}
}

var errTooOld = errors.New("claude-switcher there is too old to start sessions; update it")

// probe checks that a machine answers with a claude-switcher that can start sessions.
func probe(ctx context.Context, m Machine) error {
	ctx, cancel := context.WithTimeout(ctx, probeWait)
	defer cancel()
	out, err := remoteOutput(ctx, m, "sessions", "help")
	if err != nil {
		return err
	}
	if !strings.Contains(string(out), "new [") {
		return fmt.Errorf("%s: %w", m.Name, errTooOld)
	}
	return nil
}

func machineCmd(cfg *Config, path, home string, args []string, out, log io.Writer) error {
	if len(args) == 0 || args[0] == "list" {
		return listMachines(cfg, out)
	}
	switch args[0] {
	case "add":
		return addMachine(cfg, path, home, args[1:], log)
	case "remove":
		if len(args) != 2 {
			break
		}
		i := slices.IndexFunc(cfg.Sessions.Machines, func(m Machine) bool { return m.Name == args[1] })
		if i < 0 {
			return fmt.Errorf("no machine %q", args[1])
		}
		cfg.Sessions.Machines = slices.Delete(cfg.Sessions.Machines, i, i+1)
		return cfg.Save(path)
	}
	return errors.New(machineUsage)
}

func addMachine(cfg *Config, path, home string, args []string, log io.Writer) error {
	fs := flag.NewFlagSet("machine add", flag.ContinueOnError)
	fs.SetOutput(log)
	as := fs.String("as", "", "")
	command := fs.String("command", "", "")
	if err := fs.Parse(reorder(args)); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New(machineUsage)
	}
	m := Machine{Name: fs.Arg(0), SSH: fs.Arg(1), RunAs: *as}
	switch {
	case !validMachine.MatchString(m.Name) || len(m.Name) < 2:
		return fmt.Errorf("%q: machine names are two or more lowercase letters, digits, dots, - and _", m.Name)
	case m.Name == hostName():
		return fmt.Errorf("%s is this machine", m.Name)
	case slices.ContainsFunc(cfg.Sessions.Machines, func(x Machine) bool { return x.Name == m.Name }):
		return fmt.Errorf("machine %q exists; remove it first to change it", m.Name)
	case m.SSH == "" || strings.HasPrefix(m.SSH, "-"):
		return fmt.Errorf("%q is not an ssh target", m.SSH)
	case m.RunAs != "" && !validUser.MatchString(m.RunAs):
		return fmt.Errorf("%q is not a user name", m.RunAs)
	}
	places := commandPlaces
	if *command != "" {
		places = []string{*command}
	}
	var err error
	for _, place := range places {
		m.Command = place
		tried := probe(context.Background(), m)
		if err == nil || tried == nil || !errors.Is(err, errTooOld) {
			err = tried
		}
		if err == nil || unreachable(err) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("%w\nnot added; it needs ssh key access and a current claude-switcher on that machine", err)
	}
	cfg.Sessions.Machines = append(cfg.Sessions.Machines, m)
	if err := cfg.Save(path); err != nil {
		return err
	}
	fmt.Fprintf(log, "added %s; claude-switcher sessions lists it now\n", m.Name)
	return nil
}

// unreachable reports ssh's own failure, as opposed to the remote command's.
func unreachable(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 255
}

func listMachines(cfg *Config, out io.Writer) error {
	machines := cfg.Sessions.Machines
	if len(machines) == 0 {
		fmt.Fprintln(out, "no machines; add one with: claude-switcher machine add <name> <ssh target>")
		return nil
	}
	rows := make([][]string, len(machines))
	var wg sync.WaitGroup
	for i, m := range machines {
		wg.Go(func() {
			status := "ok"
			if err := probe(context.Background(), m); err != nil {
				status = strings.TrimPrefix(err.Error(), m.Name+": ")
			}
			rows[i] = []string{m.Name, m.SSH, cmp.Or(m.RunAs, "-"), status}
		})
	}
	wg.Wait()
	return printTable(out, []string{"machine", "ssh", "as", "status"}, rows)
}
