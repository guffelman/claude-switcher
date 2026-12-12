package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os/exec"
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

func runStart(cmd []string) error {
	return exec.Command(cmd[0], cmd[1:]...).Run()
}

// ensureServer makes sure a backend's model server answers, starting it when
// the backend says how, and that it serves the model.
func ensureServer(b Provider, model string, getenv func(string) string, log io.Writer, start func([]string) error, wait time.Duration) error {
	if b.BaseURL == "" {
		return nil
	}
	models, err := listModels(b, getenv)
	if err != nil && len(b.Start) > 0 {
		fmt.Fprintf(log, "claude-switcher: starting %s...\n", b.Name)
		if serr := start(b.Start); serr != nil {
			return fmt.Errorf("starting %s with %s: %w", b.Name, strings.Join(b.Start, " "), serr)
		}
		for deadline := time.Now().Add(wait); err != nil && time.Now().Before(deadline); {
			time.Sleep(100 * time.Millisecond)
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
