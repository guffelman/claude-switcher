package summary

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeModel struct {
	mu      sync.Mutex
	window  int
	calls   []string
	tooLong int
	fail    string
}

func (f *fakeModel) Name() string { return "fake" }
func (f *fakeModel) Window() int  { return f.window }

func (f *fakeModel) Complete(_ context.Context, system, prompt string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, prompt)
	if f.tooLong > 0 && len(prompt) > f.tooLong {
		return "", ErrTooLong
	}
	if f.fail != "" && strings.Contains(prompt, f.fail) {
		return "", errors.New("refused")
	}
	if strings.Contains(system, "Title:") {
		return "Title: Retry uploads\nStatus: done\nSummary: Added retries to the uploader and committed.", nil
	}
	return "notes on a part", nil
}

func TestShortTranscriptIsOneCall(t *testing.T) {
	m := &fakeModel{window: 10000}
	s, err := Summarize(context.Background(), m, "User: add retries\nClaude: done\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.calls) != 1 {
		t.Errorf("%d calls, want 1", len(m.calls))
	}
	if s.Title != "Retry uploads" || s.Status != "done" || !strings.HasPrefix(s.Text, "Added retries") {
		t.Errorf("parsed %+v", s)
	}
	if s.Model != "fake" || s.Parts != 1 {
		t.Errorf("model=%q parts=%d", s.Model, s.Parts)
	}
}

func TestLongTranscriptIsSplitThenCombined(t *testing.T) {
	m := &fakeModel{window: 1000}
	text := strings.Repeat("User: do the next thing please\nClaude: done with that step\n", 200)
	s, err := Summarize(context.Background(), m, text)
	if err != nil {
		t.Fatal(err)
	}
	if s.Parts < 10 {
		t.Errorf("parts = %d, want the transcript split into many", s.Parts)
	}
	for _, c := range m.calls {
		if len(c) > m.window {
			t.Fatalf("a call of %d chars exceeds the window", len(c))
		}
	}
	if s.Title != "Retry uploads" {
		t.Errorf("final pass missing: %+v", s)
	}
}

func TestTooLongChunkIsSplitAgain(t *testing.T) {
	m := &fakeModel{window: 4000, tooLong: 1500}
	text := strings.Repeat("User: line of text here\n", 150)
	if _, err := Summarize(context.Background(), m, text); err != nil {
		t.Fatal(err)
	}
}

func TestRefusedPartIsSkipped(t *testing.T) {
	m := &fakeModel{window: 1000, fail: "BAD"}
	text := strings.Repeat("User: fine\n", 60) + "User: BAD\n" + strings.Repeat("User: fine\n", 60)
	s, err := Summarize(context.Background(), m, text)
	if err != nil {
		t.Fatal(err)
	}
	if s.Skipped != 1 {
		t.Errorf("skipped = %d, want 1", s.Skipped)
	}
}

func TestParseToleratesLooseFormat(t *testing.T) {
	s := parse("**Title:** Fix login\n\n**Status:** In progress\n**Summary:** Debugged the token refresh.\nMore detail.")
	if s.Title != "Fix login" || s.Status != "in progress" || s.Text != "Debugged the token refresh.\nMore detail." {
		t.Errorf("%+v", s)
	}
	s = parse("Just a paragraph with no labels.")
	if s.Text != "Just a paragraph with no labels." || s.Status != "unknown" {
		t.Errorf("%+v", s)
	}
}

func TestCacheRoundTrip(t *testing.T) {
	c := Cache{Dir: t.TempDir()}
	mod := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	if _, ok := c.Get("mac", "abc"); ok {
		t.Fatal("empty cache returned an entry")
	}
	e := Entry{Size: 10, ModTime: mod, Summary: Summary{Title: "x", Text: "y"}}
	if err := c.Put("mac", "abc", e); err != nil {
		t.Fatal(err)
	}
	got, ok := c.Get("mac", "abc")
	if !ok || got.Summary.Title != "x" || !got.ModTime.Equal(mod) {
		t.Errorf("got %+v %v", got, ok)
	}
	if _, ok := c.Get("desktop", "abc"); ok {
		t.Error("machines must not share entries")
	}
}

func TestFresh(t *testing.T) {
	mod := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	e := Entry{Size: 100, ModTime: mod}
	if !e.Fresh(100, mod, mod.Add(time.Hour)) {
		t.Error("unchanged file should be fresh")
	}
	if e.Fresh(200, mod.Add(time.Hour), mod.Add(2*time.Hour)) {
		t.Error("a grown, idle session should be summarized again")
	}
	if !e.Fresh(200, mod.Add(time.Hour), mod.Add(time.Hour+time.Minute)) {
		t.Error("a session still being written keeps its summary until it settles")
	}
}

func TestTinyWindowIsRefused(t *testing.T) {
	m := &fakeModel{window: 50}
	if _, err := Summarize(context.Background(), m, strings.Repeat("User: hi\n", 100)); err == nil {
		t.Error("a window too small to hold the instructions should be an error, not a panic")
	}
}

func TestRecentReadsTheEnd(t *testing.T) {
	m := &fakeModel{window: 2000}
	text := "User: the very first request\n" + strings.Repeat("Claude: middle work\n", 400) + "User: the latest request\n"
	got, err := Recent(context.Background(), m, text)
	if err != nil {
		t.Fatal(err)
	}
	if got == "" || len(m.calls) != 1 {
		t.Fatalf("got %q after %d calls", got, len(m.calls))
	}
	sent := m.calls[0]
	if !strings.Contains(sent, "the latest request") || strings.Contains(sent, "the very first request") || len(sent) > m.window {
		t.Errorf("sent %d chars, want the end of the session within the window", len(sent))
	}
}
