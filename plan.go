package main

import (
	"cmp"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// host is the part of the running process a launch plan depends on.
type host struct {
	home    string
	cwd     string
	pid     int
	environ []string
	look    func(string) (string, error)
	term    bool
	// exe is this binary, which starts tmux panes so their environment stays off the command line.
	exe string
}

func currentHost(home string) host {
	cwd, _ := os.Getwd()
	exe, _ := os.Executable()
	return host{
		home:    home,
		cwd:     cwd,
		pid:     os.Getpid(),
		environ: os.Environ(),
		look:    exec.LookPath,
		term:    isTerminal(os.Stdin) && isTerminal(os.Stdout),
		exe:     exe,
	}
}

func (h host) getenv(key string) string {
	for _, kv := range h.environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// plan is a resolved command line. Layout, when set, is a zellij layout the
// runner writes to a file and passes as the last argument.
type plan struct {
	Path   string
	Args   []string
	Env    []string
	Layout string
	Warn   string
	// EnvFile asks the runner to write Env to a private file and put its path where envFileArg stands.
	EnvFile bool
}

// envFileArg is replaced by the env file's path when the plan runs.
const envFileArg = "\x00envfile"

var anthropicModelVars = []string{"ANTHROPIC_MODEL", "ANTHROPIC_SMALL_FAST_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_SONNET_MODEL", "ANTHROPIC_DEFAULT_HAIKU_MODEL"}

// muxSkip are variables that describe the outer terminal, which the multiplexer sets for itself.
var muxSkip = []string{"TERM", "TERM_PROGRAM", "TERM_PROGRAM_VERSION", "TMUX", "TMUX_PANE", "ZELLIJ", "ZELLIJ_SESSION_NAME", "STY", "ZMX_SESSION", "WINDOW", "SHLVL", "PWD", "OLDPWD"}

var insideVar = map[string]string{"tmux": "TMUX", "zellij": "ZELLIJ", "screen": "STY", "zmx": "ZMX_SESSION"}

func planLaunch(p Profile, args []string, h host) (plan, error) {
	b := p.Provider
	command := cmp.Or(b.Command, "claude")
	path, err := commandPath(command, h)
	if err != nil {
		return plan{}, err
	}
	env := profileEnv(p, h)
	pre := slices.Clone(b.Args)
	if b.SkipPermissions && !p.Safe {
		pre = append(pre, "--dangerously-skip-permissions")
	}
	if b.API == "" && p.Model != "" && command == "claude" {
		pre = append(pre, "--model", p.Model)
	}
	mux, warn := p.Mux, ""
	if p.RemoteControl && !scripted(args) {
		switch {
		case !remoteCapable(b):
			warn = "remote control needs a Claude account; skipped for provider " + b.Name
		case !typedRemote(args):
			pre = append(pre, "--remote-control", filepath.Base(h.cwd))
		}
		if remoteCapable(b) && mux == "none" && !p.MuxSet {
			mux = "tmux"
		}
	}
	pl := wrapMux(plan{Path: path, Args: append(pre, args...), Env: env}, mux, h)
	if warn != "" {
		pl.Warn = strings.TrimPrefix(pl.Warn+"; "+warn, "; ")
	}
	return pl, nil
}

func runsClaude(b Provider) bool {
	return strings.TrimSuffix(filepath.Base(cmp.Or(b.Command, "claude")), ".exe") == "claude"
}

// remoteCapable says whether a provider signs in to claude.ai, which Remote Control needs.
func remoteCapable(b Provider) bool {
	return b.API == "" && runsClaude(b)
}

func typedRemote(args []string) bool {
	return slices.ContainsFunc(args, func(a string) bool {
		return a == "--remote-control" || strings.HasPrefix(a, "--remote-control=")
	})
}

func commandPath(command string, h host) (string, error) {
	if command == "claude" {
		if p := h.getenv("CLAUDE_SWITCHER_CLAUDE"); p != "" {
			return p, nil
		}
	}
	if filepath.IsAbs(command) {
		return command, nil
	}
	p, err := h.look(command)
	if err != nil {
		if command == "claude" {
			return "", fmt.Errorf("claude not found on PATH; install Claude Code or set CLAUDE_SWITCHER_CLAUDE")
		}
		return "", fmt.Errorf("%s not found on PATH; install it to use this profile", command)
	}
	return p, nil
}

func profileEnv(p Profile, h host) []string {
	b := p.Provider
	set := map[string]string{}
	var unset []string

	configVar := b.ConfigVar
	if configVar == "" && runsClaude(b) {
		configVar = "CLAUDE_CONFIG_DIR"
	}
	if p.Account != nil && configVar != "" {
		unset = append(unset, configVar)
		dir := p.Account.ConfigDir(h.home)
		if configVar != "CLAUDE_CONFIG_DIR" || !samePath(dir, standardDir(h.home)) {
			set[configVar] = dir
		}
	}

	key := "local"
	if b.APIKeyEnv != "" {
		key = h.getenv(b.APIKeyEnv)
	}
	switch b.API {
	case "anthropic":
		if b.BaseURL != "" {
			unset = append(unset, "ANTHROPIC_API_KEY")
			set["ANTHROPIC_BASE_URL"] = b.BaseURL
			set["ANTHROPIC_AUTH_TOKEN"] = key
			set["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] = "1"
		}
		if p.Model != "" {
			for _, v := range anthropicModelVars {
				set[v] = p.Model
			}
		}
		if b.Context > 0 {
			set["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = strconv.Itoa(b.Context)
		}
	case "openai":
		if b.BaseURL != "" {
			unset = append(unset, "ANTHROPIC_API_KEY")
			set["OPENCLAUDE_USE_OPENAI"] = "1"
			set["CLAUDE_CODE_USE_OPENAI"] = "1"
			set["OPENAI_BASE_URL"] = b.BaseURL
			set["OPENAI_API_KEY"] = key
		}
		if p.Model != "" {
			set["OPENAI_MODEL"] = p.Model
		}
	}
	for k, v := range b.Env {
		set[k] = v
	}

	env := make([]string, 0, len(h.environ)+len(set))
	for _, kv := range h.environ {
		k, _, _ := strings.Cut(kv, "=")
		if _, replaced := set[k]; !replaced && !slices.Contains(unset, k) {
			env = append(env, kv)
		}
	}
	keys := make([]string, 0, len(set))
	for k := range set {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		env = append(env, k+"="+set[k])
	}
	return env
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

func sessionName(cwd string, pid int) string {
	base := unsafeName.ReplaceAllString(filepath.Base(cwd), "-")
	if len(base) > 24 {
		base = base[:24]
	}
	return fmt.Sprintf("claude-%s-%d", base, pid)
}

// wrapMux runs the plan inside the profile's multiplexer. It runs it directly
// when there is no terminal, when already inside that multiplexer, or when the
// multiplexer is not installed.
func wrapMux(pl plan, mux string, h host) plan {
	if mux == "" || mux == "none" || !h.term || h.getenv(insideVar[mux]) != "" {
		return pl
	}
	path, err := h.look(mux)
	if err != nil {
		pl.Warn = mux + " not found; running without a multiplexer"
		return pl
	}
	name := sessionName(h.cwd, h.pid)
	switch mux {
	case "tmux":
		return plan{Path: path, Args: tmuxArgs(pl, name, h), Env: pl.Env, EnvFile: true}
	case "screen":
		return plan{Path: path, Args: append([]string{"-S", name, pl.Path}, pl.Args...), Env: pl.Env}
	case "zmx":
		return plan{Path: path, Args: append([]string{"attach", name, pl.Path}, pl.Args...), Env: pl.Env}
	case "zellij":
		return plan{Path: path, Args: []string{"--session", name, "--new-session-with-layout"}, Env: pl.Env, Layout: zellijLayout(pl, h.cwd)}
	}
	return pl
}

// tmuxArgs starts a session whose pane runs `claude-switcher pane-exec`: it
// loads the launch environment from a private file, so no value appears on a
// command line, and replaces the environment the tmux server would hand the
// pane, which may carry another launch's variables.
func tmuxArgs(pl plan, name string, h host) []string {
	args := []string{
		"start-server", ";",
		"set-option", "-s", "extended-keys", "on", ";",
		"set-option", "-s", "extended-keys-format", "csi-u", ";",
		"set-option", "-s", "terminal-features[90]", "xterm*:extkeys", ";",
		"set-option", "-s", "focus-events", "on", ";",
		"new-session", "-s", name, "-c", strings.ReplaceAll(h.cwd, "#", "##"),
		tmuxLiteral(h.exe), "pane-exec", envFileArg, tmuxLiteral(pl.Path),
	}
	for _, a := range pl.Args {
		args = append(args, tmuxLiteral(a))
	}
	return append(args, ";",
		"set-option", "status", "off", ";",
		"set-option", "mouse", "on", ";",
		"set-option", "-w", "allow-passthrough", "on", ";",
		"set-option", "history-limit", "50000", ";",
		"set-option", "prefix", "None", ";",
		"set-option", "prefix2", "None", ";",
		"set-option", "key-table", tmuxKeyTable, ";",
		"run-shell", "-b", tmuxShellWord(h.exe)+" tmux-keys", ";",
		"set-option", "set-titles", "on", ";",
		"set-option", "set-titles-string", "#{pane_title}")
}

// paneEnv is the saved launch environment with the multiplexer's own terminal variables on top.
func paneEnv(saved, current []string) []string {
	env := make([]string, 0, len(saved)+4)
	for _, kv := range saved {
		if k, _, _ := strings.Cut(kv, "="); !slices.Contains(muxSkip, k) {
			env = append(env, kv)
		}
	}
	for _, kv := range current {
		if k, _, _ := strings.Cut(kv, "="); slices.Contains(muxSkip, k) {
			env = append(env, kv)
		}
	}
	return env
}

// tmuxLiteral keeps an argument that ends in ";" from being read as a tmux command separator.
func tmuxLiteral(a string) string {
	if strings.HasSuffix(a, ";") {
		return a[:len(a)-1] + `\;`
	}
	return a
}

func kdl(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

func zellijLayout(pl plan, cwd string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "layout {\n    pane command=%s cwd=%s close_on_exit=true {\n", kdl(pl.Path), kdl(cwd))
	if len(pl.Args) > 0 {
		b.WriteString("        args")
		for _, a := range pl.Args {
			b.WriteString(" " + kdl(a))
		}
		b.WriteString("\n")
	}
	b.WriteString("    }\n}\n")
	return b.String()
}
