package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

func (c *Config) aliasesOf(account string) []string {
	var names []string
	for _, a := range c.Aliases {
		if a.Account == account {
			names = append(names, a.Name)
		}
	}
	return names
}

// overrides are run's per-launch flags.
type overrides struct {
	mux, backend, model *string
	safe                bool
}

func parseOverrides(args []string, log io.Writer) (overrides, []string, error) {
	var o overrides
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(log)
	fs.Func("mux", "", func(v string) error { o.mux = &v; return nil })
	fs.Func("backend", "", func(v string) error { o.backend = &v; return nil })
	fs.Func("model", "", func(v string) error { o.model = &v; return nil })
	fs.BoolVar(&o.safe, "safe", false, "")
	if err := fs.Parse(args); err != nil {
		return o, nil, err
	}
	return o, fs.Args(), nil
}

func (o overrides) apply(cfg *Config, p Profile) (Profile, error) {
	if o.backend != nil {
		b, ok := cfg.Backend(*o.backend)
		if !ok {
			return p, fmt.Errorf("no backend %q", *o.backend)
		}
		p.Backend, p.Model = b, b.Model
	}
	if o.model != nil {
		p.Model = *o.model
	}
	p.Safe = p.Safe || o.safe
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
  claude-switcher alias add <name> [--account a] [--backend b] [--model id] [--mux m]
  claude-switcher alias edit <name> [--account a] [--backend b] [--model id] [--mux m]
  claude-switcher alias remove <name>
An empty value (--model "") clears a field. In a terminal, add and edit ask for anything left out.`

func aliasCmd(cfg *Config, path, home string, args []string, out, log io.Writer) error {
	if len(args) == 0 || args[0] == "list" {
		return printAliases(cfg, out)
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "add", "edit":
		name, fields, err := parseAliasFlags(rest, log)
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

// parseAliasFlags takes the name first or last and returns only the flags given.
func parseAliasFlags(args []string, log io.Writer) (string, map[string]string, error) {
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	fields := map[string]string{}
	fs := flag.NewFlagSet("alias", flag.ContinueOnError)
	fs.SetOutput(log)
	for _, f := range []string{"account", "backend", "model", "mux"} {
		fs.Func(f, "", func(v string) error { fields[f] = v; return nil })
	}
	fs.BoolFunc("safe", "", func(v string) error {
		if _, err := strconv.ParseBool(v); err != nil {
			return fmt.Errorf("--safe takes true or false")
		}
		fields["safe"] = v
		return nil
	})
	if err := fs.Parse(args); err != nil {
		return "", nil, err
	}
	switch {
	case name == "" && fs.NArg() == 1:
		name = fs.Arg(0)
	case fs.NArg() > 0:
		return "", nil, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	return strings.TrimSpace(name), fields, nil
}

func addOrEdit(cfg *Config, path, home, sub, name string, fields map[string]string, log io.Writer) error {
	if acct, ok := fields["account"]; ok && acct != "" {
		a, err := cfg.Resolve(acct)
		if err != nil {
			return err
		}
		fields["account"] = a.Name
	}
	var current Alias
	if sub == "add" {
		if old := cfg.alias(name); old != nil {
			return fmt.Errorf("alias %q already exists (%s); change it with: alias edit %s", name, describe(*old), name)
		}
		if cfg.account(name) != nil {
			return fmt.Errorf("%q is an account name; pick another alias", name)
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
	setFields(&current, fields)

	interactive := isTerminal(os.Stdin) && isTerminal(os.Stdout)
	needsForm := len(fields) == 0 || (sub == "add" && current.Account == "" && current.Backend == "")
	if needsForm {
		if !interactive {
			return fmt.Errorf("%s %s needs --account or --backend outside a terminal\n%s", sub, name, aliasUsage)
		}
		edited, ok, err := aliasForm(cfg, current, sub == "add")
		if err != nil || !ok {
			return err
		}
		current = edited
	}

	if sub == "add" {
		err := cfg.AddAlias(current)
		if err != nil {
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

func setFields(a *Alias, fields map[string]string) {
	for k, v := range fields {
		switch k {
		case "account":
			a.Account = v
		case "backend":
			a.Backend = v
		case "model":
			a.Model = v
		case "mux":
			a.Mux = v
		case "safe":
			a.Safe, _ = strconv.ParseBool(v)
		}
	}
}

func printAliases(cfg *Config, out io.Writer) error {
	if len(cfg.Aliases) == 0 {
		fmt.Fprintln(out, "no aliases yet; add one with: claude-switcher alias add <name>")
		return nil
	}
	var rows [][]string
	for _, a := range cfg.Aliases {
		b, _ := cfg.Backend(a.Backend)
		perms := "-"
		if b.SkipPermissions {
			perms = working.Render("skipped")
			if a.Safe {
				perms = good.Render("safe")
			}
		}
		rows = append(rows, []string{accent.Render(a.Name), orDash(a.Account), b.Name, orDash(shortModel(a.Model)),
			cmp.Or(a.Mux, dim.Render("default ("+cmp.Or(cfg.Mux, "none")+")")), perms, a.Name + "claude"})
	}
	return printTable(out, []string{"ALIAS", "ACCOUNT", "BACKEND", "MODEL", "MUX", "PROMPTS", "COMMAND"}, rows)
}

func statusCmd(cfg *Config, home string, out io.Writer) error {
	logins := fetchLogins(cfg, home)
	saveLogins(loginsPath(), logins)
	now := time.Now()
	var rows [][]string
	for _, a := range cfg.Accounts {
		l := logins[a.Name]
		state, lvl := l.State(now)
		exp := "-"
		if l.ExpiresAt != nil {
			exp = l.ExpiresAt.Local().Format("Mon Jan 2 15:04")
		}
		rows = append(rows, []string{accent.Render(a.Name), orDash(cmp.Or(l.Email, a.Label)), orDash(l.Plan()), levelStyle(lvl).Render("● " + state), exp})
	}
	return printTable(out, []string{"ACCOUNT", "EMAIL", "PLAN", "LOGIN", "EXPIRES"}, rows)
}

func authCmd(cfg *Config, home, verb string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: claude-switcher %s <account>", verb)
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

func backendsCmd(cfg *Config, out io.Writer) error {
	var rows [][]string
	for _, b := range cfg.AllBackends() {
		perms := "asks"
		if b.SkipPermissions {
			perms = working.Render("skipped")
		}
		rows = append(rows, []string{accent.Render(b.Name), cmp.Or(b.Command, "claude"), orDash(b.API), orDash(b.BaseURL), orDash(shortModel(b.Model)), perms})
	}
	return printTable(out, []string{"BACKEND", "COMMAND", "API", "URL", "MODEL", "PROMPTS"}, rows)
}
