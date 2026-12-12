package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

func typeKeys(p *picker, keys ...string) {
	for _, k := range keys {
		var msg tea.KeyMsg
		switch k {
		case "enter":
			msg = tea.KeyMsg{Type: tea.KeyEnter}
		case "tab":
			msg = tea.KeyMsg{Type: tea.KeyTab}
		case "down":
			msg = tea.KeyMsg{Type: tea.KeyDown}
		case "esc":
			msg = tea.KeyMsg{Type: tea.KeyEsc}
		case "ctrl+o":
			msg = tea.KeyMsg{Type: tea.KeyCtrlO}
		case "ctrl+l":
			msg = tea.KeyMsg{Type: tea.KeyCtrlL}
		default:
			for _, r := range k {
				p.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
			}
			continue
		}
		p.Update(msg)
	}
}

func testPicker() *picker {
	cfg := localConfig()
	exp := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	logins := map[string]Login{
		"work":     {LoggedIn: true, Email: "me@work.example", ExpiresAt: &exp},
		"personal": {},
	}
	p := newPicker(cfg, "/h", logins, nil)
	p.width = 160
	p.now = func() time.Time { return time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC) }
	return p
}

func TestPickerRowsAndLogins(t *testing.T) {
	p := testPicker()
	var names []string
	for _, r := range p.rows {
		names = append(names, r.name())
	}
	if strings.Join(names, " ") != "work personal local" {
		t.Errorf("rows should be profiles only: %v", names)
	}
	v := p.View()
	for _, want := range []string{"ALIASES", "me@work.example", "8d 0h left", "not logged in", "not needed", "omlx", "no prompts", "p, home", "tl, qw"} {
		if !strings.Contains(v, want) {
			t.Errorf("view missing %q:\n%s", want, v)
		}
	}
}

func TestPickerLaunchByTyping(t *testing.T) {
	for typed, want := range map[string]string{"home": "home", "2": "personal", "pers": "personal", "w": "w", "qw": "qw", "local": "local"} {
		p := testPicker()
		typeKeys(p, typed, "enter")
		if p.result.action != "launch" || p.result.name != want {
			t.Errorf("typing %q chose %+v, want %s", typed, p.result, want)
		}
	}
}

func TestPickerMuxOverrideAndAuth(t *testing.T) {
	p := testPicker()
	typeKeys(p, "tab", "tab", "enter")
	if p.result.name != "work" || p.result.mux != "screen" {
		t.Errorf("two tabs from tmux should pick screen for this launch: %+v", p.result)
	}

	p = testPicker()
	typeKeys(p, "ctrl+o", "n")
	if p.done {
		t.Error("declining logout should stay in the menu")
	}
	typeKeys(p, "ctrl+o", "y")
	if p.result.action != "logout" || p.result.name != "work" {
		t.Errorf("logout: %+v", p.result)
	}

	p = testPicker()
	typeKeys(p, "local", "ctrl+l")
	if p.done || !strings.Contains(p.status, "no Claude login") {
		t.Errorf("login on a local profile: done=%v status=%q", p.done, p.status)
	}
	typeKeys(p, "esc", "esc")
	if !p.done || p.result.action != "" {
		t.Errorf("esc clears the filter, then quits: %+v", p.result)
	}
}

func TestPickerSafeToggle(t *testing.T) {
	p := testPicker()
	typeKeys(p, "local")
	p.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if !strings.Contains(p.View(), "safe") {
		t.Errorf("ctrl+s should mark the launch safe:\n%s", p.View())
	}
	typeKeys(p, "enter")
	if !p.result.safe || p.result.name != "local" {
		t.Errorf("result = %+v", p.result)
	}
	p = testPicker()
	p.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
	if !strings.Contains(p.status, "already asks") {
		t.Errorf("ctrl+s on a Claude profile: %q", p.status)
	}
}

func TestAliasCommandRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "accounts.json")
	cfg := testConfig()
	cfg.ShimDir = filepath.Join(dir, "bin")
	must(t, os.MkdirAll(cfg.ShimDir, 0o755))
	var out, log bytes.Buffer

	must(t, aliasCmd(cfg, path, "/h", []string{"add", "job", "--profile", "w", "--model", "opus"}, &out, &log))
	if _, err := os.Stat(filepath.Join(cfg.ShimDir, shimFile("job"))); err != nil {
		t.Errorf("no command for the new alias: %v\n%s", err, log.String())
	}
	saved, err := LoadConfig(path)
	must(t, err)
	if a := saved.alias("job"); a == nil || a.Profile != "work" || a.Model != "opus" {
		t.Errorf("saved alias: %+v", a)
	}
	err = aliasCmd(cfg, path, "/h", []string{"add", "job", "--profile", "personal"}, &out, &log)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("duplicate add: %v", err)
	}
	err = aliasCmd(cfg, path, "/h", []string{"edit", "jbo", "--model", "x"}, &out, &log)
	if err == nil || !strings.Contains(err.Error(), `did you mean "job"`) {
		t.Errorf("edit of a missing alias: %v", err)
	}
	must(t, aliasCmd(cfg, path, "/h", []string{"edit", "job", "--model", ""}, &out, &log))
	if a := cfg.alias("job"); a.Model != "" || a.Profile != "work" {
		t.Errorf("edit should change only the given fields: %+v", a)
	}
	out.Reset()
	must(t, aliasCmd(cfg, path, "/h", nil, &out, &log))
	if !strings.Contains(out.String(), "job") || !strings.Contains(out.String(), "jobclaude") {
		t.Errorf("list:\n%s", out.String())
	}
	if err := aliasCmd(cfg, path, "/h", []string{"remove", "nope"}, &out, &log); err == nil {
		t.Error("removing a missing alias should fail")
	}
	must(t, aliasCmd(cfg, path, "/h", []string{"remove", "job"}, &out, &log))
	if _, err := os.Stat(filepath.Join(cfg.ShimDir, shimFile("job"))); !os.IsNotExist(err) {
		t.Error("removed alias kept its command")
	}
}

func TestEditProfile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "accounts.json")
	cfg := localConfig()
	cfg.ShimDir = dir
	var log bytes.Buffer
	must(t, editProfile(cfg, path, "/h", []string{"work", "--provider", "omlx", "--model", "qwen", "--mux", "screen"}, &log))
	if p, _ := cfg.Profile("w"); p.Provider.Name != "omlx" || p.Model != "qwen" || p.Mux != "screen" {
		t.Errorf("profile edit through its alias: %+v", p)
	}
	if err := editProfile(cfg, path, "/h", []string{"work", "--provider", "ghost"}, &log); err == nil {
		t.Error("unknown provider accepted")
	}
	if p, _ := cfg.Profile("work"); p.Provider.Name != "omlx" {
		t.Error("failed edit changed the profile")
	}
	if err := editProfile(cfg, path, "/h", []string{"wrok", "--mux", "none"}, &log); err == nil || !strings.Contains(err.Error(), `"work"`) {
		t.Errorf("missing profile: %v", err)
	}
}

func TestFormIgnoresLateModelLists(t *testing.T) {
	cfg := localConfig()
	m := newForm(cfg, draft{name: "local", kind: "profile", provider: "omlx"})
	m.enter(1)
	m.enter(0)
	m.Update(modelsMsg{provider: "omlx", models: []string{"m1"}})
	if m.step() != stepProvider || m.ch.opts[0].value != "claude" {
		t.Errorf("a model list arriving after going back replaced the provider list: step %d %+v", m.step(), m.ch.opts)
	}
	m.enter(1)
	m.Update(modelsMsg{provider: "other", models: []string{"m1"}})
	if m.loading == "" {
		t.Error("another provider's model list was applied")
	}
	m.Update(modelsMsg{provider: "omlx", models: []string{"m1"}})
	if m.loading != "" || m.ch.opts[1].value != "m1" {
		t.Errorf("the right model list was not applied: %+v", m.ch.opts)
	}
}

func TestAliasFormPicksModelFromTheProfilesProvider(t *testing.T) {
	cfg := localConfig()
	m := newForm(cfg, draft{name: "x", kind: "alias", isNew: true})
	typeForm(m, "local", "enter")
	if m.d.profile != "local" || m.step() != stepModel || m.loading == "" {
		t.Fatalf("after choosing the profile: %+v step %d", m.d, m.step())
	}
	m.Update(modelsMsg{provider: "omlx", models: []string{"owner--qwen"}})
	typeForm(m, "qwen", "enter")
	if m.d.model != "owner--qwen" || m.step() != stepConfirm {
		t.Errorf("model step: %+v step %d", m.d, m.step())
	}
}

func typeForm(m *formModel, keys ...string) {
	for _, k := range keys {
		if k == "enter" {
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			continue
		}
		for _, r := range k {
			m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
}

func TestAliasOptionsFromTheCommandLine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "accounts.json")
	cfg := localConfig()
	cfg.ShimDir = dir
	var out, log bytes.Buffer
	must(t, aliasCmd(cfg, path, "/h", []string{"add", "abl", "--profile", "local", "--", "--model", "huihui", "--safe"}, &out, &log))
	if a := cfg.alias("abl"); !slices.Equal(a.Args, []string{"--model", "huihui", "--safe"}) {
		t.Errorf("options = %q", a.Args)
	}
	out.Reset()
	must(t, printAliases(cfg, &out))
	if !strings.Contains(out.String(), "--model huihui --safe") {
		t.Errorf("list should show options:\n%s", out.String())
	}
	must(t, aliasCmd(cfg, path, "/h", []string{"edit", "abl", "--"}, &out, &log))
	if a := cfg.alias("abl"); len(a.Args) != 0 || a.Profile != "local" {
		t.Errorf("edit with a bare -- should clear options only: %+v", a)
	}
	must(t, modelCmd(cfg, path, "/h", []string{"add", "fable5", "claude-fable-5-2"}, &out, &log))
	if err := modelCmd(cfg, path, "/h", []string{"add", "fable5", "x"}, &out, &log); err == nil {
		t.Error("duplicate model name accepted")
	}
	saved, err := LoadConfig(path)
	must(t, err)
	if saved.Models["fable5"] != "claude-fable-5-2" {
		t.Errorf("model names not saved: %v", saved.Models)
	}
}
