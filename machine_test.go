package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/guffelman/claude-switcher/sessions"
)

func TestSplitTarget(t *testing.T) {
	for in, want := range map[string][2]string{
		"desk:~/src/a":     {"desk", "~/src/a"},
		"~/src/a":          {"", "~/src/a"},
		"/srv/a:b":         {"", "/srv/a:b"},
		`C:\Users\me\src`:  {"", `C:\Users\me\src`},
		"Desk:abcd1234":    {"Desk", "abcd1234"},
		"plain":            {"", "plain"},
		"d:/srv/x":         driveOrMachine(),
		`pc:C:\Users\me\x`: {"pc", `C:\Users\me\x`},
	} {
		if m, rest := splitTarget(in); m != want[0] || rest != want[1] {
			t.Errorf("splitTarget(%q) = %q, %q", in, m, rest)
		}
	}
}

func driveOrMachine() [2]string {
	if runtime.GOOS == "windows" {
		return [2]string{"", "d:/srv/x"}
	}
	return [2]string{"d", "/srv/x"}
}

func TestRemoteDirIsTakenFromTheHomeThere(t *testing.T) {
	for in, want := range map[string]string{"": "~", "src/a": "~/src/a", "~/a": "~/a", "/srv": "/srv", `D:\x`: `D:\x`} {
		if got := remoteDir(in); got != want {
			t.Errorf("remoteDir(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRunAsAnotherUserFindsTheUsualInstall(t *testing.T) {
	m := Machine{Name: "desk", SSH: "desk", RunAs: "agent"}
	batch, tty := m.shellCommand("PAYLOAD", false), m.shellCommand("PAYLOAD", true)
	want := `-u agent -H sh -c 'PATH="$PATH:$HOME/.local/bin"; exec claude-switcher rpc PAYLOAD'`
	if batch != "sudo -n "+want || tty != "sudo "+want {
		t.Errorf("batch %s\ntty   %s", batch, tty)
	}
	if got := (Machine{}).shellCommand("P", true); got != "claude-switcher rpc P" {
		t.Errorf("plain = %s", got)
	}
}

func TestPrepareDir(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git here")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := func(dir string) bool {
		_, err := os.Stat(filepath.Join(dir, ".git"))
		return err == nil
	}
	full := filepath.Join(home, "full")
	must(t, os.MkdirAll(full, 0o755))
	must(t, os.WriteFile(filepath.Join(full, "notes.txt"), nil, 0o644))

	steps := []struct {
		name, dir string
		mode      gitMode
		repo      bool
	}{
		{"new", filepath.Join(home, "a", "new"), gitAuto, true},
		{"new, skipped", filepath.Join(home, "skipped"), gitNever, false},
		{"empty now", filepath.Join(home, "skipped"), gitAuto, true},
		{"inside a repo", filepath.Join(home, "a", "new", "sub"), gitAlways, false},
		{"has files", full, gitAuto, false},
		{"has files, asked", full, gitAlways, true},
	}
	for _, s := range steps {
		must(t, prepareDir(s.dir, home, s.mode, &bytes.Buffer{}))
		if repo(s.dir) != s.repo {
			t.Errorf("%s: repo = %v, want %v", s.name, !s.repo, s.repo)
		}
	}
	if err := prepareDir(home, home, gitAlways, &bytes.Buffer{}); err == nil || repo(home) {
		t.Error("the home directory must never become a repo")
	}
	if err := prepareDir(filepath.Join(full, "notes.txt"), home, gitAuto, &bytes.Buffer{}); err == nil {
		t.Error("a file is not a place to start a session")
	}
}

func TestParseNew(t *testing.T) {
	e := &engine{host: "mac", cfg: &Config{Sessions: SessionConfig{Machines: []Machine{{Name: "desk", SSH: "desk"}}}}}
	n, err := e.parseNew([]string{"desk:src/a", "--no-git", "--account", "work", "--", "--model", "opus"})
	must(t, err)
	want := []string{"sessions", "new", "~/src/a", "--account", "work", "--no-git", "--", "--model", "opus"}
	if n.machine != "desk" || !slices.Equal(n.remoteArgs(), want) {
		t.Errorf("machine %s, args %v", n.machine, n.remoteArgs())
	}
	for _, bad := range [][]string{{}, {"nowhere:src"}, {"a", "--git", "--no-git"}} {
		if _, err := e.parseNew(bad); err == nil {
			t.Errorf("%v should be refused", bad)
		}
	}
}

func fakeSSH(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a shell script")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	must(t, os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nfor last; do :; done\nprintf '%s\\n' \"$last\" >> "+log+"\n"+body+"\n"), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestAddMachineFindsTheCommandAndSavesIt(t *testing.T) {
	log := fakeSSH(t, `case "$last" in "~/.local/bin/"*) echo "  new [machine:]<dir>";; *) echo not found >&2; exit 127;; esac`)
	path := filepath.Join(t.TempDir(), "accounts.json")
	cfg := &Config{}
	must(t, addMachine(cfg, path, "/h", []string{"box", "me@box"}, &bytes.Buffer{}))
	saved, err := LoadConfig(path)
	must(t, err)
	if m := saved.Sessions.Machines; len(m) != 1 || m[0].Command != "~/.local/bin/claude-switcher" {
		t.Errorf("machines = %+v", m)
	}
	b, _ := os.ReadFile(log)
	if n := strings.Count(string(b), "\n"); n != 2 {
		t.Errorf("%d tries, want 2:\n%s", n, b)
	}
}

func TestAddMachineRefusesOneItCannotUse(t *testing.T) {
	log := fakeSSH(t, "echo no route >&2; exit 255")
	cfg := &Config{}
	err := addMachine(cfg, filepath.Join(t.TempDir(), "accounts.json"), "/h", []string{"box", "me@box"}, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "no route") || len(cfg.Sessions.Machines) != 0 {
		t.Errorf("err = %v, machines = %v", err, cfg.Sessions.Machines)
	}
	if b, _ := os.ReadFile(log); strings.Count(string(b), "\n") != 1 {
		t.Errorf("an unreachable machine should be tried once:\n%s", b)
	}
}

func TestOpeningARemoteSessionLeavesTheChoiceToThatMachine(t *testing.T) {
	log := fakeSSH(t, "")
	e := &engine{host: "mac", cfg: &Config{Sessions: SessionConfig{Machines: []Machine{{Name: "desk", SSH: "desk"}}}}}
	s := sessions.Session{ID: "aaaaaaaa", Path: "/p/a.jsonl", Machine: "desk", Live: &sessions.Live{PID: 4, Tmux: "claude-a-1"}}
	must(t, e.open(t.Context(), s, "", false))
	must(t, e.open(t.Context(), s, "", true))
	b, _ := os.ReadFile(log)
	lines := strings.Fields(strings.ReplaceAll(string(b), "claude-switcher rpc ", ""))
	for i, forced := range []bool{false, true} {
		raw, err := base64.RawURLEncoding.DecodeString(lines[i])
		must(t, err)
		if strings.Contains(string(raw), "--force") != forced {
			t.Errorf("call %d = %s", i, raw)
		}
	}
}

func typeInto(b *browser, s string) {
	for _, r := range s {
		b.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func TestNewSessionFormTakesAFolderThatLooksLikeAnother(t *testing.T) {
	b := testBrowser(&item{s: sessions.Session{ID: "aaaaaaaa", Path: "/a.jsonl", Machine: "desk", Cwd: "/home/me/src/shop-web"}})
	b.account = -1
	b.e = &engine{host: "mac", cfg: &Config{Sessions: SessionConfig{Machines: []Machine{{Name: "desk", SSH: "desk"}}}}}
	enter := tea.KeyMsg{Type: tea.KeyEnter}
	typeInto(b, "n")
	if b.form == nil || b.form.n.machine != "desk" {
		t.Fatal("n should start on the selected session's machine")
	}
	b.key(enter)
	typeInto(b, "/home/me/src/shop")
	b.key(enter)
	if b.form.n.dir != "/home/me/src/shop" {
		t.Errorf("dir = %q", b.form.n.dir)
	}
	b.key(tea.KeyMsg{Type: tea.KeyEsc})
	typeInto(b, "web")
	b.key(enter)
	if b.form.n.dir != "/home/me/src/shop-web" {
		t.Errorf("a known folder should be picked by part of its name, got %q", b.form.n.dir)
	}
	typeInto(b, "no")
	if _, cmd := b.key(enter); cmd == nil || b.after == nil || b.form.n.git != gitNever {
		t.Errorf("the last step should start the session: %+v", b.form.n)
	}
}

func TestEnterAttachesARemoteSessionRunningInTmux(t *testing.T) {
	log := fakeSSH(t, "")
	b := testBrowser(&item{s: sessions.Session{ID: "cccccccc", Path: "/c.jsonl", Machine: "desk", Live: &sessions.Live{PID: 42, Tmux: "claude-a-1"}}})
	b.account = -1
	b.e = &engine{host: "mac", cfg: &Config{Sessions: SessionConfig{Machines: []Machine{{Name: "desk", SSH: "desk"}}}}}
	b.key(tea.KeyMsg{Type: tea.KeyEnter})
	if b.mode != normal || b.after == nil {
		t.Fatal("a remote tmux session should open without asking about a second copy")
	}
	must(t, b.after())
	raw, _ := os.ReadFile(log)
	args, err := decodeRPC(strings.TrimSpace(strings.TrimPrefix(string(raw), "claude-switcher rpc ")))
	must(t, err)
	if !slices.Equal(args, []string{"sessions", "open", "/c.jsonl"}) {
		t.Errorf("args = %v; --force would start a second copy", args)
	}
}

func TestListShowsAnOpenSessionBeforeItsFirstPrompt(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".claude-work")
	must(t, os.MkdirAll(filepath.Join(dir, "projects"), 0o755))
	must(t, os.MkdirAll(filepath.Join(dir, "sessions"), 0o755))
	record := func(name, id, kind string) {
		must(t, os.WriteFile(filepath.Join(dir, "sessions", name), fmt.Appendf(nil, `{"pid":%d,"sessionId":%q,"cwd":"/src/a","kind":%q,"status":"idle","startedAt":1790000000000}`, os.Getpid(), id, kind), 0o644))
	}
	record("1.json", "11111111-1111-4111-8111-111111111111", "interactive")
	record("2.json", "22222222-2222-4222-8222-222222222222", "bg")
	e := &engine{cfg: &Config{Accounts: []Account{{Name: "work"}}}, home: home, host: "desk", cacheDir: t.TempDir(),
		tmuxOf: func(int) (string, bool) { return "claude-a-1", true }}
	list, err := e.listLocal()
	must(t, err)
	if len(list) != 1 || list[0].Cwd != "/src/a" || list[0].Machine != "desk" || list[0].Live == nil || list[0].Live.Tmux != "claude-a-1" || !list[0].Plausible() {
		t.Fatalf("list = %+v", list)
	}
}

func TestPathChooserTakesExactlyWhatWasTyped(t *testing.T) {
	for typed, known := range map[string][]string{
		"/s/shop":     {"/s/shop-web", "/s/shop"},
		"/s/sho":      {"/s/shop-web"},
		`C:\src\shop`: {`C:\src\shop-web`},
		"src/shop":    {"/home/me/src/shop-web"},
		"~/src/shop":  {"~/src/shop-web"},
		"/s/Shop":     {"/s/shop"},
	} {
		var opts []option
		for _, k := range known {
			opts = append(opts, option{value: k, label: k})
		}
		c := newChooser("", opts, "", true)
		c.paths = true
		for _, r := range typed {
			c.update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
		if v, _ := c.update(tea.KeyMsg{Type: tea.KeyEnter}); v != typed {
			t.Errorf("typed %s, got %s", typed, v)
		}
	}
	c := newChooser("", []option{{value: "/s/shop-web", label: "/s/shop-web"}, {value: "/s/shop", label: "/s/shop"}}, "", true)
	c.paths = true
	for _, k := range []tea.KeyType{tea.KeyDown, tea.KeyTab} {
		c.update(tea.KeyMsg{Type: k})
	}
	if v, _ := c.update(tea.KeyMsg{Type: tea.KeyEnter}); v != "/s/shop" {
		t.Errorf("tab then enter = %s", v)
	}
}

func TestAddMachineSaysWhenTheInstallIsOld(t *testing.T) {
	fakeSSH(t, `case "$last" in "~"*) echo not found >&2; exit 127;; *) echo "  list";; esac`)
	err := addMachine(&Config{}, filepath.Join(t.TempDir(), "a.json"), "/h", []string{"box", "me@box"}, &bytes.Buffer{})
	if !errors.Is(err, errTooOld) {
		t.Errorf("err = %v", err)
	}
}

func TestRemoteOutputDoesNotWaitForAConnectionLeftOpen(t *testing.T) {
	fakeSSH(t, "sleep 8 >/dev/null & echo hi")
	began := time.Now()
	out, err := remoteOutput(t.Context(), Machine{Name: "box", SSH: "box"}, "version")
	if err != nil || string(out) != "hi\n" || time.Since(began) > 6*time.Second {
		t.Errorf("out %q, err %v after %s", out, err, time.Since(began))
	}
}

func TestPrepareRemoteFindsToolsALoginShellWould(t *testing.T) {
	home := t.TempDir()
	shims := filepath.Join(home, ".local", "share", "mise", "shims")
	must(t, os.MkdirAll(shims, 0o755))
	t.Setenv("PATH", "/usr/bin")
	t.Setenv("LC_ALL", "")
	t.Setenv("LC_CTYPE", "")
	t.Setenv("LANG", "C")
	t.Setenv("TERM", os.Getenv("TERM"))
	prepareRemote(home)
	path := filepath.SplitList(os.Getenv("PATH"))
	if path[0] != "/usr/bin" || !slices.Contains(path, shims) || slices.Contains(path, filepath.Join(home, ".local", "bin")) {
		t.Errorf("PATH = %v", path)
	}
	if runtime.GOOS != "windows" && !strings.Contains(os.Getenv("LC_CTYPE"), "UTF-8") {
		t.Errorf("LC_CTYPE = %q", os.Getenv("LC_CTYPE"))
	}
}
