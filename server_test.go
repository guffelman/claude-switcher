package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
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
	start := func(cmd []string) error { started++; up.Store(true); return nil }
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
