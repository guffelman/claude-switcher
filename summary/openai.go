package summary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// OpenAI talks to any server with an OpenAI-style chat completions
// endpoint: Ollama, llama.cpp, LM Studio, vLLM.
type OpenAI struct {
	BaseURL string
	Model   string
	APIKey  string
	Chars   int
	Client  *http.Client
}

const openAIWindow = 24000

func (o *OpenAI) Name() string { return "openai:" + o.Model }

func (o *OpenAI) Window() int {
	if o.Chars > 0 {
		return o.Chars
	}
	return openAIWindow
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

func (o *OpenAI) Complete(ctx context.Context, system, prompt string) (string, error) {
	body, _ := json.Marshal(map[string]any{
		"model":       o.Model,
		"temperature": 0.2,
		"max_tokens":  600,
		"messages":    []chatMessage{{"system", system}, {"user", prompt}},
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.BaseURL, "/")+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if o.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+o.APIKey)
	}
	client := o.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(raw))
		if strings.Contains(msg, "context") && (strings.Contains(msg, "length") || strings.Contains(msg, "exceed")) {
			return "", ErrTooLong
		}
		return "", fmt.Errorf("%s: %s", resp.Status, clipText(msg, 300))
	}

	var out struct {
		Choices []struct {
			Message chatMessage `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", err
	}
	if len(out.Choices) == 0 {
		return "", errors.New("server returned no choices")
	}
	return out.Choices[0].Message.Content, nil
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
