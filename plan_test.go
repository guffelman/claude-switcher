package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func fakeLook(have ...string) func(string) (string, error) {
	return func(name string) (string, error) {
		if slices.Contains(have, name) {
			return "/bin/" + name, nil
		}
		return "", os.ErrNotExist
	}
}

func testHost(env ...string) host {
	return host{
		home:    filepath.FromSlash("/h"),
		cwd:     "/work/my project",
		pid:     42,
		environ: env,
		look:    fakeLook("claude", "openclaude", "tmux", "screen", "zellij", "zmx"),
		exe:     "/opt/claude-switcher",
		term:    true,
	}
}

func TestPlanClaudeAccount(t *testing.T) {
	cfg := testConfig()
	p, _ := cfg.Profile("w")
	pl, err := planLaunch(p, []string{"--resume"}, testHost("PATH=/bin", "CLAUDE_CONFIG_DIR=/old", "ANTHROPIC_BASE_URL=http://stale"))
	must(t, err)
	env := envMap(pl.Env)
	if pl.Path != "/bin/claude" || !slices.Equal(pl.Args, []string{"--resume"}) {
		t.Errorf("plan = %s %v", pl.Path, pl.Args)
	}
	if env["CLAUDE_CONFIG_DIR"] != filepath.Join("/h", ".claude-work") {
		t.Errorf("config dir = %q", env["CLAUDE_CONFIG_DIR"])
	}
	if env["PATH"] != "/bin" || env["ANTHROPIC_BASE_URL"] != "http://stale" {
		t.Errorf("unrelated environment should pass through: %v", env)
	}
}

func TestPlanLocalAnthropicBackend(t *testing.T) {
	cfg := testConfig()
	cfg.Providers = []Provider{{Name: "omlx", Command: "claude", API: "anthropic", BaseURL: "http://127.0.0.1:8000",
		Model: "tiel", Context: 131072, Args: []string{"--dangerously-skip-permissions"}}}
	cfg.Accounts = append(cfg.Accounts, Account{Name: "local", Provider: "omlx"})
	p, err := cfg.Profile("local")
	must(t, err)
	pl, err := planLaunch(p, []string{"hi"}, testHost("ANTHROPIC_API_KEY=sk-real"))
	must(t, err)
	env := envMap(pl.Env)
	for k, want := range map[string]string{
		"ANTHROPIC_BASE_URL":                       "http://127.0.0.1:8000",
		"ANTHROPIC_AUTH_TOKEN":                     "local",
		"ANTHROPIC_MODEL":                          "tiel",
		"ANTHROPIC_SMALL_FAST_MODEL":               "tiel",
		"ANTHROPIC_DEFAULT_OPUS_MODEL":             "tiel",
		"ANTHROPIC_DEFAULT_SONNET_MODEL":           "tiel",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL":            "tiel",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "1",
		"CLAUDE_CODE_MAX_CONTEXT_TOKENS":           "131072",
	} {
		if env[k] != want {
			t.Errorf("%s = %q, want %q", k, env[k], want)
		}
	}
	if _, ok := env["ANTHROPIC_API_KEY"]; ok {
		t.Error("a real Anthropic key must not reach a local server")
	}
	if !slices.Equal(pl.Args, []string{"--dangerously-skip-permissions", "hi"}) {
		t.Errorf("args = %v", pl.Args)
	}
}

func TestPlanOpenclaude(t *testing.T) {
	cfg := testConfig()
	cfg.Providers = []Provider{{Name: "lmstudio", Command: "openclaude", API: "openai", BaseURL: "http://localhost:1234/v1", APIKeyEnv: "LM_KEY", Env: map[string]string{"X": "1"}}}
	cfg.Accounts = append(cfg.Accounts,
		Account{Name: "oc", Provider: "openclaude"},
		Account{Name: "lm", Provider: "lmstudio", Model: "qwen"})

	p, _ := cfg.Profile("oc")
	pl, err := planLaunch(p, nil, testHost("CLAUDE_CONFIG_DIR=/x"))
	must(t, err)
	env := envMap(pl.Env)
	if pl.Path != "/bin/openclaude" || env["OPENCLAUDE_USE_OPENAI"] != "" || env["CLAUDE_CONFIG_DIR"] != "/x" {
		t.Errorf("plain openclaude should keep its own provider setup: %s %v", pl.Path, env)
	}

	p, _ = cfg.Profile("lm")
	pl, err = planLaunch(p, nil, testHost("LM_KEY=k1"))
	must(t, err)
	env = envMap(pl.Env)
	for k, want := range map[string]string{"OPENCLAUDE_USE_OPENAI": "1", "OPENAI_BASE_URL": "http://localhost:1234/v1", "OPENAI_MODEL": "qwen", "OPENAI_API_KEY": "k1", "X": "1"} {
		if env[k] != want {
			t.Errorf("%s = %q, want %q", k, env[k], want)
		}
	}
	if _, ok := env["CLAUDE_CONFIG_DIR"]; ok {
		t.Error("openclaude ignores CLAUDE_CONFIG_DIR; the account dir must not be set for it by default")
	}
}

func TestPlanMissingCommand(t *testing.T) {
	cfg := testConfig()
	cfg.Accounts = append(cfg.Accounts, Account{Name: "oc", Provider: "openclaude"})
	p, _ := cfg.Profile("oc")
	h := testHost()
	h.look = fakeLook("claude")
	if _, err := planLaunch(p, nil, h); err == nil || !strings.Contains(err.Error(), "openclaude") {
		t.Errorf("missing openclaude: %v", err)
	}
}

func TestPlanMux(t *testing.T) {
	cfg := testConfig()
	p, _ := cfg.Profile("work")

	p.Mux = "tmux"
	pl, err := planLaunch(p, []string{"a b"}, testHost("PATH=/bin"))
	must(t, err)
	joined := strings.Join(pl.Args, " ")
	if pl.Path != "/bin/tmux" || !pl.EnvFile || !strings.Contains(joined, "new-session -s claude-my-project-42 -c /work/my project /opt/claude-switcher pane-exec") || !slices.Contains(pl.Args, "a b") {
		t.Errorf("tmux plan: %s %q", pl.Path, pl.Args)
	}
	if slices.Contains(pl.Args, "PATH=/bin") || slices.Contains(pl.Args, "-e") {
		t.Errorf("environment values must stay off the tmux command line: %q", pl.Args)
	}

	for _, want := range []string{"set-option prefix None ;", "set-option prefix2 None ;", "set-option key-table claude-switcher ;", "tmux-keys ;", "set-option -s focus-events on ;", "set-option -w allow-passthrough on"} {
		if !strings.Contains(joined, want) {
			t.Errorf("images need %q: %q", want, pl.Args)
		}
	}

	p.Mux = "screen"
	pl, _ = planLaunch(p, nil, testHost())
	if pl.Path != "/bin/screen" || !slices.Equal(pl.Args[:3], []string{"-S", "claude-my-project-42", "/bin/claude"}) {
		t.Errorf("screen plan: %s %q", pl.Path, pl.Args)
	}

	p.Mux = "zmx"
	pl, _ = planLaunch(p, []string{"--verbose"}, testHost())
	if pl.Path != "/bin/zmx" || !slices.Equal(pl.Args[:3], []string{"attach", "claude-my-project-42", "/bin/claude"}) || !slices.Contains(pl.Args, "--verbose") {
		t.Errorf("zmx plan: %s %q", pl.Path, pl.Args)
	}
	if pl, _ = planLaunch(p, nil, testHost("ZMX_SESSION=outer")); pl.Path != "/bin/claude" {
		t.Errorf("inside zmx claude should run directly, got %s", pl.Path)
	}

	p.Mux = "zellij"
	pl, _ = planLaunch(p, []string{`say "hi"`}, testHost())
	if pl.Path != "/bin/zellij" || pl.Layout == "" || !strings.Contains(pl.Layout, `command="/bin/claude"`) || !strings.Contains(pl.Layout, `"say \"hi\""`) {
		t.Errorf("zellij plan: %s %q\n%s", pl.Path, pl.Args, pl.Layout)
	}

	for name, h := range map[string]host{
		"inside tmux":  testHost("TMUX=/tmp/s,1,0"),
		"not terminal": func() host { h := testHost(); h.term = false; return h }(),
		"no tmux":      func() host { h := testHost(); h.look = fakeLook("claude"); return h }(),
	} {
		p.Mux = "tmux"
		pl, err := planLaunch(p, nil, h)
		if err != nil || pl.Path != "/bin/claude" {
			t.Errorf("%s: should run claude directly, got %s %v", name, pl.Path, err)
		}
	}
}

func TestPlanClaudeModelFlag(t *testing.T) {
	cfg := testConfig()
	cfg.Aliases = append(cfg.Aliases, Alias{Name: "wopus", Profile: "work", Model: "opus"})
	p, _ := cfg.Profile("wopus")
	pl, err := planLaunch(p, []string{"hi"}, testHost())
	must(t, err)
	if !slices.Equal(pl.Args, []string{"--model", "opus", "hi"}) {
		t.Errorf("args = %v", pl.Args)
	}
	if _, ok := envMap(pl.Env)["ANTHROPIC_MODEL"]; ok {
		t.Error("plain Claude takes the model as a flag, not the env override")
	}
}

func TestPlanOpenAIKeepsRealKeysFromLocalServers(t *testing.T) {
	cfg := testConfig()
	cfg.Providers = []Provider{{Name: "lm", Command: "openclaude", API: "openai", BaseURL: "http://localhost:1234/v1"}}
	cfg.Accounts = append(cfg.Accounts, Account{Name: "lmx", Provider: "lm", Model: "q"})
	p, _ := cfg.Profile("lmx")
	pl, err := planLaunch(p, nil, testHost("OPENAI_API_KEY=sk-real", "ANTHROPIC_API_KEY=sk-ant-real"))
	must(t, err)
	env := envMap(pl.Env)
	if env["OPENAI_API_KEY"] != "local" {
		t.Errorf("OPENAI_API_KEY = %q, want the local placeholder", env["OPENAI_API_KEY"])
	}
	if _, ok := env["ANTHROPIC_API_KEY"]; ok {
		t.Error("an Anthropic key must not go along to an OpenAI-compatible server")
	}
	if env["CLAUDE_CODE_USE_OPENAI"] != "1" || env["OPENCLAUDE_USE_OPENAI"] != "1" {
		t.Errorf("openclaude versions read either switch: %v", env)
	}
}

func TestTmuxArgsAreLiteral(t *testing.T) {
	cfg := testConfig()
	p, _ := cfg.Profile("personal")
	p.Mux = "tmux"
	h := testHost()
	h.cwd = "/w/#(touch pwned)"
	pl, err := planLaunch(p, []string{"fix the bug;", ";"}, h)
	must(t, err)
	if i := slices.Index(pl.Args, "-c"); pl.Args[i+1] != "/w/##(touch pwned)" {
		t.Errorf("start directory must not be a tmux format: %q", pl.Args[i+1])
	}
	i := slices.Index(pl.Args, "pane-exec")
	end := i + slices.Index(pl.Args[i:], ";")
	want := []string{"pane-exec", envFileArg, "/bin/claude", `fix the bug\;`, `\;`}
	if !slices.Equal(pl.Args[i:end], want) {
		t.Errorf("pane command = %q, want %q", pl.Args[i:end], want)
	}
}

func TestPaneEnv(t *testing.T) {
	saved := []string{"CLAUDE_CONFIG_DIR=/a", "TERM=outer", "TOKEN=x=y"}
	current := []string{"CLAUDE_CONFIG_DIR=/stale", "TERM=tmux-256color", "TMUX=/s,1,0", "STALE=1"}
	got := paneEnv(saved, current)
	want := []string{"CLAUDE_CONFIG_DIR=/a", "TOKEN=x=y", "TERM=tmux-256color", "TMUX=/s,1,0"}
	if !slices.Equal(got, want) {
		t.Errorf("paneEnv = %q, want %q", got, want)
	}
}

func TestSafeModeKeepsPermissionPrompts(t *testing.T) {
	cfg := localConfig()
	for _, safe := range []bool{false, true} {
		p, err := cfg.Profile("local")
		must(t, err)
		args := []string{"hi"}
		if safe {
			args = []string{"--safe", "hi"}
		}
		o, rest := takeLaunchFlags(args)
		p, err = o.apply(p)
		must(t, err)
		pl, err := planLaunch(p, rest, testHost())
		must(t, err)
		if got := slices.Contains(pl.Args, "--dangerously-skip-permissions"); got == safe {
			t.Errorf("safe=%v: args %q", safe, pl.Args)
		}
		if slices.Contains(pl.Args, "--safe") {
			t.Errorf("--safe must not reach Claude: %q", pl.Args)
		}
	}
}

func TestModelFlagReachesTheProvider(t *testing.T) {
	cfg := localConfig()
	p, _ := cfg.Profile("tl")
	o, rest := takeLaunchFlags([]string{"--model", "gemma", "hi"})
	p, err := o.apply(p)
	must(t, err)
	pl, err := planLaunch(p, rest, testHost())
	must(t, err)
	if envMap(pl.Env)["ANTHROPIC_MODEL"] != "gemma" || slices.Contains(pl.Args, "gemma") {
		t.Errorf("a local provider takes the model in its env, not as a flag: %q", pl.Args)
	}
}
