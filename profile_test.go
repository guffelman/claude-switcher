package main

import (
	"os"
	"path/filepath"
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
	want := []Alias{{Name: "w", Account: "work"}, {Name: "job", Account: "work"}}
	if !slices.Equal(cfg.Aliases, want) {
		t.Errorf("aliases = %+v, want %+v", cfg.Aliases, want)
	}
	must(t, cfg.Save(path))
	b, _ := os.ReadFile(path)
	if strings.Count(string(b), `"aliases"`) != 1 {
		t.Errorf("saved file should keep aliases only at top level:\n%s", b)
	}
}

func TestProfileResolution(t *testing.T) {
	cfg := testConfig()
	cfg.Aliases = append(cfg.Aliases,
		Alias{Name: "tiel", Account: "personal", Backend: "omlx", Model: "tiel-coder", Mux: "screen"},
		Alias{Name: "oc", Backend: "openclaude"},
	)
	cfg.Mux = "tmux"
	must(t, cfg.check())

	p, err := cfg.Profile("tiel")
	must(t, err)
	if p.Account == nil || p.Account.Name != "personal" || p.Backend.Name != "omlx" || p.Model != "tiel-coder" || p.Mux != "screen" {
		t.Errorf("tiel profile wrong: %+v", p)
	}
	p, err = cfg.Profile("work")
	must(t, err)
	if p.Account.Name != "work" || p.Backend.Name != "claude" || p.Mux != "tmux" {
		t.Errorf("account profile should use defaults: %+v", p)
	}
	p, err = cfg.Profile("oc")
	must(t, err)
	if p.Account != nil || p.Backend.Command != "openclaude" {
		t.Errorf("openclaude profile wrong: %+v", p)
	}
	if _, err := cfg.Profile("nope"); err == nil {
		t.Error("unknown profile should fail")
	}
	if a, err := cfg.Resolve("oc"); err == nil {
		t.Errorf("an alias without an account is not an account, got %v", a)
	}
}

func TestConfigBackendsOverrideBuiltins(t *testing.T) {
	cfg := testConfig()
	cfg.Backends = []Backend{{Name: "omlx", Command: "claude", API: "anthropic", BaseURL: "http://127.0.0.1:9999", Model: "m"}}
	b, ok := cfg.Backend("omlx")
	if !ok || b.BaseURL != "http://127.0.0.1:9999" {
		t.Errorf("config backend should replace the built-in: %+v", b)
	}
	if _, ok := cfg.Backend("openclaude"); !ok {
		t.Error("built-in openclaude missing")
	}
	names := []string{}
	for _, b := range cfg.AllBackends() {
		names = append(names, b.Name)
	}
	if !slices.Equal(names, []string{"claude", "omlx", "openclaude"}) {
		t.Errorf("AllBackends = %v", names)
	}
}

func TestCheckRejectsBadProfiles(t *testing.T) {
	cases := map[string]Alias{
		"dup of account":  {Name: "work", Account: "work"},
		"dup of alias":    {Name: "w", Account: "personal"},
		"missing account": {Name: "x", Account: "ghost"},
		"missing backend": {Name: "x", Account: "work", Backend: "ghost"},
		"bad mux":         {Name: "x", Account: "work", Mux: "byobu"},
		"bad name":        {Name: "X-1", Account: "work"},
		"empty":           {Name: "x"},
	}
	for name, a := range cases {
		cfg := testConfig()
		cfg.Aliases = append(cfg.Aliases, a)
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
	must(t, cfg.AddAlias(Alias{Name: "job", Account: "work"}))
	if err := cfg.AddAlias(Alias{Name: "job", Account: "personal"}); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("duplicate add: %v", err)
	}
	if err := cfg.AddAlias(Alias{Name: "work", Account: "personal"}); err == nil || !strings.Contains(err.Error(), "account") {
		t.Errorf("alias named like an account: %v", err)
	}
	must(t, cfg.EditAlias("job", func(a *Alias) { a.Account = "personal"; a.Mux = "none" }))
	if p, _ := cfg.Profile("job"); p.Account.Name != "personal" || p.Mux != "none" {
		t.Errorf("edit not applied: %+v", p)
	}
	if err := cfg.EditAlias("job", func(a *Alias) { a.Account = "ghost" }); err == nil {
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
	if err := cfg.RemoveAlias("work"); err == nil || !strings.Contains(err.Error(), "account") {
		t.Errorf("removing an account through alias remove: %v", err)
	}
	must(t, cfg.RemoveAlias("job"))
	if _, err := cfg.Profile("job"); err == nil {
		t.Error("removed alias still resolves")
	}
}

func TestRemoveAccountDropsItsAliases(t *testing.T) {
	cfg := testConfig()
	must(t, cfg.Remove("work"))
	if slices.ContainsFunc(cfg.Aliases, func(a Alias) bool { return a.Account == "work" }) {
		t.Errorf("aliases of a removed account remain: %+v", cfg.Aliases)
	}
	must(t, cfg.check())
}
