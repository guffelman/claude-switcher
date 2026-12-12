package main

import (
	"os"
	"slices"
	"strings"
)

const configVar = "CLAUDE_CONFIG_DIR"

var scriptFlags = []string{"-p", "--print", "-v", "--version", "-h", "--help"}

// skipMenu says when to run Claude with the environment as it is: there is
// nobody to ask, nothing to choose, the arguments are a one-shot command that
// should not stop for a prompt, or an account is already set.
func skipMenu(cfg *Config, args []string, interactive bool) bool {
	return !interactive || len(cfg.Accounts)+len(cfg.Aliases) == 0 || scripted(args) || os.Getenv(configVar) != ""
}

func scripted(args []string) bool {
	for _, a := range args {
		if slices.Contains(scriptFlags, a) {
			return true
		}
	}
	return false
}

func envFor(a Account, environ []string, home string) []string {
	env := make([]string, 0, len(environ)+1)
	for _, kv := range environ {
		if !strings.HasPrefix(strings.ToUpper(kv), configVar+"=") {
			env = append(env, kv)
		}
	}
	if dir := a.ConfigDir(home); !samePath(dir, standardDir(home)) {
		env = append(env, configVar+"="+dir)
	}
	return env
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
