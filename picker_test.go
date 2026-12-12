package main

import (
	"bytes"
	"os"
	"path/filepath"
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
	cfg := testConfig()
	cfg.Mux = "tmux"
	cfg.Aliases = append(cfg.Aliases, Alias{Name: "oc", Backend: "openclaude"})
	exp := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	logins := map[string]Login{
		"work":     {LoggedIn: true, Email: "me@work.example", ExpiresAt: &exp},
		"personal": {},
	}
	p := newPicker(cfg, "/h", logins, nil)
	p.now = func() time.Time { return time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC) }
	return p
}

func TestPickerRowsAndLogins(t *testing.T) {
	p := testPicker()
	var names []string
	for _, r := range p.rows {
		names = append(names, r.name)
	}
	if strings.Join(names, " ") != "work w personal p home oc" {
		t.Errorf("rows = %v", names)
	}
	v := p.View()
	for _, want := range []string{"me@work.example", "expires in 8d 0h", "not logged in", "→ personal", "openclaude", "tmux"} {
		if !strings.Contains(v, want) {
			t.Errorf("view missing %q:\n%s", want, v)
		}
	}
}

func TestPickerLaunchByTyping(t *testing.T) {
	for typed, want := range map[string]string{"home": "home", "2": "personal", "pers": "personal", "w": "w"} {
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
	typeKeys(p, "oc", "ctrl+l")
	if p.done || !strings.Contains(p.status, "no Claude account") {
		t.Errorf("login on an account-less alias: done=%v status=%q", p.done, p.status)
	}
	typeKeys(p, "esc", "esc")
	if !p.done || p.result.action != "" {
		t.Errorf("esc clears the filter, then quits: %+v", p.result)
	}
}

func TestAliasCommandRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "accounts.json")
	cfg := testConfig()
	cfg.ShimDir = filepath.Join(dir, "bin")
	must(t, os.MkdirAll(cfg.ShimDir, 0o755))
	var out, log bytes.Buffer

	must(t, aliasCmd(cfg, path, "/h", []string{"add", "job", "--account", "w", "--mux", "none"}, &out, &log))
	if _, err := os.Stat(filepath.Join(cfg.ShimDir, shimFile("job"))); err != nil {
		t.Errorf("no command for the new alias: %v\n%s", err, log.String())
	}
	saved, err := LoadConfig(path)
	must(t, err)
	if a := saved.alias("job"); a == nil || a.Account != "work" || a.Mux != "none" {
		t.Errorf("saved alias: %+v", a)
	}

	err = aliasCmd(cfg, path, "/h", []string{"add", "job", "--account", "personal"}, &out, &log)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Errorf("duplicate add: %v", err)
	}
	err = aliasCmd(cfg, path, "/h", []string{"edit", "jbo", "--mux", "tmux"}, &out, &log)
	if err == nil || !strings.Contains(err.Error(), `did you mean "job"`) {
		t.Errorf("edit of a missing alias: %v", err)
	}
	must(t, aliasCmd(cfg, path, "/h", []string{"edit", "job", "--model", "opus", "--mux", ""}, &out, &log))
	if a := cfg.alias("job"); a.Model != "opus" || a.Mux != "" || a.Account != "work" {
		t.Errorf("edit should change only the given fields: %+v", a)
	}

	out.Reset()
	must(t, aliasCmd(cfg, path, "/h", nil, &out, &log))
	if !strings.Contains(out.String(), "job") || !strings.Contains(out.String(), "jobclaude") || !strings.Contains(out.String(), "opus") {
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

func TestFormIgnoresLateModelLists(t *testing.T) {
	cfg := testConfig()
	m := &aliasModel{cfg: cfg, alias: Alias{Name: "x", Account: "work", Backend: "omlx"}, isNew: true}
	m.enter(stepModel)
	m.enter(stepBackend)
	m.Update(modelsMsg{backend: "omlx", models: []string{"m1"}})
	if m.step != stepBackend || len(m.ch.opts) == 0 || m.ch.opts[0].value != "claude" {
		t.Errorf("a model list arriving after going back replaced the backend list: step %d %+v", m.step, m.ch.opts)
	}
	m.alias.Backend = "omlx"
	m.enter(stepModel)
	m.Update(modelsMsg{backend: "other", models: []string{"m1"}})
	if m.loading == "" {
		t.Error("another backend's model list was applied")
	}
	m.Update(modelsMsg{backend: "omlx", models: []string{"m1"}})
	if m.loading != "" || m.ch.opts[0].value != "m1" {
		t.Errorf("the right model list was not applied: %+v", m.ch.opts)
	}
}

func TestPickerSafeToggle(t *testing.T) {
	cfg := testConfig()
	cfg.Backends = []Backend{{Name: "omlx", Command: "claude", API: "anthropic", BaseURL: "http://x", Model: "m", SkipPermissions: true}}
	cfg.Aliases = append(cfg.Aliases, Alias{Name: "local", Account: "work", Backend: "omlx"})
	p := newPicker(cfg, "/h", nil, nil)
	typeKeys(p, "local")
	if !strings.Contains(p.View(), "no prompts") {
		t.Errorf("a profile that skips prompts should say so:\n%s", p.View())
	}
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
		t.Errorf("ctrl+s on a normal account: %q", p.status)
	}
}

func TestFormAsksAboutPromptsOnlyWhenTheyAreSkipped(t *testing.T) {
	cfg := testConfig()
	cfg.Backends = []Backend{{Name: "omlx", Command: "claude", API: "anthropic", SkipPermissions: true}}
	enter := tea.KeyMsg{Type: tea.KeyEnter}

	m := &aliasModel{cfg: cfg, alias: Alias{Name: "x", Account: "work"}, isNew: true}
	m.enter(stepMux)
	m.Update(enter)
	if m.step != stepConfirm {
		t.Errorf("claude backend should skip the prompts step, at %d", m.step)
	}

	m = &aliasModel{cfg: cfg, alias: Alias{Name: "x", Account: "work", Backend: "omlx"}, isNew: true}
	m.enter(stepMux)
	m.Update(enter)
	if m.step != stepSafe {
		t.Fatalf("omlx should ask about prompts, at %d", m.step)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(enter)
	if m.step != stepConfirm || !m.alias.Safe {
		t.Errorf("choosing safe: step %d alias %+v", m.step, m.alias)
	}
}
