package main

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func rcConfig() *Config {
	cfg := testConfig()
	cfg.Accounts = append(cfg.Accounts,
		Account{Name: "phone", RemoteControl: true},
		Account{Name: "local", Provider: "omlx", RemoteControl: true})
	return cfg
}

func TestRemoteControlLaunch(t *testing.T) {
	cfg := rcConfig()
	p, err := cfg.Profile("phone")
	must(t, err)
	if !p.RemoteControl {
		t.Fatal("a profile with remoteControl should launch with it")
	}

	pl, err := planLaunch(p, []string{"fix the build"}, testHost())
	must(t, err)
	if pl.Path != "/bin/tmux" {
		t.Errorf("remote control should keep the session in tmux so it outlives the terminal: %s", pl.Path)
	}
	i := slices.Index(pl.Args, "--remote-control")
	if i < 0 || pl.Args[i+1] != "my project" || pl.Args[len(pl.Args)-1] == "--remote-control" {
		t.Errorf("args = %v", pl.Args)
	}
	if !slices.Contains(pl.Args, "fix the build") {
		t.Errorf("the prompt must stay a prompt, not the session name: %v", pl.Args)
	}

	p.Mux, p.MuxSet = "none", true
	pl, err = planLaunch(p, nil, testHost())
	must(t, err)
	if pl.Path != "/bin/claude" || !slices.Equal(pl.Args, []string{"--remote-control", "my project"}) {
		t.Errorf("a multiplexer chosen for the launch wins: %s %v", pl.Path, pl.Args)
	}

	pl, err = planLaunch(p, []string{"--remote-control", "mine"}, testHost())
	must(t, err)
	if strings.Count(strings.Join(pl.Args, " "), "--remote-control") != 1 {
		t.Errorf("a typed --remote-control should not be doubled: %v", pl.Args)
	}

	pl, err = planLaunch(p, []string{"-p", "hi"}, testHost())
	must(t, err)
	if slices.Contains(pl.Args, "--remote-control") {
		t.Errorf("a one-shot command has no session to control: %v", pl.Args)
	}
}

func TestRemoteControlLocalProvider(t *testing.T) {
	p, err := rcConfig().Profile("local")
	must(t, err)
	pl, err := planLaunch(p, nil, testHost())
	must(t, err)
	if slices.Contains(pl.Args, "--remote-control") || pl.Path != "/bin/claude" {
		t.Errorf("a local provider cannot use remote control: %s %v", pl.Path, pl.Args)
	}
	if !strings.Contains(pl.Warn, "remote control") {
		t.Errorf("skipping should say so: %q", pl.Warn)
	}
}

func TestRemoteControlFlags(t *testing.T) {
	cfg := rcConfig()
	cfg.Aliases = append(cfg.Aliases, Alias{Name: "wrc", Profile: "work", Args: []string{"--rc"}})

	p, _ := cfg.Profile("wrc")
	p, rest, err := p.withLaunchArgs([]string{"hi"})
	must(t, err)
	if !p.RemoteControl || !slices.Equal(rest, []string{"hi"}) {
		t.Errorf("--rc in an alias's options: %v %v", p.RemoteControl, rest)
	}

	p, _ = cfg.Profile("wrc")
	if p, _, _ = p.withLaunchArgs([]string{"--no-rc"}); p.RemoteControl {
		t.Error("a typed --no-rc should win over the alias's --rc")
	}

	p, _ = cfg.Profile("phone")
	if p, _, _ = p.withLaunchArgs([]string{"--no-rc"}); p.RemoteControl {
		t.Error("--no-rc should turn off the profile's remote control")
	}

	cfg.Aliases = append(cfg.Aliases, Alias{Name: "wm", Profile: "work", Args: []string{"--rc", "--model", "alias-model"}})
	var log strings.Builder
	o, rest, err := parseOverrides([]string{"--no-rc", "--model", "typed", "wm"}, &log)
	must(t, err)
	p, err = overrides{mux: o.mux}.apply(cfg.mustProfile(t, rest[0]))
	must(t, err)
	p, _, err = p.withLaunchArgs(o.launchArgs())
	must(t, err)
	if p.RemoteControl || p.Model != "typed" {
		t.Errorf("run flags should win over the alias's options: rc %v model %q", p.RemoteControl, p.Model)
	}
}

func TestRemoteServerMissingDir(t *testing.T) {
	var out strings.Builder
	err := rcCmd(rcConfig(), t.TempDir(), []string{"phone", filepath.Join(t.TempDir(), "typo")}, &out)
	if err == nil || out.Len() > 0 {
		t.Errorf("a missing dir should not start a server (tmux would serve home instead): %v %q", err, out.String())
	}
}

func (c *Config) mustProfile(t *testing.T, name string) Profile {
	t.Helper()
	p, err := c.Profile(name)
	must(t, err)
	return p
}

func TestEditRemoteControl(t *testing.T) {
	cfg := rcConfig()
	path := filepath.Join(t.TempDir(), "accounts.json")
	var log strings.Builder
	must(t, editProfile(cfg, path, "/h", []string{"work", "--rc", "on"}, &log))
	if !cfg.mustProfile(t, "work").RemoteControl {
		t.Error("edit --rc on")
	}
	must(t, editProfile(cfg, path, "/h", []string{"work", "--rc", "off"}, &log))
	if cfg.mustProfile(t, "work").RemoteControl {
		t.Error("edit --rc off")
	}
	if err := editProfile(cfg, path, "/h", []string{"work", "--rc", "maybe"}, &log); err == nil {
		t.Error("--rc takes on or off")
	}
}

func TestRemoteServerPlan(t *testing.T) {
	cfg := rcConfig()
	p := cfg.mustProfile(t, "w")
	h := testHost("CLAUDE_CONFIG_DIR=/old")
	pl, _, err := planServer(p, "/src", nil, h)
	must(t, err)
	if i := slices.Index(pl.Args, "remote-control"); !slices.Equal(pl.Args[i:i+3], []string{"remote-control", "--spawn", "same-dir"}) {
		t.Errorf("without a choice the server should not stop to ask for a spawn mode: %q", pl.Args)
	}
	pl, _, err = planServer(p, "/src", []string{"--session-id", "abc"}, h)
	must(t, err)
	if slices.Contains(pl.Args, "--spawn") {
		t.Errorf("--session-id cannot be combined with a spawn mode: %q", pl.Args)
	}

	pl, name, err := planServer(p, "/src/my.app", []string{"--spawn", "worktree"}, h)
	must(t, err)
	if name != "rc-work-my-app" {
		t.Errorf("session name = %q", name)
	}
	want := []string{"new-session", "-d", "-s", "rc-work-my-app", "-c", "/src/my.app",
		"/opt/claude-switcher", "pane-exec", envFileArg, "/bin/claude", "remote-control", "--spawn", "worktree",
		";", "set-option", "-w", "-t", "=rc-work-my-app:", "remain-on-exit", "on"}
	if pl.Path != "/bin/tmux" || !slices.Equal(pl.Args, want) || !pl.EnvFile {
		t.Errorf("plan = %s %q", pl.Path, pl.Args)
	}
	if envMap(pl.Env)["CLAUDE_CONFIG_DIR"] != filepath.Join("/h", ".claude-work") {
		t.Errorf("the server should run under the profile's login: %v", pl.Env)
	}

	if _, _, err := planServer(cfg.mustProfile(t, "local"), "/src", nil, h); err == nil {
		t.Error("a local provider cannot run a remote control server")
	}
	h.look = fakeLook("claude")
	if _, _, err := planServer(p, "/src", nil, h); err == nil || !strings.Contains(err.Error(), "tmux") {
		t.Errorf("no tmux: %v", err)
	}
}
