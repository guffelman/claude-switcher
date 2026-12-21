package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"
)

func (c *Config) aliasesOf(profile string) []string {
	var names []string
	for _, a := range c.Aliases {
		if a.Profile == profile {
			names = append(names, a.Name)
		}
	}
	return names
}

// overrides are the per-launch flags: run's own, or --model and --safe given among Claude's arguments.
type overrides struct {
	mux, model, task *string
	safe             bool
	rc               *bool
}

func parseOverrides(args []string, log io.Writer) (overrides, []string, error) {
	var o overrides
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(log)
	fs.Func("mux", "", func(v string) error { o.mux = &v; return nil })
	fs.Func("model", "", func(v string) error { o.model = &v; return nil })
	fs.Func("task", "", func(v string) error { o.task = &v; return nil })
	fs.BoolVar(&o.safe, "safe", false, "")
	fs.BoolFunc("rc", "", func(string) error { o.rc = ptr(true); return nil })
	fs.BoolFunc("no-rc", "", func(string) error { o.rc = ptr(false); return nil })
	if err := fs.Parse(args); err != nil {
		return o, nil, err
	}
	return o, fs.Args(), nil
}

func ptr[T any](v T) *T { return &v }

// launchArgs turns run's flags back into launch options, which go after the
// alias's own so the typed ones win.
func (o overrides) launchArgs() []string {
	var args []string
	if o.model != nil {
		args = append(args, "--model", *o.model)
	}
	if o.task != nil {
		args = append(args, "--task", *o.task)
	}
	if o.safe {
		args = append(args, "--safe")
	}
	switch {
	case o.rc == nil:
	case *o.rc:
		args = append(args, "--rc")
	default:
		args = append(args, "--no-rc")
	}
	return args
}

// takeLaunchFlags removes --model, --task, --safe, --rc and --no-rc from Claude's arguments so any
// launch, including <alias>claude, can pick the model and keep permission
// prompts. The model then reaches the provider the way it expects.
func takeLaunchFlags(args []string) (overrides, []string) {
	var o overrides
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return o, append(rest, args[i:]...)
		case a == "--safe":
			o.safe = true
		case a == "--rc":
			o.rc = ptr(true)
		case a == "--no-rc":
			o.rc = ptr(false)
		case a == "--model" && i+1 < len(args):
			o.model = &args[i+1]
			i++
		case strings.HasPrefix(a, "--model="):
			v := strings.TrimPrefix(a, "--model=")
			o.model = &v
		case a == "--task" && i+1 < len(args):
			o.task = &args[i+1]
			i++
		case strings.HasPrefix(a, "--task="):
			v := strings.TrimPrefix(a, "--task=")
			o.task = &v
		default:
			rest = append(rest, a)
		}
	}
	return o, rest
}

func (o overrides) apply(p Profile) (Profile, error) {
	if o.model != nil {
		p.Model = *o.model
	}
	p.Safe = p.Safe || o.safe
	if o.rc != nil {
		p.RemoteControl = *o.rc
	}
	if o.mux != nil {
		if !slices.Contains(muxes, *o.mux) {
			return p, fmt.Errorf("mux %q: use one of %s", *o.mux, strings.Join(muxes, ", "))
		}
		p.Mux, p.MuxSet = *o.mux, true
	}
	return p, nil
}

const aliasUsage = `usage:
  claude-switcher alias                      list aliases
  claude-switcher alias add <name> [--profile p] [--model id] [-- options...]
  claude-switcher alias edit <name> [--profile p] [--model id] [-- options...]
  claude-switcher alias remove <name>
An alias is another name for a profile, with its own default model if --model is set
(--model "" clears it). Options after -- are added to every launch of the alias, e.g.
-- --model huihui --safe; "edit <name> --" alone clears them. In a terminal, add and
edit ask for anything left out.`

func aliasCmd(cfg *Config, path, home string, args []string, out, log io.Writer) error {
	if len(args) == 0 || args[0] == "list" {
		return printAliases(cfg, out)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "add", "edit":
		name, fields, err := parseFields(rest, log, "profile", "account", "model")
		if err != nil {
			return err
		}
		if name == "" {
			return errors.New(aliasUsage)
		}
		return addOrEdit(cfg, path, home, sub, name, fields, log)
	case "remove", "rm", "delete":
		if len(rest) != 1 {
			return errors.New("usage: claude-switcher alias remove <name>")
		}
		if err := cfg.RemoveAlias(rest[0]); err != nil {
			return err
		}
		if err := saveConfig(cfg, path, home, log); err != nil {
			return err
		}
		fmt.Fprintf(log, "removed alias %s\n", rest[0])
		return nil
	case "help", "-h", "--help":
		fmt.Fprintln(out, aliasUsage)
		return nil
	}
	return fmt.Errorf("unknown alias command %q\n%s", sub, aliasUsage)
}

// parseFields takes the name first or last and returns only the flags given.
// Anything after "--" comes back as fields["--"], one argument per line.
func parseFields(args []string, log io.Writer, names ...string) (string, map[string]string, error) {
	var opts []string
	hasOpts := false
	if i := slices.Index(args, "--"); i >= 0 {
		opts, args, hasOpts = args[i+1:], args[:i], true
	}
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	fields := map[string]string{}
	fs := flag.NewFlagSet("fields", flag.ContinueOnError)
	fs.SetOutput(log)
	for _, f := range names {
		fs.Func(f, "", func(v string) error { fields[f] = v; return nil })
	}
	if err := fs.Parse(args); err != nil {
		return "", nil, err
	}
	switch {
	case name == "" && fs.NArg() == 1:
		name = fs.Arg(0)
	case fs.NArg() > 0:
		return "", nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if v, ok := fields["account"]; ok {
		fields["profile"] = v
		delete(fields, "account")
	}
	if hasOpts {
		fields["--"] = strings.Join(opts, "\n")
	}
	return strings.TrimSpace(name), fields, nil
}

func interactive() bool { return isTerminal(os.Stdin) && isTerminal(os.Stdout) }

func addOrEdit(cfg *Config, path, home, sub, name string, fields map[string]string, log io.Writer) error {
	if p, ok := fields["profile"]; ok {
		a, err := cfg.Resolve(p)
		if err != nil {
			return err
		}
		fields["profile"] = a.Name
	}
	var current Alias
	if sub == "add" {
		if old := cfg.alias(name); old != nil {
			return fmt.Errorf("alias %q already exists (%s); change it with: alias edit %s", name, describe(*old), name)
		}
		if cfg.account(name) != nil {
			return fmt.Errorf("%q is a profile name; pick another alias", name)
		}
		if !validName.MatchString(name) {
			return fmt.Errorf("%q: aliases must start with a letter and use only lowercase letters, digits and _", name)
		}
		current = Alias{Name: name}
	} else {
		a, err := cfg.existingAlias(name)
		if err != nil {
			return err
		}
		current = *a
	}
	if v, ok := fields["profile"]; ok {
		current.Profile = v
	}
	if v, ok := fields["model"]; ok {
		current.Model = v
	}
	if v, ok := fields["--"]; ok {
		current.Args = nil
		if v != "" {
			current.Args = strings.Split(v, "\n")
		}
	}

	if len(fields) == 0 || current.Profile == "" {
		if !interactive() {
			return fmt.Errorf("%s %s needs --profile outside a terminal\n%s", sub, name, aliasUsage)
		}
		d, ok, err := runForm(cfg, draft{name: name, kind: "alias", isNew: sub == "add", profile: current.Profile, model: current.Model})
		if err != nil || !ok {
			return err
		}
		current.Profile, current.Model = d.profile, d.model
	}

	if sub == "add" {
		if err := cfg.AddAlias(current); err != nil {
			return err
		}
	} else if err := cfg.EditAlias(name, func(a *Alias) { *a = current }); err != nil {
		return err
	}
	if err := saveConfig(cfg, path, home, log); err != nil {
		return err
	}
	verb := map[string]string{"add": "added", "edit": "updated"}[sub]
	fmt.Fprintf(log, "%s alias %s: %s\nrun it with: %sclaude\n", verb, name, describe(current), name)
	return nil
}

const editUsage = `usage: claude-switcher edit <profile> [--label text] [--provider p] [--model id] [--mux m] [--rc on|off]
An empty value (--model "") goes back to the default. In a terminal, edit with no flags asks.`

// editProfile changes a profile's label, provider, default model or multiplexer.
func editProfile(cfg *Config, path, home string, args []string, log io.Writer) error {
	name, fields, err := parseFields(args, log, "label", "provider", "model", "mux", "rc")
	if err != nil {
		return err
	}
	if v, ok := fields["rc"]; ok && v != "on" && v != "off" {
		return fmt.Errorf("--rc %q: use on or off", v)
	}
	if name == "" {
		return errors.New(editUsage)
	}
	a, err := cfg.Resolve(name)
	if err != nil {
		return fmt.Errorf("no profile %q%s", name, cfg.suggest(name))
	}
	if len(fields) == 0 {
		if !interactive() {
			return errors.New(editUsage)
		}
		d, ok, err := runForm(cfg, draft{name: a.Name, kind: "profile", provider: a.Provider, model: a.Model, mux: a.Mux})
		if err != nil || !ok {
			return err
		}
		fields = map[string]string{"provider": d.provider, "model": d.model, "mux": d.mux}
	}
	old := *a
	for k, v := range fields {
		switch k {
		case "label":
			a.Label = v
		case "provider":
			if v == defaultProvider {
				v = ""
			}
			if v != a.Provider {
				a.Model = ""
			}
			a.Provider = v
		case "model":
			a.Model = v
		case "mux":
			a.Mux = v
		case "rc":
			a.RemoteControl = v == "on"
		}
	}
	if v, ok := fields["model"]; ok {
		a.Model = v
	}
	if err := cfg.check(); err != nil {
		*a = old
		return err
	}
	if err := saveConfig(cfg, path, home, log); err != nil {
		return err
	}
	p, _ := cfg.Profile(a.Name)
	fmt.Fprintf(log, "updated %s: provider %s, model %s, mux %s\n", a.Name, p.Provider.Name, orDash(p.Model), p.Mux)
	return nil
}

func printAliases(cfg *Config, out io.Writer) error {
	if len(cfg.Aliases) == 0 {
		fmt.Fprintln(out, "no aliases yet; add one with: claude-switcher alias add <name>")
		return nil
	}
	var rows [][]string
	for _, a := range cfg.Aliases {
		p, _ := cfg.Profile(a.Name)
		model := orDash(cfg.modelLabel(p.Model))
		if a.Model == "" && p.Model != "" {
			model = dim.Render(model + " (profile)")
		}
		rows = append(rows, []string{accent.Render(a.Name), a.Profile, p.Provider.Name, model, orDash(strings.Join(a.Args, " ")), a.Name + "claude"})
	}
	return printTable(out, []string{"ALIAS", "PROFILE", "PROVIDER", "MODEL", "OPTIONS", "COMMAND"}, rows)
}

func statusCmd(cfg *Config, home string, out io.Writer) error {
	logins := fetchLogins(cfg, home)
	saveLogins(loginsPath(), logins)
	now := time.Now()
	var rows [][]string
	for _, a := range cfg.Accounts {
		p, _ := cfg.Profile(a.Name)
		l := logins[a.Name]
		state, lvl := l.State(now)
		login := levelStyle(lvl).Render("● " + state)
		exp := "-"
		if !p.needsLogin() {
			login = dim.Render("○ not needed")
		} else if l.ExpiresAt != nil {
			exp = l.ExpiresAt.Local().Format("Mon Jan 2 15:04")
		}
		rows = append(rows, []string{accent.Render(a.Name), orDash(cmp.Or(l.Email, a.Label)), p.Provider.Name, orDash(l.Plan()), login, exp})
	}
	return printTable(out, []string{"PROFILE", "ACCOUNT", "PROVIDER", "PLAN", "LOGIN", "EXPIRES"}, rows)
}

func authCmd(cfg *Config, home, verb string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: claude-switcher %s <profile>", verb)
	}
	a, err := cfg.Resolve(args[0])
	if err != nil {
		return err
	}
	cmd, err := authCommand(*a, home, append([]string{verb}, args[1:]...)...)
	if err != nil {
		return err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	runErr := cmd.Run()
	l := fetchLogin(*a, home)
	logins := loadLogins(loginsPath())
	logins[a.Name] = l
	saveLogins(loginsPath(), logins)
	state, lvl := l.State(time.Now())
	fmt.Fprintf(os.Stderr, "%s: %s\n", a.Name, levelStyle(lvl).Render(state))
	return runErr
}

func providersCmd(cfg *Config, out io.Writer) error {
	var rows [][]string
	for _, b := range cfg.AllProviders() {
		perms := "asks"
		if b.SkipPermissions {
			perms = working.Render("skipped") + dim.Render(" (--safe asks)")
		}
		rows = append(rows, []string{accent.Render(b.Name), cmp.Or(b.Command, "claude"), orDash(b.API), orDash(b.BaseURL), orDash(shortModel(b.Model)), perms})
	}
	return printTable(out, []string{"PROVIDER", "COMMAND", "API", "URL", "MODEL", "PROMPTS"}, rows)
}

const modelUsage = `usage:
  claude-switcher model                      list model names
  claude-switcher model add <name> <model id>
  claude-switcher model remove <name>
A model name stands for the full id anywhere a model is given: --model, alias and profile models.`

func modelCmd(cfg *Config, path, home string, args []string, out, log io.Writer) error {
	if len(args) == 0 || args[0] == "list" {
		if len(cfg.Models) == 0 {
			fmt.Fprintln(out, "no model names yet; add one with: claude-switcher model add <name> <model id>")
			return nil
		}
		names := make([]string, 0, len(cfg.Models))
		for n := range cfg.Models {
			names = append(names, n)
		}
		slices.Sort(names)
		var rows [][]string
		for _, n := range names {
			rows = append(rows, []string{accent.Render(n), cfg.Models[n]})
		}
		return printTable(out, []string{"NAME", "MODEL"}, rows)
	}
	switch args[0] {
	case "add":
		if len(args) != 3 {
			return errors.New(modelUsage)
		}
		if err := cfg.AddModelName(args[1], args[2]); err != nil {
			return err
		}
	case "remove", "rm", "delete":
		if len(args) != 2 {
			return errors.New(modelUsage)
		}
		if err := cfg.RemoveModelName(args[1]); err != nil {
			return err
		}
	default:
		return errors.New(modelUsage)
	}
	if err := cfg.Save(path); err != nil {
		return err
	}
	verb := "removed"
	if args[0] == "add" {
		verb = "added"
	}
	fmt.Fprintf(log, "%s model name %s\n", verb, args[1])
	return nil
}
