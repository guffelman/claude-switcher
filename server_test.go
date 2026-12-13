package main

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func modelServer(t *testing.T, path string, up *atomic.Bool) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !up.Load() || r.URL.Path != path {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte(`{"data":[{"id":"tiel"},{"id":"qwen"}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestEnsureServer(t *testing.T) {
	var up atomic.Bool
	srv := modelServer(t, "/v1/models", &up)
	b := Provider{Name: "omlx", API: "anthropic", BaseURL: srv.URL, Start: []string{"omlx-cli", "start"}}
	getenv := func(string) string { return "" }
	var log bytes.Buffer

	started := 0
	start := func(Provider) (<-chan error, error) { started++; up.Store(true); return nil, nil }
	if err := ensureServer(b, "tiel", getenv, &log, start, time.Second); err != nil {
		t.Fatal(err)
	}
	if started != 1 || !strings.Contains(log.String(), "starting omlx") {
		t.Errorf("server should be started once: %d %q", started, log.String())
	}

	if err := ensureServer(b, "llama", getenv, &log, start, time.Second); err == nil || !strings.Contains(err.Error(), "tiel, qwen") {
		t.Errorf("unknown model should list what is served: %v", err)
	}
	if err := ensureServer(b, "", getenv, &log, start, time.Second); err == nil || !strings.Contains(err.Error(), "needs a model") {
		t.Errorf("missing model: %v", err)
	}

	up.Store(false)
	b.Start = nil
	if err := ensureServer(b, "tiel", getenv, &log, start, 200*time.Millisecond); err == nil || !strings.Contains(err.Error(), "not answering") {
		t.Errorf("down server without a start command: %v", err)
	}
	if err := ensureServer(Provider{Name: "claude"}, "", getenv, &log, start, time.Second); err != nil {
		t.Errorf("a backend without a server needs no check: %v", err)
	}
}

func TestListModelsOpenAIPath(t *testing.T) {
	var up atomic.Bool
	up.Store(true)
	srv := modelServer(t, "/v1/models", &up)
	got, err := listModels(Provider{API: "openai", BaseURL: srv.URL + "/v1"}, func(string) string { return "" })
	if err != nil || strings.Join(got, ",") != "tiel,qwen" {
		t.Errorf("openai base URLs already end in /v1: %v %v", got, err)
	}
}

func TestEnsureServerStartExits(t *testing.T) {
	var up atomic.Bool
	srv := modelServer(t, "/v1/models", &up)
	b := Provider{Name: "vlm", API: "anthropic", BaseURL: srv.URL, Start: []string{"serve"}}
	getenv := func(string) string { return "" }
	var log bytes.Buffer

	failed := func(Provider) (<-chan error, error) {
		done := make(chan error, 1)
		done <- errors.New("exit status 3")
		return done, nil
	}
	t0 := time.Now()
	if err := ensureServer(b, "tiel", getenv, &log, failed, 10*time.Second); err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("a start command that fails should be reported: %v", err)
	}
	if time.Since(t0) > 2*time.Second {
		t.Errorf("a failed start should not wait out the deadline: %v", time.Since(t0))
	}

	launcher := func(Provider) (<-chan error, error) {
		done := make(chan error, 1)
		done <- nil
		go func() { time.Sleep(300 * time.Millisecond); up.Store(true) }()
		return done, nil
	}
	if err := ensureServer(b, "tiel", getenv, &log, launcher, 5*time.Second); err != nil {
		t.Errorf("a launcher that exits cleanly should keep waiting for the server: %v", err)
	}
}

func TestRunStartDetaches(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))

	slowLog, _ := startLog("slow")
	badLog, _ := startLog("bad")
	t0 := time.Now()
	done, err := runStart(Provider{Name: "slow", Start: []string{"sh", "-c", "echo up; sleep 2"}})
	must(t, err)
	if time.Since(t0) > time.Second {
		t.Fatalf("runStart waited for a server that stays up: %v", time.Since(t0))
	}
	select {
	case err := <-done:
		t.Fatalf("server reported exit early: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	logs, _ := os.ReadFile(slowLog)
	if !strings.Contains(string(logs), "up") {
		t.Errorf("start output should go to %s: %q", slowLog, logs)
	}

	done, err = runStart(Provider{Name: "bad", Start: []string{"sh", "-c", "echo broken >&2; exit 3"}})
	must(t, err)
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "broken") || !strings.Contains(err.Error(), badLog) {
			t.Errorf("exit should carry the log tail and path: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("exit not reported")
	}

	userHome, _ := os.UserHomeDir()
	done, err = runStart(Provider{Name: "home", Start: []string{"sh", "-c", `test "$0" = "$1"`, "~/models", filepath.Join(userHome, "models")}})
	must(t, err)
	if err := <-done; err != nil {
		t.Errorf("~ in start arguments should expand to the home dir: %v", err)
	}
}

func TestRunStartOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	marker := filepath.Join(home, "second")
	srvLog, _ := startLog("srv")

	first, err := runStart(Provider{Name: "srv", Start: []string{"sh", "-c", "echo first; sleep 3"}})
	must(t, err)
	time.Sleep(200 * time.Millisecond)
	second, err := runStart(Provider{Name: "srv", Start: []string{"sh", "-c", "touch " + marker + "; exit 1"}})
	must(t, err)
	if second != nil {
		t.Error("a start already running should not report an exit of its own")
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Error("a second server was started while the first was still running")
	}
	if logs, _ := os.ReadFile(srvLog); !strings.Contains(string(logs), "first") {
		t.Errorf("the running server's log was truncated: %q", logs)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	again, err := runStart(Provider{Name: "srv", Start: []string{"sh", "-c", "exit 0"}})
	must(t, err)
	if again == nil || <-again != nil {
		t.Error("once the first server is gone a new start should run")
	}
}
