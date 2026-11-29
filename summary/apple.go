package summary

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

// Apple runs the on-device Apple Intelligence model through the
// claude-switcher-fm helper, one request at a time over its stdin and stdout.
type Apple struct {
	Helper string

	mu  sync.Mutex
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

// appleWindow leaves room in the model's 8192-token context for the
// instructions and a 500-token reply; code and logs run near 3 characters a token.
const appleWindow = 16000

func (a *Apple) Name() string { return "apple" }
func (a *Apple) Window() int  { return appleWindow }

// FindHelper looks for claude-switcher-fm next to the running binary, then on PATH.
func FindHelper() (string, error) {
	if p := os.Getenv("CLAUDE_SWITCHER_FM"); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("CLAUDE_SWITCHER_FM: %w", err)
		}
		return p, nil
	}
	if exe, err := os.Executable(); err == nil {
		p := filepath.Join(filepath.Dir(exe), "claude-switcher-fm")
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	p, err := exec.LookPath("claude-switcher-fm")
	if err != nil {
		return "", errors.New("claude-switcher-fm not found; build it with: swiftc -O fm/main.swift -o claude-switcher-fm")
	}
	return p, nil
}

type fmRequest struct {
	System    string `json:"system"`
	Prompt    string `json:"prompt"`
	MaxTokens int    `json:"maxTokens"`
}

type fmResponse struct {
	Text  string `json:"text"`
	Error string `json:"error"`
	Code  string `json:"code"`
}

func (a *Apple) Complete(ctx context.Context, system, prompt string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.start(); err != nil {
		return "", err
	}

	type result struct {
		resp fmResponse
		err  error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		if r.err = json.NewEncoder(a.in).Encode(fmRequest{system, prompt, 500}); r.err == nil {
			var b []byte
			if b, r.err = a.out.ReadBytes('\n'); r.err == nil {
				r.err = json.Unmarshal(b, &r.resp)
			}
		}
		done <- r
	}()

	select {
	case <-ctx.Done():
		a.stop()
		<-done
		return "", ctx.Err()
	case r := <-done:
		if r.err != nil {
			a.stop()
			return "", fmt.Errorf("apple model helper: %w", r.err)
		}
		switch r.resp.Code {
		case "":
			return r.resp.Text, nil
		case "context":
			return "", ErrTooLong
		case "unavailable":
			a.stop()
		}
		return "", errors.New(r.resp.Error)
	}
}

func (a *Apple) start() error {
	if a.cmd != nil {
		return nil
	}
	cmd := exec.Command(a.Helper)
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("starting %s: %w", a.Helper, err)
	}
	a.cmd, a.in, a.out = cmd, in, bufio.NewReader(out)
	return nil
}

// stop ends the helper; the next call starts a fresh one.
func (a *Apple) stop() {
	if a.cmd == nil {
		return
	}
	a.in.Close()
	a.cmd.Process.Kill()
	a.cmd.Wait()
	a.cmd = nil
}

// Close stops the helper process.
func (a *Apple) Close() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stop()
	return nil
}
