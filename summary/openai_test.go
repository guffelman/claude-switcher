package summary

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestOpenAIComplete(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "wrong request", http.StatusBadRequest)
			return
		}
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"Title: x"}}]}`))
	}))
	defer srv.Close()

	o := &OpenAI{BaseURL: srv.URL + "/v1/", Model: "qwen3", APIKey: "k"}
	out, err := o.Complete(context.Background(), "sys", "hello")
	if err != nil || out != "Title: x" {
		t.Fatalf("got %q, %v", out, err)
	}
	if got["model"] != "qwen3" || len(got["messages"].([]any)) != 2 {
		t.Errorf("request body %v", got)
	}
}

func TestOpenAIContextErrorIsTooLong(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"the request exceeds the available context size"}`, http.StatusBadRequest)
	}))
	defer srv.Close()

	o := &OpenAI{BaseURL: srv.URL, Model: "m"}
	if _, err := o.Complete(context.Background(), "s", "p"); !errors.Is(err, ErrTooLong) {
		t.Errorf("err = %v, want ErrTooLong", err)
	}
}
