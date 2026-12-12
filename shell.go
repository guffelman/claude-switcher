package main

import (
	"fmt"
	"strings"
)

type shellSyntax struct {
	quote   func(string) string
	wrapper string
	command string
}

var shells = map[string]shellSyntax{
	"zsh":  posix,
	"bash": posix,
	"sh":   posix,
	"fish": {
		quote: func(s string) string {
			return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
		},
		wrapper: "function claude\n    %s pick $argv\nend\n",
		command: "function %s\n    %s run %s $argv\nend\n",
	},
	"powershell": {
		quote:   func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" },
		wrapper: "function claude { & %s pick @args }\n",
		command: "function %s { & %s run %s @args }\n",
	},
}

var posix = shellSyntax{
	quote:   func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" },
	wrapper: "claude() { %s pick \"$@\"; }\n",
	command: "%s() { %s run %s \"$@\"; }\n",
}

// initScript prints shell code that wraps `claude` with the account menu and
// defines a <name>claude command for every account name and alias.
func initScript(shell string, cfg *Config, exe string) (string, error) {
	sh, ok := shells[shell]
	if !ok {
		return "", fmt.Errorf("unsupported shell %q (zsh, bash, sh, fish, powershell)", shell)
	}
	exe = sh.quote(exe)

	var b strings.Builder
	fmt.Fprintf(&b, sh.wrapper, exe)
	for _, a := range cfg.Accounts {
		for _, n := range append([]string{a.Name}, a.Aliases...) {
			fmt.Fprintf(&b, sh.command, n+"claude", exe, a.Name)
		}
	}
	return b.String(), nil
}
