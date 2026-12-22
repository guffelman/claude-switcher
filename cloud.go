package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// The session list Remote Control and claude.ai/code show. These endpoints
// are the ones Claude Code itself calls; they are not a published API.
const (
	cloudAPI  = "https://api.anthropic.com"
	cloudBeta = "ccr-byoc-2025-07-29"
)

var (
	errNoLogin      = errors.New("not logged in to claude.ai")
	errTokenExpired = errors.New("login token expired; start this profile once so Claude Code renews it")
)

type cloudSession struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Status     string    `json:"status"`
	Connection string    `json:"connection_status"`
	LastEvent  time.Time `json:"last_event_at"`
	Updated    time.Time `json:"updated_at"`
}

func (s cloudSession) lastActive() time.Time {
	if s.LastEvent.IsZero() {
		return s.Updated
	}
	return s.LastEvent
}

// staleCloud picks the sessions Remote Control still lists that no process
// is attached to and that have been quiet since before cutoff.
func staleCloud(list []cloudSession, cutoff time.Time) []cloudSession {
	var out []cloudSession
	for _, s := range list {
		if s.Status == "active" && s.Connection != "connected" && s.lastActive().Before(cutoff) {
			out = append(out, s)
		}
	}
	return out
}

type cloudClient struct {
	base, token, org string
	http             *http.Client
}

func (c cloudClient) list(ctx context.Context) ([]cloudSession, error) {
	var all []cloudSession
	cursor := ""
	for {
		q := url.Values{"limit": {"200"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page struct {
			Data []cloudSession `json:"data"`
			Next string         `json:"next_cursor"`
		}
		if err := c.do(ctx, http.MethodGet, "/v1/code/sessions?"+q.Encode(), &page); err != nil {
			return nil, err
		}
		all = append(all, page.Data...)
		if page.Next == "" || page.Next == cursor || len(page.Data) == 0 {
			return all, nil
		}
		cursor = page.Next
	}
}

// archive takes a session off the list, as Archive does in claude.ai. The
// list names sessions cse_<id>; the archive call wants session_<id>.
func (c cloudClient) archive(ctx context.Context, id string) error {
	_, suffix, _ := strings.Cut(id, "_")
	return c.do(ctx, http.MethodPost, "/v1/sessions/session_"+suffix+"/archive", nil)
}

func (c cloudClient) do(ctx context.Context, method, path string, into any) error {
	var body io.Reader
	if method == http.MethodPost {
		body = bytes.NewReader([]byte("{}"))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", cloudBeta)
	req.Header.Set("x-organization-uuid", c.org)
	req.Header.Set("content-type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		return fmt.Errorf("%s %s: %s: %s", method, strings.SplitN(path, "?", 2)[0], resp.Status, bytes.TrimSpace(msg))
	}
	if into == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(into)
}

type cloudToken struct {
	AccessToken string `json:"accessToken"`
	OrgUUID     string `json:"organizationUuid"`
	ExpiresAt   int64  `json:"expiresAt"`
}

// readCreds finds the claude.ai login Claude Code keeps for dir: on macOS a
// keychain item named after it, else a .credentials.json in the dir.
func readCreds(dir, home string) (cloudToken, error) {
	if runtime.GOOS == "darwin" {
		if b, err := exec.Command("security", "find-generic-password", "-s", credService(dir, home), "-w").Output(); err == nil {
			return parseCreds(b, time.Now())
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, ".credentials.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return cloudToken{}, errNoLogin
	}
	if err != nil {
		return cloudToken{}, err
	}
	return parseCreds(b, time.Now())
}

func parseCreds(b []byte, now time.Time) (cloudToken, error) {
	var creds struct {
		OAuth *cloudToken `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal(b, &creds); err != nil {
		return cloudToken{}, errors.New("unreadable credentials")
	}
	if creds.OAuth == nil || creds.OAuth.AccessToken == "" {
		return cloudToken{}, errNoLogin
	}
	if creds.OAuth.ExpiresAt != 0 && time.UnixMilli(creds.OAuth.ExpiresAt).Before(now) {
		return cloudToken{}, errTokenExpired
	}
	return *creds.OAuth, nil
}

// credService is the keychain item Claude Code uses for dir: the plain name
// for ~/.claude, else suffixed with a hash of the dir.
func credService(dir, home string) string {
	if samePath(dir, standardDir(home)) {
		return "Claude Code-credentials"
	}
	sum := sha256.Sum256([]byte(dir))
	return "Claude Code-credentials-" + hex.EncodeToString(sum[:])[:8]
}
