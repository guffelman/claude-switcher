package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

var version = "dev"

const usage = `claude-switcher: run Claude Code under one of several accounts

usage:
  claude-switcher pick [claude args]     ask which account, then run claude
  claude-switcher run <account> [args]   run claude as <account> (name, alias or number)
  claude-switcher add <name> [flags]     add an account and set up its config dir
      --label <text>     shown in the menu, e.g. an email address
      --alias <a,b>      short names; each also gets an <alias>claude command
      --dir <path>       config dir (default ~/.claude-<name>; ~/.claude is the standard one)
      --from <path>      config to share from (default ~/.claude)
      --no-share         don't link shared config into the new dir
      --no-projects      share config but keep this account's session history separate
  claude-switcher share <name> [--from <path>] [--no-projects]
                                          link shared config into an existing account again
  claude-switcher remove <account>       forget an account (its dir is kept)
  claude-switcher list                   show accounts
  claude-switcher sessions [command]     list, summarize, open, move, merge and delete sessions
                                          on every account and configured machine (sessions help)
  claude-switcher init <shell>           shell setup: zsh, bash, sh, fish, powershell
  claude-switcher version

Accounts are stored in %s
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "claude-switcher:", err)
		os.Exit(1)
	}
}

func run(args []string, out, log io.Writer) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	if len(args) == 0 {
		args = []string{"pick"}
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		return err
	}

	cmd, rest := args[0], args[1:]
	switch cmd {
	case "pick":
		a, err := choose(cfg, rest, isTerminal(os.Stdin) && isTerminal(os.Stdout), os.Stdin, os.Stderr)
		if err != nil {
			return err
		}
		return start(a, rest, home)
	case "run":
		if len(rest) == 0 {
			return fmt.Errorf("run needs an account")
		}
		a, err := cfg.Resolve(rest[0])
		if err != nil {
			return err
		}
		return start(a, rest[1:], home)
	case "add":
		return add(cfg, path, home, rest, log)
	case "share":
		return reshare(cfg, home, rest, log)
	case "remove":
		if len(rest) != 1 {
			return fmt.Errorf("usage: remove <name>")
		}
		if err := cfg.Remove(rest[0]); err != nil {
			return err
		}
		return cfg.Save(path)
	case "list":
		for i, a := range cfg.Accounts {
			fmt.Fprintf(out, "%d) %-14s %-32s %-20s %s\n", i+1, a.Name, a.Label, strings.Join(a.Aliases, " "), a.ConfigDir(home))
		}
		return nil
	case "sessions":
		return sessionsCmd(cfg, home, rest, out, log)
	case "rpc":
		if len(rest) != 1 {
			return fmt.Errorf("usage: rpc <encoded args>")
		}
		decoded, err := decodeRPC(rest[0])
		if err != nil {
			return err
		}
		return run(decoded, out, log)
	case "init":
		if len(rest) != 1 {
			return fmt.Errorf("usage: init <zsh|bash|sh|fish|powershell>")
		}
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		s, err := initScript(rest[0], cfg, exe)
		if err != nil {
			return err
		}
		_, err = io.WriteString(out, s)
		return err
	case "version", "--version":
		fmt.Fprintln(out, version)
		return nil
	case "help", "-h", "--help":
		fmt.Fprintf(out, usage, path)
		return nil
	}
	return fmt.Errorf("unknown command %q; try claude-switcher help", cmd)
}

func start(a *Account, args []string, home string) error {
	path, err := claudePath()
	if err != nil {
		return err
	}
	env := os.Environ()
	if a != nil {
		env = envFor(*a, env, home)
	}
	return launch(path, args, env)
}

func add(cfg *Config, path, home string, args []string, log io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: add <name> [flags]")
	}
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(log)
	label := fs.String("label", "", "")
	aliases := fs.String("alias", "", "")
	dir := fs.String("dir", "", "")
	from := fs.String("from", "~/.claude", "")
	noShare := fs.Bool("no-share", false, "")
	noProjects := fs.Bool("no-projects", false, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	a := Account{Name: args[0], Label: *label, Dir: *dir}
	if *aliases != "" {
		a.Aliases = strings.Split(*aliases, ",")
	}
	if err := cfg.Add(a); err != nil {
		return err
	}
	cdir := a.ConfigDir(home)
	if !*noShare && !samePath(cdir, standardDir(home)) {
		opts := ShareOptions{From: expandHome(*from, home), Home: home, NoProjects: *noProjects}
		if err := Share(cdir, opts, log); err != nil {
			return err
		}
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	fmt.Fprintf(log, "added %s (%s)\nlog in with:  claude-switcher run %s, then /login\n", a.Name, cdir, a.Name)
	return nil
}

func reshare(cfg *Config, home string, args []string, log io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: share <name> [--from <path>] [--no-projects]")
	}
	fs := flag.NewFlagSet("share", flag.ContinueOnError)
	fs.SetOutput(log)
	from := fs.String("from", "~/.claude", "")
	noProjects := fs.Bool("no-projects", false, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	a, err := cfg.Resolve(args[0])
	if err != nil {
		return err
	}
	cdir := a.ConfigDir(home)
	src := expandHome(*from, home)
	if samePath(cdir, src) {
		return fmt.Errorf("%s is the source config; nothing to share into", cdir)
	}
	return Share(cdir, ShareOptions{From: src, Home: home, NoProjects: *noProjects}, log)
}
