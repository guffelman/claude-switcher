package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/guffelman/claude-switcher/sessions"
	"github.com/guffelman/claude-switcher/summary"
)

func TestCompactPathKeepsTheEnd(t *testing.T) {
	cases := []struct {
		in    string
		width int
		want  string
	}{
		{"~/Projects/CTOS", 30, "~/Projects/CTOS"},
		{"~/Projects/Personal/Active/VIctory-family/perf/xfer", 30, "…/VIctory-family/perf/xfer"},
		{"~/Projects/Personal/Active/homelab-control-travelpi", 26, "…/homelab-control-travelpi"},
		{"~/a/an-extremely-long-final-folder-name", 12, "…folder-name"},
	}
	for _, c := range cases {
		got := compactPath(c.in, c.width)
		if got != c.want {
			t.Errorf("compactPath(%q, %d) = %q, want %q", c.in, c.width, got, c.want)
		}
		if len([]rune(got)) > c.width {
			t.Errorf("%q is wider than %d", got, c.width)
		}
	}
}

func TestMarqueeScrollsAndWraps(t *testing.T) {
	p := "~/one/two"
	if got := marquee(p, 5, 0); got != "~/one" {
		t.Errorf("step 0 = %q", got)
	}
	if got := marquee(p, 5, 6); got != "two  " {
		t.Errorf("step 6 = %q", got)
	}
	loop := len([]rune(p + marqueeGap))
	if marquee(p, 5, loop) != marquee(p, 5, 0) {
		t.Error("a full loop should come back to the start")
	}
	if got := marquee(p, 5, loop-2); !strings.HasSuffix(got, "~/o") {
		t.Errorf("wrap = %q", got)
	}
}

func TestHoverScrollsALongPath(t *testing.T) {
	long := "/srv/" + strings.Repeat("deep/", 20) + "project"
	b := &browser{e: &engine{}, width: 120, height: 40, hover: -1, byKey: map[string]*item{}, marked: map[string]bool{}}
	b.items = []*item{{s: sessions.Session{ID: "a", Machine: "mac", Cwd: long}}, {s: sessions.Session{ID: "b", Machine: "mac", Cwd: "/short"}}}
	b.refilter()
	c := b.columns()

	_, cmd := b.mouse(tea.MouseMsg{X: c.dirX + 1, Y: listTop, Action: tea.MouseActionMotion})
	if b.hover != 0 || cmd == nil {
		t.Fatalf("hover = %d, cmd = %v; want row 0 scrolling", b.hover, cmd)
	}
	first := b.line(0)
	b.Update(marqueeMsg(b.tickGen))
	b.Update(marqueeMsg(b.tickGen))
	if b.line(0) == first {
		t.Error("the hovered path did not move")
	}

	b.mouse(tea.MouseMsg{X: c.dirX + 1, Y: listTop + 1, Action: tea.MouseActionMotion})
	if b.hover != -1 {
		t.Errorf("a short path should not scroll; hover = %d", b.hover)
	}
	b.mouse(tea.MouseMsg{X: c.dirX + 1, Y: listTop + 1, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	if b.cursor != 1 {
		t.Errorf("click did not select row 1; cursor = %d", b.cursor)
	}
}

func TestWaiting(t *testing.T) {
	now := time.Now()
	inProgress := &summary.Summary{Status: "in progress"}
	cases := map[string]struct {
		it   *item
		want bool
	}{
		"open and idle":          {&item{s: sessions.Session{Live: &sessions.Live{Status: "idle"}}}, true},
		"open and busy":          {&item{s: sessions.Session{Live: &sessions.Live{Status: "busy"}}}, false},
		"closed, claude last":    {&item{s: sessions.Session{LastPromptAt: now.Add(-time.Hour), LastReplyAt: now}, sum: inProgress}, true},
		"closed, done":           {&item{s: sessions.Session{LastPromptAt: now.Add(-time.Hour), LastReplyAt: now}, sum: &summary.Summary{Status: "done"}}, false},
		"closed, user last":      {&item{s: sessions.Session{LastPromptAt: now, LastReplyAt: now.Add(-time.Hour)}, sum: inProgress}, false},
		"closed, not summarized": {&item{s: sessions.Session{LastPromptAt: now.Add(-time.Hour), LastReplyAt: now}}, false},
	}
	for name, c := range cases {
		if got := waiting(c.it); got != c.want {
			t.Errorf("%s: waiting = %v", name, got)
		}
	}
}

func TestSortModesAndInbox(t *testing.T) {
	now := time.Now()
	b := &browser{e: &engine{}, width: 120, height: 40, hover: -1, byKey: map[string]*item{}, marked: map[string]bool{}}
	b.items = []*item{
		{s: sessions.Session{ID: "1", Cwd: "/b", Machine: "m2", Size: 10, ModTime: now}},
		{s: sessions.Session{ID: "2", Cwd: "/a", Machine: "m1", Size: 30, ModTime: now.Add(-time.Hour), Live: &sessions.Live{Status: "idle"}}},
		{s: sessions.Session{ID: "3", Cwd: "/a", Machine: "m3", Size: 20, ModTime: now.Add(-2 * time.Hour)}},
	}
	ids := func() string {
		var out string
		for _, it := range b.view {
			out += it.s.ID
		}
		return out
	}
	want := map[string]string{"recent": "123", "project": "231", "machine": "213", "size": "231"}
	for i, mode := range sortModes {
		b.sortBy = i
		b.refilter()
		if got := ids(); got != want[mode] {
			t.Errorf("sort %s = %s, want %s", mode, got, want[mode])
		}
	}
	b.sortBy, b.inbox = 0, true
	b.refilter()
	if got := ids(); got != "2" {
		t.Errorf("inbox = %s, want only the idle session", got)
	}
}

func TestCheckClosedRefusesAnOpenSession(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sessions"), 0o700)
	rec := fmt.Sprintf(`{"pid":%d,"sessionId":"0b9a1c2d-0000-4000-8000-000000000001","status":"busy"}`, os.Getpid())
	os.WriteFile(filepath.Join(dir, "sessions", "1.json"), []byte(rec), 0o600)
	e := &engine{cfg: &Config{Accounts: []Account{{Name: "a", Dir: dir}}}, home: dir, host: "here", cacheDir: t.TempDir()}

	open := sessions.Session{ID: "0b9a1c2d-0000-4000-8000-000000000001", Machine: "here"}
	if err := e.checkClosed(open); err == nil {
		t.Error("an open session was allowed to change")
	}
	closed := sessions.Session{ID: "11111111-0000-4000-8000-000000000001", Machine: "here"}
	if err := e.checkClosed(closed); err != nil {
		t.Errorf("closed session refused: %v", err)
	}
}

func testBrowser(items ...*item) *browser {
	b := &browser{e: &engine{}, width: 120, height: 40, hover: -1, byKey: map[string]*item{}, marked: map[string]bool{}, input: textinput.New()}
	for _, it := range items {
		b.items = append(b.items, it)
		b.byKey[it.s.Key()] = it
	}
	b.refilter()
	return b
}

func TestPromptKeepsItsTargetWhenTheCursorMoves(t *testing.T) {
	now := time.Now()
	a := &item{s: sessions.Session{ID: "aaaaaaaa", Path: "/a.jsonl", ModTime: now}}
	c := &item{s: sessions.Session{ID: "cccccccc", Path: "/c.jsonl", ModTime: now.Add(-time.Hour)}}
	b := testBrowser(a, c)

	b.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("d")})
	b.mouse(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	b.mouse(tea.MouseMsg{X: 10, Y: listTop + 1, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if b.cursor != 0 {
		t.Errorf("the mouse moved the cursor while a prompt was open")
	}
	if b.target == nil || b.target.ID != "aaaaaaaa" {
		t.Fatalf("target = %+v, want the session selected when d was pressed", b.target)
	}
	b.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	if b.target != nil || b.mode != normal {
		t.Error("answering the prompt should clear its target")
	}
}

func TestLateSummaryRefreshesSearchAndInbox(t *testing.T) {
	now := time.Now()
	it := &item{s: sessions.Session{ID: "a", Path: "/a.jsonl", Title: "old name", LastPromptAt: now.Add(-time.Hour), LastReplyAt: now}}
	b := testBrowser(it)
	b.inbox = true
	b.refilter()
	if len(b.view) != 0 {
		t.Fatal("not waiting before its summary arrives")
	}
	b.event(sessionEvent{Event: "summary", Key: it.s.Key(), Summary: &summary.Summary{Title: "Fresh title", Status: "in progress"}})
	if len(b.view) != 1 {
		t.Error("the inbox did not pick up a session whose summary says it is unfinished")
	}

	b.inbox, b.filter = false, "fresh"
	b.refilter()
	if len(b.view) != 1 || len(it.hl) != 5 {
		t.Errorf("search on the new title: view %d, highlights %v", len(b.view), it.hl)
	}
}

func TestTmuxFirstPinsSessionsOpenInTmux(t *testing.T) {
	now := time.Now()
	b := &browser{e: &engine{}, width: 120, height: 40, hover: -1, byKey: map[string]*item{}, marked: map[string]bool{}}
	b.items = []*item{
		{s: sessions.Session{ID: "1", Cwd: "/b", ModTime: now}},
		{s: sessions.Session{ID: "2", Cwd: "/a", ModTime: now.Add(-time.Hour), Live: &sessions.Live{Status: "idle"}}},
		{s: sessions.Session{ID: "3", Cwd: "/c", ModTime: now.Add(-2 * time.Hour), Live: &sessions.Live{Status: "busy", Tmux: "claude-c-1"}}},
		{s: sessions.Session{ID: "4", Cwd: "/a", ModTime: now.Add(-3 * time.Hour), Live: &sessions.Live{Status: "idle", Tmux: "claude-a-2"}}},
	}
	ids := func() string {
		var out string
		for _, it := range b.view {
			out += it.s.ID
		}
		return out
	}
	b.refilter()
	if got := ids(); got != "1234" {
		t.Errorf("off = %s, want plain recent order", got)
	}
	b.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	if got := ids(); got != "3412" {
		t.Errorf("tmux first = %s, want tmux sessions by recency, then the rest", got)
	}
	b.sortBy = slices.Index(sortModes, "project")
	b.refilter()
	if got := ids(); got != "4321" {
		t.Errorf("tmux first by project = %s", got)
	}
	b.key(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("o")})
	if got := ids(); got != "2413" {
		t.Errorf("toggled off by project = %s", got)
	}
}

func TestOpenAttachesASessionRunningInTmux(t *testing.T) {
	inTmux := &item{s: sessions.Session{ID: "aaaaaaaa", Path: "/a.jsonl", Machine: "here", ModTime: time.Now(), Live: &sessions.Live{PID: 42, Status: "idle"}}}
	b := testBrowser(inTmux)
	b.account = -1
	b.e = &engine{host: "here", tmuxOf: func(pid int) (string, bool) { return "claude-a-1", pid == 42 }}

	_, cmd := b.key(tea.KeyMsg{Type: tea.KeyEnter})
	if b.mode != normal || b.after == nil || cmd == nil {
		t.Fatalf("enter should attach without asking: mode %v, after set %v", b.mode, b.after != nil)
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Error("enter should leave the browser to attach")
	}

	elsewhere := &item{s: sessions.Session{ID: "bbbbbbbb", Path: "/b.jsonl", Machine: "here", ModTime: time.Now(), Live: &sessions.Live{PID: 7, Status: "idle"}}}
	b = testBrowser(elsewhere)
	b.account = -1
	b.e = &engine{host: "here", tmuxOf: func(pid int) (string, bool) { return "", false }}
	b.key(tea.KeyMsg{Type: tea.KeyEnter})
	if b.mode != confirmingOpen || b.after != nil {
		t.Error("a session open outside tmux should still ask before a second copy")
	}

	remote := &item{s: sessions.Session{ID: "cccccccc", Path: "/c.jsonl", Machine: "desktop", ModTime: time.Now(), Live: &sessions.Live{PID: 42, Status: "idle"}}}
	b = testBrowser(remote)
	b.account = -1
	b.e = &engine{host: "here", tmuxOf: func(pid int) (string, bool) { return "claude-a-1", true }}
	b.key(tea.KeyMsg{Type: tea.KeyEnter})
	if b.mode != confirmingOpen {
		t.Error("a pid on another machine says nothing about local tmux")
	}
}
