package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

const newUsage = "usage: sessions new [machine:]<dir> [--account a] [--git|--no-git] [-- claude options]"

// gitMode says what a new session does about a directory outside any repo.
type gitMode int

const (
	gitAuto gitMode = iota // start a repo in a new or empty directory only
	gitAlways
	gitNever
)

type newSession struct {
	machine, dir, account string
	git                   gitMode
	args                  []string
}

func (e *engine) parseNew(args []string) (newSession, error) {
	var n newSession
	if i := slices.Index(args, "--"); i >= 0 {
		args, n.args = args[:i], args[i+1:]
	}
	fs := flag.NewFlagSet("new", flag.ContinueOnError)
	account := fs.String("account", "", "")
	always := fs.Bool("git", false, "")
	never := fs.Bool("no-git", false, "")
	if err := fs.Parse(reorder(args, "--git", "--no-git")); err != nil {
		return n, err
	}
	if fs.NArg() != 1 || *always && *never {
		return n, errors.New(newUsage)
	}
	n.account = *account
	switch {
	case *always:
		n.git = gitAlways
	case *never:
		n.git = gitNever
	}
	n.machine, n.dir = splitTarget(fs.Arg(0))
	if n.machine == "" {
		n.machine = e.host
	}
	if _, ok := e.machine(n.machine); !ok && n.machine != e.host {
		return n, fmt.Errorf("no machine %q; configured: %s", n.machine, e.machineNames())
	}
	return n, nil
}

// remoteArgs is the command that starts the session on its own machine.
func (n newSession) remoteArgs() []string {
	args := []string{"sessions", "new", remoteDir(n.dir)}
	if n.account != "" {
		args = append(args, "--account", n.account)
	}
	switch n.git {
	case gitAlways:
		args = append(args, "--git")
	case gitNever:
		args = append(args, "--no-git")
	}
	if len(n.args) > 0 {
		args = append(append(args, "--"), n.args...)
	}
	return args
}

// startNew makes the directory ready and starts Claude there, in this
// terminal. Without an account it asks, as typing claude would.
func (e *engine) startNew(ctx context.Context, n newSession, log io.Writer) error {
	if n.machine != e.host {
		m, ok := e.machine(n.machine)
		if !ok {
			return fmt.Errorf("no machine %q; configured: %s", n.machine, e.machineNames())
		}
		return runRemote(ctx, m, n.remoteArgs())
	}
	var p Profile
	if n.account != "" {
		var err error
		if p, err = e.profileNamed(n.account); err != nil {
			return err
		}
	}
	dir, err := filepath.Abs(expandHome(n.dir, e.home))
	if err != nil {
		return err
	}
	if err := prepareDir(dir, e.home, n.git, log); err != nil {
		return err
	}
	if err := os.Chdir(dir); err != nil {
		return err
	}
	if n.account != "" {
		return start(p, n.args, e.home, log)
	}
	if len(e.cfg.Accounts) == 1 {
		return start(e.cfg.accountProfile(e.cfg.Accounts[0]), n.args, e.home, log)
	}
	path, err := configPath()
	if err != nil {
		return err
	}
	return pickAndStart(e.cfg, path, e.home, n.args, log)
}

func (e *engine) profileNamed(name string) (Profile, error) {
	p, err := e.cfg.Profile(name)
	if err == nil {
		return p, nil
	}
	for _, a := range e.accounts() {
		if a.Name == name {
			return e.cfg.accountProfile(a), nil
		}
	}
	return Profile{}, err
}

// prepareDir makes dir if it is missing and starts a git repo in it when
// mode asks for one and dir is not in a repo already.
func prepareDir(dir, home string, mode gitMode, log io.Writer) error {
	fi, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		fmt.Fprintln(log, "created", dir)
	case err != nil:
		return err
	case !fi.IsDir():
		return fmt.Errorf("%s is not a directory", dir)
	}
	if mode == gitNever {
		return nil
	}
	if inRepo(dir) {
		if mode == gitAlways {
			fmt.Fprintf(log, "%s is already in a git repo\n", dir)
		}
		return nil
	}
	if holdsHome(dir, home) {
		if mode == gitAlways {
			return fmt.Errorf("not starting a git repo in %s: it holds your home directory", dir)
		}
		return nil
	}
	if mode == gitAuto {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		if len(entries) > 0 {
			fmt.Fprintf(log, "%s has files but no git repo, left as it is; --git starts one\n", dir)
			return nil
		}
	}
	return initRepo(dir, log)
}

// inRepo looks for .git here and in every folder above, which also finds a
// repo git itself refuses to read because another user owns it.
func inRepo(dir string) bool {
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return above(dir, func(p string) bool {
		_, err := os.Lstat(filepath.Join(p, ".git"))
		return err == nil
	})
}

// holdsHome reports whether dir is the home dir or a folder above it.
func holdsHome(dir, home string) bool {
	d, err := os.Stat(dir)
	if err != nil {
		return false
	}
	if real, err := filepath.EvalSymlinks(home); err == nil {
		home = real
	}
	return above(home, func(p string) bool {
		fi, err := os.Stat(p)
		return err == nil && os.SameFile(fi, d)
	})
}

// above reports whether ok holds for dir or any folder above it.
func above(dir string, ok func(string) bool) bool {
	for {
		if ok(dir) {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

func initRepo(dir string, log io.Writer) error {
	git, err := exec.LookPath("git")
	if err != nil {
		fmt.Fprintln(log, "git is not installed here; no repo started")
		return nil
	}
	args := []string{"init", "-q"}
	if out, _ := exec.Command(git, "config", "--get", "init.defaultBranch").Output(); len(strings.TrimSpace(string(out))) == 0 {
		args = append(args, "-b", "main")
	}
	if out, err := exec.Command(git, append(args, dir)...).CombinedOutput(); err != nil {
		return fmt.Errorf("git init: %s", strings.TrimSpace(string(out)))
	}
	fmt.Fprintln(log, "started a git repo in", dir)
	return nil
}
