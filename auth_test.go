package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseLogin(t *testing.T) {
	l, err := parseLogin([]byte(`{"loggedIn":true,"authMethod":"claude.ai","loginExpiresAt":"2026-12-28T12:12:35.802Z","email":"me@x.example","subscriptionType":"max","planTier":"max_20x","orgName":"Org"}`))
	must(t, err)
	if !l.LoggedIn || l.Email != "me@x.example" || l.Plan() != "max 20x" || l.ExpiresAt == nil || l.ExpiresAt.Day() != 28 {
		t.Errorf("parsed %+v", l)
	}
	if _, err := parseLogin([]byte("Error: boom")); err == nil {
		t.Error("non-JSON output should fail")
	}
}

func TestLoginState(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) *time.Time { x := now.Add(d); return &x }
	cases := []struct {
		l    Login
		want string
		lvl  int
	}{
		{Login{}, "not logged in", levelBad},
		{Login{LoggedIn: true}, "no expiry", levelGood},
		{Login{LoggedIn: true, ExpiresAt: at(15*24*time.Hour + 4*time.Hour)}, "expires in 15d 4h", levelGood},
		{Login{LoggedIn: true, ExpiresAt: at(3*24*time.Hour + 2*time.Hour)}, "expires in 3d 2h", levelWarn},
		{Login{LoggedIn: true, ExpiresAt: at(5 * time.Hour)}, "expires in 5h 0m", levelBad},
		{Login{LoggedIn: true, ExpiresAt: at(-49 * time.Hour)}, "expired 2d 1h ago", levelBad},
		{Login{Err: "claude not found"}, "unknown: claude not found", levelWarn},
	}
	for _, c := range cases {
		got, lvl := c.l.State(now)
		if got != c.want || lvl != c.lvl {
			t.Errorf("%+v: got %q/%d, want %q/%d", c.l, got, lvl, c.want, c.lvl)
		}
	}
}

func TestLoginCacheRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logins.json")
	exp := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	in := map[string]Login{"work": {LoggedIn: true, Email: "w@x", ExpiresAt: &exp}}
	must(t, saveLogins(path, in))
	out := loadLogins(path)
	if !out["work"].LoggedIn || !out["work"].ExpiresAt.Equal(exp) {
		t.Errorf("round trip: %+v", out)
	}
	if len(loadLogins(filepath.Join(t.TempDir(), "missing.json"))) != 0 {
		t.Error("missing cache should be empty")
	}
}

func TestAuthCommandUsesAccountDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell script fake")
	}
	dir := t.TempDir()
	fake := filepath.Join(dir, "claude")
	must(t, os.WriteFile(fake, []byte("#!/bin/sh\necho \"{\\\"loggedIn\\\":true,\\\"email\\\":\\\"$CLAUDE_CONFIG_DIR $*\\\"}\"\n"), 0o755))
	t.Setenv("CLAUDE_SWITCHER_CLAUDE", fake)
	cfg := testConfig()
	logins := fetchLogins(cfg, "/h")
	if got := logins["work"].Email; got != filepath.Join("/h", ".claude-work")+" auth status --json" {
		t.Errorf("work login probe ran as %q", got)
	}
	if got := logins["personal"].Email; !strings.HasPrefix(got, " auth") {
		t.Errorf("standard dir must run without CLAUDE_CONFIG_DIR, got %q", got)
	}
	if keys := mapsKeys(logins); !slices.Equal(keys, []string{"personal", "work"}) {
		t.Errorf("logins for %v", keys)
	}
}

func mapsKeys(m map[string]Login) []string {
	keys := []string{}
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
