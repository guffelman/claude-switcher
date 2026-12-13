package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func modelsURL(b Provider) string {
	base := strings.TrimSuffix(b.BaseURL, "/")
	if b.API == "openai" {
		return base + "/models"
	}
	return base + "/v1/models"
}

// listModels asks a backend's server which models it serves.
func listModels(b Provider, getenv func(string) string) ([]string, error) {
	req, err := http.NewRequest(http.MethodGet, modelsURL(b), nil)
	if err != nil {
		return nil, err
	}
	if b.APIKeyEnv != "" {
		if key := getenv(b.APIKeyEnv); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
			req.Header.Set("x-api-key", key)
		}
	}
	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", modelsURL(b), resp.Status)
	}
	var body struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("%s: %w", modelsURL(b), err)
	}
	ids := make([]string, 0, len(body.Data))
	for _, m := range body.Data {
		ids = append(ids, m.ID)
	}
	return ids, nil
}

func startLog(name string) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "claude-switcher", name+".log"), nil
}

// runStart launches a provider's start command without waiting for it, since
// the command may be the server itself. It runs in its own session so it
// outlives this terminal, with its output in startLog. done reports its exit.
// The command inherits a lock on its log; while it holds it, another start of
// the same provider launches nothing and done is nil, so two launches during
// one startup share a server instead of racing for its port.
func runStart(b Provider) (<-chan error, error) {
	home, _ := os.UserHomeDir()
	args := make([]string, len(b.Start))
	for i, a := range b.Start {
		if a == "~" || strings.HasPrefix(a, "~/") {
			a = expandHome(a, home)
		}
		args[i] = a
	}
	path, err := startLog(b.Name)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if !lockFile(f) {
		f.Close()
		return nil, nil
	}
	if err := f.Truncate(0); err != nil {
		f.Close()
		return nil, err
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Stdout, cmd.Stderr = f, f
	detach(cmd)
	if err := cmd.Start(); err != nil {
		f.Close()
		return nil, err
	}
	done := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		f.Close()
		if err != nil {
			err = fmt.Errorf("%w: %s (log: %s)", err, logTail(path), path)
		}
		done <- err
	}()
	return done, nil
}

func logTail(path string) string {
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return lines[len(lines)-1]
}

// ensureServer makes sure a backend's model server answers, starting it when
// the backend says how, and that it serves the model.
func ensureServer(b Provider, model string, getenv func(string) string, log io.Writer, start func(Provider) (<-chan error, error), wait time.Duration) error {
	if b.BaseURL == "" {
		return nil
	}
	models, err := listModels(b, getenv)
	if err != nil && len(b.Start) > 0 {
		fmt.Fprintf(log, "claude-switcher: starting %s...\n", b.Name)
		done, serr := start(b)
		if serr != nil {
			return fmt.Errorf("starting %s with %s: %w", b.Name, strings.Join(b.Start, " "), serr)
		}
		for deadline := time.Now().Add(wait); err != nil && time.Now().Before(deadline); {
			select {
			case serr := <-done:
				if serr != nil {
					return fmt.Errorf("starting %s with %s: %w", b.Name, strings.Join(b.Start, " "), serr)
				}
				done = nil
			case <-time.After(100 * time.Millisecond):
			}
			models, err = listModels(b, getenv)
		}
	}
	if err != nil {
		return fmt.Errorf("%s at %s is not answering: %w", b.Name, b.BaseURL, err)
	}
	if model == "" {
		return fmt.Errorf("%s needs a model; it serves: %s", b.Name, strings.Join(models, ", "))
	}
	if !slices.Contains(models, model) {
		return fmt.Errorf("%s does not serve %q; it serves: %s", b.Name, model, strings.Join(models, ", "))
	}
	return nil
}
