package main

import (
	"cmp"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

var version = "dev"

const usage = `claude-switcher: run Claude Code under several profiles, each with its own login, provider and model

usage:
  claude-switcher pick [claude args]     choose a profile or alias, then run it
  claude-switcher run [--mux m] [--model id] [--task t] [--safe] [--rc|--no-rc] <profile|alias> [claude args]
                                          run without the menu
  claude-switcher add <name> [flags]     add a profile and set up its config dir
      --label <text>     shown in the menu, e.g. an email address
      --provider <p>     claude (default), omlx, openclaude or one from the config
      --model <id>       default model
      --mux <m>          tmux, zellij, screen, zmx or none (default: the config's mux)
      --alias <a,b>      short names for the profile
      --rc               start interactive sessions with Remote Control
      --dir <path>       config dir (default ~/.claude-<name>; ~/.claude is the standard one;
                         profiles may share one)
      --from <path>      config to share from (default ~/.claude)
      --no-share         don't link shared config into the new dir
      --no-projects      share config but keep this profile's session history separate
  claude-switcher edit <profile> [--label t] [--provider p] [--model id] [--mux m] [--rc on|off]
  claude-switcher remove <profile>       forget a profile and its aliases (its dir is kept)
  claude-switcher alias                  list aliases
  claude-switcher alias add <name> [--profile p] [--model id] [-- options]
  claude-switcher alias edit <name> [--profile p] [--model id] [-- options]
  claude-switcher alias remove <name>    in a terminal, add and edit ask for anything left out
  claude-switcher model                  list model names
  claude-switcher model add <name> <id>  a short name for a model id, usable anywhere a model is
  claude-switcher model remove <name>
  claude-switcher status                 every profile's login and when it expires
  claude-switcher login <profile> [--console|--sso|--email e]
  claude-switcher logout <profile>
  claude-switcher providers              list providers
  claude-switcher share <name> [--from <path>] [--no-projects]
                                          link shared config into an existing profile again
  claude-switcher list                   show profiles
  claude-switcher rc [<profile> [dir] [-- options] | stop <profile> [dir]]
                                          run claude remote-control for a profile in tmux, or list them
  claude-switcher machine [add <name> <ssh target> [--as user] | remove <name>]
                                          other computers whose sessions you can see, open and start
  claude-switcher sessions [command]     list, start, summarize, open, move, merge and delete sessions
                                          on every profile and configured machine (sessions help)
  claude-switcher reload [<session id>|--all] [--no-wait]
                                          restart running sessions in place, in the same tmux pane and
                                          conversation, to pick up new settings, plugins or versions
  claude-switcher init <shell>           shell setup: zsh, bash, sh, fish, powershell
  claude-switcher version

--model <id>, --task <name>, --safe, --rc and --no-rc also work among Claude's own arguments, e.g.
localclaude --model qwen --safe: --model picks the provider's model for this launch, --safe
keeps permission prompts on a provider that skips them, --rc turns on Remote Control.
--task web loads tasks/web.json as settings and tasks/web.md as instructions, from the folder
the config file is in.

Every profile and alias also gets a <name>claude command, written next to this binary
(or to "shimDir" in the config). Multiplexers: tmux, zellij, screen, zmx, none; the config's
"mux" sets the default, a profile can set its own, and CLAUDE_SWITCHER_MUX overrides it for one launch.

Accounts are stored in %s
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "claude-switcher:", err)
		os.Exit(1)
	}
}

func run(args []string, out, log io.Writer) error {
	return dispatch(args, out, log, false)
}

// dispatch runs a command. One that came over ssh keeps its sessions in tmux
// by default, so they outlive the connection.
func dispatch(args []string, out, log io.Writer, remote bool) error {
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

	if remote {
		cfg.muxFallback = "tmux"
	}

	cmd, rest := args[0], args[1:]
	switch cmd {
	case "pick":
		return pickAndStart(cfg, path, home, rest, log)
	case "run":
		o, rest, err := parseOverrides(rest, log)
		if err != nil {
			return err
		}
		if len(rest) == 0 {
			return fmt.Errorf("run needs an account or alias")
		}
		p, err := cfg.Profile(rest[0])
		if err != nil {
			return err
		}
		if p, err = (overrides{mux: o.mux}).apply(p); err != nil {
			return err
		}
		return start(p, append(o.launchArgs(), rest[1:]...), home, log)
	case "alias", "aliases":
		return aliasCmd(cfg, path, home, rest, out, log)
	case "status", "logins":
		return statusCmd(cfg, home, out)
	case "login", "logout":
		return authCmd(cfg, home, cmd, rest)
	case "model", "models":
		return modelCmd(cfg, path, home, rest, out, log)
	case "providers", "backends":
		return providersCmd(cfg, out)
	case "edit":
		return editProfile(cfg, path, home, rest, log)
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
		return saveConfig(cfg, path, home, log)
	case "list":
		for i, a := range cfg.Accounts {
			fmt.Fprintf(out, "%d) %-14s %-32s %-20s %s\n", i+1, a.Name, a.Label, strings.Join(cfg.aliasesOf(a.Name), " "), a.ConfigDir(home))
		}
		return nil
	case "rc":
		return rcCmd(cfg, home, rest, out)
	case "machine", "machines":
		return machineCmd(cfg, path, home, rest, out, log)
	case "sessions":
		return sessionsCmd(cfg, home, rest, out, log)
	case "reload":
		return reloadCmd(cfg, home, rest, out)
	case "png-palette":
		return pngPalette(rest)
	case "thumbnail":
		return thumbnail(rest, out)
	case "video-probe":
		return videoProbeCmd(rest, out)
	case "video-frames":
		return videoFramesCmd(rest, out)
	case "tmux-keys":
		return loadTmuxKeys()
	case "pane-exec":
		return paneExec(rest)
	case "rpc":
		if len(rest) != 1 {
			return fmt.Errorf("usage: rpc <encoded args>")
		}
		decoded, err := decodeRPC(rest[0])
		if err != nil {
			return err
		}
		prepareRemote(home)
		return dispatch(decoded, out, log, true)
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
		syncShims(cfg.shimDir(home, exe), exe, cfg.Names())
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

// saveConfig writes the config and brings the <name>claude commands in line with it.
func saveConfig(cfg *Config, path, home string, log io.Writer) error {
	if err := cfg.Save(path); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := cfg.shimDir(home, exe)
	r, err := syncShims(dir, exe, cfg.Names())
	reportShims(r, dir, log)
	if err != nil {
		return fmt.Errorf("updating commands in %s: %w", dir, err)
	}
	return nil
}

// envProfile runs Claude with the environment as it is: no menu was shown.
func (c *Config) envProfile() Profile {
	b, _ := c.Provider(defaultProvider)
	return Profile{Provider: b, Mux: cmp.Or(c.Mux, c.muxFallback, "none")}
}

func (c *Config) accountProfile(a Account) Profile {
	if p, err := c.Profile(a.Name); err == nil {
		return p
	}
	p := c.envProfile()
	p.Name, p.Account, p.peers = a.Name, &a, c.Accounts
	return p
}

// start checks the backend's server, then runs the profile. One-shot commands
// such as -p never go into a multiplexer.
func start(p Profile, args []string, home string, log io.Writer) error {
	if m := os.Getenv("CLAUDE_SWITCHER_MUX"); m != "" && !p.MuxSet {
		if !slices.Contains(muxes, m) {
			return fmt.Errorf("CLAUDE_SWITCHER_MUX=%s: use one of %s", m, strings.Join(muxes, ", "))
		}
		p.Mux, p.MuxSet = m, true
	}
	p, args, err := p.withLaunchArgs(args)
	if err != nil {
		return err
	}
	if scripted(args) {
		p.Mux = "none"
	}
	if p.Account != nil {
		if err := trustPeers(p.Account.ConfigDir(home), peerDirs(p.peers, home), home); err != nil {
			fmt.Fprintln(log, "claude-switcher: sharing session owners:", err)
		}
	}
	h := currentHost(home)
	if err = ensureServer(p.Provider, p.Model, h.getenv, log, runStart, 60*time.Second); err != nil {
		return err
	}
	pl, err := planLaunch(p, args, h)
	if err != nil {
		return err
	}
	if pl.Warn != "" {
		fmt.Fprintln(log, "claude-switcher:", pl.Warn)
	}
	return execPlan(pl)
}

// execPlan replaces this process with the plan. A plan that needs a file (a
// zellij layout, a tmux pane's environment) runs as a child instead, so the
// file is removed however the run ends.
func execPlan(pl plan) error {
	content, args := "", pl.Args
	switch {
	case pl.Layout != "":
		content = pl.Layout
	case pl.EnvFile:
		content = strings.Join(pl.Env, "\x00")
	default:
		return launch(pl.Path, pl.Args, pl.Env)
	}
	file, err := writeTemp(content)
	if err != nil {
		return err
	}
	if pl.Layout != "" {
		args = append(slices.Clone(args), file)
	} else {
		args = slices.Clone(args)
		args[slices.Index(args, envFileArg)] = file
	}
	code, err := runChild(pl.Path, args, pl.Env)
	os.Remove(file)
	if err != nil {
		return err
	}
	os.Exit(code)
	return nil
}

// writeTemp writes content to a new file only this user can read.
func writeTemp(content string) (string, error) {
	f, err := os.CreateTemp("", "claude-switcher-*")
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(content)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// paneExec runs inside a new tmux pane: it takes the launch environment from
// the file execPlan wrote, removes the file and becomes the command.
func paneExec(args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: pane-exec <env file> <command> [args]")
	}
	b, err := os.ReadFile(args[0])
	os.Remove(args[0])
	if err != nil {
		return err
	}
	return launch(args[1], args[2:], paneEnv(strings.Split(string(b), "\x00"), os.Environ()))
}

func add(cfg *Config, path, home string, args []string, log io.Writer) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: add <name> [flags]")
	}
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(log)
	label := fs.String("label", "", "")
	provider := fs.String("provider", "", "")
	model := fs.String("model", "", "")
	mux := fs.String("mux", "", "")
	aliases := fs.String("alias", "", "")
	dir := fs.String("dir", "", "")
	from := fs.String("from", "~/.claude", "")
	noShare := fs.Bool("no-share", false, "")
	noProjects := fs.Bool("no-projects", false, "")
	rc := fs.Bool("rc", false, "")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}

	if *provider == defaultProvider {
		*provider = ""
	}
	a := Account{Name: args[0], Label: *label, Dir: *dir, Provider: *provider, Model: *model, Mux: *mux, RemoteControl: *rc}
	if err := cfg.Add(a); err != nil {
		return err
	}
	if *aliases != "" {
		for _, n := range strings.Split(*aliases, ",") {
			if err := cfg.AddAlias(Alias{Name: n, Profile: a.Name}); err != nil {
				return err
			}
		}
	}
	cdir := a.ConfigDir(home)
	if !*noShare && !samePath(cdir, standardDir(home)) {
		opts := ShareOptions{From: expandHome(*from, home), Home: home, NoProjects: *noProjects}
		if err := Share(cdir, opts, log); err != nil {
			return err
		}
	}
	if err := saveConfig(cfg, path, home, log); err != nil {
		return err
	}
	fmt.Fprintf(log, "added %s (%s)\nlog in with:  claude-switcher login %s\n", a.Name, cdir, a.Name)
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
