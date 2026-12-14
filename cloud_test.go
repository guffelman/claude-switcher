package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCloudListAndArchive(t *testing.T) {
	var archived []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("x-organization-uuid") != "org" {
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/code/sessions":
			page := map[string]any{"data": []map[string]any{{"id": "cse_a", "title": "A", "status": "active"}}, "next_cursor": "p2"}
			if r.URL.Query().Get("cursor") == "p2" {
				page = map[string]any{"data": []map[string]any{{"id": "cse_b", "status": "archived", "last_event_at": nil}}}
			}
			json.NewEncoder(w).Encode(page)
		case r.Method == http.MethodPost:
			archived = append(archived, r.URL.Path)
			w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := cloudClient{base: srv.URL, token: "tok", org: "org", http: srv.Client()}
	list, err := c.list(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 || list[0].ID != "cse_a" || list[1].ID != "cse_b" {
		t.Fatalf("list = %+v", list)
	}
	must(t, c.archive(context.Background(), "cse_a"))
	if !slices.Equal(archived, []string{"/v1/sessions/session_a/archive"}) {
		t.Errorf("archived %v", archived)
	}

	c.token = "bad"
	if _, err := c.list(context.Background()); err == nil {
		t.Error("list with a refused token succeeded")
	}
}

func TestStaleCloud(t *testing.T) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	old, recent := now.Add(-5*24*time.Hour), now.Add(-time.Hour)
	list := []cloudSession{
		{ID: "old", Status: "active", Connection: "disconnected", LastEvent: old},
		{ID: "recent", Status: "active", Connection: "disconnected", LastEvent: recent},
		{ID: "live", Status: "active", Connection: "connected", LastEvent: old},
		{ID: "done", Status: "archived", Connection: "disconnected", LastEvent: old},
		{ID: "no-events", Status: "active", Updated: old},
	}
	var got []string
	for _, s := range staleCloud(list, now.Add(-3*24*time.Hour)) {
		got = append(got, s.ID)
	}
	if !slices.Equal(got, []string{"old", "no-events"}) {
		t.Errorf("stale = %v", got)
	}
}

func TestCredService(t *testing.T) {
	home := "/Users/me"
	if got := credService(filepath.Join(home, ".claude"), home); got != "Claude Code-credentials" {
		t.Errorf("standard dir: %s", got)
	}
	if got := credService("/Users/garrett/.claude-resizepixel", home); got != "Claude Code-credentials-c6380783" {
		t.Errorf("profile dir: %s", got)
	}
}

func TestParseCreds(t *testing.T) {
	now := time.UnixMilli(1_000_000)
	cases := []struct {
		body    string
		wantErr error
	}{
		{`{"claudeAiOauth":{"accessToken":"tok","organizationUuid":"org","expiresAt":2000000}}`, nil},
		{`{"claudeAiOauth":{"accessToken":"tok","organizationUuid":"org","expiresAt":500000}}`, errTokenExpired},
		{`{"mcpOAuth":{}}`, errNoLogin},
	}
	for _, c := range cases {
		tok, err := parseCreds([]byte(c.body), now)
		if !errors.Is(err, c.wantErr) {
			t.Errorf("%s: err %v, want %v", c.body, err, c.wantErr)
		}
		if err == nil && (tok.AccessToken != "tok" || tok.OrgUUID != "org") {
			t.Errorf("%s: got %+v", c.body, tok)
		}
	}
}

func TestReadCredsFile(t *testing.T) {
	dir := t.TempDir()
	must(t, os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"tok","organizationUuid":"org","expiresAt":9999999999999}}`), 0o600))
	tok, err := readCreds(dir, t.TempDir())
	if err != nil || tok.AccessToken != "tok" {
		t.Errorf("got %+v, %v", tok, err)
	}
}
