package main

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/guffelman/claude-switcher/sessions"
)

func testConfig() *Config {
	return &Config{
		Accounts: []Account{
			{Name: "work", Label: "me@work.example"},
			{Name: "personal", Dir: "~/.claude"},
		},
		Aliases: []Alias{{Name: "w", Profile: "work"}, {Name: "p", Profile: "personal"}, {Name: "home", Profile: "personal"}},
	}
}

func TestResolve(t *testing.T) {
	cfg := testConfig()
	cases := map[string]string{"1": "work", "2": "personal", "work": "work", "W": "work", "home": "personal", " p ": "personal"}
	for in, want := range cases {
		a, err := cfg.Resolve(in)
		if err != nil || a.Name != want {
			t.Errorf("Resolve(%q) = %v, %v; want %s", in, a, err, want)
		}
	}
	for _, in := range []string{"", "0", "3", "nope"} {
		if _, err := cfg.Resolve(in); err == nil {
			t.Errorf("Resolve(%q) should fail", in)
		}
	}
}

func TestAddValidates(t *testing.T) {
	cfg := testConfig()
	bad := []Account{
		{Name: "Work2"},
		{Name: "w"},
		{Name: "home"},
		{Name: "-x"},
		{Name: "2"},
		{Name: "9lives"},
		{Name: "my-work"},
		{Name: "rel", Dir: "rel-dir"},
	}
	for _, a := range bad {
		if err := cfg.Add(a); err == nil {
			t.Errorf("Add(%+v) should fail", a)
		}
	}
	if err := cfg.Add(Account{Name: "side"}); err != nil {
		t.Fatal(err)
	}
	must(t, cfg.AddAlias(Alias{Name: "s", Profile: "side"}))
	if a, _ := cfg.Resolve("s"); a == nil || a.Name != "side" {
		t.Fatal("added account not resolvable")
	}
}

func TestConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "accounts.json")
	cfg, err := LoadConfig(path)
	if err != nil || len(cfg.Accounts) != 0 {
		t.Fatalf("missing file should give empty config, got %v %v", cfg, err)
	}
	if err := testConfig().Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(path)
	if err != nil || len(got.Accounts) != 2 || len(got.Aliases) != 3 || !reflect.DeepEqual(got.Aliases[2], Alias{Name: "home", Profile: "personal"}) {
		t.Fatalf("round trip lost data: %+v %v", got, err)
	}
}

func TestLoadRejectsBadFile(t *testing.T) {
	cases := map[string]string{
		"upper":     `{"accounts":[{"name":"Work"}]}`,
		"injection": `{"accounts":[{"name":"x;echo PWNED;y"}]}`,
		"duplicate": `{"accounts":[{"name":"a"},{"name":"b","aliases":["a"]}]}`,
		"relative":  `{"accounts":[{"name":"a","dir":"rel"}]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "accounts.json")
			must(t, os.WriteFile(path, []byte(body), 0o600))
			if _, err := LoadConfig(path); err == nil {
				t.Errorf("LoadConfig accepted %s", body)
			}
		})
	}
}

func TestEnvFor(t *testing.T) {
	home := filepath.FromSlash("/h")
	base := []string{"PATH=/bin", "CLAUDE_CONFIG_DIR=/old", "X=1"}

	env := envFor(Account{Name: "work"}, base, home)
	if !slices.Contains(env, "CLAUDE_CONFIG_DIR="+filepath.Join(home, ".claude-work")) || slices.Contains(env, "CLAUDE_CONFIG_DIR=/old") {
		t.Errorf("work env wrong: %v", env)
	}
	env = envFor(Account{Name: "personal", Dir: "~/.claude"}, base, home)
	for _, kv := range env {
		if strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") {
			t.Errorf("standard dir must unset CLAUDE_CONFIG_DIR, got %v", env)
		}
	}
	if !slices.Contains(env, "PATH=/bin") || !slices.Contains(env, "X=1") {
		t.Errorf("other vars dropped: %v", env)
	}
}

func TestSkipMenu(t *testing.T) {
	cfg := testConfig()
	t.Setenv(configVar, "")
	os.Unsetenv(configVar)
	if skipMenu(cfg, nil, true) {
		t.Error("an interactive plain launch should show the menu")
	}
	for _, args := range [][]string{{"--version"}, {"-p", "hi"}, {"mcp", "list", "--help"}} {
		if !skipMenu(cfg, args, true) {
			t.Errorf("args %v should skip the menu", args)
		}
	}
	if !skipMenu(cfg, nil, false) {
		t.Error("non-interactive should skip the menu")
	}
	if !skipMenu(&Config{}, nil, true) {
		t.Error("nothing to choose should skip the menu")
	}
	t.Setenv(configVar, "/somewhere/.claude-work")
	if !skipMenu(cfg, nil, true) {
		t.Error("an account already set in the environment should skip the menu")
	}
}

func TestShare(t *testing.T) {
	home := t.TempDir()
	base := filepath.Join(home, ".claude")
	must(t, os.MkdirAll(filepath.Join(base, "skills"), 0o755))
	must(t, os.MkdirAll(filepath.Join(base, "projects"), 0o755))
	must(t, os.WriteFile(filepath.Join(base, "settings.json"), []byte(`{"a":1}`), 0o644))
	must(t, os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"mcpServers":{"x":{"command":"y"}},"oauthAccount":{"secret":1}}`), 0o600))

	dir := filepath.Join(home, ".claude-work")
	must(t, os.MkdirAll(dir, 0o700))
	must(t, os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("mine"), 0o644))
	must(t, os.WriteFile(filepath.Join(base, "CLAUDE.md"), []byte("shared"), 0o644))

	var log bytes.Buffer
	opts := ShareOptions{From: base, Home: home, NoProjects: true}
	if err := Share(dir, opts, &log); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "settings.json")); string(b) != `{"a":1}` {
		t.Errorf("settings not shared: %q", b)
	}
	if _, err := os.Stat(filepath.Join(dir, "skills")); err != nil {
		t.Errorf("skills not shared: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "projects")); !os.IsNotExist(err) {
		t.Errorf("projects shared despite NoProjects")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "CLAUDE.md")); string(b) != "mine" {
		t.Errorf("existing file overwritten")
	}
	if !strings.Contains(log.String(), "CLAUDE.md") {
		t.Errorf("no warning for existing file: %s", log.String())
	}
	var state map[string]any
	b, _ := os.ReadFile(filepath.Join(dir, ".claude.json"))
	must(t, json.Unmarshal(b, &state))
	if _, ok := state["mcpServers"]; !ok || state["oauthAccount"] != nil {
		t.Errorf("state should carry only mcpServers: %s", b)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(filepath.Join(dir, ".claude.json")); fi.Mode().Perm() != 0o600 {
			t.Errorf("state perms %v", fi.Mode().Perm())
		}
	}

	log.Reset()
	if err := Share(dir, opts, &log); err != nil {
		t.Fatalf("second share should be idempotent: %v", err)
	}
	if strings.Contains(log.String(), "skills") {
		t.Errorf("re-share warned about an existing link: %s", log.String())
	}
}

func TestInitScripts(t *testing.T) {
	cfg := testConfig()
	for _, sh := range []string{"zsh", "bash", "fish", "powershell"} {
		s, err := initScript(sh, cfg, "/opt/bin/claude-switcher")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"workclaude", "wclaude", "homeclaude", "pick", "run work", "run home", "/opt/bin/claude-switcher"} {
			if !strings.Contains(s, want) {
				t.Errorf("%s init missing %q:\n%s", sh, want, s)
			}
		}
		if strings.Contains(s, "CLAUDE_CONFIG_DIR") {
			t.Errorf("%s init bypasses claude-switcher when an account is set:\n%s", sh, s)
		}
	}
	if _, err := initScript("tcsh", cfg, "x"); err == nil {
		t.Error("unknown shell should fail")
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestAccountForOpensAsTheSessionOwner(t *testing.T) {
	home := t.TempDir()
	store := filepath.Join(home, ".claude", "projects")
	must(t, os.MkdirAll(store, 0o700))
	login := func(dir, state, uuid string) {
		must(t, os.MkdirAll(dir, 0o700))
		must(t, os.WriteFile(state, []byte(`{"oauthAccount":{"accountUuid":"`+uuid+`"}}`), 0o600))
	}
	login(filepath.Join(home, ".claude"), filepath.Join(home, ".claude.json"), "uuid-personal")
	login(filepath.Join(home, ".claude-work"), filepath.Join(home, ".claude-work", ".claude.json"), "uuid-work")
	must(t, os.Symlink(store, filepath.Join(home, ".claude-work", "projects")))
	store, err := filepath.EvalSymlinks(store)
	must(t, err)
	e := &engine{cfg: &Config{Accounts: []Account{
		{Name: "personal", Dir: filepath.Join(home, ".claude")},
		{Name: "work"},
	}}, home: home}

	cases := []struct{ owner, account, want string }{
		{"uuid-work", "", "work"},
		{"uuid-personal", "", "personal"},
		{"", "", "personal"},
		{"uuid-gone", "", "personal"},
		{"uuid-work", "personal", "personal"},
	}
	for _, c := range cases {
		s := sessions.Session{Store: store, Owner: c.owner}
		a, st, err := e.accountFor(s, c.account)
		if err != nil {
			t.Fatal(err)
		}
		if a.Name != c.want || st.Dir != store {
			t.Errorf("owner %q, account %q: got %s in %s, want %s in the shared store", c.owner, c.account, a.Name, st.Dir, c.want)
		}
	}
}

func TestTrustPeers(t *testing.T) {
	home := t.TempDir()
	store := filepath.Join(home, ".claude", "projects")
	must(t, os.MkdirAll(store, 0o700))
	login := func(dir, state, account, org, extra string) {
		must(t, os.MkdirAll(dir, 0o700))
		body := `{"oauthAccount":{"accountUuid":"` + account + `","organizationUuid":"` + org + `","emailAddress":"` + account + `@x","organizationName":"` + org + ` name"}` + extra + `}`
		must(t, os.WriteFile(state, []byte(body), 0o600))
	}
	personal, work, solo := filepath.Join(home, ".claude"), filepath.Join(home, ".claude-work"), filepath.Join(home, ".claude-solo")
	login(personal, filepath.Join(home, ".claude.json"), "a-personal", "o-personal",
		`,"knownAccounts":{"a-old":{"emailAddress":"old@x","organizations":{"o-old":"old org"}}}`)
	login(work, filepath.Join(work, ".claude.json"), "a-work", "o-work", `,"theme":"dark"`)
	login(solo, filepath.Join(solo, ".claude.json"), "a-solo", "o-solo", "")
	must(t, os.Symlink(store, filepath.Join(work, "projects")))
	must(t, os.MkdirAll(filepath.Join(solo, "projects"), 0o700))
	peers := []string{personal, work, solo}

	must(t, trustPeers(work, peers, home))
	b, err := os.ReadFile(filepath.Join(work, ".claude.json"))
	must(t, err)
	var st struct {
		Theme   string                       `json:"theme"`
		Known   map[string]json.RawMessage   `json:"knownAccounts"`
		Moves   map[string]bool              `json:"approvedAccountMoves"`
		Account struct{ AccountUUID string } `json:"oauthAccount"`
	}
	must(t, json.Unmarshal(b, &st))
	if st.Theme != "dark" || st.Account.AccountUUID != "a-work" {
		t.Errorf("other state lost: %s", b)
	}
	for _, a := range []string{"a-personal", "a-old", "a-work"} {
		if _, ok := st.Known[a]; !ok {
			t.Errorf("knownAccounts lacks %s: %s", a, b)
		}
	}
	if _, ok := st.Known["a-solo"]; ok {
		t.Errorf("solo does not share history, but is known: %s", b)
	}
	want := map[string]bool{
		"login:a-personal:o-personal>login:a-work:o-work": true,
		"login:a-old:o-old>login:a-work:o-work":           true,
	}
	if !maps.Equal(st.Moves, want) {
		t.Errorf("approvedAccountMoves = %v, want %v", st.Moves, want)
	}

	fi, err := os.Stat(filepath.Join(work, ".claude.json"))
	must(t, err)
	must(t, trustPeers(work, peers, home))
	again, err := os.ReadFile(filepath.Join(work, ".claude.json"))
	must(t, err)
	fi2, _ := os.Stat(filepath.Join(work, ".claude.json"))
	if string(again) != string(b) || !fi2.ModTime().Equal(fi.ModTime()) {
		t.Errorf("second run rewrote the state file")
	}
	if runtime.GOOS != "windows" && fi2.Mode().Perm() != 0o600 {
		t.Errorf("state file mode = %v, want 0600", fi2.Mode().Perm())
	}

	must(t, trustPeers(personal, peers, home))
	b, err = os.ReadFile(filepath.Join(home, ".claude.json"))
	must(t, err)
	if !strings.Contains(string(b), `"login:a-work:o-work>login:a-personal:o-personal": true`) {
		t.Errorf("standard profile not trusted: %s", b)
	}
}

func TestTrustPeersNullMapsAndLinkedState(t *testing.T) {
	home := t.TempDir()
	store := filepath.Join(home, ".claude", "projects")
	must(t, os.MkdirAll(store, 0o700))
	must(t, os.WriteFile(filepath.Join(home, ".claude.json"), []byte(`{"oauthAccount":{"accountUuid":"a-me","organizationUuid":"o-me"}}`), 0o600))
	work := filepath.Join(home, ".claude-work")
	must(t, os.MkdirAll(work, 0o700))
	must(t, os.Symlink(store, filepath.Join(work, "projects")))
	real := filepath.Join(home, "dotfiles", "work.json")
	must(t, os.MkdirAll(filepath.Dir(real), 0o700))
	must(t, os.WriteFile(real, []byte(`{"oauthAccount":{"accountUuid":"a-work","organizationUuid":"o-work"},"knownAccounts":null,"approvedAccountMoves":null}`), 0o600))
	must(t, os.Symlink(real, filepath.Join(work, ".claude.json")))

	must(t, trustPeers(work, []string{filepath.Join(home, ".claude"), work}, home))
	if fi, err := os.Lstat(filepath.Join(work, ".claude.json")); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("state file link replaced: %v", err)
	}
	b, err := os.ReadFile(real)
	must(t, err)
	if !strings.Contains(string(b), `"login:a-me:o-me>login:a-work:o-work": true`) {
		t.Errorf("link target not updated: %s", b)
	}
}
