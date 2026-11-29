package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/guffelman/claude-switcher/sessions"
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
