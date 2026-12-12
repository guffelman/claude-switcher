package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
)

const configVar = "CLAUDE_CONFIG_DIR"

var scriptFlags = []string{"-p", "--print", "-v", "--version", "-h", "--help"}

// choose shows the account menu and returns the pick. It returns nil, meaning
// "run claude with the environment as it is", when there is nobody to ask or
// the arguments are a one-shot command that should not stop for a prompt.
func choose(cfg *Config, args []string, interactive bool, in io.Reader, out io.Writer) (*Account, error) {
	if !interactive || len(cfg.Accounts) == 0 || scripted(args) || os.Getenv(configVar) != "" {
		return nil, nil
	}
	for i, a := range cfg.Accounts {
		fmt.Fprintf(out, "%d) %-14s %-32s %s\n", i+1, a.Name, a.Label, strings.Join(a.Aliases, " "))
	}
	fmt.Fprint(out, "account: ")

	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		return nil, fmt.Errorf("no account chosen")
	}
	return cfg.Resolve(line)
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

func claudePath() (string, error) {
	if p := os.Getenv("CLAUDE_SWITCHER_CLAUDE"); p != "" {
		return p, nil
	}
	if p, err := exec.LookPath("claude-tmux"); err == nil {
		return p, nil
	}
	p, err := exec.LookPath("claude")
	if err != nil {
		return "", fmt.Errorf("claude not found on PATH; install Claude Code or set CLAUDE_SWITCHER_CLAUDE")
	}
	return p, nil
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}
