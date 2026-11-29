// Package summary condenses session transcripts into short summaries with a
// pluggable model: the on-device Apple model, a local OpenAI-compatible
// server, or the Anthropic API.
package summary

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Model is one text-completion backend.
type Model interface {
	Name() string
	// Window is the most characters one Complete call should be sent,
	// system prompt included.
	Window() int
	Complete(ctx context.Context, system, prompt string) (string, error)
}

// ErrTooLong is returned by a Model when the input did not fit its context.
var ErrTooLong = errors.New("input too long for the model")

// Summary describes one session.
type Summary struct {
	Title   string `json:"title"`
	Status  string `json:"status"`
	Text    string `json:"text"`
	Model   string `json:"model"`
	Parts   int    `json:"parts"`
	Skipped int    `json:"skipped,omitempty"`
	Recent  string `json:"recent,omitempty"`
}

const (
	partSystem = `You read part of a transcript of a coding session between a user and Claude, an AI coding assistant. Lines starting with [ are tool calls Claude made. Write terse notes, at most 120 words, on what the user wanted, what was done, decisions made, the files, projects or systems involved, and anything left unfinished. Plain sentences, no preamble.`

	finalSystem = `You summarize a coding session between a user and Claude, an AI coding assistant, from its transcript or from notes on its parts in order. Reply in exactly this format:
Title: <at most 8 words naming the work>
Status: <done, in progress, blocked or unknown>
Summary: <3 to 5 sentences: the goal, what was done, key decisions, and what is left>`

	recentSystem = `You read the end of a transcript of a coding session between a user and Claude, an AI coding assistant. Lines starting with [ are tool calls. In 2 or 3 plain sentences, say what was being worked on most recently, the last thing Claude did or reported, and what is waiting on the user, if anything. No preamble.`

	overhead = 200
	maxDepth = 6

	// MinWindow is the smallest window a Model may report; below it the
	// instructions leave no room for the transcript.
	MinWindow = 1000
)

// Summarize summarizes a condensed transcript. A transcript longer than the
// model's window is split into parts that are noted separately and then
// combined, so even very long sessions are read end to end.
func Summarize(ctx context.Context, m Model, transcript string) (Summary, error) {
	if m.Window() < MinWindow {
		return Summary{}, fmt.Errorf("%s: a window of %d characters is too small; use at least %d", m.Name(), m.Window(), MinWindow)
	}
	room := m.Window() - len(finalSystem) - overhead
	if len(transcript) <= room {
		out, err := m.Complete(ctx, finalSystem, transcript)
		if err == nil {
			s := parse(out)
			s.Model, s.Parts = m.Name(), 1
			return s, nil
		}
		if !errors.Is(err, ErrTooLong) {
			return Summary{}, err
		}
	}

	notes, skipped, err := noteParts(ctx, m, transcript)
	if err != nil {
		return Summary{}, err
	}
	parts := len(notes)
	for depth := 0; len(strings.Join(notes, "\n\n")) > room; depth++ {
		if depth == maxDepth {
			return Summary{}, errors.New("notes never fit the model window")
		}
		if notes, _, err = noteParts(ctx, m, strings.Join(notes, "\n\n")); err != nil {
			return Summary{}, err
		}
	}

	out, err := m.Complete(ctx, finalSystem, "Notes on consecutive parts of one session:\n\n"+strings.Join(notes, "\n\n"))
	if err != nil {
		return Summary{}, err
	}
	s := parse(out)
	s.Model, s.Parts, s.Skipped = m.Name(), parts, skipped
	return s, nil
}

// Recent describes where a session ended, from the last window's worth of
// its transcript.
func Recent(ctx context.Context, m Model, transcript string) (string, error) {
	room := m.Window() - len(recentSystem) - overhead
	if room < 1 {
		return "", fmt.Errorf("%s: window too small", m.Name())
	}
	tail := transcript
	if len(tail) > room {
		tail = tail[len(tail)-room:]
		if i := strings.IndexByte(tail, '\n'); i >= 0 && i < len(tail)-1 {
			tail = tail[i+1:]
		}
		tail = strings.ToValidUTF8(tail, "")
	}
	out, err := m.Complete(ctx, recentSystem, tail)
	if errors.Is(err, ErrTooLong) && len(tail) > room/4 {
		return Recent(ctx, m, strings.ToValidUTF8(tail[len(tail)/2:], ""))
	}
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(printable(out)), nil
}

// noteParts splits text into window-sized parts and notes each. A part the
// model refuses is skipped rather than failing the whole session.
func noteParts(ctx context.Context, m Model, text string) ([]string, int, error) {
	size := m.Window() - len(partSystem) - overhead
	chunks := split(text, size)
	var notes []string
	skipped := 0
	for i, c := range chunks {
		got, err := note(ctx, m, c, fmt.Sprintf("Part %d of %d:\n", i+1, len(chunks)), 0)
		if ctx.Err() != nil {
			return nil, 0, ctx.Err()
		}
		if err != nil {
			skipped++
			continue
		}
		notes = append(notes, got...)
	}
	if len(notes) == 0 {
		return nil, skipped, errors.New("the model could not read any part of the session")
	}
	return notes, skipped, nil
}

func note(ctx context.Context, m Model, chunk, label string, depth int) ([]string, error) {
	out, err := m.Complete(ctx, partSystem, label+chunk)
	if !errors.Is(err, ErrTooLong) || depth == maxDepth {
		return []string{strings.TrimSpace(out)}, err
	}
	var notes []string
	for _, half := range split(chunk, len(chunk)/2+1) {
		got, err := note(ctx, m, half, label, depth+1)
		if err != nil {
			return nil, err
		}
		notes = append(notes, got...)
	}
	return notes, nil
}

// split cuts text into pieces of at most size bytes, at line breaks where it can.
func split(text string, size int) []string {
	var out []string
	for len(text) > size {
		cut := strings.LastIndexByte(text[:size], '\n') + 1
		if cut <= size/2 {
			cut = size
			for cut > 0 && !startsRune(text[cut]) {
				cut--
			}
		}
		out = append(out, text[:cut])
		text = text[cut:]
	}
	if strings.TrimSpace(text) != "" {
		out = append(out, text)
	}
	return out
}

func startsRune(b byte) bool { return b&0xC0 != 0x80 }

func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if r == utf8.RuneError || r != '\n' && r != '\t' && unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}

func parse(out string) Summary {
	out = printable(out)
	s := Summary{Status: "unknown"}
	var body []string
	inSummary := false
	for ln := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		key, val, ok := label(ln)
		switch {
		case ok && key == "title":
			s.Title = val
		case ok && key == "status":
			s.Status = strings.ToLower(strings.TrimRight(val, "."))
		case ok && key == "summary":
			inSummary = true
			body = append(body, val)
		case inSummary || s.Title == "" && strings.TrimSpace(ln) != "":
			body = append(body, ln)
		}
	}
	s.Text = strings.TrimSpace(strings.Join(body, "\n"))
	return s
}

func label(ln string) (key, val string, ok bool) {
	clean := strings.TrimSpace(strings.ReplaceAll(ln, "*", ""))
	k, v, found := strings.Cut(clean, ":")
	k = strings.ToLower(strings.TrimSpace(k))
	if !found || (k != "title" && k != "status" && k != "summary") {
		return "", "", false
	}
	return k, strings.TrimSpace(v), true
}
