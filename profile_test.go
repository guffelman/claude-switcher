package main

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestLegacyAccountAliasesMigrate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.json")
	must(t, os.WriteFile(path, []byte(`{"accounts":[{"name":"work","aliases":["w","job"]},{"name":"home"}]}`), 0o600))
	cfg, err := LoadConfig(path)
	must(t, err)
	if len(cfg.Accounts[0].Aliases) != 0 {
		t.Errorf("legacy aliases left on the account: %v", cfg.Accounts[0].Aliases)
	}
	want := []Alias{{Name: "w", Profile: "work"}, {Name: "job", Profile: "work"}}
	if !reflect.DeepEqual(cfg.Aliases, want) {
		t.Errorf("aliases = %+v, want %+v", cfg.Aliases, want)
	}
	must(t, cfg.Save(path))
	b, _ := os.ReadFile(path)
	if strings.Count(string(b), `"aliases"`) != 1 {
		t.Errorf("saved file should keep aliases only at top level:\n%s", b)
	}
}

// localConfig adds a profile on a local provider that shares the standard dir, with two model aliases.
func localConfig() *Config {
	cfg := testConfig()
	cfg.Mux = "tmux"
	cfg.Providers = []Provider{{Name: "omlx", Command: "claude", API: "anthropic", BaseURL: "http://127.0.0.1:8000", Model: "tiel", SkipPermissions: true}}
	cfg.Accounts = append(cfg.Accounts, Account{Name: "local", Dir: "~/.claude", Provider: "omlx", Mux: "none"})
	cfg.Aliases = append(cfg.Aliases, Alias{Name: "tl", Profile: "local"}, Alias{Name: "qw", Profile: "local", Model: "qwen"})
	return cfg
}

func TestProfileResolution(t *testing.T) {
	cfg := localConfig()
	must(t, cfg.check())
	cases := []struct{ choice, name, account, provider, model, mux string }{
		{"work", "work", "work", "claude", "", "tmux"},
		{"w", "w", "work", "claude", "", "tmux"},
		{"local", "local", "local", "omlx", "tiel", "none"},
		{"tl", "tl", "local", "omlx", "tiel", "none"},
		{"qw", "qw", "local", "omlx", "qwen", "none"},
		{"3", "local", "local", "omlx", "tiel", "none"},
	}
	for _, c := range cases {
		p, err := cfg.Profile(c.choice)
		must(t, err)
		if p.Name != c.name || p.Account.Name != c.account || p.Provider.Name != c.provider || p.Model != c.model || p.Mux != c.mux {
			t.Errorf("%s: got %s/%s/%s/%s/%s", c.choice, p.Name, p.Account.Name, p.Provider.Name, p.Model, p.Mux)
		}
	}
	cfg.Accounts[2].Model = "gemma"
	if p, _ := cfg.Profile("tl"); p.Model != "gemma" {
		t.Errorf("a profile's model should replace the provider's, got %s", p.Model)
	}
	if p, _ := cfg.Profile("qw"); p.Model != "qwen" {
		t.Errorf("an alias's model should replace the profile's, got %s", p.Model)
	}
	if _, err := cfg.Profile("nope"); err == nil {
		t.Error("unknown profile should fail")
	}
}

func TestConfigProvidersOverrideBuiltins(t *testing.T) {
	cfg := testConfig()
	cfg.Providers = []Provider{{Name: "omlx", Command: "claude", API: "anthropic", BaseURL: "http://127.0.0.1:9999", Model: "m"}}
	b, ok := cfg.Provider("omlx")
	if !ok || b.BaseURL != "http://127.0.0.1:9999" {
		t.Errorf("config provider should replace the built-in: %+v", b)
	}
	if _, ok := cfg.Provider("openclaude"); !ok {
		t.Error("built-in openclaude missing")
	}
	names := []string{}
	for _, b := range cfg.AllProviders() {
		names = append(names, b.Name)
	}
	if !slices.Equal(names, []string{"claude", "omlx", "mlxvlm", "openclaude"}) {
		t.Errorf("AllProviders = %v", names)
	}
}

func TestCheckRejectsBadProfiles(t *testing.T) {
	aliases := map[string]Alias{
		"dup of profile":  {Name: "work", Profile: "work"},
		"dup of alias":    {Name: "w", Profile: "personal"},
		"missing profile": {Name: "x", Profile: "ghost"},
		"no profile":      {Name: "x"},
		"bad name":        {Name: "X-1", Profile: "work"},
	}
	for name, a := range aliases {
		cfg := testConfig()
		cfg.Aliases = append(cfg.Aliases, a)
		if err := cfg.check(); err == nil {
			t.Errorf("%s: check accepted %+v", name, a)
		}
	}
	profiles := map[string]Account{
		"missing provider": {Name: "x", Provider: "ghost"},
		"bad mux":          {Name: "x", Mux: "byobu"},
	}
	for name, a := range profiles {
		cfg := testConfig()
		cfg.Accounts = append(cfg.Accounts, a)
		if err := cfg.check(); err == nil {
			t.Errorf("%s: check accepted %+v", name, a)
		}
	}
	cfg := testConfig()
	cfg.Mux = "zellij2"
	if cfg.check() == nil {
		t.Error("bad default mux accepted")
	}
}

func TestAliasAddEditRemove(t *testing.T) {
	cfg := testConfig()
	must(t, cfg.AddAlias(Alias{Name: "job", Profile: "work"}))
	if err := cfg.AddAlias(Alias{Name: "job", Profile: "personal"}); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("duplicate add: %v", err)
	}
	if err := cfg.AddAlias(Alias{Name: "work", Profile: "personal"}); err == nil || !strings.Contains(err.Error(), "profile") {
		t.Errorf("alias named like a profile: %v", err)
	}
	must(t, cfg.EditAlias("job", func(a *Alias) { a.Profile = "personal"; a.Model = "opus" }))
	if p, _ := cfg.Profile("job"); p.Account.Name != "personal" || p.Model != "opus" {
		t.Errorf("edit not applied: %+v", p)
	}
	if err := cfg.EditAlias("job", func(a *Alias) { a.Profile = "ghost" }); err == nil {
		t.Error("edit to an invalid alias should fail")
	}
	if p, _ := cfg.Profile("job"); p.Account.Name != "personal" {
		t.Error("failed edit changed the alias")
	}
	if err := cfg.EditAlias("jbo", func(*Alias) {}); err == nil || !strings.Contains(err.Error(), `"job"`) {
		t.Errorf("missing alias edit should suggest the near name: %v", err)
	}
	if err := cfg.RemoveAlias("ghost"); err == nil || !strings.Contains(err.Error(), "no alias") {
		t.Errorf("missing alias remove: %v", err)
	}
	if err := cfg.RemoveAlias("work"); err == nil || !strings.Contains(err.Error(), "profile") {
		t.Errorf("removing a profile through alias remove: %v", err)
	}
	must(t, cfg.RemoveAlias("job"))
	if _, err := cfg.Profile("job"); err == nil {
		t.Error("removed alias still resolves")
	}
}

func TestRemoveProfileDropsItsAliases(t *testing.T) {
	cfg := testConfig()
	must(t, cfg.Remove("work"))
	if slices.ContainsFunc(cfg.Aliases, func(a Alias) bool { return a.Profile == "work" }) {
		t.Errorf("aliases of a removed profile remain: %+v", cfg.Aliases)
	}
	must(t, cfg.check())
}

func TestTakeLaunchFlags(t *testing.T) {
	o, rest := takeLaunchFlags([]string{"--resume", "x", "--model", "qwen", "--safe", "hi", "--", "--model", "kept"})
	if o.model == nil || *o.model != "qwen" || !o.safe {
		t.Errorf("flags = %+v", o)
	}
	if !slices.Equal(rest, []string{"--resume", "x", "hi", "--", "--model", "kept"}) {
		t.Errorf("rest = %q", rest)
	}
	o, _ = takeLaunchFlags([]string{"--model=opus"})
	if o.model == nil || *o.model != "opus" {
		t.Errorf("--model= form: %+v", o)
	}
}

func TestAliasOptionsAndModelNames(t *testing.T) {
	cfg := localConfig()
	cfg.Models = map[string]string{"huihui": "vanch007--Huihui-abliterated", "fable5": "claude-fable-5-2"}
	cfg.Aliases = append(cfg.Aliases, Alias{Name: "abl", Profile: "local", Args: []string{"--model", "huihui", "--verbose"}})
	must(t, cfg.check())

	p, err := cfg.Profile("abl")
	must(t, err)
	p, args, err := p.withLaunchArgs([]string{"hi"})
	must(t, err)
	if p.Model != "vanch007--Huihui-abliterated" || !slices.Equal(args, []string{"--verbose", "hi"}) {
		t.Errorf("alias options: model %q args %q", p.Model, args)
	}
	p, _ = cfg.Profile("abl")
	p, _, err = p.withLaunchArgs([]string{"--model", "fable5"})
	must(t, err)
	if p.Model != "claude-fable-5-2" {
		t.Errorf("a model given at launch should win over the alias's and expand: %q", p.Model)
	}
	p, _ = cfg.Profile("qw")
	if p, _, _ = p.withLaunchArgs(nil); p.Model != "qwen" {
		t.Errorf("unknown names pass through unchanged: %q", p.Model)
	}
}

func TestModelNameCommands(t *testing.T) {
	cfg := testConfig()
	must(t, cfg.AddModelName("fable5", "claude-fable-5-2"))
	if err := cfg.AddModelName("fable5", "x"); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("duplicate model name: %v", err)
	}
	if err := cfg.AddModelName("Bad Name", "x"); err == nil {
		t.Error("bad model name accepted")
	}
	if err := cfg.RemoveModelName("fabel5"); err == nil || !strings.Contains(err.Error(), `"fable5"`) {
		t.Errorf("missing model name should suggest the near one: %v", err)
	}
	must(t, cfg.RemoveModelName("fable5"))
	if len(cfg.Models) != 0 {
		t.Errorf("not removed: %v", cfg.Models)
	}
}

func TestMLXVLMProvider(t *testing.T) {
	b, ok := (&Config{}).Provider("mlxvlm")
	if !ok || b.Command != "claude" || b.API != "anthropic" || b.BaseURL != "http://127.0.0.1:8012" || b.Model != "" || b.Context != 131072 {
		t.Fatalf("mlxvlm = %+v", b)
	}
	start := strings.Join(b.Start, " ")
	for _, want := range []string{"mlx-vlm==0.8.4", "mlx_vlm.server", "--port 8012", "--host 127.0.0.1", "--model-dir ~/.omlx/models"} {
		if !strings.Contains(start, want) {
			t.Errorf("start %q lacks %q", start, want)
		}
	}
	if slices.Contains(b.Start, "--model") {
		t.Errorf("the model comes from the launch, not the start command: %q", start)
	}
}
